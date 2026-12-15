package web

import (
	"testing"
	"time"
)

// Aufgaben mit Termin nach Sonntag der laufenden Woche gelten als „später fällig“.
func TestTaskIsLater(t *testing.T) {
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.Local) // Mittwoch
	day := func(d int) time.Time { return time.Date(2026, 12, d, 0, 0, 0, 0, time.UTC) }
	cases := map[int]bool{14: false, 16: false, 20: false, 21: true, 30: true} // Sonntag = 20.12.
	for d, want := range cases {
		if got := taskIsLater(day(d), now); got != want {
			t.Errorf("Termin %d.12.: später = %v, erwartet %v", d, got, want)
		}
	}
}
