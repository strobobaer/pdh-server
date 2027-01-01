package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
)

// Labor im neuen Rahmen (Baum und Detail wie beim Material und bei den Messmitteln, 0.82.155; Entwürfe
// 2026-12-01-seitenaufbau-baum-detail und 2026-12-09-labor): links der Baum – Prüfaufträge nach ihrer
// Anlage, Prüfpläne nach ihrer Anlage, ohne Anlage nach ihrer Abteilung –, dazu „Anlage ohne Zugang“
// und „Ohne Anlage“. Gemeinsamer Kern: assembleTree (tree_frame.go), Vorlage work-tree, Bedienung
// pdh-tree.js. Der klassische Rahmen bekommt nichts davon (BaseData.Lab bleibt nil).
//
// Sicht: Anlagen anderer Abteilungen (und gesperrte Anlagen im Bau) erscheinen mit keinem Namen,
// auch nicht als Vorfahr im Pfad (visibleGaugeInfra).

// Kennungen der festen Gruppen – zugleich Werte von ?ort=. Abteilungen der Pläne: labNodeDept+ID.
const (
	labNodeForeign = "fremd"
	labNodeNone    = "ohne"
	labNodeDept    = "abt-"
)

const (
	labTreeOrders = "pruefauftraege"
	labTreePlans  = "pruefplaene"
)

// labFrame: Daten der Labor-Seiten im neuen Rahmen (BaseData.Lab).
type labFrame struct {
	Tree   *treeView
	Plans  bool   // Seiten der Prüfpläne
	Page   string // list | detail | new
	ID     string // gewählter Eintrag (Detail bzw. aufgeklappte Zeile)
	Name   string // dessen Nummer bzw. Name für die Lösch-Nachfrage
	CanNew workAct
	Apply  workAct // „Prüfung beantragen“
	Order  labOrderActs
	Plan   labPlanActs
}

// labOrderActs: was die Person am gewählten Prüfauftrag darf (je Taste OK oder Grund).
type labOrderActs struct {
	Open, Values, Import, Evaluate, Approve, Reject, Reopen, Protocol, Delete workAct
	Accept, Decline, Deliver, Recheck, Ticket                                 workAct // Ablauf (lab_flow.go, lab_nok.go)
	Propose                                                                   bool    // Vier-Augen: „Zur Freigabe vorschlagen“ statt „Bewerten“
}

type labPlanActs struct {
	Open, Edit, Create, Delete workAct
}

// labPlaces: die Anlagen, die die Person sieht (ParentID und Path nur über Sichtbares), und die, die es
// gibt, aber nicht für sie. Depts: Abteilungen als Gruppen der Prüfpläne ohne Anlage (ID → Name).
type labPlaces struct {
	Infra  []InfraNodeView
	Path   map[string]string
	Hidden map[string]bool
	Depts  map[string]string
}

// labPlacesFor: Fehler beim Lesen der Abteilungen heißen „keine Anlage mit Namen“ (fail-closed).
func (h *Handler) labPlacesFor(ctx context.Context, sc stockScope, nodes []InfraNodeView) labPlaces {
	p := labPlaces{Depts: map[string]string{}}
	p.Infra, p.Path, p.Hidden = h.infraPlacesFor(ctx, "labor", sc, nodes)
	return p
}

// shownPaths: Anlagenpfade, wie die Person sie lesen darf.
func (p labPlaces) shownPaths(lang string) map[string]string {
	return gaugePlaces{InfraPath: p.Path, InfraHidden: p.Hidden}.shownPaths(lang)
}

// orderNode: Knoten eines Prüfauftrags im Baum.
func (p labPlaces) orderNode(infra string) string {
	switch {
	case infra != "" && p.Path[infra] != "":
		return infra
	case infra != "" && p.Hidden[infra]:
		return labNodeForeign
	}
	return labNodeNone
}

// planNode: Knoten eines Prüfplans: seine Anlage, ohne Anlage seine Abteilung.
func (p labPlaces) planNode(infra, dept string) string {
	if n := p.orderNode(infra); n != labNodeNone {
		return n
	}
	if dept != "" && p.Depts[dept] != "" {
		return labNodeDept + dept
	}
	return labNodeNone
}

// flatNodes: Anlagen, Abteilungsgruppen und „ohne Zugang“ als Eingabe für assembleTree.
func (p labPlaces) flatNodes(lang string) []treeFlat {
	out := make([]treeFlat, 0, len(p.Infra)+len(p.Depts)+1)
	for _, n := range p.Infra {
		out = append(out, treeFlat{ID: n.ID, ParentID: n.ParentID, Name: n.Name, Path: n.Path, Icon: n.TypeIcon,
			Tier: nodeTier("infra", n.Type), Construction: n.Construction})
	}
	ids := make([]string, 0, len(p.Depts))
	for id := range p.Depts {
		ids = append(ids, id)
	}
	slices.SortFunc(ids, func(a, b string) int {
		return strings.Compare(strings.ToLower(p.Depts[a])+a, strings.ToLower(p.Depts[b])+b)
	})
	for _, id := range ids {
		name := fmt.Sprintf(tr(lang, "Abteilung %s"), p.Depts[id])
		out = append(out, treeFlat{ID: labNodeDept + id, Name: name, Path: name, Icon: "ti-users-group"})
	}
	foreign := tr(lang, "Anlage ohne Zugang")
	return append(out, treeFlat{ID: labNodeForeign, Name: foreign, Path: foreign, Icon: "ti-lock"})
}

