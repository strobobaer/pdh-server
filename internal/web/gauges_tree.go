package web

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

// Messmittel im neuen Rahmen (Baum und Detail wie beim Material, 0.82.154; Entwürfe
// 2026-12-01-seitenaufbau-baum-detail und 2026-12-09-messmittel): links der Baum nach Einsatzort
// (Anlagenpfad), sonst Aufbewahrungsort (Lagerort), dazu „Extern bei Kalibrierstelle“, „Ort ohne
// Zugang“ und „Ohne Ort“. Gemeinsamer Kern: assembleTree (tree_frame.go), Vorlage work-tree,
// Bedienung pdh-tree.js. Der klassische Rahmen bekommt nichts davon (BaseData.Gauge bleibt nil).
//
// Sicht: Anlagen und Lagerorte anderer Abteilungen (und gesperrte Anlagen im Bau) erscheinen mit
// keinem Namen; ihre Messmittel, die die Person sieht, stehen unter „Ort ohne Zugang“.

// Kennungen der festen Gruppen – zugleich Werte von ?ort=.
const (
	gaugeNodeExtern  = "extern"
	gaugeNodeForeign = "fremd"
	gaugeNodeNone    = "ohne"
)

const gaugeTreeKind = "messmittel"

// gaugeFrame: Daten der Messmittel-Seiten im neuen Rahmen (BaseData.Gauge).
type gaugeFrame struct {
	Tree   *treeView
	Page   string // list | detail | new
	ID     string // gewähltes Messmittel (Detail bzw. aufgeklappte Zeile)
	Acts   gaugeActs
	CanNew workAct
}

// gaugeActs: was die Person am gewählten Messmittel darf (je Taste OK oder Grund).
type gaugeActs struct {
	Open, Edit, Issue, Return, Calibrate, Send workAct
}

// gaugePlaces: die Orte, die die Person sieht (Anlagen und Lagerorte, je flach in Baumreihenfolge)
// und die, die es gibt, aber nicht für sie.
type gaugePlaces struct {
	Infra          []InfraNodeView // sichtbare Anlagen, ParentID und Path nur über Sichtbares
	InfraPath      map[string]string
	InfraHidden    map[string]bool
	Storage        []treeFlat
	StorageForeign map[string]bool
}

// visibleGaugeInfra: die Anlagen ohne die für die Person fremden (alle Abteilungen der Anlage
// außerhalb der Sicht) und ohne gesperrte Anlagen im Bau. depts: Abteilungen je Anlage.
// Eine sichtbare Anlage unter einer fremden hängt am nächsten sichtbaren Vorfahren.
func visibleGaugeInfra(nodes []InfraNodeView, sc stockScope, depts map[string][]string) (out []InfraNodeView, hidden map[string]bool) {
	flat := infraFlat(nodes)
	hidden = map[string]bool{}
	parentOf := make(map[string]string, len(flat))
	for _, n := range flat {
		parentOf[n.ID] = n.ParentID
		if n.Locked || (!sc.All && len(depts[n.ID]) > 0 &&
			!slices.ContainsFunc(depts[n.ID], func(d string) bool { return deptListHas(d, sc.Depts) })) {
			hidden[n.ID] = true
		}
	}
	path := map[string]string{}
	for _, n := range flat { // Eltern stehen vor ihren Kindern
		if hidden[n.ID] {
			continue
		}
		p, seen := n.ParentID, map[string]bool{n.ID: true}
		for p != "" && hidden[p] && !seen[p] {
			seen[p] = true
			p = parentOf[p]
		}
		n.ParentID, n.Children = p, nil
		n.Path = n.Name
		if pp := path[p]; pp != "" {
			n.Path = pp + " › " + n.Name
		}
		path[n.ID] = n.Path
		out = append(out, n)
	}
	return out, hidden
}

// shownPaths: Anlagenpfade, wie die Person sie lesen darf – nur über sichtbare Anlagen (kein
// Name eines fremden Vorfahren), verborgene Anlagen ohne Namen.
func (p gaugePlaces) shownPaths(lang string) map[string]string {
	out := make(map[string]string, len(p.InfraPath)+len(p.InfraHidden))
	for id, path := range p.InfraPath {
		out[id] = path
	}
	for id := range p.InfraHidden {
		out[id] = tr(lang, movesForeign)
	}
	return out
}

