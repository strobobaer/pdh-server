//go:build integration

// Inventursperre (0.82.97): Buchungen nehmen die Sperre „inventory_stocktake“ geteilt in ihrer
// Transaktion, der Inventurstart exklusiv. Ein Inventurstart wartet auf eine laufende Buchung,
// eine Buchung wartet auf einen laufenden Inventurstart und wird danach abgelehnt.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration ./internal/modules/inventory/
package inventory

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"pdh/pkg/database"
)

type lockEnv struct {
	pool              *pgxpool.Pool
	svc               *Service
	uid, part, parent string
	n1, n2            string
}

func newLockEnv(t *testing.T) *lockEnv {
	t.Helper()
	dsn := os.Getenv("PDH_TEST_DSN")
	if dsn == "" {
		t.Skip("PDH_TEST_DSN nicht gesetzt")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if err := database.RunMigrations(ctx, pool, "../../../migrations"); err != nil {
		t.Fatal(err)
	}
	sfx := strings.ReplaceAll(time.Now().Format("150405.000000"), ".", "")
	e := &lockEnv{pool: pool, svc: NewService(NewRepository(pool))}
	id := func(q string, args ...any) string {
		t.Helper()
		var s string
		if err := pool.QueryRow(ctx, q, args...).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	e.uid = id(`INSERT INTO users (username, email, password_hash, first_name, last_name, role, department, phone)
		VALUES ($1::text, $1::text || '@x', 'x', 'Inge', 'Inventur', 'admin', '', '') RETURNING id::text`, "invlock"+sfx)
	e.part = id(`INSERT INTO spare_parts (part_number, name, unit, created_by) VALUES ('INVL-'||$1::text, 'Sperrtest', 'Stk', $2::uuid) RETURNING id::text`, sfx, e.uid)
	e.parent = id(`INSERT INTO storage_nodes (name, type, created_by) VALUES ('INVL Lager '||$1::text, 'lagerort', $2::uuid) RETURNING id::text`, sfx, e.uid)
	e.n1 = id(`INSERT INTO storage_nodes (name, type, parent_id, created_by) VALUES ('INVL Regal 1 '||$1::text, 'regal', $2::uuid, $3::uuid) RETURNING id::text`, sfx, e.parent, e.uid)
	e.n2 = id(`INSERT INTO storage_nodes (name, type, parent_id, created_by) VALUES ('INVL Regal 2 '||$1::text, 'regal', $2::uuid, $3::uuid) RETURNING id::text`, sfx, e.parent, e.uid)
	t.Cleanup(func() {
		bg := context.Background()
		nodes := []string{e.n1, e.n2, e.parent}
		_, _ = pool.Exec(bg, `DELETE FROM inventory_sessions WHERE id IN (SELECT session_id FROM inventory_session_items WHERE storage_node_id = ANY($1::uuid[]))`, nodes)
		_, _ = pool.Exec(bg, `DELETE FROM stock_movements WHERE part_id = $1::uuid`, e.part)
		_, _ = pool.Exec(bg, `DELETE FROM spare_part_stock WHERE part_id = $1::uuid`, e.part)
		_, _ = pool.Exec(bg, `DELETE FROM spare_parts WHERE id = $1::uuid`, e.part)
		_, _ = pool.Exec(bg, `DELETE FROM storage_nodes WHERE id = ANY($1::uuid[])`, nodes)
		_, _ = pool.Exec(bg, `DELETE FROM users WHERE id = $1::uuid`, e.uid)
	})
	return e
}

func (e *lockEnv) in(node string) *BookMovementInput {
	return &BookMovementInput{PartID: e.part, Type: MovementIn, Qty: 1, StorageNodeID: node, Reference: "Sperrtest"}
}

// Inventurstart wartet, solange eine Buchung (BookInTx in fremder Transaktion) offen ist;
// danach startet er, und jede weitere Buchung an dem Lagerort wird abgelehnt.
func TestStocktakeWaitsForRunningBooking(t *testing.T) {
	e := newLockEnv(t)
	ctx := context.Background()
	tx, err := e.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := e.svc.BookInTx(ctx, tx, e.in(e.n1), e.uid); err != nil {
		t.Fatalf("BookInTx: %v", err)
	}
	// Inventurstart in einer zweiten Verbindung: muss auf die geteilte Sperre warten
	short, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	_, _, err = e.svc.CreateStocktake(short, &CreateStocktakeInput{FromNodeID: e.n1, ToNodeID: e.n1}, e.uid, allowNodes)
	cancel()
	if err == nil {
		t.Fatal("Inventurstart lief während einer offenen Buchung durch")
	}
	var open int
	_ = e.pool.QueryRow(ctx, `SELECT COUNT(*) FROM inventory_session_items WHERE storage_node_id = $1::uuid`, e.n1).Scan(&open)
	if open != 0 {
		t.Fatalf("Inventur trotz Wartens angelegt: %d Positionen", open)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	// nach dem Commit der Buchung: Inventurstart geht, die Buchung ist im Soll
	_, items, err := e.svc.CreateStocktake(ctx, &CreateStocktakeInput{FromNodeID: e.n1, ToNodeID: e.n1}, e.uid, allowNodes)
	if err != nil {
		t.Fatalf("Inventurstart nach der Buchung: %v", err)
	}
	if len(items) != 1 || items[0].ExpectedQty != 1 {
		t.Errorf("Soll der Inventur: %+v", items)
	}
	// jetzt gesperrt – auf allen Wegen
	if _, err := e.svc.Book(ctx, e.in(e.n1), e.uid); err == nil || !strings.Contains(err.Error(), "Inventur") {
		t.Errorf("Book nach Inventurstart: %v", err)
	}
	if _, err := e.svc.BookBatch(ctx, []BatchItem{{Move: e.in(e.n2)}, {Move: e.in(e.n1)}}, e.uid); err == nil || !strings.Contains(err.Error(), "Inventur") {
		t.Errorf("BookBatch nach Inventurstart: %v", err)
	}
	tx2, err := e.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx2.Rollback(ctx)
	if _, err := e.svc.BookInTx(ctx, tx2, e.in(e.n1), e.uid); err == nil || !strings.Contains(err.Error(), "Inventur") {
		t.Errorf("BookInTx nach Inventurstart: %v", err)
	}
	if q := e.stock(e.n1); q != 1 {
		t.Errorf("Bestand nach abgelehnten Buchungen: %v", q)
	}
}

// Eine Buchung wartet, solange ein Inventurstart die Sperre exklusiv hält (Book, BookBatch)
// und läuft nach dessen Ende durch.
func TestBookingWaitsForStocktakeStart(t *testing.T) {
	e := newLockEnv(t)
	ctx := context.Background()
	tx, err := e.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, stocktakeLockName); err != nil {
		t.Fatal(err)
	}
	try := func(name string, f func(context.Context) error) {
		t.Helper()
		short, cancel := context.WithTimeout(ctx, 800*time.Millisecond)
		defer cancel()
		if err := f(short); err == nil {
			t.Errorf("%s lief während eines Inventurstarts durch", name)
		} else if !errors.Is(err, context.DeadlineExceeded) && !strings.Contains(err.Error(), "cancel") && !strings.Contains(err.Error(), "deadline") {
			t.Errorf("%s: unerwarteter Fehler %v", name, err)
		}
	}
	try("Book", func(c context.Context) error { _, err := e.svc.Book(c, e.in(e.n2), e.uid); return err })
	try("BookBatch", func(c context.Context) error {
		_, err := e.svc.BookBatch(c, []BatchItem{{Move: e.in(e.n2)}}, e.uid)
		return err
	})
	if q := e.stock(e.n2); q != 0 {
		t.Errorf("gebucht trotz Inventurstart: %v", q)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Book(ctx, e.in(e.n2), e.uid); err != nil {
		t.Errorf("Book nach dem Inventurstart: %v", err)
	}
	if _, err := e.svc.BookBatch(ctx, []BatchItem{{Move: e.in(e.n2)}}, e.uid); err != nil {
		t.Errorf("BookBatch nach dem Inventurstart: %v", err)
	}
	if q := e.stock(e.n2); q != 2 {
		t.Errorf("Bestand: %v, erwartet 2", q)
	}
}

// Kennungen in Großbuchstaben oder mit Leerzeichen buchen auf dieselben Zeilen (Sperrreihenfolge).
func TestBookBatchNormalizesIDs(t *testing.T) {
	e := newLockEnv(t)
	ctx := context.Background()
	in := &BookMovementInput{PartID: " " + strings.ToUpper(e.part) + " ", Type: MovementIn, Qty: 2, StorageNodeID: strings.ToUpper(e.n1)}
	res, err := e.svc.BookBatch(ctx, []BatchItem{{Move: in}, {Move: e.in(e.n1)}}, e.uid)
	if err != nil {
		t.Fatalf("BookBatch: %v", err)
	}
	if res[0].Move.PartID != e.part || res[0].Move.StorageNodeID != e.n1 {
		t.Errorf("nicht vereinheitlicht: %q %q", res[0].Move.PartID, res[0].Move.StorageNodeID)
	}
	if q := e.stock(e.n1); q != 3 {
		t.Errorf("Bestand: %v, erwartet 3", q)
	}
}

func (e *lockEnv) stock(node string) float64 {
	var q float64
	_ = e.pool.QueryRow(context.Background(), `SELECT COALESCE((SELECT qty::float8 FROM spare_part_stock WHERE part_id = $1::uuid AND storage_node_id = $2::uuid), 0)`, e.part, node).Scan(&q)
	return q
}
