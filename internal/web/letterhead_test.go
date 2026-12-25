package web

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Jeder Ausdruck aus einer Vorlage läuft über renderPrint (letterhead.go): sonst druckt ein neuer Weg ohne den Firmenkopf.
func TestAllPrintoutsUseLetterhead(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	direct := regexp.MustCompile(`protocol\.Render(With)?\(`)
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") || f == "letterhead.go" {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if direct.Match(src) {
			t.Errorf("%s zeichnet ohne Firmenkopf: h.renderPrint verwenden", f)
		}
	}
}
