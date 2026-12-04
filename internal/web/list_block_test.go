package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Baustein Liste (list_block.go, 0.82.96).

func TestListDateRange(t *testing.T) {
	def1 := time.Date(2026, 11, 1, 0, 0, 0, 0, workLocation)
	def2 := time.Date(2026, 11, 30, 0, 0, 0, 0, workLocation)
	from, to := listDateRange(url.Values{}, def1, def2, 400)
	if !from.Equal(def1) || !to.Equal(def2) {
		t.Errorf("Vorgabe: %v – %v", from, to)
	}
	from, to = listDateRange(url.Values{"von": {"2026-11-20"}, "bis": {"2026-11-10"}}, def1, def2, 400)
	if from.Format("2006-01-02") != "2026-11-10" || to.Format("2006-01-02") != "2026-11-20" {
		t.Errorf("vertauscht: %v – %v", from, to)
	}
	from, to = listDateRange(url.Values{"von": {"2020-01-01"}, "bis": {"2026-11-30"}}, def1, def2, 10)
	if to.Sub(from) != 10*24*time.Hour {
		t.Errorf("Spanne nicht begrenzt: %v – %v", from, to)
	}
	from, _ = listDateRange(url.Values{"von": {"kaputt"}}, def1, def2, 400)
	if !from.Equal(def1) {
		t.Errorf("ungültiges Datum: %v", from)
	}
}

func TestGroupRowsByInfra(t *testing.T) {
	nodes := []InfraNodeView{{ID: "a", Name: "Halle", Children: []InfraNodeView{{ID: "b", Name: "Linie", ParentID: "a"}}}}
	type row struct{ ID, Infra string }
	rows := []row{{"1", "b"}, {"2", ""}, {"3", "a"}, {"4", "zz"}, {"5", "b"}}
	g := groupRowsByInfra(rows, func(r row) (string, string) { return r.Infra, "" }, nodes)
	var keys []string
	for _, x := range g {
		keys = append(keys, x.Key+":"+x.Label)
	}
	if got := strings.Join(keys, ","); got != "a:Halle,b:Linie,zz:Unbekannte Anlage,:Ohne Anlage" {
		t.Errorf("Reihenfolge: %s", got)
	}
	if g[1].Count != 2 || g[1].Items[0].ID != "1" || g[1].Items[1].ID != "5" || g[1].Depth != 1 {
		t.Errorf("Gruppe Linie: %+v", g[1])
	}
	if groupRowsByInfra([]row(nil), func(r row) (string, string) { return r.Infra, "" }, nodes) != nil {
		t.Error("leere Liste ergibt Gruppen")
	}
}

// Die Tasten der Gruppe „Liste“ kommen aus dem Seitenaufbau (Vorlage Liste).
func TestListBandButtonsFromLayout(t *testing.T) {
	def, _ := pageTemplateDef(tplListe)
	allowed := map[string]bool{}
	for _, b := range def.Buttons {
		allowed[b] = true
	}
	g := listBandGroup(&BaseData{Lang: "de"}, "/x?export=csv")
	if len(g.Items) != 3 {
		t.Fatalf("Liste: %+v", g.Items)
	}
	for _, it := range g.Items {
		if !allowed[it.Label] {
			t.Errorf("Taste %q steht nicht im Seitenaufbau der Vorlage Liste", it.Label)
		}
	}
	if g.Items[0].Label != "Exportieren" || g.Items[0].Href != "/x?export=csv" || g.Items[1].Action != "list-print" || g.Items[2].Action != "list-cols" {
		t.Errorf("Tasten: %+v", g.Items)
	}
	if g := listBandGroup(&BaseData{Lang: "de"}, ""); len(g.Items) != 2 {
		t.Errorf("ohne Export: %+v", g.Items)
	}
	raw, err := os.ReadFile("../../web/static/ui/pdh-frame.js")
	if err != nil {
		t.Fatal(err)
	}
	js := string(raw)
	for _, a := range []string{"'list-cols'", "'list-print'"} {
		if !strings.Contains(js, a) {
			t.Errorf("pdh-frame.js kennt %s nicht", a)
		}
	}
}

