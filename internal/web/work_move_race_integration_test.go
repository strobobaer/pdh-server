//go:build integration

// Board per Ziehen: Wettlauf mit dem normalen Abschluss und Fehler beim Zeitbuchen.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run WorkMove ./internal/web/
package web

import (
	"context"
	"errors"
	"testing"

	"pdh/internal/core/timecheck"
)

// Zwischen Lesen und Abschluss hat jemand anders den Vorgang abgeschlossen (normaler
// Abschluss, anderer Server): „Inzwischen geändert“, keine Zeit, keine Board-Maßnahme.
func TestWorkMoveFinishChangedMeanwhile(t *testing.T) {
	e := newWorkMoveEnv(t)
	infra := e.infra("WMR ", "", "")
	t.Cleanup(func() { // vor dem Löschen der Anlage (LIFO)
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM maintenance_tasks WHERE infrastructure_id = $1::uuid`, infra)
	})
	cases := []struct {
		kind, table, ref, actions, fk string
		id                            string
		closeSQL                      string
	}{
		{kind: "ticket", table: "tickets", ref: "ticket", actions: "ticket_actions", fk: "ticket_id",
			id:       e.ticket("Wettlauf zu", "open", ""),
			closeSQL: `UPDATE tickets SET status = 'resolved', archived_at = now() WHERE id = $1::uuid`},
		{kind: "fault", table: "faults", ref: "fault", actions: "fault_actions", fk: "fault_id",
			id:       e.id(`INSERT INTO faults (title, description, severity, status, created_by) VALUES ($1, '', 'low', 'detected', $2::uuid) RETURNING id::text`, "SW "+e.sfx, e.other),
			closeSQL: `UPDATE faults SET status = 'resolved', archived_at = now() WHERE id = $1::uuid`},
		{kind: "task", table: "tasks", ref: "task", actions: "task_actions", fk: "task_id",
			id:       e.id(`INSERT INTO tasks (title, status, created_by) VALUES ($1, 'open', $2::uuid) RETURNING id::text`, "AW "+e.sfx, e.other),
			closeSQL: `UPDATE tasks SET status = 'resolved', archived_at = now() WHERE id = $1::uuid`},
		{kind: "maintenance", table: "maintenance_tasks", ref: "maintenance", actions: "maintenance_task_actions", fk: "task_id",
			id:       e.id(`INSERT INTO maintenance_tasks (title, infrastructure_id, priority, status, due_date, created_by) VALUES ($1, $3::uuid, 'low', 'open', now(), $2::uuid) RETURNING id::text`, "WW "+e.sfx, e.other, infra),
			closeSQL: `UPDATE maintenance_tasks SET status = 'done', completed_at = now() WHERE id = $1::uuid`},
	}
	for _, c := range cases {
		k := workKinds[c.kind]
		rec, err := e.h.workMoveLoad(e.ctx, k, c.id)
		e.must(err)
		e.exec(c.closeSQL, c.id) // der normale Abschluss kommt dazwischen
		_, err = e.h.workMoveFinish(e.ctx, k, c.id, rec, e.boss, "Bea Boss")
		if !errors.Is(err, errWorkMoveChanged) {
			t.Errorf("%s: erwartet errWorkMoveChanged, erhalten %v", c.kind, err)
		}
		if n := e.minutes(e.boss, c.ref, c.id); n != 0 {
			t.Errorf("%s: Zeit trotz fremdem Abschluss gebucht: %d", c.kind, n)
		}
		var acts int
		e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM `+c.actions+` WHERE `+c.fk+` = $1::uuid`, c.id).Scan(&acts))
		if acts != 0 {
			t.Errorf("%s: Board-Maßnahme blieb stehen: %d", c.kind, acts)
		}
	}
	// offene Spalte dazwischen gewechselt: Abschluss ist bedingt auf den gelesenen Status
	tid := e.ticket("Wettlauf Spalte", "open", "")
	k := workKinds["ticket"]
	rec, err := e.h.workMoveLoad(e.ctx, k, tid)
	e.must(err)
	e.exec(`UPDATE tickets SET status = 'pending' WHERE id = $1::uuid`, tid)
	if _, err := e.h.workMoveFinish(e.ctx, k, tid, rec, e.boss, "Bea Boss"); !errors.Is(err, errWorkMoveChanged) {
		t.Fatalf("erwartet errWorkMoveChanged, erhalten %v", err)
	}
	if s := e.status("tickets", tid); s != "pending" {
		t.Errorf("Status %q, erwartet pending", s)
	}
	// neu gelesen geht es über die Route
	if code, m := e.post(e.bossU, "/work/ticket/"+tid+"/move", `{"status":"done"}`); code != 200 || m["closed"] != true {
		t.Fatalf("neu gelesen erledigt: %d %v", code, m)
	}
}

// Scheitert das Zeitbuchen nach dem Verschieben, meldet die Antwort es deutlich
// (kein stilles „verschoben“), einzeln wie in der Sammel-Verschiebung.
func TestWorkMoveTimeFailureReported(t *testing.T) {
	e := newWorkMoveEnv(t)
	old := workMoveBookTimeHook
	workMoveBookTimeHook = func(*Handler, context.Context, workKind, string, string, string, string, int) (timecheck.Result, error) {
		return timecheck.Result{}, errors.New("Testsperre Zeit")
	}
	t.Cleanup(func() { workMoveBookTimeHook = old })

	tid := e.ticket("Zeitfehler", "open", "")
	code, m := e.post(e.bossU, "/work/ticket/"+tid+"/move", `{"status":"pending","wait_until":"2099-01-01"}`)
	if code != 200 || m["ok"] != true || m["timeBooked"] != false || m["warning"] != workMoveTimeWarning || m["message"] != workMoveTimeWarning {
		t.Fatalf("offene Spalte: %d %v", code, m)
	}
	if s := e.status("tickets", tid); s != "pending" {
		t.Errorf("Status %q", s)
	}
	code, m = e.post(e.bossU, "/work/ticket/"+tid+"/move", `{"status":"done"}`)
	if code != 200 || m["closed"] != true || m["warning"] != workMoveTimeWarning {
		t.Fatalf("erledigt: %d %v", code, m)
	}
	if s := e.status("tickets", tid); s != "resolved" {
		t.Errorf("Status %q", s)
	}
	a, b := e.ticket("Zeit A", "open", ""), e.ticket("Zeit B", "open", "")
	code, m = e.post(e.bossU, "/work/ticket/move", `{"status":"pending","wait_until":"2099-01-01","ids":["`+a+`","`+b+`"]}`)
	if code != 200 || m["moved"] != float64(2) || m["timeFailed"] != float64(2) || m["warning"] != workMoveTimeWarning {
		t.Fatalf("Sammel: %d %v", code, m)
	}
	for _, r := range m["results"].([]any) {
		if r.(map[string]any)["warning"] != workMoveTimeWarning {
			t.Errorf("Ergebnis ohne Hinweis: %v", r)
		}
	}
	// ohne Fehler: kein Hinweis
	workMoveBookTimeHook = old
	c := e.ticket("Zeit ok", "open", "")
	if code, m := e.post(e.bossU, "/work/ticket/"+c+"/move", `{"status":"pending","wait_until":"2099-01-01"}`); code != 200 || m["warning"] != nil {
		t.Fatalf("ohne Fehler: %d %v", code, m)
	}
}
