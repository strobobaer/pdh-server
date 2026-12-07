package timetracking

import (
	"encoding/json"
	"testing"

	"pdh/internal/core/timecheck"
)

// Die Antwort auf einen Start nennt je beendete Zeit auch „skipped“ (mit 0 Minuten beendet).
func TestStoppedJSONSkipped(t *testing.T) {
	b, err := json.Marshal(stoppedOut([]timecheck.Stopped{
		{ID: "a", Minutes: 30},
		{ID: "b", Skipped: true},
		{ID: "c", Minutes: 480, Stale: true},
	}))
	if err != nil {
		t.Fatal(err)
	}
	want := `[{"id":"a","minutes":30,"stale":false,"skipped":false},{"id":"b","minutes":0,"stale":false,"skipped":true},{"id":"c","minutes":480,"stale":true,"skipped":false}]`
	if string(b) != want {
		t.Errorf("%s\nerwartet %s", b, want)
	}
	if stoppedOut(nil) != nil {
		t.Error("ohne beendete Zeiten: nil (Feld entfällt)")
	}
}

// Zeit 1 (Aufgabe 6): beendete Arbeit am Terminal ist als „work“ erkennbar; ohne Buchung fehlt die Kennung.
func TestStoppedJSONWork(t *testing.T) {
	b, err := json.Marshal(stoppedOut([]timecheck.Stopped{
		{ID: "e1", Work: true, Minutes: 40},
		{Work: true, Skipped: true},
	}))
	if err != nil {
		t.Fatal(err)
	}
	want := `[{"id":"e1","minutes":40,"stale":false,"skipped":false,"work":true},{"minutes":0,"stale":false,"skipped":true,"work":true}]`
	if string(b) != want {
		t.Errorf("%s\nerwartet %s", b, want)
	}
}
