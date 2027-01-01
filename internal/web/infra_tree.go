package web

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/go-chi/chi/v5"
)

// Anlagen › Infrastruktur im neuen Rahmen (Baum und Detail, Entwurf docs/superpowers/specs/
// 2026-12-01-seitenaufbau-baum-detail-design.md, 0.82.156): links der Anlagenbaum selbst
// (gemeinsamer Kern assembleTree, Vorlage work-tree, Ziehen mit pdh-tree-drag.js), in der Mitte
// die Liste mit Kurzansicht bzw. die Anlagenseite mit allen Reitern. Rechte und Sicht wie die
// bisherige Seite (canViewInfra, Anlagen im Bau über infraTreeFor); der klassische Rahmen
// bekommt nichts davon (BaseData.InfraFrame bleibt nil).

const infraTreeKind = "infrastructure"

// infraFrame: Daten der Infrastrukturseiten im neuen Rahmen (BaseData.InfraFrame).
type infraFrame struct {
	Tree *treeView
	Page string // list | detail
	// ID, Name, Parent: die gewählte Anlage (Detailseite bzw. aufgeklappte Zeile), "" = keine.
	ID, Name string
	Edit     bool              // Bearbeiten-Recht an genau dieser Anlage
	Locked   bool              // Hinweisseite „Anlage im Bau“: alle Tasten grau mit Grund
	Tabs     []workTab         // Reiter der Anlagenseite für diese Anlage
	Prj      *infraProjectBand // Gruppe „Projekt“ (Projektmodus); nil = nicht zeigen
	SiteEdit bool              // Taste „Lageplan Gelände“ (Bearbeiten ohne Abteilungsbeschränkung)
}

// infraProjectBand: Stand des Projektmodus der gewählten Anlage für das Menüband.
type infraProjectBand struct {
	ProjectID string // Projekt, falls die Anlage im Bau ist (auch geerbt)
	Own       bool   // sie trägt das Kennzeichen selbst
	CanSwitch bool   // Sonderrecht „Anlagen im Bau“ an ihr
}

// infraTabFlags: welche Reiter eine Anlage hat – dieselben Bedingungen wie infra_detail.gohtml.
type infraTabFlags struct {
	Type                                                    string
	CanEdit, HideMachine, HMI, ESPPDH, Gauge, Top, Readings bool
	BM                                                      bool // Betriebsmittel gebucht
	SitePlan                                                bool // Reiter „Lageplan“ (Bearbeiten an dieser Anlage)
	Tooling                                                 bool // Reiter „Werkzeuge“ (nur neuer Rahmen)
	Lab                                                     bool // Reiter „Laborprüfungen“ (nur neuer Rahmen)
}

