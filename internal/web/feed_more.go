package web

import (
	"context"
	"errors"
	"fmt"
	"html"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/rs/zerolog/log"
)

// Lesebereich „Meldungen“ für Rüstzeit, Stillstand, KVP-Vorschlag und Projekt (0.90.0 Paket 5a,
// 0.82.222). Derselbe Baustein wie bei den Vorgängen (work_feed.go, Vorlage "wa-feed"): drei
// Spalten Infos | Meldungen | Verlauf unter der aufgeklappten Zeile.
//
//	GET  /work/{art}/{id}/feed[?all=msgs|hist]   art ∈ setup | downtime | kvp | project
//	POST /work/{art}/{id}/feed                   Feld text (nur Art „Kommentar“)
//
// Sicht wie die jeweilige Kurzansicht bzw. Detailseite: fremd, gesperrt oder unbekannt = 404.
// Meldungen:
//   - KVP: Maßnahmen (nur lesen) und Kommentare des Vorschlags (kvp_comments).
//   - Rüstzeit, Stillstand, Projekt: die Anlagen-Kommentare mit Bezug auf den Datensatz
//     (infrastructure_comments, dieselben wie in der Historie der Anlage).
//
// Schreiben (nur Art „Kommentar“, nur Personen – Gerätekonten und Tokens des Leitstands lesen
// nur –, nicht archiviert):
//   - Rüstzeit, Stillstand, Projekt: der Kommentar ist ein Anlagen-Kommentar. Deshalb gilt neben
//     der Sicht auf den Datensatz dieselbe Regel wie beim Kommentar auf der Anlagenseite
//     (InfraCommentAddWeb): „Infrastruktur ansehen“ (oder bearbeiten) an der Ziel-Anlage, hier je
//     Abteilung (hasPermRec). Die beim Laden geprüfte Anlage wird beim Schreiben unter der
//     Zeilensperre verglichen; wurde der Datensatz inzwischen umgehängt, heißt es „neu laden“.
//     Ein Projekt ohne Anlage oder mit gesperrter Anlage (im Bau, kein Mitglied) hat keinen Ort.
//   - KVP (Ruling K2 der Prüfung 0.82.222): Kommentieren darf, wer den Vorschlag sieht – wie der
//     Kommentar der Detailseite (record_comments.go, commentModules["kvp"].Write = nil), also auch
//     nur über Beteiligung (Ideengeber, Umsetzer) ohne kvp.view. Bewusst kein strengeres Recht als
//     auf der Detailseite.
// Die Meldungen-Spalte zeigt Anlagen-Kommentare nur an Anlagen, die für die Person nicht im Bau
// gesperrt sind – dieselbe Grenze wie die Historie der Anlage (infraHistorySightOf, „unlocked“).

// errFeedNoInfra: der Datensatz hat (inzwischen) keine Anlage – der Kommentar hätte keinen Ort.
var errFeedNoInfra = errors.New("datensatz ohne anlage")

// errFeedInfraChanged: der Datensatz hängt inzwischen an einer anderen Anlage als beim Prüfen.
var errFeedInfraChanged = errors.New("anlage des datensatzes geändert")

// feedNoInfraRight: Hinweis, wenn das Recht an der Anlage fehlt (übersetzt in der Vorlage).
const feedNoInfraRight = "Kommentare an der Anlage brauchen das Recht „Infrastruktur ansehen“."

// feedInfraWriteOK: wie InfraCommentAddWeb (canViewInfra), aber an der Ziel-Anlage je Abteilung.
func (h *Handler) feedInfraWriteOK(r *http.Request, infra string) bool {
	return infra != "" && (h.hasPermRec(r, "infrastructure.view", "infrastructure", infra) ||
		h.hasPermRec(r, "infrastructure.edit", "infrastructure", infra))
}

// feedProp: eine Zeile der Infos-Spalte (Beschriftung wird in der Vorlage übersetzt, der Wert nicht).
type feedProp struct {
	Label, Value, URL string
	Logo              *OriginLogo // vor dem Wert (Herkunft aus einem Fremdsystem)
}

// feedFlag: ein zusätzliches Schild neben dem Status (Text schon übersetzt).
type feedFlag struct{ Text, Class string }

