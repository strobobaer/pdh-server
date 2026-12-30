//go:build integration

package tooling

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/modules/inventory"
	"pdh/pkg/database"
	"pdh/pkg/testdb"
)

// partEnv: Zerspanermesser als Menge mit Lagerorten für alle vier Zustände.
type partEnv struct {
	*env
	part, dept                 string
	sharp, inUse, blunt, awayN string
}

func newPartEnv(t *testing.T, stock float64) *partEnv {
	t.Helper()
	e := &partEnv{env: newEnv(t)}
	ctx := context.Background()
	e.dept = e.id(`INSERT INTO departments (name) VALUES ('WZ-Abteilung ' || gen_random_uuid()) RETURNING id::text`)
	e.exec(`UPDATE infrastructure SET department_id = $2 WHERE id = $1`, e.infra, e.dept)
	node := func(name string) string {
		return e.id(`INSERT INTO storage_nodes (name, type, created_by) VALUES ('WZ '||$1::text||' '||gen_random_uuid(), 'regal', $2) RETURNING id::text`, name, e.user)
	}
	e.sharp, e.inUse, e.blunt, e.awayN = node("Messerregal"), node("im Einsatz"), node("stumpf"), node("außer Haus")
	for role, n := range map[string]string{RoleInUse: e.inUse, RoleBlunt: e.blunt, RoleAway: e.awayN} {
		e.exec(`INSERT INTO tooling_stock_roles (department_id, role, storage_node_id) VALUES ($1, $2, $3)`, e.dept, role, n)
	}
	e.part = e.id(`INSERT INTO spare_parts (part_number, name, unit, created_by) VALUES ('WZ-'||gen_random_uuid(), 'Zerspanermesser', 'Stk', $1) RETURNING id::text`, e.user)
	t.Cleanup(func() {
		nodes := []string{e.sharp, e.inUse, e.blunt, e.awayN}
		for _, q := range []string{
			`DELETE FROM tooling_stock_moves WHERE movement_id IN (SELECT id FROM stock_movements WHERE part_id = $1)`,
			`DELETE FROM tooling_part_events WHERE part_id = $1`, `DELETE FROM tooling_uses WHERE part_id = $1`,
			`DELETE FROM tooling_parts WHERE part_id = $1`,
		} {
			if _, err := e.pool.Exec(ctx, q, e.part); err != nil {
				t.Errorf("aufräumen: %v", err)
			}
		}
		if err := testdb.PurgeStock(ctx, e.pool, testdb.Scope{Parts: []string{e.part}, Nodes: nodes}); err != nil {
			t.Errorf("aufräumen: %v", err)
		}
		_, _ = e.pool.Exec(ctx, `DELETE FROM spare_part_stock WHERE part_id = $1`, e.part)
		_, _ = e.pool.Exec(ctx, `UPDATE tooling_items SET part_id = NULL WHERE part_id = $1`, e.part)
		for q, a := range map[string]any{`DELETE FROM spare_parts WHERE id = $1`: e.part, `DELETE FROM storage_nodes WHERE id = ANY($1::uuid[])`: nodes, `DELETE FROM departments WHERE id = $1`: e.dept} {
			if _, err := e.pool.Exec(ctx, q, a); err != nil {
				t.Errorf("aufräumen: %v", err)
			}
		}
	})
	if err := e.tx(func(tx pgx.Tx) error {
		if err := SetTracking(ctx, tx, e.kind, TrackBoth); err != nil {
			return err
		}
		return SetPartKind(ctx, tx, e.part, e.kind, e.user)
	}); err != nil {
		t.Fatal(err)
	}
	if stock > 0 {
		e.bookIn(e.sharp, stock)
	}
	return e
}

func (e *partEnv) svc() *inventory.Service {
	return inventory.NewService(inventory.NewRepository(e.pool))
}

func (e *partEnv) bookIn(node string, qty float64) {
	e.t.Helper()
	if _, err := e.svc().Book(context.Background(), &inventory.BookMovementInput{PartID: e.part, Type: inventory.MovementIn, Qty: qty, StorageNodeID: node, Reference: "Test"}, e.user); err != nil {
		e.t.Fatal(err)
	}
}

