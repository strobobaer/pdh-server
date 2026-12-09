package web

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Am Handy fehlte nach „Störung melden“, „Ticket anlegen“ … der Knopf „Anlegen“ bzw. „OK – weiter“
// (09.12.2026): Die Assistenten-Fenster (.cw) waren 100dvh hoch, der Body hat aber zoom
// (--ui-scale, Größe über 100 %) – das Fenster ragte über den Bildschirm, die Überlagerung ließ sich
// nicht scrollen. Dazu verdeckt die Handy-Tastatur den Fuß, weil sie nur den sichtbaren Bereich
// verkleinert. Regel: Fensterhöhe nur aus der Überlagerung (max-height:100%), nie aus vh/dvh; Fuß
// fest mit Abstand zum Geräterand; Überlagerung scrollbar; pdh-viewport.js legt sie auf den
// sichtbaren Bereich – auf jeder Seite, die einen Assistenten zeigt.
func TestWizardFootAlwaysVisible(t *testing.T) {
	read := func(p string) string {
		b, err := os.ReadFile(filepath.Join("..", "..", p))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	src := read("web/templates/widgets/completion_wizard.gohtml")
	start := strings.Index(src, `{{define "wizard-styles"}}`)
	end := strings.Index(src, `{{define "completion-wizard"}}`)
	if start < 0 || end < start {
		t.Fatal("Block wizard-styles nicht gefunden")
	}
	css := src[start:end]
	for _, rule := range regexp.MustCompile(`(?m)^[^{}]*\.cw(-overlay)?\{[^}]*\}`).FindAllString(css, -1) {
		if regexp.MustCompile(`\d+d?vh`).MatchString(rule) {
			t.Errorf("Assistenten-Fenster mit Bildschirmhöhe (vh/dvh, ohne zoom der Größe): %s", strings.TrimSpace(rule))
		}
	}
	for _, want := range []string{
		"overflow:auto",              // Überlagerung scrollbar
		"max-height:100%",            // Fenster nie höher als die Überlagerung
		"env(safe-area-inset-bottom", // Fuß über dem Geräterand
		"html.pdh-vv .cw-overlay",    // sichtbarer Bereich (Tastatur)
		"top:var(--pdh-vv-top",       // …
		"height:var(--pdh-vv-h",      // …
		".cw-foot{",                  // Fuß vorhanden
		"html.pdh-kb .cw-foot{position:sticky;bottom:0", // Tastatur offen: Fuß klebt unten
	} {
		if !strings.Contains(css, want) {
			t.Errorf("wizard-styles ohne %q", want)
		}
	}
	if !regexp.MustCompile(`\.cw-foot\{[^}]*flex-shrink:0`).MatchString(css) {
		t.Error("Fuß des Assistenten schrumpft (flex-shrink:0 fehlt)")
	}

	js := uiFile(t, "pdh-viewport.js")
	for _, want := range []string{"visualViewport", "--ui-scale", "--pdh-vv-top", "--pdh-vv-h", "pdh-vv", "pdh-kb"} {
		if !strings.Contains(js, want) {
			t.Errorf("pdh-viewport.js ohne %q", want)
		}
	}

	// Jede Seite mit Assistent lädt pdh-viewport.js
	tag := `<script src="{{uiURL "pdh-viewport.js"}}"></script>`
	for _, p := range []string{
		"web/templates/widgets/frame_shared.gohtml",
		"web/templates/global_dashboard.gohtml",
		"web/templates/terminal.gohtml",
	} {
		s := read(p)
		if !strings.Contains(s, `{{template "completion-wizard"`) && !strings.Contains(s, `{{template "create-wizard"`) {
			t.Errorf("%s zeigt keinen Assistenten mehr – Liste im Test anpassen", p)
		}
		if !strings.Contains(s, tag) {
			t.Errorf("%s: Assistent ohne pdh-viewport.js", p)
		}
	}
}
