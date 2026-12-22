package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/rs/zerolog/log"
)

// Baustein „Meldungen des Vorgangs“ (Plan 2026-12-08-vorgang-lesebereich, Aufgabe 2):
// Datenmodell. Maßnahmen, Ursache und Lösung, Kommentare, Chat, Verknüpfungen und Verlauf
// eines Vorgangs, neueste zuerst. Es werden nur vorhandene Bausteine wieder eingesetzt
// (recordHistoryAll, linkChat, linkRecordsScoped, Maßnahmen- und Kommentartabellen).
// Sicht wie die Kurzansicht (WorkBrief): fremde Abteilung oder ohne Ansichtsrecht = nicht
// vorhanden (errFeedNotFound, nie ein Inhalt).

const feedStep = 20 // Einträge je Abschnitt, die der Baustein liest (mehr als die größte Zeilenzahl)

// errFeedNotFound: der Vorgang ist nicht sichtbar oder gibt es nicht (404, kein Inhaltsleck).
var errFeedNotFound = errors.New("vorgang nicht sichtbar")

// feedEntry: ein Eintrag. Kind ∈ action|cause|comment|chat|link|history.
type feedEntry struct {
	Kind, Text, When, Who, URL string
	Part                       string // Ursache | Lösung (nur Kind cause; die Vorlage übersetzt die Beschriftung)
	Guest                      bool   // Meldung eines Gastes über den Link (feedGuestTag)
	At                         time.Time
}

// feedSection: ein Abschnitt (Key: actions|cause|comments|chat|links|history).
type feedSection struct {
	Key, Title string
	Total      int
	Entries    []feedEntry
}

// feedWriteKind: eine Art, die das Feld „Meldung ergänzen“ anbietet.
type feedWriteKind struct{ Key, Label string }

type workFeedData struct {
	workPeekData
	Lang        string
	Desc        string // Beschreibung des Vorgangs (ungekürzt)
	Sections    []feedSection
	CanWrite    bool
	Kinds       []feedWriteKind
	CanComplete bool   // Fertigstellen erlaubt wie im Menüband (Bearbeiten-Recht oder beteiligt), Vorgang offen
	PostedText  string // Text dieser Lösung: der Assistent öffnet damit vorbelegt
	Posted      string // gerade ergänzte Art (nur Antwort auf POST) für die Frage „Vorgang jetzt beenden?“
	Archived    bool
	Open        bool   // Vorgang offen (nur dann gibt es das Feld „Meldung ergänzen“)
	Error       string // Abweisung der letzten Eingabe (htmx)
	Draft       string // Text der abgewiesenen Eingabe
	DraftKind   string
	Focus       bool
	MaxLen      int    // längste Meldung (maxlength des Feldes)
	PostURL     string // Ziel von „Neue Meldung“ (Gäste: /global/feed/…)

	// Drei Spalten (0.82.139, feed_columns.go): Infos | Meldungen | Verlauf, je höchstens Rows Zeilen
	Rows      int
	Msgs      []feedEntry // Maßnahmen, Ursache/Lösung, Kommentare und Chat, neueste zuerst
	MsgTotal  int
	MsgMore   bool
	Hist      []feedEntry
	HistTotal int
	HistMore  bool
	Links     []feedEntry
	MsgsHref  string // Detailseite im passenden Reiter (JS hängt den Rücksprung an)
	HistHref  string
	EditHref  string
	CanEdit   bool   // Bearbeiten-Recht der Art am Datensatz (nur für die Taste im Lesebereich)
	Reload    bool   // „…“ lädt die Spalte nach (Gerätekonto, Leitstand), statt die Detailseite zu öffnen
	AllLoaded string // Spalte (msgs|hist), die schon bis zur Grenze feedAllRows nachgeladen ist: „…“ wäre sinnlos, die Grenze wird genannt
	Guest     bool   // Gast über den Link des Leitstands (nur Maßnahme und Kommentar)
	View      string // "msgs": nur die Meldungsliste samt „Neue Meldung“ (Reiter „Meldungen“ der Detailseite, ?view=msgs); "side": Kartenreihe der Übersicht
	Side      []feedSideTab // View "side": Felder Maßnahmen, Meldungen, Kommentare, Ursachen
	SideErr   string        // View "side": Fehler ohne passendes Feld

	// Rüstzeit, Stillstand, KVP und Projekt (feed_more.go, 0.82.222)
	Props      []feedProp // Infos-Spalte statt der festen Eckdaten eines Vorgangs
	Flags      []feedFlag // weitere Schilder neben dem Status
	Note       string     // warum es kein „Neue Meldung“ gibt (Text wird übersetzt)
	denied     bool       // Note nennt ein fehlendes Recht (POST: 403 statt 409)
	writeInfra string     // beim Laden geprüfte Anlage, an die der Kommentar geht (moreFeedWrite)
	NoEdit     bool       // keine Taste „Bearbeiten“ im Lesebereich
	MsgsReload bool       // „…“ der Meldungen lädt die Spalte nach (keine Meldungsseite)
	HistReload bool       // „…“ des Verlaufs lädt die Spalte nach

	// Dokumente statt Verlauf (0.82.312, feed_docs.go): dritte Spalte zeigt Bilder und Dateien des Vorgangs
	DocsOn    bool      // true: Spalte „Dokumente“ statt „Verlauf“ (Art mit Anhängen und Sicht darauf)
	Docs      []feedDoc // neueste zuerst, höchstens Rows
	DocsTotal int
	DocsMore  bool
	DocsHref  string // Reiter „Dokumente“ der Detailseite ("" = „…“ lädt die Spalte nach)
}