// wantStock: scharf, im Einsatz, stumpf, außer Haus.
func (e *partEnv) wantStock(want ...float64) {
	e.t.Helper()
	for i, n := range []string{e.sharp, e.inUse, e.blunt, e.awayN} {
		got, err := stockAt(context.Background(), e.pool, e.part, n)
		if err != nil {
			e.t.Fatal(err)
		}
		if got != want[i] {
			e.t.Fatalf("Bestand %s: %v, erwartet %v", []string{"scharf", "im Einsatz", "stumpf", "außer Haus"}[i], got, want[i])
		}
	}
}

func (e *partEnv) swap(in ChangeInput) (ChangeResult, error) {
	in.By = e.user
	if in.PlaceID == "" {
		in.PlaceID = e.place
	}
	if in.Stamp == "" {
		in.Stamp = e.stamp(in.ExpectUse)
	}
	if in.At.IsZero() {
		in.At = ago(0)
	}
	var res ChangeResult
	err := e.tx(func(tx pgx.Tx) (err error) {
		if err = LockStockFirst(context.Background(), tx); err != nil {
			return err
		}
		if err = ResolveParts(context.Background(), tx, &in); err != nil {
			return err
		}
		res, err = Change(context.Background(), tx, in)
		return err
	})
	return res, err
}

func (e *partEnv) mustSwap(in ChangeInput) ChangeResult {
	e.t.Helper()
	res, err := e.swap(in)
	if err != nil {
		e.t.Fatal(err)
	}
	return res
}

func (e *partEnv) step(in PartStepInput) error {
	in.PartID, in.By, in.At = e.part, e.user, ago(0)
	return e.tx(func(tx pgx.Tx) error {
		if err := LockStockFirst(context.Background(), tx); err != nil {
			return err
		}
		if err := ResolveStep(context.Background(), tx, &in); err != nil {
			return err
		}
		_, err := PartStep(context.Background(), tx, in)
		return err
	})
}

func (e *partEnv) undoLast(admin bool) error {
	id := e.id(`SELECT id::text FROM tooling_part_events WHERE part_id = $1 AND undone_at IS NULL ORDER BY seq DESC LIMIT 1`, e.part)
	return e.tx(func(tx pgx.Tx) error {
		if err := LockStockFirst(context.Background(), tx); err != nil {
			return err
		}
		_, err := UndoPart(context.Background(), tx, PartUndoInput{EventID: id, By: e.user, Note: "vertippt", Admin: admin})
		return err
	})
}

func wantRefused(t *testing.T, err error, what string) {
	t.Helper()
	if !refused(err) {
		t.Fatalf("%s: %v, erwartet Ablehnung", what, err)
	}
}

func wantField(t *testing.T, err error, field string) {
	t.Helper()
	var f *database.Refusal
	if !errors.As(err, &f) || f.Field != field {
		t.Fatalf("Fehler %v, erwartet Feld %s", err, field)
	}
}

func TestPartsMountSplitUndo(t *testing.T) {
	e := newPartEnv(t, 50)
	r := e.mustSwap(ChangeInput{InPart: e.part, InNode: e.sharp, InQty: 24, At: ago(10)})
	e.wantStock(26, 24, 0, 0)
	if r.InUse == "" || len(r.Moves) != 2 {
		t.Fatalf("Ergebnis %+v", r)
	}
	s := e.open(r.InUse)
	if s.PartID != e.part || s.ItemID != "" {
		t.Fatalf("Stand %+v", s)
	}
	// Aufteilung muss aufgehen
	_, err := e.swap(ChangeInput{ExpectUse: r.InUse, OutBlunt: 20, At: ago(5)})
	wantField(t, err, "qty_back")
	e.wantStock(26, 24, 0, 0)
	// 20 stumpf, 3 zurück (an den Herkunftsort), 1 kaputt; zugleich 24 neue
	r2 := e.mustSwap(ChangeInput{ExpectUse: r.InUse, OutBlunt: 20, OutBack: 3, OutGone: 1, RetireReasonID: e.retire, InPart: e.part, InNode: e.sharp, InQty: 24, At: ago(5)})
	e.wantStock(5, 24, 20, 0)
	if r2.OutPart != e.part || r2.InUse == "" {
		t.Fatalf("Ergebnis %+v", r2)
	}
	if e.id(`SELECT COUNT(*)::text FROM stock_movements WHERE part_id = $1 AND infrastructure_id = $2 AND type = 'out'`, e.part, e.infra) != "1" {
		t.Fatal("Verbrauch nicht an der Anlage gebucht")
	}
	// Zurücknehmen: erst der Einbau, dann der Ausbau (mit Ausmusterung nur Bereichsadministrator)
	if err := e.undoLast(false); err != nil {
		t.Fatal(err)
	}
	e.wantStock(29, 0, 20, 0)
	wantRefused(t, e.undoLast(false), "Ausmusterung ohne Bereichsadministrator")
	if err := e.undoLast(true); err != nil {
		t.Fatal(err)
	}
	e.wantStock(26, 24, 0, 0)
	if e.open(r.InUse).PartID != e.part {
		t.Fatal("Einsatz läuft nicht wieder")
	}
	if err := e.undoLast(false); err != nil {
		t.Fatal(err)
	}
	e.wantStock(50, 0, 0, 0)
}

