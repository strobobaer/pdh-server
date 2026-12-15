package protocol

import (
	"testing"
	"time"
)

func TestDueSlot(t *testing.T) {
	loc, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Skip(err)
	}
	at := func(s string) time.Time {
		v, err := time.ParseInLocation("2006-01-02 15:04", s, loc)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	for _, c := range []struct {
		freq              string
		weekday, monthday int
		clock, now, want  string
	}{
		{"daily", 0, 0, "06:00", "2027-03-10 07:00", "2027-03-10 06:00"},
		{"daily", 0, 0, "06:00", "2027-03-10 05:59", "2027-03-09 06:00"},
		{"weekly", 1, 0, "06:00", "2027-03-10 07:00", "2027-03-08 06:00"}, // Mittwoch -> Montag
		{"weekly", 7, 0, "06:00", "2027-03-08 07:00", "2027-03-07 06:00"}, // Sonntag
		{"weekly", 3, 0, "06:00", "2027-03-10 05:00", "2027-03-03 06:00"},
		{"monthly", 0, 31, "06:00", "2027-03-01 00:00", "2027-02-28 06:00"},
		{"monthly", 0, 1, "06:00", "2027-01-01 05:00", "2026-12-01 06:00"},
		{"daily", 0, 0, "02:30", "2027-03-28 04:00", "2027-03-28 03:30"}, // Zeitumstellung: 02:30 gibt es nicht
	} {
		got := DueSlot(c.freq, c.weekday, c.monthday, c.clock, at(c.now))
		if !got.Equal(at(c.want)) {
			t.Errorf("%s %s um %s: %s, erwartet %s", c.freq, c.now, c.clock, got.Format("2006-01-02 15:04"), c.want)
		}
		if got.After(at(c.now)) {
			t.Errorf("%s: Termin liegt in der Zukunft", c.now)
		}
	}
}

func TestPeriod(t *testing.T) {
	day := func(s string) time.Time {
		v, _ := time.Parse("2006-01-02", s)
		return v
	}
	slot := day("2027-03-10").Add(6 * time.Hour)
	for _, c := range []struct{ p, from, to string }{
		{PeriodDay, "2027-03-09", "2027-03-09"},
		{PeriodWeek, "2027-03-01", "2027-03-07"},
		{PeriodMonth, "2027-02-01", "2027-02-28"},
	} {
		from, to := Period(c.p, slot)
		if from.Format("2006-01-02") != c.from || to.Format("2006-01-02") != c.to {
			t.Errorf("%s: %s bis %s", c.p, from.Format("2006-01-02"), to.Format("2006-01-02"))
		}
	}
}
