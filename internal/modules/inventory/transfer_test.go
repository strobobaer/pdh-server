//go:build integration

// Umbuchen (0.82.103): Abgang an der Quelle und Zugang am Ziel in einer Transaktion, ganz oder
// gar nicht, keine Verklemmung bei Umbuchungen in Gegenrichtung, keine einseitige Umlagerung
// über die übrigen Buchungswege.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run Transfer ./internal/modules/inventory/
package inventory

import (
	"context"
	"errors"
	"pdh/pkg/testdb"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"pdh/internal/core/stockscope"
)

// addPart: weiteres Testteil (wird mit Bestand und Bewegungen wieder entfernt).
func (e *lockEnv) addPart(t *testing.T, number string) (id, partNumber string) {
	t.Helper()
	ctx := context.Background()
	partNumber = number + "-" + strings.ReplaceAll(time.Now().Format("150405.000000"), ".", "")
	if err := e.pool.QueryRow(ctx, `INSERT INTO spare_parts (part_number, name, unit, created_by)
		VALUES ($1, 'Umbuchtest', 'Stk', $2::uuid) RETURNING id::text`, partNumber, e.uid).Scan(&id); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		bg := context.Background()
		_ = testdb.PurgeStock(bg, e.pool, testdb.Scope{Parts: []string{id}})
		_, _ = e.pool.Exec(bg, `DELETE FROM spare_part_stock WHERE part_id = $1::uuid`, id)
		_, _ = e.pool.Exec(bg, `DELETE FROM spare_parts WHERE id = $1::uuid`, id)
	})
	return id, partNumber
}

func (e *lockEnv) put(t *testing.T, part, node string, qty float64) {
	t.Helper()
	if _, err := e.svc.Book(context.Background(), &BookMovementInput{PartID: part, Type: MovementIn, Qty: qty, StorageNodeID: node, Reference: "Start"}, e.uid); err != nil {
		t.Fatal(err)
	}
}

