package web

import (
	"slices"
	"testing"

	"pdh/internal/modules/document"
	"pdh/internal/modules/protocol"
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

// Stand 4 (Anlagenname, Linienname, Gerätename): Die Fassung davor ist dieselbe ohne die drei ausgeblendeten Felder.
func TestLabelShippedAssetRev3(t *testing.T) {
	n := 0
	for _, x := range labelShippedList() {
		if x.Kind != document.KindLabelAsset || x.Variant != "" {
			continue
		}
		n++
		x.Def.Pages[0].Body = slices.DeleteFunc(x.Def.Pages[0].Body, func(e protocol.Element) bool {
			return e.Field == "anlage" || e.Field == "linie" || e.Field == "geraet"
		})
		fp, err := document.Fingerprint(x.Def)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(x.Old, fp) {
			t.Errorf("%s: %s fehlt", x.Name, fp)
		}
	}
	if n != 2 {
		t.Errorf("%d Vorlagen statt 2", n)
	}
}