func (d workFeedData) Language() string { return d.Lang }

// feedMayComplete: darf die Person den Vorgang fertig melden? Wie die Taste „Fertigstellen“ im
// Menüband: Bearbeiten-Recht der Art am Datensatz (mit Abteilung) oder beteiligt laut Assistent.
func (h *Handler) feedMayComplete(r *http.Request, k workKind, id string) bool {
	ck, ok := completionKinds[k.Key]
	if !ok {
		return false
	}
	can, _, _ := h.workRecPermFuncs(r, k.Module, id)
	return can(ck.EditPerm) || h.completionInvolved(r, ck, id)
}

// feedHasCause: Ursache und Lösung gibt es nur bei Störung, Ticket und Aufgabe.
func feedHasCause(k workKind) bool {
	return k.Key == "fault" || k.Key == "ticket" || k.Key == "task"
}

// feedCauseHead: Kopf eines Eintrags in Ursache/Lösung: „TT.MM.JJJJ[ HH:MM] Name: Text“.
var feedCauseHead = regexp.MustCompile(`(?m)\A(\d{2}\.\d{2}\.\d{4}(?: \d{2}:\d{2})?)\s+([^:\n]{1,80}):[ \t]*(.*)$`)

// feedSplitCause zerlegt einen Ursache-/Lösungstext in Einträge: Absätze (Leerzeile) sind
// getrennte Einträge; beginnt ein Absatz mit „Datum Name:“, werden Zeit und Person getrennt.
func feedSplitCause(label, text string) []feedEntry {
	var out []feedEntry
	for _, blk := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n\n") {
		blk = strings.TrimSpace(blk)
		if blk == "" {
			continue
		}
		e := feedEntry{Kind: "cause", Text: blk}
		if m := feedCauseHead.FindStringSubmatch(blk); m != nil {
			e.When, e.Who, e.Text = m[1], strings.TrimSpace(m[2]), strings.TrimSpace(m[3])
			// Mehrzeiliger Text: alles nach der Kopfzeile gehört dazu (m[3] ist nur die erste Zeile)
			if i := strings.Index(blk, "\n"); i >= 0 {
				e.Text = strings.TrimSpace(m[3] + blk[i:])
			}
		}
		e.Part = label
		out = append(out, e)
	}
	return out
}

