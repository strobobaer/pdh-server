package web

import (
	"strings"
	"testing"
)

// Bereich „Betriebsmittel“ (0.82.458): Platz in der Leiste, seine zwei Seiten und dass eine
// gespeicherte Zuordnung der Firma mit den bisherigen 12 Bereichen nichts verliert.
func TestEquipmentArea(t *testing.T) {
	at := -1
	for i, a := range navAreaDefs {
		if a.Key == "anlagen" {
			at = i
		}
	}
	if at < 0 || at+1 >= len(navAreaDefs) || navAreaDefs[at+1].Key != "betriebsmittel" {
		t.Fatalf("Bereich „Betriebsmittel“ fehlt nach „Anlagen“")
	}
	if got := strings.Join(navAreaDefs[at+1].Items, ","); got != "equipment,equipment-capture,equipment-readings,equipment-deadlines" {
		t.Errorf("Seiten des Bereichs: %s", got)
	}
	if maxNavAreas != 14 {
		t.Errorf("Obergrenze %d statt 14", maxNavAreas)
	}

	var old navAssignment
	for _, a := range defaultNavAssignment().Areas {
		if a.Key != "betriebsmittel" {
			old.Areas = append(old.Areas, a)
		}
	}
	if len(old.Areas) != 13 {
		t.Fatalf("alte Zuordnung mit %d Bereichen", len(old.Areas))
	}
	got := sanitizeNavAssignment(old)
	if len(got.Areas) != 14 {
		t.Fatalf("%d Bereiche statt 14", len(got.Areas))
	}
	for i, a := range old.Areas {
		if got.Areas[i].Key != a.Key || strings.Join(got.Areas[i].Items, ",") != strings.Join(a.Items, ",") {
			t.Errorf("Bereich %s verändert: %+v", a.Key, got.Areas[i])
		}
	}
	if last := got.Areas[13]; last.Key != "betriebsmittel" || strings.Join(last.Items, ",") != "equipment,equipment-capture,equipment-readings,equipment-deadlines" {
		t.Errorf("neuer Bereich: %+v", last)
	}
}
