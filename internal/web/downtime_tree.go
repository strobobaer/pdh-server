package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	recorigin "pdh/internal/core/origin"
)

// Stillstände im neuen Rahmen (Baum und Detail wie bei den Vorgängen, 0.82.157): links der Anlagenbaum
// mit den Stillständen als Blättern, in der Mitte die Liste mit Kurzansicht bzw. die Auswertung
// (?tab=report), alle Funktionen im Menüband. Die Adresse behält die Filter der bisherigen Seite
// (days, infra, work). Der klassische Rahmen bekommt nichts davon (BaseData.Downtime bleibt nil).
//
// Sicht: wie bisher je Anlage mit downtime.view oder downtime.edit (downtimeSees), gesperrte Anlagen
// im Bau nie. Namen fremder Vorfahren erscheinen in keinem Pfad (infraPlacesWith).

const (
	downtimeTreeKind  = "downtime"
	downtimeLimit     = 5000
	downtimeCSVLimit  = 50000
	downtimeBandGroup = "Stillstand" // aria-label der Gruppe, die die Kurzansicht tauscht
)

// downtimeKeepKeys: Parameter, die jeder Verweis des neuen Rahmens mitnimmt.
var downtimeKeepKeys = []string{"days", "work", "infra", "status", "q", "gruppe"}

// downtimeFrame: Daten der Stillstandsseite im neuen Rahmen (BaseData.Downtime).
type downtimeFrame struct {
	Tree             *treeView
	Page             string // list | report
	Query            url.Values
	Grouped          bool
	InfraID          string // Anlage des gewählten Stillstands
	Plant, Reopen    workAct
	ReopenArg        string
	End              workAct // „Stillstand beenden“ (läuft noch)
	EndArg           string
	Catalog, Archive workAct
}

// downtimeEntry: ein Stillstand der Liste.
type downtimeEntry struct {
	ID, InfraID, Reason, Actor, CreatedBy, Origin, Note string
	FaultID, FaultTitle                                 string // verknüpfte Störung, nur wenn die Person sie sehen darf
	Start                                               time.Time
	End                                                 *time.Time
	Archived                                            bool
	InfraPath                                           string // wie die Person ihn lesen darf
	ProdMin                                             float64
	HasProd                                             bool        // ProdMin ist berechnet (fillProduction)
	Planned                                             bool        // geplanter Stillstand
	Logo                                                *OriginLogo // Logo des Abgleich-Profils (nil = keins; downtimeLogos)
}

func (e downtimeEntry) Running() bool { return e.End == nil && !e.Archived }

func (e downtimeEntry) StartText() string {
	return e.Start.In(workLocation).Format("02.01.2006 15:04")
}

func (e downtimeEntry) EndText() string {
	if e.End == nil {
		return ""
	}
	return e.End.In(workLocation).Format("02.01.2006 15:04")
}

// Minutes: Dauer, laufende bis jetzt.
func (e downtimeEntry) Minutes() float64 {
	end := time.Now()
	if e.End != nil {
		end = *e.End
	}
	if m := end.Sub(e.Start).Minutes(); m > 0 {
		return m
	}
	return 0
}

func (e downtimeEntry) Duration() string { return singleDuration(e.Minutes()) }

// ProdDuration: Dauer in Produktionszeit.
func (e downtimeEntry) ProdDuration() string { return singleDuration(e.ProdMin) }

// Ago, Dot, RowClass: Zeile wie in der Störungsliste (wa-*-Klassen, widgets/work_board.gohtml).
// Laufende wie überfällige Störungen (roter Rand und Punkt), beendete tragen .is-done.
func (e downtimeEntry) Ago() string { return timeAgo(e.Start) }

func (e downtimeEntry) Dot() string {
	switch {
	case e.Running():
		return "d-red"
	case e.End != nil && !e.Archived:
		return "d-green"
	}
	return "d-blue"
}

func (e downtimeEntry) RowClass() string {
	switch {
	case e.Running():
		return "wa-overdue"
	case e.End != nil:
		return "is-done"
	}
	return ""
}

// OriginLabel: woher der Stillstand kommt (deutsch, die Vorlage übersetzt).
func (e downtimeEntry) OriginLabel() string {
	switch e.Origin {
	case "terminal":
		return "Anlagenterminal"
	case "sync":
		return "Abgleich"
	case "manual":
		return "Von Hand"
	}
	return e.Origin
}

