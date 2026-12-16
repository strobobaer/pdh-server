package web

import (
	"testing"
	"time"
)

func TestWaitRule(t *testing.T) {
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.Local)
	today := localDate(now)
	yesterday := today.AddDate(0, 0, -1)
	if recordOverdue(waitStatus, yesterday, now) {
		t.Error("wartend ist nie überfällig")
	}
	if !recordOverdue("open", yesterday, now) || recordOverdue("open", today, now) {
		t.Error("überfällig ist, was vor heute fällig war")
	}
	if waitIsDue(waitStatus, nil, now) || !waitIsDue(waitStatus, &today, now) || waitIsDue("open", &today, now) {
		t.Error("Wiedervorlage fällig: wartend und Termin erreicht")
	}
	tomorrow := today.AddDate(0, 0, 1)
	if waitIsDue(waitStatus, &tomorrow, now) {
		t.Error("morgen ist noch nicht fällig")
	}
	if text, due := waitBadge("de", &today, now); !due || text != "Wiedervorlage fällig" {
		t.Errorf("Marke %q %v", text, due)
	}
	if text, due := waitBadge("de", &tomorrow, now); due || text != "Wiedervorlage 17.12." {
		t.Errorf("Zeile %q %v", text, due)
	}
	if text, _ := waitBadge("de", nil, now); text != "ohne Wiedervorlage" {
		t.Errorf("ohne Termin: %q", text)
	}
	for _, c := range []struct {
		until, reason string
		required, ok  bool
	}{
		{"", "", true, false},
		{"", "", false, true},
		{"2026-12-16", "Teil bestellt", true, true},
		{"2026-12-15", "", false, false},
		{"16.12.2026", "", false, false},
		{"2026-12-20", string(make([]rune, 201)), false, false},
	} {
		if _, err := parseWait(c.until, c.reason, c.required, now); (err == nil) != c.ok {
			t.Errorf("parseWait(%q, %d Zeichen, %v): %v", c.until, len(c.reason), c.required, err)
		}
	}
}
