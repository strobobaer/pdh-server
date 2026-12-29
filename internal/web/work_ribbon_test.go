package web

import (
	"net/url"
	"strings"
	"testing"
)

// Menüband der fünf Vorgangsseiten (0.82.98, Plan A4, work_ribbon.go).

const wrTestID = "01900000-0000-7000-8000-00000000abcd"

var wrKinds = []string{"fault", "ticket", "task", "maintenance", "setup"}

// wrBase: BaseData einer Vorgangsseite im neuen Rahmen. sel = gewählter Vorgang
// (leer = Liste), can = Rechte der Navigation.
func wrBase(kind, tab, sel string, rec *workRecActs, can func(string) bool) *BaseData {
	k := workKinds[kind]
	b := &BaseData{Lang: "de", Page: k.Page, NewFrame: true, navCan: can, reqQuery: url.Values{}}
	b.Work = &workFrame{Kind: k, Tab: tab, Chip: "open", Rec: rec,
		Tree: &workTreeView{Kind: kind, Base: k.Base, Mode: workTreeModeFull, Selected: sel}}
	return b
}

func wrAllowAll(string) bool  { return true }
func wrAllowNone(string) bool { return false }

func wrOkRec(kind string) *workRecActs {
	ok := workAct{OK: true}
	return &workRecActs{Ref: kind + ":" + wrTestID, Complete: ok, Finish: ok, Assign: ok, Status: ok, Time: ok,
		Material: ok, Print: ok, Delete: ok, Edit: ok}
}

func wrGroupLabels(a pageActs) []string {
	var out []string
	for _, g := range a.Band {
		out = append(out, g.Label)
	}
	return out
}

func wrGroupItems(a pageActs, label string) []ribbonItem {
	for _, g := range a.Band {
		if g.Label == label {
			return g.Items
		}
	}
	return nil
}

func wrItemByKey(items []ribbonItem, key string) (ribbonItem, bool) {
	for _, it := range items {
		if it.Key == key {
			return it, true
		}
	}
	return ribbonItem{}, false
}

func wrItemKeys(items []ribbonItem) string {
	var k []string
	for _, it := range items {
		k = append(k, it.Key)
	}
	return strings.Join(k, ",")
}

func TestWorkRibbonGroups(t *testing.T) {
	for _, kind := range wrKinds {
		for _, sel := range []string{"", wrTestID} {
			var rec *workRecActs
			tab := "items"
			if sel != "" {
				rec, tab = wrOkRec(kind), ""
			}
			got := strings.Join(wrGroupLabels(pageActions(wrBase(kind, tab, sel, rec, wrAllowAll))), ",")
			want := "Neu,Bearbeiten,Vorgang,Ansichten"
			if sel == "" {
				want += ",Liste"
			}
			if masterCostPages[wrBase(kind, tab, sel, rec, wrAllowAll).Page] {
				want += ",Stammdaten" // Kostenstelle hinzufügen (0.90.0, masterDataGroup)
			}
			if got != want {
				t.Errorf("%s (Vorgang %q): Gruppen %s, erwartet %s", kind, sel, got, want)
			}
		}
	}
}

