package web

import (
	"os"
	"path/filepath"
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
