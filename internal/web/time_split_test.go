package web

import (
	"testing"
	"time"
)

// splitPlan: Vorgabe Mo–Fr 07:00–14:30 (Pause 12:00–12:30), mit freien Tagen.
func splitPlan(free map[string]string) *workPlan {
	return (&workPlan{}).withCalendar(free, builtinProdDefault)
}

func splitAt(s string) time.Time {
	t, err := time.ParseInLocation("2006-01-02 15:04", s, workLocation)
	if err != nil {
		panic(err)
	}
	return t
}

func TestSplitBooking(t *testing.T) {
	free := map[string]string{"2026-12-24": "Betriebsruhe", "2026-12-26": "2. Weihnachtstag"}
	p := splitPlan(free)
	// Arten: Werktag, Samstag, Sonntag, Feiertag
	for _, c := range []struct {
		name, from, to string
		min            int
		want           timeSplit
	}{
		{"in der Schicht", "2026-12-21 08:00", "2026-12-21 10:00", 120, timeSplit{Prod: 120}},
		{"Pause ist produktionsfrei", "2026-12-21 11:30", "2026-12-21 13:00", 90, timeSplit{Prod: 60, Free: [4]int{30}}},
		{"Werktag abends", "2026-12-21 14:00", "2026-12-21 16:00", 120, timeSplit{Prod: 30, Free: [4]int{90}}},
		{"Samstag", "2026-12-19 08:00", "2026-12-19 09:00", 60, timeSplit{Free: [4]int{0, 60}}},
		{"Sonntag", "2026-12-20 08:00", "2026-12-20 09:00", 60, timeSplit{Free: [4]int{0, 0, 60}}},
		{"Betriebsruhe am Donnerstag", "2026-12-24 08:00", "2026-12-24 09:00", 60, timeSplit{Free: [4]int{0, 0, 0, 60}}},
		{"Feiertag am Samstag zählt als Feiertag", "2026-12-26 08:00", "2026-12-26 09:00", 60, timeSplit{Free: [4]int{0, 0, 0, 60}}},
		{"Nacht Freitag auf Samstag", "2026-12-18 22:00", "2026-12-19 02:00", 240, timeSplit{Free: [4]int{120, 120}}},
		{"Sommerzeit beginnt: 01:00–04:00 sind zwei Stunden", "2026-03-29 01:00", "2026-03-29 04:00", 120, timeSplit{Free: [4]int{0, 0, 120}}},
		{"Winterzeit: 01:00–04:00 sind vier Stunden", "2026-10-25 01:00", "2026-10-25 04:00", 240, timeSplit{Free: [4]int{0, 0, 240}}},
		{"gebucht weniger als die Spanne: anteilig", "2026-12-21 13:30", "2026-12-21 15:30", 60, timeSplit{Prod: 30, Free: [4]int{30}}},
		{"nichts gebucht", "2026-12-21 08:00", "2026-12-21 08:00", 0, timeSplit{}},
	} {
		if got := splitBooking(p, splitAt(c.from), splitAt(c.to), c.min, workLocation); got != c.want {
			t.Errorf("%s: %+v, erwartet %+v", c.name, got, c.want)
		}
	}
}

// Schicht über Mitternacht: nach Mitternacht noch Produktion.
func TestSplitBookingNightShift(t *testing.T) {
	p := &workPlan{Defined: true, Shifts: []workShift{{Weekday: 1, StartMin: 22 * 60, EndMin: 6 * 60}}}
	got := splitBooking(p, splitAt("2026-12-21 23:00"), splitAt("2026-12-22 07:00"), 480, workLocation)
	if want := (timeSplit{Prod: 420, Free: [4]int{60}}); got != want {
		t.Errorf("%+v, erwartet %+v", got, want)
	}
}

func TestSplitWeighted(t *testing.T) {
	s := timeSplit{Prod: 60, Free: [4]int{60, 60, 60, 60}}
	if got := s.weighted(defaultTimeFactors); got != 300 {
		t.Errorf("100 %%: %d", got)
	}
	if got := s.weighted(timeFactors{125, 150, 200, 300}); got != 60+75+90+120+180 {
		t.Errorf("Faktoren: %d", got)
	}
	if got := (timeSplit{Free: [4]int{1}}).weighted(timeFactors{150, 100, 100, 100}); got != 2 {
		t.Errorf("Rundung: %d", got)
	}
}

func TestParseTimeFactors(t *testing.T) {
	if f, err := parseTimeFactors("125", "150 %", " 200", "0"); err != nil || f != (timeFactors{125, 150, 200, 0}) {
		t.Errorf("%+v %v", f, err)
	}
	for _, bad := range []string{"", "-1", "1001", "1,5", "abc"} {
		if _, err := parseTimeFactors(bad, "100", "100", "100"); err == nil {
			t.Errorf("%q angenommen", bad)
		}
	}
}