// feedMoreKind: die Arten mit eigenem Lesebereich außerhalb der Vorgänge. Rüstzeit ist eine Art der
// Vorgangsseiten (workKinds), hat dort aber keine Maßnahmen- und Kommentartabelle.
func feedMoreKind(key string) (workKind, bool) {
	switch key {
	case setupRef:
		k, ok := workKinds[setupRef]
		return k, ok
	case "downtime":
		return workKind{Key: "downtime", Module: "downtime", Table: "downtimes", Label: "Stillstand",
			NoPrio: true, NoDue: true, NoCompletion: true}, true
	case "kvp":
		return workKind{Key: "kvp", Module: "kvp", Table: "kvp_ideas", Detail: "/kvp/", Label: "KVP-Vorschlag",
			NoPrio: true, NoDue: true, NoCompletion: true}, true
	case "project":
		return workKind{Key: "project", Module: "project", Table: "projects", Detail: "/projects/", Label: "Projekt",
			NoPrio: true, NoDue: true, NoCompletion: true}, true
	}
	return workKind{}, false
}

// feedInfraRefs: ref_type der Anlagen-Kommentare je Art (Rüstzeit: auch „Ordnung & Sauberkeit“).
func feedInfraRefs(kind string) []string {
	switch kind {
	case setupRef:
		return []string{"setup", "clean"}
	case "downtime":
		return []string{"downtime"}
	case "project":
		return []string{"project"}
	}
	return nil
}

// feedMayWrite: Person (kein Gerätekonto, kein Token des Leitstands).
func (h *Handler) feedMayWrite(r *http.Request) bool {
	u := getUser(r)
	return u != nil && u.ID != "" && !u.IsSystemUser && h.boardCompleteClaims(r) == nil
}

