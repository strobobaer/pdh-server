package maintenance

import (
	"testing"
	"time"
)

func TestObligationNextDue(t *testing.T) {
	d := func(s string) time.Time {
		v, err := time.Parse("2006-01-02", s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	for _, c := range []struct {
		done     string
		months   int
		monthEnd bool
		want     string
	}{
		{"2026-03-15", 12, false, "2027-03-15"},
		{"2026-03-15", 12, true, "2027-03-31"},
		{"2027-02-10", 12, true, "2028-02-29"},
		{"2026-01-31", 1, true, "2026-02-28"}, // kein Überlauf in den März
		{"2026-11-30", 2, true, "2027-01-31"},
		{"2026-03-15", 0, true, ""},
		{"2026-08-31", 6, false, "2027-02-28"}, // letzter Tag des Zielmonats, nicht der 03.03.
		{"2026-01-31", 1, false, "2026-02-28"},
		{"2028-02-29", 12, false, "2029-02-28"},
		{"2027-08-30", 6, false, "2028-02-29"},
		{"2026-12-31", 2, false, "2027-02-28"},
		{"2026-02-28", 6, false, "2026-08-28"},
	} {
		got := ""
		if n := ObligationNextDue(d(c.done), c.months, c.monthEnd); n != nil {
			got = n.Format("2006-01-02")
		}
		if got != c.want {
			t.Errorf("%s +%d (Monatsende %v): %q, erwartet %q", c.done, c.months, c.monthEnd, got, c.want)
		}
	}
}
