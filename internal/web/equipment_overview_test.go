package web

import "testing"

// Startseite des Bereichs Betriebsmittel (0.82.461): Ziel des Bereichsknopfs und Vorgabe der Kacheln.
func TestEquipmentAreaStartsWithOverview(t *testing.T) {
	home := func(b *BaseData) string {
		for _, a := range buildAreas(b, uiAreaPrefs{}).Areas {
			if a.Key == "betriebsmittel" {
				return a.Home().Href
			}
		}
		return ""
	}
	b := &BaseData{NewFrame: true, CanViewInfra: true, UserName: "x"}
	if got := home(b); got != "/uebersicht/betriebsmittel" {
		t.Errorf("Bereichsknopf: %q", got)
	}
	b.IsSystemUser = true
	if got := home(b); got != equipmentURL {
		t.Errorf("Terminal: %q", got)
	}
	var types []string
	for _, w := range overviewDefault("betriebsmittel") {
		types = append(types, w.Type)
	}
	if len(types) == 0 || types[0] != "stat_equipment_state" {
		t.Errorf("Vorgabe: %v", types)
	}
}
