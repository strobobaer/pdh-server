//go:build integration

// Board per Ziehen: Kennzeichen der Karten gegen die Labor-Datenbank (Abteilungen).
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run WorkBoardMoveFlags ./internal/web/
package web

import (
	"net/http/httptest"
	"testing"

	"pdh/internal/core/infrastructure"
	"pdh/internal/core/users"
)

func TestWorkBoardMoveFlagsDepartments(t *testing.T) {
	e := newWorkMoveEnv(t)
	t.Chdir("../..")
	e.h.infra = infrastructure.NewService(infrastructure.NewRepository(e.pool)) // Anlagenbaum des Boards
	da, db := e.dept("wmA"), e.dept("wmB")
	ia, ib := e.infra("wmIA", da, ""), e.infra("wmIB", db, "")
	// nur in Abteilung A ohne Abfrage verschieben
	chef := e.user("wmc", "worker", false)
	e.grant(chef, "tickets.edit", "", true)
	e.grant(chef, permWorkBoardMove, da, true)
	e.warm()
	t.Cleanup(func() { e.exec(`DELETE FROM user_permissions WHERE user_id = $1::uuid`, chef) })
	chefU := &users.User{ID: chef, Role: "worker", Username: "wmc"}

	inA := e.ticket("Brett A", "open", e.other)
	inB := e.ticket("Brett B", "open", e.other)
	mine := e.ticket("Brett eigen", "in_progress", e.worker)
	e.exec(`UPDATE tickets SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, inA, ia)
	e.exec(`UPDATE tickets SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, inB, ib)

	// Karten wie vom Board (die Sichtbarkeit je Abteilung prüft workOpenCards; hier zählt
	// nur, wer welche sichtbare Karte ziehen darf)
	cards := func(u *users.User) (workArea, map[string]workCard) {
		req := withUser(httptest.NewRequest("GET", "/tickets?tab=board", nil), u)
		a := workArea{Kind: workKinds["ticket"], Board: []workCol{{workStatus: workKinds["ticket"].Flow[0],
			Cards: []workCard{{ID: inA}, {ID: inB}, {ID: mine, Mine: u.ID == e.worker}}}}}
		e.h.workBoardMoveFlags(req, &a)
		out := map[string]workCard{}
		for _, col := range a.Board {
			for _, c := range col.Cards {
				out[c.ID] = c
			}
		}
		return a, out
	}

	// das Board selbst baut ohne Fehler und setzt die Kennzeichen
	if a := e.h.buildWorkArea(withUser(httptest.NewRequest("GET", "/tickets?tab=board", nil), e.workerU), workKinds["ticket"], ""); !a.MoveOK || a.CanMoveAll {
		t.Errorf("Board ohne Recht: MoveOK=%v CanMoveAll=%v", a.MoveOK, a.CanMoveAll)
	}

	// Recht überall: jede Karte sofort
	a, got := cards(e.bossU)
	if !a.MoveOK || !a.CanMoveAll || a.MoveLimited {
		t.Fatalf("Chef überall: MoveOK=%v CanMoveAll=%v MoveLimited=%v", a.MoveOK, a.CanMoveAll, a.MoveLimited)
	}
	for _, id := range []string{inA, inB, mine} {
		if c := got[id]; !c.MoveDirect || !c.Movable {
			t.Errorf("Chef überall: Karte %s %+v", id, c)
		}
	}

	// Recht nur in Abteilung A: A sofort, B nicht ziehbar (fremd), Kästchen-Leiste da
	a, got = cards(chefU)
	if !a.CanMoveAll || !a.MoveLimited {
		t.Fatalf("Recht in Abteilung A: CanMoveAll=%v MoveLimited=%v", a.CanMoveAll, a.MoveLimited)
	}
	if c := got[inA]; !c.MoveDirect || !c.Movable {
		t.Errorf("Abteilung A: %+v", c)
	}
	if c := got[inB]; c.MoveDirect || c.Movable {
		t.Errorf("Abteilung B ziehbar: %+v", c)
	}

	// ohne Recht: nur der eigene Vorgang, über den Assistenten
	a, got = cards(e.workerU)
	if !a.MoveOK || a.CanMoveAll {
		t.Fatalf("ohne Recht: MoveOK=%v CanMoveAll=%v", a.MoveOK, a.CanMoveAll)
	}
	if c := got[mine]; !c.Movable || c.MoveDirect {
		t.Errorf("eigener Vorgang: %+v", c)
	}
	for _, id := range []string{inA, inB} {
		if c := got[id]; c.Movable {
			t.Errorf("fremder Vorgang ziehbar: %+v", c)
		}
	}
}