func TestPartsRefused(t *testing.T) {
	e := newPartEnv(t, 10)
	_, err := e.swap(ChangeInput{InPart: e.part, InNode: e.sharp, InQty: 11})
	wantField(t, err, "in_qty")
	_, err = e.swap(ChangeInput{InPart: e.part, InNode: e.sharp})
	wantField(t, err, "in_qty")
	e.bookIn(e.blunt, 5)
	_, err = e.swap(ChangeInput{InPart: e.part, InNode: e.blunt, InQty: 5})
	wantRefused(t, err, "stumpfe Teile einbauen")
	// ungeprüfte Lagerorte
	err = e.tx(func(tx pgx.Tx) error {
		_, err := Change(context.Background(), tx, ChangeInput{PlaceID: e.place, InPart: e.part, InNode: e.sharp, InQty: 1, By: e.user})
		return err
	})
	if !errors.Is(err, ErrStale) {
		t.Fatalf("ohne geprüfte Lagerorte: %v", err)
	}
	// ohne Lagerort „im Einsatz“
	e.exec(`DELETE FROM tooling_stock_roles WHERE department_id = $1 AND role = 'in_use'`, e.dept)
	_, err = e.swap(ChangeInput{InPart: e.part, InNode: e.sharp, InQty: 1})
	wantRefused(t, err, "fehlender Lagerort")
	e.wantStock(10, 0, 5, 0)
}

func TestPartsRoleInherited(t *testing.T) {
	e := newPartEnv(t, 0)
	ctx := context.Background()
	child := e.id(`INSERT INTO departments (name, parent_id) VALUES ('WZ-Unter ' || gen_random_uuid(), $1) RETURNING id::text`, e.dept)
	t.Cleanup(func() { _, _ = e.pool.Exec(ctx, `DELETE FROM departments WHERE id = $1`, child) })
	e.exec(`UPDATE infrastructure SET department_id = $2 WHERE id = $1`, e.infra, child)
	if n, err := RoleNodeAt(ctx, e.pool, e.infra, RoleBlunt); err != nil || n != e.blunt {
		t.Fatalf("geerbt: %q %v", n, err)
	}
	sub := e.id(`INSERT INTO storage_nodes (name, type, parent_id, created_by) VALUES ('Fach ' || gen_random_uuid(), 'fach', $1, $2) RETURNING id::text`, e.blunt, e.user)
	t.Cleanup(func() { _, _ = e.pool.Exec(ctx, `DELETE FROM storage_nodes WHERE id = $1`, sub) })
	if r, err := NodeRole(ctx, e.pool, sub); err != nil || r != RoleBlunt {
		t.Fatalf("Unterort: %q %v", r, err)
	}
	if r, err := NodeRole(ctx, e.pool, e.sharp); err != nil || r != RoleSharp {
		t.Fatalf("ohne Aufgabe: %q %v", r, err)
	}
}

