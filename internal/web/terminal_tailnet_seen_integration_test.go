//go:build integration

package web

import (
	"context"
	"strings"
	"testing"
	"time"
)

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

// R3: Das Merken hängt an der Existenz des Geräts: Eine Löschung in offener Transaktion hält das parallele
// Merken an, nach dem Commit bleibt keine Zeile übrig.
func TestTailnetSeenRaceWithDelete(t *testing.T) {
	// Gesamtfrist ganz vorn: Benutzer, Geräte-INSERT und alles Weitere laufen unter diesem Kontext
	// (newATEnv selbst nimmt keinen Kontext an; danach bindet e.ctx = ctx die Helfer daran).
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	e := newATEnv(t)
	e.ctx = ctx
	term := e.user("tr", "viewer", true)
	devID := e.id(`INSERT INTO terminal_devices (user_id, name, secret_sha256) VALUES ($1::uuid, 'Pi Race', $2) RETURNING id::text`, term, hashDeviceSecret("x-race"))
	t.Cleanup(func() { // Aufräumen unter eigener Frist
		for _, q := range []string{`DELETE FROM app_settings WHERE key = $1`, `DELETE FROM terminal_devices WHERE id = $1::uuid`} {
			cctx, ccancel := context.WithTimeout(context.Background(), 10*time.Second) // je Anweisung eigene Frist
			arg := keyTerminalTailnetSeenPrefix + devID
			if strings.Contains(q, "terminal_devices") {
				arg = devID
			}
			if _, err := e.pool.Exec(cctx, q, arg); err != nil {
				t.Logf("Aufräumen (%s): %v", q, err)
			}
			ccancel()
		}
	})
	h := &Handler{db: e.pool}
	tx, err := e.pool.Begin(ctx)
	e.must(err)
	t.Cleanup(func() { // nach einem Fehlschlag die Sperre lösen, bevor aufgeräumt wird – unter eigener Frist
		rctx, rcancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer rcancel()
		_ = tx.Rollback(rctx)
	})
	e.must(deleteTerminalDeviceTx(ctx, tx, devID))
	done := make(chan struct{})
	go func() {
		h.noteTerminalTailnetSeen(ctx, devID)
		close(done)
	}()
	var txPID int
	e.must(tx.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&txPID))
	// warten, bis die Merk-Abfrage belegbar von der Löschtransaktion blockiert wird (statt fester Zeit)
	waiting := false
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline) && !waiting; {
		var n int
		e.must(e.pool.QueryRow(ctx, `SELECT COUNT(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock'
			  AND query LIKE '%FROM terminal_devices%FOR KEY SHARE%'
			  AND $1 = ANY(pg_blocking_pids(pid))`, txPID).Scan(&n))
		if waiting = n > 0; !waiting {
			select {
			case <-done:
				t.Fatal("Merken lief an der offenen Löschung vorbei")
			case <-time.After(20 * time.Millisecond):
			}
		}
	}
	if !waiting {
		t.Fatal("die Merk-Abfrage wird nicht von der Löschtransaktion blockiert (Frist 5 s)")
	}
	select {
	case <-done:
		t.Fatal("Merken lief an der offenen Löschung vorbei")
	default:
	}
	e.must(tx.Commit(ctx))
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Merken hängt nach dem Commit")
	}
	var n int
	e.must(e.pool.QueryRow(ctx, `SELECT COUNT(*) FROM app_settings WHERE key = $1`, keyTerminalTailnetSeenPrefix+devID).Scan(&n))
	if n != 0 {
		t.Errorf("%d Zeilen nach der Löschung", n)
	}
}
