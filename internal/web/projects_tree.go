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

// Projekte im neuen Rahmen (Baum und Detail wie bei den Vorgängen und beim KVP, 0.82.157): links der
// Anlagenbaum mit den Projekten als Blättern samt „Ohne Anlage“, in der Mitte Liste bzw. Projekt,
// alle Funktionen im Menüband. Gemeinsame Teile: assembleTree über labAssemble (lab_tree.go),
// Vorlage work-tree, pdh-tree.js. Der klassische Rahmen bekommt nichts davon (BaseData.PrjFrame
// bleibt nil).
//
// Sicht: dieselben Projekte wie die klassische Liste. Namen von Anlagen nur, wenn die Anlage in einer
// Abteilung mit Ansichtsrecht liegt oder an einem gezeigten Projekt steht; gesperrte Anlagen im Bau
// nie.

const (
	projectTreeKind  = "project"
	projectBandGroup = "Projekt" // aria-label der Gruppen, die die Kurzansicht tauscht
	projectTabsGroup = "Reiter"
)

// projectFilterKeys: Parameter, die jeder Verweis des neuen Rahmens mitnimmt.
var projectFilterKeys = []string{"status", "tag", "q", "ort", "gruppe"}

// projectFrame: Daten der Projektseiten im neuen Rahmen (BaseData.PrjFrame).
type projectFrame struct {
	Tree    *treeView
	Page    string // list | detail
	ID      string
	Name    string     // für die Rückfrage vor dem Löschen
	Query   url.Values // bleibende Filter der Adresse
	Grouped bool
	New     workAct
	Acts    projectActs

	// nur Liste
	Groups                    []listGroup[ProjectView]
	Chips                     []ListTab
	LoadError, NodeText, Node string
	ShowCreate                bool
}

type projectActs struct {
	Open, Task, Assign, People, Infra, Milestone, Protocol, Delete, Status workAct
	StatusNow                                                              string // jetziger Status des Projekts
	Budget                                                                 bool   // Reiter „Budget“ (nur mit dem Recht)
}

// ListURL: Liste mit den bleibenden Filtern.
func (f *projectFrame) ListURL(extra ...string) string {
	return labLink("/projects", f.Query, projectFilterKeys, extra...)
}

// DetailURL: Detailseite mit den bleibenden Filtern der Liste.
func (f *projectFrame) DetailURL(id string, extra ...string) string {
	return labLink("/projects/"+url.PathEscape(id), f.Query, projectFilterKeys, extra...)
}

// BriefURL: Kurzansicht mit den bleibenden Filtern – ihr Menüband führt sie zur Detailseite weiter.
func (f *projectFrame) BriefURL(id string) string {
	return "/projects/" + url.PathEscape(id) + "/brief" + strings.TrimPrefix(labLink("/", f.Query, projectFilterKeys), "/")
}

// ResetURL: Liste ohne Knoten, Suche und Kategorie.
func (f *projectFrame) ResetURL() string {
	return labLink("/projects", f.Query, []string{"status", "gruppe"})
}

// BackURL: Ziel nach dem Anlegen eines Projekts (Filter bleiben).
func (f *projectFrame) BackURL() string { return f.ListURL() }

// projectKeepFilters ergänzt im Ziel einer Weiterleitung die Filter der Projektseite, von der das
// Formular kam (gleicher Server).
func projectKeepFilters(r *http.Request, target string) string {
	ref, err := url.Parse(r.Referer())
	if err != nil || ref.Host != r.Host || (ref.Path != "/projects" && !strings.HasPrefix(ref.Path, "/projects/")) {
		return target
	}
	return labLink(target, ref.Query(), projectFilterKeys)
}

// projectMatches: Suche (?q=) in Nummer, Name und Beschreibung.
func projectMatches(v ProjectView, q string) bool {
	return q == "" || strings.Contains(strings.ToLower(vorgNr("project", v.Number)+"\n"+v.Name+"\n"+v.Description), strings.ToLower(q))
}

// hideLockedInfra: Namen gesperrter Anlagen im Bau nie zeigen.
func hideLockedInfra(cs constructionSight, views []ProjectView) {
	for i := range views {
		if id := views[i].InfraID; id != "" && cs.Locked(id) {
			views[i].InfraName = ""
		}
	}
}

