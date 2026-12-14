//go:build integration

// Befunde der Schlussprüfung zum Inventur-Nachweis (Festschreibung, Wettläufe, Storno).
package inventory

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/pkg/testdb"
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

// Ein Verbrauch während einer laufenden Buchung hält deren neuen Bestand fest, nicht den alten
// (sonst zeigte der Bestand zum Stichtag den Stand vor der Buchung).
func TestConsumeSeesRunningBooking(t *testing.T) {
	e := newLockEnv(t)
	e.put(t, e.part, e.n1, 10)
	task := e.task(t)
	res := e.reserve(t, task, e.n1, 2) // Bestand 8
	tx, err := e.pool.Begin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background()) //nolint:errcheck
	err = e.afterCommit(t, func(ctx context.Context) func() error {
		out := &BookMovementInput{PartID: e.part, Type: MovementOut, Qty: 3, StorageNodeID: e.n1, Reference: "Sperrtest"}
		if _, err := e.svc.BookInTx(ctx, tx, out, e.uid); err != nil {
			t.Fatal(err)
		}
		return func() error { return tx.Commit(ctx) }
	}, func(ctx context.Context) error { return e.svc.ConsumeReservation(ctx, "task", task, res) })
	if err != nil {
		t.Fatal(err)
	}
	if _, _, before, after, _, _ := e.movementOf(t, "consume"); before != 5 || after != 5 {
		t.Errorf("Verbrauch mit Bestand %v/%v, erwartet 5/5", before, after)
	}
}

// Kommt während des Wartens eine Teil-Rückgabe dazwischen, zählt nur der Rest als verbraucht.
func TestConsumeAfterConcurrentReturn(t *testing.T) {
	e := newLockEnv(t)
	e.put(t, e.part, e.n1, 10)
	task := e.task(t)
	res := e.reserve(t, task, e.n1, 5)
	tx, err := e.pool.Begin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background()) //nolint:errcheck
	err = e.afterCommit(t, func(ctx context.Context) func() error {
		if _, err := tx.Exec(ctx, `UPDATE task_pending_parts SET qty = 3 WHERE id = $1::uuid`, res); err != nil {
			t.Fatal(err)
		}
		return func() error { return tx.Commit(ctx) }
	}, func(ctx context.Context) error { return e.svc.ConsumeReservation(ctx, "task", task, res) })
	if err != nil {
		t.Fatal(err)
	}
	if _, qty, _, _, _, _ := e.movementOf(t, "consume"); qty != 3 {
		t.Errorf("verbraucht %v, erwartet 3", qty)
	}
}