// loadWorkFeed liest den Baustein. n: gewünschte Anzahl je Abschnitt (fehlt = feedStep).
func (h *Handler) loadWorkFeed(r *http.Request, k workKind, id string, n map[string]int) (workFeedData, error) {
	var d workFeedData
	if _, ok := workActionTables[k.Key]; !ok || h.db == nil || !bareUUIDRe.MatchString(id) {
		return d, errFeedNotFound
	}
	ctx := r.Context()
	if s := h.requestScope(r); s != nil && !h.recordInScope(ctx, s, k.Module, id) {
		return d, errFeedNotFound
	}
	if !h.canViewRec(r, k.Module, id) || !h.workKindViewOK(r, k, id) {
		return d, errFeedNotFound
	}
	peek, err := h.workPeekRow(r, k, id)
	if err != nil {
		return d, errFeedNotFound
	}
	d.workPeekData = peek
	d.Lang = h.requestLang(r)
	d.PostURL = "/work/" + k.Key + "/" + id + "/feed"
	d.MaxLen = feedMaxLen
	var desc string
	if err := h.db.QueryRow(ctx, `SELECT COALESCE(`+exprOr(k.DescExpr, `r.description`)+`, '') FROM `+k.Table+` r WHERE r.id = $1::uuid`, id).Scan(&desc); err == nil {
		d.Desc = strings.TrimSpace(desc)
	}
	d.Archived = h.recordArchived(ctx, k.Module, id)
	open := workStatusOpen(k, peek.Status)
	canAct := !d.Archived && h.canWriteAction(r, k.Module, id)
	// Kommentar: dieselbe Regel wie auf der Detailseite (Ticket und Störung: wer sie sieht, darf
	// kommentieren; Aufgabe und Wartung wie Maßnahmen)
	cm := commentModules[k.Module]
	canCom := !d.Archived && cm.Add != nil && (cm.Write == nil || cm.Write(h, r, id))
	d.CanWrite = canAct || canCom
	d.CanComplete = open && !d.Archived && !k.NoCompletion && h.feedMayComplete(r, k, id)
	d.Open = open
	if d.CanWrite && open {
		if canAct {
			d.Kinds = append(d.Kinds, feedWriteKind{"action", "Maßnahme"})
		}
		if canCom {
			d.Kinds = append(d.Kinds, feedWriteKind{"comment", "Kommentar"})
		}
		if canAct && feedHasCause(k) {
			d.Kinds = append(d.Kinds, feedWriteKind{"cause", "Ursache"}, feedWriteKind{"resolution", "Lösung"})
		}
	}
	all := r.URL.Query().Get("all") // „…“ am Gerät: msgs | hist laden alle Zeilen der Spalte
	if all != "" && all != "msgs" && all != "hist" {
		all = ""
	}
	// Reiter „Meldungen“ der Detailseite (0.82.309): nur die Meldungsliste, alle Zeilen, Eingabe an dieselbe Adresse
	// view=side (0.82.320): Kartenreihe der Übersicht – Maßnahmen, Meldungen, Kommentare, Ursachen je in einem Feld
	if v := r.URL.Query().Get("view"); v == "msgs" || v == "side" {
		d.View, d.PostURL, all = v, d.PostURL+"?view="+v, "msgs"
		if n == nil {
			n = map[string]int{"actions": feedAllRows, "comments": feedAllRows}
		}
	}
	if all != "" && n == nil {
		n = map[string]int{"actions": feedAllRows, "comments": feedAllRows, "history": feedAllRows}
	}
	limit := func(key string) int {
		if v := n[key]; v > 0 {
			return v
		}
		return feedStep
	}

	// Maßnahmen
	acts, total, err := h.feedBlock(ctx, d.Lang, workActionTables[k.Key][0], workActionTables[k.Key][1], "description", "created_by", id, "action", limit("actions"))
	if err != nil {
		return d, err
	}
	d.Sections = append(d.Sections, feedSection{Key: "actions", Title: "Maßnahmen", Total: total, Entries: acts})

	// Ursache und Lösung
	if feedHasCause(k) {
		var cause, res string
		if err := h.db.QueryRow(ctx, `SELECT COALESCE(`+exprOr(k.RootCauseExpr, `r.root_cause`)+`, ''), COALESCE(`+exprOr(k.ResolutionExpr, `r.resolution`)+`, '')
			FROM `+k.Table+` r WHERE r.id = $1::uuid`, id).Scan(&cause, &res); err != nil {
			return d, err
		}
		ents := append(feedSplitCause("Ursache", cause), feedSplitCause("Lösung", res)...)
		d.Sections = append(d.Sections, feedSection{Key: "cause", Title: "Ursache und Lösung", Total: len(ents), Entries: ents})
	}

	// Kommentare
	if cm, ok := commentModules[k.Module]; ok {
		coms, total, err := h.feedBlock(ctx, d.Lang, cm.CommentsTable, cm.FK, "text", "user_id", id, "comment", limit("comments"))
		if err != nil {
			return d, err
		}
		d.Sections = append(d.Sections, feedSection{Key: "comments", Title: "Kommentare", Total: total, Entries: coms})
	}

	// Chat: nur Unterhaltungen, in denen die Person Mitglied ist (linkChat)
	// Mit dem Token der Kurzsitzung (Leitstand, Terminal) ist die Person nicht angemeldet: dort
	// gibt es keinen Chat (Ruling: die Kurzsitzung ist eine Person, kein Gast, aber ohne Chat)
	if h.boardCompleteClaims(r) == nil {
		chat := h.linkChat(ctx, k.Module, id, getUser(r).ID)
		cs := feedSection{Key: "chat", Title: "Chat"}
		for _, li := range chat.Items {
			cs.Entries = append(cs.Entries, feedEntry{Kind: "chat", Text: li.Label, Who: li.Sub, URL: li.URL})
		}
		cs.Total = len(cs.Entries)
		d.Sections = append(d.Sections, cs)
	}

	// Verknüpfungen: nur Vorgänge, die die Person sehen darf
	links := h.linkRecordsScoped(ctx, h.requestScope(r), k.Module, id)
	ls := feedSection{Key: "links", Title: "Verknüpfungen"}
	for _, li := range links.Items {
		// zusätzlich zur Abteilung: Ansichtsrecht der Art und Bau-Sperre des Zielvorgangs
		// (canViewRec, wie die Detailseite des Ziels) – sonst nennt der Baustein dessen Titel
		if ref, rid, ok := linkTargetOf(li.URL); ok && !h.canViewRec(r, ref, rid) {
			continue
		}
		ls.Entries = append(ls.Entries, feedEntry{Kind: "link", Text: li.Label, Who: li.Sub, URL: li.URL})
	}
	ls.Total = len(ls.Entries)
	d.Sections = append(d.Sections, ls)

	// Verlauf: nur die gezeigten Einträge lesen (eine Zeile mehr zeigt, ob es weitere gibt),
	// die Gesamtzahl zählt die Datenbank
	hn := limit("history")
	hist := h.queryHistory(ctx, k.Module, id, hn+1)
	var histTotal int
	if err := h.db.QueryRow(ctx, `SELECT COUNT(*) FROM record_history WHERE ref_type = $1 AND ref_id = $2::uuid`, k.Module, id).Scan(&histTotal); err != nil || histTotal < len(hist) {
		histTotal = len(hist)
	}
	hs := feedSection{Key: "history", Title: "Verlauf", Total: histTotal}
	for i, hv := range hist {
		if i >= hn {
			break
		}
		txt := hv.Message
		if txt == "" {
			txt = historyLabel(hv.Action, hv.FieldName)
		}
		hs.Entries = append(hs.Entries, feedEntry{Kind: "history", Text: tr(d.Lang, txt), Who: hv.UserName, When: hv.CreatedAt, At: hv.At})
	}
	d.Sections = append(d.Sections, hs)
	h.feedColumns(r, &d, all)
	if d.View == "side" {
		feedSideFill(&d)
	}
	return d, nil
}