func TestPartsSteps(t *testing.T) {
	e := newPartEnv(t, 5)
	e.bookIn(e.blunt, 20)
	if err := e.step(PartStepInput{Action: PartSend, FromNode: e.blunt, Qty: 15}); err != nil {
		t.Fatal(err)
	}
	e.wantStock(5, 0, 5, 15)
	if err := e.step(PartStepInput{Action: PartSharpened, FromNode: e.awayN, ToNode: e.sharp, Qty: 10, Cost: ptr(42.5)}); err != nil {
		t.Fatal(err)
	}
	if err := e.step(PartStepInput{Action: PartBlunt, FromNode: e.awayN, Qty: 2}); err != nil {
		t.Fatal(err)
	}
	e.wantStock(15, 0, 7, 3)
	wantRefused(t, e.step(PartStepInput{Action: PartSend, FromNode: e.sharp, Qty: 1}), "scharfe versenden")
	wantRefused(t, e.step(PartStepInput{Action: PartSharpened, FromNode: e.awayN, ToNode: e.blunt, Qty: 1}), "geschärft nach stumpf")
	wantField(t, e.step(PartStepInput{Action: PartSend, FromNode: e.blunt, Qty: 8}), "qty")
	if err := e.step(PartStepInput{Action: PartRetire, FromNode: e.blunt, Qty: 7, InfraID: e.infra, ReasonID: e.retire}); err != nil {
		t.Fatal(err)
	}
	e.wantStock(15, 0, 0, 3)
	if err := e.undoLast(true); err != nil {
		t.Fatal(err)
	}
	e.wantStock(15, 0, 7, 3)
	// Umgebucht wird rückwärts nur, was noch dort liegt
	if err := e.step(PartStepInput{Action: PartSend, FromNode: e.blunt, Qty: 7}); err != nil {
		t.Fatal(err)
	}
	back := e.id(`SELECT id::text FROM tooling_part_events WHERE part_id = $1 AND action = 'back_blunt'`, e.part)
	err := e.tx(func(tx pgx.Tx) error {
		_, err := UndoPart(context.Background(), tx, PartUndoInput{EventID: back, By: e.user, Note: "x"})
		return err
	})
	wantRefused(t, err, "Zurücknehmen ohne Bestand")
	e.wantStock(15, 0, 0, 10)
}

