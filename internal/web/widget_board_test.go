package web

import (
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

// Die Startseite (Raster „dw-grid“) darf sich durch den Umbau zu mehreren Boards nicht
// verändern. Golden: testdata/dashboard_grid.golden (neu schreiben nur bewusst mit
// PDH_GOLDEN_UPDATE=1 und den Unterschied im Commit nennen). Die Inline-Skripte stehen
// nicht im Golden: Das Skript liest ab Aufgabe 11 die Grundadresse aus data-dw-base;
// dafür gibt es TestWidgetBoardScriptBase.
var dwInlineScriptRe = regexp.MustCompile(`(?s)<script>.*?</script>`)

func dashboardGridFixture(newFrame bool) DashboardData {
	var views []DashboardWidgetView
	for _, w := range []WidgetInstance{
		{ID: "d1", Type: "stat_tickets", Size: 1},
		{ID: "d2", Type: "quick_actions", Size: 2, Config: map[string]string{"bg": "mint"}},
		{ID: "n1", Type: "note", Size: 2, Config: map[string]string{"note": "Öl nachfüllen", "title": "Schicht"}},
		{ID: "l1", Type: "quick_links", Size: 1, Config: map[string]string{"links": "PDH | /"}},
		{ID: "t1", Type: "vg_table", Size: 4},
		{ID: "w1", Type: "plant_watch", Size: 2, Config: map[string]string{"only": "1"}},
	} {
		d, _ := widgetDef(w.Type)
		title := d.Name
		if w.Config["title"] != "" {
			title = w.Config["title"]
		}
		views = append(views, DashboardWidgetView{WidgetInstance: w, Def: d, Title: title})
	}
	var cat []WidgetCatalogGroup
	for _, c := range widgetCategories {
		g := WidgetCatalogGroup{Name: c}
		for _, d := range widgetDefs {
			if d.Category == c && d.Perm == "" {
				g.Items = append(g.Items, d)
			}
		}
		if len(g.Items) > 0 {
			cat = append(cat, g)
		}
	}
	d := DashboardData{Widgets: views, WidgetCatalog: cat, WatchBoards: []watchBoard{{ID: "b1", Name: "Trockenkammern"}}}
	d.NewFrame = newFrame
	return d
}

func TestDashboardGridUnchanged(t *testing.T) {
	tmpl := loadTestTemplates(t)
	var out strings.Builder
	for _, nf := range []bool{false, true} {
		html := renderFragment(t, tmpl, "dw-grid", dashboardGridFixture(nf))
		out.WriteString("===== newFrame=" + map[bool]string{false: "false", true: "true"}[nf] + " =====\n")
		out.WriteString(html + "\n")
	}
	got := dwInlineScriptRe.ReplaceAllString(strings.ReplaceAll(out.String(), "\r\n", "\n"), "<script>…</script>")
	got = classicVendorRe.ReplaceAllString(got, "/vendor/V/")
	golden := filepath.Join("testdata", "dashboard_grid.golden")
	if os.Getenv("PDH_GOLDEN_UPDATE") == "1" {
		if err := os.WriteFile(golden, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("%s fehlt – mit PDH_GOLDEN_UPDATE=1 erzeugen: %v", golden, err)
	}
	if w := strings.ReplaceAll(string(want), "\r\n", "\n"); w != got {
		t.Errorf("Raster der Startseite hat sich verändert (%s): %s", golden, firstDiff(w, got))
	}
}

// sanitizeWidgetsFor(startBoard, …) liefert dasselbe wie sanitizeWidgets; ein Typ, den das Board
// nicht kennt, wird verworfen.
func TestSanitizeWidgetsForBoard(t *testing.T) {
	in := []WidgetInstance{
		{ID: "a", Type: "stat_tickets", Size: 9},
		{ID: "a", Type: "note", Size: 2, Config: map[string]string{"note": "x", "title": "T", "bg": "mint", "zz": "1"}},
		{ID: "b", Type: "vg_table"}, {ID: "c", Type: "vg_table"},
		{ID: "d", Type: "quick_links", Config: map[string]string{"links": "A | /a\nB | javascript:x"}},
		{ID: "e", Type: "gibt_es_nicht"},
	}
	want, werr := sanitizeWidgets(in)
	got, gerr := sanitizeWidgetsFor(startBoard, in)
	if (werr == nil) != (gerr == nil) || len(want) != len(got) {
		t.Fatalf("sanitizeWidgets %v/%v, sanitizeWidgetsFor %v/%v", want, werr, got, gerr)
	}
	for i := range want {
		if want[i].Type != got[i].Type || want[i].Size != got[i].Size || want[i].Col != got[i].Col ||
			want[i].Row != got[i].Row || want[i].Span != got[i].Span || want[i].Height != got[i].Height ||
			!reflect.DeepEqual(want[i].Config, got[i].Config) {
			t.Errorf("Eintrag %d weicht ab: %+v / %+v", i, want[i], got[i])
		}
	}
	other := widgetBoard{Key: "x", Base: "/x", Defs: []WidgetDef{{Type: "nur_hier", Name: "Nur hier", Size: 1}}, Categories: []string{"K"}}
	out, err := sanitizeWidgetsFor(other, []WidgetInstance{{ID: "a", Type: "nur_hier"}, {ID: "b", Type: "stat_tickets"}})
	if err != nil || len(out) != 1 || out[0].Type != "nur_hier" {
		t.Errorf("Typ aus anderem Board nicht verworfen: %+v %v", out, err)
	}
	if _, ok := other.def("stat_tickets"); ok {
		t.Error("def kennt einen fremden Typ")
	}
	if d, ok := startBoard.def("stat_tickets"); !ok || d.Type != "stat_tickets" {
		t.Error("startBoard kennt stat_tickets nicht")
	}
	if startBoard.Key != "start" || startBoard.Base != "/dashboard" || startBoard.Load == nil || startBoard.Store == nil || startBoard.Default == nil {
		t.Errorf("startBoard unvollständig: %+v", startBoard)
	}
}

// Das Skript nimmt die Grundadresse aus data-dw-base; fest bleibt nur die Notiz-Adresse.
func TestWidgetBoardScriptBase(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "web", "templates", "widgets", "dashboard_widgets.gohtml"))
	if err != nil {
		t.Fatal(err)
	}
	src := string(raw)
	if !strings.Contains(src, `data-dw-base="{{.}}"`) || !strings.Contains(src, "dwBase") {
		t.Error("dw-root trägt data-dw-base nicht oder das Skript kennt dwBase nicht")
	}
	for i, line := range strings.Split(src, "\n") {
		if strings.Contains(line, "'/dashboard/widgets'") {
			t.Errorf("Zeile %d: feste Adresse /dashboard/widgets im Skript: %s", i+1, strings.TrimSpace(line))
		}
		if strings.Contains(line, "'/dashboard/w/") && !strings.Contains(line, "/note") {
			t.Errorf("Zeile %d: feste Adresse /dashboard/w/ im Skript: %s", i+1, strings.TrimSpace(line))
		}
	}
	nav, err := os.ReadFile(filepath.Join("..", "..", "web", "static", "ui", "pdh-nav.js"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(nav), "dwBase") {
		t.Error("pdhDashboardEdit prüft data-dw-base nicht")
	}
	// Mit Grundadresse trägt die Wurzel das Merkmal, ohne nicht.
	d := dashboardGridFixture(true)
	if strings.Contains(renderFragment(t, loadTestTemplates(t), "dw-grid", d), "data-dw-base") {
		t.Error("Startseite trägt data-dw-base")
	}
	d.WidgetBase = "/core/settings/cockpit"
	if !strings.Contains(renderFragment(t, loadTestTemplates(t), "dw-grid", d), `<div id="dw-root" data-dw-base="/core/settings/cockpit">`) {
		t.Error("Wurzel trägt data-dw-base nicht")
	}
}
