package web

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Die Anmeldeseite führt keine eigenen Grundfarben mehr (0.82.541): Mit einem dunklen Farbschema war die
// Schrift weiß, die Eingabefelder im Stil Fiori aber fest weiß – Benutzername, Passwort und Code unsichtbar.
func TestLoginPageTakesColorsFromTokens(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "web", "templates", "login.gohtml"))
	if err != nil {
		t.Fatal(err)
	}
	src := string(raw)
	for _, want := range []string{`{{uiURL "tokens.css"}}`, "dataset.theme", "pdh_theme", "color-scheme:dark", "color-scheme:light"} {
		if !strings.Contains(src, want) {
			t.Errorf("login.gohtml: %q fehlt", want)
		}
	}
	if m := regexp.MustCompile(`--(?:bg|bg2|bg3|text|muted|border|field-border)\s*:`).FindString(src); m != "" {
		t.Errorf("login.gohtml legt eine Grundfarbe selbst fest (%s) – sie kommt aus tokens.css bzw. dem Farbschema", m)
	}
	// Eingabefelder: Grund und Schrift nur über Variablen, sonst passen sie nicht zueinander.
	for _, rule := range regexp.MustCompile(`(?m)^[^{}\n]*\binput\b[^{}\n]*\{[^}]*\}`).FindAllString(src, -1) {
		if c := colorLiteralRe.FindString(rule); c != "" {
			t.Errorf("fester Farbwert %s in einer Eingabefeld-Regel: %s", c, rule)
		}
	}
	// Das Farbschema kommt nach den Gestaltungswerten, sonst überstimmen diese es.
	i, j := strings.Index(src, `{{uiURL "tokens.css"}}`), strings.Index(src, "{{.Brand.ThemeCSS}}")
	if i < 0 || j < 0 || i > j {
		t.Errorf("tokens.css muss vor dem Farbschema stehen (%d, %d)", i, j)
	}
}
