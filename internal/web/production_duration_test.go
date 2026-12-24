package web

import (
	"testing"
	"time"
)

// Dauer in Produktionszeit: Wochenende und Feiertag zählen nicht, ohne Anlage gilt die Vorgabe.
func TestProductionMinutesOf(t *testing.T) {
	at := func(day, h, m int) time.Time { return time.Date(2026, 12, day, h, m, 0, 0, workLocation) }
	free := map[string]string{"2026-12-24": "Heiligabend"}
	plans := map[string]*workPlan{
		"":  (&workPlan{}).withCalendar(free, builtinProdDefault),
		"a": (&workPlan{Defined: true, Shifts: []workShift{{Weekday: 6, StartMin: 6 * 60, EndMin: 10 * 60}}}).withCalendar(free, builtinProdDefault),
	}
	got := productionMinutesOf(plans, []prodSpan{
		{"", at(18, 13, 0), at(21, 9, 0)},     // Fr 13:00 bis Mo 09:00: 90 + 120
		{"a", at(18, 13, 0), at(21, 9, 0)},    // eigene Zeiten: nur Samstag 4 Std.
		{"", at(24, 7, 0), at(24, 14, 0)},     // Feiertag
		{"", at(21, 9, 0), at(18, 13, 0)},     // Ende vor Beginn
		{"fremd", at(21, 7, 0), at(21, 8, 0)}, // unbekannte Anlage: wie ohne Anlage
	})
	for i, want := range []float64{210, 240, 0, 0, 60} {
		if got[i] != want {
			t.Errorf("Zeitraum %d: %v Minuten, erwartet %v", i, got[i], want)
		}
	}
}