// projectViewMode: was am Handy zuerst zu sehen ist (tree | list).
func projectViewMode(q url.Values) string {
	for _, k := range []string{"open", "ort", "status", "tag", "q", "gruppe", "projekt"} {
		if q.Get(k) != "" {
			return "list"
		}
	}
	return "tree"
}

// projectPlaces: die Anlagen für Baum und Gruppen (siehe oben zur Sicht).
func (h *Handler) projectPlaces(r *http.Request, views []ProjectView) (labPlaces, error) {
	p := labPlaces{Depts: map[string]string{}}
	nodes, err := h.infraTreeForErr(r)
	if err != nil {
		componentLog("projekte").Error().Err(err).Msg("projekt-baum: anlagen")
	}
	sight, serr := h.stockScopeFor(r, permProjectsView)
	if serr != nil {
		componentLog("projekte").Error().Err(serr).Msg("projekt-baum: abteilungen")
		sight, err = stockScope{}, serr
	}
	own := map[string]bool{}
	for _, v := range views {
		if v.InfraID != "" {
			own[v.InfraID] = true
		}
	}
	p.Infra, p.Path, p.Hidden = h.infraPlacesWith(r.Context(), "projekte", sight, nodes, own)
	return p, err
}

// projectTreeInput: Eingaben von buildProjectTree.
type projectTreeInput struct {
	Places      labPlaces
	Projects    []ProjectView
	Chips       []ListTab
	Node, SelID string
	Query       url.Values
	Lang        string
}

// buildProjectTree: der Baum der Projekte ohne Datenbank.
func buildProjectTree(in projectTreeInput) treeView {
	q := in.Query
	f := &projectFrame{Query: q}
	link := f.ListURL
	status := q.Get("status")
	v := treeView{Kind: projectTreeKind, Base: "/projects", Plural: tr(in.Lang, "Projekte"), Q: strings.TrimSpace(q.Get("q")),
		ListURL: link("ort", ""), RootLabel: tr(in.Lang, "Alle Projekte"), RootIcon: recordIcon("project"),
		TreeLabel: tr(in.Lang, "Projekte"), Infra: in.Node, Selected: in.SelID, Chip: status,
		Hidden: []treeParam{{"status", status}, {"tag", q.Get("tag")}, {"ort", in.Node}, {"gruppe", q.Get("gruppe")}}}
	for _, c := range in.Chips {
		v.Chips = append(v.Chips, workChip{Key: c.Key, Label: tr(in.Lang, c.Label), URL: link("status", c.Key), Count: c.Count, Active: c.Active})
	}
	leaves := map[string][]treeLeaf{}
	var none []treeLeaf
	found := false
	for _, p := range in.Projects {
		node := in.Places.orderNode(p.InfraID)
		l := treeLeaf{ID: p.ID, Title: p.Name, Icon: recordIcon("project"), IconTone: "muted",
			Note: joinSub(vorgNr("project", p.Number), fmt.Sprintf(tr(in.Lang, "%d von %d Aufgaben erledigt"), p.TasksDone, p.TaskCount)),
			URL:  link("ort", node, "open", p.ID), Overdue: p.TasksOverdue > 0,
			StatusLabel: tr(in.Lang, p.StatusLabel),
			StatusTone:  map[string]string{"b-green": "ok", "b-amber": "warn"}[p.StatusClass]}
		found = found || p.ID == in.SelID
		if node == labNodeNone {
			none = append(none, l)
		} else {
			leaves[node] = append(leaves[node], l)
		}
	}
	labAssemble(&v, labTreeInput{Places: in.Places, Node: in.Node, SelID: in.SelID, Lang: in.Lang}, leaves, none, found, link)
	v.Summary = countLine(in.Lang, v.Total, "Projekt", "%d Projekte")
	return v
}

// projectNewAct: „Neues Projekt“ – dieselbe Regel wie die Schnittstelle.
func (h *Handler) projectNewAct(r *http.Request, lang string) workAct {
	if h.mayCreateProject(r) {
		return workAct{OK: true}
	}
	return workAct{Why: permWhy(lang, h.workPermLabels(r)("projects.edit"), false, nil)}
}