// loadMoreFeed liest den Baustein für Rüstzeit, Stillstand, KVP und Projekt.
func (h *Handler) loadMoreFeed(r *http.Request, k workKind, id, all string) (workFeedData, error) {
	var d workFeedData
	if h.db == nil || !bareUUIDRe.MatchString(id) {
		return d, errFeedNotFound
	}
	ctx := r.Context()
	d.Lang = h.requestLang(r)
	l := func(s string) string { return tr(d.Lang, s) }
	d.Kind, d.ID = k, id
	d.PostURL = "/work/" + k.Key + "/" + id + "/feed"
	if rowLayout(r) && len(rowTabKeys[k.Key]) > 0 && r.URL.Query().Get("view") == "" { // aufgeklappte Listenzeile (row_panel.go)
		d.Layout, d.PostURL = "row", d.PostURL+"?layout=row"
	}
	d.MaxLen = feedMaxLen
	d.Open = true
	d.NoEdit = true
	writable := true // ohne Anlage (Projekt) kein Ort für einen Kommentar
	infra := ""      // Anlage des Datensatzes (Ort des Kommentars; KVP: keine)
	var links []feedEntry
	histHref, msgsHref := "", ""

	switch k.Key {
	case setupRef:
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
		h.peekOrigin(r, &d.workPeekData)
		var note string
		if err := h.db.QueryRow(ctx, `SELECT COALESCE(note, ''), COALESCE(infrastructure_id::text, '') FROM setup_times WHERE id = $1::uuid`, id).Scan(&note, &infra); err != nil {
			return d, err
		}
		d.Desc = strings.TrimSpace(note)
		d.Archived = h.recordArchived(ctx, k.Module, id)
		d.NoEdit = false
		d.CanEdit = !d.Archived && h.setupCan(r, permSetupEdit, id)
		d.EditHref = peek.URL + "?tab=edit"
		histHref = peek.URL + "?tab=history"

	case "downtime":
		if !h.seesArea(r, "downtime") {
			return d, errFeedNotFound
		}
		e, err := h.downtimeVisible(r, id)
		if err != nil {
			return d, err
		}
		infra = e.InfraID
		places, perr := h.downtimePlaces(r)
		if perr != nil {
			componentLog("stillstand").Warn().Err(perr).Msg("lesebereich: pfad")
		}
		e.InfraPath = places.shownPaths(d.Lang)[e.InfraID]
		one := []downtimeEntry{e}
		h.downtimeLinkFaults(r, one)
		h.downtimeLogos(ctx, getUser(r).ID, one)
		e = one[0]
		d.Title = e.Reason
		d.StatusLabel, d.StatusClass = l(e.StateKey()), e.StateClass()
		d.Archived = e.Archived
		d.Props = []feedProp{{Label: "Grund", Value: e.Reason}}
		if e.InfraPath != "" {
			d.Props = append(d.Props, feedProp{Label: "Anlage", Value: e.InfraPath})
		}
		d.Props = append(d.Props, feedProp{Label: "Beginn", Value: e.StartText()})
		if t := e.EndText(); t != "" {
			d.Props = append(d.Props, feedProp{Label: "Ende", Value: t})
		}
		if e.HasProd {
			d.Props = append(d.Props, feedProp{Label: "Produktionszeit", Value: e.ProdDuration()})
		}
		d.Props = append(d.Props, feedProp{Label: "Dauer nach Uhrzeit", Value: e.Duration()})
		if w := e.Who(); w != "" {
			d.Props = append(d.Props, feedProp{Label: "Erfasst von", Value: w})
		}
		d.Props = append(d.Props, feedProp{Label: "Herkunft", Value: l(e.OriginLabel()), Logo: e.Logo})
		d.Desc = strings.TrimSpace(e.Note)
		if e.FaultID != "" && e.FaultTitle != "" { // nur, wenn die Person die Störung sehen darf
			links = append(links, feedEntry{Kind: "link", Text: l("Störung") + ": " + e.FaultTitle, URL: "/faults/" + e.FaultID})
		}
		d.Reload = true // keine Detailseite: „…“ lädt die Spalte nach

	case "kvp":
		kv, err := h.loadKVP(ctx, id)
		if err != nil {
			return d, errFeedNotFound
		}
		if !h.canViewRec(r, "kvp", kv.ID) {
			return d, errFeedNotFound
		}
		d.Title = kv.Code() + " · " + kv.Title
		d.URL = "/kvp/" + id
		d.StatusLabel, d.StatusClass = l(kv.StatusLabel()), kv.StatusClass()
		d.Flags = []feedFlag{{Text: l(kv.QuadrantLabel()), Class: kv.QuadrantClass()}}
		d.Archived = kv.ArchivedAt != nil
		d.Props = []feedProp{{Label: "Nummer", Value: kv.Code()}, {Label: "Thema", Value: l(kv.CategoryLabel())}}
		if kv.InfraName != "" {
			d.Props = append(d.Props, feedProp{Label: "Anlage", Value: kv.InfraName})
		}
		if v := kv.MemberNames(); v != "" {
			d.Props = append(d.Props, feedProp{Label: "Ideengeber", Value: v})
		}
		if kv.ResponsibleName != "" {
			d.Props = append(d.Props, feedProp{Label: "Setzt um", Value: kv.ResponsibleName})
		}
		if v := kv.DueLabel(); v != "" {
			d.Props = append(d.Props, feedProp{Label: "Umsetzung bis", Value: v})
		}
		d.Props = append(d.Props, feedProp{Label: "Eingereicht", Value: kv.CreatedDate()})
		d.Desc = strings.TrimSpace(kv.Proposal)
		if d.Desc == "" {
			d.Desc = strings.TrimSpace(kv.Problem)
		}
		msgsHref, histHref = d.URL+"?tab=comments", d.URL+"?tab=history"

	case "project":
		if h.projects == nil || !h.canViewRec(r, "project", id) {
			return d, errFeedNotFound
		}
		p, err := h.projects.GetByID(ctx, id)
		if err != nil {
			return d, errFeedNotFound
		}
		views := []ProjectView{projectView(p)}
		cs := h.constructionSight(r)
		h.projectTaskStats(ctx, cs, views)
		hideLockedInfra(cs, views)
		pv := views[0]
		d.Title = pv.Name
		d.URL = "/projects/" + id
		d.StatusLabel, d.StatusClass = l(pv.StatusLabel), pv.StatusClass
		if pv.InfraName != "" {
			d.Props = append(d.Props, feedProp{Label: "Anlage", Value: pv.InfraName})
		}
		if pv.StartDate != "" || pv.EndDate != "" {
			d.Props = append(d.Props, feedProp{Label: "Zeitraum", Value: pv.StartDate + " – " + pv.EndDate})
		}
		if pv.ResponsibleName != "" {
			d.Props = append(d.Props, feedProp{Label: "Verantwortlich", Value: pv.ResponsibleName})
		}
		if pv.AssigneeName != "" {
			d.Props = append(d.Props, feedProp{Label: "Zugewiesen", Value: pv.AssigneeName})
		}
		d.Props = append(d.Props, feedProp{Label: "Aufgaben", Value: fmt.Sprintf("%d/%d", pv.TasksDone, pv.TaskCount)})
		if pv.NextDue != "" {
			d.Props = append(d.Props, feedProp{Label: "Nächster Termin", Value: pv.NextDue})
		}
		if pv.TasksOverdue > 0 {
			d.Flags = []feedFlag{{Text: l("Überfällig"), Class: "b-red"}}
		}
		d.Desc = strings.TrimSpace(pv.Description)
		infra = pv.InfraID
		switch {
		case pv.InfraID == "":
			writable = false
			d.Note = "Kommentare gehören an die Anlage des Projekts – das Projekt hat keine."
		case cs.Locked(pv.InfraID): // Anlage im Bau, Person kein Mitglied: kein Kommentar dort
			writable = false
			d.Note = "Die Anlage des Projekts ist im Bau – Kommentare nur für Mitglieder."
		}
		histHref = d.URL + "?tab=history"

	default:
		return d, errFeedNotFound
	}

	// Anlagen-Kommentar: Recht an der Ziel-Anlage (W1); die geprüfte Anlage geht ans Schreiben (W2)
	if writable && k.Key != "kvp" {
		switch {
		case infra == "":
			writable = false
		case !d.Archived && h.feedMayWrite(r) && !h.feedInfraWriteOK(r, infra):
			writable, d.denied = false, true
			d.Note = feedNoInfraRight
		}
		d.writeInfra = infra
	}
	// Schreiben: nur Kommentar, nur Personen, nicht archiviert
	if writable && !d.Archived && h.feedMayWrite(r) {
		d.CanWrite = true
		d.Kinds = []feedWriteKind{{"comment", "Kommentar"}}
	} else if !d.Archived && d.Note == "" && !h.feedMayWrite(r) {
		d.Note = "Am Gerät nur lesen."
	}

	// view=msgs: Reiter „Meldungen“ der Detailseite (und Block in der Übersicht): nur die Meldungsliste, alle Zeilen
	if r.URL.Query().Get("view") == "msgs" {
		d.View, d.PostURL, all = "msgs", d.PostURL+"?view=msgs", "msgs"
	}
	n := feedStep
	if all != "" {
		n = feedAllRows
	}
	// Meldungen
	if refs := feedInfraRefs(k.Key); refs != nil {
		// nur Kommentare an Anlagen, die für die Person nicht im Bau gesperrt sind (wie die Historie)
		where, args := `c.ref_type = ANY($1::text[]) AND c.ref_id = $2::uuid`, []any{refs, id}
		sight := h.infraHistorySightOf(r, infra)
		if sight.err != nil {
			return d, sight.err
		}
		if sight.scope.limitsSight() {
			where += ` AND c.infrastructure_id::text = ANY($3::text[])`
			args = append(args, nonNilStrings(sight.unlocked))
		}
		coms, total, err := h.feedSimple(ctx, d.Lang, "comment",
			`infrastructure_comments c LEFT JOIN users u ON u.id = c.created_by`, "c.text", "c.created_at", "c.id",
			where, n, args...)
		if err != nil {
			return d, err
		}
		d.Sections = append(d.Sections, feedSection{Key: "comments", Title: "Kommentare", Total: total, Entries: coms})
	} else { // KVP
		acts, at, err := h.feedSimple(ctx, d.Lang, "action",
			`kvp_actions c LEFT JOIN users u ON u.id = c.created_by`, "c.description", "c.created_at", "c.id",
			`c.idea_id = $1::uuid`, n, id)
		if err != nil {
			return d, err
		}
		d.Sections = append(d.Sections, feedSection{Key: "actions", Title: "Maßnahmen", Total: at, Entries: acts})
		coms, ct, err := h.feedSimple(ctx, d.Lang, "comment",
			`kvp_comments c LEFT JOIN users u ON u.id = c.user_id`, "c.text", "c.created_at", "c.id",
			`c.idea_id = $1::uuid`, n, id)
		if err != nil {
			return d, err
		}
		d.Sections = append(d.Sections, feedSection{Key: "comments", Title: "Kommentare", Total: ct, Entries: coms})
	}
	// Chat: nur Unterhaltungen, in denen die Person Mitglied ist
	if h.boardCompleteClaims(r) == nil {
		if u := getUser(r); u != nil && u.ID != "" {
			chat := h.linkChat(ctx, k.Module, id, u.ID)
			cs := feedSection{Key: "chat", Title: "Chat"}
			for _, li := range chat.Items {
				cs.Entries = append(cs.Entries, feedEntry{Kind: "chat", Text: li.Label, Who: li.Sub, URL: li.URL})
			}
			cs.Total = len(cs.Entries)
			d.Sections = append(d.Sections, cs)
		}
	}
	// Verknüpfungen: nur Vorgänge, die die Person sehen darf (wie work_feed.go)
	if k.Key != "downtime" {
		for _, li := range h.linkRecordsScoped(ctx, h.requestScope(r), k.Module, id).Items {
			if ref, rid, ok := linkTargetOf(li.URL); ok && !h.canViewRec(r, ref, rid) {
				continue
			}
			links = append(links, feedEntry{Kind: "link", Text: li.Label, Who: li.Sub, URL: li.URL})
		}
	}
	d.Sections = append(d.Sections, feedSection{Key: "links", Title: "Verknüpfungen", Total: len(links), Entries: links})
	// Verlauf
	hist := h.queryHistory(ctx, k.Module, id, n+1)
	var histTotal int
	if err := h.db.QueryRow(ctx, `SELECT COUNT(*) FROM record_history WHERE ref_type = $1 AND ref_id = $2::uuid`, k.Module, id).Scan(&histTotal); err != nil || histTotal < len(hist) {
		histTotal = len(hist)
	}
	hs := feedSection{Key: "history", Title: "Verlauf", Total: histTotal}
	for i, hv := range hist {
		if i >= n {
			break
		}
		txt := hv.Message
		if txt == "" {
			txt = historyLabel(hv.Action, hv.FieldName)
		}
		hs.Entries = append(hs.Entries, feedEntry{Kind: "history", Text: tr(d.Lang, txt), Who: hv.UserName, When: hv.CreatedAt, At: hv.At})
	}
	d.Sections = append(d.Sections, hs)

	// Spalten wie bei den Vorgängen; Ziele von „…“ und Bearbeiten je Art
	canEdit, editHref, noEdit, reload := d.CanEdit, d.EditHref, d.NoEdit, d.Reload
	h.feedColumns(r, &d, all)
	d.CanEdit, d.EditHref, d.NoEdit = canEdit, editHref, noEdit
	d.Reload = reload || h.feedReload(r)
	d.MsgsHref, d.HistHref = msgsHref, histHref
	d.MsgsReload = msgsHref == "" // keine Meldungsseite: „…“ lädt die Spalte nach
	d.HistReload = histHref == ""
	if d.DocsOn { // dritte Spalte zeigt Dokumente: „…“ folgt deren Ziel
		d.HistReload = d.DocsHref == ""
	}
	h.rowTabsFill(r, &d)
	return d, nil
}

