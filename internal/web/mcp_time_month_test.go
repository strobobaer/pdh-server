package web

import (
	"testing"
	"time"
)

// Ein Vorschlag der KI beginnt nie im Vormonat – auch nicht in der Nacht zum Monatsersten.
func TestKITimeMonthRule(t *testing.T) {
	at := func(m time.Month, d, h, min int) time.Time { return time.Date(2027, m, d, h, min, 0, 0, workLocation) }
	for _, c := range []struct {
		name         string
		start, asked time.Time
		bad          bool
	}{
		{"Nachtschicht am Monatsersten", at(1, 31, 22, 0), at(2, 1, 6, 0), true},
		{"eine Minute vor Mitternacht", at(1, 31, 23, 59), at(2, 1, 0, 10), true},
		{"ab Mitternacht", at(2, 1, 0, 0), at(2, 1, 0, 10), false},
		{"Vorschlag vom Monatsletzten bleibt gültig", at(1, 31, 14, 0), at(1, 31, 23, 0), false},
		{"in Weltzeit noch der alte Monat", at(2, 1, 0, 30).UTC(), at(2, 1, 1, 0), false},
	} {
		if got := timeProposalMonthBad(c.start, c.asked); got != c.bad {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}
