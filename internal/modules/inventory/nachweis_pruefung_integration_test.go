//go:build integration

// Befunde der Schlussprüfung zum Inventur-Nachweis (Festschreibung, Wettläufe, Storno).
package inventory

import (
	"context"
	"strings"
	"testing"
	"time"
)

// blocks führt write in zweiter Verbindung aus, während first noch offen ist: write muss warten
// und liefert nach dem Commit von first seinen Fehler.
func (e *lockEnv) afterCommit(t *testing.T, first func(context.Context) (commit func() error), write func(context.Context) error) error {
	t.Helper()
	ctx := context.Background()
	commit := first(ctx)
	done := make(chan error, 1)
	go func() { done <- write(ctx) }()
	select {
	case err := <-done:
		_ = commit()
		t.Fatalf("hat nicht auf die offene Transaktion gewartet (%v)", err)
	case <-time.After(500 * time.Millisecond):
	}
	if err := commit(); err != nil {
		t.Fatal(err)
	}
	return <-done
}

// Zähleinträge und Zählmengen, die während des Abschlusses kommen, werden abgelehnt.
func TestNoWriteAfterConcurrentClose(t *testing.T) {
	e := newLockEnv(t)
	e.put(t, e.part, e.n1, 3)
	sid, items := e.stocktake(t, e.n1, e.n1)
	item := itemOf(t, items, e.part, e.n1)
	for name, q := range map[string]struct {
		sql  string
		args []any
	}{
		"Zähleintrag": {`INSERT INTO inventory_count_entries (session_id, item_id, part_id, counted_qty, counted_by, source)
			VALUES ($1::uuid, $2::uuid, $3::uuid, 2, $4::uuid, 'page')`, []any{sid, item.ID, e.part, e.uid}},
		"Zählmenge":   {`UPDATE inventory_session_items SET counted_qty = 2 WHERE id = $1::uuid`, []any{item.ID}},
		"Bestätigung": {`INSERT INTO inventory_confirmations (session_id, user_id) VALUES ($1::uuid, $2::uuid)`, []any{sid, e.uid}},
	} {
		tx, err := e.pool.Begin(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		err = e.afterCommit(t, func(ctx context.Context) func() error {
			if _, err := tx.Exec(ctx, `UPDATE inventory_sessions SET status = 'cancelled', cancelled_by = $2::uuid,
				cancelled_at = now(), cancel_reason = 'Abbruch während des Zählens' WHERE id = $1::uuid`, sid, e.uid); err != nil {
				t.Fatal(err)
			}
			return func() error { return tx.Rollback(ctx) } // Rückrollen: die nächste Runde braucht die offene Inventur
		}, func(ctx context.Context) error {
			_, err := e.pool.Exec(ctx, q.sql, q.args...)
			return err
		})
		if err != nil {
			t.Errorf("%s nach zurückgerolltem Abschluss: %v", name, err)
		}
	}
	tx, err := e.pool.Begin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	err = e.afterCommit(t, func(ctx context.Context) func() error {
		if _, err := tx.Exec(ctx, `UPDATE inventory_sessions SET status = 'cancelled', cancelled_by = $2::uuid,
			cancelled_at = now(), cancel_reason = 'Abbruch während des Zählens' WHERE id = $1::uuid`, sid, e.uid); err != nil {
			t.Fatal(err)
		}
		return func() error { return tx.Commit(ctx) }
	}, func(ctx context.Context) error {
		_, err := e.pool.Exec(ctx, `INSERT INTO inventory_count_entries (session_id, item_id, part_id, counted_qty, counted_by, source)
			VALUES ($1::uuid, $2::uuid, $3::uuid, 2, $4::uuid, 'page')`, sid, item.ID, e.part, e.uid)
		return err
	})
	if err == nil || !strings.Contains(err.Error(), "abgeschlossen") {
		t.Errorf("Zähleintrag nach dem Abschluss: %v", err)
	}
}