// Ohne gewählten Vorgang sind alle Tasten da – grau mit Grund.
func TestWorkRibbonDisabledWithoutSelection(t *testing.T) {
	wantEdit := map[string]string{
		"fault":       "rec-open,rec-complete,rec-edit,rec-wait,rec-planned,rec-status,rec-time,rec-material,rec-attach,rec-print",
		"ticket":      "rec-open,rec-complete,rec-edit,rec-wait,rec-planned,rec-status,rec-time,rec-material,rec-attach,rec-print",
		"task":        "rec-open,rec-complete,rec-edit,rec-wait,rec-planned,rec-status,rec-time,rec-material,rec-attach,rec-print,rec-delete",
		"maintenance": "rec-open,rec-complete,rec-edit,rec-wait,rec-material,rec-attach,rec-print,rec-delete",
		"setup":       "rec-open,rec-finish,rec-edit,rec-attach,rec-print,rec-delete",
	}
	for _, kind := range wrKinds {
		a := pageActions(wrBase(kind, "items", "", nil, wrAllowAll))
		edit := wrGroupItems(a, "Bearbeiten")
		if got := wrItemKeys(edit); got != wantEdit[kind] {
			t.Errorf("%s: Bearbeiten %s, erwartet %s", kind, got, wantEdit[kind])
		}
		tabs := wrGroupItems(a, "Vorgang")
		if len(tabs) != len(workDetailTabs[kind]) {
			t.Errorf("%s: %d Reiter-Tasten, erwartet %d", kind, len(tabs), len(workDetailTabs[kind]))
		}
		for _, it := range append(append([]ribbonItem{}, edit...), tabs...) {
			if it.Why != "Erst einen Vorgang wählen – in der Liste oder links im Baum." {
				t.Errorf("%s: %s ohne Grund: %+v", kind, it.Key, it)
			}
		}
		if len(a.Start) != 0 {
			t.Errorf("%s: Band Start ohne Vorgang mit %v", kind, a.Start)
		}
	}
	// Dashboard ohne Baum: der Grund nennt die Liste
	b := wrBase("fault", "dashboard", "", nil, wrAllowAll)
	b.Work.Tree = nil
	for _, it := range wrGroupItems(pageActions(b), "Bearbeiten") {
		if it.Why != "Erst in der Liste einen Vorgang wählen." {
			t.Errorf("Dashboard: %s mit %q", it.Key, it.Why)
		}
	}
}

func TestWorkRibbonWhyFromRec(t *testing.T) {
	rec := wrOkRec("fault")
	rec.Assign = workAct{Why: "Dafür fehlt das Recht ‚Störungen bearbeiten‘ in Abteilung Montage."}
	rec.Material = workAct{} // ohne Grund: allgemeiner Grund, nie erlaubt
	b := wrBase("fault", "", wrTestID, rec, wrAllowAll)
	a := pageActions(b)
	edit := wrGroupItems(a, "Bearbeiten")
	c, _ := wrItemByKey(edit, "rec-complete")
	if c.Why != "" || c.Action != "complete" || c.Arg != "fault:"+wrTestID || !c.Primary || c.Label != "Beheben" {
		t.Errorf("Beheben: %+v", c)
	}
	if _, ok := wrItemByKey(edit, "rec-assign"); ok {
		t.Error("Zuweisen steht nur noch im Band Start")
	}
	if m, _ := wrItemByKey(edit, "rec-material"); m.Why != "Dafür fehlt das Recht." {
		t.Errorf("Material ohne OK und Grund muss grau sein: %+v", m)
	}
	if st, _ := wrItemByKey(edit, "rec-status"); st.Why != "Den Status ändert hier der Fertigstellen-Assistent oder das Board." {
		t.Errorf("Status an der Störung: %+v", st)
	}
	if tm, _ := wrItemByKey(edit, "rec-time"); tm.Why != "" || tm.Action != "rec-time" || tm.Arg != "fault:"+wrTestID {
		t.Errorf("Zeit starten: %+v", tm)
	}
	if len(a.Start) != 1 || a.Start[0].Key != "rec-complete" {
		t.Errorf("Band Start auf der Detailseite: %+v", a.Start)
	}
	for _, it := range wrGroupItems(a, "Vorgang") {
		if it.Why != "" || it.Action != "rec-tab" || it.Arg == "" {
			t.Errorf("Reiter-Taste: %+v", it)
		}
	}
	// laufende Zeit: Zeit starten grau
	b.TimeRunning = &timeRunning{}
	if tm, _ := wrItemByKey(wrGroupItems(pageActions(b), "Bearbeiten"), "rec-time"); tm.Why != "Es läuft schon eine Zeit – erst stoppen." {
		t.Errorf("laufende Zeit: %+v", tm)
	}
	// Ticket: Status echt, Material mit Bezug ticket:
	tb := wrBase("ticket", "", wrTestID, wrOkRec("ticket"), wrAllowAll)
	te := wrGroupItems(pageActions(tb), "Bearbeiten")
	if st, _ := wrItemByKey(te, "rec-status"); st.Why != "" || st.Action != "rec-focus" || st.Arg != "status" {
		t.Errorf("Status am Ticket: %+v", st)
	}
	if m, _ := wrItemByKey(te, "rec-material"); m.Href != "/inventory/book?ref=ticket%3A"+wrTestID {
		t.Errorf("Material am Ticket: %+v", m)
	}
	if c, _ := wrItemByKey(te, "rec-complete"); c.Label != "Abschließen" {
		t.Errorf("Ticket: %+v", c)
	}
	// Ohne Kennung (Rec ohne Bezug, kein Baum-Vorgang) gilt kein Vorgang als gewählt
	nb := wrBase("task", "", "", &workRecActs{Complete: workAct{OK: true}}, wrAllowAll)
	if c, _ := wrItemByKey(wrGroupItems(pageActions(nb), "Bearbeiten"), "rec-complete"); c.Why == "" {
		t.Errorf("ohne Kennung erlaubt: %+v", c)
	}
}

