//go:build integration

// Kern Lager der Inventur Paket A (Migration 282): Preis an der Buchung, Folgebuchung „consume“
// statt Änderung der Reservierung, Storno, Bereichssperre.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run CoreLager ./internal/modules/inventory/
package inventory

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// movementOf: letzte Bewegung der Art typ für das Teil.
func (e *lockEnv) movementOf(t *testing.T, typ string) (id string, qty, before, after float64, price *float64, source string) {
	t.Helper()
	err := e.pool.QueryRow(context.Background(), `SELECT id::text, qty::float8, qty_before::float8, qty_after::float8, unit_price::float8, COALESCE(price_source,'')
		FROM stock_movements WHERE part_id = $1::uuid AND type::text = $2 ORDER BY created_at DESC, id DESC LIMIT 1`, e.part, typ).
		Scan(&id, &qty, &before, &after, &price, &source)
	if err != nil {
		t.Fatalf("keine Bewegung der Art %s: %v", typ, err)
	}
	return
}

// Der Stückpreis steht an der Bewegung: Stammpreis (master), ohne Preis „none“.
func TestCoreLagerPriceOnMovement(t *testing.T) {
	e := newLockEnv(t)
	ctx := context.Background()
	if _, err := e.svc.Book(ctx, e.in(e.n1), e.uid); err != nil {
		t.Fatal(err)
	}
	if _, _, _, _, p, src := e.movementOf(t, "in"); p != nil || src != "none" {
		t.Errorf("ohne Preis: %v %q, erwartet nil none", p, src)
	}
	if _, err := e.pool.Exec(ctx, `UPDATE spare_parts SET price = 4.5 WHERE id = $1::uuid`, e.part); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Book(ctx, e.in(e.n1), e.uid); err != nil {
		t.Fatal(err)
	}
	if _, _, _, _, p, src := e.movementOf(t, "in"); p == nil || *p != 4.5 || src != "master" {
		t.Errorf("mit Stammpreis: %v %q, erwartet 4.5 master", p, src)
	}
}

// Eine Korrektur braucht einen Grund; Inventur-Art lässt sich nicht von Hand buchen.
func TestCoreLagerReasonAndInventoryRefused(t *testing.T) {
	e := newLockEnv(t)
	ctx := context.Background()
	in := e.in(e.n1)
	in.Type, in.Qty = MovementCorrect, 3
	if _, err := e.svc.Book(ctx, in, e.uid); err == nil || !errors.Is(err, ErrReasonRequired) {
		t.Errorf("Korrektur ohne Grund: %v", err)
	}
	in.Reason = "Zählfehler"
	if _, err := e.svc.Book(ctx, in, e.uid); err != nil {
		t.Fatal(err)
	}
	if n := e.num(t, `SELECT count(*)::float8 FROM stock_movements WHERE part_id = $1::uuid AND type::text = 'correction' AND reason = 'Zählfehler'`, e.part); n != 1 {
		t.Errorf("Grund an der Bewegung: %v Zeilen", n)
	}
	in.Type = MovementInventory
	if _, err := e.svc.Book(ctx, in, e.uid); err == nil || !errors.Is(err, ErrInventoryViaList) {
		t.Errorf("Inventurbuchung von Hand: %v", err)
	}
}

// Der Verbrauch einer Reservierung ist eine Folgebuchung: die Reservierung bleibt stehen, der
// Bestand ändert sich nicht – auch während einer Inventur am Ort und bei gesperrtem Teil (FE-18).
func TestCoreLagerConsumeFollowUp(t *testing.T) {
	e := newLockEnv(t)
	ctx := context.Background()
	e.put(t, e.part, e.n1, 9)
	task := e.task(t)
	e.reserve(t, task, e.n1, 3)
	e.wantStock(t, "nach der Reservierung", e.part, e.n1, 6)

	_, _ = e.stocktake(t, e.n1, e.n1) // Inventur am Ort läuft
	if _, err := e.pool.Exec(ctx, `UPDATE spare_parts SET locked_at = NOW() WHERE id = $1::uuid`, e.part); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.ConsumeReservations(ctx, "task", task); err != nil {
		t.Fatalf("Verbrauch bei laufender Inventur und gesperrtem Teil: %v", err)
	}
	_, qty, before, after, _, _ := e.movementOf(t, "consume")
	if qty != 3 || before != after {
		t.Errorf("Verbrauch: Menge %v, Bestand %v → %v; erwartet 3 und gleicher Bestand", qty, before, after)
	}
	if n := e.num(t, `SELECT count(*)::float8 FROM stock_movements WHERE part_id = $1::uuid AND type::text = 'out'`, e.part); n != 0 {
		t.Errorf("die Reservierung wurde zu „out“ geändert (%v Zeilen)", n)
	}
	if n := e.num(t, `SELECT count(*)::float8 FROM stock_movements WHERE part_id = $1::uuid AND type::text = 'reserve'`, e.part); n != 1 {
		t.Errorf("die Reservierung fehlt: %v Zeilen", n)
	}
	e.wantStock(t, "nach dem Verbrauch", e.part, e.n1, 6)
	if n := e.num(t, `SELECT count(*)::float8 FROM task_pending_parts WHERE task_id = $1::uuid`, task); n != 0 {
		t.Errorf("die offene Reservierung blieb: %v Zeilen", n)
	}
}