// projectActsFor: was die Person am Projekt darf – dieselben Regeln wie die Detailseite und das
// Gate. id leer = noch kein Projekt gewählt.
func (h *Handler) projectActsFor(r *http.Request, lang, id string) projectActs {
	if id == "" {
		pick := workAct{Why: tr(lang, "Erst ein Projekt wählen – in der Liste oder links im Baum.")}
		return projectActs{Open: pick, Task: pick, Assign: pick, People: pick, Infra: pick, Milestone: pick, Protocol: pick, Delete: pick, Status: pick}
	}
	noRight := func(perm string) workAct {
		return workAct{Why: permWhy(lang, h.workPermLabels(r)(perm), false, nil)}
	}
	ok := workAct{OK: true}
	a := projectActs{Open: ok, People: ok, Task: noRight("tasks.edit"), Assign: noRight("projects.edit"), Infra: noRight("projects.edit"), Milestone: noRight("projects.edit"), Delete: noRight("projects.admin"), Status: noRight("projects.edit")}
	if gatePermOK("tasks.edit", func(p string) bool { return h.hasPerm(r, p) }) {
		a.Task = ok
	}
	a.Budget = h.budgetSees(r, id)
	if h.hasPermRec(r, "projects.admin", "project", id) {
		a.Delete = ok
	}
	a.Protocol = noRight(permFormsCreate)
	if h.hasPermRec(r, permFormsCreate, "project", id) {
		a.Protocol = ok
	}
	edit := h.hasPermRec(r, "projects.edit", "project", id)
	if edit {
		a.Infra, a.Milestone = ok, ok
		if h.db != nil && h.db.QueryRow(r.Context(), `SELECT status::text FROM projects WHERE id::text = $1`, id).Scan(&a.StatusNow) == nil {
			a.Status = ok
		} else {
			a.Status = workAct{Why: tr(lang, "Vorgang nicht gefunden")}
		}
	}
	// Beteiligte ändern dürfen wie im Gate auch Verantwortliche, Zugewiesene, Anlegende und Gruppe.
	u := getUser(r)
	if edit || (u != nil && h.recordInvolved(r.Context(), u.ID, "project", id)) {
		a.Assign = ok
		if h.projectPeopleLocked(r, id) {
			a.Assign = workAct{Why: tr(lang, msgProjectPeopleLocked)}
		}
	}
	return a
}

// projectFrameFor: Rahmendaten; id = gewähltes Projekt ("" = keines).
func (h *Handler) projectFrameFor(r *http.Request, lang, page, id string) *projectFrame {
	return &projectFrame{Page: page, ID: id, Query: r.URL.Query(), Grouped: r.URL.Query().Get("gruppe") != "keine",
		New: h.projectNewAct(r, lang), Acts: h.projectActsFor(r, lang, id)}
}

func attachProjectFrame(b *BaseData, f *projectFrame) {
	b.PrjFrame = f
	b.Settings = nil // nie zwei Bäume (settings_frame.go)
	b.Ribbon = ribbonFor(b)
}

// attachProjectDetail: Baum und Menüband der Detailseite (nur neuer Rahmen, nicht eingebettet).
func (h *Handler) attachProjectDetail(r *http.Request, b *BaseData, id, name string) {
	if !b.NewFrame || r.URL.Query().Get("embed") == "1" {
		return
	}
	f := h.projectFrameFor(r, b.Lang, "detail", id)
	f.Name = name
	if h.db != nil && h.projects != nil {
		q := r.URL.Query()
		set, err := h.projectsShown(r, q.Get("status"))
		var views []ProjectView
		tags := h.categoryFilterIDs(r, "project") // wie die Liste (?tag=)
		for _, p := range set.shown {
			if (tags == nil || tags[p.ID]) && projectMatches(p, strings.TrimSpace(q.Get("q"))) {
				views = append(views, p)
			}
		}
		cs := h.constructionSight(r)
		h.projectTaskStats(r.Context(), cs, views)
		hideLockedInfra(cs, views)
		places, perr := h.projectPlaces(r, views)
		v := buildProjectTree(projectTreeInput{Places: places, Projects: views, Chips: h.projectChips(r.Context(), q.Get("status"), set.counts),
			SelID: id, Query: q, Lang: b.Lang})
		v.View = "detail"
		if err != nil || perr != nil {
			labTreeFailed(&v, b.Lang)
		}
		f.Tree = &v
	}
	attachProjectFrame(b, f)
}