// placementOf: Knoten des Messmittels im Baum – versendet → „Extern“, sonst Einsatzort, sonst
// Aufbewahrungsort; ein Ort ohne Zugang → „fremd“, gar keiner → „ohne“.
func (p gaugePlaces) placementOf(g gaugeRec, storageOK map[string]bool) string {
	switch {
	case g.Status == "external":
		return gaugeNodeExtern
	case g.InfraID != "" && p.InfraPath[g.InfraID] != "":
		return g.InfraID
	case g.StorageID != "" && storageOK[g.StorageID]:
		return g.StorageID
	case (g.InfraID != "" && p.InfraHidden[g.InfraID]) || (g.StorageID != "" && p.StorageForeign[g.StorageID]):
		return gaugeNodeForeign
	}
	return gaugeNodeNone
}

func (p gaugePlaces) storageSet() map[string]bool {
	ok := make(map[string]bool, len(p.Storage))
	for _, n := range p.Storage {
		ok[n.ID] = true
	}
	return ok
}

// flatNodes: Anlagen, Lagerorte und die festen Gruppen als Eingabe für assembleTree.
func (p gaugePlaces) flatNodes(lang string) []treeFlat {
	out := make([]treeFlat, 0, len(p.Infra)+len(p.Storage)+2)
	for _, n := range p.Infra {
		out = append(out, treeFlat{ID: n.ID, ParentID: n.ParentID, Name: n.Name, Path: n.Path, Icon: n.TypeIcon,
			Tier: nodeTier("infra", n.Type), Construction: n.Construction})
	}
	out = append(out, p.Storage...)
	return append(out,
		treeFlat{ID: gaugeNodeExtern, Name: tr(lang, "Extern bei Kalibrierstelle"), Path: tr(lang, "Extern bei Kalibrierstelle"), Icon: "ti-truck-delivery"},
		treeFlat{ID: gaugeNodeForeign, Name: tr(lang, "Ort ohne Zugang"), Path: tr(lang, "Ort ohne Zugang"), Icon: "ti-lock"})
}

// groups: die Zeilen der Liste nach ihrem Knoten im Baum gruppiert (Reihenfolge wie der Baum).
func (p gaugePlaces) groups(rows []gaugeRec, lang string) []listGroup[gaugeRec] {
	flat := p.flatNodes(lang)
	nodes := make([]InfraNodeView, 0, len(flat))
	names := make(map[string]string, len(flat))
	for _, n := range flat {
		nodes = append(nodes, InfraNodeView{ID: n.ID, ParentID: n.ParentID, Name: n.Name, Path: n.Path, TypeIcon: n.Icon})
		names[n.ID] = n.Name
	}
	storageOK := p.storageSet()
	out := groupRowsByInfra(rows, func(g gaugeRec) (string, string) {
		id := p.placementOf(g, storageOK)
		if id == gaugeNodeNone {
			return "", ""
		}
		return id, names[id]
	}, nodes)
	for i := range out {
		if out[i].Key == "" {
			out[i].Label, out[i].Path, out[i].Icon = "Ohne Ort", "Ohne Ort", "ti-map-pin-off"
		}
	}
	return out
}

// idsUnder: die Messmittel am Knoten und darunter (?ort=). Nie nil: ein unbekannter Knoten
// trifft nichts.
func (p gaugePlaces) idsUnder(node string, rows []gaugeRec, lang string) []string {
	in := map[string]bool{node: true}
	for _, id := range storageSubtree(p.flatNodes(lang), node) {
		in[id] = true
	}
	storageOK := p.storageSet()
	ids := []string{}
	for _, g := range rows {
		if in[p.placementOf(g, storageOK)] {
			ids = append(ids, g.ID)
		}
	}
	return ids
}

// gaugeTabMatch: gehört das Messmittel zum Reiter? Dieselben Bedingungen wie gaugeTabDefs.
func gaugeTabMatch(g gaugeRec, tab string, today time.Time) bool {
	current := g.NextDue == nil || !g.NextDue.Before(today)
	inHouse := g.Status == "available" || g.Status == "issued"
	switch tab {
	case "verfuegbar":
		return g.Status == "available" && current
	case "ausgegeben":
		return g.Status == "issued" && current
	case "extern":
		return g.Status == "external"
	case "gesperrt":
		return inHouse && !current
	case "faellig":
		return inHouse && current && g.NextDue != nil && !g.NextDue.AddDate(0, 0, -g.LeadDays).After(today)
	case "ausgemustert":
		return g.Status == "retired"
	}
	return g.Status != "retired"
}

