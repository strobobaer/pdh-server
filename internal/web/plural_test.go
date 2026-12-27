package web

import (
	"strings"
	"testing"
)

// Bei genau einem steht die Einzahl („1 Ticket“, nicht „1 Tickets“).
func TestSingularCounts(t *testing.T) {
	why := plantWhy(plantUnit{Faults: 1, Tickets: 1, Tasks: 1, NOK: 1, Reported: 1, MaintOverdue: 1, ObligOverdue: 1, Setups: 1, HandshakeStopped: 1}, "de")
	want := "1 Störung · 1 Ticket · 1 Aufgabe · 1 Bauteil nOK · 1 nOK-Meldung · 1 Wartung überfällig · 1 Prüfung überfällig · 1 Rüstzeit läuft · 1 Lebenszeichen fehlt"
	if why != want {
		t.Errorf("plantWhy: %q", why)
	}
	if got := plantWhy(plantUnit{Tickets: 2}, "de"); got != "2 Tickets" {
		t.Errorf("Mehrzahl: %q", got)
	}
	if got := infraSummary("de", 1, 1, 1, 1); got != "1 Gebäude · 1 Linie · 1 Anlage · 1 Gerät" {
		t.Errorf("Anlagenbaum: %q", got)
	}
	if got := countText("de", 1, "Anlage", "Anlagen"); got != "1 Anlage" {
		t.Errorf("countText: %q", got)
	}
	d, _ := widgetDef("stat_plant_state")
	out := renderWidgetBody(t, widgetBody{Def: d, Data: &plantStateData{Total: 1, Green: 1}, Lang: "de"})
	if !strings.Contains(out, ">1 Anlage<") {
		t.Errorf("Widget Anlagen nach Zustand: Einzahl fehlt: %s", out)
	}
}
