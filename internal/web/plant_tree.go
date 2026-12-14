package web

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"pdh/internal/modules/energie"
)

// Messstellen und Schnellübersicht im neuen Rahmen (Baum und Detail, Entwurf docs/superpowers/
// specs/2026-12-01-seitenaufbau-baum-detail-design.md, Paket 1b): links der Anlagenbaum (gemeinsamer
// Kern assembleTree, Vorlage work-tree, pdh-tree.js), in der Mitte die Liste der Anlage, die
// Messstelle bzw. die Karte der Anlage, die Funktionen im Menüband. Keine neuen Funktionen oder
// Rechte; der klassische Rahmen bekommt nichts davon (BaseData.Plant bleibt nil).
//
// Sicht: Anlagennamen nur, wenn die Anlage in einer Abteilung der Person liegt (Messstellen: nach
// energy.view; Schnellübersicht: nach infrastructure.view, dazu die Anlagen, die eine Karte zeigen).
// Gesperrte Anlagen im Bau erscheinen nie. Messstellen an verborgenen Anlagen stehen unter
// „Anlage ohne Zugang“.

const (
	plantMeters    = "messstellen"
	plantWatchKind = "schnelluebersicht"

	meterBandGroup = "Messstelle"
	watchBandGroup = "Übersicht"
)

// plantFrame: Daten beider Seiten im neuen Rahmen (BaseData.Plant).
type plantFrame struct {
	Tree *treeView
	Kind string // plantMeters | plantWatchKind
	Page string // list | settings (nur Messstellen)

	Meter  *MeterRow // gewählte Messstelle (nil = keine)
	CanNew workAct   // neue Messstelle anlegen

	Board  *watchBoard // gezeigte Übersicht
	Boards []watchBoard
	Node   string // gewählte Anlage der Übersicht
	Only   bool   // nur Auffälliges
}

// ── Adressen ──────────────────────────────────────────────

// meterFilterKeys: Parameter, die jeder Verweis der Messstellen-Seite mitnimmt.
var meterFilterKeys = []string{"virtual", "export", "active", "unit", "kind", "conn", "q", "stale", "alarm", "sort", "dir"}

// meterPageURL: Adresse der Messstellen mit den bleibenden Filtern.
func meterPageURL(q url.Values, extra ...string) string {
	return labLink("/energy/meters", q, meterFilterKeys, extra...)
}

// meterTreeViewMode: was am Handy zuerst zu sehen ist (tree | list).
func meterTreeViewMode(q url.Values) string {
	for _, k := range []string{"liste", "infra", "meter", "q", "new", "tab", "stale", "alarm", "virtual", "notice", "err"} {
		if q.Has(k) {
			return "list"
		}
	}
	return "tree"
}

// watchURL: Adresse der Schnellübersicht (Übersicht, Anlage, nur Auffälliges).
func watchURL(board, node string, only bool, extra ...string) string {
	v := url.Values{}
	if board != "" {
		v.Set("b", board)
	}
	if node != "" {
		v.Set("anlage", node)
	}
	if only {
		v.Set("only", "1")
	}
	for i := 0; i+1 < len(extra); i += 2 {
		v.Set(extra[i], extra[i+1])
	}
	return stockURL("/plant-watch", v)
}

// ── Bäume (ohne Datenbank) ────────────────────────────────

func plantFlat(infra []InfraNodeView) []treeFlat {
	out := make([]treeFlat, 0, len(infra))
	for _, n := range infra {
		out = append(out, treeFlat{ID: n.ID, ParentID: n.ParentID, Name: n.Name, Path: n.Path, Icon: n.TypeIcon,
			Tier: nodeTier("infra", n.Type), Construction: n.Construction, Locked: n.Locked})
	}
	return out
}