// infraDetailTabs: die Reiter in der Reihenfolge der Vorlage (TestInfraDetailTabsMatchTemplate).
func infraDetailTabs(f infraTabFlags) []workTab {
	all := []struct {
		show bool
		tab  workTab
	}{
		{true, workTab{"overview", "Übersicht", "ti-layout-dashboard"}},
		{f.CanEdit, workTab{"master", "Stammdaten", "ti-edit"}},
		{true, workTab{"checks", "Prüfungen & Nachweise", "ti-clipboard-check"}},
		{f.Type == chamberType, workTab{"chamber", "Bauteile", "ti-temperature"}},
		{!f.HideMachine, workTab{"easy", "Meldetexte", "ti-hand-finger"}},
		{!f.HideMachine, workTab{"setup", "Rüsttasten", "ti-player-play"}},
		{!f.HideMachine, workTab{"downtime", "Stillstandsgründe", recordIcon("downtime")}},
		{true, workTab{"work", "Arbeitszeiten", "ti-clock-hour-4"}},
		{true, workTab{"records", "Vorgänge", "ti-list-details"}},
		{true, workTab{"timebook", "Zeitbuchungen", "ti-clock-hour-4"}},
		{true, workTab{"parts", "Ersatzteile", "ti-package"}},
		{f.BM, workTab{"bm", "Betriebsmittel", "ti-hand-grab"}},
		{true, workTab{"events", "Anlagen-Historie", "ti-timeline"}},
		{true, workTab{"fields", "Feldsätze", "ti-forms"}},
		{true, workTab{"docs", "Dokumente", "ti-paperclip"}},
		{f.SitePlan, workTab{"plan", "Lageplan", "ti-map-2"}},
		{f.HMI, workTab{"hmi", "HMI", "ti-device-desktop-analytics"}},
		{f.ESPPDH, workTab{"esppdh", "ESPPDH", "ti-cpu"}},
		{f.Gauge, workTab{"gauges", "Messmittel", "ti-ruler-measure"}},
		{f.Tooling, workTab{"werkzeuge", "Werkzeuge", "ti-blade"}},
		{f.Lab, workTab{"labor", "Laborprüfungen", "ti-flask"}},
		{f.Readings, workTab{"readings", "Messwerte", "ti-chart-line"}},
		{f.Top, workTab{"firma", "Firma", "ti-building"}},
		{true, workTab{"links", "Verknüpfungen", "ti-link"}},
		{true, workTab{"history", "Änderungen", "ti-history"}},
	}
	var out []workTab
	for _, x := range all {
		if x.show {
			out = append(out, x.tab)
		}
	}
	return out
}

// infraTabsFor: die Reiter der Anlage für die angemeldete Person (Kurzansicht).
func (h *Handler) infraTabsFor(r *http.Request, id, typ, parentID string, canEdit bool) []workTab {
	hmi := h.hmiPermsFor(r)
	hmi.Kiosk = h.kioskPerm(r, permHMIKiosk, id)
	return infraDetailTabs(infraTabFlags{Type: typ, CanEdit: canEdit, HideMachine: infraDetailHideTabs(typ),
		HMI: hmi.View || hmi.Manage || hmi.Kiosk, ESPPDH: h.infraESPPDHTab(r, id), Gauge: h.infraGaugeTab(r, id), Readings: h.infraReadingsTab(r, id), Tooling: h.infraToolingTab(r, id), Lab: h.infraLabTab(r, id),
		Top: companyTabFor(parentID, h.canViewInfra(r)), BM: h.infraBMTab(r.Context(), id),
		SitePlan: canEdit && h.hasPermRec(r, permSitePlanEdit, "infrastructure", id)})
}

// infraTreeInput: Eingaben von buildInfraTree. Nodes: der sichtbare Baum (mit Bau-Sperre, ggf.
// nach der Kategorie gestutzt); All: derselbe Baum ohne Kategorie (für die Zeile „x Gebäude …“).
type infraTreeInput struct {
	Nodes, All   []InfraNodeView
	Sel          string // gewählte bzw. aufgeklappte Anlage
	Tag, TagName string
	Move         bool // Bearbeiten-Recht: Griffe zum Ziehen und Ziel „ganz oben“ (wie die alte Seite)
	Lang         string
}

// infraTreeURL: Adresse einer Anlagenseite bzw. der Liste; die Kategorie der Adresse bleibt.
func infraTreeURL(id, tag string) string {
	v := url.Values{}
	if tag != "" {
		v.Set("tag", tag)
	}
	if id == "" {
		v.Set("liste", "1") // am Handy die Liste zeigen, nicht den Baum
		return "/infrastructure?" + v.Encode()
	}
	return stockURL("/infrastructure/"+url.PathEscape(id), v)
}