func TestPartsStockSideGuards(t *testing.T) {
	e := newPartEnv(t, 10)
	ctx := context.Background()
	r := e.mustSwap(ChangeInput{InPart: e.part, InNode: e.sharp, InQty: 4})
	// Storno im Lager ist gesperrt
	if _, err := e.svc().Storno(ctx, r.Moves[0].ID, "Test", e.user, inventory.StornoOpts{}); !errors.Is(err, inventory.ErrToolingMove) {
		t.Fatalf("Storno im Lager: %v", err)
	}
	// Der Bestand „im Einsatz“ folgt nur den Einsätzen: von Hand weder weg noch dazu
	manual := func(typ inventory.MovementType, qty float64) error {
		_, err := e.svc().Book(ctx, &inventory.BookMovementInput{PartID: e.part, Type: typ, Qty: qty, StorageNodeID: e.inUse, Reference: "Test", Reason: "Test"}, e.user)
		return err
	}
	guarded := func(what string, err error) {
		t.Helper()
		if !errors.Is(err, inventory.ErrToolingInUse) {
			t.Fatalf("%s: %v", what, err)
		}
	}
	move := func(from, to string) error {
		_, _, err := e.svc().Transfer(ctx, []inventory.TransferItem{{PartID: e.part, FromNodeID: from, ToNodeID: to, Qty: 1}}, e.user, inventory.TransferOpts{})
		return err
	}
	guarded("Ausgang", manual(inventory.MovementOut, 2))
	guarded("Zugang", manual(inventory.MovementIn, 1))
	guarded("Korrektur", manual(inventory.MovementCorrect, 3))
	guarded("Umbuchung weg", move(e.inUse, e.sharp))
	guarded("Umbuchung hin", move(e.sharp, e.inUse))
	e.wantStock(6, 4, 0, 0)
	// Die Inventur bucht, was gezählt wurde. Danach geht der Ausbau erst, wenn der Bestand wieder zum Einsatz passt.
	count := func(qty float64) string {
		t.Helper()
		session, _, err := e.svc().CreateStocktake(ctx, &inventory.CreateStocktakeInput{FromNodeID: e.inUse, ToNodeID: e.inUse}, e.user, func([]string) error { return nil })
		if err != nil {
			t.Fatal(err)
		}
		if err := e.svc().SubmitCounts(ctx, session.ID, &inventory.SubmitCountsInput{Items: []inventory.CountItemInput{{ItemID: e.id(`SELECT id::text FROM inventory_session_items WHERE session_id = $1 AND part_id = $2`, session.ID, e.part), CountedQty: &qty}}}, e.user); err != nil {
			t.Fatal(err)
		}
		if err := e.svc().BookStocktakeChecked(ctx, session.ID, e.user, func([]inventory.PartAtNode) error { return nil }, inventory.BookStocktakeOpts{WithoutConfirmationReason: "Test ohne Bestätigung"}); err != nil {
			t.Fatal(err)
		}
		return session.ID
	}
	first := count(2)
	e.wantStock(6, 2, 0, 0)
	_, err := e.swap(ChangeInput{ExpectUse: r.InUse, OutBlunt: 4})
	wantRefused(t, err, "Ausbau ohne Bestand")
	guarded("noch weiter weg", manual(inventory.MovementOut, 1))
	guarded("zu viel zurück", manual(inventory.MovementIn, 5))
	if err := manual(inventory.MovementCorrect, 4); err != nil {
		t.Fatal(err)
	}
	second := count(7)
	if err := move(e.inUse, e.sharp); err != nil { // Überzähliges darf weg
		t.Fatal(err)
	}
	if err := manual(inventory.MovementOut, 2); err != nil {
		t.Fatal(err)
	}
	guarded("wieder passend", manual(inventory.MovementOut, 1))
	if err := testdb.PurgeStock(ctx, e.pool, testdb.Scope{Sessions: []string{first, second}}); err != nil {
		t.Fatal(err)
	}
	e.exec(`UPDATE spare_part_stock SET qty = CASE WHEN storage_node_id = $2 THEN 4 ELSE 6 END WHERE part_id = $1 AND storage_node_id IN ($2, $3)`, e.part, e.inUse, e.sharp)
	// laufende Inventur am Zielort
	e.bookIn(e.blunt, 1)
	session, _, err := e.svc().CreateStocktake(ctx, &inventory.CreateStocktakeInput{FromNodeID: e.blunt, ToNodeID: e.blunt}, e.user, func([]string) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	_, err = e.swap(ChangeInput{ExpectUse: r.InUse, OutBlunt: 4})
	wantRefused(t, err, "Ausbau während der Inventur")
	if err := testdb.PurgeStock(ctx, e.pool, testdb.Scope{Sessions: []string{session.ID}}); err != nil {
		t.Fatal(err)
	}
	e.wantStock(6, 4, 1, 0)
	if e.open(r.InUse).UseID == "" {
		t.Fatal("Einsatz beendet")
	}
}

func TestPartsConcurrent(t *testing.T) {
	e := newPartEnv(t, 10)
	errs := race(
		func() error { _, err := e.swap(ChangeInput{InPart: e.part, InNode: e.sharp, InQty: 8}); return err },
		func() error {
			_, err := e.swap(ChangeInput{PlaceID: e.place2, InPart: e.part, InNode: e.sharp, InQty: 8})
			return err
		},
		func() error {
			return e.step(PartStepInput{Action: PartRetire, FromNode: e.sharp, Qty: 8, ReasonID: e.retire})
		},
	)
	e.clean(errs)
	ok := 0
	for _, err := range errs {
		if err == nil {
			ok++
		}
	}
	if ok != 1 {
		t.Fatalf("%d Buchungen durchgegangen, erwartet 1: %v", ok, errs)
	}
}

func TestPartsWithoutSharpening(t *testing.T) {
	e := newPartEnv(t, 10)
	e.exec(`UPDATE tooling_kinds SET sharpenable = false WHERE id = $1`, e.kind)
	r := e.mustSwap(ChangeInput{InPart: e.part, InNode: e.sharp, InQty: 4})
	_, err := e.swap(ChangeInput{ExpectUse: r.InUse, OutBlunt: 4})
	wantRefused(t, err, "stumpf ohne Schärfen")
	e.mustSwap(ChangeInput{ExpectUse: r.InUse, OutGone: 4}) // verbraucht, ohne Grund
	e.wantStock(6, 0, 0, 0)
	if err := e.undoLast(false); err != nil {
		t.Fatal(err)
	}
	e.wantStock(6, 4, 0, 0)
}

func TestPartsTracking(t *testing.T) {
	e := newPartEnv(t, 3)
	ctx := context.Background()
	set := func(track string) error {
		return e.tx(func(tx pgx.Tx) error { return SetTracking(ctx, tx, e.kind, track) })
	}
	wantRefused(t, set(TrackSingle), "nur Einzelstücke mit Kleinteilen")
	e.item(NewItem{})
	wantRefused(t, set(TrackQuantity), "nur Menge mit Einzelstücken")
	e.exec(`UPDATE tooling_items SET status = 'retired' WHERE kind_id = $1`, e.kind)
	if err := set(TrackQuantity); err != nil {
		t.Fatal(err)
	}
	err := e.tx(func(tx pgx.Tx) error {
		_, err := Create(ctx, tx, NewItem{Name: "X", KindID: e.kind, StorageID: e.store, By: e.user})
		return err
	})
	wantField(t, err, "kind_id")
	e.mustSwap(ChangeInput{InPart: e.part, InNode: e.sharp, InQty: 1})
	wantRefused(t, e.tx(func(tx pgx.Tx) error { return SetPartKind(ctx, tx, e.part, "", e.user) }), "Teil mit Einsätzen herausnehmen")
}

func TestTakeFromStock(t *testing.T) {
	e := newPartEnv(t, 1)
	ctx := context.Background()
	var moves []*inventory.StockMovement
	take := func(node string) (id string, err error) {
		err = e.tx(func(tx pgx.Tx) error {
			id, err = Create(ctx, tx, NewItem{Name: "Band", KindID: e.kind, StorageID: e.store, By: e.user, PartID: e.part, PartNode: node,
				Moved: func(m ...*inventory.StockMovement) { moves = append(moves, m...) }})
			return err
		})
		return id, err
	}
	id, err := take(e.sharp)
	if err != nil {
		t.Fatal(err)
	}
	e.wantStock(0, 0, 0, 0)
	if len(moves) != 1 || e.id(`SELECT part_id::text FROM tooling_items WHERE id = $1`, id) != e.part {
		t.Fatalf("Übernahme: %v", moves)
	}
	_, err = take(e.sharp)
	wantField(t, err, "aus_lager")
	if err := e.tx(func(tx pgx.Tx) error { _, err := Delete(ctx, tx, id, e.user); return err }); err != nil {
		t.Fatal(err)
	}
	e.wantStock(1, 0, 0, 0)
	e.bookIn(e.blunt, 1)
	_, err = take(e.blunt)
	wantField(t, err, "aus_lager")
}

func TestPartsUndoKeepsValues(t *testing.T) {
	e := newPartEnv(t, 10)
	unit, _ := e.hours(100)
	r := e.mustSwap(ChangeInput{InPart: e.part, InNode: e.sharp, InQty: 4, At: days(3)})
	e.mustSwap(ChangeInput{ExpectUse: r.InUse, OutBlunt: 4, At: days(1), Values: Values{unit: num(120)}})
	if got := e.id(`SELECT value::float8::text FROM tooling_use_values WHERE use_id = $1`, r.InUse); got != "120" {
		t.Fatalf("Laufleistung %s", got)
	}
	if err := e.undoLast(false); err != nil {
		t.Fatal(err)
	}
	s := e.open(r.InUse)
	if len(s.Units) != 1 || s.Units[0].UnitID != unit {
		t.Fatalf("Stand %+v", s)
	}
}

func TestPartRoles(t *testing.T) {
	e := newPartEnv(t, 10)
	ctx := context.Background()
	set := func(in RoleInput) error {
		in.By = e.user
		return e.tx(func(tx pgx.Tx) error { return SetRole(ctx, tx, in) })
	}
	free := e.id(`INSERT INTO storage_nodes (name, type, created_by) VALUES ('WZ frei '||gen_random_uuid(), 'regal', $1) RETURNING id::text`, e.user)
	dept := e.id(`INSERT INTO departments (name) VALUES ('WZ-Rollen ' || gen_random_uuid()) RETURNING id::text`)
	t.Cleanup(func() {
		for q, a := range map[string]string{`DELETE FROM departments WHERE id = $1`: dept, `DELETE FROM storage_nodes WHERE id = $1`: free} {
			if _, err := e.pool.Exec(ctx, q, a); err != nil {
				t.Errorf("aufräumen: %v", err)
			}
		}
	})
	wantField(t, set(RoleInput{DepartmentID: dept, Role: RoleBlunt}), "storage_node_id")
	wantField(t, set(RoleInput{DepartmentID: dept, Role: "x", NodeID: free}), "role")
	wantField(t, set(RoleInput{DepartmentID: e.dept, Role: RoleBlunt, NodeID: free}), "role")
	wantField(t, set(RoleInput{DepartmentID: dept, Role: RoleAway, NodeID: e.blunt}), "storage_node_id")
	wantField(t, set(RoleInput{DepartmentID: dept, Role: RoleInUse, NodeID: e.sharp}), "storage_node_id")
	if err := set(RoleInput{DepartmentID: dept, Role: RoleBlunt, NodeID: free}); err != nil {
		t.Fatal(err)
	}
	id := e.id(`SELECT id::text FROM tooling_stock_roles WHERE storage_node_id = $1`, free)
	if err := e.tx(func(tx pgx.Tx) error { return DropRole(ctx, tx, id) }); err != nil {
		t.Fatal(err)
	}
	// belegte Orte bleiben
	r := e.mustSwap(ChangeInput{InPart: e.part, InNode: e.sharp, InQty: 4, At: ago(5)})
	inUse := e.id(`SELECT id::text FROM tooling_stock_roles WHERE storage_node_id = $1`, e.inUse)
	wantField(t, set(RoleInput{ID: inUse, NodeID: free}), "storage_node_id")
	wantRefused(t, e.tx(func(tx pgx.Tx) error { return DropRole(ctx, tx, inUse) }), "belegten Ort entfernen")
	if some, err := BluntParts(ctx, e.pool, e.kind); err != nil || some {
		t.Fatalf("stumpf: %v %v", some, err)
	}
	e.mustSwap(ChangeInput{ExpectUse: r.InUse, OutBlunt: 4, At: ago(2)})
	if some, err := BluntParts(ctx, e.pool, e.kind); err != nil || !some {
		t.Fatalf("stumpf: %v %v", some, err)
	}
	if err := set(RoleInput{ID: inUse, NodeID: free}); err != nil { // jetzt leer
		t.Fatal(err)
	}
	e.exec(`UPDATE tooling_stock_roles SET storage_node_id = $2 WHERE id = $1`, inUse, e.inUse)
}

// Nach dem letzten Ausbau darf der Ort „im Einsatz“ wechseln. Zurücknehmen geht dann nicht mehr: Die Teile gälten am alten Ort als scharf.
func TestPartsUndoNeedsRole(t *testing.T) {
	e := newPartEnv(t, 10)
	free := e.id(`INSERT INTO storage_nodes (name, type, created_by) VALUES ('WZ frei '||gen_random_uuid(), 'regal', $1) RETURNING id::text`, e.user)
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM storage_nodes WHERE id = $1`, free) })
	role := func(role, node string) {
		t.Helper()
		id := e.id(`SELECT id::text FROM tooling_stock_roles WHERE department_id = $1 AND role = $2`, e.dept, role)
		if err := e.tx(func(tx pgx.Tx) error {
			return SetRole(context.Background(), tx, RoleInput{ID: id, NodeID: node, By: e.user})
		}); err != nil {
			t.Fatal(err)
		}
	}
	r := e.mustSwap(ChangeInput{InPart: e.part, InNode: e.sharp, InQty: 4, At: ago(9)})
	e.mustSwap(ChangeInput{ExpectUse: r.InUse, OutBlunt: 4, At: ago(5)})
	role(RoleInUse, free)
	wantRefused(t, e.undoLast(false), "Ausbau zurück an einen Ort für scharfe Teile")
	e.wantStock(6, 0, 4, 0)
	if e.id(`SELECT (ended_at IS NOT NULL)::text FROM tooling_uses WHERE id = $1`, r.InUse) != "true" {
		t.Fatal("Einsatz läuft wieder")
	}
	role(RoleInUse, e.inUse)
	if err := e.undoLast(false); err != nil {
		t.Fatal(err)
	}
	e.mustSwap(ChangeInput{ExpectUse: r.InUse, OutBlunt: 4, At: ago(4)})
	// stumpf → außer Haus; danach steht der alte Ort für nichts mehr
	if err := e.step(PartStepInput{Action: PartSend, FromNode: e.blunt, Qty: 4}); err != nil {
		t.Fatal(err)
	}
	role(RoleBlunt, free)
	wantRefused(t, e.undoLast(false), "Versand zurück an einen Ort für scharfe Teile")
	e.wantStock(6, 0, 0, 4)
	role(RoleBlunt, e.blunt)
	if err := e.undoLast(false); err != nil {
		t.Fatal(err)
	}
	e.wantStock(6, 0, 4, 0)
}

// Ein Ersatzteil, das schon an einem Ort „im Einsatz“ liegt, wird kein Kleinteil: Es gälte als eingebaut.
func TestPartKindNotInUseNode(t *testing.T) {
	e := newPartEnv(t, 0)
	if err := e.tx(func(tx pgx.Tx) error { return SetPartKind(context.Background(), tx, e.part, "", e.user) }); err != nil {
		t.Fatal(err)
	}
	e.bookIn(e.inUse, 3)
	wantField(t, e.tx(func(tx pgx.Tx) error { return SetPartKind(context.Background(), tx, e.part, e.kind, e.user) }), "part_id")
}

// Die Aufgabe des Lagerorts gilt unter der Sperre: Nimmt sie gerade jemand weg, wartet das Zurücknehmen und lehnt dann ab.
func TestPartsUndoWaitsForRole(t *testing.T) {
	e := newPartEnv(t, 10)
	ctx := context.Background()
	r := e.mustSwap(ChangeInput{InPart: e.part, InNode: e.sharp, InQty: 4, At: ago(9)})
	e.mustSwap(ChangeInput{ExpectUse: r.InUse, OutBlunt: 4, At: ago(5)})
	id := e.id(`SELECT id::text FROM tooling_stock_roles WHERE department_id = $1 AND role = 'in_use'`, e.dept)
	other, err := e.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Rollback(ctx)
	if err := DropRole(ctx, other, id); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- e.undoLast(false) }()
	select {
	case err := <-done:
		t.Fatalf("nicht gewartet: %v", err)
	case <-time.After(700 * time.Millisecond):
	}
	if err := other.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	wantRefused(t, <-done, "Ausbau zurück an einen Ort ohne Aufgabe")
	e.wantStock(6, 0, 4, 0)
}

// Ist der festgelegte Lagerort ausgeblendet, sagt die Meldung das.
func TestPartsRoleHidden(t *testing.T) {
	e := newPartEnv(t, 10)
	r := e.mustSwap(ChangeInput{InPart: e.part, InNode: e.sharp, InQty: 4, At: ago(9)})
	if _, err := e.pool.Exec(context.Background(), `UPDATE storage_nodes SET active = false WHERE id = $1`, e.blunt); err != nil {
		t.Fatal(err)
	}
	_, err := e.swap(ChangeInput{ExpectUse: r.InUse, OutBlunt: 4, At: ago(5)})
	wantRefused(t, err, "ausgeblendet")
	if !strings.Contains(err.Error(), "ausgeblendet") {
		t.Fatalf("Meldung: %v", err)
	}
}

// Eine krumme eingebaute Menge kommt heraus: ganze Stücke und einmal der Rest – nicht in lauter krummen Teilen.
func TestPartsOddRest(t *testing.T) {
	for _, c := range []struct {
		blunt, back, gone float64
		field             string
	}{{1.25, 1.25, 0, "qty_back"}, {1.25, 0.75, 0.5, "qty_back"}, {2.5, 0, 0, ""}, {2, 0.5, 0, ""}, {1, 1, 0.5, ""}} {
		e := newPartEnv(t, 10)
		e.exec(`UPDATE spare_parts SET unit = 'm' WHERE id = $1`, e.part)
		use := e.mustSwap(ChangeInput{InPart: e.part, InNode: e.sharp, InQty: 2.5, At: ago(5)}).InUse
		e.exec(`UPDATE spare_parts SET unit = 'Stk' WHERE id = $1`, e.part)
		in := ChangeInput{ExpectUse: use, OutBlunt: c.blunt, OutBack: c.back, OutGone: c.gone, StorageID: e.sharp}
		if c.gone > 0 {
			in.RetireReasonID = e.retire
		}
		_, err := e.swap(in)
		if c.field != "" {
			wantField(t, err, c.field)
			e.wantStock(7.5, 2.5, 0, 0)
			continue
		}
		if err != nil {
			t.Fatalf("%+v: %v", c, err)
		}
		e.wantStock(7.5+c.back, 0, c.blunt, 0)
	}
}

// Ein abgelehnter Vorschlag macht das Werkzeug wieder scharf: Am Lagerort für stumpfe Teile darf es dann nicht liegen.
func TestDeclineChecksHome(t *testing.T) {
	e := newPartEnv(t, 0)
	a := e.item(NewItem{StorageID: e.sharp})
	if err := e.tx(func(tx pgx.Tx) error {
		return Propose(context.Background(), tx, RetireInput{ItemID: a, Expect: e.last(a), ReasonID: e.retire, At: ago(1), By: e.user})
	}); err != nil {
		t.Fatal(err)
	}
	decline := func() error {
		return e.tx(func(tx pgx.Tx) error { return Decline(context.Background(), tx, a, e.last(a), e.user, "") })
	}
	e.exec(`UPDATE tooling_items SET storage_node_id = $2 WHERE id = $1`, a, e.blunt)
	wantRefused(t, decline(), "scharf am Ort „stumpf“")
	e.wantStatus(a, Proposed)
	e.exec(`UPDATE tooling_items SET storage_node_id = $2 WHERE id = $1`, a, e.sharp)
	if err := decline(); err != nil {
		t.Fatal(err)
	}
	e.wantStatus(a, Stock)
}
