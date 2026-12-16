//go:build integration

// Rückbuchen einer Reservierung und laufende Inventur (0.82.103, Migration 250): Eine Inventur
// setzt beim Buchen die Menge absolut – eine Rückbuchung dazwischen ginge still verloren.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run Reservation ./internal/modules/inventory/
package inventory

import (
	"context"
	"pdh/pkg/database"
	"pdh/pkg/testdb"
	"strings"
	"testing"
	"time"
)

// task: offene Aufgabe.
func (e *lockEnv) task(t *testing.T) string {
	t.Helper()
	var id string
	if err := e.pool.QueryRow(context.Background(), `INSERT INTO tasks (title, description, priority, status, created_by)
		VALUES ('Rückbuchung', 'x', 'medium', 'open', $1::uuid) RETURNING id::text`, e.uid).Scan(&id); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `UPDATE task_pending_parts SET reserved = false WHERE task_id = $1::uuid`, id)
		_ = testdb.PurgeStock(bg, e.pool, testdb.Scope{Tasks: []string{id}})
		_, _ = e.pool.Exec(bg, `DELETE FROM tasks WHERE id = $1::uuid`, id)
	})
	return id
}

func (e *lockEnv) reserve(t *testing.T, task, node string, qty float64) string {
	t.Helper()
	id, err := e.svc.Reserve(context.Background(), "task", task, e.part, node, qty, e.uid)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// Auf jedem Weg abgelehnt, solange die Inventur läuft; danach gebucht. Der Bestand stimmt am Ende.
func TestReservationReturnDuringStocktake(t *testing.T) {
	e := newLockEnv(t)
	ctx := context.Background()
	e.put(t, e.part, e.n1, 9)
	e.put(t, e.part, e.n2, 5)
	t1, t2, t3 := e.task(t), e.task(t), e.task(t)
	r1, _ := e.reserve(t, t1, e.n1, 2), e.reserve(t, t2, e.n1, 1)
	e.reserve(t, t3, e.n1, 1)
	r4 := e.reserve(t, t3, e.n2, 1)          // an einem Ort ohne Inventur
	sid, items := e.stocktake(t, e.n1, e.n1) // Soll 5
	if it := itemOf(t, items, e.part, e.n1); it.ExpectedQty != 5 {
		t.Fatalf("Soll %v, erwartet 5", it.ExpectedQty)
	}
	refused := func(name string, err error) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), "Am Lagerort „INVL Regal 1") || !strings.Contains(err.Error(), "läuft die Inventur INV-") || !strings.Contains(err.Error(), "– die Rückbuchung geht erst danach.") {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, qty := range map[string]float64{"alles zurück": 0, "ein Teil zurück": 1} {
		_, err := e.svc.ReturnReservation(ctx, "task", t1, r1, qty, e.uid)
		refused(name, err)
		if err != nil && strings.Contains(err.Error(), "SQLSTATE") {
			t.Errorf("%s: Datenbanktext statt Meldung: %v", name, err)
		}
	}
	_, err := e.pool.Exec(ctx, `DELETE FROM task_pending_parts WHERE task_id = $1::uuid`, t2) // Vorgänge mit Buchungen löscht niemand mehr, ihre Reservierungen gehen beim Verwerfen zurück
	refused("Reservierung entfernen", database.Refused(err))
	_, err = e.pool.Exec(ctx, `UPDATE tasks SET status = 'closed' WHERE id = $1::uuid`, t2)
	refused("Aufgabe verwerfen", database.Refused(err))
	e.wantStock(t, "während der Inventur", e.part, e.n1, 5)
	if _, err := e.svc.ReturnReservation(ctx, "task", t3, r4, 0, e.uid); err != nil {
		t.Errorf("anderer Lagerort: %v", err)
	}
	e.wantStock(t, "anderer Lagerort", e.part, e.n2, 5)
	// Der normale Abschluss ändert keinen Bestand und geht weiter.
	if err := e.svc.ConsumeReservations(ctx, "task", t3); err != nil {
		t.Errorf("Verbrauch während der Inventur: %v", err)
	}
	e.wantStock(t, "nach dem Verbrauch", e.part, e.n1, 5)
	if err := e.count(sid, CountItemInput{ItemID: items[0].ID, CountedQty: fp(4)}); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.BookStocktakeChecked(ctx, sid, e.uid, allowAll, noConfirm); err != nil {
		t.Fatal(err)
	}
	e.wantStock(t, "nach der Inventur", e.part, e.n1, 4)
	if back, err := e.svc.ReturnReservation(ctx, "task", t1, r1, 0, e.uid); err != nil || back != 2 {
		t.Errorf("Rückbuchung nach der Inventur: %v, %v", back, err)
	}
	e.wantStock(t, "nach der Rückbuchung", e.part, e.n1, 6)
	if _, err := e.pool.Exec(ctx, `DELETE FROM task_pending_parts WHERE task_id = $1::uuid`, t2); err != nil {
		t.Errorf("Reservierung nach der Inventur entfernen: %v", err)
	}
	e.wantStock(t, "nach dem Entfernen der Reservierung", e.part, e.n1, 7)
	if n := e.num(t, `SELECT stock_qty::float8 FROM spare_parts WHERE id = $1::uuid`, e.part); n != 12 {
		t.Errorf("Gesamtbestand %v, erwartet 12", n)
	}
}

// Sperrreihenfolge der Rückbuchung wie bei jeder Buchung: Inventursperre, Teil, Lagerplatz.
func TestReservationReturnLockOrder(t *testing.T) {
	e := newLockEnv(t)
	ctx := context.Background()
	e.put(t, e.part, e.n1, 5)
	task := e.task(t)
	rid := e.reserve(t, task, e.n1, 2)
	res := make(chan error, 1)
	back := func() { _, err := e.svc.ReturnReservation(ctx, "task", task, rid, 1, e.uid); res <- err }
	done := func(name string) {
		t.Helper()
		select {
		case err := <-res:
			if err != nil {
				t.Errorf("%s: %v", name, err)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("%s: Rückbuchung hängt", name)
		}
	}
	// wartet auf das Teil, ohne den Lagerplatz schon zu halten
	tx, err := e.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if err := lockPart(ctx, tx, e.part); err != nil {
		t.Fatal(err)
	}
	go back()
	e.blockedBy(t, tx)
	if _, err := tx.Exec(ctx, `SELECT 1 FROM spare_part_stock WHERE part_id = $1::uuid FOR UPDATE NOWAIT`, e.part); err != nil {
		t.Errorf("die wartende Rückbuchung hält den Lagerplatz: %v", err)
	}
	_ = tx.Rollback(ctx)
	done("Teil gesperrt")
	// wartet auf einen laufenden Inventurstart
	tx2, err := e.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx2.Rollback(ctx)
	if _, err := tx2.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, stocktakeLockName); err != nil {
		t.Fatal(err)
	}
	go back()
	e.blockedBy(t, tx2)
	_ = tx2.Rollback(ctx)
	done("Inventurstart")
	e.wantStock(t, "am Ende", e.part, e.n1, 5)
}
