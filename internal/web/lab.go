package web

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/lab"
	"pdh/internal/core/stockscope"
)

// Labor (0.82.140, Entwurf 2026-12-09-labor-design), Teil 1: Prüfpläne, Prüfaufträge LA-00001 …,
// Werte je Stück und Merkmal, Bewertung (auch mit Vier-Augen-Freigabe) und PDF-Protokoll.
// Diese Datei: Rechte, Zustände, Laden und die Liste. Weitere Teile:
//
//	lab_orders.go    Auftrag anlegen, Detailseite, Kurzansicht, Bewerten/Freigeben, Löschen
//	lab_values.go    Werte erfassen (von Hand), Import aus CSV/Excel, Rechnen und Grenzen
//	lab_plans.go     Prüfpläne
//	lab_protocol.go  PDF-Protokoll, Ablage am Auftrag und auf dem Netzlaufwerk
//	lab_palette.go   Strg+K
//
// Die Abteilung eines Auftrags ist die seiner Anlage, die eines Plans die eigene, sonst die seiner Anlage;
// ohne Abteilung sieht ihn jeder mit dem Recht. Teil 2 (0.82.537) steht in lab_flow.go (Antrag, Anforderung der
// Probe), lab_trigger.go (Auslöser), lab_conn.go (Werte aus Verbindungen) und lab_nok.go (Folgen bei n.i.O.).

const (
	labOrderRef = "lab_order"
	labPlanRef  = "lab_plan"
	// labNoDept: Platzhalter-Abteilung für Pläne und Aufträge ohne jede Abteilung. Keine echte Abteilung kennt sie,
	// deshalb gilt dafür nur ein Recht „überall“ (nie die Regel „ohne Abteilung sieht jeder mit Abteilungsrecht“).
	labNoDept = "00000000-0000-0000-0000-000000000000"
	// refLabOrder: Anhänge (Protokolle) eines Auftrags – privat, nur über /lab/{id}/files
	refLabOrder = "lab_order"

	permLabView    = "lab.view"
	permLabRequest = "lab.request"
	permLabTest    = "lab.test"
	permLabRelease = "lab.release"
	permLabEdit    = "lab.edit"
	permLabAdmin   = "lab.admin"

	labShowLimit = 500
	labCSVLimit  = 20000
)

// Zustände eines Auftrags (Spalte status) und ihre Beschriftung.
var labStatusLabels = map[string]string{
	"applied": "Beantragt", "requested": "Probe angefordert", "delivered": "Probe geliefert",
	"in_test": "In Prüfung", "review": "Zur Freigabe", "done": "Bewertet", "rejected": "Abgelehnt",
}

var labStatusClass = map[string]string{
	"applied": "b-gray", "requested": "b-blue", "delivered": "b-blue", "in_test": "b-blue",
	"review": "b-amber", "done": "b-green", "rejected": "b-gray",
}

var labResultLabels = map[string]string{"ok": "i.O.", "nok": "n.i.O."}

var labModeLabels = map[string]string{
	lab.ModeEach:  "Jedes Stück i.O.",
	lab.ModeMean:  "Mittelwert gegen Grenzen",
	lab.ModeStats: "Statistik (s, Cp, Cpk)",
}

var labKindLabels = map[string]string{
	lab.KindMeasure: "Messwert", lab.KindCalc: "Berechnet", lab.KindPassFail: "i.O./n.i.O.", lab.KindText: "Text",
}

// labEditable: in diesen Zuständen dürfen Werte erfasst werden.
func labEditable(status string) bool { return status == "in_test" || status == "delivered" }

// labOrderRec: ein Prüfauftrag mit den Namen, die Liste und Detail zeigen.
type labOrderRec struct {
	ID, Number, Title, PlanID, PlanName           string
	InfraID, InfraPath, InfraName, Charge, Status string
	Result, ProposedResult                        string
	Pieces                                        int
	DueOn                                         *time.Time
	FourEyes                                      bool
	EvalMode                                      string
	MinCpk                                        float64
	ProposedByID, ProposedBy                      string
	ProposedAt                                    *time.Time
	EvaluatedByID, EvaluatedBy                    string
	EvaluatedAt                                   *time.Time
	RejectReason, Note, TicketID, CreatedByID     string
	DriveID, DriveSub                             string
	StatusLabel, StatusClass, ResultLabel         string
	URLSel                                        string
	Selected                                      bool
	Frame                                         bool // Zeile im neuen Rahmen (klappt die Kurzansicht auf)
}