// feedSimple liest die neuesten n Einträge einer Tabelle ohne Herkunftsspalte (Namen aus festen
// Ausdrücken dieser Datei, nie aus der Eingabe) und deren Gesamtzahl. where nutzt $1…$k, die
// Grenze bekommt den nächsten Platzhalter. Der Alias u ist die Tabelle users.
func (h *Handler) feedSimple(ctx context.Context, lang, kind, from, textCol, atCol, idCol, where string, n int, args ...any) ([]feedEntry, int, error) {
	var total int
	if err := h.db.QueryRow(ctx, `SELECT COUNT(*) FROM `+from+` WHERE `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := h.db.Query(ctx, fmt.Sprintf(`SELECT %s, %s, COALESCE(TRIM(u.first_name || ' ' || u.last_name), '')
		  FROM %s WHERE %s ORDER BY %s DESC, %s DESC LIMIT $%d`, textCol, atCol, from, where, atCol, idCol, len(args)+1), append(args, n)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []feedEntry
	for rows.Next() {
		e := feedEntry{Kind: kind}
		if err := rows.Scan(&e.Text, &e.At, &e.Who); err != nil {
			return nil, 0, err
		}
		if e.Who == "" {
			e.Who = tr(lang, "Unbekannt")
		}
		e.When = e.At.Local().Format("02.01.2006 15:04")
		out = append(out, e)
	}
	return out, total, rows.Err()
}

// moreFeedGet: GET /work/{art}/{id}/feed für Rüstzeit, Stillstand, KVP und Projekt.
func (h *Handler) moreFeedGet(w http.ResponseWriter, r *http.Request, k workKind) {
	id := chi.URLParam(r, "id")
	if h.db == nil || !bareUUIDRe.MatchString(id) {
		http.NotFound(w, r)
		return
	}
	if k.Key == setupRef && h.movedWorkRedirect(w, r, k.Module, id, "feed") {
		return
	}
	all := r.URL.Query().Get("all")
	if all != "" && all != "msgs" && all != "hist" {
		http.NotFound(w, r)
		return
	}
	d, err := h.loadMoreFeed(r, k, id, all)
	if err != nil {
		if errors.Is(err, errFeedNotFound) {
			http.NotFound(w, r)
			return
		}
		log.Error().Err(err).Str("art", k.Key).Msg("Meldungen lesen")
		http.Error(w, plainErr(err), http.StatusInternalServerError)
		return
	}
	// Kein markSeenRequest: record_seen liest nur die „Neu“-Marke der Vorgänge (seenKind), diese
	// Arten haben keine – ein Eintrag würde nur Zeilen schreiben, die niemand liest.
	w.Header().Set("Cache-Control", "no-store")
	h.renderFragment(w, "wa-feed", d)
}

// moreFeedAdd: POST /work/{art}/{id}/feed für Rüstzeit, Stillstand, KVP und Projekt – nur Kommentar.
func (h *Handler) moreFeedAdd(w http.ResponseWriter, r *http.Request, k workKind) {
	id := chi.URLParam(r, "id")
	u := getUser(r)
	if h.db == nil || !bareUUIDRe.MatchString(id) || u == nil || u.ID == "" {
		http.NotFound(w, r)
		return
	}
	d, err := h.loadMoreFeed(r, k, id, "")
	if err != nil {
		if errors.Is(err, errFeedNotFound) {
			http.NotFound(w, r)
			return
		}
		log.Error().Err(err).Str("art", k.Key).Msg("Meldung ergänzen: lesen")
		http.Error(w, plainErr(err), http.StatusInternalServerError)
		return
	}
	lang := h.requestLang(r)
	refuse := func(code int, msg, draft string) {
		msg = tr(lang, msg)
		if r.Header.Get("HX-Request") == "true" {
			d.Error, d.Draft, d.DraftKind, d.Focus = msg, draft, "comment", true
			w.Header().Set("Cache-Control", "no-store")
			h.renderFragment(w, "wa-feed", d)
			return
		}
		http.Error(w, msg, code)
	}
	if d.Archived {
		refuse(http.StatusLocked, h.archiveBlockMsg(r), "")
		return
	}
	if !d.CanWrite {
		if d.denied { // Recht an der Anlage fehlt
			refuse(http.StatusForbidden, d.Note, "")
			return
		}
		if d.Note != "" && h.feedMayWrite(r) {
			refuse(http.StatusConflict, d.Note, "")
			return
		}
		refuse(http.StatusForbidden, "Dafür fehlt die Berechtigung.", "")
		return
	}
	text, raw, code, msg := blockText(w, r, "text", feedMaxLen, tr(lang, "Bitte eine Meldung eingeben."), tr(lang, "Die Meldung darf höchstens %d Zeichen haben."))
	if msg != "" {
		refuse(code, msg, raw)
		return
	}
	if art := strings.TrimSpace(r.PostFormValue("art")); art != "" && art != "comment" {
		refuse(http.StatusConflict, "Diese Art von Meldung gibt es hier nicht.", raw)
		return
	}
	werr := h.moreFeedWrite(r.Context(), k, id, d.writeInfra, u.ID, feedNormalize(text))
	switch {
	case errors.Is(werr, errFeedArchivedNow), errors.Is(werr, errFeedNoInfra), errors.Is(werr, errFeedInfraChanged):
		// frischer Stand statt des vor der Sperre geladenen (wie feedAdd in work_feed_write.go)
		nd, err := h.loadMoreFeed(r, k, id, "")
		if err != nil {
			// keine Sicht mehr (oder Lesefehler): nur die Meldung, nie Inhalt und kein alter Stand
			msg := tr(lang, "Dafür fehlt die Berechtigung.")
			if r.Header.Get("HX-Request") == "true" {
				w.Header().Set("Cache-Control", "no-store")
				fmt.Fprintf(w, `<div class="wa-feed"><p class="wa-feed-err" role="alert">%s</p></div>`, html.EscapeString(msg))
				return
			}
			http.Error(w, msg, http.StatusForbidden)
			return
		}
		d = nd
		switch {
		case errors.Is(werr, errFeedArchivedNow):
			refuse(http.StatusLocked, h.archiveBlockMsg(r), "")
		case errors.Is(werr, errFeedNoInfra):
			refuse(http.StatusConflict, "Kommentare gehören an die Anlage des Projekts – das Projekt hat keine.", raw)
		default:
			refuse(http.StatusConflict, "Inzwischen geändert – bitte neu laden", raw)
		}
		return
	case errors.Is(werr, pgx.ErrNoRows):
		http.NotFound(w, r)
		return
	case werr != nil:
		log.Error().Err(werr).Str("art", k.Key).Str("datensatz", id).Msg("Meldung ergänzen")
		refuse(http.StatusInternalServerError, "Die Meldung konnte nicht gespeichert werden.", raw)
		return
	}
	nd, err := h.loadMoreFeed(r, k, id, "")
	if err != nil {
		http.Error(w, plainErr(err), http.StatusInternalServerError)
		return
	}
	nd.Focus, nd.Posted = true, "comment"
	w.Header().Set("Cache-Control", "no-store")
	h.renderFragment(w, "wa-feed", nd)
}

// moreFeedWrite schreibt den Kommentar in einer Transaktion, nachdem die Zeile des Datensatzes
// gesperrt und erneut geprüft ist (nicht archiviert, Anlage vorhanden und dieselbe wie beim Prüfen
// der Sicht und des Rechts: want). Archivieren oder Umhängen zwischen Prüfung und Schreiben lässt
// so nichts mehr an den Datensatz bzw. an eine andere Anlage.
func (h *Handler) moreFeedWrite(ctx context.Context, k workKind, id, want, uid, text string) error {
	if feedBeforeLock != nil { // nur Tests: Wettlauf zwischen Prüfung und Sperre
		feedBeforeLock(id)
	}
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	var archived bool
	var infra *string
	refType := k.Key
	switch k.Key {
	case "kvp":
		err = tx.QueryRow(ctx, `SELECT archived_at IS NOT NULL FROM kvp_ideas WHERE id = $1::uuid FOR UPDATE`, id).Scan(&archived)
	case setupRef:
		err = tx.QueryRow(ctx, `SELECT archived_at IS NOT NULL, infrastructure_id::text, CASE WHEN kind = 'clean' THEN 'clean' ELSE 'setup' END
			FROM setup_times WHERE id = $1::uuid FOR UPDATE`, id).Scan(&archived, &infra, &refType)
	case "downtime":
		err = tx.QueryRow(ctx, `SELECT archived_at IS NOT NULL, infrastructure_id::text FROM downtimes WHERE id = $1::uuid FOR UPDATE`, id).Scan(&archived, &infra)
	case "project":
		err = tx.QueryRow(ctx, `SELECT false, infrastructure_id::text FROM projects WHERE id = $1::uuid FOR UPDATE`, id).Scan(&archived, &infra)
	default:
		return pgx.ErrNoRows
	}
	if err != nil {
		return err
	}
	if archived {
		return errFeedArchivedNow
	}
	if k.Key == "kvp" {
		if _, err := tx.Exec(ctx, `INSERT INTO kvp_comments (idea_id, user_id, text) VALUES ($1::uuid, $2::uuid, $3)`, id, uid, text); err != nil {
			return err
		}
		return tx.Commit(ctx)
	}
	if infra == nil || *infra == "" {
		return errFeedNoInfra
	}
	if *infra != want {
		return errFeedInfraChanged
	}
	if _, err := tx.Exec(ctx, `INSERT INTO infrastructure_comments (infrastructure_id, ref_type, ref_id, text, pinned, created_by)
		VALUES ($1::uuid, $2, $3::uuid, $4, false, $5::uuid)`, *infra, refType, id, text, uid); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
