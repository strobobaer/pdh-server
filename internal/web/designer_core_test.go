package web

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func designerCoreSrc(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "web", "static", "ui", "pdh-designer.js"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// Der Kern des Designers (Paket 0): Quelltext-Wächter.
func TestDesignerCoreSource(t *testing.T) {
	src := designerCoreSrc(t)
	css, err := os.ReadFile(filepath.Join("..", "..", "web", "static", "ui", "pdh-designer.css"))
	if err != nil {
		t.Fatal(err)
	}

	if strings.Contains(src, "{{") || strings.Contains(string(css), "{{") {
		t.Error("Vorlagen-Syntax im Designer")
	}
	for _, bad := range []string{"innerHTML", "outerHTML", "insertAdjacentHTML", "document.write", "eval(", "new Function", "createContextualFragment"} {
		if strings.Contains(src, bad) {
			t.Errorf("pdh-designer.js enthält %q – Texte nur über textContent", bad)
		}
	}
	// keine festen Farbwerte im Stil des Editors (auch nicht als Inline-Wert im Skript)
	if m := colorLiteralRe.FindAllString(src, -1); len(m) > 0 {
		t.Errorf("feste Farbwerte in pdh-designer.js: %v", m)
	}
	if m := colorLiteralRe.FindAllString(string(css), -1); len(m) > 0 {
		t.Errorf("feste Farbwerte in pdh-designer.css: %v", m)
	}
	// keine Fremdquellen
	if regexp.MustCompile(`https?://`).MatchString(src) {
		t.Error("pdh-designer.js enthält eine Fremdadresse")
	}

	// Zeichner-Registry mit den eingebauten Typen
	if !strings.Contains(src, "function register(type, def)") {
		t.Error("Registry register() fehlt")
	}
	for _, typ := range []string{"text", "rect", "line", "image"} {
		if !strings.Contains(src, "register('"+typ+"'") {
			t.Errorf("eingebauter Typ %q nicht registriert", typ)
		}
	}
	// öffentliche Schnittstelle
	for _, want := range []string{"G.PDHDesigner = {", "create: create", "register: register", "render: render", "renderPage: renderPage",
		"function snapGrid", "function snapMove", "function createHistory", "function alignDeltas", "function distributeDeltas",
		"function resizeRect", "function reorder", "function validColor", "function normalizeObject", "pointerdown", "keydown",
		"aria-label", "role", "aria-multiselectable", "pdhT"} {
		if !strings.Contains(src, want) {
			t.Errorf("pdh-designer.js ohne %q", want)
		}
	}
	// Farben und Schriften nur geprüft setzen
	if !strings.Contains(src, "COLOR_RE") || !strings.Contains(src, "validFont") {
		t.Error("Prüfung von Farben/Schriften fehlt")
	}
	// Bilder nur über geprüfte Adresse
	if !strings.Contains(src, "safeAssetURL(opts.assetURL(id))") {
		t.Error("Bildadressen werden nicht geprüft")
	}
	// Teststeuerung nur auf Anforderung
	if !strings.Contains(src, "G.__PDHDesignerTest && typeof G.__PDHDesignerTest === 'object'") {
		t.Error("Test-Export muss an ein vorhandenes __PDHDesignerTest gebunden sein")
	}
}

// Die Rasterfunktion ist im Quelltext eindeutig vorhanden (Rastern nur bei grid > 0).
func TestDesignerCoreGridFunction(t *testing.T) {
	src := designerCoreSrc(t)
	if !regexp.MustCompile(`function snapGrid\(v, grid\) \{ return grid > 0 \? Math\.round\(v / grid\) \* grid : v; \}`).MatchString(src) {
		t.Error("snapGrid hat sich geändert – Rastertests (node) anpassen")
	}
}

// Logiktests mit Node (falls vorhanden): Geometrie, Befehlsstapel, Modell.
func TestDesignerCoreNodeLogic(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node nicht gefunden – Logiktests (pdh-designer.test.mjs) übersprungen")
	}
	cmd := exec.Command(node, "--test", filepath.Join("..", "..", "web", "static", "ui", "pdh-designer.test.mjs"))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("node --test: %v\n%s", err, out)
	}
}
