package sysload

import "time"

// NextTick: die nächste Sekunde 30. Gemessen wird mitten in der Minute, damit Schwankungen des
// Takts keine Minute auslassen oder doppelt belegen.
func NextTick(now time.Time) time.Time {
	t := now.Truncate(time.Minute).Add(30 * time.Second)
	if !t.After(now) {
		t = t.Add(time.Minute)
	}
	return t
}