// meterTreeInput: Eingaben von buildMeterTree. Infra/Hidden: die Anlagen, die die Person sieht
// (visibleGaugeInfra); Rows: alle sichtbaren Messstellen zu den Filtern (ohne Anlagenfilter).
type meterTreeInput struct {
	Infra       []InfraNodeView
	Hidden      map[string]bool
	Rows        []MeterRow
	Node, SelID string
	Query       url.Values
	Lang        string
}

const meterNodeForeign = "fremd"

func buildMeterTree(in meterTreeInput) treeView {
	q := in.Query
	link := func(extra ...string) string { return meterPageURL(q, extra...) }
	v := treeView{Kind: plantMeters, Base: "/energy/meters", Plural: tr(in.Lang, "Messstellen"), Q: strings.TrimSpace(q.Get("q")),
		ListURL: link("liste", "1"), BackURL: "/energy/meters", RootLabel: tr(in.Lang, "Alle Messstellen"), RootIcon: "ti-gauge",
		TreeLabel: tr(in.Lang, "Messstellen"), Infra: in.Node, Selected: in.SelID, Hidden: []treeParam{{"infra", in.Node}}}
	for _, k := range meterFilterKeys {
		if k != "q" && q.Get(k) != "" {
			v.Hidden = append(v.Hidden, treeParam{k, q.Get(k)})
		}
	}
	visible := make(map[string]bool, len(in.Infra))
	for _, n := range in.Infra {
		visible[n.ID] = true
	}
	leaves := map[string][]treeLeaf{}
	var none []treeLeaf
	found := false
	for _, m := range in.Rows {
		node := ""
		if visible[m.InfraID] {
			node = m.InfraID
		}
		name := m.Name
		if name == "" {
			name = m.Key
		}
		note := m.Key
		if m.LastText != "" {
			note += " · " + m.LastText
		}
		l := treeLeaf{ID: m.ID, Title: name, Icon: "ti-gauge", IconTone: "muted", Note: note,
			URL: link("infra", node, "meter", m.ID)}
		switch {
		case !m.Active:
			l.StatusLabel = tr(in.Lang, "inaktiv")
		case m.ThrAlarms > 0:
			l.StatusLabel, l.StatusTone, l.Overdue = tr(in.Lang, "Alarm"), "err", true
		case m.LastText == "":
			l.StatusLabel, l.StatusTone = tr(in.Lang, "kein Wert"), "warn"
		case m.Stale:
			l.StatusLabel, l.StatusTone = tr(in.Lang, "veraltet"), "warn"
		}
		found = found || m.ID == in.SelID
		if node == "" {
			none = append(none, l)
		} else {
			leaves[node] = append(leaves[node], l)
		}
	}
	keep, mark := map[string]bool{}, map[string]bool{}
	if visible[in.Node] {
		keep[in.Node], mark[in.Node] = true, true
	}
	v.Nodes, v.NoInfra, v.Total = assembleTree(treeAssembleInput{Nodes: plantFlat(in.Infra), Leaves: leaves, None: none,
		NoneID: meterNodeForeign, NoneName: tr(in.Lang, "Anlage ohne Zugang"), NoneIcon: "ti-lock",
		Keep: keep, Mark: mark, SelLeaf: in.SelID, Compress: true,
		NodeURL: func(id string) string { return link("infra", id) }})
	v.Summary = fmt.Sprintf(tr(in.Lang, "%d Messstellen"), v.Total)
	if in.SelID != "" && !found {
		v.SelHint = tr(in.Lang, "Nicht in der gewählten Ansicht")
	}
	return v
}

// watchTreeInput: Eingaben von buildWatchTree. Cards: Kennungen der Anlagen mit Karte.
type watchTreeInput struct {
	Infra         []InfraNodeView
	Cards         []string
	Boards        []watchBoard
	BoardID, Node string
	Only          bool
	Lang          string
}

