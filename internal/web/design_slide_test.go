package web

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Folien-Zeichenfläche (Paket 1 „Profil Folie“): Schreibwege stehen unter einer Regel, die Seite lädt Kern, Zeichenfunktion und
// Umsetzung in der richtigen Reihenfolge, und die Umsetzung zwischen Server- und Kernformat besteht ihre Logiktests (node).

const testSlideDocID = "01a18200-0000-7000-8000-0000000000cd"

func TestDesignSlideWritesAreGated(t *testing.T) {
	for _, path := range []string{
		"/design/d/" + testSlideDocID + "/save",
		"/design/d/" + testSlideDocID + "/preview",
		"/design/d/" + testSlideDocID + "/duplicate",
		"/design/d/" + testSlideDocID + "/assets",
		"/design/slides/new",
		"/terminal-slides/" + testSlideDocID + "/convert",
	} {
		if _, perm, _, _, ok := matchGate("POST", path); !ok || perm == "" {
			t.Errorf("POST %s hat keine Rechte-Regel", path)
		}
	}
	// Die Datensatzwege tragen die Abteilung des Dokuments (docRef), Anlegen braucht das Recht für Folien überall.
	if _, _, typ, id, ok := matchGate("POST", "/design/d/"+testSlideDocID+"/save"); !ok || typ == "" || id != testSlideDocID {
		t.Errorf("save: Datensatz = %q/%q", typ, id)
	}
}

func TestDesignSlidePageWiring(t *testing.T) {
	page := readStatic(t, "../../web/templates/design_slide.gohtml")
	i, j, k := strings.Index(page, `uiURL "pdh-slide-draw.js"`), strings.Index(page, `uiURL "pdh-designer.js"`), strings.Index(page, `uiURL "pdh-designer-slide.js"`)
	if i < 0 || j < i || k < j {
		t.Error("design_slide.gohtml: pdh-slide-draw.js, pdh-designer.js, pdh-designer-slide.js in dieser Reihenfolge einbinden")
	}
	for _, want := range []string{`id="ds-boot"`, `id="ds-t"`, `id="ds-canvas"`, `id="ds-save"`, `id="ds-props"`, `id="ds-slides"`} {
		if !strings.Contains(page, want) {
			t.Errorf("design_slide.gohtml enthält %q nicht", want)
		}
	}
	// Der Player zeichnet mit derselben Funktion: Zeichenfunktion vor dem Player.
	for _, f := range []string{"terminal.gohtml", "screensaver.gohtml"} {
		p := readStatic(t, "../../web/templates/"+f)
		a, b := strings.Index(p, `uiURL "pdh-slide-draw.js"`), strings.Index(p, `uiURL "pdh-slides.js"`)
		if a < 0 || b < a {
			t.Errorf("%s: pdh-slide-draw.js muss vor pdh-slides.js stehen", f)
		}
	}
}

func TestDesignSlideNodeLogic(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node nicht gefunden – Logiktests (pdh-designer-slide.test.mjs) übersprungen")
	}
	out, err := exec.Command(node, "--test", filepath.Join("..", "..", "web", "static", "ui", "pdh-designer-slide.test.mjs")).CombinedOutput()
	if err != nil {
		t.Fatalf("node --test: %v\n%s", err, out)
	}
}

// Der Player zeichnet Eigene Folien mit der gemeinsamen Zeichenfunktion und liest die Bilder von der Adresse des Servers.
func TestSlidePlayerUsesSharedDraw(t *testing.T) {
	js := readStatic(t, "../../web/static/ui/pdh-slides.js")
	for _, want := range []string{"pdhSlideDraw.draw", "asset_base"} {
		if !strings.Contains(js, want) {
			t.Errorf("pdh-slides.js enthält %q nicht", want)
		}
	}
	if _, err := os.Stat(filepath.Join("..", "..", "web", "static", "ui", "pdh-slide-draw.js")); err != nil {
		t.Error(err)
	}
}

func TestDesignSlidePageRenders(t *testing.T) {
	tmpl := loadTestTemplates(t)
	d := designSlideData{
		BaseData: BaseData{Lang: "de", Page: "design-slide", Title: "Folie gestalten"},
		Name:     "Begrüßung", CanCreate: true,
		Boot: map[string]any{"doc": testSlideDocID, "rev": 2, "urls": map[string]string{"old": "/documents/" + testSlideDocID},
			"def": map[string]any{"schema": 1}, "templates": []map[string]string{{"key": "blank", "label": "Leere Folie"}}},
	}
	out := renderPage(t, tmpl, "design_slide", d)
	for _, want := range []string{`id="ds-boot"`, `id="ds-t"`, "pdh-designer-slide.js", `/design/d/` + testSlideDocID + `/duplicate`, `action="/design/slides/new"`, `"Absatz hinzufügen"`} {
		if !strings.Contains(out, want) {
			t.Errorf("Seite enthält %q nicht", want)
		}
	}
	d.CanCreate = false
	if out := renderPage(t, tmpl, "design_slide", d); strings.Contains(out, `id="ds-new"`) || strings.Contains(out, "/duplicate") {
		t.Error("ohne Recht zum Anlegen darf die Seite weder Neu noch Duplizieren anbieten")
	}
}
