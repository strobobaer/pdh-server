package web

import (
	"testing"
	"time"
)

func TestCalendarSpan(t *testing.T) {
	day := func(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, workLocation) }
	at := func(v time.Time) *time.Time { return &v }
	now := time.Date(2026, 12, 24, 23, 30, 0, 0, time.UTC) // in Berlin schon der 25.
	for name, c := range map[string]struct {
		earliest *time.Time
		from     time.Time
	}{
		"ohne Stillstand": {nil, day(2024, 12, 25)},
		"junger":          {at(day(2026, 3, 1)), day(2024, 12, 25)},
		"älter":           {at(day(2021, 5, 10).Add(8 * time.Hour)), day(2021, 5, 9)},
		"sehr alt":        {at(day(1999, 1, 1)), day(2016, 12, 25)},
	} {
		from, to := calendarSpan(now, c.earliest)
		if !from.Equal(c.from) {
			t.Errorf("%s: ab %s, erwartet %s", name, from, c.from)
		}
		if want := day(2026, 12, 25+calendarFutureDays+1); !to.Equal(want) {
			t.Errorf("%s: bis %s, erwartet %s", name, to, want)
		}
	}
}

// Rund um die Uhr verschmilzt zu einem einzigen Zeitraum; die Sicht braucht Stücke bis höchstens 24 Stunden.
func TestSplitDaily(t *testing.T) {
	start := time.Date(2026, 3, 27, 6, 0, 0, 0, workLocation)
	in := []workInterval{{start, start.Add(50 * time.Hour)}, {start.Add(60 * time.Hour), start.Add(61 * time.Hour)}}
	out := splitDaily(in)
	if len(out) != 4 || plannedWorkMinutes(out) != plannedWorkMinutes(in) {
		t.Fatalf("%d Stücke, %v Minuten", len(out), plannedWorkMinutes(out))
	}
	for i, w := range out {
		if w.End.Sub(w.Start) > 24*time.Hour || (i > 0 && w.Start.Before(out[i-1].End)) {
			t.Errorf("Stück %d: %v–%v", i, w.Start, w.End)
		}
	}
}
