//go:build integration

// Storno von Ausgaben und Rückgaben der Betriebsmittelausgabe (Vorgabe des Anwenders): die
// bm_issues-Zeile bleibt stehen, wird als storniert gekennzeichnet und zählt nirgends mehr.
package inventory

import (
	"context"
	"errors"
	"testing"

	"pdh/pkg/testdb"
)

type bmEnv struct {
	*lockEnv
	who, kst, kst2 string
}

// newBMEnv: Ausgabestelle e.parent (mit den Fächern n1, n2), Rücknahme-Artikel zu 1,99.
func newBMEnv(t *testing.T) *bmEnv {
	t.Helper()
	e := &bmEnv{lockEnv: newLockEnv(t)}
	e.who = e.person(t, "bmstorno")
	e.kst = e.text(t, `INSERT INTO cost_centers (number, name, created_by) VALUES ('S' || substr(gen_random_uuid()::text, 1, 12), 'BM Storno', $1::uuid) RETURNING id::text`, e.uid)
	e.kst2 = e.text(t, `INSERT INTO cost_centers (number, name, created_by) VALUES ('S' || substr(gen_random_uuid()::text, 1, 12), 'BM Storno 2', $1::uuid) RETURNING id::text`, e.uid)
	ctx := context.Background()
	for _, q := range []struct{ sql, id string }{
		{`UPDATE storage_nodes SET issue_point = true WHERE id = $1::uuid`, e.parent},
		{`UPDATE spare_parts SET returnable = true, price = 1.99 WHERE id = $1::uuid`, e.part},
	} {
		if _, err := e.pool.Exec(ctx, q.sql, q.id); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		bg := context.Background()
		_ = testdb.PurgeStock(bg, e.pool, testdb.Scope{Parts: []string{e.part}})
		_, _ = e.pool.Exec(bg, `DELETE FROM cost_centers WHERE id = ANY($1::uuid[])`, []string{e.kst, e.kst2})
	})
	return e
}

func (e *bmEnv) bm(t *testing.T, kind BMKind, qty float64, kst string) BMResult {
	t.Helper()
	it := BMItem{PartID: e.part, NodeID: e.parent, Qty: qty}
	tg := BMTarget{PersonID: e.who}
	if kind == BMIssue {
		tg.CostCenterID = kst
	} else {
		it.CostCenterID = kst
	}
	res, err := e.svc.BMBook(context.Background(), kind, []BMItem{it}, tg, e.uid, nil)
	if err != nil {
		t.Fatal(err)
	}
	if kind == BMIssue {
		e.asOld(t)
	}
	return res[0]
}

// open: offene Menge und Kosten der Person nach den gültigen Zeilen.
func (e *bmEnv) open(t *testing.T) (qty, cost float64) {
	t.Helper()
	if err := e.pool.QueryRow(context.Background(), `SELECT COALESCE(SUM(CASE kind WHEN 'issue' THEN qty ELSE -qty END), 0)::float8,
		COALESCE(SUM(cost), 0)::float8 FROM bm_issues_valid WHERE person_id = $1::uuid`, e.who).Scan(&qty, &cost); err != nil {
		t.Fatal(err)
	}
	return
}

func (e *bmEnv) wantOpen(t *testing.T, name string, qty, cost float64) {
	t.Helper()
	q, c := e.open(t)
	if q != qty || c != cost {
		t.Errorf("%s: offen %v / %v, erwartet %v / %v", name, q, c, qty, cost)
	}
}

func (e *bmEnv) storno(id string) ([]*StockMovement, error) {
	return e.svc.Storno(context.Background(), id, "Falsch gebucht", e.uid, StornoOpts{})
}

