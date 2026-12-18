package web

import "testing"

// Die Taste „Arbeitsschein“ gibt es nur mit „Formulare drucken“ und nicht bei Rüstzeiten.
func TestWorkRecActsPrintForm(t *testing.T) {
	id := "00000000-0000-4000-8000-000000000001"
	for key, k := range workKinds {
		off := buildWorkRecActs(workRecInput{Kind: k, ID: id, Open: true})
		if off.PrintForm.OK {
			t.Errorf("%s: Arbeitsschein ohne Recht angeboten", key)
		}
		on := buildWorkRecActs(workRecInput{Kind: k, ID: id, Open: true, FormPrintOK: true})
		if key == setupRef {
			if on.PrintForm.OK {
				t.Errorf("%s: Rüstzeit hat keinen Arbeitsschein", key)
			}
			continue
		}
		if !on.PrintForm.OK || on.PrintForm.Arg != "/forms/arbeitsschein/"+key+"/"+id {
			t.Errorf("%s: Arbeitsschein fehlt oder falsche Adresse: %+v", key, on.PrintForm)
		}
	}
}