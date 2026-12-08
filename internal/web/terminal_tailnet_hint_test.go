package web

import (
	"testing"
	"time"
)

func TestTerminalTailnetHint(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	ago := func(d time.Duration) *time.Time { x := now.Add(-d); return &x }
	day := 24 * time.Hour
	cases := []struct {
		name    string
		route   string
		online  bool
		paired  time.Time
		nameSet *time.Time
		seen    *time.Time
		want    bool
	}{
		{"seit 5 Tagen nur LAN", "LAN", true, now.Add(-30 * day), ago(10 * day), nil, true},
		{"Tailnet zuletzt vor 5 Tagen", "LAN", true, now.Add(-30 * day), ago(10 * day), ago(5 * day), true},
		{"Tailnet gestern", "LAN", true, now.Add(-30 * day), ago(10 * day), ago(1 * day), false},
		{"Name erst gestern eingetragen", "LAN", true, now.Add(-30 * day), ago(1 * day), nil, false},
		{"gerade gekoppelt", "LAN", true, now.Add(-1 * day), ago(10 * day), nil, false},
		{"kein Name hinterlegt", "LAN", true, now.Add(-30 * day), nil, nil, false},
		{"jetzt über Tailnet", "Tailnet", true, now.Add(-30 * day), ago(10 * day), nil, false},
		{"offline", "LAN", false, now.Add(-30 * day), ago(10 * day), nil, false},
	}
	for _, c := range cases {
		if got := terminalTailnetHint(c.route, c.online, c.paired, c.nameSet, c.seen, now); got != c.want {
			t.Errorf("%s: %v, erwartet %v", c.name, got, c.want)
		}
	}
}
