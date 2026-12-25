package web

import (
	"strings"
	"testing"
)

// Belege zur Prüfliste „alte Editoren“: heutiges Verhalten, auch wo es eine Lücke ist.

// Lücke: Auch mit „Alte Editoren ausblenden“ zeigt das Menüband des Arbeitsplatzes die Gruppe „Alte Editoren“.
func TestAltEditorenMenuebandTrotzAusblenden(t *testing.T) {
	acts := designPageActs(&BaseData{Lang: "de"}, &designPageData{HideOld: true}, false)
	for _, g := range acts.Band {
		if strings.Contains(g.Label, "Alte Editoren") {
			return
		}
	}
	t.Error("Lücke geschlossen? die Gruppe wird jetzt ausgeblendet")
}
