package web

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
)

// KVP im neuen Rahmen (Baum und Detail wie bei den Vorgängen, 0.82.157): links der Anlagenbaum mit
// den Vorschlägen als Blättern samt „Ohne Anlage“, in der Mitte Liste bzw. Vorschlag, alle Funktionen
// im Menüband. Gemeinsame Teile: assembleTree über labAssemble (lab_tree.go), Vorlage work-tree,
// pdh-tree.js. Der klassische Rahmen bekommt nichts davon (BaseData.KVP bleibt nil).
//
// Sicht: Namen von Anlagen erscheinen nur, wenn die Anlage in einer Abteilung mit Ansichtsrecht liegt
// oder an einem gezeigten Vorschlag steht (dort nennt ihn die Zeile schon immer). Fremde Vorfahren
// bekommen keinen Namen.

const (
	kvpTreeKind   = "kvp"
	kvpFrameLimit = 5000
	kvpBandGroup  = "Vorschlag" // aria-label der Gruppen, die die Kurzansicht tauscht
	kvpTabsGroup  = "Reiter"
)

// kvpFilterKeys: Parameter, die jeder Verweis des neuen Rahmens mitnimmt.
var kvpFilterKeys = []string{"status", "category", "q", "ort", "gruppe", "year"}

// kvpFrame: Daten der KVP-Seiten im neuen Rahmen (BaseData.KVP).
type kvpFrame struct {
	Tree                *treeView
	Page                string // list | detail | view (Dashboard, Board, Regeln)
	Tab                 string
	ID, Name            string
	Query               url.Values // bleibende Filter der Adresse
	ShowDash, ShowBoard bool
	Grouped             bool
	Acts                kvpActs
}

type kvpActs struct {
	Open, Edit, Assess, Measures, Next, Print, Delete workAct
}

// kvpDetailTabs: die Reiter der Detailseite (kvp_detail.gohtml).
var kvpDetailTabs = []workTab{{"overview", "Vorschlag", ""}, {"assess", "Bewertung", "ti-scale"},
	{"pdca", "PDCA & Maßnahmen", "ti-refresh"}, {"comments", "Kommentare", "ti-message"}, {"fields", "Feldsätze", "ti-forms"},
	{"docs", "Vorher/Nachher", "ti-paperclip"}, {"links", "Verknüpfungen", "ti-link"}, {"history", "Historie", "ti-history"}}

// kvpListURL: Liste der Vorschläge mit den bleibenden Filtern.
func kvpListURL(q url.Values, extra ...string) string {
	return labLink("/kvp", q, kvpFilterKeys, append([]string{"tab", "ideas"}, extra...)...)
}

// kvpDetailURL: Detailseite mit den bleibenden Filtern der Liste.
func kvpDetailURL(id string, q url.Values, extra ...string) string {
	return labLink("/kvp/"+url.PathEscape(id), q, kvpFilterKeys, extra...)
}

// kvpBriefURL: Kurzansicht mit den bleibenden Filtern – ihr Menüband führt sie zur Detailseite weiter.
func kvpBriefURL(id string, q url.Values) string {
	return kvpDetailURL(id, nil) + "/brief" + strings.TrimPrefix(labLink("/", q, kvpFilterKeys), "/")
}

// kvpKeepFilters ergänzt im Ziel einer Weiterleitung die Filter der Seite, von der das Formular kam
// (gleicher Server, KVP-Seite) – so gehen sie beim Speichern nicht verloren.
func kvpKeepFilters(r *http.Request, target string) string {
	ref, err := url.Parse(r.Referer())
	if err != nil || ref.Host != r.Host || (ref.Path != "/kvp" && !strings.HasPrefix(ref.Path, "/kvp/")) {
		return target
	}
	u, err := url.Parse(target)
	if err != nil {
		return target
	}
	q, old, changed := u.Query(), ref.Query(), false
	for _, k := range kvpFilterKeys {
		if !q.Has(k) && old.Get(k) != "" {
			q.Set(k, old.Get(k))
			changed = true
		}
	}
	if !changed {
		return target
	}
	u.RawQuery = q.Encode()
	return u.String()
}

