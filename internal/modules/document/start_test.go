package document

import "testing"

// Jede Art, die sich unter „Neues Dokument“ anlegen lässt, startet mit Seitengestaltung und ohne Meldung.
func TestStartDefinitionEveryKind(t *testing.T) {
	for _, k := range []Kind{KindProtocolMaintenance, KindProtocolTime, KindFormIssue, KindFormWork, KindFormInspection, KindFormDelivery, KindFormTooling,
		KindFormFill, KindScheduleShift, KindMailGeneral} {
		def, ok := StartDefinition(k)
		if !ok {
			t.Errorf("%s: keine Startfassung", k)
			continue
		}
		if len(def.Masters) == 0 {
			t.Errorf("%s: ohne Seitengestaltung", k)
		}
		if p := Validate(k, def); len(p) != 0 {
			t.Errorf("%s: %v", k, p)
		}
	}
}
