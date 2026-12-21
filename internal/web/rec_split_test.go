package web

import (
	"os"
	"strings"
	"testing"
)

// Vorgänge (Störung, Ticket, Aufgabe): Dokumente und Meldungen stehen in Übersicht und Bearbeiten links neben
// den Eigenschaften. Der Container .rec-split umschließt alle Reiterflächen, das Skript schaltet ihn je Reiter,
// das Stylesheet ordnet die beiden Flächen links an.
func TestRecSplitOnVorgangsseiten(t *testing.T) {
	for _, f := range []string{"fault_detail", "ticket_detail", "task_detail"} {
		b, err := os.ReadFile("../../web/templates/" + f + ".gohtml")
		if err != nil {
			t.Fatal(err)
		}
		s := string(b)
		if strings.Count(s, `class="rec-split" data-split="overview edit"`) != 1 {
			t.Errorf("%s: Container rec-split fehlt oder doppelt", f)
		}
		open := strings.Index(s, `class="rec-split"`)
		for _, p := range []string{"overview", "edit", "msgs", "docs", "history"} {
			i := strings.Index(s, `data-pane="`+p+`"`)
			if i < open {
				t.Errorf("%s: Fläche %s liegt nicht im Container rec-split", f, p)
			}
		}
	}
	js, err := os.ReadFile("../../web/static/ui/pdh-viewer.js")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(js), ".rec-split[data-split]") {
		t.Error("pdh-viewer.js schaltet .rec-split nicht")
	}
	css, err := os.ReadFile("../../web/static/ui/pdh.css")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`.rec-split.on>.rec-pane[data-pane="docs"]`, `.rec-split.on>.rec-pane[data-pane="msgs"]`} {
		if !strings.Contains(string(css), want) {
			t.Errorf("pdh.css ohne Regel %s", want)
		}
	}
}
