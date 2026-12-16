package web

import (
	"bytes"
	"html/template"
	"os"
	"regexp"
	"strings"
	"testing"
)

// K1 (0.82.128): Die Kontexthilfe auf „Rollen & Rechte“ zeigt die Skizze des Rollenbaums, nicht die des Einstellbaums.
func TestHelpRolesFigure(t *testing.T) {
	figs, err := os.ReadFile("../../web/templates/widgets/help_figures.gohtml")
	if err != nil {
		t.Fatal(err)
	}
	tpl, err := template.New("figs").Parse(string(figs))
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := tpl.ExecuteTemplate(&out, "hb-fig-rolestree", nil); err != nil {
		t.Fatalf("Skizze lässt sich nicht rendern: %v", err)
	}
	if !strings.Contains(out.String(), "<svg") || regexp.MustCompile(`#[0-9a-fA-F]{3,8}\b`).MatchString(out.String()) {
		t.Errorf("Skizze ohne <svg oder mit festem Farbwert")
	}
	help := readTemplate(t, "help.gohtml")
	i := strings.Index(help, `<section class="hb-ch" id="admin"`)
	if i < 0 {
		t.Fatal("Kapitel admin fehlt")
	}
	sec := help[i:]
	if e := strings.Index(sec[10:], `<section class="hb-ch"`); e > 0 {
		sec = sec[:e+10]
	}
	a := strings.Index(sec, `id="hb-rolestree"`)
	if a < 0 {
		t.Fatal("hb-rolestree fehlt")
	}
	b := strings.Index(sec[a:], "</div>")
	if b < 0 || !strings.Contains(sec[a:a+b], `{{template "hb-fig-rolestree"}}`) {
		t.Error("hb-rolestree bindet die Rollen-Skizze nicht ein")
	}
	// Die Skizze des Einstellbaums steht nicht mehr vor der Anleitung zu den Rollen.
	if s := strings.Index(sec, `{{template "hb-fig-settingstree" .}}`); s < 0 || s < a {
		t.Error("Einstellbaum-Skizze steht vor der Rollen-Anleitung oder fehlt")
	}
}

// K2–K4 (0.82.128): Benutzerliste, Rollentabelle und Funktionen unter dem Band passen sich der Breite an.
func TestUsersRolesNarrowCSS(t *testing.T) {
	b, err := os.ReadFile("../../web/static/ui/frame.css")
	if err != nil {
		t.Fatal(err)
	}
	css := strings.ReplaceAll(string(b), "\r\n", "\n")
	for _, want := range []string{
		"html.frame-ui .card:has(#user-tbody){container-type:inline-size}",
		"html.frame-ui .card:has(.rl-table){container-type:inline-size}",
		"@container (max-width:700px)",
		"@container (max-width:760px)",
		".ribbon-panel.more-r::after",
		".ribbon-panel.more-l::before",
	} {
		if !strings.Contains(css, want) {
			t.Errorf("frame.css: %q fehlt", want)
		}
	}
	js, err := os.ReadFile("../../web/static/ui/pdh-frame.js")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(js), "$$('.ribbon-panel').forEach(function (p) {") || !strings.Contains(string(js), "tabsEdges(p)") {
		t.Error("pdh-frame.js: Funktionen unter dem Band schieben sich nicht")
	}
}