// Umbuchung mit zwei gleichen Mengen desselben Teils von einem Ort in zwei Ziele: Das Storno der
// Abgangszeile nimmt die Menge aus genau deren Ziel zurück.
func TestTransferStornoPairsSamePosition(t *testing.T) {
	for _, storno := range []int{0, 1} {
		e := newLockEnv(t)
		ctx := context.Background()
		e.put(t, e.part, e.n1, 10)
		targets := []string{e.n2, e.parent}
		_, moves, err := e.svc.Transfer(ctx, []TransferItem{
			{PartID: e.part, FromNodeID: e.n1, ToNodeID: targets[0], Qty: 2},
			{PartID: e.part, FromNodeID: e.n1, ToNodeID: targets[1], Qty: 2},
		}, e.uid, TransferOpts{Reference: "Zwei Ziele"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc.Storno(ctx, moves[2*storno].ID, "falsche Position", e.uid, StornoOpts{}); err != nil {
			t.Fatal(err)
		}
		e.wantStock(t, "Ziel der stornierten Position", e.part, targets[storno], 0)
		e.wantStock(t, "Ziel der anderen Position", e.part, targets[1-storno], 2)
		e.wantStock(t, "Quelle", e.part, e.n1, 8)
	}
}

// Umbuchungen von vor dem Update tragen keine Positionsnummer: Ist die Gegenseite nicht
// eindeutig, wird nicht geraten.
func TestTransferStornoAmbiguousLegacy(t *testing.T) {
	e := newLockEnv(t)
	ctx := context.Background()
	e.put(t, e.part, e.n1, 10)
	_, moves, err := e.svc.Transfer(ctx, []TransferItem{
		{PartID: e.part, FromNodeID: e.n1, ToNodeID: e.n2, Qty: 2},
		{PartID: e.part, FromNodeID: e.n1, ToNodeID: e.parent, Qty: 2},
	}, e.uid, TransferOpts{Reference: "Altbestand"})
	if err != nil {
		t.Fatal(err)
	}
	if err := testdb.Replica(ctx, e.pool, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE stock_movements SET transfer_pos = NULL WHERE part_id = $1::uuid`, e.part)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	_, err = e.svc.Storno(ctx, moves[0].ID, "falsche Position", e.uid, StornoOpts{})
	if err == nil || !strings.Contains(err.Error(), "nicht eindeutig") {
		t.Fatalf("Storno einer mehrdeutigen alten Umbuchung: %v", err)
	}
	e.wantStock(t, "unverändert", e.part, e.n2, 2)
	e.wantStock(t, "unverändert", e.part, e.parent, 2)
}

// Ein Storno ist die genaue Gegenbuchung, und eine Umbuchung wird nur beidseitig storniert –
// auch wenn jemand an der Anwendung vorbei in die Datenbank schreibt.
func TestStornoMustBeInverse(t *testing.T) {
	e := newLockEnv(t)
	ctx := context.Background()
	e.put(t, e.part, e.n1, 10)
	in, _, _, _, _, _ := e.movementOf(t, "in")
	const raw = `INSERT INTO stock_movements (part_id, type, qty, qty_before, qty_after, created_by, storage_node_id, cancels_id, reason)
		VALUES ($1::uuid, 'storno', 1, $2, $3, $4::uuid, $5::uuid, $6::uuid, 'an der Anwendung vorbei')`
	for name, q := range map[string][2]int{"falsche Menge": {10, 9}, "gleiche Richtung": {10, 20}} {
		if _, err := e.pool.Exec(ctx, raw, e.part, q[0], q[1], e.uid, e.n1, in); err == nil || !strings.Contains(err.Error(), "Gegenbuchung") {
			t.Errorf("%s: %v", name, err)
		}
	}
	_, moves, err := e.svc.Transfer(ctx, []TransferItem{{PartID: e.part, FromNodeID: e.n1, ToNodeID: e.n2, Qty: 4}}, e.uid, TransferOpts{Reference: "Umbuchung"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(ctx, raw, e.part, 6, 10, e.uid, e.n1, moves[0].ID); err == nil || !strings.Contains(err.Error(), "beide Seiten") {
		t.Errorf("Storno nur der Abgangsseite: %v", err)
	}
	if _, err := e.svc.Storno(ctx, moves[0].ID, "beide Seiten", e.uid, StornoOpts{}); err != nil {
		t.Errorf("Storno der Umbuchung: %v", err)
	}
}

// Die Rechteprüfung des Inventur-Stornos läuft in der Buchungstransaktion.
func TestReverseStocktakeChecksInsideTx(t *testing.T) {
	e := newLockEnv(t)
	ctx := context.Background()
	e.put(t, e.part, e.n1, 3)
	sid := e.booked(t, 5)
	var seen []string
	_, err := e.svc.ReverseStocktake(ctx, sid, e.uid, "falsches Regal gezählt", ReverseStocktakeOpts{Check: func(nodes []string) error {
		seen = nodes
		return StocktakeDenied(403, "nicht erlaubt")
	}})
	if stocktakeStatusOf(err) != 403 || len(seen) != 1 || seen[0] != e.n1 {
		t.Fatalf("Storno trotz fehlenden Rechts: %v (Orte %v)", err, seen)
	}
	e.wantStatus(t, sid, StocktakeBooked)
}

// Ein Unterort, der beim Anlegen einer Inventur ausgeblendet war, gehört trotzdem zu ihrem
// gesperrten Bereich: Wird er wieder eingeblendet, beginnt dort keine zweite Inventur.
func TestNoOverlappingStocktakeOnRevivedSubplace(t *testing.T) {
	e := newLockEnv(t)
	ctx := context.Background()
	hide := func(active bool) {
		t.Helper()
		if _, err := e.pool.Exec(ctx, `UPDATE storage_nodes SET active = $2 WHERE id = $1::uuid`, e.n2, active); err != nil {
			t.Fatal(err)
		}
	}
	hide(false)
	sid, _ := e.stocktake(t, e.parent, e.parent)
	hide(true)
	_, _, err := e.svc.CreateStocktake(ctx, &CreateStocktakeInput{FromNodeID: e.n2, ToNodeID: e.n2}, e.uid, allowNodes)
	if err == nil || !strings.Contains(err.Error(), "laufende Inventur") {
		t.Fatalf("zweite Inventur über %s neben %s: %v", e.n2, sid, err)
	}
}

// Der Stichtagsbestand folgt der Reihenfolge, in der gebucht wurde, nicht dem Beginn der
// Transaktion: Die früher begonnene Buchung schreibt hier als zweite fest.
func TestStockAtCountsEarlierStartedLaterBooking(t *testing.T) {
	e := newLockEnv(t)
	e.put(t, e.part, e.n1, 10)
	ctx := context.Background()
	begin := func() pgx.Tx {
		t.Helper()
		tx, err := e.pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = tx.Rollback(context.Background()) })
		return tx
	}
	book := func(tx pgx.Tx, qty float64) {
		t.Helper()
		m := &StockMovement{PartID: e.part, StorageNodeID: e.n1, Type: MovementIn, Qty: qty, CreatedBy: e.uid}
		if err := bookTx(ctx, tx, m); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
	}
	early := begin() // ihr now() liegt vor dem der zweiten
	time.Sleep(20 * time.Millisecond)
	book(begin(), 5) // später begonnen, zuerst gebucht: 10 -> 15
	book(early, 2)   // 15 -> 17

	var got float64
	if err := e.pool.QueryRow(ctx, `SELECT qty::float8 FROM pdh_stock_at(clock_timestamp(), ARRAY[$1::uuid]) WHERE part_id = $2::uuid`,
		e.n1, e.part).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got != 17 {
		t.Errorf("Stichtagsbestand = %v, gebucht sind 17", got)
	}
}