// buildInfraTree: der Anlagenbaum ohne Datenbank.
func buildInfraTree(in infraTreeInput) treeView {
	flat := infraFlat(in.Nodes)
	nodes := make([]treeFlat, 0, len(flat))
	mark := map[string]bool{}
	for _, n := range flat {
		nodes = append(nodes, treeFlat{ID: n.ID, ParentID: n.ParentID, Name: n.Name, Path: n.Path, Icon: n.TypeIcon,
			Tier: nodeTier("infra", n.Type), Locked: n.Locked, Construction: n.Construction})
	}
	if in.Sel != "" {
		mark[in.Sel] = true
	}
	counts := infraTypeCounts(infraFlat(in.All))
	v := treeView{Kind: infraTreeKind, Base: "/infrastructure", Plural: tr(in.Lang, "Anlagen"), Selected: in.Sel,
		ListURL: infraTreeURL("", in.Tag), RootLabel: tr(in.Lang, "Alle Anlagen"), TreeLabel: tr(in.Lang, "Anlagen"),
		FilterNodes: true, NoCounts: true,
		Summary: infraSummary(in.Lang,
			counts["building"], counts["line"], counts["plant"], counts["device"])}
	if in.Tag != "" { // der Kategorie-Filter der Adresse bleibt sichtbar und lässt sich aufheben
		name := in.TagName
		if name == "" {
			name = tr(in.Lang, "gewählte Kategorie")
		}
		v.Chips = []workChip{
			{Key: "", Label: tr(in.Lang, "Alle Kategorien"), URL: infraTreeURL("", ""), Count: -1},
			{Key: in.Tag, Label: fmt.Sprintf(tr(in.Lang, "Kategorie: %s"), name), URL: infraTreeURL("", in.Tag), Count: -1, Active: true},
		}
	}
	v.Nodes, _, v.Total = assembleTree(treeAssembleInput{Nodes: nodes, KeepEmpty: true, Mark: mark, Movable: in.Move,
		NoCounts: true, NodeURL: func(id string) string { return infraTreeURL(id, in.Tag) }})
	if in.Move {
		v.MoveURL, v.TopDrop = "/infrastructure/", true
	}
	v.BackURL = v.ListURL
	return v
}

// infraTreeViewMode: was am Handy zuerst zu sehen ist (tree | list).
func infraTreeViewMode(q url.Values) string {
	for _, k := range []string{"liste", "open", "zustand", "tag", "new", "bulk", "kopieren", "msg", "err"} {
		if q.Get(k) != "" {
			return "list"
		}
	}
	return "tree"
}

func (h *Handler) infraTagName(ctx context.Context, tag string) string {
	var name string
	if h.db != nil && tag != "" {
		if err := h.db.QueryRow(ctx, `SELECT name FROM categories WHERE id::text = $1`, tag).Scan(&name); err != nil {
			return ""
		}
	}
	return name
}

// attachInfraFrame: Baum und Menüband der Infrastrukturseiten (nur neuer Rahmen, eingebettet
// ohne Baum). nodes = der sichtbare Baum (infraTreeFor); sel = Anlage der Detailseite bzw. die
// aufgeklappte Zeile.
func (h *Handler) attachInfraFrame(r *http.Request, b *BaseData, f *infraFrame, nodes []InfraNodeView, sel string) {
	if b == nil || !b.NewFrame {
		return
	}
	q := r.URL.Query()
	if q.Get("embed") != "1" {
		shown := nodes
		if ids := h.categoryFilterIDs(r, "infrastructure"); ids != nil {
			shown = pruneInfraTree(nodes, ids)
		}
		tag := q.Get("tag")
		v := buildInfraTree(infraTreeInput{Nodes: shown, All: nodes, Sel: sel, Tag: tag, TagName: h.infraTagName(r.Context(), tag),
			Move: b.CanEditInfra, Lang: b.Lang})
		v.View = "detail"
		if f.Page == "list" {
			v.View = infraTreeViewMode(q)
		}
		f.Tree = &v
	}
	f.SiteEdit = h.hasPermEverywhere(r, permSitePlanEdit)
	b.InfraFrame = f
	b.RecState = h.infraRecState(r, f) // Taste Status (record_status_ribbon.go)
	b.Settings = nil                   // nie zwei Bäume (settings_frame.go)
	b.Ribbon = ribbonFor(b)
}

