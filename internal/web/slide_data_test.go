package web

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"pdh/internal/modules/protocol"
)

// Datenobjekte frei gestalteter Folien (Paket 2, 0.82.350): Zahlenformat, Zustände, Rechte der Quellen, Seitenverdrahtung.

func TestSlideNumText(t *testing.T) {
	for _, c := range []struct {
		f    float64
		dec  int
		want string
	}{{12.34, 1, "12,3"}, {7, 0, "7"}, {0.5, 2, "0,50"}, {-3.5, 1, "-3,5"}, {1234.5, 9, "1234,500000"}, {5, -2, "5"}} {
		if got := slideNumText(c.f, c.dec); got != c.want {
			t.Errorf("slideNumText(%v, %d) = %q, erwartet %q", c.f, c.dec, got, c.want)
		}
	}
}

func TestSlideValueState(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	warn, crit := 70.0, 90.0
	above := protocol.ValueSpec{Warn: &warn, Crit: &crit}
	below := protocol.ValueSpec{Warn: &crit, Crit: &warn, Dir: "below"} // bis 90 warnen, bis 70 Alarm
	fresh := now.Add(-time.Minute)
	for _, c := range []struct {
		name string
		spec protocol.ValueSpec
		v    float64
		want string
	}{
		{"unter der Schwelle", above, 50, "ok"},
		{"Warnung", above, 70, "warn"},
		{"Alarm", above, 95, "crit"},
		{"abwärts: Alarm", below, 60, "crit"},
		{"abwärts: Warnung", below, 80, "warn"},
		{"abwärts: in Ordnung", below, 100, "ok"},
		{"ohne Schwellen", protocol.ValueSpec{}, 1e9, "ok"},
	} {
		if got := slideValueState(c.v, c.spec, fresh, now); got != c.want {
			t.Errorf("%s: %s, erwartet %s", c.name, got, c.want)
		}
	}
	old := above
	old.StaleMin = 30
	if got := slideValueState(95, old, now.Add(-time.Hour), now); got != "stale" {
		t.Errorf("zu alte Messung: %s, erwartet stale (geht vor dem Alarm)", got)
	}
	if got := slideValueState(95, old, now.Add(-10*time.Minute), now); got != "crit" {
		t.Errorf("frische Messung: %s, erwartet crit", got)
	}
}

// Welches Recht gilt für welche Quelle: nie „irgendeines“, und kein Recht der Quelle ersetzt die Abteilung der Anlage.
func TestSlideValuePerm(t *testing.T) {
	for src, want := range map[string]string{
		protocol.ValueSrcMeter: "energy.view", protocol.ValueSrcMeasure: "infrastructure.view", protocol.ValueSrcMapping: "import.read",
	} {
		if got := slideValuePerm(src); got != want {
			t.Errorf("Quelle %s: Recht %s, erwartet %s", src, got, want)
		}
	}
	if got := slideValuePerm("unbekannt"); got == "" {
		t.Error("eine unbekannte Quelle braucht trotzdem ein Recht (kein leeres)")
	}
}

func TestSlideIDList(t *testing.T) {
	a, b := "01939C0E-0000-7000-8000-0000000000A1", "01939c0e-0000-7000-8000-0000000000a2"
	got := slideIDList(a + ", " + b + ",nicht-gueltig,'; DROP TABLE x;--")
	if len(got) != 2 || got[0] != strings.ToLower(a) || got[1] != b {
		t.Errorf("slideIDList: %v", got)
	}
	var many []string
	for i := 0; i < 30; i++ {
		many = append(many, b)
	}
	if n := len(slideIDList(strings.Join(many, ","))); n != 12 {
		t.Errorf("höchstens 12 Kennungen, waren %d", n)
	}
}

// Die Seite der Zeichenfläche lädt den Player (Daten-Vorschau) und seine Gestaltung, und der Player kann Datenobjekte zeichnen.
func TestDesignSlideDataWiring(t *testing.T) {
	page := readStatic(t, "../../web/templates/design_slide.gohtml")
	i, j := strings.Index(page, `uiURL "pdh-slides.js"`), strings.Index(page, `uiURL "pdh-designer-slide.js"`)
	if i < 0 || j < i {
		t.Error("design_slide.gohtml: pdh-slides.js muss vor pdh-designer-slide.js stehen (Vorschau mit Daten)")
	}
	if !strings.Contains(page, `uiURL "pdh-slides.css"`) {
		t.Error("design_slide.gohtml: pdh-slides.css fehlt (Gestaltung der Datenobjekte)")
	}
	player := readStatic(t, "../../web/static/ui/pdh-slides.js")
	for _, want := range []string{"renderLive", "renderValue", "drawLive: liveBody", "s.lives", "s.values"} {
		if !strings.Contains(player, want) {
			t.Errorf("pdh-slides.js enthält %q nicht", want)
		}
	}
	draw := readStatic(t, "../../web/static/ui/pdh-slide-draw.js")
	for _, want := range []string{"qrNode", "drawValue", "sd-live", "sd-value", "sd-qr"} {
		if !strings.Contains(draw, want) {
			t.Errorf("pdh-slide-draw.js enthält %q nicht", want)
		}
	}
	// Browser rechnet nichts über Rechte: nirgends im Player oder in der Zeichenfunktion wird ein Recht genannt.
	for name, src := range map[string]string{"pdh-slides.js": player, "pdh-slide-draw.js": draw} {
		for _, bad := range []string{"hasPerm", "energy.view", "import.read", "infrastructure.view"} {
			if strings.Contains(src, bad) {
				t.Errorf("%s: %q gehört nicht in den Browser", name, bad)
			}
		}
	}
}

// Messwerte erscheinen im Dokument der Anzeige ohne Quelle: slides.json trägt sie getrennt in „values“, nie die Kennung der Quelle.
func TestSlideValueJSONHasNoSource(t *testing.T) {
	v := slideValueJSON{Label: "Leistung", Text: "12,3", Unit: "kW", State: "ok"}
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"ref", "src", "field", "infra"} {
		if strings.Contains(strings.ToLower(string(raw)), `"`+bad+`"`) {
			t.Errorf("slideValueJSON verrät %q: %s", bad, raw)
		}
	}
}
