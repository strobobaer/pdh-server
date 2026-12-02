package extsync

import (
	"testing"
	"time"
)

// archivedDowntimeDiffers folgt den Voraussetzungen des Stillstands-Updates: Ohne Anlage
// schreibt der Abgleich den Stillstand gar nicht (nur Vermerk „ohne Anlage“) – also auch
// kein Archiv-Vermerk, selbst wenn Grund, Beginn oder Ende abweichen.
func TestArchivedDowntimeDiffers(t *testing.T) {
	start := time.Date(2026, 11, 30, 6, 0, 0, 0, time.UTC)
	end := start.Add(time.Hour)
	later := start.Add(2 * time.Hour)
	cases := []struct {
		name          string
		wantEnd       *time.Time
		infra, reason string
		want          bool
	}{
		{"gleich", &end, "A", "G1", false},
		{"anderer Grund", &end, "A", "G2", true},
		{"anderes Ende", &later, "A", "G1", true},
		{"andere Anlage", &end, "B", "G1", true},
		{"ohne Anlage, anderer Grund", &end, "", "G2", false},
		{"ohne Anlage, anderes Ende", &later, "", "G1", false},
		{"kein neues Ende", nil, "A", "G1", false},
	}
	for _, c := range cases {
		if got := archivedDowntimeDiffers(start, &end, "A", "G1", start, c.wantEnd, c.infra, c.reason); got != c.want {
			t.Errorf("%s: %v, erwartet %v", c.name, got, c.want)
		}
	}
}