func TestBMStornoIssue(t *testing.T) {
	e := newBMEnv(t)
	e.put(t, e.part, e.n1, 5)
	out := e.bm(t, BMIssue, 2, e.kst)
	moves, err := e.storno(out.Move.ID)
	if err != nil {
		t.Fatal(err)
	}
	e.wantStock(t, "nach dem Storno", e.part, e.n1, 5)
	e.wantOpen(t, "nach dem Storno", 0, 0)
	// die Zeile bleibt stehen und nennt die Gegenbuchung
	if got := e.text(t, `SELECT storno_movement_id::text FROM bm_issues WHERE movement_id = $1::uuid`, out.Move.ID); got != moves[0].ID {
		t.Errorf("Kennzeichen: %s, erwartet %s", got, moves[0].ID)
	}
	if _, err := e.storno(out.Move.ID); !errors.Is(err, ErrAlreadyStorniert) {
		t.Errorf("zweites Storno: %v", err)
	}
	// eine stornierte Ausgabe lässt sich nicht zurückgeben
	it := BMItem{PartID: e.part, NodeID: e.parent, Qty: 1, CostCenterID: e.kst}
	if _, err := e.svc.BMBook(context.Background(), BMReturn, []BMItem{it}, BMTarget{PersonID: e.who}, e.uid, nil); err == nil {
		t.Error("Rückgabe nach dem Storno der Ausgabe angenommen")
	}
}

func TestBMStornoReturnedIssue(t *testing.T) {
	e := newBMEnv(t)
	e.put(t, e.part, e.n1, 5)
	out := e.bm(t, BMIssue, 2, e.kst)
	ret := e.bm(t, BMReturn, 1, e.kst)
	// eine Ausgabe auf eine andere Kostenstelle deckt die Rückgabe nicht
	e.bm(t, BMIssue, 2, e.kst2)
	if _, err := e.storno(out.Move.ID); !errors.Is(err, ErrStornoBMReturned) {
		t.Fatalf("Storno trotz Rückgabe: %v", err)
	}
	e.wantStock(t, "nach der Ablehnung", e.part, e.n1, 2)
	e.wantOpen(t, "nach der Ablehnung", 3, 5.97)
	// erst die Rückgabe, dann die Ausgabe
	if _, err := e.storno(ret.Move.ID); err != nil {
		t.Fatal(err)
	}
	e.wantOpen(t, "Rückgabe storniert", 4, 7.96)
	e.wantStock(t, "Rückgabe storniert", e.part, e.n1, 1)
	if _, err := e.storno(out.Move.ID); err != nil {
		t.Fatal(err)
	}
	e.wantOpen(t, "Ausgabe storniert", 2, 3.98)
}

// Eine auf zwei Orte verteilte Ausgabe: nur der Anteil der stornierten Bewegung entfällt, und die
// Rückgabe des Rests schreibt genau dessen Kosten gut (Rundung: 5,97 = 2,99 + 2,98).
func TestBMStornoSplitRounding(t *testing.T) {
	for _, first := range []bool{true, false} {
		e := newBMEnv(t)
		e.put(t, e.part, e.n1, 1.5)
		e.put(t, e.part, e.n2, 1.5)
		out := e.bm(t, BMIssue, 3, e.kst)
		if len(out.More) != 1 {
			t.Fatalf("erwartet zwei Bewegungen, %d weitere", len(out.More))
		}
		drop, keep := out.Move, out.More[0]
		if !first {
			drop, keep = keep, drop
		}
		var rest float64
		if err := e.pool.QueryRow(context.Background(), `SELECT cost::float8 FROM bm_issues WHERE movement_id = $1::uuid`, keep.ID).Scan(&rest); err != nil {
			t.Fatal(err)
		}
		if _, err := e.storno(drop.ID); err != nil {
			t.Fatal(err)
		}
		e.wantOpen(t, "nach dem Storno eines Anteils", 1.5, rest)
		e.bm(t, BMReturn, 1.5, e.kst)
		e.wantOpen(t, "nach der Rückgabe des Rests", 0, 0)
	}
}

// asOld macht aus den Ausgaben des Teils solche von vor dem Rückgabedatum (0.82.413): Kosten bei der
// Ausgabe, keine Leihe. Alte Ausgaben behalten so ihre Gutschrift – das prüfen diese Tests.
func (e *bmEnv) asOld(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	if err := testdb.ExecFrozen(ctx, e.pool, `UPDATE bm_issues SET cost = ROUND(qty * unit_price, 2)
		WHERE part_id = $1::uuid AND kind = 'issue' AND movement_id IN (SELECT movement_id FROM bm_loans)`, e.part); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(ctx, `DELETE FROM bm_loans WHERE movement_id IN (SELECT movement_id FROM bm_issues WHERE part_id = $1::uuid)`, e.part); err != nil {
		t.Fatal(err)
	}
}