func buildWatchTree(in watchTreeInput) treeView {
	v := treeView{Kind: plantWatchKind, Base: "/plant-watch", Plural: tr(in.Lang, "Anlagen"), RootLabel: tr(in.Lang, "Alle Anlagen"),
		TreeLabel: tr(in.Lang, "Anlagen"), Infra: in.Node, FilterNodes: true, NoCounts: true,
		ListURL: watchURL(in.BoardID, "", in.Only, "liste", "1"), BackURL: watchURL(in.BoardID, "", false)}
	for _, b := range in.Boards {
		v.Chips = append(v.Chips, workChip{Key: b.ID, Label: b.Name, URL: watchURL(b.ID, "", false), Count: -1, Active: b.ID == in.BoardID})
	}
	keep, mark := map[string]bool{}, map[string]bool{}
	for _, id := range in.Cards {
		keep[id] = true
	}
	if in.Node != "" {
		mark[in.Node] = true
	}
	v.Nodes, _, _ = assembleTree(treeAssembleInput{Nodes: plantFlat(in.Infra), Keep: keep, Mark: mark, NoCounts: true,
		NodeURL: func(id string) string { return watchURL(in.BoardID, id, in.Only) }})
	v.Summary = fmt.Sprintf(tr(in.Lang, "%d Anlagen"), len(in.Cards))
	return v
}

// ── Anbindung an die Seiten ───────────────────────────────

func attachPlantFrame(b *BaseData, f *plantFrame) {
	b.Plant = f
	b.Settings = nil // nie zwei Bäume (settings_frame.go)
	b.Ribbon = ribbonFor(b)
}

// attachMeterFrame: Baum, gewählte Messstelle und Menüband der Messstellen (nur neuer Rahmen).
// rows: die Zeilen ohne Anlagenfilter; nil, wenn sie nicht geladen werden konnten.
func (h *Handler) attachMeterFrame(r *http.Request, d *EnergyMetersData, rows []MeterRow, loadErr error) {
	q := r.URL.Query()
	ctx := r.Context()
	sight, err := h.stockScopeFor(r, permEnergyView)
	if err != nil {
		componentLog("energiedaten").Error().Err(err).Msg("abteilungen für den messstellen-baum")
		sight = stockScope{}
	}
	infra, _, hidden := h.infraPlacesFor(ctx, "energiedaten", sight, h.infraTreeFor(r))
	visible := make(map[string]bool, len(infra))
	for _, n := range infra {
		visible[n.ID] = true
	}
	node := d.Filter.Infra
	if node != "" && hidden[node] && !d.Filter.Locked {
		d.Filter.InfraLabel = tr(d.Lang, "Anlage ohne Zugang") // fremde Anlage nie beim Namen nennen
	}
	f := &plantFrame{Kind: plantMeters, Page: "list", CanNew: workAct{OK: d.CanCreate}}
	if d.Tab == "settings" {
		f.Page = "settings"
	}
	if !d.CanCreate {
		f.CanNew.Why = permWhy(d.Lang, h.workPermLabels(r)(permEnergyEdit), false, nil)
	}
	rowURL := func(m MeterRow) string {
		n := ""
		if visible[m.InfraID] {
			n = m.InfraID
		}
		return meterPageURL(q, "infra", n, "meter", m.ID)
	}
	for i := range d.Rows {
		d.Rows[i].URL = rowURL(d.Rows[i])
	}
	sel := q.Get("meter")
	if f.Page == "list" && bareUUIDRe.MatchString(sel) { // nur diese Messstelle zeigen
		var only []MeterRow
		for _, row := range d.Rows {
			if strings.EqualFold(row.ID, sel) {
				only = append(only, row)
			}
		}
		d.Rows, d.Total = only, len(only)
		d.FilterOn = d.FilterOn || len(only) == 0 // „passt nicht“ statt „noch keine angelegt“
		if len(only) == 1 {
			d.Selected, f.Meter = &only[0], &only[0]
		}
		d.ListURL = meterPageURL(q, "infra", node, "liste", "1")
	} else {
		sel = ""
	}
	if q.Get("embed") != "1" {
		v := buildMeterTree(meterTreeInput{Infra: infra, Hidden: hidden, Rows: rows, Node: node, SelID: sel, Query: q, Lang: d.Lang})
		v.View = meterTreeViewMode(q)
		if f.Meter != nil {
			v.View = "detail"
		}
		if loadErr != nil {
			labTreeFailed(&v, d.Lang)
		}
		f.Tree = &v
	}
	attachPlantFrame(&d.BaseData, f)
}

