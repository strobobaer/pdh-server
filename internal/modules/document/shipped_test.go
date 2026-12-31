package document

import "testing"

// Je Art eine Vorlage hoch und eine quer, alle gültig; keine Mails, Folien oder Firmenköpfe.
func TestShippedTemplates(t *testing.T) {
	seen := map[string]bool{}
	for _, x := range ShippedTemplates() {
		seen[x.settingKey()] = true
		if (x.Def.Format.W > x.Def.Format.H) != x.Landscape || x.Def.Format.Size != "A4" {
			t.Errorf("%s: Format %+v", x.Name, x.Def.Format)
		}
		if p := Validate(x.Kind, x.Def); len(p) > 0 {
			t.Errorf("%s: %v", x.Name, p)
		}
		if !hasBody(x.Def) {
			t.Errorf("%s: ohne Inhalt", x.Name)
		}
	}
	n := 0
	for _, k := range []Kind{KindProtocolMaintenance, KindProtocolTime, KindScheduleShift, KindFormIssue, KindFormWork, KindFormInspection, KindFormDelivery, KindFormTooling, KindFormFill} {
		for _, o := range []string{"P", "L"} {
			if n++; !seen["forms.shipped."+string(k)+"."+o] {
				t.Errorf("%s %s fehlt", k, o)
			}
		}
	}
	if len(seen) != n {
		t.Errorf("unerwartete Vorlagen: %v", seen)
	}
}