func (e *lockEnv) num(t *testing.T, q string, args ...any) float64 {
	t.Helper()
	var v float64
	if err := e.pool.QueryRow(context.Background(), q, args...).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

func (e *lockEnv) wantStock(t *testing.T, name, part, node string, want float64) {
	t.Helper()
	if q := e.num(t, `SELECT COALESCE((SELECT qty::float8 FROM spare_part_stock WHERE part_id = $1::uuid AND storage_node_id = $2::uuid), 0)`, part, node); q != want {
		t.Errorf("%s: Bestand %v, erwartet %v", name, q, want)
	}
}

func (e *lockEnv) moveCount(t *testing.T, part string) int {
	t.Helper()
	return int(e.num(t, `SELECT COUNT(*)::float8 FROM stock_movements WHERE part_id = $1::uuid`, part))
}

func TestTransferBooksBothSides(t *testing.T) {
	e := newLockEnv(t)
	ctx := context.Background()
	e.put(t, e.part, e.n1, 5)
	// Kennungen in anderer Schreibweise: dieselben Orte und dasselbe Teil
	tid, moves, err := e.svc.Transfer(ctx, []TransferItem{{PartID: " " + strings.ToUpper(e.part), FromNodeID: strings.ToUpper(e.n1), ToNodeID: e.n2, Qty: 3}},
		e.uid, TransferOpts{Reference: "Umbuchung", Notes: "Regal voll"})
	if err != nil {
		t.Fatal(err)
	}
	e.wantStock(t, "Quelle", e.part, e.n1, 2)
	e.wantStock(t, "Ziel", e.part, e.n2, 3)
	if total := e.num(t, `SELECT stock_qty::float8 FROM spare_parts WHERE id = $1::uuid`, e.part); total != 5 {
		t.Errorf("Gesamtbestand %v, erwartet 5", total)
	}
	if tid == "" || len(moves) != 2 {
		t.Fatalf("Umbuchung %q mit %d Bewegungen", tid, len(moves))
	}
	src, dst := moves[0], moves[1]
	if src.Type != MovementTransfer || src.StorageNodeID != e.n1 || src.Qty != 3 || src.QtyBefore != 5 || src.QtyAfter != 2 || src.TransferID != tid {
		t.Errorf("Quelle: %+v", src)
	}
	if dst.Type != MovementIn || dst.StorageNodeID != e.n2 || dst.Qty != 3 || dst.QtyBefore != 0 || dst.QtyAfter != 3 || dst.TransferID != tid {
		t.Errorf("Ziel: %+v", dst)
	}
	// gespeichert und wieder gelesen
	list, err := e.svc.GetMovements(ctx, stockscope.Sight{All: true}, e.part)
	if err != nil {
		t.Fatal(err)
	}
	found := map[MovementType]int{}
	for _, m := range list {
		switch {
		case m.TransferID == tid && m.Reference == "Umbuchung" && m.Notes == "Regal voll" && m.CreatedBy == e.uid:
			found[m.Type]++
		case m.TransferID != "":
			t.Errorf("Bewegung mit fremder Umbuchung: %+v", m)
		}
	}
	if len(list) != 3 || found[MovementTransfer] != 1 || found[MovementIn] != 1 {
		t.Errorf("gelesen: %d Bewegungen, davon in der Umbuchung %v", len(list), found)
	}
}

func TestTransferAllOrNothing(t *testing.T) {
	e := newLockEnv(t)
	p2, no2 := e.addPart(t, "UMB2")
	e.put(t, e.part, e.n1, 5)
	e.put(t, p2, e.n1, 1)
	_, _, err := e.svc.Transfer(context.Background(), []TransferItem{
		{PartID: e.part, FromNodeID: e.n1, ToNodeID: e.n2, Qty: 3},
		{PartID: p2, FromNodeID: e.n1, ToNodeID: e.n2, Qty: 2},
	}, e.uid, TransferOpts{})
	if err == nil || !strings.Contains(err.Error(), "Position 2") || !strings.Contains(err.Error(), no2) || !strings.Contains(err.Error(), "nicht genug Bestand") {
		t.Errorf("Meldung nennt Position und Teil nicht: %v", err)
	}
	e.wantStock(t, "Teil 1 Quelle", e.part, e.n1, 5)
	e.wantStock(t, "Teil 1 Ziel", e.part, e.n2, 0)
	e.wantStock(t, "Teil 2 Quelle", p2, e.n1, 1)
	e.wantStock(t, "Teil 2 Ziel", p2, e.n2, 0)
	if a, b := e.moveCount(t, e.part), e.moveCount(t, p2); a != 1 || b != 1 {
		t.Errorf("Bewegungen trotz Fehler: %d und %d, erwartet je nur der Anfangsbestand", a, b)
	}
}

// Dasselbe Teil in mehreren Positionen: es zählt, ob der Bestand insgesamt reicht, nicht die
// Reihenfolge – und aus einem leeren Kreis entsteht kein Material.
func TestTransferSamePartPositions(t *testing.T) {
	e := newLockEnv(t)
	ctx := context.Background()
	e.put(t, e.part, e.n1, 5)
	item := func(part, from, to string, qty float64) TransferItem {
		return TransferItem{PartID: part, FromNodeID: from, ToNodeID: to, Qty: qty}
	}
	// hin und zurück, in beiden Reihenfolgen der Eingabe
	there, back := item(e.part, e.n1, e.n2, 5), item(e.part, e.n2, e.n1, 5)
	for _, items := range [][]TransferItem{{there, back}, {back, there}} {
		if _, _, err := e.svc.Transfer(ctx, items, e.uid, TransferOpts{}); err != nil {
			t.Fatalf("hin und zurück in einer Buchung: %v", err)
		}
		e.wantStock(t, "Quelle nach hin und zurück", e.part, e.n1, 5)
		e.wantStock(t, "Ziel nach hin und zurück", e.part, e.n2, 0)
	}
	// Kette über einen leeren Ort, zweite Etappe zuerst eingegeben
	if _, _, err := e.svc.Transfer(ctx, []TransferItem{item(e.part, e.n2, e.parent, 4), item(e.part, e.n1, e.n2, 4)}, e.uid, TransferOpts{}); err != nil {
		t.Fatalf("Kette: %v", err)
	}
	e.wantStock(t, "Kette Anfang", e.part, e.n1, 1)
	e.wantStock(t, "Kette Mitte", e.part, e.n2, 0)
	e.wantStock(t, "Kette Ende", e.part, e.parent, 4)
	// zusammen mehr als da ist: die Position nennen, ab der es nicht reicht
	before := e.moveCount(t, e.part)
	_, _, err := e.svc.Transfer(ctx, []TransferItem{item(e.part, e.parent, e.n1, 3), item(e.part, e.parent, e.n2, 3)}, e.uid, TransferOpts{})
	if err == nil || !strings.Contains(err.Error(), "Position 2") || !strings.Contains(err.Error(), "nicht genug Bestand") || !strings.Contains(err.Error(), "verfügbar: 1)") {
		t.Errorf("zusammen zu viel: %v", err)
	}
	if n := e.moveCount(t, e.part); n != before {
		t.Errorf("trotz Ablehnung %d Bewegungen gebucht", n-before)
	}
	// Kreis zwischen leeren Orten; der Bestand am dritten Ort erreicht ihn nicht
	p2, _ := e.addPart(t, "UMBK")
	e.put(t, p2, e.parent, 10)
	if _, _, err := e.svc.Transfer(ctx, []TransferItem{item(p2, e.n1, e.n2, 3), item(p2, e.n2, e.n1, 3)}, e.uid, TransferOpts{}); err == nil || !strings.Contains(err.Error(), "nicht genug Bestand") {
		t.Errorf("Kreis zwischen leeren Orten: %v", err)
	}
	if n := e.moveCount(t, p2); n != 1 {
		t.Errorf("Kreis zwischen leeren Orten: %d Bewegungen, erwartet nur der Anfangsbestand", n)
	}
}

// Nachkommastellen: Der Bestand hat drei; Rundung darf weder Material erzeugen noch eine
// passende Menge ablehnen (0,1 + 0,2 gegen 0,3).
func TestTransferDecimals(t *testing.T) {
	e := newLockEnv(t)
	ctx := context.Background()
	e.put(t, e.part, e.n1, 0.3)
	if _, _, err := e.svc.Transfer(ctx, []TransferItem{
		{PartID: e.part, FromNodeID: e.n1, ToNodeID: e.n2, Qty: 0.1},
		{PartID: e.part, FromNodeID: e.n1, ToNodeID: e.n2, Qty: 0.2},
	}, e.uid, TransferOpts{}); err != nil {
		t.Fatalf("0,1 + 0,2 von 0,3: %v", err)
	}
	e.wantStock(t, "Quelle", e.part, e.n1, 0)
	e.wantStock(t, "Ziel", e.part, e.n2, 0.3)
	if _, _, err := e.svc.Transfer(ctx, []TransferItem{{PartID: e.part, FromNodeID: e.n2, ToNodeID: e.n1, Qty: 0.0004}}, e.uid, TransferOpts{}); err == nil {
		t.Error("Menge unter der kleinsten Einheit angenommen")
	}
	// 0,0005 wird auf beiden Seiten zu 0,001
	if _, _, err := e.svc.Transfer(ctx, []TransferItem{{PartID: e.part, FromNodeID: e.n2, ToNodeID: e.n1, Qty: 0.0005}}, e.uid, TransferOpts{}); err != nil {
		t.Fatal(err)
	}
	e.wantStock(t, "Quelle gerundet", e.part, e.n2, 0.299)
	e.wantStock(t, "Ziel gerundet", e.part, e.n1, 0.001)
}

// Gleichzeitige Umbuchungen in Gegenrichtung, je mit zwei Teilen in umgekehrter Reihenfolge,
// dazu eine Mehrfachbuchung derselben Teile: keine Verklemmung, nichts verloren.
// Ohne die feste Sperrreihenfolge (Teile sortiert vorab sperren) scheitert der Test mit
// „deadlock detected“.
func TestTransferCrossNoDeadlock(t *testing.T) {
	e := newLockEnv(t)
	p2, _ := e.addPart(t, "UMBX")
	parts := []string{e.part, p2}
	for _, p := range parts {
		e.put(t, p, e.n1, 100)
		e.put(t, p, e.n2, 100)
	}
	const rounds = 50
	item := func(p, from, to string) TransferItem {
		return TransferItem{PartID: p, FromNodeID: from, ToNodeID: to, Qty: 1}
	}
	in := func(p, node string) BatchItem {
		return BatchItem{Move: &BookMovementInput{PartID: p, Type: MovementIn, Qty: 1, StorageNodeID: node, Reference: "Gegenlauf"}}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	jobs := []func() error{
		func() error {
			_, _, err := e.svc.Transfer(ctx, []TransferItem{item(e.part, e.n1, e.n2), item(p2, e.n1, e.n2)}, e.uid, TransferOpts{})
			return err
		},
		func() error {
			_, _, err := e.svc.Transfer(ctx, []TransferItem{item(p2, e.n2, e.n1), item(e.part, e.n2, e.n1)}, e.uid, TransferOpts{})
			return err
		},
		func() error {
			_, err := e.svc.BookBatch(ctx, []BatchItem{in(p2, e.n2), in(e.part, e.n1)}, e.uid)
			return err
		},
	}
	var wg sync.WaitGroup
	start := make(chan struct{})
	for n, job := range jobs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			for i := 0; i < rounds; i++ {
				if err := job(); err != nil {
					t.Errorf("Auftrag %d, Durchlauf %d: %v", n+1, i+1, err)
					return
				}
			}
		}()
	}
	close(start)
	wg.Wait()
	e.wantStock(t, "Teil 1 an A", e.part, e.n1, 100+rounds)
	e.wantStock(t, "Teil 1 an B", e.part, e.n2, 100)
	e.wantStock(t, "Teil 2 an A", p2, e.n1, 100)
	e.wantStock(t, "Teil 2 an B", p2, e.n2, 100+rounds)
	for _, p := range parts {
		if total := e.num(t, `SELECT stock_qty::float8 FROM spare_parts WHERE id = $1::uuid`, p); total != 200+rounds {
			t.Errorf("Gesamtbestand %v, erwartet %d", total, 200+rounds)
		}
	}
}