func TestWorkRibbonViewsOn(t *testing.T) {
	on := func(b *BaseData) string {
		var k []string
		for _, it := range wrGroupItems(pageActions(b), "Ansichten") {
			if it.On {
				k = append(k, it.Key)
			}
		}
		return strings.Join(k, ",")
	}
	for tab, want := range map[string]string{"items": "view-items", "dashboard": "view-dashboard", "board": "view-board", "rules": "view-rules"} {
		if got := on(wrBase("task", tab, "", nil, wrAllowAll)); got != want {
			t.Errorf("Reiter %s: gewählt %q, erwartet %q", tab, got, want)
		}
	}
	if got := on(wrBase("task", "", wrTestID, wrOkRec("task"), wrAllowAll)); got != "view-items" {
		t.Errorf("Detailseite: gewählt %q", got)
	}
	b := wrBase("maintenance", "extra", "", nil, wrAllowAll)
	b.Work.Extra = []workLink{{"year", "/maintenance?view=year", "ti-calendar-month", "Jahresplan"}, {"plans", "/maintenance?view=plans", "ti-repeat", "Pläne"}}
	b.Work.ExtraActive = "plans"
	if got := on(b); got != "view-plans" {
		t.Errorf("Wartung Pläne: gewählt %q", got)
	}
	items := wrGroupItems(pageActions(wrBase("fault", "items", "", nil, wrAllowAll)), "Ansichten")
	if got := wrItemKeys(items); got != "view-items,view-dashboard,view-board,view-rules" {
		t.Errorf("Ansichten: %s", got)
	}
	if it, _ := wrItemByKey(items, "view-dashboard"); it.Href != "/faults?tab=dashboard" {
		t.Errorf("Dashboard-Link: %q", it.Href)
	}
}