// Rev: Fassung des Vorschlags für die Freigabe-Formulare.
func (o labOrderRec) Rev() string { return labRev(o.ProposedAt) }

func (o labOrderRec) DueText() string       { return fmtDay(o.DueOn) }
func (o labOrderRec) ModeLabel() string     { return labModeLabels[o.EvalMode] }
func (o labOrderRec) ProposedText() string  { return fmtStamp(o.ProposedAt) }
func (o labOrderRec) EvaluatedText() string { return fmtStamp(o.EvaluatedAt) }
func (o labOrderRec) Overdue() bool {
	return o.DueOn != nil && o.Status != "done" && o.Status != "rejected" && o.DueOn.Before(gaugeToday())
}

func fmtStamp(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.In(workLocation).Format("02.01.2006 15:04")
}

// labSelect: Spalten und Verknüpfungen für Liste, Detail, Protokoll und Strg+K.
const labSelect = `SELECT o.id::text, o.number, o.title, COALESCE(o.plan_id::text, ''), o.plan_name,
		COALESCE(o.infrastructure_id::text, ''), o.charge, o.status, COALESCE(o.result, ''), COALESCE(o.proposed_result, ''),
		o.pieces, o.due_on, o.four_eyes, o.eval_mode, o.min_cpk,
		COALESCE(o.proposed_by::text, ''), COALESCE(TRIM(pu.first_name || ' ' || pu.last_name), ''), o.proposed_at,
		COALESCE(o.evaluated_by::text, ''), COALESCE(TRIM(eu.first_name || ' ' || eu.last_name), ''), o.evaluated_at,
		o.reject_reason, o.note, COALESCE(o.ticket_id::text, ''), COALESCE(o.drive_id::text, ''), o.drive_subfolder,
		COALESCE(o.created_by::text, '')
	FROM lab_orders o
	LEFT JOIN users pu ON pu.id = o.proposed_by
	LEFT JOIN users eu ON eu.id = o.evaluated_by`

func scanLabOrder(row pgxRowScanner) (labOrderRec, error) {
	var o labOrderRec
	err := row.Scan(&o.ID, &o.Number, &o.Title, &o.PlanID, &o.PlanName, &o.InfraID, &o.Charge, &o.Status, &o.Result, &o.ProposedResult,
		&o.Pieces, &o.DueOn, &o.FourEyes, &o.EvalMode, &o.MinCpk,
		&o.ProposedByID, &o.ProposedBy, &o.ProposedAt, &o.EvaluatedByID, &o.EvaluatedBy, &o.EvaluatedAt,
		&o.RejectReason, &o.Note, &o.TicketID, &o.DriveID, &o.DriveSub, &o.CreatedByID)
	if err != nil {
		return o, err
	}
	o.StatusLabel, o.StatusClass = labStatusLabels[o.Status], labStatusClass[o.Status]
	o.ResultLabel = labResultLabels[o.Result]
	if o.Status == "done" && o.Result == "nok" {
		o.StatusClass = "b-red"
	}
	return o, nil
}

// labOrderVisibleSQL: Bedingung „Auftrag alias ist sichtbar“ für den Platzhalter $p (Wert:
// Sight.Arg()). nil = überall, leer = nichts, sonst Aufträge, deren beim Anlegen festgehaltene
// Abteilung (dept_ids) in $p liegt. Ein Auftrag ohne Abteilung sieht nur, wer das Recht überall hat;
// die spätere Abteilung der Anlage zählt nie.
func labOrderVisibleSQL(alias string, p int) string {
	ph := "$" + strconv.Itoa(p) + "::uuid[]"
	return `(` + ph + ` IS NULL OR (cardinality(` + ph + `) > 0 AND ` + alias + `.dept_ids && ` + ph + `))`
}

