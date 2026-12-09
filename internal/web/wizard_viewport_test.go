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
		"overflow:auto",                                 // Überlagerung scrollbar
		"max-height:100%",                               // Fenster nie höher als die Überlagerung
		"env(safe-area-inset-bottom",                    // Fuß über dem Geräterand
		"html.pdh-vv .cw-overlay",                       // sichtbarer Bereich (Tastatur)
		"top:var(--pdh-vv-top",                          // …
		"height:var(--pdh-vv-h",                         // …
		".cw-foot{",                                     // Fuß vorhanden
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

// Nachbesserung (09.12.2026): Der Fuß bleibt bei geringer Breite in EINER Zeile – „Abbrechen“,
// „Zurück“ und die Zweitaktion („Anlegen & nächster“, „Geht noch weiter“) werden zu Symbolknöpfen
// mit title und aria-label, der Hauptknopf behält Text und Platz. Bei offener Tastatur ist der
// klebende Fuß höchstens ein Drittel des sichtbaren Bereichs hoch. Die Überlagerung lässt sich
// per Wischen scrollen (kein preventDefault auf touchmove, kein touch-action:none). Das Skript
// rechnet auch bei geänderter Größe und beim Öffnen eines Assistenten neu.
func TestWizardFootSingleRowAndScroll(t *testing.T) {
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
	// Schmal = gemessene Breite des Fußes (Klasse cw-narrow/cw-tiny aus pdh-viewport.js), nicht die des
	// Bildschirms: Die Größe zoomt den Body, Medien- und Containerabfragen greifen dort nicht sauber.
	if strings.Contains(css, "@container") || strings.Contains(css, "container-type") {
		t.Error("Containerabfrage am Fuß: Regeln für den Fuß selbst greifen darin nicht")
	}
	for _, want := range []string{
		".cw-foot{flex-wrap:nowrap}",
		".cw-foot.cw-narrow .grow{display:none",
		".cw-foot.cw-narrow .cw-lbl{display:none",
		".cw-foot.cw-narrow{gap:",
		".cw-foot.cw-narrow .btn.btn-primary,.cw-foot.cw-narrow .btn.cw-finish{flex:1 1 auto;min-width:max-content",
		".cw-foot.cw-tiny",
	} {
		if !strings.Contains(css, want) {
			t.Errorf("schmaler Fuß ohne %q", want)
		}
	}
	if strings.Contains(css, ".cw-foot .btn.btn-primary,.cw-foot .btn.cw-finish{") {
		t.Error("Hauptknopf: flex/min-width nur unter .cw-narrow, breit bleibt der Abstandhalter wirksam")
	}
	vp := uiFile(t, "pdh-viewport.js")
	if regexp.MustCompile(`const vv = window\.visualViewport;\s*(//[^\n]*\n\s*)?if \(!vv\) return;\s*(//[^\n]*\n\s*)?const root`).MatchString(vp) ||
		!strings.Contains(vp, "if (!vv) return;") || !strings.Contains(vp, "if (vv) {") {
		t.Error("pdh-viewport.js: nur apply() darf ohne visualViewport aussteigen, der Fuß-Teil muss immer laufen")
	}
	kbRule := css[strings.Index(css, "html.pdh-kb .cw-foot{"):]
	kbRule = kbRule[:strings.Index(kbRule, "}")]
	if strings.Contains(kbRule, "overflow:hidden") {
		t.Error("Tastatur offen: Fuß darf den Hauptknopf nicht abschneiden (overflow:hidden)")
	}
	if !strings.Contains(kbRule, "max-height:max(calc(var(--pdh-vv-h,300px) / 3)") {
		t.Error("Tastatur offen: Höchsthöhe des Fußes (ein Drittel, mindestens eine Knopfhöhe) fehlt")
	}
	if !strings.Contains(css, "overflow:auto;overscroll-behavior:contain") {
		t.Error("Überlagerung nicht scrollbar (overflow:auto, overscroll-behavior:contain)")
	}
	if regexp.MustCompile(`touch-action:\s*none`).MatchString(css) {
		t.Error("Assistent sperrt das Wischen (touch-action:none)")
	}
	// Zweitknöpfe: Symbol + Beschriftung in .cw-lbl + title und aria-label
	for _, p := range []string{
		"web/templates/widgets/completion_wizard.gohtml",
		"web/templates/widgets/create_wizard.gohtml",
		"web/templates/widgets/kvp_wizard.gohtml",
		"web/templates/kvp_detail.gohtml",
	} {
		s := read(p)
		foot := s[strings.Index(s, `<div class="cw-foot">`):]
		foot = foot[:strings.Index(foot, "</div>")]
		for _, b := range regexp.MustCompile(`<button[^>]*>`).FindAllString(foot, -1) {
			secondary := !strings.Contains(b, "btn-primary") && !strings.Contains(b, "cw-finish")
			if secondary && (!strings.Contains(b, "title=") || !strings.Contains(b, "aria-label=")) {
				t.Errorf("%s: Zweitknopf ohne title/aria-label: %s", p, b)
			}
		}
		if n := strings.Count(foot, `class="cw-lbl"`); n < 2 {
			t.Errorf("%s: Fuß ohne beschriftete Symbolknöpfe (cw-lbl x%d)", p, n)
		}
		if strings.Contains(s, "touchmove") && strings.Contains(s, "preventDefault") && strings.Contains(s, `class="cw-overlay`) {
			t.Errorf("%s: touchmove mit preventDefault im Assistenten (blockiert das Wischen)", p)
		}
	}
	js := uiFile(t, "pdh-viewport.js")
	for _, want := range []string{"MutationObserver", "attributeFilter: ['style'", "cw-overlay", "ResizeObserver", "cw-narrow", "cw-tiny"} {
		if !strings.Contains(js, want) {
			t.Errorf("pdh-viewport.js ohne %q (Neuberechnung bei Größe/Öffnen)", want)
		}
	}
	// Anlege-Assistent: kein Zugriff auf die Auswahllisten vor der Antwort von /create/options
	cr := read("web/templates/widgets/create_wizard.gohtml")
	for _, want := range []string{"if(!opts){ optsWait = true;", "optsWait){ optsWait = false; render(); }"} {
		if !strings.Contains(cr, want) {
			t.Errorf("create_wizard.gohtml ohne Schutz %q", want)
		}
	}
}