func TestTransferRejects(t *testing.T) {
	e := newLockEnv(t)
	ctx := context.Background()
	e.put(t, e.part, e.n1, 5)
	var no string
	if err := e.pool.QueryRow(ctx, `SELECT part_number FROM spare_parts WHERE id = $1::uuid`, e.part).Scan(&no); err != nil {
		t.Fatal(err)
	}
	ok := TransferItem{PartID: e.part, FromNodeID: e.n1, ToNodeID: e.n2, Qty: 1}
	with := func(f func(*TransferItem)) []TransferItem {
		it := ok
		f(&it)
		return []TransferItem{it}
	}
	var gone string // gelöschter Lagerort
	if err := e.pool.QueryRow(ctx, `INSERT INTO storage_nodes (name, type, active, created_by) VALUES ('INVL weg', 'regal', false, $1::uuid) RETURNING id::text`, e.uid).Scan(&gone); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM storage_nodes WHERE id = $1::uuid`, gone)
	})
	many := make([]TransferItem, 101)
	for i := range many {
		many[i] = TransferItem{PartID: e.part, FromNodeID: e.n1, ToNodeID: e.n2, Qty: 0.001}
	}
	check := func(name string, items []TransferItem, want ...string) {
		t.Helper()
		before := e.moveCount(t, e.part)
		_, _, err := e.svc.Transfer(ctx, items, e.uid, TransferOpts{})
		if err == nil {
			t.Errorf("%s: angenommen", name)
			return
		}
		for _, w := range want {
			if !strings.Contains(err.Error(), w) {
				t.Errorf("%s: Meldung %q ohne %q", name, err, w)
			}
		}
		if n := e.moveCount(t, e.part); n != before {
			t.Errorf("%s: %d Bewegungen gebucht", name, n-before)
		}
	}
	check("keine Position", nil, "keine Position")
	check("mehr als 100 Positionen", many, "100")
	check("gleicher Ort", with(func(i *TransferItem) { i.ToNodeID = strings.ToUpper(e.n1) }), "Position 1", no, "gleich")
	check("Menge 0", with(func(i *TransferItem) { i.Qty = 0 }), "Position 1", no, "größer als 0")
	check("Menge negativ", with(func(i *TransferItem) { i.Qty = -2 }), no, "größer als 0")
	check("Menge riesig", with(func(i *TransferItem) { i.Qty = 2 * MaxQty }), no, "Menge ungültig")
	check("kein Ziel", with(func(i *TransferItem) { i.ToNodeID = "" }), "Position 1", no, "Ziel-Lagerort fehlt oder ist ungültig")
	check("Quelle ungültig", []TransferItem{ok, {PartID: e.part, FromNodeID: "regal", ToNodeID: e.n2, Qty: 1}}, "Position 2", no, "Quell-Lagerort fehlt oder ist ungültig")
	check("Teil ungültig", with(func(i *TransferItem) { i.PartID = "x" }), "Position 1", "Ersatzteil fehlt oder ist ungültig")
	check("unbekanntes Teil", with(func(i *TransferItem) { i.PartID = uuid.NewString() }), "Position 1", "Ersatzteil nicht gefunden")
	check("unbekanntes Ziel", with(func(i *TransferItem) { i.ToNodeID = uuid.NewString() }), "Position 1", no, "Ziel-Lagerort nicht gefunden")
	check("gelöschtes Ziel", with(func(i *TransferItem) { i.ToNodeID = gone }), "Position 1", no, "Ziel-Lagerort nicht gefunden")

	// laufende Inventur an Quelle bzw. Ziel
	for _, n := range []string{e.n1, e.n2} {
		sess, _, err := e.svc.CreateStocktake(ctx, &CreateStocktakeInput{FromNodeID: n, ToNodeID: n}, e.uid, allowNodes)
		if err != nil {
			t.Fatal(err)
		}
		check("Ort in laufender Inventur", []TransferItem{ok}, "Position 1", no, "laufende Inventur")
		if _, err := e.pool.Exec(ctx, `UPDATE inventory_sessions SET status = 'cancelled', cancelled_by = $2::uuid, cancelled_at = now(), cancel_reason = 'Test: Inventur abgebrochen' WHERE id = $1::uuid`, sess.ID, e.uid); err != nil {
			t.Fatal(err)
		}
	}
	e.wantStock(t, "Quelle", e.part, e.n1, 5)
	// nach dem Ende der Inventur geht dieselbe Umbuchung, 100 Positionen sind erlaubt
	if _, moves, err := e.svc.Transfer(ctx, many[:100], e.uid, TransferOpts{}); err != nil || len(moves) != 200 {
		t.Errorf("100 Positionen: %d Bewegungen, %v", len(moves), err)
	}
	e.wantStock(t, "Quelle nach 100 Positionen", e.part, e.n1, 4.9)
	e.wantStock(t, "Ziel nach 100 Positionen", e.part, e.n2, 0.1)
}

func TestTransferOnce(t *testing.T) {
	e := newLockEnv(t)
	ctx := context.Background()
	e.put(t, e.part, e.n1, 5)
	errDone := errors.New("schon gebucht")
	token := uuid.NewString()
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM request_once WHERE token = $1::uuid`, token)
	})
	claim := func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `INSERT INTO request_once (token, user_id, path) VALUES ($1::uuid, $2::uuid, '/test/transfer') ON CONFLICT (token) DO NOTHING`, token, e.uid)
		if err == nil && tag.RowsAffected() == 0 {
			err = errDone
		}
		return err
	}
	book := func(qty float64) error {
		_, _, err := e.svc.Transfer(ctx, []TransferItem{{PartID: e.part, FromNodeID: e.n1, ToNodeID: e.n2, Qty: qty}}, e.uid, TransferOpts{Claim: claim})
		return err
	}
	// gescheitert: die Kennung bleibt frei
	if err := book(9); err == nil || errors.Is(err, errDone) {
		t.Fatalf("zu viel: %v", err)
	}
	if err := book(2); err != nil {
		t.Fatalf("erste Buchung: %v", err)
	}
	if err := book(2); !errors.Is(err, errDone) {
		t.Errorf("zweite Buchung mit derselben Kennung: %v", err)
	}
	e.wantStock(t, "Quelle", e.part, e.n1, 3)
	e.wantStock(t, "Ziel", e.part, e.n2, 2)
}