// labPlanVisibleSQL: wie labOrderVisibleSQL für einen Plan.
func labPlanVisibleSQL(alias string, p int) string {
	return labOrderVisibleSQL(alias, p)
}

// labSight: wo die Person Prüfungen sieht (lab.view samt Bereichsadministrator).
func (h *Handler) labSight(r *http.Request) (stockscope.Sight, error) {
	return h.stockScopeFor(r, permLabView)
}

// labCan: Recht für genau diesen Auftrag (Abteilung beachtet).
func (h *Handler) labCan(r *http.Request, perm, id string) bool {
	return h.hasPermRec(r, perm, labOrderRef, id)
}

// labFilter: die gelesene Auswahl der Liste.
type labFilter struct {
	tab, q, infra, sel string
	infraIDs           []string
	nodeIDs            []string // gewählter Knoten des Baums (?ort=, nur neuer Rahmen); nil = keiner
	sight              stockscope.Sight
	lock               *deptScope // Anlagen im Bau (nur der Sperrteil), nil = keine
}

// labLockScope: Anlagen im Bau, an denen die Person keine Prüfaufträge sieht (wie bei den anderen Vorgängen).
func (h *Handler) labLockScope(r *http.Request) *deptScope {
	cs := h.constructionSight(r)
	if !cs.Active() {
		return nil
	}
	return &deptScope{All: true, Blocked: idList(cs.Blocked), Broken: cs.Broken}
}

// labTabDef: New = nur im neuen Rahmen.
type labTabDef struct {
	Key, Label, Icon, Cond string
	New                    bool
}

var labTabDefs = []labTabDef{
	{"", "Alle", "ti-list", `true`, false},
	{"offen", "Offen", "ti-flask", `o.status NOT IN ('done', 'rejected')`, false},
	{"antrag", "Anträge", "ti-send", `o.status = 'applied'`, true},
	{"probe", "Probe angefordert", "ti-package-import", `o.status = 'requested'`, true},
	{"freigabe", "Zur Freigabe", "ti-user-check", `o.status = 'review'`, false},
	{"ok", "i.O.", "ti-circle-check", `o.status = 'done' AND o.result = 'ok'`, false},
	{"nok", "n.i.O.", "ti-alert-triangle", `o.status = 'done' AND o.result = 'nok'`, false},
}

func labFilterFrom(q url.Values, nodes []InfraNodeView) labFilter {
	f := labFilter{tab: q.Get("tab"), q: strings.TrimSpace(q.Get("q"))}
	if r := []rune(f.q); len(r) > 100 {
		f.q = string(r[:100])
	}
	known := f.tab == ""
	for _, d := range labTabDefs {
		known = known || d.Key == f.tab
	}
	if !known {
		f.tab = ""
	}
	if v := q.Get("anlage"); isUUIDString(v) {
		f.infra = v
		for id := range infraSubtreeIDs(nodes, v) {
			f.infraIDs = append(f.infraIDs, id)
		}
	}
	if v := q.Get("sel"); isUUIDString(v) {
		f.sel = v
	}
	return f
}

// where: Bedingungen samt Argumenten ($1 = Sicht); withTab = Reiter mitrechnen.
func (f labFilter) where(withTab bool) (string, []any) {
	args := []any{f.sight.Arg()}
	conds := []string{labOrderVisibleSQL("o", 1)}
	add := func(c string, v any) {
		args = append(args, v)
		conds = append(conds, strings.ReplaceAll(c, "$?", "$"+strconv.Itoa(len(args))))
	}
	if withTab {
		for _, d := range labTabDefs {
			if d.Key == f.tab {
				conds = append(conds, "("+d.Cond+")")
			}
		}
	}
	if f.q != "" {
		add(`(o.number ILIKE $? OR o.title ILIKE $? OR o.plan_name ILIKE $? OR o.charge ILIKE $?)`, "%"+escapeLike(f.q)+"%")
	}
	if len(f.infraIDs) > 0 {
		add("o.infrastructure_id = ANY($?::uuid[])", f.infraIDs)
	}
	if f.nodeIDs != nil {
		add("o.id = ANY($?::uuid[])", f.nodeIDs)
	}
	if c, a := sightLockCond(f.lock, "o", len(args)); c != "" {
		conds = append(conds, c)
		args = append(args, a...)
	}
	return " WHERE " + strings.Join(conds, " AND "), args
}