// ── Menüband ──────────────────────────────────────────────

const (
	infraBandGroup = "Anlage" // aria-label der Gruppen, die die Kurzansicht tauscht
	infraTabsGroup = "Reiter"
)

func infraFramePageActs(b *BaseData) pageActs {
	f := b.InfraFrame
	l := func(s string) string { return tr(b.Lang, s) }
	std := infraStd(b)
	if f.ID != "" { // die gewählte Anlage kennt der Server
		std.Sel, std.SelName, std.Into, std.Can = f.ID, f.Name, "-", infraStdCan(f.Edit)
		if f.Edit {
			std.Into = "cut copy"
		} else if b.CanEditInfra {
			for _, k := range []stdKey{stdNew, stdBulk, stdCut, stdMark} {
				std.Item[k] = stdItem{Why: l("Dafür fehlt das Recht an diesem Eintrag.")}
			}
		}
	}
	pick := l("Erst eine Anlage wählen – in der Liste oder links im Baum.")
	if f.Locked { // Hinweisseite statt der Anlage: hier gibt es weder Formulare noch Auswahl
		pick = l("Diese Anlage ist im Bau.")
		std.Into = "-"
		for _, k := range stdOrder {
			std.Item[k] = stdItem{Why: pick}
		}
	}
	base := "/infrastructure/" + url.PathEscape(f.ID)
	link := func(key, label, icon, href string, blank bool) ribbonItem {
		it := ribbonItem{Key: key, Label: l(label), Icon: icon, Href: href, Blank: blank}
		if f.ID == "" {
			it.Href, it.Why = "", pick
		}
		return it
	}
	var acts []ribbonItem
	if f.Page == "list" {
		acts = append(acts, link("infra-open", "Öffnen", "ti-arrow-right", base, false))
	}
	acts = append(acts, link("infra-qr", "QR & Vorgänge", "ti-qrcode", "/a/"+url.PathEscape(f.ID), false))
	easy := link("infra-easy", "Easy-Mode testen", "ti-hand-finger", "/e/"+url.PathEscape(f.ID)+"?test=1", true)
	if !b.CanManageRoles {
		easy.Href, easy.Why = "", l("Dafür fehlt das Recht.")
	}
	move := link("infra-move", "Verschieben nach …", "ti-arrows-move", base+"?verschieben=1", false)
	if f.ID != "" && !f.Edit {
		move.Href, move.Why = "", l("Dafür fehlt das Recht an diesem Eintrag.")
	}
	acts = append(acts, easy,
		link("infra-label", "QR-Etikett drucken", "ti-printer", "/a/labels?infra="+url.QueryEscape(f.ID), true),
		link("infra-labels-sub", "QR-Etiketten inkl. Unteranlagen", "ti-qrcode", "/a/labels?infra="+url.QueryEscape(f.ID)+"&sub=1", true),
		move)

	tabs := ribbonItem{Key: "infra-tabs", Label: l("Reiter"), Icon: "ti-layout-rows"}
	if f.ID == "" {
		tabs.Why = pick
	}
	for _, t := range f.Tabs {
		tabs.Menu = append(tabs.Menu, ribbonItem{Key: "rtab-" + t.Key, Label: l(t.Label), Icon: t.Icon, Href: base + "?tab=" + t.Key})
	}

	a := pageActs{Std: std, Band: []ribbonGroup{{Label: l(infraBandGroup), Items: acts}, {Label: l(infraTabsGroup), Items: []ribbonItem{tabs}}}}
	if f.SiteEdit {
		a.Band = append(a.Band, ribbonGroup{Label: l("Lageplan"), Items: []ribbonItem{{Key: "infra-siteplan", Label: l("Lageplan Gelände"),
			Icon: "ti-map-2", Href: "/lageplan/gelaende", Tip: l("Startbild der Auswahl „Lageplan“ bearbeiten")}}})
	}
	if p := f.Prj; p != nil && f.ID != "" && !f.Locked {
		a.Band = append(a.Band, infraProjectGroup(b, base, p))
	}
	if f.Page == "list" {
		q := b.reqQuery
		a.Band = append(a.Band,
			ribbonGroup{Label: l("Etiketten"), Items: []ribbonItem{{Key: "infra-labels-all", Label: l("QR-Etiketten aller Anlagen"),
				Icon: "ti-qrcode", Href: "/a/labels?infra_all=1", Blank: true}}},
			listBandGroup(b, listURL("/infrastructure", q, map[string]string{"export": "csv", "open": "", "liste": "", "msg": "", "err": ""})))
	}
	return a
}