// feedSideTab: ein Feld der Kartenreihe in der Übersicht (Vorlage wa-side).
type feedSideTab struct {
	Key     string
	Total   int
	Entries []feedEntry
	Arts    []feedWriteKind // Arten, die die Person hier eintragen darf (leer = nur lesen)
	Art     string          // vorgewählte Art (Entwurf nach einem Fehler)
	Draft   string
	Error   string
	Note    string // warum es keine Eingabe gibt (wird übersetzt)
}

// feedSideDefs: Felder der Kartenreihe in der Reihenfolge der Leiste (Dokumente stehen in der Seite selbst).
var feedSideDefs = []struct {
	key, sec string
	arts     []string
}{
	{"actions", "actions", []string{"action"}},
	{"chat", "chat", nil},
	{"comments", "comments", []string{"comment"}},
	{"cause", "cause", []string{"cause", "resolution"}},
}

// feedSideFill ordnet die gelesenen Abschnitte den Feldern zu – aus denselben Daten wie die Spalte
// „Meldungen“ (nichts wird doppelt gelesen), nur nach Art getrennt.
func feedSideFill(d *workFeedData) {
	for _, def := range feedSideDefs {
		if def.key == "cause" && !feedHasCause(d.Kind) {
			continue
		}
		s := d.sec(def.sec)
		t := feedSideTab{Key: def.key, Total: s.Total, Entries: s.Entries}
		for _, a := range def.arts {
			for _, k := range d.Kinds {
				if k.Key == a {
					t.Arts = append(t.Arts, k)
				}
			}
		}
		if len(def.arts) > 0 && len(t.Arts) == 0 {
			if d.Archived {
				t.Note = "Archivierter Vorgang – nur lesen."
			} else {
				t.Note = d.Note
			}
		}
		if d.Error != "" {
			for _, k := range t.Arts {
				if k.Key == d.DraftKind {
					t.Error, t.Draft, t.Art = d.Error, d.Draft, d.DraftKind
				}
			}
		}
		d.Side = append(d.Side, t)
	}
	for _, t := range d.Side {
		if t.Error != "" {
			return
		}
	}
	d.SideErr = d.Error // Fehler ohne passendes Feld (z. B. archiviert): über den Feldern
}