// kvpShown: die Vorschläge zum Filter, wie die Liste sie zeigt (ohne Knoten des Baums).
func (h *Handler) kvpShown(ctx context.Context, f kvpFilter, uid string, limit int) ([]kvpIdea, error) {
	switch f.Status {
	case "all": // alle offenen (Kategorie-Links aus dem Dashboard)
		f.Status = ""
	case "mine": // eigene, inkl. Archiv
		f.Status, f.Mine = "", uid
		open, err := h.listKVPErr(ctx, f, limit)
		if err != nil {
			return nil, err
		}
		f.Status = "archive"
		old, err := h.listKVPErr(ctx, f, limit)
		return append(open, old...), err
	}
	return h.listKVPErr(ctx, f, limit)
}

// kvpPlaces: die Anlagen für Baum und Gruppen (siehe oben zur Sicht).
func (h *Handler) kvpPlaces(r *http.Request, ideas []kvpIdea) (labPlaces, error) {
	p := labPlaces{Depts: map[string]string{}}
	nodes, err := h.infraTreeForErr(r)
	if err != nil {
		componentLog("kvp").Error().Err(err).Msg("kvp-baum: anlagen")
	}
	sight, serr := h.stockScopeFor(r, permKVPView)
	if serr != nil {
		componentLog("kvp").Error().Err(serr).Msg("kvp-baum: abteilungen")
		sight, err = stockScope{}, serr
	}
	own := map[string]bool{}
	for _, k := range ideas {
		if k.InfraID != "" {
			own[k.InfraID] = true
		}
	}
	p.Infra, p.Path, p.Hidden = h.infraPlacesWith(r.Context(), "kvp", sight, nodes, own)
	return p, err
}

// kvpTreeInput: Eingaben von buildKVPTree.
type kvpTreeInput struct {
	Places      labPlaces
	Ideas       []kvpIdea
	Chips       []kvpChip
	Status      string
	Node, SelID string
	Query       url.Values
	Lang        string
}

// buildKVPTree: der Baum der Vorschläge ohne Datenbank.
func buildKVPTree(in kvpTreeInput) treeView {
	q := in.Query
	link := func(extra ...string) string { return kvpListURL(q, extra...) }
	v := treeView{Kind: kvpTreeKind, Base: "/kvp", Plural: tr(in.Lang, "KVP-Vorschläge"), Q: strings.TrimSpace(q.Get("q")),
		ListURL: link("ort", ""), RootLabel: tr(in.Lang, "Alle Vorschläge"), RootIcon: recordIcon("kvp"),
		TreeLabel: tr(in.Lang, "KVP-Vorschläge"), Infra: in.Node, Selected: in.SelID, Chip: in.Status,
		Hidden: []treeParam{{"tab", "ideas"}, {"status", q.Get("status")}, {"category", q.Get("category")},
			{"ort", in.Node}, {"gruppe", q.Get("gruppe")}}}
	for _, c := range in.Chips {
		v.Chips = append(v.Chips, workChip{Key: c.Key, Label: tr(in.Lang, c.Label), URL: link("status", c.Key), Count: c.Count, Active: c.Active})
	}
	leaves := map[string][]treeLeaf{}
	var none []treeLeaf
	found := false
	for _, k := range in.Ideas {
		node := in.Places.orderNode(k.InfraID)
		note := k.Code() + " · " + tr(in.Lang, k.CategoryLabel())
		if k.InPDCA() && k.DueDate != nil {
			note += " · " + fmt.Sprintf(tr(in.Lang, "fällig %s"), k.DueLabel())
		}
		l := treeLeaf{ID: k.ID, Title: k.Title, Icon: recordIcon("kvp"), IconTone: "muted", Note: note,
			URL: link("ort", node, "open", k.ID), Overdue: k.FeedbackOverdue() || k.DueOverdue(),
			StatusLabel: tr(in.Lang, k.StatusLabel()),
			StatusTone:  map[string]string{"b-green": "ok", "b-red": "err", "b-amber": "warn"}[k.StatusClass()]}
		found = found || k.ID == in.SelID
		if node == labNodeNone {
			none = append(none, l)
		} else {
			leaves[node] = append(leaves[node], l)
		}
	}
	labAssemble(&v, labTreeInput{Places: in.Places, Node: in.Node, SelID: in.SelID, Lang: in.Lang}, leaves, none, found, link)
	v.Summary = countLine(in.Lang, v.Total, "Vorschlag", "%d Vorschläge")
	return v
}

