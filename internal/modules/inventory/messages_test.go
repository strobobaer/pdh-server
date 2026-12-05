package inventory

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Was der Buchungskern ablehnt, steht so in der Statusleiste: Hauptwörter groß. Den Satzanfang hebt
// erst die Anzeige an (plainErr, pdhErrText).
func TestMessagesNounsUpper(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatal("keine Quelldateien", err)
	}
	for _, d := range []string{"faults", "tasks", "tickets"} {
		more, _ := filepath.Glob(filepath.Join("..", d, "*.go"))
		files = append(files, more...)
	}
	text := regexp.MustCompile(`(?:Errorf|errors\.New|response\.Error|stocktakeBad|(?:Stocktake|Record)Error\{)[^"` + "`" + `]*("(?:[^"\\]|\\.)*"|` + "`[^`]*`)")
	noun := regexp.MustCompile(`(?:^|[^\p{L}])(bestand|lagerort\p{L}*|lagerplatz|ersatzteile?|menge|position(?:en)?|inventur|reservierung(?:en)?|buchungsart|vorgangsart|umbuchung|zählliste)(?:$|[^\p{L}])`)
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range text.FindAllStringSubmatch(string(b), -1) {
			if w := noun.FindStringSubmatch(m[1]); w != nil {
				t.Errorf("%s: %q klein in %s", f, w[1], m[1])
			}
		}
	}
}