// labGroups: die Zeilen der Liste nach ihrem Knoten im Baum gruppiert (Reihenfolge wie der Baum).
func labGroups[T any](p labPlaces, rows []T, node func(T) string, lang string) []listGroup[T] {
	flat := p.flatNodes(lang)
	nodes := make([]InfraNodeView, 0, len(flat))
	names := make(map[string]string, len(flat))
	for _, n := range flat {
		nodes = append(nodes, InfraNodeView{ID: n.ID, ParentID: n.ParentID, Name: n.Name, Path: n.Path, TypeIcon: n.Icon})
		names[n.ID] = n.Name
	}
	return groupRowsByInfra(rows, func(row T) (string, string) {
		id := node(row)
		if id == labNodeNone {
			return "", ""
		}
		return id, names[id]
	}, nodes)
}

// under: der Knoten samt allem darunter.
func (p labPlaces) under(node, lang string) map[string]bool {
	in := map[string]bool{node: true}
	for _, id := range storageSubtree(p.flatNodes(lang), node) {
		in[id] = true
	}
	return in
}

// orderIDsUnder: die Aufträge am Knoten (?ort=). Nie nil: ein unbekannter Knoten trifft nichts.
func (p labPlaces) orderIDsUnder(node string, rows []labOrderRec, lang string) []string {
	in := p.under(node, lang)
	ids := []string{}
	for _, o := range rows {
		if in[p.orderNode(o.InfraID)] {
			ids = append(ids, o.ID)
		}
	}
	return ids
}

// labNodeParam: der gewählte Knoten aus ?ort= ("" = keiner).
func labNodeParam(v string) string {
	switch {
	case v == labNodeForeign, v == labNodeNone, bareUUIDRe.MatchString(v):
		return v
	case strings.HasPrefix(v, labNodeDept) && bareUUIDRe.MatchString(strings.TrimPrefix(v, labNodeDept)):
		return v
	}
	return ""
}

// labTabMatch: gehört der Auftrag zum Reiter? Dieselben Bedingungen wie labTabDefs.
func labTabMatch(o labOrderRec, tab string) bool {
	switch tab {
	case "offen":
		return o.Status != "done" && o.Status != "rejected"
	case "antrag":
		return o.Status == "applied"
	case "probe":
		return o.Status == "requested"
	case "freigabe":
		return o.Status == "review"
	case "ok":
		return o.Status == "done" && o.Result == "ok"
	case "nok":
		return o.Status == "done" && o.Result == "nok"
	}
	return true
}

// labLink: Adresse der Liste mit den bleibenden Parametern der Seite.
func labLink(base string, q url.Values, keep []string, extra ...string) string {
	v := url.Values{}
	for _, k := range keep {
		if s := q.Get(k); s != "" {
			v.Set(k, s)
		}
	}
	for i := 0; i+1 < len(extra); i += 2 {
		if extra[i+1] == "" {
			v.Del(extra[i])
		} else {
			v.Set(extra[i], extra[i+1])
		}
	}
	return stockURL(base, v)
}

// labTreeInput: Eingaben beider Bäume. Query: Adresse der Seite (tab, q, gruppe, anlage bleiben).
type labTreeInput struct {
	Places           labPlaces
	Orders           []labOrderRec
	Filled           map[string]int // Auftrag → Stücke mit Werten
	Plans            []labPlanRec
	Tab, Node, SelID string
	Query            url.Values
	Lang             string
}

// labAssemble: gemeinsamer Teil beider Bäume (Knotenfilter, „Ohne Anlage“, Auswahlhinweis).
func labAssemble(v *treeView, in labTreeInput, leaves map[string][]treeLeaf, none []treeLeaf, found bool, link func(...string) string) {
	keep, mark := map[string]bool{}, map[string]bool{}
	if in.Node != "" && in.Node != labNodeNone {
		keep[in.Node], mark[in.Node] = true, true
	}
	v.Nodes, v.NoInfra, v.Total = assembleTree(treeAssembleInput{Nodes: in.Places.flatNodes(in.Lang), Leaves: leaves, None: none,
		NoneID: labNodeNone, NoneName: tr(in.Lang, "Ohne Anlage"), NoneIcon: "ti-building-off",
		Keep: keep, Mark: mark, SelLeaf: in.SelID, Compress: true,
		NodeURL: func(id string) string { return link("ort", id) }})
	if v.NoInfra != nil {
		v.NoInfra.URL = link("ort", labNodeNone)
		if v.NoInfra.More > 0 {
			v.NoInfra.MoreURL = v.NoInfra.URL
		}
		v.NoInfra.Active = in.Node == labNodeNone
	}
	v.BackURL = v.ListURL
	if in.SelID != "" && !found {
		v.SelHint = tr(in.Lang, "Nicht in der gewählten Ansicht")
	}
}