func (h *Handler) loadLabOrders(ctx context.Context, f labFilter, limit int) ([]labOrderRec, error) {
	where, args := f.where(true)
	rows, err := h.db.Query(ctx, labSelect+where+` ORDER BY o.created_at DESC, o.number DESC LIMIT `+strconv.Itoa(limit), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []labOrderRec
	for rows.Next() {
		o, err := scanLabOrder(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// loadLabOrder: ein Auftrag (ohne Sichtprüfung – die macht der Aufrufer mit hasPermRec).
func (h *Handler) loadLabOrder(ctx context.Context, id string) (labOrderRec, error) {
	return scanLabOrder(h.db.QueryRow(ctx, labSelect+` WHERE o.id = $1::uuid`, id))
}

// loadLabOrderTx: wie loadLabOrder, aber innerhalb der Transaktion tx (sieht deren Sperre und Stand).
func loadLabOrderTx(ctx context.Context, tx pgx.Tx, id string) (labOrderRec, error) {
	return scanLabOrder(tx.QueryRow(ctx, labSelect+` WHERE o.id = $1::uuid`, id))
}

func (h *Handler) labTabs(ctx context.Context, f labFilter, q url.Values, newFrame bool) []ListTab {
	where, args := f.where(false)
	parts := make([]string, 0, len(labTabDefs))
	for _, d := range labTabDefs {
		parts = append(parts, "COUNT(*) FILTER (WHERE "+d.Cond+")")
	}
	counts := make([]int, len(parts))
	dest := make([]any, len(parts))
	for i := range counts {
		dest[i] = &counts[i]
	}
	if err := h.db.QueryRow(ctx, `SELECT `+strings.Join(parts, ", ")+` FROM lab_orders o`+where, args...).Scan(dest...); err != nil {
		componentLog("labor").Warn().Err(err).Msg("labor zählen")
	}
	clean := url.Values{}
	for k, v := range q {
		if k != "tab" && k != "sel" && k != "export" {
			clean[k] = v
		}
	}
	tabs := make([]ListTab, 0, len(labTabDefs))
	for i, d := range labTabDefs {
		if d.New && !newFrame {
			continue
		}
		tabs = append(tabs, ListTab{Key: d.Key, Label: d.Label, Icon: d.Icon, URL: listURL("/lab", clean, map[string]string{"tab": d.Key}), Count: counts[i], Active: f.tab == d.Key})
	}
	return tabs
}

// LabData: Seite „Prüfaufträge“.
type LabData struct {
	BaseData
	Rows                []labOrderRec
	Groups              []listGroup[labOrderRec]
	Grouped             bool
	Tabs                []ListTab
	Search, Infra       string
	InfraLabel          string
	Sel                 *labOrderRec
	SelBrief            *labBrief
	CanCreate           bool
	Shown, Limit        int
	Capped              bool
	ExportURL, ResetURL string
	BaseURL             string
	Error, Msg          string
	Tools               listTools
	Node, NodeLabel     string // gewählter Knoten des Baums (?ort=)
}

// labBrief: Kurzansicht (Aside der Liste, /lab/{id}/brief) mit den erlaubten Aktionen.
type labBrief struct {
	O                   labOrderRec
	Lang                string
	CanTest, CanRelease bool
	Missing             int
	Features            int
	Filled              int
	Frame, OnDetail     bool          // neuer Rahmen: keine Knöpfe, die stehen im Menüband
	Groups              []ribbonGroup // Menüband für die aufgeklappte Zeile
}

// Language: für Fragmente (renderFragment).
func (b labBrief) Language() string { return b.Lang }

// LabPage: GET /lab – Liste mit Reitern, Gruppen nach Anlage und Kurzansicht.
func (h *Handler) LabPage(w http.ResponseWriter, r *http.Request) {
	if !h.hasPerm(r, permLabView) {
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return
	}
	if h.db == nil {
		http.Error(w, "Keine Datenbank", http.StatusServiceUnavailable)
		return
	}
	ctx, q := r.Context(), r.URL.Query()
	nodes := h.infraTreeFor(r)
	f := labFilterFrom(q, nodes)
	sight, err := h.labSight(r)
	if err != nil {
		componentLog("labor").Error().Err(err).Msg("abteilungen für labor")
		http.Error(w, "Die Daten konnten nicht geladen werden.", http.StatusInternalServerError)
		return
	}
	f.sight = sight
	f.lock = h.labLockScope(r)
	paths := infraPathByID(nodes)

	// Neuer Rahmen (lab_tree.go): Baum links nach Anlage; Anlagen ohne Zugang erscheinen ohne Namen,
	// auch in Liste, Gruppen und Export.
	bd := h.baseData(r, "lab", "Prüfaufträge", "Labor")
	if id := q.Get("sel"); bd.NewFrame && bareUUIDRe.MatchString(id) && q.Get("open") == "" && q.Get("export") == "" {
		v := r.URL.Query()
		v.Del("sel")
		v.Set("open", id)
		http.Redirect(w, r, "/lab?"+v.Encode(), http.StatusSeeOther)
		return
	}
	var places labPlaces
	var treeRows []labOrderRec
	var filled map[string]int
	node, nodeLabel := "", ""
	treeFailed := false
	if bd.NewFrame {
		places = h.labPlacesFor(ctx, sight, nodes)
		if treeRows, filled, err = h.labTreeOrderRows(ctx, f); err != nil {
			componentLog("labor").Error().Err(err).Msg("labor-baum laden")
			treeFailed = true
		}
		if node = labNodeParam(q.Get("ort")); node != "" {
			f.nodeIDs = places.orderIDsUnder(node, treeRows, bd.Lang)
			for _, n := range places.flatNodes(bd.Lang) {
				if n.ID == node {
					nodeLabel = n.Path
				}
			}
			if node == labNodeNone {
				nodeLabel = tr(bd.Lang, "Ohne Anlage")
			}
		}
		paths = places.shownPaths(bd.Lang)
	}
	fill := func(o *labOrderRec) {
		o.Frame = bd.NewFrame
		o.InfraPath = paths[o.InfraID]
		o.InfraName = o.InfraPath
		if i := strings.LastIndex(o.InfraPath, " › "); i >= 0 {
			o.InfraName = o.InfraPath[i+len(" › "):]
		}
	}

	if q.Get("export") == "csv" {
		if treeFailed { // sonst eine leere Datei: der Ortsfilter kommt aus dem Baum
			http.Error(w, "Die Daten konnten nicht geladen werden.", http.StatusInternalServerError)
			return
		}
		rows, err := h.loadLabOrders(ctx, f, labCSVLimit+1)
		if err != nil {
			componentLog("labor").Error().Err(err).Msg("prüfaufträge exportieren")
			http.Error(w, "Die Daten konnten nicht geladen werden.", http.StatusInternalServerError)
			return
		}
		if len(rows) > labCSVLimit || (node != "" && len(treeRows) >= labCSVLimit) {
			http.Error(w, fmt.Sprintf("Mehr als %d Prüfaufträge – bitte den Filter enger stellen und erneut exportieren.", labCSVLimit), http.StatusRequestEntityTooLarge)
			return
		}
		recs := make([][]string, 0, len(rows))
		for _, o := range rows {
			fill(&o)
			recs = append(recs, []string{o.Number, o.Title, o.PlanName, o.InfraPath, o.Charge, strconv.Itoa(o.Pieces), o.StatusLabel, o.ResultLabel, o.DueText()})
		}
		writeListCSV(w, "pruefauftraege_"+gaugeToday().Format("2006-01-02")+".csv",
			[]string{"Nummer", "Bezeichnung", "Prüfplan", "Anlage", "Charge", "Stücke", "Zustand", "Ergebnis", "Fällig"}, recs)
		return
	}

	d := LabData{
		BaseData: bd, Node: node, NodeLabel: nodeLabel,
		Grouped: q.Get("gruppe") != "keine",
		Search:  f.q, Infra: f.infra, Limit: labShowLimit, BaseURL: "/lab", ResetURL: "/lab",
		CanCreate: h.hasPerm(r, permLabTest), Msg: q.Get("msg"),
	}
	d.InfraLabel = workInfraLabel(nodes, f.infra, nil)
	if bd.NewFrame {
		d.InfraLabel = paths[f.infra]
	}
	d.ExportURL = listURL(d.BaseURL, q, map[string]string{"export": "csv", "sel": ""})
	d.Tabs = h.labTabs(ctx, f, q, bd.NewFrame)
	rows, err := h.loadLabOrders(ctx, f, labShowLimit+1)
	if err != nil {
		componentLog("labor").Error().Err(err).Msg("prüfaufträge laden")
		d.Error = "Die Prüfaufträge konnten nicht geladen werden."
	}
	if treeFailed { // ohne Baum ist auch der Ortsfilter leer: nicht als leere Liste ausgeben
		d.Error = "Die Prüfaufträge konnten nicht geladen werden."
	}
	if len(rows) > labShowLimit {
		rows, d.Capped = rows[:labShowLimit], true
	}
	for i := range rows {
		fill(&rows[i])
		rows[i].URLSel = listURL(d.BaseURL, q, map[string]string{"sel": rows[i].ID}) + "#gl-detail"
		if rows[i].ID == f.sel && !bd.NewFrame {
			rows[i].Selected = true
		}
	}
	d.Rows, d.Shown = rows, len(rows)
	if f.sel != "" && !bd.NewFrame && h.labCan(r, permLabView, f.sel) {
		if o, err := h.loadLabOrder(ctx, f.sel); err == nil {
			fill(&o)
			d.Sel = &o
			d.SelBrief = h.labBriefFor(r, o)
		}
	}
	info := fmt.Sprintf(tr(d.Lang, "%d Prüfaufträge"), d.Shown)
	if d.Capped {
		info += " · " + fmt.Sprintf(tr(d.Lang, "es werden die ersten %d gezeigt – Filter enger stellen oder exportieren"), labShowLimit)
	}
	d.Tools = listToolsFor(&d.BaseData, d.BaseURL, q, d.Grouped, true, d.ExportURL, info)
	if d.Grouped {
		param := "anlage"
		if bd.NewFrame { // Gruppen wie der Baum
			param = "ort"
			d.Groups = labGroups(places, rows, func(o labOrderRec) string { return places.orderNode(o.InfraID) }, d.Lang)
		} else {
			d.Groups = groupRowsByInfra(rows, func(o labOrderRec) (string, string) { return o.InfraID, o.InfraName }, nodes)
		}
		for i := range d.Groups {
			if k := d.Groups[i].Key; k != "" {
				d.Groups[i].URL = listURL(d.BaseURL, q, map[string]string{param: k, "sel": "", "open": ""})
			}
		}
	}
	if bd.NewFrame {
		// aufgeklappte Zeile (?open=): nur eine Zeile der Liste, also sichtbar
		open := ""
		if id := q.Get("open"); bareUUIDRe.MatchString(id) && q.Get("embed") != "1" {
			for i := range rows {
				if rows[i].ID == id {
					open = id
				}
			}
		}
		// Das Band bleibt ohne Auswahl: die Tasten der aufgeklappten Zeile liefert die Kurzansicht, und
		// pdh-tree.js stellt beim Zuklappen oder Ladefehler diesen Ausgangszustand wieder her.
		fr := h.labOrderFrame(r, d.Lang, "list", nil)
		if q.Get("embed") != "1" {
			tq := url.Values{}
			for k, v := range q {
				tq[k] = v
			}
			tq.Set("tab", f.tab)
			tq.Set("q", f.q)
			v := buildLabOrderTree(labTreeInput{Places: places, Orders: treeRows, Filled: filled, Tab: f.tab, Node: node, SelID: open, Query: tq, Lang: d.Lang})
			v.View = "tree"
			for _, k := range []string{"ort", "open", "q", "tab", "anlage"} {
				if q.Get(k) != "" {
					v.View = "list"
				}
			}
			if treeFailed {
				labTreeFailed(&v, d.Lang)
			}
			fr.Tree = &v
		}
		attachLabFrame(&d.BaseData, fr)
	}
	h.render(w, "lab", d)
}