// kvpViewMode: was am Handy zuerst zu sehen ist (tree | list).
func kvpViewMode(q url.Values) string {
	for _, k := range []string{"open", "ort", "status", "category", "q", "gruppe", "msg", "err", "create"} {
		if q.Get(k) != "" {
			return "list"
		}
	}
	return "tree"
}

// kvpActsFor: was die Person am Vorschlag darf – dieselben Regeln wie die Detailseite.
func (h *Handler) kvpActsFor(r *http.Request, lang string, k *kvpIdea) kvpActs {
	if k == nil {
		pick := workAct{Why: tr(lang, "Erst einen Vorschlag wählen – in der Liste oder links im Baum.")}
		return kvpActs{pick, pick, pick, pick, pick, pick, pick}
	}
	act := func(ok bool, why string) workAct {
		if ok {
			return workAct{OK: true}
		}
		if k.Final() {
			why = "Der Vorschlag ist abgeschlossen und kann nicht mehr geändert werden."
		}
		return workAct{Why: tr(lang, why)}
	}
	work := h.canWorkKVP(r, k) && !k.Final()
	const workWhy = "Das dürfen die KVP-Steuerung, die Bewertenden und die Umsetzungsverantwortlichen."
	a := kvpActs{
		Open:     workAct{OK: true},
		Print:    workAct{OK: true},
		Edit:     act(h.canEditKVPContent(r, k), "Den Inhalt ändern die KVP-Steuerung oder die Einreichenden, solange noch nicht bewertet ist."),
		Assess:   act(work, workWhy),
		Measures: act(work, workWhy),
		Next:     act(!k.Final() && (len(h.kvpTransitions(r.Context(), r, k)) > 0 || (work && k.InPDCA())), "Hier gibt es keinen nächsten Schritt für dich."),
		Delete:   workAct{OK: true},
	}
	if !h.canManageKVP(r) || !h.isAreaAdmin(r, "kvp", k.ID) {
		a.Delete = workAct{Why: permWhy(lang, h.workPermLabels(r)("kvp.admin"), false, nil)}
	}
	return a
}

// kvpFrameFor: Rahmendaten; k = gewählter Vorschlag (nil = keiner).
func (h *Handler) kvpFrameFor(r *http.Request, lang, page, tab string, k *kvpIdea) *kvpFrame {
	f := &kvpFrame{Page: page, Tab: tab, Query: r.URL.Query(), ShowDash: h.viewsAll(r, "kvp"), ShowBoard: h.mayViewAny(r, "kvp"),
		Grouped: r.URL.Query().Get("gruppe") != "keine"}
	if k != nil {
		f.ID, f.Name = k.ID, k.Code()
	}
	if page != "view" {
		f.Acts = h.kvpActsFor(r, lang, k)
	}
	return f
}

func attachKVPFrame(b *BaseData, f *kvpFrame) {
	b.KVP = f
	b.Settings = nil // nie zwei Bäume (settings_frame.go)
	b.Ribbon = ribbonFor(b)
}

// attachKVPDetail: Baum und Menüband der Detailseite (nur neuer Rahmen, nicht eingebettet).
func (h *Handler) attachKVPDetail(r *http.Request, b *BaseData, k *kvpIdea) {
	if !b.NewFrame || r.URL.Query().Get("embed") == "1" {
		return
	}
	f := h.kvpFrameFor(r, b.Lang, "detail", "", k)
	if h.db != nil {
		q := r.URL.Query()
		ctx := r.Context()
		all := h.viewsAll(r, "kvp")
		var visible []string
		var err error
		if !all {
			visible, err = h.visibleKVPIDsErr(r)
		}
		uid := getUser(r).ID
		filter := kvpFilter{Status: q.Get("status"), Category: q.Get("category"), Query: strings.TrimSpace(q.Get("q")), Restrict: !all, IDs: visible}
		var ideas []kvpIdea
		var chips []kvpChip
		if err == nil {
			ideas, err = h.kvpShown(ctx, filter, uid, kvpFrameLimit)
		}
		if err == nil {
			chips = h.kvpChips(ctx, filter.Status, uid, all, visible)
		}
		places, perr := h.kvpPlaces(r, append([]kvpIdea{*k}, ideas...))
		v := buildKVPTree(kvpTreeInput{Places: places, Ideas: ideas, Chips: chips, Status: filter.Status,
			SelID: k.ID, Query: q, Lang: b.Lang})
		v.View = "detail"
		if err != nil || perr != nil {
			if err != nil {
				componentLog("kvp").Error().Err(err).Msg("kvp-baum laden")
			}
			labTreeFailed(&v, b.Lang)
		}
		f.Tree = &v
	}
	attachKVPFrame(b, f)
}

