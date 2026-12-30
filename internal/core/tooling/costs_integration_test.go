//go:build integration

package tooling

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
)

func (e *env) costs(note string, list ...CostEntry) (n int, err error) {
	err = e.tx(func(tx pgx.Tx) error { n, err = SetCosts(context.Background(), tx, list, note, e.user); return err })
	return n, err
}

func (e *env) seenCost(event string) string {
	return e.id(`SELECT COALESCE((SELECT id::text FROM tooling_events WHERE cost_for = $1 ORDER BY seq DESC LIMIT 1), '')`, event)
}

// Die Rechnung kommt nach dem Werkzeug: Der Betrag steht am Ergebnis, der Schritt sagt wer und was vorher galt.
func TestSetCosts(t *testing.T) {
	e := newEnv(t)
	p := e.service()
	a, b := e.item(NewItem{Status: Waiting}), e.item(NewItem{Status: Waiting})
	o, _ := e.mustOrder(OrderInput{External: true, PartnerID: p, At: ago(5)}, a, b)
	for id, res := range map[string]string{a: ResSharpened, b: ResRetired} {
		if err := e.result(ResultInput{OrderID: o, ItemID: id, Expect: e.last(id), Result: res, ReasonID: e.retire}); err != nil {
			t.Fatal(err)
		}
	}
	ea, eb := e.last(a), e.last(b)
	if n, err := e.costs("Rechnung 4711", CostEntry{a, ea, "", ptr(12.5)}, CostEntry{b, eb, "", ptr(3)}); err != nil || n != 2 {
		t.Fatalf("nachtragen: %d %v", n, err)
	}
	if got := e.id(`SELECT cost::text FROM tooling_events WHERE id = $1`, ea); got != "12.50" {
		t.Fatalf("Betrag am Ergebnis: %s", got)
	}
	if got := e.id(`SELECT (before->>'cost' IS NULL) || ' ' || cost || ' ' || note || ' ' || (recorded_by = $2::uuid) FROM tooling_events WHERE cost_for = $1`, ea, e.user); got != "true 12.50 Rechnung 4711 true" {
		t.Fatalf("Schritt: %s", got)
	}
	e.wantStatus(a, Stock)
	e.wantStatus(b, Retired)
	if e.last(a) != ea || e.last(b) != eb {
		t.Fatal("Der Nachtrag gilt als letzter Schritt")
	}
	if _, err := e.costs("", CostEntry{a, ea, "", ptr(99)}); !errors.Is(err, ErrStale) {
		t.Fatalf("veralteter Stand: %v", err)
	}
	if n, err := e.costs("", CostEntry{a, ea, e.seenCost(ea), ptr(12.5)}); err != nil || n != 0 {
		t.Fatalf("unverändert: %d %v", n, err)
	}
	if n, err := e.costs("", CostEntry{a, ea, e.seenCost(ea), nil}); err != nil || n != 1 { // Betrag war falsch und ist unbekannt
		t.Fatalf("leeren: %d %v", n, err)
	}
	if _, err := e.costs("", CostEntry{a, ea, e.seenCost(ea), ptr(-1)}); !refused(err) {
		t.Fatalf("negativ: %v", err)
	}
	if _, err := e.costs("", CostEntry{b, ea, "", ptr(1)}); !errors.Is(err, ErrStale) {
		t.Fatalf("fremdes Ergebnis: %v", err)
	}
}

// Zurücknehmen geht auch nach dem Nachtrag und nimmt ihn mit; Schritte ohne Kosten lehnen ab.
func TestSetCostsUndo(t *testing.T) {
	e := newEnv(t)
	a := e.item(NewItem{Status: Waiting})
	o, _ := e.mustOrder(OrderInput{At: ago(3)}, a)
	if _, err := e.costs("", CostEntry{a, e.last(a), "", ptr(1)}); !refused(err) {
		t.Fatalf("Kosten zum Beginn: %v", err)
	}
	if err := e.result(ResultInput{OrderID: o, ItemID: a, Expect: e.last(a), Result: ResSharpened}); err != nil {
		t.Fatal(err)
	}
	ea := e.last(a)
	if _, err := e.costs("", CostEntry{a, ea, "", ptr(7)}); err != nil {
		t.Fatal(err)
	}
	if err := e.undo(a, false); err != nil {
		t.Fatal(err)
	}
	e.wantStatus(a, SharpInt)
	if n := e.id(`SELECT COUNT(*)::text FROM tooling_events WHERE item_id = $1 AND cost IS NOT NULL AND undone_at IS NULL`, a); n != "0" {
		t.Fatalf("%s gültige Beträge nach dem Zurücknehmen", n)
	}
	if _, err := e.costs("", CostEntry{a, ea, e.seenCost(ea), ptr(8)}); !errors.Is(err, ErrStale) {
		t.Fatalf("Kosten zum zurückgenommenen Ergebnis: %v", err)
	}
}

// Kommt zwischen dem Lesen und dem Buchen ein weiteres Werkzeug zurück, passt die Verteilung der Rechnung nicht mehr.
func TestCostsComplete(t *testing.T) {
	e := newEnv(t)
	a, b := e.item(NewItem{Status: Waiting}), e.item(NewItem{Status: Waiting})
	o, _ := e.mustOrder(OrderInput{External: true, PartnerID: e.service(), At: ago(5)}, a, b)
	back := func(id string) {
		if err := e.result(ResultInput{OrderID: o, ItemID: id, Expect: e.last(id), Result: ResSharpened}); err != nil {
			t.Fatal(err)
		}
	}
	check := func(list ...CostEntry) error {
		return e.tx(func(tx pgx.Tx) error { return CostsComplete(context.Background(), tx, o, list) })
	}
	back(a)
	list := []CostEntry{{a, e.last(a), "", ptr(10)}}
	if err := check(list...); err != nil {
		t.Fatalf("offenes Werkzeug stört: %v", err)
	}
	back(b)
	if err := check(list...); !errors.Is(err, ErrStale) {
		t.Fatalf("Rückkehr übersehen: %v", err)
	}
	if err := check(append(list, CostEntry{b, e.last(b), "", ptr(1)})...); err != nil {
		t.Fatalf("alle verteilt: %v", err)
	}
}