func TestListPagesRibbon(t *testing.T) {
	for _, page := range []string{"inventory-movements", "time"} {
		b := &BaseData{Lang: "de", Page: page, reqQuery: url.Values{"von": {"2026-11-01"}, "gruppe": {"keine"}}}
		acts := pageActions(b)
		var labels []string
		var export string
		for _, g := range acts.Band {
			labels = append(labels, g.Label)
			for _, it := range g.Items {
				if it.Label == "Exportieren" {
					export = it.Href
				}
				if it.Key == "list-group-none" && !it.Primary {
					t.Errorf("%s: „Gruppieren: keine“ nicht markiert", page)
				}
			}
		}
		if !strings.Contains(strings.Join(labels, ","), "Liste,Ansichten") {
			t.Errorf("%s: Gruppen %v", page, labels)
		}
		if !strings.Contains(export, "export=csv") || !strings.Contains(export, "von=2026-11-01") {
			t.Errorf("%s: Export behält den Filter nicht: %q", page, export)
		}
	}
	if acts := pageActions(&BaseData{Lang: "de", Page: "time"}); acts.Band[0].Label != "Zeit" {
		t.Errorf("Zeitbuchungen: erste Gruppe %q", acts.Band[0].Label)
	}
	d, ok := navDefByKey("inventory-movements")
	if !ok || d.Label != "Lagerbewegungen" || d.Href != "/inventory/movements" ||
		!d.show(&BaseData{navCan: func(p string) bool { return p == "inventory.view" }}) ||
		d.show(&BaseData{navCan: func(p string) bool { return p == "inventory.book" }}) {
		t.Error("Menüeintrag Lagerbewegungen hängt nicht am Recht inventory.view")
	}
	if pageTemplateOf["inventory-movements"] != tplListe {
		t.Error("Lagerbewegungen: Vorlage nicht Liste")
	}
	if d, _ := navDefByKey("time"); d.Label != "Zeitbuchungen" {
		t.Errorf("Menüeintrag heißt %q", d.Label)
	}
}

func TestMovesFilter(t *testing.T) {
	nodes := []InfraNodeView{{ID: "11111111-1111-1111-1111-111111111111", Name: "Halle",
		Children: []InfraNodeView{{ID: "22222222-2222-2222-2222-222222222222", ParentID: "11111111-1111-1111-1111-111111111111"}}}}
	f := movesFilterFrom(url.Values{"art": {"bogus"}, "teil": {"x' OR 1=1"}, "anlage": {"11111111-1111-1111-1111-111111111111"},
		"vorgang": {"drop"}, "q": {strings.Repeat("ä", 300)}}, nodes)
	if f.tab != "" || f.part != "" || f.refKind != "" || len([]rune(f.search)) != 100 || len(f.infraIDs) != 2 {
		t.Errorf("Filter: %+v", f)
	}
	f.uid, f.deps = "u", []string{"d"}
	f.tab, f.person, f.storage = "reserve", "33333333-3333-3333-3333-333333333333", "44444444-4444-4444-4444-444444444444"
	where, args := f.where(true)
	checkPlaceholders(t, where, len(args), 3+movesRefArgs) // $1–$11 stehen in movesBaseSQL
	if !strings.Contains(where, "m.created_by = $3::uuid") || !strings.Contains(where, "'unreserve'") || !strings.Contains(where, "m.ref_ok AND m.ref_title") {
		t.Errorf("Bedingung: %s", where)
	}
	f.scopeAll = true
	if where, _ := f.where(false); strings.Contains(where, "infrastructure_department") || strings.Contains(where, "unreserve") {
		t.Errorf("überall/ohne Reiter: %s", where)
	}
}

func TestTimeFilter(t *testing.T) {
	today := listToday()
	f := timeFilterFrom(url.Values{"range": {"week"}, "user": {"55555555-5555-5555-5555-555555555555"}, "ziel": {"x"}, "herkunft": {"terminal"}, "tab": {"vergessen"}}, nil)
	a, b, _ := timePreset("week", today)
	if !f.from.Equal(a) || !f.to.Equal(b) || f.preset != "week" || f.person == "" || f.target != "" || f.origin != "terminal" || f.tab != "vergessen" {
		t.Errorf("Filter: %+v", f)
	}
	if a.Weekday() != time.Monday || !a.AddDate(0, 0, 6).Equal(b) { // Kalendertage, nicht Stunden (Zeitumstellung)
		t.Errorf("Woche: %v – %v", a, b)
	}
	f = timeFilterFrom(url.Values{"von": {today.Format("2006-01-02")}, "bis": {today.Format("2006-01-02")}}, nil)
	if f.preset != "today" {
		t.Errorf("Schnellwahl heute nicht erkannt: %q", f.preset)
	}
	f.uid, f.subs, f.deps, f.dept, f.deptIDs = "u", []string{"s"}, []string{"d"}, "x", []string{"x"}
	f.cc, f.act, f.target = "c", "a", "fault"
	args := []any{f.from, f.to}
	conds := f.conds("te", &args, true)
	conds = append(conds, f.editExpr(&args))
	checkPlaceholders(t, strings.Join(conds, " AND "), len(args), 3)
	if !f.others() || (timeFilter{}).others() {
		t.Error("others()")
	}
	// Vergessene Arbeit kennt Ziel, Kostenstelle und Tätigkeit nicht
	wargs := []any{1, 2}
	for _, c := range f.conds("w", &wargs, false) {
		if strings.Contains(c, "te.") {
			t.Errorf("Bedingung für work_sessions greift auf te zu: %s", c)
		}
	}
}

