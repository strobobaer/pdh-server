package web

import (
	"strings"
	"testing"
)

// Der Lagerpfad steht ganz und mit „-“ getrennt auf dem Etikett.
func TestLabelStoragePath(t *testing.T) {
	it := labelItem{Location: "Lager › Regal A › Fach 3 › Platz 2", LocationLeaf: "Platz 2"}
	if got := (labelElement{Key: "path"}).text(it); got != "Lager-Regal A-Fach 3-Platz 2" {
		t.Errorf("Lagerpfad = %q", got)
	}
	if got := it.headText(); got != "Platz 2" {
		t.Errorf("Lagerplatz = %q", got)
	}
	if got := fitPt(strings.Repeat("x", 60), 30, 5.5); got != 3.5 {
		t.Errorf("kleinste Schrift = %v", got)
	}
	if got := fitPt("A-1", 30, 5.5); got != 5.5 {
		t.Errorf("kurzer Pfad = %v", got)
	}
}
