//go:build integration

package tooling

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// order legt einen Auftrag an wie die Oberfläche: Grundlage sperren, Auftrag, Aufgabe.
func (e *env) order(in OrderInput, items ...string) (order, task string, err error) {
	ctx := context.Background()
	in.By = e.user
	if in.At.IsZero() {
		in.At = time.Now()
	}
	for _, id := range items {
		in.Items = append(in.Items, OrderItem{id, e.last(id)})
	}
	err = e.tx(func(tx pgx.Tx) error {
		if err := LockTasks(ctx, tx, nil, items); err != nil {
			return err
		}
		if order, _, err = CreateOrder(ctx, tx, in); err != nil || in.External {
			return err
		}
		if err := tx.QueryRow(ctx, `INSERT INTO tasks (title, created_by) VALUES ('Schärfauftrag', $1) RETURNING id::text`, e.user).Scan(&task); err != nil {
			return err
		}
		return SetOrderTask(ctx, tx, order, task)
	})
	if err == nil {
		e.t.Cleanup(func() {
			for _, q := range []string{`DELETE FROM tooling_order_items WHERE order_id = $1`, `DELETE FROM tasks WHERE id = (SELECT task_id FROM tooling_orders WHERE id = $1)`, `DELETE FROM tooling_orders WHERE id = $1`} {
				if _, err := e.pool.Exec(ctx, q, order); err != nil {
					e.t.Errorf("aufräumen: %v", err)
				}
			}
		})
	}
	return order, task, err
}

func (e *env) mustOrder(in OrderInput, items ...string) (string, string) {
	e.t.Helper()
	o, task, err := e.order(in, items...)
	if err != nil {
		e.t.Fatal(err)
	}
	return o, task
}

func (e *env) result(in ResultInput) error {
	in.By = e.user
	if in.At.IsZero() {
		in.At = time.Now()
	}
	return e.tx(func(tx pgx.Tx) error {
		if err := LockTasks(context.Background(), tx, nil, []string{in.ItemID}); err != nil {
			return err
		}
		return Result(context.Background(), tx, in)
	})
}

func (e *env) release(task string) error {
	return e.tx(func(tx pgx.Tx) error {
		if _, err := tx.Exec(context.Background(), `SELECT 1 FROM tasks WHERE id = $1 FOR UPDATE`, task); err != nil {
			return err
		}
		if err := ReleaseTask(context.Background(), tx, task, false); err != nil {
			return err
		}
		_, err := tx.Exec(context.Background(), `DELETE FROM tasks WHERE id = $1`, task)
		return err
	})
}

func (e *env) posten(order, item string) string {
	return e.id(`SELECT result FROM tooling_order_items WHERE order_id = $1 AND item_id = $2`, order, item)
}