// buildLabOrderTree: der Baum der Prüfaufträge ohne Datenbank.
func buildLabOrderTree(in labTreeInput) treeView {
	q := in.Query
	link := func(extra ...string) string {
		return labLink("/lab", q, []string{"tab", "q", "gruppe", "anlage"}, extra...)
	}
	v := treeView{Kind: labTreeOrders, Base: "/lab", Plural: tr(in.Lang, "Prüfaufträge"), Q: strings.TrimSpace(q.Get("q")),
		ListURL: link(), RootLabel: tr(in.Lang, "Alle Prüfaufträge"), RootIcon: "ti-flask",
		TreeLabel: tr(in.Lang, "Prüfaufträge"), Infra: in.Node, Selected: in.SelID, Chip: in.Tab,
		Hidden: []treeParam{{"tab", in.Tab}, {"ort", in.Node}, {"anlage", q.Get("anlage")}, {"gruppe", q.Get("gruppe")}}}
	for _, d := range labTabDefs {
		n := 0
		for _, o := range in.Orders {
			if labTabMatch(o, d.Key) {
				n++
			}
		}
		v.Chips = append(v.Chips, workChip{Key: d.Key, Label: tr(in.Lang, d.Label), URL: link("tab", d.Key, "ort", in.Node), Count: n, Active: d.Key == in.Tab})
	}
	leaves := map[string][]treeLeaf{}
	var none []treeLeaf
	found := false
	for _, o := range in.Orders {
		if !labTabMatch(o, in.Tab) {
			continue
		}
		node := in.Places.orderNode(o.InfraID)
		note := o.Number
		if o.Status == "in_test" {
			note += " · " + fmt.Sprintf(tr(in.Lang, "%d/%d Stück erfasst"), in.Filled[o.ID], o.Pieces)
		}
		if o.DueText() != "" && o.Status != "done" && o.Status != "rejected" {
			note += " · " + fmt.Sprintf(tr(in.Lang, "fällig %s"), o.DueText())
		}
		l := treeLeaf{ID: o.ID, Title: o.Title, Icon: "ti-flask", IconTone: "muted", Note: note,
			URL: link("ort", node, "open", o.ID), Overdue: o.Overdue(), StatusLabel: tr(in.Lang, o.StatusLabel)}
		switch {
		case o.Status == "done" && o.Result == "nok":
			l.StatusLabel, l.StatusTone = tr(in.Lang, o.ResultLabel), "err"
		case o.Status == "done" && o.Result == "ok":
			l.StatusLabel, l.StatusTone = tr(in.Lang, o.ResultLabel), "ok"
		case o.Status == "review", o.Status == "applied":
			l.StatusTone = "warn"
		}
		found = found || o.ID == in.SelID
		if node == labNodeNone {
			none = append(none, l)
		} else {
			leaves[node] = append(leaves[node], l)
		}
	}
	labAssemble(&v, in, leaves, none, found, link)
	v.Summary = countLine(in.Lang, v.Total, "Prüfauftrag", "%d Prüfaufträge")
	return v
}

// buildLabPlanTree: der Baum der Prüfpläne ohne Datenbank.
func buildLabPlanTree(in labTreeInput) treeView {
	q := in.Query
	link := func(extra ...string) string {
		return labLink("/lab/plans", q, []string{"q", "gruppe"}, extra...)
	}
	v := treeView{Kind: labTreePlans, Base: "/lab/plans", Plural: tr(in.Lang, "Prüfpläne"), Q: strings.TrimSpace(q.Get("q")),
		ListURL: link(), RootLabel: tr(in.Lang, "Alle Prüfpläne"), RootIcon: "ti-clipboard-list",
		TreeLabel: tr(in.Lang, "Prüfpläne"), Infra: in.Node, Selected: in.SelID,
		Hidden: []treeParam{{"ort", in.Node}, {"gruppe", q.Get("gruppe")}}}
	leaves := map[string][]treeLeaf{}
	var none []treeLeaf
	found := false
	for _, p := range in.Plans {
		node := in.Places.planNode(p.InfraID, p.DeptID)
		l := treeLeaf{ID: p.ID, Title: p.Name, Icon: "ti-clipboard-list", IconTone: "muted",
			Note: fmt.Sprintf(tr(in.Lang, "%d Merkmale"), p.Features), URL: "/lab/plans/" + url.PathEscape(p.ID), Direct: true}
		if !p.Active {
			l.StatusLabel = tr(in.Lang, "abgeschaltet")
		}
		found = found || p.ID == in.SelID
		if node == labNodeNone {
			none = append(none, l)
		} else {
			leaves[node] = append(leaves[node], l)
		}
	}
	labAssemble(&v, in, leaves, none, found, link)
	v.Summary = countLine(in.Lang, v.Total, "Prüfplan", "%d Prüfpläne")
	return v
}

// ── Laden ──────────────────────────────────────────────

