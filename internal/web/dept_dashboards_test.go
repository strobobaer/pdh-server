package web

import (
	"bytes"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

const testDashID = "0190a1b2-c3d4-7e5f-8a6b-1c2d3e4f5a6b"

// Der Baustein „Dashboard“ steht im Katalog, ist mehrfach erlaubt und trägt Höhe und Auswahl.
func TestDashboardBlockDef(t *testing.T) {
	var found *boardBlockDef
	for i := range boardBlockDefs {
		if boardBlockDefs[i].Type == "dashboard" {
			found = &boardBlockDefs[i]
		}
	}
	if found == nil {
		t.Fatal("Baustein dashboard fehlt im Katalog")
	}
	if found.Single {
		t.Error("dashboard darf mehrfach vorkommen")
	}
	if boardBlockHeights["dashboard"] <= 0 {
		t.Error("keine Rasterhöhe für dashboard")
	}
	if _, ok := leitBodyKeys["dashboard"]; !ok {
		t.Error("leitBodyKeys kennt dashboard nicht")
	}
}

// Auswahl wird bereinigt: ungültige Kennung entfällt, Höhe wird begrenzt.
func TestDashboardBlockSanitize(t *testing.T) {
	in := []BoardBlock{
		{ID: "a", Type: "dashboard", Config: map[string]string{"dash": strings.ToUpper(testDashID), "height": "99999"}},
		{ID: "b", Type: "dashboard", Config: map[string]string{"dash": "kein-uuid'><script>", "height": "10"}},
	}
	out := sanitizeBoardBlocks(in)
	if len(out) != 2 {
		t.Fatalf("erwartet 2 Bausteine, erhalten %d", len(out))
	}
	if out[0].Config["dash"] != testDashID {
		t.Errorf("Kennung nicht kleingeschrieben/übernommen: %q", out[0].Config["dash"])
	}
	if out[0].Config["height"] != "2000" {
		t.Errorf("Höhe nicht auf 2000 begrenzt: %q", out[0].Config["height"])
	}
	if out[1].Config["dash"] != "" {
		t.Errorf("ungültige Kennung blieb: %q", out[1].Config["dash"])
	}
	if out[1].Config["height"] != "150" {
		t.Errorf("Höhe nicht auf 150 angehoben: %q", out[1].Config["height"])
	}
}

// Kein Kreis: Der Baustein-Katalog der Abteilungs-Dashboards enthält weder Leitstand noch Dashboard.
func TestDeptDashDefsNoCycle(t *testing.T) {
	if len(deptDashDefs) == 0 {
		t.Fatal("deptDashDefs leer")
	}
	for _, d := range deptDashDefs {
		switch d.Type {
		case "note", "leitstand", "dashboard", "dept_dashboard":
			t.Errorf("Baustein %q darf im Abteilungs-Dashboard nicht vorkommen", d.Type)
		}
	}
}

// Die alte Verwaltungsseite sendet Grafana-/Dashboard-Einstellungen nicht mit: sie bleiben erhalten.
func TestKeepOpaqueConfig(t *testing.T) {
	old := []BoardBlock{
		{ID: "g", Type: "grafana", Config: map[string]string{"title": "alt", "uid": "abc"}},
		{ID: "d", Type: "dashboard", Config: map[string]string{"dash": testDashID, "height": "600"}},
		{ID: "t", Type: "text", Config: map[string]string{"text": "x"}},
	}
	sent := []BoardBlock{
		{ID: "g", Type: "grafana", Config: map[string]string{"title": "neu"}},
		{ID: "d", Type: "dashboard", Config: map[string]string{}},
		{ID: "t", Type: "text", Config: map[string]string{"text": "y"}},
		{ID: "n", Type: "dashboard", Config: map[string]string{}},
	}
	out := keepOpaqueConfig(old, sent)
	if out[0].Config["uid"] != "abc" || out[0].Config["title"] != "neu" {
		t.Errorf("Grafana-Einstellung: %v", out[0].Config)
	}
	if out[1].Config["dash"] != testDashID || out[1].Config["height"] != "600" {
		t.Errorf("Dashboard-Einstellung verloren: %v", out[1].Config)
	}
	if out[2].Config["text"] != "y" {
		t.Errorf("Textbaustein verändert: %v", out[2].Config)
	}
	if len(out[3].Config) != 0 {
		t.Errorf("neuer Baustein bekam Einstellungen: %v", out[3].Config)
	}
}

func TestDashBlockHeight(t *testing.T) {
	if dashBlockHeight(nil) != 480 {
		t.Error("Vorgabe 480 erwartet")
	}
	if dashBlockHeight(map[string]string{"height": "700"}) != 700 {
		t.Error("700 erwartet")
	}
	if dashBlockHeight(map[string]string{"height": "abc"}) != 480 {
		t.Error("ungültige Höhe -> 480")
	}
}

// Ohne Auswahl: Zustand „unset“, ohne Datenbankzugriff.
func TestDashBlockStateUnset(t *testing.T) {
	h := &Handler{}
	r := httptest.NewRequest("GET", "/global", nil)
	for _, cfg := range []map[string]string{nil, {}, {"dash": "kein-uuid"}} {
		if got := h.dashBlockState(r, cfg, true); got.State != dashUnset || got.Src != "" {
			t.Errorf("cfg %v: %+v", cfg, got)
		}
	}
}

func renderDashBlock(t *testing.T, d dashBlockData) string {
	t.Helper()
	c, err := loadTestTemplates(t).Clone()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.ParseFiles(filepath.Join("..", "..", "web", "templates", "global_dashboard.gohtml")); err != nil {
		t.Fatal(err)
	}
	bl := boardBlockView{
		BoardBlock: BoardBlock{ID: "x", Type: "dashboard"},
		Title:      "Mein Dashboard",
		Dash:       d,
		FrameH:     480,
	}
	var buf bytes.Buffer
	if err := c.ExecuteTemplate(&buf, "global_dashboard.gohtml", GlobalDashboardPageData{LoggedIn: true, Blocks: []boardBlockView{bl}}); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

func TestDashBlockRender(t *testing.T) {
	src := "/dashboards/" + testDashID + "?embed=1"
	ok := renderDashBlock(t, dashBlockData{State: dashOK, Src: src})
	if !strings.Contains(ok, `<iframe src="`+src+`"`) {
		t.Error("Rahmen mit Dashboard-Adresse fehlt")
	}
	for _, st := range []string{dashNoAccess, dashGone, dashUnset} {
		out := renderDashBlock(t, dashBlockData{State: st})
		if strings.Contains(out, "/dashboards/") {
			t.Errorf("Zustand %s zeigt einen Rahmen", st)
		}
	}
	if !strings.Contains(renderDashBlock(t, dashBlockData{State: dashNoAccess}), "Kein Zugriff") {
		t.Error("Hinweis Kein Zugriff fehlt")
	}
}
