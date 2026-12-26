package duedate

import (
	"testing"
	"time"
)

// Punkt 11: nur im geladenen Zeitraum suchen – dahinter sind Feiertage und Abwesenheiten unbekannt.
func TestForwardStaysInLoadedWindow(t *testing.T) {
	today := time.Date(2027, 3, 6, 0, 0, 0, 0, time.Local) // Samstag
	c := &Calendar{free: map[string]string{}, absent: map[string][]span{}, until: today.AddDate(0, 0, 1)}
	if r := c.Resolve(today, nil, today); !r.Day.Equal(today) {
		t.Errorf("Tag außerhalb des Fensters gewählt: %s", r.Day.Format(iso))
	}
}