// infraProjectGroup: Gruppe „Projekt“ der Anlagenseite – ohne Recht oder außerhalb eines Baus grau mit Grund.
func infraProjectGroup(b *BaseData, base string, p *infraProjectBand) ribbonGroup {
	l := func(s string) string { return tr(b.Lang, s) }
	card := base + "?tab=master#construction-card"
	mode := ribbonItem{Key: "prj-mode", Label: l("Projektmodus"), Icon: "ti-barrier-block", Href: card}
	members := ribbonItem{Key: "prj-members", Label: l("Mitglieder"), Icon: "ti-users"}
	over := ribbonItem{Key: "prj-handover", Label: l("In Betrieb übergeben"), Icon: "ti-transfer-in"}
	if !p.CanSwitch {
		mode.Href, mode.Why = "", l("Dafür fehlt das Recht ‚Anlagen im Bau‘.")
		over.Why = mode.Why
	}
	switch {
	case p.ProjectID == "":
		members.Why = l("Diese Anlage ist nicht im Bau.")
		over.Why = members.Why
	case !p.Own && over.Why == "":
		over.Why = l("Übergeben wird an der übergeordneten Anlage, die im Bau ist.")
	}
	if p.ProjectID != "" {
		members.Href = "/projects/" + url.PathEscape(p.ProjectID)
	}
	if over.Why == "" {
		over.Href = base + "?tab=master#handover"
	}
	return ribbonGroup{Label: l("Projekt"), Items: []ribbonItem{mode, members, over}}
}

// infraBriefGroups: aus dem Band der Liste die Gruppen, die die Kurzansicht tauscht.
func infraBriefGroups(b *BaseData) []ribbonGroup {
	a := infraFramePageActs(b)
	out := []ribbonGroup{standardEditGroup(b, a.Std)}
	for _, g := range a.Band {
		if g.Label == tr(b.Lang, infraBandGroup) || g.Label == tr(b.Lang, infraTabsGroup) || g.Label == tr(b.Lang, recStateGroupLabel) {
			out = append(out, g)
		}
	}
	return out
}

// ── Liste (neuer Rahmen) ──────────────────────────────────

// infraListRow: eine Zeile der Liste in der Mitte (Baumreihenfolge, eingerückt).
type infraListRow struct {
	InfraNodeView
	Depth int
	URL   string // Anlagenseite samt Kategorie-Filter der Liste
}

// Pad: Einrückung in Pixeln.
func (r infraListRow) Pad() int { return 14 * r.Depth }

func infraListRows(tree []InfraNodeView) []infraListRow {
	flat := infraFlat(tree)
	depths := infraDepths(flat)
	out := make([]infraListRow, 0, len(flat))
	for _, n := range flat {
		out = append(out, infraListRow{InfraNodeView: n, Depth: depths[n.ID]})
	}
	return out
}