// projectChips: die Status-Filter mit Anzahl.
func (h *Handler) projectChips(ctx context.Context, status string, counts map[string]int) []ListTab {
	var out []ListTab
	for _, d := range append([]statusTabDef{{"", "Alle", "ti-list"}}, projectStatusDefs...) {
		out = append(out, ListTab{Key: d.Key, Label: d.Label, Icon: d.Icon, Count: counts[d.Key], Active: status == d.Key})
	}
	return out
}

// ── Menüband ──────────────────────────────────────────────

func projectPageActs(b *BaseData) pageActs {
	f := b.PrjFrame
	l := func(s string) string { return tr(b.Lang, s) }
	tpl := tplListe
	if f.Page == "detail" {
		tpl = tplDetail
	}
	a := pageActs{Std: defaultStd(b, tpl)}
	if f.New.OK {
		a.Std.Item[stdNew] = stdItem{Label: l("Neues Projekt"), Href: f.ListURL("projekt", "neu")}
	} else {
		a.Std.Item[stdNew] = stdItem{Label: l("Neues Projekt"), Why: f.New.Why}
	}
	if f.Page == "detail" {
		a.Std.Item[stdSave] = stdItem{Why: l("Gespeichert wird im Formular.")}
		a.Std.Item[stdCancel] = stdItem{Why: l("Gespeichert wird im Formular.")}
	}
	a.Band = append(a.Band, projectRecordGroups(b)...)

	views := []ribbonItem{
		{Key: "view-projects", Label: l("Projekte"), Icon: recordIcon("project"), Href: f.ListURL(), On: f.Page == "list"},
		{Key: "view-due", Label: l("Anstehende Aufgaben"), Icon: "ti-player-play", Href: "/tasks?view=due"},
		{Key: "view-done", Label: l("Erledigte Aufgaben"), Icon: "ti-circle-check", Href: "/tasks?view=done"},
		{Key: "view-archive", Label: l("Aufgaben-Archiv"), Icon: "ti-archive", Href: "/tasks?view=archive"},
	}
	if f.Page == "list" {
		views = append(views, listGroupingGroup(b, "/projects", f.Grouped).Items...)
	}
	a.Band = append(a.Band, ribbonGroup{Label: l("Ansichten"), Items: views})
	if f.Page == "list" {
		a.Band = append(a.Band, listBandGroup(b, listURL("/projects", f.Query, map[string]string{"export": "csv", "open": "", "projekt": ""})))
	}
	return a
}

// projectDetailTabs: die Reiter der Detailseite (project_detail.gohtml).
var projectDetailTabs = []workTab{{"overview", "Übersicht", "ti-layout-dashboard"}, {"milestones", "Meilensteine", "ti-diamond"}, {"plan", "Zeitplan", "ti-chart-bar"}, {"budget", "Budget", "ti-coin"}, {"resources", "Ressourcen", "ti-users-group"}, {"fields", "Feldsätze", "ti-forms"},
	{"docs", "Dokumente", "ti-paperclip"}, {"links", "Verknüpfungen", "ti-link"}, {"history", "Historie", "ti-history"}}