// Die übrigen Buchungswege nehmen die Art „transfer“ nicht mehr an – sie buchten nur die Quelle ab.
func TestTransferNotOneSided(t *testing.T) {
	e := newLockEnv(t)
	ctx := context.Background()
	e.put(t, e.part, e.n1, 5)
	in := func() *BookMovementInput {
		return &BookMovementInput{PartID: e.part, Type: MovementTransfer, Qty: 1, StorageNodeID: e.n1}
	}
	if _, err := e.svc.Book(ctx, in(), e.uid); err == nil {
		t.Error("Book bucht eine einseitige Umlagerung")
	}
	if _, err := e.svc.BookBatch(ctx, []BatchItem{{Move: in()}}, e.uid); err == nil {
		t.Error("BookBatch bucht eine einseitige Umlagerung")
	}
	tx, err := e.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := e.svc.BookInTx(ctx, tx, in(), e.uid); err == nil {
		t.Error("BookInTx bucht eine einseitige Umlagerung")
	}
	m := &StockMovement{PartID: e.part, Type: MovementTransfer, Qty: 1, StorageNodeID: e.n1, CreatedBy: e.uid}
	if err := bookTx(ctx, tx, m); err == nil {
		t.Error("bookTx bucht eine einseitige Umlagerung")
	}
	_ = tx.Rollback(ctx)
	e.wantStock(t, "Quelle", e.part, e.n1, 5)
}