// meterRowsList: die Messstellen ohne Anlagenfilter (Baum).
func meterRowsList(filter energie.Filter) energie.Filter {
	filter.InfraID = ""
	return filter
}

// attachWatchFrame: Baum und Menüband der Schnellübersicht (nur neuer Rahmen).
func (h *Handler) attachWatchFrame(r *http.Request, data *PlantWatchData, node string, only bool) {
	q := r.URL.Query()
	ctx := r.Context()
	f := &plantFrame{Kind: plantWatchKind, Page: "list", Board: data.Board, Boards: data.Boards, Node: node, Only: only}
	if q.Get("embed") != "1" {
		cs := h.constructionSight(r)
		tree := h.infraTreeFor(r)
		var cards []string
		if data.Board != nil {
			if data.Board.Items == nil {
				h.loadWatchContent(ctx, data.Board)
			}
			walkInfra(tree, "", func(n InfraNodeView, _ string) {
				if !cs.Locked(n.ID) && (data.Board.Items[n.ID] || data.Board.Types[n.Type]) {
					cards = append(cards, n.ID)
				}
			})
		}
		sight, err := h.stockScopeFor(r, "infrastructure.view", "infrastructure.edit")
		if err != nil {
			componentLog("schnelluebersicht").Error().Err(err).Msg("abteilungen für den anlagenbaum")
			sight = stockScope{}
		}
		own := make(map[string]bool, len(cards)) // die Karten nennen diese Anlagen schon
		for _, id := range cards {
			own[id] = true
		}
		infra, _, _ := h.infraPlacesWith(ctx, "schnelluebersicht", sight, tree, own)
		boardID := ""
		if data.Board != nil {
			boardID = data.Board.ID
		}
		v := buildWatchTree(watchTreeInput{Infra: infra, Cards: cards, Boards: data.Boards, BoardID: boardID, Node: node, Only: only, Lang: data.Lang})
		v.View = "tree"
		if data.Board == nil || data.Edit != nil || q.Has("anlage") || q.Has("liste") || q.Has("only") || q.Has("msg") || q.Has("err") {
			v.View = "list"
		}
		f.Tree = &v
	}
	attachPlantFrame(&data.BaseData, f)
}

// ── Menüband ──────────────────────────────────────────────

func plantPageActs(b *BaseData) pageActs {
	if b.Plant.Kind == plantWatchKind {
		return watchPageActs(b)
	}
	return meterPageActs(b)
}