// labTreeOrderRows: alle sichtbaren Aufträge zur Suche (jeder Zustand, ohne Anlagen- und Knotenfilter)
// samt der Zahl erfasster Stücke der Aufträge in Prüfung.
func (h *Handler) labTreeOrderRows(ctx context.Context, f labFilter) ([]labOrderRec, map[string]int, error) {
	f.tab, f.infra, f.infraIDs, f.nodeIDs = "", "", nil, nil
	rows, err := h.loadLabOrders(ctx, f, labCSVLimit)
	if err != nil {
		return nil, nil, err
	}
	if len(rows) == labCSVLimit {
		componentLog("labor").Warn().Int("grenze", labCSVLimit).Msg("labor-baum: zeilengrenze erreicht")
	}
	var ids []string
	for _, o := range rows {
		if o.Status == "in_test" {
			ids = append(ids, o.ID)
		}
	}
	filled := map[string]int{}
	if len(ids) == 0 {
		return rows, filled, nil
	}
	counts, err := h.db.Query(ctx, `SELECT order_id::text, COUNT(DISTINCT piece) FROM lab_values WHERE order_id = ANY($1::uuid[]) AND raw <> '' GROUP BY order_id`, ids)
	if err != nil {
		return rows, filled, err
	}
	defer counts.Close()
	for counts.Next() {
		var id string
		var n int
		if err := counts.Scan(&id, &n); err != nil {
			return rows, filled, err
		}
		filled[id] = n
	}
	return rows, filled, counts.Err()
}