// Storno am Vorgang: Gegenbuchung mit Grund, erbt den Vorgang, Bestand zurück, nur einmal.
func TestCoreLagerStorno(t *testing.T) {
	e := newLockEnv(t)
	ctx := context.Background()
	e.put(t, e.part, e.n1, 10)
	task := e.task(t)
	out := e.in(e.n1)
	out.Type, out.Qty, out.TaskID = MovementOut, 4, task
	m, err := e.svc.Book(ctx, out, e.uid)
	if err != nil {
		t.Fatal(err)
	}
	e.wantStock(t, "nach der Entnahme", e.part, e.n1, 6)

	if _, err := e.svc.Storno(ctx, m.ID, "  ", e.uid, StornoOpts{}); !errors.Is(err, ErrStornoReason) {
		t.Errorf("Storno ohne Grund: %v", err)
	}
	moves, err := e.svc.Storno(ctx, m.ID, "Falsches Teil", e.uid, StornoOpts{})
	if err != nil || len(moves) != 1 {
		t.Fatalf("Storno: %v %v", moves, err)
	}
	e.wantStock(t, "nach dem Storno", e.part, e.n1, 10)
	var cancels, taskID, reason string
	var qty float64
	if err := e.pool.QueryRow(ctx, `SELECT cancels_id::text, task_id::text, reason, qty::float8 FROM stock_movements WHERE id = $1::uuid`, moves[0].ID).
		Scan(&cancels, &taskID, &reason, &qty); err != nil {
		t.Fatal(err)
	}
	if cancels != m.ID || taskID != task || reason != "Falsches Teil" || qty != 4 {
		t.Errorf("Storno-Zeile: cancels=%s task=%s reason=%q qty=%v", cancels, taskID, reason, qty)
	}
	// der Verbrauch am Vorgang sinkt auf 0 (Wirkung out + storno)
	if n := e.num(t, `SELECT COALESCE(SUM(`+"CASE WHEN type::text = 'consume' THEN qty ELSE qty_before - qty_after END"+`), 0)::float8 FROM stock_movements
		WHERE task_id = $1::uuid AND type::text IN ('out','in','storno','consume')`, task); n != 0 {
		t.Errorf("Verbrauch am Vorgang nach dem Storno: %v, erwartet 0", n)
	}
	if _, err := e.svc.Storno(ctx, m.ID, "nochmal", e.uid, StornoOpts{}); !errors.Is(err, ErrAlreadyStorniert) {
		t.Errorf("zweites Storno: %v", err)
	}
	if _, err := e.svc.Storno(ctx, moves[0].ID, "Storno vom Storno", e.uid, StornoOpts{}); !errors.Is(err, ErrNotStornable) {
		t.Errorf("Storno eines Stornos: %v", err)
	}
}

// Ein Storno, das den Bestand negativ machte, braucht die Bestätigung; Reservierungen sind nicht stornierbar.
func TestCoreLagerStornoNegativeAndKinds(t *testing.T) {
	e := newLockEnv(t)
	ctx := context.Background()
	in := e.in(e.n1)
	in.Qty = 5
	m, err := e.svc.Book(ctx, in, e.uid)
	if err != nil {
		t.Fatal(err)
	}
	out := e.in(e.n1)
	out.Type, out.Qty = MovementOut, 4
	if _, err := e.svc.Book(ctx, out, e.uid); err != nil {
		t.Fatal(err)
	}
	var neg *NegativeStockError
	if _, err := e.svc.Storno(ctx, m.ID, "Falsch gebucht", e.uid, StornoOpts{}); !errors.As(err, &neg) || neg.Have != 1 || neg.Would != -4 {
		t.Fatalf("ohne Bestätigung: %v", err)
	}
	e.wantStock(t, "nach der Ablehnung", e.part, e.n1, 1)
	if _, err := e.svc.Storno(ctx, m.ID, "Falsch gebucht", e.uid, StornoOpts{AllowNegative: true}); err != nil {
		t.Fatal(err)
	}
	e.wantStock(t, "nach bestätigtem Storno", e.part, e.n1, -4)

	task := e.task(t)
	e.put(t, e.part, e.n2, 2)
	e.reserve(t, task, e.n2, 1)
	id, _, _, _, _, _ := e.movementOf(t, "reserve")
	if _, err := e.svc.Storno(ctx, id, "Reservierung", e.uid, StornoOpts{}); !errors.Is(err, ErrNotStornable) {
		t.Errorf("Storno einer Reservierung: %v", err)
	}
}

