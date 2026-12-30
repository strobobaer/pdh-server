package web

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// Funde der Browserprüfung 0.82.518, soweit ohne Datenbank prüfbar.

// Eine Kachel mit fester Höhe rollt, statt Zeilen abzuschneiden; beim direkten Drucken (ohne Vorschau) wächst sie.
func TestTilesHideNothing(t *testing.T) {
	src, err := os.ReadFile("../../web/templates/widgets/dashboard_widgets.gohtml")
	if err != nil {
		t.Fatal(err)
	}
	rule := regexp.MustCompile(`(?m)^\.dw-body\{([^}]*)\}`).FindSubmatch(src)
	if rule == nil {
		t.Fatal("Regel .dw-body fehlt")
	}
	for _, want := range []string{"min-height:0", "overflow:auto"} {
		if !strings.Contains(string(rule[1]), want) {
			t.Errorf(".dw-body ohne %s: Zeilen verschwinden unter dem Rand", want)
		}
	}
	css := uiFile(t, "pdh-print.css")
	print := css[strings.LastIndex(css, "@media print"):]
	for _, want := range []string{".dw,.dw-body{", ".dw-grid{grid-auto-rows:minmax(88px,auto)"} {
		if !strings.Contains(print, want) {
			t.Errorf("Druckregel fehlt: %s", want)
		}
	}
}

// Herkunftsmarken der Server-Einstellungen: lesbare Paare aus tokens.css, keine festen Farben.
func TestServerConfigSourceMarks(t *testing.T) {
	src, err := os.ReadFile("../../web/templates/server_config.gohtml")
	if err != nil {
		t.Fatal(err)
	}
	pair := regexp.MustCompile(`background:var\(--([a-z]+)-soft\);color:var\(--([a-z]+)-text\)`)
	for _, mark := range []string{"env", "db", "file", "still"} {
		m := regexp.MustCompile(`\.sc-src\.` + mark + `\{([^}]*)\}`).FindSubmatch(src)
		if m == nil {
			t.Fatalf("Marke %s fehlt", mark)
		}
		if p := pair.FindSubmatch(m[1]); p == nil || string(p[1]) != string(p[2]) {
			t.Errorf("Marke %s ohne passendes Farbpaar: %s", mark, m[1])
		}
	}
}
