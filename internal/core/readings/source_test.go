package readings

import (
	"testing"
	"time"
)

func TestSourceValue(t *testing.T) {
	counter := Config{Name: "Stunden", FieldType: "number", Kind: KindCounter}
	measure := Config{Name: "Temperatur", FieldType: "number", Kind: KindMeasure}
	box := Config{Name: "Tür", FieldType: "checkbox", Kind: KindState}
	for _, c := range []struct {
		cfg            Config
		german         bool
		raw            string
		factor, offset float64
		want           string
		bad            bool
	}{
		{counter, false, "7200", 1.0 / 3600, 0, "2", false},
		{counter, false, "1234.567", 1, 0, "1234,567", false}, // MQTT: Punkt ist Dezimalpunkt
		{counter, false, "1.234", 1, 0, "1,234", false},
		{counter, true, "1.234", 1, 0, "", true}, // Datei: mehrdeutig
		{counter, true, "1.234,5", 1, 100, "1334,5", false},
		{counter, false, "5", 1, -10, "", true}, // negativer Zählerstand
		{measure, false, "5", 1, -10, "-5", false},
		{counter, false, "offline", 1, 0, "", true},
		{counter, false, "NaN", 1, 0, "", true},
		{box, false, "true", 1, 0, "Ja", false},
		{box, false, "0", 1, 0, "Nein", false},
		{box, false, "vielleicht", 1, 0, "", true},
	} {
		got, _, err := SourceValue(c.cfg, c.german, c.raw, c.factor, c.offset)
		if got != c.want || (err != nil) != c.bad {
			t.Errorf("%q (%s): %q %v", c.raw, c.cfg.Name, got, err)
		}
		// was geliefert wird, liest Write genauso wieder
		if !c.bad && c.cfg.Numeric() {
			if _, ok := ParseNumber(got); !ok {
				t.Errorf("%q: %q nicht lesbar", c.raw, got)
			}
		}
	}
}

func TestPeriodStart(t *testing.T) {
	now := time.Date(2026, 12, 16, 14, 35, 12, 7, time.Local) // Mittwoch
	for every, want := range map[string]time.Time{
		EveryHour:  time.Date(2026, 12, 16, 14, 0, 0, 0, time.Local),
		EveryDay:   time.Date(2026, 12, 16, 0, 0, 0, 0, time.Local),
		EveryWeek:  time.Date(2026, 12, 14, 0, 0, 0, 0, time.Local),
		EveryMonth: time.Date(2026, 12, 1, 0, 0, 0, 0, time.Local),
	} {
		if got := PeriodStart(now, every); !got.Equal(want) {
			t.Errorf("%s: %v", every, got)
		}
	}
	if got := PeriodStart(time.Date(2026, 12, 20, 1, 0, 0, 0, time.Local), EveryWeek); got.Day() != 14 {
		t.Errorf("Sonntag gehört zur Woche ab Montag: %v", got)
	}
}
