package web

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// „So geht's“-Kästen im Handbuch: Nur die Überschrift ist ein eigener Block, fette Wörter im
// Text bleiben im Satz; loser Text hat die Größe der Schritte, lange Befehle brechen um.
func TestHelpHowtoStyle(t *testing.T) {
	read := func(parts ...string) string {
		b, err := os.ReadFile(filepath.Join(append([]string{"..", "..", "web", "templates"}, parts...)...))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	fig := read("widgets", "help_figures.gohtml")
	if strings.Contains(fig, ".hb-howto > b{") || !strings.Contains(fig, ".hb-howto > b:first-child{display:flex") {
		t.Error("jedes fette Wort im Kasten wird ein eigener Block")
	}
	rule := func(s, sel string) string {
		_, r, _ := strings.Cut(s, sel+"{")
		r, _, _ = strings.Cut(r, "}")
		return r
	}
	if !strings.Contains(rule(fig, ".hb-howto"), "font-size:13px") {
		t.Error("loser Text im Kasten ohne Schriftgröße der Schritte")
	}
	help := read("help.gohtml")
	if !strings.Contains(rule(help, ".hb-ch code"), "overflow-wrap:anywhere") || !strings.Contains(rule(help, "\n.hb-ch"), "overflow-wrap:break-word") {
		t.Error("lange Befehle oder Wortketten brechen nicht um")
	}
}
