package timecheck

import (
	"testing"
	"time"
)

func freeAt(h, m int) time.Time { return time.Date(2026, 12, 9, h, m, 0, 0, time.UTC) }

func freeSpans(gs []Interval) []string {
	out := make([]string, 0, len(gs))
	for _, g := range gs {
		out = append(out, g.Start.Format("15:04")+"-"+g.End.Format("15:04"))
	}
	return out
}

func freeWant(t *testing.T, got []Interval, want ...string) {
	t.Helper()
	s := freeSpans(got)
	if len(s) != len(want) {
		t.Fatalf("Lücken %v, erwartet %v", s, want)
	}
	for i := range want {
		if s[i] != want[i] {
			t.Fatalf("Lücken %v, erwartet %v", s, want)
		}
	}
}

func TestFreeGapsEmptyDay(t *testing.T) {
	freeWant(t, FreeGaps(nil, freeAt(6, 0), freeAt(18, 0), 15*time.Minute), "06:00-18:00")
}

func TestFreeGapsMergesOverlaps(t *testing.T) {
	busy := []Interval{
		{Start: freeAt(8, 30), End: freeAt(10, 0)},
		{Start: freeAt(7, 0), End: freeAt(9, 0)},
	}
	freeWant(t, FreeGaps(busy, freeAt(6, 0), freeAt(18, 0), 15*time.Minute), "06:00-07:00", "10:00-18:00")
}

func TestFreeGapsMinLength(t *testing.T) {
	busy := []Interval{
		{Start: freeAt(7, 0), End: freeAt(7, 50)},
		{Start: freeAt(8, 0), End: freeAt(9, 0)},
	}
	freeWant(t, FreeGaps(busy, freeAt(6, 0), freeAt(18, 0), 15*time.Minute), "06:00-07:00", "09:00-18:00")
}

func TestFreeGapsOpenBlocksRest(t *testing.T) {
	busy := []Interval{
		{Start: freeAt(8, 0), End: freeAt(9, 0)},
		{Start: freeAt(13, 5), Open: true, Kind: "running"},
	}
	freeWant(t, FreeGaps(busy, freeAt(6, 0), freeAt(18, 0), 15*time.Minute), "06:00-08:00", "09:00-13:05")
}

func TestFreeGapsClipsToWindow(t *testing.T) {
	busy := []Interval{{Start: freeAt(5, 0), End: freeAt(6, 30)}}
	freeWant(t, FreeGaps(busy, freeAt(6, 0), freeAt(18, 0), 15*time.Minute), "06:30-18:00")
}

func TestFreeGapsEmptyWindow(t *testing.T) {
	if g := FreeGaps(nil, freeAt(10, 0), freeAt(10, 0), 15*time.Minute); len(g) != 0 {
		t.Fatalf("leeres Fenster: %v", freeSpans(g))
	}
}