// ── Menüband ──────────────────────────────────────────────

func kvpPageActs(b *BaseData) pageActs {
	f := b.KVP
	l := func(s string) string { return tr(b.Lang, s) }
	tpl := tplListe
	if f.Page == "detail" {
		tpl = tplDetail
	}
	a := pageActs{Std: defaultStd(b, tpl)}
	create := kvpListURL(f.Query, "create", "1")
	a.Std.Item[stdNew] = stdItem{Label: l("Idee einreichen"), Href: create}
	if f.Page == "detail" {
		a.Std.Item[stdSave] = stdItem{Why: l("Gespeichert wird im Formular.")}
		a.Std.Item[stdCancel] = stdItem{Why: l("Gespeichert wird im Formular.")}
	}
	if f.Page != "view" {
		a.Band = append(a.Band, kvpRecordGroups(b)...)
	}

	view := func(key, tab, label, icon string, ok bool) ribbonItem {
		href := labLink("/kvp", f.Query, kvpFilterKeys, "tab", tab)
		it := ribbonItem{Key: key, Label: l(label), Icon: icon, Href: href, On: f.Page != "detail" && f.Tab == tab}
		if !ok {
			it.Href, it.On, it.Why = "", false, permWhy(b.Lang, l("KVP: alle Vorschläge ansehen"), false, nil)
		}
		return it
	}
	// „Meine Vorschläge“ (eingereicht, im Team, verantwortlich – mit Archiv) als eigene Ansicht
	mineOn := f.Page != "detail" && f.Tab == "ideas" && f.Query.Get("status") == "mine"
	items := view("view-items", "ideas", "Vorschläge", "ti-list-details", true)
	items.On = items.On && !mineOn
	if f.Query.Get("status") == "mine" { // zurück zu allen: der Filter „mine“ fällt weg
		items.Href = labLink("/kvp", f.Query, kvpFilterKeys, "tab", "ideas", "status", "")
	}
	mine := ribbonItem{Key: "view-mine", Label: l("Meine Vorschläge"), Icon: "ti-user-check",
		Href: labLink("/kvp", f.Query, kvpFilterKeys, "tab", "ideas", "status", "mine"), On: mineOn}
	views := []ribbonItem{
		items, mine,
		view("view-dashboard", "dashboard", "Dashboard", "ti-layout-dashboard", f.ShowDash),
		view("view-board", "board", "PDCA-Board", "ti-layout-kanban", f.ShowBoard),
		view("view-rules", "rules", "Regeln & Vorlagen", "ti-book-2", true),
	}
	if f.Page == "list" {
		views = append(views, listGroupingGroup(b, "/kvp", f.Grouped).Items...)
	}
	a.Band = append(a.Band, ribbonGroup{Label: l("Ansichten"), Items: views})
	if f.Page == "list" {
		a.Band = append(a.Band, listBandGroup(b, listURL("/kvp", f.Query, map[string]string{"tab": "ideas", "export": "csv", "open": "", "msg": "", "err": "", "create": ""})))
	}
	return a
}

