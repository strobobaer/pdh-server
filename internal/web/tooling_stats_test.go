package web

import (
	"os"
	"strings"
	"testing"
)

// Eine Zahlenkachel, deren Art die Vorlage nicht kennt, bleibt auf der Startseite leer (Listen erkennt die Vorlage an ihren Daten).
func TestStatWidgetsHaveTemplate(t *testing.T) {
	b, err := os.ReadFile("../../web/templates/widgets/dashboard_widgets.gohtml")
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range widgetDefs {
		if strings.HasPrefix(d.Type, "stat_") && !strings.Contains(string(b), `"`+d.Type+`"`) {
			t.Errorf("Widget %s fehlt in dashboard_widgets.gohtml", d.Type)
		}
	}
}