// gaugeTreeInput: Eingaben von buildGaugeTree. Rows: alle sichtbaren Messmittel zur Suche
// (jeder Zustand); Query: Adresse der Seite (tab, q, bis, gruppe bleiben in den Verweisen).
type gaugeTreeInput struct {
	Places           gaugePlaces
	Rows             []gaugeRec
	Tab, Node, SelID string
	Query            url.Values
	Today            time.Time
	Lang             string
}

// gaugeStateTone: Ton der Pille am Blatt.
var gaugeStateTone = map[string]string{gaugeStBlocked: "err", gaugeStDue: "warn"}

// buildGaugeTree: der Baum ohne Datenbank.
func buildGaugeTree(in gaugeTreeInput) treeView {
	q := in.Query
	link := func(extra ...string) string {
		v := url.Values{}
		for _, k := range []string{"tab", "q", "bis", "gruppe", "anlage"} {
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
		return stockURL("/gauges", v)
	}
	v := treeView{Kind: gaugeTreeKind, Base: "/gauges", Plural: tr(in.Lang, "Messmittel"), Q: strings.TrimSpace(q.Get("q")),
		ListURL: link(), RootLabel: tr(in.Lang, "Alle Messmittel"), RootIcon: "ti-ruler-measure",
		TreeLabel: tr(in.Lang, "Messmittel"), Infra: in.Node, Selected: in.SelID, Chip: in.Tab,
		Hidden: []treeParam{{"tab", in.Tab}, {"ort", in.Node}, {"bis", q.Get("bis")}}}
	for _, d := range gaugeTabDefs {
		n := 0
		for _, g := range in.Rows {
			if gaugeTabMatch(g, d.Key, in.Today) {
				n++
			}
		}
		v.Chips = append(v.Chips, workChip{Key: d.Key, Label: tr(in.Lang, d.Label), URL: link("tab", d.Key, "ort", in.Node), Count: n, Active: d.Key == in.Tab})
	}

	storageOK := in.Places.storageSet()
	leaves := map[string][]treeLeaf{}
	var none []treeLeaf
	found := false
	for _, g := range in.Rows {
		if !gaugeTabMatch(g, in.Tab, in.Today) {
			continue
		}
		node := in.Places.placementOf(g, storageOK)
		note := g.Number
		if g.Holder != "" {
			note += " · " + g.Holder
		}
		l := treeLeaf{ID: g.ID, Title: g.Name, Icon: "ti-ruler-measure", IconTone: "muted", Note: note,
			URL: "/gauges/" + url.PathEscape(g.ID), Direct: true, Overdue: g.State == gaugeStBlocked}
		if g.State != gaugeStAvailable {
			l.StatusLabel, l.StatusTone = tr(in.Lang, g.StateLabel), gaugeStateTone[g.State]
		}
		found = found || g.ID == in.SelID
		if node == gaugeNodeNone {
			none = append(none, l)
		} else {
			leaves[node] = append(leaves[node], l)
		}
	}
	keep, mark := map[string]bool{}, map[string]bool{}
	if in.Node != "" && in.Node != gaugeNodeNone {
		keep[in.Node], mark[in.Node] = true, true
	}
	v.Nodes, v.NoInfra, v.Total = assembleTree(treeAssembleInput{Nodes: in.Places.flatNodes(in.Lang), Leaves: leaves, None: none,
		NoneID: gaugeNodeNone, NoneName: tr(in.Lang, "Ohne Ort"), NoneIcon: "ti-map-pin-off",
		Keep: keep, Mark: mark, SelLeaf: in.SelID, Compress: true,
		NodeURL: func(id string) string { return link("ort", id) }})
	if v.NoInfra != nil {
		v.NoInfra.URL = link("ort", gaugeNodeNone)
		if v.NoInfra.More > 0 {
			v.NoInfra.MoreURL = v.NoInfra.URL
		}
		v.NoInfra.Active = in.Node == gaugeNodeNone
	}
	v.Summary = fmt.Sprintf(tr(in.Lang, "%d Messmittel"), v.Total)
	v.BackURL = v.ListURL
	if in.SelID != "" && !found {
		v.SelHint = tr(in.Lang, "Nicht in der gewählten Ansicht")
	}
	return v
}

// gaugePlacesFor: sichtbare Anlagen und Lagerorte für die Person. Fehler heißen „nichts sichtbar“.
func (h *Handler) gaugePlacesFor(ctx context.Context, sc stockScope, nodes []InfraNodeView) gaugePlaces {
	p := gaugePlaces{StorageForeign: map[string]bool{}}
	p.Infra, p.InfraPath, p.InfraHidden = h.infraPlacesFor(ctx, "messmittel", sc, nodes)
	if h.db != nil {
		all, err := h.stockNodes(ctx)
		if err != nil {
			componentLog("messmittel").Error().Err(err).Msg("messmittel-baum: lagerorte")
		}
		p.Storage = visibleStockNodes(all, sc, deptListHas)
		_, _, p.StorageForeign = h.stockVisiblePaths(ctx, sc)
	}
	return p
}

// infraPlacesFor: die für die Person sichtbaren Anlagen (visibleGaugeInfra), ihre Pfade und die
// verborgenen – auch fürs Labor (lab_tree.go). Fehler: keine Anlage sichtbar.
func (h *Handler) infraPlacesFor(ctx context.Context, component string, sc stockScope, nodes []InfraNodeView) (infra []InfraNodeView, paths map[string]string, hidden map[string]bool) {
	return h.infraPlacesWith(ctx, component, sc, nodes, nil)
}

// infraPlacesWith: wie infraPlacesFor; die Anlagen aus own gelten zusätzlich als sichtbar (KVP: die
// Anlagen der gezeigten Vorschläge), gesperrte Anlagen im Bau nie.
func (h *Handler) infraPlacesWith(ctx context.Context, component string, sc stockScope, nodes []InfraNodeView, own map[string]bool) (infra []InfraNodeView, paths map[string]string, hidden map[string]bool) {
	infra, paths, hidden, _ = h.infraPlacesErr(ctx, component, sc, nodes, own)
	return infra, paths, hidden
}

// infraPlacesErr: wie infraPlacesWith, mit dem Ladefehler (dann ist alles verborgen).
func (h *Handler) infraPlacesErr(ctx context.Context, component string, sc stockScope, nodes []InfraNodeView, own map[string]bool) (infra []InfraNodeView, paths map[string]string, hidden map[string]bool, failed error) {
	paths, hidden = map[string]string{}, map[string]bool{}
	log := componentLog(component)
	depts := map[string][]string{}
	if !sc.All && h.db != nil {
		rows, err := h.db.Query(ctx, `SELECT infrastructure_id::text, department_id::text FROM infrastructure_department WHERE department_id IS NOT NULL`)
		if err == nil {
			defer rows.Close()
			for rows.Next() {
				var id, d string
				if err = rows.Scan(&id, &d); err != nil {
					break
				}
				depts[id] = append(depts[id], d)
			}
			if err == nil {
				err = rows.Err()
			}
		}
		if err != nil {
			log.Error().Err(err).Msg("baum: abteilungen der anlagen")
			failed = err
		}
	}
	if failed != nil {
		for _, n := range infraFlat(nodes) {
			hidden[n.ID] = true
		}
		return nil, paths, hidden, failed
	}
	for id := range own {
		delete(depts, id)
	}
	infra, hidden = visibleGaugeInfra(nodes, sc, depts)
	for _, n := range infra {
		paths[n.ID] = n.Path
	}
	return infra, paths, hidden, nil
}

// gaugeTreeRows: alle sichtbaren Messmittel zur Suche und Frist, jeder Zustand (ohne Reiter,
// Anlagen- und Knotenfilter).
func (h *Handler) gaugeTreeRows(ctx context.Context, f gaugeFilter) ([]gaugeRec, error) {
	f.infraIDs, f.nodeIDs = nil, nil
	where, args := f.where(false)
	rows, err := h.db.Query(ctx, gaugeSelect+where+fmt.Sprintf(` ORDER BY g.name, g.number LIMIT %d`, gaugeCSVLimit), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []gaugeRec
	for rows.Next() {
		g, err := scanGauge(rows, f.today)
		if err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	if len(out) == gaugeCSVLimit {
		componentLog("messmittel").Warn().Int("grenze", gaugeCSVLimit).Msg("messmittel-baum: zeilengrenze erreicht")
	}
	return out, rows.Err()
}

// gaugeNodeParam: der gewählte Knoten aus ?ort= ("" = keiner).
func gaugeNodeParam(v string) string {
	switch {
	case v == gaugeNodeExtern, v == gaugeNodeForeign, v == gaugeNodeNone, bareUUIDRe.MatchString(v):
		return v
	}
	return ""
}

// buildGaugeActs: die Tasten für das gewählte Messmittel. can: Recht an genau diesem; anywhere:
// Recht irgendwo (Grund-Text).
func buildGaugeActs(lang string, g *gaugeRec, can, anywhere func(string) bool, label func(string) string, depts []string, today time.Time) gaugeActs {
	if g == nil {
		pick := workAct{Why: tr(lang, "Erst ein Messmittel wählen – in der Liste oder links im Baum.")}
		return gaugeActs{pick, pick, pick, pick, pick, pick}
	}
	act := func(perm string, state bool, why string) workAct {
		if !can(perm) {
			return workAct{Why: permWhy(lang, label(perm), anywhere(perm), depts)}
		}
		if !state {
			return workAct{Why: tr(lang, why)}
		}
		return workAct{OK: true}
	}
	return gaugeActs{
		Open:      workAct{OK: true},
		Edit:      act(permGaugesEdit, true, ""),
		Issue:     act(permGaugesIssue, gaugeIssuable(g.Status, g.NextDue, today), "Nur ein verfügbares Messmittel mit gültiger Frist kann ausgegeben werden."),
		Return:    act(permGaugesIssue, g.Status == "issued", "Das Messmittel ist nicht ausgegeben."),
		Calibrate: act(permGaugesCalibrate, g.Status != "retired", "Das Messmittel ist ausgemustert."),
		Send:      act(permGaugesIssue, g.Status == "available", "Versenden geht nur bei einem verfügbaren Messmittel."),
	}
}

// gaugeFrameFor: Tasten-Rechte der Seite; g = gewähltes Messmittel (nil = keines).
func (h *Handler) gaugeFrameFor(r *http.Request, lang, page string, g *gaugeRec) *gaugeFrame {
	f := &gaugeFrame{Page: page}
	label := h.workPermLabels(r)
	var can, anywhere func(string) bool
	var depts []string
	if g != nil {
		f.ID = g.ID
		var ids []string
		can, anywhere, ids = h.workRecPermFuncs(r, gaugeRef, g.ID)
		depts = h.departmentNamesOf(r.Context(), ids)
	}
	_, some := h.workPermFuncs(r, nil)
	f.CanNew = workAct{OK: true}
	if !some(permGaugesEdit) {
		f.CanNew = workAct{Why: permWhy(lang, label(permGaugesEdit), false, nil)}
	}
	f.Acts = buildGaugeActs(lang, g, can, anywhere, label, depts, gaugeToday())
	return f
}

// attachGaugeFrame: BaseData.Gauge setzen und das Menüband neu bauen (nur neuer Rahmen).
func attachGaugeFrame(b *BaseData, f *gaugeFrame) {
	b.Gauge = f
	b.Settings = nil // nie zwei Bäume (settings_frame.go)
	b.Ribbon = ribbonFor(b)
}

// attachGaugeDetail: Baum und Menüband auf Detailseite und „Neues Messmittel“ (nur neuer
// Rahmen, nicht eingebettet mit Baum). g = das Messmittel der Seite (nil = neu).
func (h *Handler) attachGaugeDetail(r *http.Request, b *BaseData, page string, g *gaugeRec) {
	if b == nil || !b.NewFrame {
		return
	}
	f := h.gaugeFrameFor(r, b.Lang, page, g)
	if r.URL.Query().Get("embed") != "1" && h.db != nil {
		ctx := r.Context()
		sight, err := h.gaugeSight(r)
		if err != nil {
			componentLog("messmittel").Error().Err(err).Msg("abteilungen für messmittel")
			sight = stockScope{}
		}
		flt := gaugeFilterFrom(url.Values{}, nil)
		flt.sight = sight
		rows, err := h.gaugeTreeRows(ctx, flt)
		if err != nil {
			componentLog("messmittel").Error().Err(err).Msg("messmittel-baum laden")
		}
		tab, sel := "", ""
		if g != nil {
			sel = g.ID
			if g.Status == "retired" {
				tab = "ausgemustert"
			}
		}
		v := buildGaugeTree(gaugeTreeInput{Places: h.gaugePlacesFor(ctx, sight, h.infraTreeFor(r)), Rows: rows, Tab: tab,
			SelID: sel, Query: url.Values{"tab": {tab}}, Today: flt.today, Lang: b.Lang})
		v.View = "detail"
		f.Tree = &v
	}
	attachGaugeFrame(b, f)
}

// ── Menüband ──────────────────────────────────────────────

const gaugeBandGroup = "Messmittel" // aria-label der Gruppe, die die Kurzansicht tauscht

func gaugePageActs(b *BaseData) pageActs {
	f := b.Gauge
	l := func(s string) string { return tr(b.Lang, s) }
	u := ""
	if f.ID != "" {
		u = "/gauges/" + url.PathEscape(f.ID)
	}
	gate := func(key, label, icon, target string, a workAct) ribbonItem {
		it := ribbonItem{Key: key, Label: l(label), Icon: icon}
		if a.OK && u != "" {
			it.Href = u + target
		}
		return stockGate(b.Lang, it, a)
	}
	a := pageActs{}
	tpl := tplListe
	if f.Page != "list" {
		tpl = tplDetail
	}
	a.Std = defaultStd(b, tpl)
	neu := stdItem{Label: l("Neues Messmittel"), Href: "/gauges/new"}
	if !f.CanNew.OK {
		neu.Href, neu.Why = "", f.CanNew.Why
	}
	a.Std.Item[stdNew] = neu
	if f.Page != "list" {
		a.Std.Item[stdSave] = stdItem{Why: l("Gespeichert wird im Formular.")}
		a.Std.Item[stdCancel] = stdItem{Why: l("Gespeichert wird im Formular.")}
	}
	if f.Page == "new" {
		return a
	}
	acts := []ribbonItem{}
	if f.Page == "list" {
		acts = append(acts, gate("gauge-open", "Öffnen", "ti-arrow-right", "", f.Acts.Open))
	}
	issue := gate("gauge-issue", "Ausgeben", "ti-user-share", "?tab=moves&aktion=issue#aktion", f.Acts.Issue)
	acts = append(acts,
		gate("gauge-edit", "Bearbeiten", "ti-edit", "?tab=master", f.Acts.Edit),
		issue,
		gate("gauge-return", "Zurücknehmen", "ti-user-down", "?tab=moves&aktion=return#aktion", f.Acts.Return),
		gate("gauge-calibrate", "Kalibrierung erfassen", "ti-ruler-measure", "?tab=calib&aktion=calibrate#aktion", f.Acts.Calibrate),
		gate("gauge-send", "Versenden", "ti-truck-delivery", "?tab=moves&aktion=send#aktion", f.Acts.Send))
	a.Band = append(a.Band, ribbonGroup{Label: l(gaugeBandGroup), Items: acts})
	var tabs []ribbonItem
	for _, t := range gaugeDetailTabs {
		act := f.Acts.Open
		if t.Key == "master" {
			act = f.Acts.Edit
		}
		target := "?tab=" + t.Key
		if t.Key == "overview" {
			target = ""
		}
		tabs = append(tabs, gate("rtab-"+t.Key, t.Label, t.Icon, target, act))
	}
	a.Band = append(a.Band, ribbonGroup{Label: l("Reiter"), Items: tabs})
	// Start nur auf der Detailseite: die Kurzansicht tauscht allein die Gruppen im Band der Seite,
	// eine Taste unter Start bliebe auf der alten (oder keiner) Zeile stehen.
	if f.Page != "list" {
		a.Start = []ribbonItem{issue}
	}
	if f.Page == "list" {
		base := "/gauges"
		a.Band = append(a.Band,
			listBandGroup(b, listURL(base, b.reqQuery, map[string]string{"export": "csv", "sel": "", "open": ""})),
			listGroupingGroup(b, base, b.reqQuery.Get("gruppe") != "keine"))
	}
	return a
}

// gaugeDetailTabs: die Reiter der Detailseite (gauge_detail.gohtml).
var gaugeDetailTabs = []workTab{{"overview", "Übersicht", "ti-info-circle"}, {"master", "Stammdaten", "ti-edit"},
	{"calib", "Kalibrierungen", "ti-ruler-measure"}, {"moves", "Ausgaben und Verlauf", "ti-arrows-exchange"},
	{"docs", "Dokumente", "ti-files"}, {"history", "Historie", "ti-history"}}

// gaugeBriefGroups: aus dem Band der Liste die Gruppen, die die Kurzansicht tauscht.
func gaugeBriefGroups(b *BaseData) []ribbonGroup {
	var out []ribbonGroup
	for _, g := range gaugePageActs(b).Band {
		if g.Label == tr(b.Lang, gaugeBandGroup) || g.Label == tr(b.Lang, "Reiter") {
			out = append(out, g)
		}
	}
	return out
}