// kvpRecordGroups: die Gruppen zum gewählten Vorschlag (auch für die Kurzansicht).
func kvpRecordGroups(b *BaseData) []ribbonGroup {
	f := b.KVP
	l := func(s string) string { return tr(b.Lang, s) }
	item := func(key, label, icon string, act workAct, extra ...string) ribbonItem {
		it := ribbonItem{Key: key, Label: l(label), Icon: icon}
		if act.OK && f.ID != "" {
			it.Href = kvpDetailURL(f.ID, f.Query, extra...)
		}
		return stockGate(b.Lang, it, act)
	}
	o := f.Acts
	var acts []ribbonItem
	if f.Page == "list" {
		acts = append(acts, item("kvp-open", "Öffnen", "ti-arrow-right", o.Open))
	}
	next := item("kvp-next", "Nächster Schritt", "ti-player-play", o.Next, "weiter", "1")
	if f.Page == "detail" && o.Next.OK { // der Assistent steht schon auf der Seite
		next.Href, next.Action = "", "kvp-next"
	}
	print := item("kvp-a3", "A3-Report", "ti-printer", o.Print)
	if o.Print.OK && f.ID != "" {
		print.Href, print.Blank = "/kvp/"+url.PathEscape(f.ID)+"/print", true
	}
	del := item("kvp-delete", "Endgültig löschen", "ti-trash", o.Delete)
	if o.Delete.OK && f.ID != "" {
		del.Href, del.Post = "", kvpDetailURL(f.ID, f.Query)
		del.Post = "/kvp/" + url.PathEscape(f.ID) + "/delete"
		del.Confirm = fmt.Sprintf(l("Vorschlag %s endgültig löschen?"), f.Name)
	}
	acts = append(acts, next,
		item("kvp-edit", "Bearbeiten", "ti-edit", o.Edit, "tab", "overview", "edit", "1"),
		item("kvp-assess", "Bewerten", "ti-scale", o.Assess, "tab", "assess"),
		item("kvp-measure", "Maßnahme anlegen", "ti-square-check", o.Measures, "tab", "pdca"),
		print, del)

	var tabs []ribbonItem
	for _, t := range kvpDetailTabs {
		if t.Icon == "" {
			t.Icon = recordIcon("kvp")
		}
		it := item("rtab-"+t.Key, t.Label, t.Icon, o.Open, "tab", t.Key)
		if f.Page == "detail" && it.Why == "" {
			it.Href, it.Action, it.Arg = "", "rec-tab", t.Key
		}
		tabs = append(tabs, it)
	}
	return []ribbonGroup{{Label: l(kvpBandGroup), Items: acts}, {Label: l(kvpTabsGroup), Items: tabs}}
}

// ── Liste und Kurzansicht ───────────────────────────────

// kvpCSV: die gefilterte Liste als CSV. paths: Anlagenpfade, wie die Person sie lesen darf.
func kvpCSV(w http.ResponseWriter, ideas []kvpIdea, paths map[string]string, lang string) {
	head := []string{tr(lang, "Nummer"), tr(lang, "Titel"), tr(lang, "Thema"), tr(lang, "Anlage"), tr(lang, "Ideengeber"),
		tr(lang, "Status"), tr(lang, "Bewertung"), tr(lang, "Einsparung/Jahr"), tr(lang, "Eingereicht")}
	rows := make([][]string, 0, len(ideas))
	for _, k := range ideas {
		infra := paths[k.InfraID]
		if infra == "" {
			infra = k.InfraName
		}
		savings := k.EstSavings
		if k.Status == "done" {
			savings = k.ActualSavings
		}
		rows = append(rows, []string{k.Code(), k.Title, tr(lang, k.CategoryLabel()), infra, k.MemberNames(), tr(lang, k.StatusLabel()),
			tr(lang, k.QuadrantLabel()), strings.Replace(strconv.FormatFloat(savings, 'f', 2, 64), ".", ",", 1), k.CreatedDate()})
	}
	writeListCSV(w, "kvp_"+listToday().Format("2006-01-02")+".csv", head, rows)
}

type kvpBriefData struct {
	K      *kvpIdea
	Lang   string
	Groups []ribbonGroup
}

// Language: für Fragmente (renderFragment).
func (b kvpBriefData) Language() string { return b.Lang }

// KVPBriefWeb: GET /kvp/{id}/brief – Kurzansicht unter der Zeile (nur neuer Rahmen).
func (h *Handler) KVPBriefWeb(w http.ResponseWriter, r *http.Request) {
	if !bareUUIDRe.MatchString(chi.URLParam(r, "id")) || h.db == nil {
		http.NotFound(w, r)
		return
	}
	// fremd oder ohne Ansichtsrecht: wie ein unbekannter Vorschlag (404, nie ein Inhalt)
	k, err := h.loadKVP(r.Context(), chi.URLParam(r, "id"))
	if err != nil || !h.canViewRec(r, "kvp", k.ID) {
		http.NotFound(w, r)
		return
	}
	// Mitglieder der Zeile (Ideengeber) wie in der Liste
	b := h.baseData(r, "kvp", "KVP – Verbesserungen", "KVP")
	d := kvpBriefData{K: k, Lang: b.Lang}
	if b.NewFrame {
		b.KVP = h.kvpFrameFor(r, b.Lang, "list", "ideas", k)
		d.Groups = kvpRecordGroups(&b)
	}
	w.Header().Set("Cache-Control", "no-store")
	h.renderFragment(w, "kvp-brief", d)
}