func TestWorkRibbonSetup(t *testing.T) {
	b := wrBase("setup", "", wrTestID, wrOkRec("setup"), wrAllowAll)
	b.Work.Extra = []workLink{{"report", "/setup/report", "ti-chart-bar", "Auswertung"}}
	a := pageActions(b)
	edit := wrGroupItems(a, "Bearbeiten")
	for _, k := range []string{"rec-time", "rec-material", "rec-assign", "rec-status", "rec-complete"} {
		if _, ok := wrItemByKey(edit, k); ok {
			t.Errorf("Rüstzeit mit %s", k)
		}
	}
	f, _ := wrItemByKey(edit, "rec-finish")
	if f.Post != "/setup/"+wrTestID+"/finish-web" || f.Label != "Beenden" || f.Why != "" || !f.Primary {
		t.Errorf("Beenden: %+v", f)
	}
	if d, _ := wrItemByKey(edit, "rec-delete"); d.Action != "rec-post" || d.Arg != "/setup/"+wrTestID+"/delete-web" {
		t.Errorf("Löschen: %+v", d)
	}
	if r, ok := wrItemByKey(wrGroupItems(a, "Ansichten"), "view-report"); !ok || r.Href != "/setup/report" {
		t.Errorf("Auswertung fehlt in Ansichten: %+v", r)
	}
	if n := wrGroupItems(a, "Neu"); len(n) != 1 || n[0].Href != "/setup/new" || n[0].Why != "" {
		t.Errorf("Neu: %+v", n)
	}
	// ohne setup.edit am Datensatz: Beenden und Reiter „Bearbeiten“ grau
	rec := wrOkRec("setup")
	rec.Finish = workAct{Why: "Dafür fehlt das Recht ‚Rüstzeiten bearbeiten‘."}
	rec.Edit = rec.Finish
	a = pageActions(wrBase("setup", "", wrTestID, rec, wrAllowNone))
	if f, _ := wrItemByKey(wrGroupItems(a, "Bearbeiten"), "rec-finish"); f.Why != rec.Finish.Why {
		t.Errorf("Beenden ohne Recht: %+v", f)
	}
	if e, _ := wrItemByKey(wrGroupItems(a, "Vorgang"), "rtab-edit"); e.Why != rec.Edit.Why {
		t.Errorf("Reiter Bearbeiten ohne Recht: %+v", e)
	}
	if n := wrGroupItems(a, "Neu"); n[0].Why == "" {
		t.Errorf("Rüstzeit anlegen ohne Recht bunt: %+v", n[0])
	}
}

func TestWorkRibbonMaintenanceExtras(t *testing.T) {
	b := wrBase("maintenance", "", wrTestID, wrOkRec("maintenance"), wrAllowAll)
	b.Work.Extra = []workLink{
		{"year", "/maintenance?view=year", "ti-calendar-month", "Jahresplan"},
		{"plans", "/maintenance?view=plans", "ti-repeat", "Pläne"},
		{"rounds", "/maintenance?view=rounds", "ti-route", "Rundgänge"},
		{"checklists", "/maintenance?view=checklists", "ti-list-check", "Checklisten"},
	}
	b.Work.News = []workAct{{OK: true}, {Why: "kein Plan"}, {Why: "kein Rundgang"}}
	b.Work.Rec.Print.Arg = "/maintenance/tasks/" + wrTestID + "/protocol.pdf"
	a := pageActions(b)
	if got := wrItemKeys(wrGroupItems(a, "Ansichten")); got != "view-items,view-dashboard,view-board,view-year,view-plans,view-rounds,view-checklists,view-rules" {
		t.Errorf("Ansichten der Wartung: %s", got)
	}
	n := wrGroupItems(a, "Neu")
	if wrItemKeys(n) != "new-maint-task,new-maint-plan,new-maint-round" || n[0].Why != "" || n[0].Action != "create" || n[0].Arg != "maintenance" ||
		n[1].Why != "kein Plan" || n[2].Why != "kein Rundgang" {
		t.Errorf("Neu der Wartung: %+v", n)
	}
	edit := wrGroupItems(a, "Bearbeiten")
	if c, _ := wrItemByKey(edit, "rec-complete"); c.Arg != "maintenance:"+wrTestID || c.Label != "Durchführen" {
		t.Errorf("Durchführen: %+v", c)
	}
	if m, _ := wrItemByKey(edit, "rec-material"); m.Href != "/inventory/book?ref=maintenance_task%3A"+wrTestID {
		t.Errorf("Material der Wartung (Bezug maintenance_task): %+v", m)
	}
	if p, _ := wrItemByKey(edit, "rec-print"); p.Href != b.Work.Rec.Print.Arg || !p.Blank || p.Action != "" {
		t.Errorf("Protokoll drucken: %+v", p)
	}
	if d, _ := wrItemByKey(edit, "rec-delete"); d.Arg != "/maintenance/tasks/"+wrTestID+"/delete-web" {
		t.Errorf("Löschen der Wartung: %+v", d)
	}
	if _, ok := wrItemByKey(edit, "rec-time"); ok {
		t.Error("Wartung mit Zeit starten (Zeit im Assistenten)")
	}
	// Ohne News-Einträge gilt das Recht der Navigation (fail-closed)
	nb := wrBase("maintenance", "items", "", nil, wrAllowNone)
	for _, it := range wrGroupItems(pageActions(nb), "Neu") {
		if it.Why == "" {
			t.Errorf("ohne Recht bunt: %+v", it)
		}
	}
	// fremde Protokoll-Adresse wird nicht übernommen
	b.Work.Rec.Print.Arg = "//example.org/x.pdf"
	if p, _ := wrItemByKey(wrGroupItems(pageActions(b), "Bearbeiten"), "rec-print"); p.Href != "" || p.Action != "list-print" {
		t.Errorf("fremde Adresse: %+v", p)
	}
}