func (e *env) service() string {
	id := e.id(`INSERT INTO business_partners (name, is_sharpening_service) VALUES ('Schärfdienst ' || gen_random_uuid(), true) RETURNING id::text`)
	e.t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM business_partners WHERE id = $1`, id) })
	return id
}

func TestOrderInternal(t *testing.T) {
	e := newEnv(t)
	a, b, c := e.item(NewItem{Status: Waiting}), e.item(NewItem{}), e.item(NewItem{Status: Waiting})
	o, task := e.mustOrder(OrderInput{At: ago(3)}, a, b, c)
	for _, id := range []string{a, b, c} {
		e.wantStatus(id, SharpInt)
	}
	if err := e.result(ResultInput{OrderID: o, ItemID: a, Expect: e.last(a), Result: ResSharpened, Size: ptr(80)}); err != nil {
		t.Fatal(err)
	}
	e.wantStatus(a, Stock)
	if err := e.result(ResultInput{OrderID: o, ItemID: b, Expect: e.last(b), Result: ResBlunt}); !refused(err) {
		t.Fatalf("ohne Grund: %v", err)
	}
	if err := e.result(ResultInput{OrderID: o, ItemID: b, Expect: e.last(b), Result: ResBlunt, Note: "Zahn fehlt"}); err != nil {
		t.Fatal(err)
	}
	e.wantStatus(b, Waiting)
	if err := e.result(ResultInput{OrderID: o, ItemID: c, Expect: e.last(c), Result: ResRetired, ReasonID: e.retire, Propose: true}); err != nil {
		t.Fatal(err)
	}
	e.wantStatus(c, Proposed)
	if e.posten(o, a) != ResSharpened || e.posten(o, b) != ResBlunt || e.posten(o, c) != ResBlunt {
		t.Fatalf("Posten %s %s %s", e.posten(o, a), e.posten(o, b), e.posten(o, c))
	}
	if n := e.id(`SELECT sharpen_count::text || ' ' || last_size::float8 FROM tooling_items WHERE id = $1`, a); n != "1 80" {
		t.Fatalf("Zähler und Maß: %s", n)
	}
	// Alle Ergebnisse da: Die Aufgabe schließt die Person selbst (Zeit, Material)
	if s := e.id(`SELECT status::text FROM tasks WHERE id = $1`, task); s != "open" {
		t.Fatalf("Aufgabe %s", s)
	}
}

func TestOrderExternal(t *testing.T) {
	e := newEnv(t)
	p := e.service()
	a, b, c := e.item(NewItem{Status: Waiting}), e.item(NewItem{Status: Waiting}), e.item(NewItem{Status: Waiting})
	if _, _, err := e.order(OrderInput{External: true}, a); !refused(err) {
		t.Fatalf("ohne Schärfdienst: %v", err)
	}
	early := ago(48)
	if _, _, err := e.order(OrderInput{External: true, PartnerID: p, ExpectedOn: &early}, a); !refused(err) {
		t.Fatalf("Rückkehr vor dem Versand: %v", err)
	}
	o, _ := e.mustOrder(OrderInput{External: true, PartnerID: p, At: ago(5)}, a, b, c)
	e.wantStatus(a, SharpExt)
	if err := e.result(ResultInput{OrderID: o, ItemID: a, Expect: e.last(a), Result: ResSharpened, Cost: ptr(12.5)}); err != nil {
		t.Fatal(err)
	}
	if err := e.result(ResultInput{OrderID: o, ItemID: b, Expect: e.last(b), Result: ResRetired, ReasonID: e.retire, Cost: ptr(3)}); err != nil {
		t.Fatal(err)
	}
	// Ausmustern in der Akte (nicht über den Auftrag) schließt den Posten genauso, mit Schärfdienst
	last := e.last(c)
	if err := e.tx(func(tx pgx.Tx) error {
		return Retire(context.Background(), tx, RetireInput{ItemID: c, Expect: last, ReasonID: e.retire, At: time.Now(), By: e.user})
	}); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{a: "sharpened true 12.50", b: "retire true 3.00", c: "retire true –"} {
		if got := e.id(`SELECT action || ' ' || external || ' ' || COALESCE(cost::text, '–') FROM tooling_events WHERE id = $1 AND partner_id = $2`, e.last(id), p); got != want {
			t.Errorf("Schritt %q, erwartet %q", got, want)
		}
	}
	if n := e.id(`SELECT COUNT(*)::text FROM tooling_order_items WHERE order_id = $1 AND result = 'open'`, o); n != "0" {
		t.Fatalf("%s offene Posten", n)
	}
}

func TestOrderProposeRefusedWhileAway(t *testing.T) {
	e := newEnv(t)
	a := e.item(NewItem{Status: Waiting})
	e.mustOrder(OrderInput{}, a)
	last := e.last(a)
	if err := e.tx(func(tx pgx.Tx) error {
		return Propose(context.Background(), tx, RetireInput{ItemID: a, Expect: last, ReasonID: e.retire, At: time.Now(), By: e.user})
	}); !refused(err) {
		t.Fatalf("Vorschlag beim Schärfen: %v", err)
	}
	e.wantStatus(a, SharpInt)
	if err := e.tx(func(tx pgx.Tx) error { _, err := Delete(context.Background(), tx, a, e.user); return err }); !refused(err) {
		t.Fatalf("Löschen beim Schärfen: %v", err)
	}
}

func TestOrderUndo(t *testing.T) {
	e := newEnv(t)
	a, b := e.item(NewItem{Status: Waiting}), e.item(NewItem{})
	o, task := e.mustOrder(OrderInput{At: ago(2)}, a, b)
	if err := e.result(ResultInput{OrderID: o, ItemID: a, Expect: e.last(a), Result: ResSharpened}); err != nil {
		t.Fatal(err)
	}
	if err := e.undo(a, false); err != nil { // Ergebnis zurück
		t.Fatal(err)
	}
	e.wantStatus(a, SharpInt)
	if e.posten(o, a) != ResOpen {
		t.Fatal("Posten nicht wieder offen")
	}
	if err := e.undo(a, false); err != nil { // Beginn zurück
		t.Fatal(err)
	}
	e.wantStatus(a, Waiting)
	if s := e.id(`SELECT status::text FROM tasks WHERE id = $1`, task); s != "open" {
		t.Fatalf("Aufgabe %s, obwohl noch ein Werkzeug im Auftrag ist", s)
	}
	if err := e.undo(b, false); err != nil {
		t.Fatal(err)
	}
	e.wantStatus(b, Stock)
	if s := e.id(`SELECT t.status::text || ' ' || (o.cancelled_at IS NOT NULL) FROM tasks t JOIN tooling_orders o ON o.task_id = t.id WHERE t.id = $1`, task); s != "resolved true" {
		t.Fatalf("Aufgabe und Auftrag: %s", s)
	}
	// Danach geht es mit einem neuen Auftrag weiter
	e.mustOrder(OrderInput{}, a, b)
}

func TestOrderTaskDeleted(t *testing.T) {
	e := newEnv(t)
	a, b := e.item(NewItem{Status: Waiting}), e.item(NewItem{})
	o, task := e.mustOrder(OrderInput{At: ago(2)}, a, b)
	if err := e.result(ResultInput{OrderID: o, ItemID: a, Expect: e.last(a), Result: ResSharpened}); err != nil {
		t.Fatal(err)
	}
	if err := e.release(task); err != nil {
		t.Fatal(err)
	}
	e.wantStatus(a, Stock) // gebuchtes Ergebnis bleibt
	e.wantStatus(b, Waiting)
	if e.posten(o, b) != ResCancelled || e.id(`SELECT (cancelled_at IS NOT NULL)::text FROM tooling_orders WHERE id = $1`, o) != "true" {
		t.Fatal("Auftrag nicht aufgehoben")
	}
	for _, id := range []string{a, b} { // sonst hinge das Werkzeug in einem Auftrag ohne Aufgabe
		if err := e.undo(id, true); !refused(err) {
			t.Fatalf("Zurücknehmen nach dem Löschen: %v", err)
		}
	}
	e.wantStatus(a, Stock)
}

func TestOrderStale(t *testing.T) {
	e := newEnv(t)
	a := e.item(NewItem{Status: Waiting})
	o, _ := e.mustOrder(OrderInput{}, a)
	last := e.last(a)
	if err := e.result(ResultInput{OrderID: o, ItemID: a, Expect: last, Result: ResSharpened}); err != nil {
		t.Fatal(err)
	}
	if err := e.result(ResultInput{OrderID: o, ItemID: a, Expect: last, Result: ResSharpened}); !errors.Is(err, ErrStale) {
		t.Fatalf("zweites Mal: %v", err)
	}
	if err := e.result(ResultInput{OrderID: o, ItemID: a, Expect: e.last(a), Result: ResSharpened}); !errors.Is(err, ErrStale) {
		t.Fatalf("nicht mehr im Auftrag: %v", err)
	}
	b := e.item(NewItem{KindID: e.other})
	if _, _, err := e.order(OrderInput{}, b); !refused(err) {
		t.Fatalf("Art ohne Schärfen: %v", err)
	}
	e.mustChange(ChangeInput{In: a, At: time.Now()})
	if _, _, err := e.order(OrderInput{}, a); !refused(err) {
		t.Fatalf("eingebaut: %v", err)
	}
}

// race führt beide Buchungen gleichzeitig aus.
func race(fns ...func() error) []error {
	errs := make([]error, len(fns))
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i, fn := range fns {
		wg.Add(1)
		go func() { defer wg.Done(); <-start; errs[i] = fn() }()
	}
	close(start)
	wg.Wait()
	return errs
}

func (e *env) clean(errs []error) {
	e.t.Helper()
	for _, err := range errs {
		if err != nil && !refused(err) {
			e.t.Fatalf("unerwarteter Fehler: %v", err)
		}
	}
}

func TestOrderConcurrent(t *testing.T) {
	e := newEnv(t)
	for range 15 {
		// derselbe Bestand in zwei Aufträgen: genau einer gewinnt
		a, b := e.item(NewItem{Status: Waiting}), e.item(NewItem{Status: Waiting})
		var o [2]string
		var task [2]string
		errs := race(func() (err error) { o[0], task[0], err = e.order(OrderInput{}, a, b); return },
			func() (err error) { o[1], task[1], err = e.order(OrderInput{}, b, a); return })
		e.clean(errs)
		if (errs[0] == nil) == (errs[1] == nil) {
			t.Fatalf("Aufträge: %v / %v", errs[0], errs[1])
		}
		w := 0
		if errs[0] != nil {
			w = 1
		}
		// Ergebnis gegen Löschen der Aufgabe: nie bleibt ein Werkzeug in einem Auftrag ohne Aufgabe
		la := e.last(a)
		errs = race(func() error { return e.result(ResultInput{OrderID: o[w], ItemID: a, Expect: la, Result: ResSharpened}) },
			func() error { return e.release(task[w]) })
		e.clean(errs)
		if errs[1] != nil {
			t.Fatalf("Löschen: %v", errs[1])
		}
		if s := e.status(a); s != Stock && s != Waiting {
			t.Fatalf("Werkzeug hängt: %s", s)
		}
		e.wantStatus(b, Waiting)

		// beide Beginne gleichzeitig zurück: Der Auftrag endet, die Aufgabe ist zu
		_, tk := e.mustOrder(OrderInput{}, a, b)
		e.clean(race(func() error { return e.undo(a, false) }, func() error { return e.undo(b, false) }))
		if s := e.id(`SELECT status::text FROM tasks WHERE id = $1`, tk); s != "resolved" {
			t.Fatalf("Aufgabe %s nach dem Zurücknehmen beider", s)
		}

		// Zurücknehmen eines Ergebnisses gegen Löschen der Aufgabe
		o2, tk2 := e.mustOrder(OrderInput{}, a)
		if err := e.result(ResultInput{OrderID: o2, ItemID: a, Expect: e.last(a), Result: ResSharpened}); err != nil {
			t.Fatal(err)
		}
		e.clean(race(func() error { return e.undo(a, false) }, func() error { return e.release(tk2) }))
		if s := e.status(a); s != Stock && s != Waiting {
			t.Fatalf("Werkzeug hängt: %s", s)
		}
	}
}
