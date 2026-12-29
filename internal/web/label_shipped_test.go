package web

import (
	"slices"
	"testing"

	"pdh/internal/modules/document"
)

// Jede frühere Auslieferung steht mit ihrer Prüfsumme in der Liste, die jetzige nicht – sonst zöge ein Update sie nicht nach.
func TestLabelShippedOldFingerprints(t *testing.T) {
	list := labelShippedList()
	for i, def := range oldShipped(t) {
		fp, err := document.Fingerprint(def)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(list[i].Old, fp) {
			t.Errorf("%s: %s fehlt", list[i].Name, fp)
		}
		if now, _ := document.Fingerprint(list[i].Def); slices.Contains(list[i].Old, now) || list[i].Rev < 2 {
			t.Errorf("%s: die jetzige Gestaltung gilt als alt", list[i].Name)
		}
	}
}