// writeInfraCSV: die gezeigte Liste als CSV (gesperrte Anlagen nur mit Name und Typ).
func writeInfraCSV(w http.ResponseWriter, rows []infraListRow, lang string) {
	head := []string{tr(lang, "Name"), tr(lang, "Pfad"), tr(lang, "Typ"), tr(lang, "Standort"), tr(lang, "Hersteller"),
		tr(lang, "Modell"), tr(lang, "Seriennummer"), tr(lang, "Kostenstelle")}
	out := make([][]string, 0, len(rows))
	for _, n := range rows {
		maker := n.ManufacturerName
		if maker == "" {
			maker = n.Manufacturer
		}
		cc := ""
		if n.CostCenterName != "" {
			cc = n.CostCenterNumber + " - " + n.CostCenterName
		}
		out = append(out, []string{n.Name, n.Path, tr(lang, n.TypeLabel), n.Location, maker, n.Model, n.SerialNo, cc})
	}
	writeListCSV(w, "anlagen.csv", head, out)
}

// ── Kurzansicht ──────────────────────────────────────────

type infraBriefData struct {
	Node                     InfraNodeView
	Parent                   string
	Partners                 []PartnerLink
	Dept, Responsible        string
	DeptInherited, Inherited bool
	Children                 []InfraNodeView
	Lang                     string
	Groups                   []ribbonGroup
}

func (d infraBriefData) Language() string { return d.Lang }

// InfraBrief: GET /infrastructure/{id}/brief – Kurzansicht unter der Zeile der Anlagenliste.
// Sicht wie die Anlagenseite (canViewInfra; Anlagen im Bau fängt die Middleware ab).
func (h *Handler) InfraBrief(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !h.canViewInfra(r) {
		infraForbidden(w)
		return
	}
	if !bareUUIDRe.MatchString(id) || h.db == nil {
		http.NotFound(w, r)
		return
	}
	ctx := r.Context()
	node, err := h.infra.GetByID(ctx, id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	lang := h.requestLang(r)
	d := infraBriefData{Node: infraNodeView(node), Lang: lang}
	d.Node.Children = nil
	d.Partners, _, _ = h.infraPartnerLinks(ctx, id)
	_, d.Dept, d.DeptInherited = h.infraEffectiveDept(ctx, id)
	resp := h.infraEffectiveResp(ctx, id)
	d.Responsible, d.Inherited = resp.Name, resp.FromID != ""
	if d.Node.ParentID != "" {
		d.Parent = h.infraPath(ctx, d.Node.ParentID)
	}
	cs, project := h.constructionTreeSight(r)
	if children, err := h.infra.List(ctx, &id, ""); err == nil {
		for _, c := range children {
			d.Children = append(d.Children, infraNodeView(c))
		}
		sortInfraNodes(d.Children)
		d.Children = markConstruction(d.Children, cs, project)
	} else {
		componentLog("infrastruktur").Error().Err(err).Msg("kurzansicht: unteranlagen")
	}
	b := h.baseData(r, "infrastructure", node.Name, "")
	edit := b.CanEditInfra && h.hasPermRec(r, "infrastructure.edit", "infrastructure", id)
	b.InfraFrame = &infraFrame{Page: "list", ID: id, Name: d.Node.Name, Edit: edit,
		Tabs: h.infraTabsFor(r, id, d.Node.Type, d.Node.ParentID, b.CanEditInfra)}
	b.RecState = h.recStateFor(r, "infrastructure", id) // Taste „Status“ der aufgeklappten Zeile
	d.Groups = infraBriefGroups(&b)
	// Partnerverweise ohne den Hersteller, der schon als eigene Zeile steht
	d.Partners = slices.DeleteFunc(d.Partners, func(p PartnerLink) bool { return strings.EqualFold(p.Role, "manufacturer") })
	w.Header().Set("Cache-Control", "no-store")
	h.renderFragment(w, "infra-brief", d)
}

// infraSummary: Zählzeile unter dem Anlagenbaum.
func infraSummary(lang string, buildings, lines, plants, devices int) string {
	return strings.Join([]string{countText(lang, buildings, "Gebäude", "Gebäude"), countText(lang, lines, "Linie", "Linien"),
		countText(lang, plants, "Anlage", "Anlagen"), countText(lang, devices, "Gerät", "Geräte")}, " · ")
}