// Who: wer erfasst hat (Kürzel vom Terminal, sonst der Benutzer).
func (e downtimeEntry) Who() string {
	if e.Actor != "" {
		return e.Actor
	}
	return e.CreatedBy
}

func (e downtimeEntry) StateKey() string {
	switch {
	case e.Archived:
		return "Archiviert"
	case e.End == nil:
		return "läuft"
	}
	return "Beendet"
}

func (e downtimeEntry) StateClass() string {
	switch {
	case e.Archived:
		return "b-gray"
	case e.End == nil:
		return "b-red"
	}
	return "b-green"
}

func downtimeMatch(e downtimeEntry, status string) bool {
	switch status {
	case "laufend":
		return e.Running()
	case "beendet":
		return !e.Running()
	}
	return true
}

func downtimeStatusParam(v string) string {
	if v == "laufend" || v == "beendet" {
		return v
	}
	return ""
}

const downtimeEntrySelect = `SELECT t.id::text, t.infrastructure_id::text, COALESCE(NULLIF(t.reason_name, ''), 'ohne Grund'),
		t.actor_name, COALESCE(TRIM(u.first_name || ' ' || u.last_name), ''), t.origin, t.note, t.started_at, t.ended_at, t.archived_at IS NOT NULL,
		COALESCE(t.fault_id::text, ''), t.planned
	  FROM downtimes t LEFT JOIN users u ON u.id = t.created_by`

func scanDowntimeEntry(row interface{ Scan(...any) error }) (downtimeEntry, error) {
	var e downtimeEntry
	err := row.Scan(&e.ID, &e.InfraID, &e.Reason, &e.Actor, &e.CreatedBy, &e.Origin, &e.Note, &e.Start, &e.End, &e.Archived, &e.FaultID, &e.Planned)
	return e, err
}

