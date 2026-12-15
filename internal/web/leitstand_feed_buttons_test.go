package web

import (
	"os"
	"strings"
	"testing"
)

// Am Leitstand stehen Annehmen, Fertig und Verwerfen direkt unter dem Lesebereich: dessen eigene
// Knöpfe (Stammdaten, Bearbeiten, Fertigstellen) bleiben dort ausgeblendet.
func TestLeitstandOhneKnoepfeImLesebereich(t *testing.T) {
	b, err := os.ReadFile("../../web/templates/global_dashboard.gohtml")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "#edit-feed .wa-feed-btns{display:none}") {
		t.Error("Leitstand blendet die Knöpfe des Lesebereichs nicht aus")
	}
}