func meterPageActs(b *BaseData) pageActs {
	f := b.Plant
	l := func(s string) string { return tr(b.Lang, s) }
	clear := map[string]string{"meter": "", "new": "", "tab": "", "notice": "", "err": "", "liste": ""}
	a := pageActs{Std: defaultStd(b, tplListe)}
	with := func(k, v string) map[string]string {
		m := map[string]string{}
		for key, val := range clear {
			m[key] = val
		}
		m[k] = v
		return m
	}
	neu := stdItem{Label: l("Neue Messstelle"), Href: listURL("/energy/meters", b.reqQuery, with("new", "1"))}
	if !f.CanNew.OK {
		neu.Href, neu.Why = "", f.CanNew.Why
	}
	a.Std.Item[stdNew] = neu
	a.Std.Item[stdSave] = stdItem{Why: l("Gespeichert wird in der Zeile der Messstelle.")}
	a.Std.Item[stdCancel] = stdItem{Why: l("Gespeichert wird in der Zeile der Messstelle.")}

	row := f.Meter
	item := func(key, label, icon, what string, ok bool, why string) ribbonItem {
		it := ribbonItem{Key: key, Label: l(label), Icon: icon}
		switch {
		case row == nil:
			it.Why = l("Erst eine Messstelle wählen – in der Liste oder links im Baum.")
		case !ok:
			it.Why = l(why)
		default:
			it.Action, it.Arg = "meter-row", what+":"+row.ID
		}
		return it
	}
	const noRight = "Dafür fehlt das Recht an diesem Eintrag."
	a.Band = append(a.Band, ribbonGroup{Label: l(meterBandGroup), Items: []ribbonItem{
		item("meter-edit", "Bearbeiten", "ti-edit", "edit", row != nil && row.CanEdit, noRight),
		item("meter-thr", "Schwellwerte", "ti-bell-ringing", "thr", true, ""),
		item("meter-ver", "Fassungen", "ti-history", "ver", row != nil && row.Calc, "Fassungen gibt es nur bei berechneten Messstellen."),
		item("meter-delete", "Löschen", "ti-trash", "delete", row != nil && row.CanDelete, noRight),
	}})
	a.Band = append(a.Band, ribbonGroup{Label: l("Ansichten"), Items: []ribbonItem{
		{Key: "meter-list", Label: l("Messstellen"), Icon: "ti-gauge", On: f.Page == "list",
			Href: listURL("/energy/meters", b.reqQuery, with("liste", "1"))},
		{Key: "meter-settings", Label: l("Einstellungen"), Icon: "ti-settings", On: f.Page == "settings",
			Href: "/energy/meters?tab=settings"},
	}})
	return a
}

func watchPageActs(b *BaseData) pageActs {
	f := b.Plant
	l := func(s string) string { return tr(b.Lang, s) }
	a := pageActs{Std: defaultStd(b, tplListe)}
	a.Std.Item[stdNew] = stdItem{Label: l("Neue Übersicht"), Href: "/plant-watch?edit=new"}
	a.Std.Item[stdSave] = stdItem{Why: l("Gespeichert wird im Formular.")}
	a.Std.Item[stdCancel] = stdItem{Why: l("Gespeichert wird im Formular.")}

	board := ""
	if f.Board != nil {
		board = f.Board.ID
	}
	edit := ribbonItem{Key: "watch-edit", Label: l("Bearbeiten"), Icon: "ti-edit"}
	switch {
	case f.Board == nil:
		edit.Why = l("Noch keine Übersicht.")
	case !f.Board.CanEdit:
		edit.Why = l("Bearbeiten darf, wer die Übersicht angelegt hat oder Übersichten einrichten darf.")
	default:
		edit.Href = watchURL(board, "", false, "edit", board)
	}
	items := []ribbonItem{edit}
	if len(f.Boards) > 0 {
		sw := ribbonItem{Key: "watch-switch", Label: l("Übersicht wechseln"), Icon: "ti-arrows-exchange"}
		for _, x := range f.Boards {
			sw.Menu = append(sw.Menu, ribbonItem{Key: "watch-b-" + x.ID, Label: x.Name, Icon: x.Icon, Href: watchURL(x.ID, "", false), On: x.ID == board})
		}
		items = append(items, sw)
	}
	only := ribbonItem{Key: "watch-only", Label: l("Nur Auffälliges"), Icon: "ti-filter", On: f.Only}
	if f.Board == nil {
		only.Why, only.On = l("Noch keine Übersicht."), false
	} else {
		only.Href = watchURL(board, f.Node, !f.Only)
	}
	items = append(items, only)
	open := ribbonItem{Key: "watch-open", Label: l("Anlage öffnen"), Icon: "ti-arrow-right"}
	if f.Node == "" {
		open.Why = l("Erst eine Anlage wählen – links im Baum.")
	} else {
		open.Href = "/infrastructure/" + url.PathEscape(f.Node)
	}
	a.Band = []ribbonGroup{{Label: l(watchBandGroup), Items: items}, {Label: l("Anlage"), Items: []ribbonItem{open}}}
	return a
}
