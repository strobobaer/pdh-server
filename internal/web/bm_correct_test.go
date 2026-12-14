package web

import (
	"strings"
	"testing"
)

// Auswertung der Betriebsmittelausgabe: berichtigte Zeilen, Verweis „Berichtigen“ und Formular, in
// beiden Rahmen.
func TestBMCorrectRender(t *testing.T) {
	for _, newFrame := range []bool{false, true} {
		d := BMData{Tab: "auswertung", Once: "o1", Total: "0,00"}
		d.Lang, d.Page, d.NewFrame = "de", "bm", newFrame
		d.Report = []bmReportRow{{Person: "Neu Person", Before: "Alt Person", Why: "verwechselt", FixURL: "/bm?fix=1"}, {Person: "Zweite", Void: true}}
		out := renderFrameForTest(t, "bm", d)
		for _, want := range []string{"berichtigt: vorher Alt Person", "verwechselt", `href="/bm?fix=1#bm-fix"`, "storniert"} {
			if !strings.Contains(out, want) {
				t.Errorf("neuer Rahmen %v: %q fehlt", newFrame, want)
			}
		}
		if strings.Contains(out, `action="/bm/correct"`) {
			t.Error("Formular ohne gewählte Zeile")
		}
		d.Fix = &bmFix{ID: "z1", Label: "Schürze – Neu", Person: "p2", Kst: "k1",
			Persons: []UserOption{{ID: "p1", Name: "Eins"}, {ID: "p2", Name: "Zwei"}}, CostCenters: []partnerOption{{Value: "k1", Label: "100"}}}
		out = renderFrameForTest(t, "bm", d)
		for _, want := range []string{`action="/bm/correct"`, `<option value="p2" selected>Zwei`, `<option value="k1" selected>100`, `name="reason" required`} {
			if !strings.Contains(out, want) {
				t.Errorf("neuer Rahmen %v: %q fehlt", newFrame, want)
			}
		}
	}
}