// feedFragmentName: Vorlage zum Antworten – die Kartenreihe oder der ganze Baustein.
func feedFragmentName(d workFeedData) string {
	if d.View == "side" {
		return "wa-side"
	}
	return "wa-feed"
}

// feedSecOf: der Abschnitt mit diesem Schlüssel (leer, wenn es ihn nicht gibt).
func (d *workFeedData) sec(key string) feedSection {
	for _, s := range d.Sections {
		if s.Key == key {
			return s
		}
	}
	return feedSection{Key: key}
}

// feedColumns ordnet die gelesenen Abschnitte den drei Spalten zu.
func (h *Handler) feedColumns(r *http.Request, d *workFeedData, all string) {
	d.Rows = h.feedRowsFor(r)
	msgRows, histRows := d.Rows, d.Rows
	if all == "msgs" {
		msgRows = feedAllRows
	}
	if all == "hist" {
		histRows = feedAllRows
	}
	a, c, cm, ch := d.sec("actions"), d.sec("cause"), d.sec("comments"), d.sec("chat")
	d.MsgTotal = a.Total + c.Total + cm.Total + ch.Total
	d.Msgs, d.MsgMore = feedMerge(msgRows, d.MsgTotal, a.Entries, c.Entries, cm.Entries, ch.Entries)
	// Das Gast-Kennzeichen kommt aus der Spalte origin (feedBlock), nie aus dem Text der Meldung.
	hs := d.sec("history")
	d.HistTotal = hs.Total
	d.Hist, d.HistMore = feedMerge(histRows, hs.Total, hs.Entries)
	d.Links, _ = feedMerge(d.Rows, 0, d.sec("links").Entries)
	d.MsgsHref = d.URL + "?tab=" + feedDetailTab(d.Kind.Key, "msgs", "overview")
	d.HistHref = d.URL + "?tab=" + feedDetailTab(d.Kind.Key, "history", "overview")
	d.EditHref = d.URL + "?tab=edit"
	h.feedDocs(r, d, histRows)
	d.Reload = h.feedReload(r)
	d.AllLoaded = all
	if ck, ok := completionKinds[d.Kind.Key]; ok {
		can, _, _ := h.workRecPermFuncs(r, d.Kind.Module, d.ID)
		d.CanEdit = !d.Archived && can(ck.EditPerm)
	}
}

// feedDetailTab: Reiter der Detailseite dieser Art, sonst der Rückfall.
func feedDetailTab(kind, want, fallback string) string {
	for _, t := range workDetailTabs[kind] {
		if t.Key == want {
			return want
		}
	}
	return fallback
}