func TestWorkRibbonTreeModeMenu(t *testing.T) {
	b := wrBase("fault", "items", "", nil, wrAllowAll)
	b.Work.Tree.Mode = workTreeModePlant
	v := pageActions(b).View
	if len(v) != 1 || v[0].Key != "m-tree" || len(v[0].Menu) != 2 {
		t.Fatalf("Menü Baum: %+v", v)
	}
	full, plant := v[0].Menu[0], v[0].Menu[1]
	if full.Arg != "full" || plant.Arg != "plant" || full.Action != "tree-mode" || full.On || !plant.On || full.Why != "" {
		t.Errorf("Baum-Einträge: %+v %+v", full, plant)
	}
	// über ribbonFor im Band Ansicht
	if _, ok := ribbonActionsOf(ribbonFor(b))["tree-plant"]; !ok {
		t.Error("„Nur Anlagen“ fehlt im Band Ansicht")
	}
	b.IsSystemUser = true
	v = pageActions(b).View
	for _, it := range v[0].Menu {
		if it.Why != "Am Terminal gilt die Vorgabe." {
			t.Errorf("Terminal: %+v", it)
		}
	}
	b.Work.Tree = nil
	if v := pageActions(b).View; len(v) != 0 {
		t.Errorf("ohne Baum Menü Baum: %+v", v)
	}
}

func TestWorkRibbonListGroup(t *testing.T) {
	b := wrBase("ticket", "items", "", nil, wrAllowAll)
	b.reqQuery = url.Values{"chip": {"mine"}, "q": {"Pumpe"}}
	g := wrGroupItems(pageActions(b), "Liste")
	if got := wrItemKeys(g); got != "list-file-export,list-printer,list-columns" {
		t.Fatalf("Liste: %s", got)
	}
	exp := g[0].Href
	u, err := url.Parse(exp)
	if err != nil || u.Path != "/tickets" || u.Query().Get("export") != "csv" || u.Query().Get("tab") != "items" ||
		u.Query().Get("chip") != "mine" || u.Query().Get("q") != "Pumpe" {
		t.Errorf("Export-Adresse: %q", exp)
	}
	if g[1].Action != "list-print" || g[2].Action != "list-cols" {
		t.Errorf("Drucken/Spalten: %+v", g)
	}
	b.Work.Chip = "archive"
	g = wrGroupItems(pageActions(b), "Liste")
	if g[0].Why != "Im Archiv gibt es noch keinen Export." || g[0].Href != "" {
		t.Errorf("Archiv-Export: %+v", g[0])
	}
	if g[1].Why != "" {
		t.Errorf("Drucken im Archiv grau: %+v", g[1])
	}
	if wrGroupItems(pageActions(wrBase("ticket", "", wrTestID, wrOkRec("ticket"), wrAllowAll)), "Liste") != nil {
		t.Error("Detailseite mit Gruppe Liste")
	}
	if wrGroupItems(pageActions(wrBase("ticket", "board", "", nil, wrAllowAll)), "Liste") != nil {
		t.Error("Board mit Gruppe Liste")
	}
}