// labPlanRows: die sichtbaren Prüfpläne (q = Suche), aktive zuerst.
func (h *Handler) labPlanRows(r *http.Request, sight stockScope, q string) ([]labPlanRec, error) {
	lockSQL, lockArgs := sightLockCond(h.labLockScope(r), "o", 3)
	if lockSQL != "" {
		lockSQL = " AND " + lockSQL
	}
	rows, err := h.db.Query(r.Context(), labPlanSelect(1, lockSQL)+` WHERE `+labPlanVisibleSQL("p", 1)+` AND ($2 = '' OR p.name ILIKE $3)
		ORDER BY p.active DESC, lower(p.name) LIMIT 1000`, append([]any{sight.Arg(), q, "%" + escapeLike(q) + "%"}, lockArgs...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []labPlanRec
	for rows.Next() {
		p, err := scanLabPlan(rows)
		if err != nil {
			componentLog("labor").Warn().Err(err).Msg("pruefplan nicht lesbar")
			continue
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// labPlanDeptNames: Namen der Abteilungen, nach denen sichtbare Pläne ohne Anlage gruppiert werden.
func (h *Handler) labPlanDeptNames(ctx context.Context, plans []labPlanRec) map[string]string {
	out := map[string]string{}
	var ids []string
	for _, p := range plans {
		if p.InfraID == "" && p.DeptID != "" && !slices.Contains(ids, p.DeptID) {
			ids = append(ids, p.DeptID)
		}
	}
	for _, id := range ids {
		if names := h.departmentNamesOf(ctx, []string{id}); len(names) == 1 {
			out[id] = names[0]
		}
	}
	return out
}

// ── Rechte der Tasten ──────────────────────────────────

// labActCtx: Rechte am gewählten Eintrag und die Grund-Texte.
type labActCtx struct {
	lang          string
	can, anywhere func(string) bool
	label         func(string) string
	depts         []string
}

// act: Recht an genau diesem Eintrag und passender Zustand.
func (c labActCtx) act(perm string, state bool, why string) workAct {
	if !c.can(perm) {
		return workAct{Why: permWhy(c.lang, c.label(perm), c.anywhere(perm), c.depts)}
	}
	if !state {
		return workAct{Why: tr(c.lang, why)}
	}
	return workAct{OK: true}
}

// buildLabOrderActs: dieselben Regeln wie die Detailseite (labDetailData) und labDecide.
func buildLabOrderActs(c labActCtx, o *labOrderRec, missing int, userID string) labOrderActs {
	if o == nil {
		pick := workAct{Why: tr(c.lang, "Erst einen Prüfauftrag wählen – in der Liste oder links im Baum.")}
		return labOrderActs{Open: pick, Values: pick, Import: pick, Evaluate: pick, Approve: pick, Reject: pick, Reopen: pick, Protocol: pick, Delete: pick}
	}
	editable := labEditable(o.Status)
	a := labOrderActs{
		Open:    workAct{OK: true},
		Values:  c.act(permLabTest, editable, "Werte lassen sich nur erfassen, solange der Auftrag in Prüfung ist."),
		Reopen:  c.act(permLabRelease, o.Status == "done" || o.Status == "review", "Nur ein bewerteter Auftrag lässt sich wieder öffnen."),
		Delete:  c.act(permLabAdmin, true, ""),
		Propose: o.FourEyes,
	}
	a.Import = a.Values
	perm := permLabRelease
	if o.FourEyes {
		perm = permLabTest
	}
	a.Evaluate = c.act(perm, editable, "Der Auftrag ist nicht in Prüfung.")
	if a.Evaluate.OK && missing > 0 {
		a.Evaluate = workAct{Why: fmt.Sprintf(tr(c.lang, "Es fehlen noch %d Werte – erst alle Werte erfassen."), missing)}
	}
	own := o.ProposedByID == userID || (o.CreatedByID != "" && o.CreatedByID == userID)
	a.Approve = c.act(permLabRelease, o.Status == "review", "Der Auftrag wartet nicht auf eine Freigabe.")
	if a.Approve.OK && own {
		a.Approve = workAct{Why: tr(c.lang, "Eine andere Person muss freigeben.")}
	}
	a.Reject = a.Approve
	a.Protocol = c.act(permLabRelease, o.Status == "done", "Das Protokoll gibt es erst, wenn der Auftrag bewertet ist.")
	return a
}

// flowActs ergänzt die Tasten des Ablaufs; v = Ablauf des gewählten Auftrags (nil = keiner gewählt oder nicht lesbar).
func (a *labOrderActs) flowActs(c labActCtx, o *labOrderRec, v *labFlowView) {
	if o == nil || v == nil {
		pick := a.Open
		if pick.OK {
			pick = workAct{Why: tr(c.lang, "Der Ablauf des Auftrags konnte nicht geladen werden.")}
		}
		a.Accept, a.Decline, a.Deliver, a.Recheck, a.Ticket = pick, pick, pick, pick, pick
		return
	}
	a.Accept = c.act(permLabTest, o.Status == "applied", "Der Auftrag ist kein offener Antrag.")
	a.Decline = c.act(permLabTest, o.Status == "applied" || o.Status == "requested", "Ablehnen geht nur, solange keine Probe da ist.")
	switch {
	case o.Status != "requested":
		a.Deliver = workAct{Why: tr(c.lang, "Es ist keine Probe angefordert.")}
	case !v.MayDeliver:
		a.Deliver = workAct{Why: tr(c.lang, "Melden darf, wer prüft oder zu den Angesprochenen gehört.")}
	default:
		a.Deliver = workAct{OK: true}
	}
	nok := o.Status == "done" && o.Result == "nok"
	a.Recheck = c.act(permLabTest, nok, "Eine Nachprüfung gibt es nur zu einem n.i.O. bewerteten Auftrag.")
	if a.Recheck.OK && !v.MayRecheck {
		a.Recheck = workAct{Why: tr(c.lang, "Zu diesem Auftrag läuft schon eine Nachprüfung.")}
	}
	a.Ticket = c.act(permLabTest, nok, "Ein Ticket gibt es nur zu einem n.i.O. bewerteten Auftrag.")
	switch {
	case !a.Ticket.OK || v.MayTicket:
	case v.F.Ticket != "":
		a.Ticket = workAct{Why: tr(c.lang, "Zu diesem Auftrag gibt es schon ein Ticket.")}
	case !v.F.OnTicket:
		a.Ticket = workAct{Why: tr(c.lang, "Am Prüfplan ist das Ticket bei n.i.O. abgeschaltet.")}
	default:
		a.Ticket = workAct{Why: tr(c.lang, "Dafür fehlt dir das Recht für Tickets an dieser Anlage.")}
	}
}

func buildLabPlanActs(c labActCtx, p *labPlanRec) labPlanActs {
	if p == nil {
		pick := workAct{Why: tr(c.lang, "Erst einen Prüfplan wählen – in der Liste oder links im Baum.")}
		return labPlanActs{pick, pick, pick, pick}
	}
	// Anlegen: das Recht irgendwo, wie LabCreateWeb – dort zählt die Abteilung der gewählten Anlage,
	// nicht die des Plans.
	create := workAct{OK: true}
	switch {
	case !c.anywhere(permLabTest):
		create = workAct{Why: permWhy(c.lang, c.label(permLabTest), false, nil)}
	case !p.Active:
		create = workAct{Why: tr(c.lang, "Der Prüfplan ist abgeschaltet.")}
	case p.NoManual:
		create = workAct{Why: tr(c.lang, "Dieser Prüfplan ist nicht für das Anlegen von Hand freigegeben.")}
	}
	return labPlanActs{
		Open:   workAct{OK: true},
		Edit:   c.act(permLabEdit, true, ""),
		Create: create,
		Delete: c.act(permLabAdmin, true, ""),
	}
}

func (h *Handler) labActCtxFor(r *http.Request, lang, refType, id string) labActCtx {
	c := labActCtx{lang: lang, label: h.workPermLabels(r)}
	if id != "" {
		var ids []string
		c.can, c.anywhere, ids = h.workRecPermFuncs(r, refType, id)
		c.depts = h.departmentNamesOf(r.Context(), ids)
	}
	return c
}

// labCanNew: die Taste „Neu“ (Recht irgendwo; die Abteilung prüft das Anlegen selbst).
func (h *Handler) labCanNew(r *http.Request, lang, perm string) workAct {
	_, some := h.workPermFuncs(r, nil)
	if !some(perm) {
		return workAct{Why: permWhy(lang, h.workPermLabels(r)(perm), false, nil)}
	}
	return workAct{OK: true}
}

// labOrderFrame: Tasten der Auftragsseiten; o = gewählter Auftrag (nil = keiner).
func (h *Handler) labOrderFrame(r *http.Request, lang, page string, o *labOrderRec) *labFrame {
	f := &labFrame{Page: page, CanNew: h.labCanNew(r, lang, permLabTest), Apply: h.labCanNew(r, lang, permLabRequest)}
	id, missing, uid := "", 0, ""
	var flow *labFlowView
	if o != nil {
		id, f.ID, f.Name = o.ID, o.ID, o.Number
		missing = h.labBriefFor(r, *o).Missing
		uid = getUser(r).ID
		flow = h.labFlowFor(r, lang, o.ID)
	}
	c := h.labActCtxFor(r, lang, labOrderRef, id)
	f.Order = buildLabOrderActs(c, o, missing, uid)
	f.Order.flowActs(c, o, flow)
	return f
}

// labPlanFrame: Tasten der Planseiten; p = gewählter Plan (nil = keiner).
func (h *Handler) labPlanFrame(r *http.Request, lang, page string, p *labPlanRec) *labFrame {
	f := &labFrame{Plans: true, Page: page, CanNew: h.labCanNew(r, lang, permLabEdit)}
	id := ""
	if p != nil {
		id, f.ID, f.Name = p.ID, p.ID, p.Name
	}
	f.Plan = buildLabPlanActs(h.labActCtxFor(r, lang, labPlanRef, id), p)
	return f
}

// attachLabFrame: BaseData.Lab setzen und das Menüband neu bauen (nur neuer Rahmen).
func attachLabFrame(b *BaseData, f *labFrame) {
	b.Lab = f
	b.Settings = nil // nie zwei Bäume (settings_frame.go)
	b.Ribbon = ribbonFor(b)
}

// labTreeFailed: ohne Baumdaten nennt der Baum den Fehler statt „0 Einträge“.
func labTreeFailed(v *treeView, lang string) {
	v.Summary = tr(lang, "Der Baum konnte nicht geladen werden.")
	v.SelHint = ""
}

// attachLabOrderDetail: Baum und Menüband auf Auftragsseite und „Neuer Prüfauftrag“ (nur neuer
// Rahmen, nicht eingebettet mit Baum). o = der Auftrag der Seite (nil = neu).
func (h *Handler) attachLabOrderDetail(r *http.Request, b *BaseData, page string, o *labOrderRec) {
	f := h.labOrderFrame(r, b.Lang, page, o)
	if r.URL.Query().Get("embed") != "1" && h.db != nil {
		ctx := r.Context()
		sight, err := h.labSight(r)
		var rows []labOrderRec
		var filled map[string]int
		if err == nil {
			rows, filled, err = h.labTreeOrderRows(ctx, labFilter{sight: sight, lock: h.labLockScope(r)})
		}
		sel := ""
		if o != nil {
			sel = o.ID
		}
		v := buildLabOrderTree(labTreeInput{Places: h.labPlacesFor(ctx, sight, h.infraTreeFor(r)), Orders: rows, Filled: filled,
			SelID: sel, Query: url.Values{}, Lang: b.Lang})
		v.View = "detail"
		if err != nil {
			componentLog("labor").Error().Err(err).Msg("labor-baum laden")
			labTreeFailed(&v, b.Lang)
		}
		f.Tree = &v
	}
	attachLabFrame(b, f)
}

// attachLabPlanDetail: wie attachLabOrderDetail für Prüfplan und „Neuer Prüfplan“.
func (h *Handler) attachLabPlanDetail(r *http.Request, b *BaseData, page string, p *labPlanRec) {
	f := h.labPlanFrame(r, b.Lang, page, p)
	if r.URL.Query().Get("embed") != "1" && h.db != nil {
		ctx := r.Context()
		sight, err := h.labSight(r)
		var plans []labPlanRec
		if err == nil {
			plans, err = h.labPlanRows(r, sight, "")
		}
		places := h.labPlacesFor(ctx, sight, h.infraTreeFor(r))
		places.Depts = h.labPlanDeptNames(ctx, plans)
		sel := ""
		if p != nil {
			sel = p.ID
		}
		v := buildLabPlanTree(labTreeInput{Places: places, Plans: plans, SelID: sel, Query: url.Values{}, Lang: b.Lang})
		v.View = "detail"
		if err != nil {
			componentLog("labor").Error().Err(err).Msg("labor-baum laden")
			labTreeFailed(&v, b.Lang)
		}
		f.Tree = &v
	}
	attachLabFrame(b, f)
}

// ── Menüband ──────────────────────────────────────────────

const (
	labOrderBandGroup = "Prüfauftrag" // aria-label der Gruppen, die die Kurzansicht tauscht
	labPlanBandGroup  = "Prüfplan"
	labFlowBandGroup  = "Ablauf"
)

// labDetailTabs: die Reiter der Auftragsseite (lab_detail.gohtml).
var labDetailTabs = []workTab{{"overview", "Übersicht", "ti-info-circle"}, {"values", "Werte", "ti-table"},
	{"import", "Import", "ti-file-import"}, {"protocol", "Protokoll", "ti-file-type-pdf"}, {"history", "Historie", "ti-history"}}

func labPageActs(b *BaseData) pageActs {
	f := b.Lab
	l := func(s string) string { return tr(b.Lang, s) }
	tpl := tplListe
	if f.Page != "list" {
		tpl = tplDetail
	}
	a := pageActs{Std: defaultStd(b, tpl)}
	neu := stdItem{Label: l("Neuer Prüfauftrag"), Href: "/lab/new"}
	if f.Plans {
		neu = stdItem{Label: l("Neuer Prüfplan"), Href: "/lab/plans/new"}
	}
	if !f.CanNew.OK {
		neu.Href, neu.Why = "", f.CanNew.Why
	}
	a.Std.Item[stdNew] = neu
	if f.Page != "list" {
		a.Std.Item[stdSave] = stdItem{Why: l("Gespeichert wird im Formular.")}
		a.Std.Item[stdCancel] = stdItem{Why: l("Gespeichert wird im Formular.")}
	}
	if f.Page != "new" {
		if f.Plans {
			labPlanBand(b, f, &a)
		} else {
			labOrderBand(b, f, &a)
		}
	}
	if f.Page == "list" {
		base := "/lab"
		if f.Plans {
			base = "/lab/plans"
		} else {
			apply := ribbonItem{Key: "lab-apply", Label: l("Prüfung beantragen"), Icon: "ti-send"}
			if f.Apply.OK {
				apply.Href = "/lab/apply"
			}
			a.Band = append(a.Band, ribbonGroup{Label: l("Labor"), Items: []ribbonItem{stockGate(b.Lang, apply, f.Apply)}})
			a.Band = append(a.Band, listBandGroup(b, listURL(base, b.reqQuery, map[string]string{"export": "csv", "sel": "", "open": ""})))
		}
		a.Band = append(a.Band, listGroupingGroup(b, base, b.reqQuery.Get("gruppe") != "keine"))
	}
	return a
}

// labConfirm: die Nachfrage nennt den Eintrag.
func labConfirm(question, name string) string {
	if name == "" {
		return question
	}
	return question + " (" + name + ")"
}

// labBandItem: Taste des gewählten Eintrags. post = Formular (POST) statt Verweis.
func labBandItem(b *BaseData, id, key, label, icon, href string, post bool, a workAct) ribbonItem {
	it := ribbonItem{Key: key, Label: tr(b.Lang, label), Icon: icon}
	if a.OK && id != "" {
		if post {
			it.Post = href
		} else {
			it.Href = href
		}
	}
	return stockGate(b.Lang, it, a)
}

func labOrderBand(b *BaseData, f *labFrame, a *pageActs) {
	l := func(s string) string { return tr(b.Lang, s) }
	u := ""
	if f.ID != "" {
		u = "/lab/" + url.PathEscape(f.ID)
	}
	item := func(key, label, icon, path string, post bool, act workAct) ribbonItem {
		return labBandItem(b, f.ID, key, label, icon, u+path, post, act)
	}
	o := f.Order
	var acts []ribbonItem
	if f.Page == "list" {
		acts = append(acts, item("lab-open", "Öffnen", "ti-arrow-right", "", false, o.Open))
	}
	values := item("lab-values", "Werte erfassen", "ti-table", "?tab=values", false, o.Values)
	evaluate := item("lab-evaluate", "Bewerten", "ti-check", "/evaluate", true, o.Evaluate)
	if o.Propose {
		evaluate = item("lab-evaluate", "Zur Freigabe vorschlagen", "ti-user-check", "/propose", true, o.Evaluate)
	}
	del := item("lab-delete", "Endgültig löschen", "ti-trash", "/delete", true, o.Delete)
	del.Confirm = labConfirm(l("Prüfauftrag endgültig löschen?"), f.Name)
	// Freigeben und Zurückweisen führen auf die Übersicht: dort stehen Werte, Vorschlag und Grund.
	acts = append(acts, values,
		item("lab-import", "Werte importieren", "ti-file-import", "?tab=import", false, o.Import),
		evaluate,
		item("lab-approve", "Freigeben", "ti-circle-check", "?tab=overview#bewertung", false, o.Approve),
		item("lab-reject", "Zurückweisen", "ti-arrow-back-up", "?tab=overview#bewertung", false, o.Reject),
		item("lab-reopen", "Wieder öffnen", "ti-lock-open", "/reopen", true, o.Reopen),
		item("lab-protocol", "Protokoll erzeugen", "ti-file-type-pdf", "/protocol", false, o.Protocol),
		del)
	a.Band = append(a.Band, ribbonGroup{Label: l(labOrderBandGroup), Items: acts})
	flow := []ribbonItem{item("lab-accept", "Antrag annehmen", "ti-check", "?tab=overview#ablauf", false, o.Accept),
		item("lab-decline", "Ablehnen", "ti-x", "?tab=overview#ablauf", false, o.Decline),
		item("lab-deliver", "Probe geliefert", "ti-package-import", "/deliver", true, o.Deliver),
		item("lab-recheck", "Nachprüfung", "ti-repeat", "/recheck", true, o.Recheck),
		item("lab-ticket", "Ticket anlegen", recordIcon("ticket"), "/ticket", true, o.Ticket)}
	a.Band = append(a.Band, ribbonGroup{Label: l(labFlowBandGroup), Items: flow})
	var tabs []ribbonItem
	for _, t := range labDetailTabs {
		act := o.Open
		if t.Key == "import" {
			act = o.Import
		}
		tabs = append(tabs, item("rtab-"+t.Key, t.Label, t.Icon, "?tab="+t.Key, false, act))
	}
	a.Band = append(a.Band, ribbonGroup{Label: l("Reiter"), Items: tabs})
	// Start nur auf der Detailseite: die Kurzansicht tauscht allein die Gruppen im Band der Seite.
	if f.Page != "list" {
		a.Start = []ribbonItem{values}
	}
}

func labPlanBand(b *BaseData, f *labFrame, a *pageActs) {
	l := func(s string) string { return tr(b.Lang, s) }
	id := url.PathEscape(f.ID)
	p := f.Plan
	var acts []ribbonItem
	if f.Page == "list" {
		acts = append(acts, labBandItem(b, f.ID, "lab-plan-open", "Öffnen", "ti-arrow-right", "/lab/plans/"+id, false, p.Open),
			labBandItem(b, f.ID, "lab-plan-edit", "Bearbeiten", "ti-edit", "/lab/plans/"+id+"?edit=1", false, p.Edit))
	} else { // Detailseite: der Stift
		acts = append(acts, labBandItem(b, f.ID, "lab-plan-edit", "Bearbeiten", "ti-edit", "/lab/plans/"+id+"?edit=1", false, p.Edit))
	}
	create := labBandItem(b, f.ID, "lab-plan-order", "Prüfauftrag anlegen", "ti-flask", "/lab/new?plan="+id, false, p.Create)
	del := labBandItem(b, f.ID, "lab-plan-delete", "Endgültig löschen", "ti-trash", "/lab/plans/"+id+"/delete", true, p.Delete)
	del.Confirm = labConfirm(l("Prüfplan endgültig löschen?"), f.Name)
	acts = append(acts, create, del)
	a.Band = append(a.Band, ribbonGroup{Label: l(labPlanBandGroup), Items: acts})
	if f.Page != "list" {
		a.Start = []ribbonItem{create}
	}
}

// labBriefGroups: aus dem Band der Liste die Gruppen, die die Kurzansicht tauscht.
func labBriefGroups(b *BaseData) []ribbonGroup {
	var out []ribbonGroup
	for _, g := range labPageActs(b).Band {
		if g.Label == tr(b.Lang, labOrderBandGroup) || g.Label == tr(b.Lang, labFlowBandGroup) || g.Label == tr(b.Lang, labPlanBandGroup) || g.Label == tr(b.Lang, "Reiter") {
			out = append(out, g)
		}
	}
	return out
}

// ── Kurzansicht eines Prüfplans ─────────────────────────

type labPlanBrief struct {
	P      labPlanRec
	Lang   string
	Names  []string // Merkmale
	Groups []ribbonGroup
}

// Language: für Fragmente (renderFragment).
func (b labPlanBrief) Language() string { return b.Lang }

// LabPlanBrief: GET /lab/plans/{id}/brief – Kurzansicht unter der Zeile (nur neuer Rahmen).
func (h *Handler) LabPlanBrief(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !bareUUIDRe.MatchString(id) || h.db == nil || !h.labPlanCan(r, permLabView, id) {
		http.NotFound(w, r)
		return
	}
	ctx := r.Context()
	sight, err := h.labSight(r)
	var p labPlanRec
	if err == nil {
		lockSQL, lockArgs := sightLockCond(h.labLockScope(r), "o", 2)
		if lockSQL != "" {
			lockSQL = " AND " + lockSQL
		}
		p, err = scanLabPlan(h.db.QueryRow(ctx, labPlanSelect(2, lockSQL)+` WHERE p.id = $1::uuid`, append([]any{id, sight.Arg()}, lockArgs...)...))
	}
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			componentLog("labor").Error().Err(err).Msg("prüfplan laden")
		}
		http.NotFound(w, r)
		return
	}
	b := h.baseData(r, "lab-plans", "Prüfpläne", "Labor")
	p.InfraPath = h.labPlacesFor(ctx, sight, h.infraTreeFor(r)).shownPaths(b.Lang)[p.InfraID]
	br := labPlanBrief{P: p, Lang: b.Lang}
	feats, err := loadLabFeatures(ctx, h.db, "lab_plan_features", "plan_id", id)
	if err != nil {
		componentLog("labor").Error().Err(err).Msg("merkmale laden")
	}
	for _, ft := range feats {
		br.Names = append(br.Names, ft.Name)
	}
	if b.NewFrame {
		b.Lab = h.labPlanFrame(r, b.Lang, "list", &p)
		br.Groups = labBriefGroups(&b)
	}
	w.Header().Set("Cache-Control", "no-store")
	h.renderFragment(w, "lab-plan-brief", br)
}
