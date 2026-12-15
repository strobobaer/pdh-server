//go:build integration

package web

import (
	"testing"
	"time"
)

// Die Liste „Kiosk-Terminals“ nennt den Hinweis nur mit Tailnet-Name und über drei Tage ohne Tailnet-Weg.
func TestKioskListTailnetHint(t *testing.T) {
	e := newATEnv(t)
	term := e.user("th", "viewer", true)
	h := &Handler{db: e.pool}
	nameKey := keyTerminalTailnetPrefix + h.dataNetServerName()
	devID := e.id(`INSERT INTO terminal_devices (user_id, name, secret_sha256, route, last_seen_at, created_at)
		VALUES ($1::uuid, 'Pi Hinweis', $2, 'lan', NOW(), NOW() - interval '30 days') RETURNING id::text`, term, hashDeviceSecret("x-hint"))
	t.Cleanup(func() {
		_, _ = e.pool.Exec(e.ctx, `DELETE FROM app_settings WHERE key = $1 OR key = $2`, nameKey, keyTerminalTailnetSeenPrefix+devID)
		_, _ = e.pool.Exec(e.ctx, `DELETE FROM terminal_devices WHERE id = $1::uuid`, devID)
	})
	_, _ = e.pool.Exec(e.ctx, `DELETE FROM app_settings WHERE key = $1`, nameKey)
	hint := func() bool {
		views, err := h.loadPDHTerminals(e.ctx)
		e.must(err)
		for _, v := range views {
			if v.DeviceID == devID {
				return v.TailnetHint
			}
		}
		t.Fatal("Gerät nicht in der Liste")
		return false
	}
	if hint() {
		t.Error("Hinweis ohne Tailnet-Name")
	}
	e.must(h.setUpdateSetting(e.ctx, nameKey, "https://pdh.t-1.ts.net"))
	e.exec(`UPDATE app_settings SET updated_at = NOW() - interval '10 days' WHERE key = $1`, nameKey)
	if !hint() {
		t.Error("Hinweis fehlt: 10 Tage Name, nie Tailnet")
	}
	h.noteTerminalTailnetSeen(e.ctx, devID) // jetzt über das Tailnet gesehen
	if hint() {
		t.Error("Hinweis trotz jüngstem Tailnet-Weg")
	}
	e.exec(`UPDATE app_settings SET updated_at = NOW() - interval '5 days' WHERE key = $1`, keyTerminalTailnetSeenPrefix+devID)
	if !hint() {
		t.Error("Hinweis fehlt: Tailnet zuletzt vor 5 Tagen")
	}
	h.noteTerminalTailnetSeen(e.ctx, devID) // wieder gesehen: älter als eine Stunde, wird aufgefrischt
	if hint() {
		t.Error("Hinweis nach erneutem Tailnet-Weg")
	}
	var at time.Time
	e.must(e.pool.QueryRow(e.ctx, `SELECT updated_at FROM app_settings WHERE key = $1`, keyTerminalTailnetSeenPrefix+devID).Scan(&at))
	h.noteTerminalTailnetSeen(e.ctx, devID) // innerhalb der Stunde: keine Änderung
	var at2 time.Time
	e.must(e.pool.QueryRow(e.ctx, `SELECT updated_at FROM app_settings WHERE key = $1`, keyTerminalTailnetSeenPrefix+devID).Scan(&at2))
	if !at.Equal(at2) {
		t.Error("Zeitstempel öfter als stündlich geschrieben")
	}
}
