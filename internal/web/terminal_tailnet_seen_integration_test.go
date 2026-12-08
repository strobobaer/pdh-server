//go:build integration

package web

import "testing"

// K2: Am Spiegel wird der Tailnet-Weg nicht gemerkt; beim Löschen des Geräts geht auch die Zeile weg.
func TestTailnetSeenMirrorAndDelete(t *testing.T) {
	e := newATEnv(t)
	term := e.user("tm", "viewer", true)
	devID := e.id(`INSERT INTO terminal_devices (user_id, name, secret_sha256) VALUES ($1::uuid, 'Pi Seen', $2) RETURNING id::text`, term, hashDeviceSecret("x-seen"))
	t.Cleanup(func() {
		_, _ = e.pool.Exec(e.ctx, `DELETE FROM app_settings WHERE key = $1`, keyTerminalTailnetSeenPrefix+devID)
		_, _ = e.pool.Exec(e.ctx, `DELETE FROM terminal_devices WHERE id = $1::uuid`, devID)
	})
	count := func() int {
		var n int
		e.must(e.pool.QueryRow(e.ctx, `SELECT COUNT(*) FROM app_settings WHERE key = $1`, keyTerminalTailnetSeenPrefix+devID).Scan(&n))
		return n
	}
	hm := &Handler{db: e.pool}
	hm.SetMirror(MirrorInfo{On: true})
	hm.noteTerminalTailnetSeen(e.ctx, devID)
	if count() != 0 {
		t.Fatal("Spiegel hat geschrieben")
	}
	h := &Handler{db: e.pool}
	h.noteTerminalTailnetSeen(e.ctx, devID)
	if count() != 1 {
		t.Fatal("aktiver Server hat nicht geschrieben")
	}
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	e.must(deleteTerminalDeviceTx(e.ctx, tx, devID))
	e.must(tx.Commit(e.ctx))
	if count() != 0 {
		t.Error("Zeile blieb nach dem Löschen des Geräts")
	}
}