// downtimeEntries: die Stillstände der Anlagen ids im Zeitraum (laufende auch von davor), neueste zuerst.
func (h *Handler) downtimeEntries(ctx context.Context, ids []string, scope *deptScope, since time.Time, limit int) ([]downtimeEntry, error) {
	if h.db == nil || len(ids) == 0 {
		return nil, nil
	}
	lock, lockArgs := sightSQL(scope, "downtime", "t", 3) // Sicht wie in jeder Vorgangsliste
	rows, err := h.db.Query(ctx, downtimeEntrySelect+` WHERE t.infrastructure_id = ANY($1::uuid[])
		AND (t.started_at >= $2 OR (t.ended_at IS NULL AND t.archived_at IS NULL))`+lock+`
		ORDER BY t.started_at DESC, t.id LIMIT $3`, append([]any{ids, since, limit}, lockArgs...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []downtimeEntry
	for rows.Next() {
		e, err := scanDowntimeEntry(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	h.fillProduction(ctx, out)
	return out, nil
}

// downtimeLogos setzt das Logo des Fremdsystems bei übernommenen Stillständen; den Profilnamen (Alt-Text) bekommt nur,
// wer ihn sehen darf. Ohne angemeldete Person geschieht nichts.
func (h *Handler) downtimeLogos(ctx context.Context, uid string, es []downtimeEntry) {
	if uid == "" {
		return
	}
	var ids []string
	for _, e := range es {
		if e.Origin == recorigin.Sync {
			ids = append(ids, e.ID)
		}
	}
	if len(ids) == 0 {
		return
	}
	_, logos := h.originInfo(ctx, "downtime", ids, h.syncVisibleForUID(ctx, uid))
	for i := range es {
		es[i].Logo = logos[es[i].ID]
	}
}

// downtimeSearch: Treffer in Grund, Anlage, Kürzel bzw. Name und Notiz.
func downtimeSearch(in []downtimeEntry, q string) []downtimeEntry {
	q = strings.ToLower(strings.TrimSpace(q))
	if q == "" {
		return in
	}
	out := []downtimeEntry{}
	for _, e := range in {
		if strings.Contains(strings.ToLower(e.Reason+"\n"+e.InfraPath+"\n"+e.Actor+"\n"+e.CreatedBy+"\n"+e.Note+"\n"+e.FaultTitle), q) {
			out = append(out, e)
		}
	}
	return out
}

// downtimeLink: Adresse der Seite mit den bleibenden Filtern; "ort" (Baum) heißt hier infra.
func downtimeLink(q url.Values, report bool, extra ...string) string {
	args := []string{}
	if report {
		args = append(args, "tab", "report")
	}
	for i := 0; i+1 < len(extra); i += 2 {
		k := extra[i]
		if k == "ort" {
			k = "infra"
		}
		args = append(args, k, extra[i+1])
	}
	return labLink("/downtime", q, downtimeKeepKeys, args...)
}

type downtimeTreeInput struct {
	Places              labPlaces
	Entries             []downtimeEntry // schon nach der Suche
	Node, SelID, Status string
	Report              bool
	Query               url.Values
	Lang                string
}

// buildDowntimeTree: der Baum der Stillstände ohne Datenbank. Knoten und Wurzel bleiben in der
// Auswertung (sie filtern sie). Blätter, Status-Filter und Suche führen immer in die Liste – die
// Auswertung kennt Status und Suche nicht.
func buildDowntimeTree(in downtimeTreeInput) treeView {
	q := in.Query
	link := func(extra ...string) string { return downtimeLink(q, in.Report, extra...) }
	v := treeView{Kind: downtimeTreeKind, Base: "/downtime", Plural: tr(in.Lang, "Stillstände"), Q: strings.TrimSpace(q.Get("q")),
		ListURL: link("infra", ""), RootLabel: tr(in.Lang, "Alle Anlagen"), RootIcon: recordIcon("downtime"),
		TreeLabel: tr(in.Lang, "Stillstände"), Infra: in.Node, Selected: in.SelID, Chip: in.Status,
		Hidden: []treeParam{{"tab", "list"}, {"days", q.Get("days")}, {"work", q.Get("work")}, {"infra", in.Node},
			{"status", in.Status}, {"gruppe", q.Get("gruppe")}}}
	for _, c := range []struct{ key, label string }{{"", "Alle"}, {"laufend", "Laufend"}, {"beendet", "Beendet"}} {
		n := 0
		for _, e := range in.Entries {
			if downtimeMatch(e, c.key) {
				n++
			}
		}
		v.Chips = append(v.Chips, workChip{Key: c.key, Label: tr(in.Lang, c.label), URL: downtimeLink(q, false, "status", c.key), Count: n, Active: c.key == in.Status})
	}
	leaves := map[string][]treeLeaf{}
	var none []treeLeaf
	found := false
	for _, e := range in.Entries {
		if !downtimeMatch(e, in.Status) {
			continue
		}
		node := in.Places.orderNode(e.InfraID)
		l := treeLeaf{ID: e.ID, Title: e.Reason, Icon: recordIcon("downtime"), IconTone: "muted",
			Note: e.StartText() + " · " + e.Duration(), URL: downtimeLink(q, false, "infra", node, "open", e.ID),
			StatusLabel: tr(in.Lang, e.StateKey())}
		if e.Running() {
			l.StatusTone = "warn"
		}
		found = found || e.ID == in.SelID
		if node == labNodeNone {
			none = append(none, l)
		} else {
			leaves[node] = append(leaves[node], l)
		}
	}
	labAssemble(&v, labTreeInput{Places: in.Places, Node: in.Node, SelID: in.SelID, Lang: in.Lang}, leaves, none, found, link)
	v.Summary = countLine(in.Lang, v.Total, "Stillstand", "%d Stillstände")
	return v
}

// downtimeViewMode: was am Handy zuerst zu sehen ist (tree | list).
func downtimeViewMode(q url.Values) string {
	for _, k := range []string{"open", "tab", "days", "work", "infra", "status", "q", "gruppe"} {
		if q.Get(k) != "" {
			return "list"
		}
	}
	return "tree"
}

// downtimePlaces: Anlagen für Baum, Gruppen und Pfade, wie die Person sie lesen darf.
func (h *Handler) downtimePlaces(r *http.Request) (labPlaces, error) {
	p := labPlaces{Depts: map[string]string{}}
	nodes, err := h.infraTreeForErr(r)
	if err != nil {
		componentLog("stillstand").Error().Err(err).Msg("stillstand-baum: anlagen")
	}
	sight, serr := h.stockScopeFor(r, permDowntimeView, permDowntimeEdit)
	if serr != nil {
		componentLog("stillstand").Error().Err(serr).Msg("stillstand-baum: abteilungen")
		sight, err = stockScope{}, serr
	}
	p.Infra, p.Path, p.Hidden = h.infraPlacesWith(r.Context(), "stillstand", sight, nodes, nil)
	return p, err
}

// ── Rechte und Menüband ─────────────────────────────────

// downtimeFrameFor: Rahmendaten; e = gewählter Stillstand (nil = keiner).
func (h *Handler) downtimeFrameFor(r *http.Request, lang, page string, e *downtimeEntry) *downtimeFrame {
	f := &downtimeFrame{Page: page, Query: r.URL.Query(), Grouped: r.URL.Query().Get("gruppe") != "keine"}
	f.Catalog = workAct{OK: true}
	if f.Archive = (workAct{OK: true}); !h.coreMay(r, permDowntimeEdit) {
		f.Archive = workAct{Why: permWhy(lang, h.workPermLabels(r)(permDowntimeEdit), false, nil)}
	}
	if e == nil {
		pick := workAct{Why: tr(lang, "Erst einen Stillstand wählen – in der Liste oder links im Baum.")}
		f.Plant, f.Reopen, f.End = pick, pick, pick
		return f
	}
	f.InfraID, f.Plant = e.InfraID, workAct{OK: true}
	switch {
	case !e.Running():
		f.End = workAct{Why: tr(lang, "Der Stillstand läuft nicht mehr.")}
	case !h.hasPermRec(r, permDowntimeEdit, "downtime", e.ID):
		f.End = workAct{Why: permWhy(lang, h.workPermLabels(r)(permDowntimeEdit), false, nil)}
	default:
		f.End, f.EndArg = workAct{OK: true}, "/downtime/"+url.PathEscape(e.ID)+"/end"
	}
	switch {
	case !e.Archived:
		f.Reopen = workAct{Why: tr(lang, "Der Stillstand ist nicht archiviert.")}
	case !h.mayReopen(r, "downtime", e.ID):
		f.Reopen = workAct{Why: permWhy(lang, h.workPermLabels(r)("downtime.reopen"), false, nil)}
	default:
		f.Reopen, f.ReopenArg = workAct{OK: true}, reopenURL("downtime", e.ID)
	}
	return f
}

func attachDowntimeFrame(b *BaseData, f *downtimeFrame) {
	b.Downtime = f
	b.Settings = nil // nie zwei Bäume (settings_frame.go)
	b.Ribbon = ribbonFor(b)
}

// downtimeRecordGroup: die Tasten zum gewählten Stillstand (auch für die Kurzansicht).
func downtimeRecordGroup(b *BaseData) ribbonGroup {
	f := b.Downtime
	l := func(s string) string { return tr(b.Lang, s) }
	plant := ribbonItem{Key: "downtime-plant", Label: l("Anlage öffnen"), Icon: "ti-building-factory-2"}
	if f.Plant.OK && f.InfraID != "" {
		plant.Href = "/infrastructure/" + url.PathEscape(f.InfraID) + "?tab=records"
	}
	reopen := ribbonItem{Key: "rec-reopen", Label: l("Aus dem Archiv zurückholen"), Icon: "ti-restore"}
	if f.Reopen.OK {
		reopen.Action, reopen.Arg = "rec-reopen", f.ReopenArg
	}
	end := ribbonItem{Key: "downtime-end", Label: l("Stillstand beenden"), Icon: "ti-player-stop"}
	if f.End.OK {
		end.Action, end.Arg, end.Confirm = "rec-end", f.EndArg, l("Diesen Stillstand jetzt beenden?")
	}
	return ribbonGroup{Label: l(downtimeBandGroup), Items: []ribbonItem{stockGate(b.Lang, end, f.End), stockGate(b.Lang, plant, f.Plant), stockGate(b.Lang, reopen, f.Reopen)}}
}

// DowntimeEndWeb: POST /downtime/{id}/end – einen laufenden Stillstand von Hand beenden (Menüband).
// Recht: downtime.edit an der Anlage (Gate-Regel); Sicht wie die Kurzansicht, fremde/gesperrte Anlagen = 404.
func (h *Handler) DowntimeEndWeb(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	e, err := h.downtimeVisible(r, id)
	if err != nil {
		if errors.Is(err, errFeedNotFound) {
			http.NotFound(w, r)
			return
		}
		componentLog("stillstand").Error().Err(err).Msg("beenden: anlagen")
		http.Error(w, "Die Daten konnten nicht geladen werden.", http.StatusInternalServerError)
		return
	}
	back := "/downtime?open=" + url.QueryEscape(id)
	if !h.hasPermRec(r, permDowntimeEdit, "downtime", id) {
		http.Redirect(w, r, back+"&err="+url.QueryEscape("Dafür fehlt das Recht."), http.StatusSeeOther)
		return
	}
	u := getUser(r)
	if u == nil || h.db == nil {
		http.Error(w, "Nicht angemeldet.", http.StatusUnauthorized)
		return
	}
	tag, err := h.db.Exec(r.Context(), `UPDATE downtimes SET ended_at = GREATEST(now(), started_at + interval '1 second'), ended_by = $2::uuid
		WHERE id = $1::uuid AND ended_at IS NULL AND archived_at IS NULL`, e.ID, u.ID)
	switch {
	case err != nil:
		componentLog("stillstand").Error().Err(err).Msg("stillstand beenden")
		http.Redirect(w, r, back+"&err="+url.QueryEscape("Das hat nicht geklappt – bitte noch einmal versuchen."), http.StatusSeeOther)
	case tag.RowsAffected() == 0:
		http.Redirect(w, r, back+"&err="+url.QueryEscape("Der Stillstand läuft nicht mehr."), http.StatusSeeOther)
	default:
		http.Redirect(w, r, back, http.StatusSeeOther)
	}
}

func downtimePageActs(b *BaseData) pageActs {
	f := b.Downtime
	l := func(s string) string { return tr(b.Lang, s) }
	a := pageActs{Std: defaultStd(b, tplListe)}
	a.Std.Item[stdNew] = stdItem{Why: l("Stillstände entstehen am Anlagenterminal oder aus dem Abgleich.")}
	if f.Page == "list" {
		a.Band = append(a.Band, downtimeRecordGroup(b))
	}
	views := []ribbonItem{
		{Key: "view-items", Label: l("Liste"), Icon: "ti-list-details", Href: downtimeLink(f.Query, false), On: f.Page == "list"},
		{Key: "view-report", Label: l("Auswertung"), Icon: "ti-chart-bar", Href: downtimeLink(f.Query, true), On: f.Page == "report"},
	}
	if f.Page == "list" {
		views = append(views, listGroupingGroup(b, "/downtime", f.Grouped).Items...)
	}
	a.Band = append(a.Band, ribbonGroup{Label: l("Ansichten"), Items: views})
	a.Band = append(a.Band, ribbonGroup{Label: l("Verwalten"), Items: []ribbonItem{
		stockGate(b.Lang, ribbonItem{Key: "downtime-catalog", Label: l("Stillstandsgründe"), Icon: "ti-list", Href: "/infrastructure#downtime-catalog"}, f.Catalog),
		stockGate(b.Lang, ribbonItem{Key: "downtime-archive", Label: l("Archivfrist"), Icon: "ti-archive", Href: downtimeArchiveHref(f.Archive)}, f.Archive),
	}})
	export := ""
	if f.Page == "list" {
		export = listURL("/downtime", f.Query, map[string]string{"export": "csv", "tab": "", "open": ""})
	}
	a.Band = append(a.Band, listBandGroup(b, export))
	return a
}

func downtimeArchiveHref(a workAct) string {
	if !a.OK {
		return ""
	}
	return "/core/settings?abschnitt=stillstaende#downtime"
}

// ── Liste, Export, Kurzansicht ──────────────────────────

func downtimeCSV(w http.ResponseWriter, entries []downtimeEntry, lang string) {
	head := []string{tr(lang, "Anlage"), tr(lang, "Grund"), tr(lang, "Beginn"), tr(lang, "Ende"), tr(lang, "Produktionszeit (Minuten)"), tr(lang, "Dauer (Minuten)"),
		tr(lang, "Status"), tr(lang, "Erfasst von"), tr(lang, "Herkunft"), tr(lang, "Notiz"), tr(lang, "Störung"), tr(lang, "Art")}
	rows := make([][]string, 0, len(entries))
	for _, e := range entries {
		art := tr(lang, "ungeplant")
		if e.Planned {
			art = tr(lang, "geplant")
		}
		prod := ""
		if e.HasProd {
			prod = fmt.Sprint(int(e.ProdMin + 0.5))
		}
		rows = append(rows, []string{e.InfraPath, e.Reason, e.StartText(), e.EndText(), prod, fmt.Sprint(int(e.Minutes() + 0.5)),
			tr(lang, e.StateKey()), e.Who(), tr(lang, e.OriginLabel()), e.Note, e.FaultTitle, art})
	}
	writeListCSV(w, "stillstaende_"+listToday().Format("2006-01-02")+".csv", head, rows)
}

type downtimeBriefData struct {
	E      downtimeEntry
	Lang   string
	Groups []ribbonGroup
}

// Language: für Fragmente (renderFragment).
func (b downtimeBriefData) Language() string { return b.Lang }

// downtimeVisible: der Stillstand, wenn die Person ihn sehen darf (Ansichtsrecht in der Abteilung
// oder beteiligt, Bau-Sperre). Fremd, gesperrt oder unbekannt: errFeedNotFound (404, nie ein Inhalt). Gemeinsam für Kurzansicht und Lesebereich (feed_more.go).
func (h *Handler) downtimeVisible(r *http.Request, id string) (downtimeEntry, error) {
	if !bareUUIDRe.MatchString(id) || h.db == nil {
		return downtimeEntry{}, errFeedNotFound
	}
	ctx := r.Context()
	scope := h.requestScope(r)
	lock, lockArgs := sightSQL(scope, "downtime", "t", 1)
	e, err := scanDowntimeEntry(h.db.QueryRow(ctx, downtimeEntrySelect+` WHERE t.id = $1::uuid`+lock, append([]any{id}, lockArgs...)...))
	if err != nil {
		return downtimeEntry{}, errFeedNotFound
	}
	gi, err := h.loadGlobalInfra(ctx)
	if err != nil {
		return downtimeEntry{}, err
	}
	gi.withoutBlocked(scope)
	u := getUser(r)
	if n, ok := gi.nodes[e.InfraID]; !ok || !n.Visible || h.rbac == nil || u == nil {
		return downtimeEntry{}, errFeedNotFound
	}
	one := []downtimeEntry{e}
	h.fillProduction(ctx, one)
	return one[0], nil
}

// DowntimeBriefWeb: GET /downtime/{id}/brief – Kurzansicht unter der Zeile (nur neuer Rahmen).
// Fremde oder gesperrte Anlagen: 404 wie ein unbekannter Stillstand.
func (h *Handler) DowntimeBriefWeb(w http.ResponseWriter, r *http.Request) {
	if !h.seesArea(r, "downtime") {
		setupDenied(w, r)
		return
	}
	id := chi.URLParam(r, "id")
	e, err := h.downtimeVisible(r, id)
	if err != nil {
		if errors.Is(err, errFeedNotFound) {
			http.NotFound(w, r)
			return
		}
		componentLog("stillstand").Error().Err(err).Msg("kurzansicht: anlagen")
		http.Error(w, "Die Daten konnten nicht geladen werden.", http.StatusInternalServerError)
		return
	}
	b := h.baseData(r, "downtime", "Stillstände", "Stillstände")
	places, perr := h.downtimePlaces(r)
	if perr != nil {
		componentLog("stillstand").Warn().Err(perr).Msg("kurzansicht: pfad")
	}
	e.InfraPath = places.shownPaths(b.Lang)[e.InfraID]
	one := []downtimeEntry{e}
	h.downtimeLinkFaults(r, one)
	h.downtimeLogos(r.Context(), getUser(r).ID, one)
	e = one[0]
	d := downtimeBriefData{E: e, Lang: b.Lang}
	if b.NewFrame {
		b.Downtime = h.downtimeFrameFor(r, b.Lang, "list", &e)
		d.Groups = []ribbonGroup{downtimeRecordGroup(&b)}
	}
	w.Header().Set("Cache-Control", "no-store")
	h.renderFragment(w, "downtime-brief", d)
}