// Eine Umlagerung wird auf beiden Seiten storniert; ein Check kann das Storno ablehnen.
func TestCoreLagerStornoTransfer(t *testing.T) {
	e := newLockEnv(t)
	ctx := context.Background()
	e.put(t, e.part, e.n1, 5)
	_, moves, err := e.svc.Transfer(ctx, []TransferItem{{PartID: e.part, FromNodeID: e.n1, ToNodeID: e.n2, Qty: 2}}, e.uid, TransferOpts{Reference: "Umlagern"})
	if err != nil || len(moves) != 2 {
		t.Fatalf("Umbuchen: %v %v", moves, err)
	}
	e.wantStock(t, "Quelle", e.part, e.n1, 3)
	e.wantStock(t, "Ziel", e.part, e.n2, 2)
	refuse := errors.New("keine Berechtigung")
	if _, err := e.svc.Storno(ctx, moves[1].ID, "Falscher Ort", e.uid, StornoOpts{Check: func([]*StockMovement) error { return refuse }}); !errors.Is(err, refuse) {
		t.Errorf("Check: %v", err)
	}
	st, err := e.svc.Storno(ctx, moves[1].ID, "Falscher Ort", e.uid, StornoOpts{})
	if err != nil || len(st) != 2 {
		t.Fatalf("Storno der Umlagerung: %v %v", st, err)
	}
	e.wantStock(t, "Quelle nach Storno", e.part, e.n1, 5)
	e.wantStock(t, "Ziel nach Storno", e.part, e.n2, 0)
}

// Bereichssperre: im Bereich einer offenen Inventur lässt sich nichts anlegen, verschieben oder
// kopieren, und Buchen nennt die Inventur mit Nummer.
func TestCoreLagerAreaLock(t *testing.T) {
	e := newLockEnv(t)
	ctx := context.Background()
	e.put(t, e.part, e.n1, 3)
	_, _ = e.stocktake(t, e.parent, e.parent) // der ganze Lagerort samt Regalen
	wantLock := func(name string, err error) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), "läuft die Inventur INV-") || !strings.Contains(err.Error(), "bitte erst buchen oder abbrechen") {
			t.Errorf("%s: %v", name, err)
		}
	}
	_, err := e.pool.Exec(ctx, `INSERT INTO storage_nodes (name, type, parent_id, created_by) VALUES ('INVL neu', 'fach', $1::uuid, $2::uuid)`, e.n1, e.uid)
	wantLock("Unterort anlegen", err)
	_, err = e.pool.Exec(ctx, `UPDATE storage_nodes SET parent_id = $1::uuid WHERE id = $2::uuid`, e.n2, e.n1)
	wantLock("Ort verschieben", err)
	_, err = e.svc.Book(ctx, e.in(e.n2), e.uid)
	wantLock("Buchen", err)
	var busy *AreaLockedError
	if _, err = e.svc.Book(ctx, e.in(e.n1), e.uid); !errors.As(err, &busy) {
		t.Errorf("Buchen: kein *AreaLockedError: %v", err)
	}
}

// Ausgaben der Betriebsmittelausgabe führen eine offene Menge und Kosten je Person: kein Storno.
func TestCoreLagerStornoBMRefused(t *testing.T) {
	e := newLockEnv(t)
	ctx := context.Background()
	e.put(t, e.part, e.n1, 5)
	out := e.in(e.n1)
	out.Type, out.Qty = MovementOut, 2
	m, err := e.svc.Book(ctx, out, e.uid)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(ctx, `INSERT INTO bm_issues (movement_id, kind, part_id, storage_node_id, person_id, qty, unit_price, cost, created_by)
		VALUES ($1::uuid, 'issue', $2::uuid, $3::uuid, $4::uuid, 2, 0, 0, $4::uuid)`, m.ID, e.part, e.n1, e.uid); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Storno(ctx, m.ID, "Falsche Person", e.uid, StornoOpts{}); !errors.Is(err, ErrStornoBM) {
		t.Errorf("Storno einer Ausgabe: %v", err)
	}
	e.wantStock(t, "nach der Ablehnung", e.part, e.n1, 3)
}