// projectRecordGroups: die Gruppen zum gewählten Projekt (auch für die Kurzansicht).
func projectRecordGroups(b *BaseData) []ribbonGroup {
	f := b.PrjFrame
	l := func(s string) string { return tr(b.Lang, s) }
	item := func(key, label, icon string, act workAct, anchor string, extra ...string) ribbonItem {
		it := ribbonItem{Key: key, Label: l(label), Icon: icon}
		if act.OK && f.ID != "" {
			it.Href = f.DetailURL(f.ID, extra...) + anchor
		}
		return stockGate(b.Lang, it, act)
	}
	o := f.Acts
	var acts []ribbonItem
	if f.Page == "list" {
		acts = append(acts, item("prj-open", "Öffnen", "ti-arrow-right", o.Open, ""))
	}
	task := item("prj-task", "Neue Aufgabe", "ti-plus", o.Task, "", "aufgabe", "neu")
	if f.Page == "detail" && o.Task.OK { // der Assistent steht schon auf der Seite
		task.Href, task.Action = "", "prj-task"
	}
	due := item("prj-due", "Anstehend", "ti-player-play", o.Open, "")
	if o.Open.OK && f.ID != "" {
		due.Href = "/tasks?view=due&project=" + url.QueryEscape(f.ID)
	}
	acts = append(acts, projectStatusItem(b.Lang, f.ID, o.Status, o.StatusNow), task, due,
		item("prj-assign-task", "Aufgabe zuordnen", "ti-link", o.Task, "#project-assign-card", "tab", "overview"),
		item("prj-people", "Beteiligte ändern", "ti-user-check", o.Assign, "#project-people-card", "tab", "overview"),
		item("prj-members", "Mitglieder", "ti-users", o.People, "#project-members-card", "tab", "overview"),
		item("prj-infra", "Anlage ändern", "ti-building-factory-2", o.Infra, "#project-infra-card", "tab", "overview"))
	// Meilensteine (milestones.go): auf der Detailseite fokussiert die Taste das Feld „Name“ des Reiters
	ms := item("prj-milestone", "Neuer Meilenstein", "ti-diamond", o.Milestone, "", "tab", "milestones")
	if f.Page == "detail" && o.Milestone.OK {
		ms.Href, ms.Action, ms.Arg = "", "rec-focus", "ms-new"
	}
	acts = append(acts, ms)
	proto := item("prj-protocol", "Protokoll erstellen", "ti-file-text", o.Protocol, "")
	if o.Protocol.OK && f.ID != "" {
		proto.Href = "/protocols/new?art=project&project=" + url.QueryEscape(f.ID)
	}
	acts = append(acts, proto)
	del := ribbonItem{Key: "prj-delete", Label: l("Löschen"), Icon: "ti-trash", Action: "rec-post", Arg: "/projects/" + f.ID + "/delete-web",
		Confirm: askNamed(l("Projekt endgültig löschen? Meilensteine, Budget, Ressourcen, Mitglieder und Anhänge werden mitgelöscht. Die Aufgaben bleiben, gehören dann aber zu keinem Projekt mehr."), f.Name)}
	if f.ID == "" {
		del.Arg = ""
	}
	acts = append(acts, stockGate(b.Lang, del, o.Delete))

	var tabs []ribbonItem
	for _, t := range projectDetailTabs {
		if t.Key == "budget" && !o.Budget { // ohne Recht fehlt der Reiter
			continue
		}
		it := item("rtab-"+t.Key, t.Label, t.Icon, o.Open, "", "tab", t.Key)
		if f.Page == "detail" && it.Why == "" {
			it.Href, it.Action, it.Arg = "", "rec-tab", t.Key
		}
		tabs = append(tabs, it)
	}
	return []ribbonGroup{{Label: l(projectBandGroup), Items: acts}, {Label: l(projectTabsGroup), Items: tabs}}
}

// ── Liste, Export und Kurzansicht ───────────────────────

// projectCSV: die gefilterte Liste als CSV. paths: Anlagenpfade, wie die Person sie lesen darf.
func projectCSV(w http.ResponseWriter, views []ProjectView, paths map[string]string, lang string) {
	head := []string{tr(lang, "Nummer"), tr(lang, "Projekt"), tr(lang, "Anlage"), tr(lang, "Status"), tr(lang, "Start"), tr(lang, "Ende"),
		tr(lang, "Verantwortlich"), tr(lang, "Zugewiesen"), tr(lang, "Aufgaben"), tr(lang, "Erledigt"), tr(lang, "Überfällig"), tr(lang, "Nächster Termin")}
	rows := make([][]string, 0, len(views))
	for _, p := range views {
		infra := paths[p.InfraID]
		if infra == "" {
			infra = p.InfraName
		}
		rows = append(rows, []string{vorgNr("project", p.Number), p.Name, infra, tr(lang, p.StatusLabel), p.StartDate, p.EndDate, p.ResponsibleName, p.AssigneeName,
			strconv.Itoa(p.TaskCount), strconv.Itoa(p.TasksDone), strconv.Itoa(p.TasksOverdue), p.NextDue})
	}
	writeListCSV(w, "projekte_"+listToday().Format("2006-01-02")+".csv", head, rows)
}