// linkTargetOf: Art und Kennung des Vorgangs, auf den ein Verweis der Verknüpfungen zeigt.
func linkTargetOf(url string) (ref, id string, ok bool) {
	for _, k := range linkURLKinds {
		if strings.HasPrefix(url, k.prefix) {
			return k.ref, strings.TrimPrefix(url, k.prefix), true
		}
	}
	return "", "", false
}

// feedBlock liest die neuesten n Einträge einer Maßnahmen- oder Kommentartabelle (Namen aus
// den festen Tabellen der Module, nie aus der Eingabe) und deren Gesamtzahl.
func (h *Handler) feedBlock(ctx context.Context, lang, table, fk, textCol, userCol, id, kind string, n int) ([]feedEntry, int, error) {
	var total int
	if err := h.db.QueryRow(ctx, fmt.Sprintf(`SELECT COUNT(*) FROM %s WHERE %s = $1::uuid`, table, fk), id).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := h.db.Query(ctx, fmt.Sprintf(`
		SELECT t.%[1]s, t.created_at, COALESCE(TRIM(u.first_name || ' ' || u.last_name), ''), COALESCE(t.origin, ''),
		       COALESCE(t.%[3]s = $3::uuid, false)
		  FROM %[2]s t LEFT JOIN users u ON u.id = t.%[3]s
		 WHERE t.%[4]s = $1::uuid ORDER BY t.created_at DESC, t.id DESC LIMIT $2`, textCol, table, userCol, fk), id, n, pdhSystemUserID)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []feedEntry
	for rows.Next() {
		e := feedEntry{Kind: kind}
		var origin string
		var system bool
		if err := rows.Scan(&e.Text, &e.At, &e.Who, &origin, &system); err != nil {
			return nil, 0, err
		}
		if origin == feedOriginSync { // aus dem Abgleich übernommen
			e.Who = syncWho(lang, e.Who, system)
		}
		if origin == feedOriginGuest { // Gast ueber den Link: Autor immer "Gast", nie die Person im Systemkonto
			e.Guest, e.Who = true, tr(lang, "Gast")
		}
		if e.Who == "" {
			e.Who = tr(lang, "Unbekannt")
		}
		e.When = e.At.Local().Format("02.01.2006 15:04")
		out = append(out, e)
	}
	return out, total, rows.Err()
}

// WorkFeed: GET /work/{kind}/{id}/feed[?all=msgs|hist] – der Baustein „Meldungen des Vorgangs“
// in drei Spalten. all lädt die ganze Spalte (am Gerät, wo „…“ keine Detailseite öffnet).
// Nicht sichtbar oder unbekannt: 404, nie ein Inhalt.
func (h *Handler) WorkFeed(w http.ResponseWriter, r *http.Request) {
	if mk, ok := feedMoreKind(chi.URLParam(r, "kind")); ok { // Rüstzeit, Stillstand, KVP, Projekt
		h.moreFeedGet(w, r, mk)
		return
	}
	k, ok := workKinds[chi.URLParam(r, "kind")]
	id := chi.URLParam(r, "id")
	if !ok || h.db == nil || !bareUUIDRe.MatchString(id) {
		http.NotFound(w, r)
		return
	}
	if h.movedWorkRedirect(w, r, k.Module, id, "feed") {
		return
	}
	if all := r.URL.Query().Get("all"); all != "" && all != "msgs" && all != "hist" {
		http.NotFound(w, r)
		return
	}
	d, err := h.loadWorkFeed(r, k, id, nil)
	if err != nil {
		if errors.Is(err, errFeedNotFound) {
			http.NotFound(w, r)
			return
		}
		log.Error().Err(err).Msg("Meldungen des Vorgangs")
		http.Error(w, plainErr(err), http.StatusInternalServerError)
		return
	}
	h.markSeenRequest(r, k.Module, id) // Lesebereich aufgeklappt: „Neu“ erlischt (feed_seen.go)
	w.Header().Set("Cache-Control", "no-store")
	h.renderFragment(w, feedFragmentName(d), d)
}