// Ohne passenden Bereichsreiter (nur beteiligt, kein Menüeintrag) bekommt die Seite
// einen eigenen Reiter – sonst gäbe es kein Band.
func TestWorkRibbonFallbackTab(t *testing.T) {
	b := wrBase("fault", "", wrTestID, wrOkRec("fault"), wrAllowNone)
	tabs := ribbonFor(b)
	var page *ribbonTab
	for i := range tabs {
		if tabs[i].Key == "seite" {
			page = &tabs[i]
		}
	}
	if page == nil || !page.Page || !page.Selected || page.Label != "Störungen" {
		t.Fatalf("Seitenreiter fehlt: %+v", tabs)
	}
	found := false
	for _, g := range page.Groups {
		found = found || g.Label == "Bearbeiten"
	}
	if !found {
		t.Error("Seitenreiter ohne Gruppe Bearbeiten")
	}
	for _, tb := range tabs {
		if tb.Key == "start" && tb.Selected {
			t.Error("Start gewählt statt der Seite")
		}
	}
	// mit Bereichsreiter: kein zusätzlicher Reiter, das Band hängt am Bereichsreiter
	b.Rail.Tabs = []navItem{{Key: "faults", Href: "/faults", Label: "Störungen", Page: "faults"}}
	n := 0
	for _, tb := range ribbonFor(b) {
		if tb.Key == "seite" {
			t.Error("Seitenreiter trotz Bereichsreiter")
		}
		if tb.Page {
			n++
			if len(tb.Groups) == 0 || tb.Key != "faults" {
				t.Errorf("Bereichsreiter ohne Band: %+v", tb)
			}
		}
	}
	if n != 1 {
		t.Errorf("%d Reiter der Seite", n)
	}
}

// Ohne Work (z. B. Wartungsplan-Seite mit Page „maintenance“, klassischer Rahmen)
// bleibt alles wie vorher.
func TestWorkRibbonOnlyWithWork(t *testing.T) {
	b := &BaseData{Lang: "de", Page: "maintenance", navCan: wrAllowAll}
	if a := pageActions(b); len(a.Band) != 0 || len(a.Start) != 0 || len(a.View) != 0 {
		t.Errorf("ohne Work: %+v", a)
	}
	b.Rail.Tabs = []navItem{{Key: "maintenance", Href: "/maintenance", Label: "Wartung", Page: "maintenance"}}
	for _, tb := range ribbonFor(b) {
		if tb.Key == "seite" || (tb.Page && len(tb.Groups) != 0) {
			t.Errorf("ohne Work verändert: %+v", tb)
		}
	}
	// unbekannte Art: nichts
	b.Work = &workFrame{}
	if a := pageActions(b); len(a.Band) != 0 {
		t.Errorf("leere Art: %+v", a)
	}
}

// Jede neue Taste hat ein Symbol und eine Aktion, die pdh-frame.js kennt.
func TestWorkRibbonActionsKnown(t *testing.T) {
	known := map[string]bool{"": true}
	for _, a := range ribbonActions {
		known[a] = true
	}
	for _, kind := range wrKinds {
		for _, b := range []*BaseData{wrBase(kind, "items", "", nil, wrAllowAll), wrBase(kind, "", wrTestID, wrOkRec(kind), wrAllowAll)} {
			a := pageActions(b)
			var all []ribbonItem
			for _, g := range a.Band {
				all = append(all, g.Items...)
			}
			for _, v := range a.View {
				all = append(all, v)
				all = append(all, v.Menu...)
			}
			for _, it := range all {
				if !known[it.Action] || it.Icon == "" || it.Label == "" {
					t.Errorf("%s: Taste %+v", kind, it)
				}
			}
		}
	}
}