// projectsFramed: Liste mit Baum (neuer Rahmen).
func (h *Handler) projectsFramed(w http.ResponseWriter, r *http.Request, data ProjectsPageData, set projectSet, loadErr error) {
	q := r.URL.Query()
	status := q.Get("status")
	f := h.projectFrameFor(r, data.Lang, "list", "")
	f.ShowCreate = f.New.OK && q.Get("projekt") == "neu" // ?create=1 öffnet den allgemeinen Neu-Assistenten
	var views []ProjectView
	tags := h.categoryFilterIDs(r, "project")
	for _, p := range set.shown {
		if (tags == nil || tags[p.ID]) && projectMatches(p, strings.TrimSpace(q.Get("q"))) {
			views = append(views, p)
		}
	}
	cs := h.constructionSight(r)
	h.projectTaskStats(r.Context(), cs, views)
	h.projectNextMilestones(r.Context(), views)
	hideLockedInfra(cs, views)
	if loadErr != nil {
		f.LoadError = "Die Projekte konnten nicht geladen werden."
	}
	places, perr := h.projectPlaces(r, views)
	f.Chips = h.projectChips(r.Context(), status, set.counts)
	for i := range f.Chips {
		f.Chips[i].URL = f.ListURL("status", f.Chips[i].Key)
	}
	f.Node = labNodeParam(q.Get("ort"))
	tree := buildProjectTree(projectTreeInput{Places: places, Projects: views, Chips: f.Chips, Node: f.Node,
		SelID: q.Get("open"), Query: q, Lang: data.Lang})
	tree.View = projectViewMode(q)
	if loadErr != nil || perr != nil {
		labTreeFailed(&tree, data.Lang)
	}
	f.Tree = &tree
	if f.Node != "" {
		in := places.under(f.Node, data.Lang)
		kept := []ProjectView{}
		for _, p := range views {
			if in[places.orderNode(p.InfraID)] {
				kept = append(kept, p)
			}
		}
		views = kept
		for _, n := range places.flatNodes(data.Lang) {
			if n.ID == f.Node {
				f.NodeText = n.Path
			}
		}
		if f.Node == labNodeNone {
			f.NodeText = tr(data.Lang, "Ohne Anlage")
		}
	}
	if q.Get("export") == "csv" {
		if loadErr != nil || (f.Node != "" && perr != nil) { // nie eine unvollständige Datei
			http.Error(w, tr(data.Lang, "Die Daten konnten nicht geladen werden."), http.StatusInternalServerError)
			return
		}
		projectCSV(w, views, places.shownPaths(data.Lang), data.Lang)
		return
	}
	data.Projects, data.Total = views, len(views)
	if f.Grouped {
		f.Groups = labGroups(places, views, func(p ProjectView) string { return places.orderNode(p.InfraID) }, data.Lang)
		for i := range f.Groups {
			if f.Groups[i].Key != "" {
				f.Groups[i].URL = f.ListURL("ort", f.Groups[i].Key)
			}
		}
	}
	attachProjectFrame(&data.BaseData, f)
	h.render(w, "projects", data)
}

type projectBriefData struct {
	P      ProjectView
	Lang   string
	Groups []ribbonGroup
}

// Language: für Fragmente (renderFragment).
func (b projectBriefData) Language() string { return b.Lang }

// ProjectBriefWeb: GET /projects/{id}/brief – Kurzansicht unter der Zeile (nur neuer Rahmen).
func (h *Handler) ProjectBriefWeb(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !bareUUIDRe.MatchString(id) || h.projects == nil {
		http.NotFound(w, r)
		return
	}
	// Ansichtsrecht wie die Detailseite; fremd = wie unbekannt (404, nie ein Inhalt)
	if !h.canViewRec(r, "project", id) {
		http.NotFound(w, r)
		return
	}
	p, err := h.projects.GetByID(r.Context(), id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	b := h.baseData(r, "projects", "Projektplanung", "Projekte")
	views := []ProjectView{projectView(p)}
	cs := h.constructionSight(r)
	h.projectTaskStats(r.Context(), cs, views)
	hideLockedInfra(cs, views)
	d := projectBriefData{P: views[0], Lang: b.Lang}
	if b.NewFrame {
		b.PrjFrame = h.projectFrameFor(r, b.Lang, "list", id)
		d.Groups = projectRecordGroups(&b)
	}
	w.Header().Set("Cache-Control", "no-store")
	h.renderFragment(w, "project-brief", d)
}
