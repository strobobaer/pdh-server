package web

import (
	"strings"
	"testing"
)

// W13: Locked kennt jede Schreibweise einer Kennung, die PostgreSQL als uuid annimmt – eine
// Anfrage mit Großbuchstaben, Klammern oder ohne Bindestriche umgeht die Sperre nicht.
func TestConstructionFinalLockedSpellings(t *testing.T) {
	const id = "0a1b2c3d-4e5f-6789-abcd-ef0123456789"
	cs := constructionSight{Blocked: map[string]bool{id: true}}
	for _, in := range []string{
		id,
		strings.ToUpper(id),
		"{" + id + "}",
		strings.ReplaceAll(id, "-", ""),
		"urn:uuid:" + strings.ToUpper(id),
		"  " + id + " ",
	} {
		if !cs.Locked(in) {
			t.Errorf("Locked(%q) = false, erwartet true", in)
		}
	}
	if cs.Locked("") || cs.Locked("0a1b2c3d-4e5f-6789-abcd-ef0123456780") || cs.Locked("kein-uuid") {
		t.Error("Locked: Leere, fremde oder ungültige Kennung darf nicht gesperrt sein")
	}
	if !(constructionSight{Broken: true}).Locked("kein-uuid") {
		t.Error("Locked: bei Ladefehler ist jede Anlage gesperrt")
	}
}
