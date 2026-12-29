package web

import "testing"

func TestEntryDurationNeverZero(t *testing.T) {
	for min, want := range map[int]string{0: "unter 1 min", 1: "1min", 65: "1h 05min"} {
		if got := entryDurationText(min); got != want {
			t.Errorf("Buchung %d: %q, erwartet %q", min, got, want)
		}
	}
	if got := durationText(0); got != "0min" { // Summen
		t.Errorf("Summe 0: %q", got)
	}
	for min, want := range map[float64]string{0: "0 Min.", 0.2: "unter 1 Min.", 0.6: "1 Min.", 61: "1 Std. 1 Min."} {
		if got := singleDuration(min); got != want {
			t.Errorf("Vorgang %v: %q, erwartet %q", min, got, want)
		}
	}
}