// checkPlaceholders: jeder Platzhalter $n hat ein Argument und jedes Argument ab $first
// einen Platzhalter (die davor stehen in der Grundabfrage).
func checkPlaceholders(t *testing.T, sql string, n, first int) {
	t.Helper()
	used := map[int]bool{}
	for _, m := range regexp.MustCompile(`\$(\d+)`).FindAllStringSubmatch(sql, -1) {
		k, _ := strconv.Atoi(m[1])
		used[k] = true
		if k > n {
			t.Errorf("Platzhalter $%d ohne Argument (%d Argumente)", k, n)
		}
	}
	for i := first; i <= n; i++ {
		if !used[i] {
			t.Errorf("Argument $%d ohne Platzhalter in %s", i, sql)
		}
	}
}

func TestListPagesRender(t *testing.T) {
	tpls := loadTestTemplates(t)
	b := BaseData{Lang: "de", Page: "inventory-movements"}
	row := MovementRow{ID: "m1", At: "01.12.2026 08:00", TypeLabel: "Abgang", PartID: "p1", PartLabel: "4711 · Lager", Qty: "2", Unit: "Stk",
		Before: "5", After: "3", InfraID: "a", InfraPath: "Halle › Linie", RefURL: "/faults/f1", RefLabel: "Störung", RefTitle: "Lager defekt", Selected: true}
	d := MovementsData{BaseData: b, Rows: []MovementRow{row}, Grouped: true, Sel: &row,
		Groups: []listGroup[MovementRow]{{Key: "a", Path: "Halle › Linie", Count: 1, Items: []MovementRow{row}, URL: "/inventory/movements?anlage=a"}},
		Tabs:   []ListTab{{Label: "Alle", URL: "/inventory/movements", Active: true, Count: 1}},
		Tools:  listTools{Info: "1 Bewegung", ExportURL: "/inventory/movements?export=csv", Buttons: true, GroupOn: "/inventory/movements", GroupOff: "/inventory/movements?gruppe=keine", Grouped: true}}
	out := renderPage(t, tpls, "inventory_movements", d)
	for _, want := range []string{"Lagerbewegungen", `data-list-cols="lagerbewegungen"`, "Halle › Linie", "Lager defekt", `id="lb-detail"`,
		"Gruppieren: keine", `data-list-action="cols"`, "export=csv", "Alle Bewegungen dieses Teils"} {
		if !strings.Contains(out, want) {
			t.Errorf("Lagerbewegungen ohne %q", want)
		}
	}
	tb := BaseData{Lang: "de", Page: "time"}
	v := TimeEntryView{ID: "e1", Title: "Anlage: Halle", UserName: "Anna", InfraID: "a", InfraPath: "Halle", Origin: "Terminal", DurationStr: "1 h", CanEdit: true}
	td := TimePageData{BaseData: tb, IsAdmin: true, Entries: []TimeEntryView{v}, Grouped: true, From: "2026-12-01", To: "2026-12-01", FilterRaster: "day",
		Groups:     []listGroup[TimeEntryView]{{Key: "a", Path: "Halle", Count: 1, Items: []TimeEntryView{v}, Sum: "1 h"}},
		PersonSums: []TimePersonSum{{Name: "Anna", Sum: "1 h", Count: 1}}, TotalStr: "1 h",
		Presets: []TimePreset{{Key: "today", URL: "/time?von=x", Active: true}}, Targets: timeTargets, Origins: timeOrigins,
		Tabs: []ListTab{{Label: "Alle", Active: true}}, Tools: listTools{Info: "1 Buchung"}}
	out = renderPage(t, tpls, "timetracking", td)
	for _, want := range []string{"Zeitbuchungen", `name="von"`, `name="herkunft"`, `data-list-cols="zeitbuchungen"`, "Summe je Person", "Anna", "Terminal", `id="entry-e1"`} {
		if !strings.Contains(out, want) {
			t.Errorf("Zeitbuchungen ohne %q", want)
		}
	}
	td.Tab, td.Forgotten = "vergessen", []TimeForgottenRow{{Title: "Presse rüsten", UserName: "Bert", FixURL: "/attendance?person=x"}}
	out = renderPage(t, tpls, "timetracking", td)
	if !strings.Contains(out, "Presse rüsten") || !strings.Contains(out, "Prüfen und korrigieren") {
		t.Error("Reiter Vergessen zeigt die vergessene Arbeit nicht")
	}
}

func TestMovementsPageNeedsRight(t *testing.T) {
	h := &Handler{hasPermHook: func(*http.Request, string) bool { return false }}
	rec := httptest.NewRecorder()
	h.InventoryMovementsPage(rec, httptest.NewRequest("GET", "/inventory/movements", nil))
	if rec.Code != http.StatusForbidden {
		t.Errorf("ohne Recht: HTTP %d", rec.Code)
	}
}

func TestListCSVCell(t *testing.T) {
	for in, want := range map[string]string{"-3": "-3", "-2,5": "-2,5", "12.75": "12.75", "=SUMME(A1)": "'=SUMME(A1)", "-1+1": "'-1+1", "@x": "'@x", "Lager": "Lager"} {
		if got := listCSVCell(in); got != want {
			t.Errorf("%q → %q, erwartet %q", in, got, want)
		}
	}
}
