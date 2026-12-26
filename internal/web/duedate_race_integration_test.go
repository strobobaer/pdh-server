//go:build integration

// Zweite Prüfung: gleichzeitiges Speichern, alter Stand beim Zurücksetzen, Besetzen eines geplanten Termins.
package web

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"pdh/internal/core/duedate"
	"pdh/internal/modules/maintenance"
	"pdh/internal/modules/tasks"
	"pdh/internal/modules/tickets"
)

// race: während do speichert (mit dem vorher gelesenen Tag), legt jemand anderes den Termin auf other.
func (e *dueEnv) race(table, col, id, other string, do func()) {
	e.t.Helper()
	tx, err := e.pool.Begin(e.ctx)
	if err != nil {
		e.t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	if _, err := tx.Exec(e.ctx, `UPDATE `+table+` SET `+col+` = $2::date + time '12:00' WHERE id = $1::uuid`, id, other); err != nil {
		e.t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		do()
	}()
	select {
	case <-done:
	case <-time.After(1500 * time.Millisecond): // wartet auf die Zeilensperre
	}
	if err := tx.Commit(e.ctx); err != nil {
		e.t.Fatal(err)
	}
	<-done
}

// Ein unverändert mitgeschickter Tag überschreibt keinen inzwischen gespeicherten.
func TestDueDateUnchangedDoesNotOverwrite(t *testing.T) {
	e := newDueEnv(t)
	shown := dueWorkday(t, e.pool, time.Now().AddDate(0, 0, 40)).Format(dayISO)
	other := dueWorkday(t, e.pool, time.Now().AddDate(0, 0, 50)).Format(dayISO)
	body := `{"due_date":"` + shown + `"}`
	check := func(what, table, col, id string) {
		t.Helper()
		var got string
		if err := e.pool.QueryRow(e.ctx, `SELECT pdh_local_day(`+col+`)::text FROM `+table+` WHERE id = $1::uuid`, id).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if table == "tasks" {
			got = e.due(table, id)
		}
		if got != other {
			t.Errorf("%s: %s, erwartet %s", what, got, other)
		}
	}
	run := func(what, table, col, id string, do func()) {
		t.Helper()
		e.race(table, col, id, other, do)
		check(what, table, col, id)
	}
	id := e.ticket(e.asset, shown)
	run("Ticket", "tickets", "due_date", id, func() {
		e.call(e.boss, "/t/{id}", "POST", "/t/"+id, dueJS, body, tickets.NewHandler(e.h.tickets).UpdateDueDate)
	})
	id = e.ticket(e.asset, shown)
	run("Kalender", "tickets", "due_date", id, func() {
		e.call(e.boss, "/c", "POST", "/c", dueJS, `{"kind":"ticket","id":"`+id+`","to_date":"`+shown+`"}`, e.h.CalendarMoveWeb)
	})
	task := e.task(shown)
	run("Aufgabe", "tasks", "due_date", task, func() {
		e.call(e.boss, "/a/{id}", "PUT", "/a/"+task, dueJS, `{"title":"Neu","due_date":"`+shown+`"}`, tasks.NewHandler(e.h.tasks).Update)
	})
	mt := e.wartung(shown)
	run("Wartung Formular", "maintenance_tasks", "due_date", mt, func() {
		e.call(e.boss, "/m/{id}", "POST", "/m/"+mt, dueForm, "title=Neu&priority=medium&infrastructure_id="+e.asset+"&due_date="+shown, e.h.MaintenanceTaskEditWeb)
	})
	mt = e.wartung(shown)
	run("Wartung Termin", "maintenance_tasks", "due_date", mt, func() {
		e.call(e.boss, "/m/{id}", "POST", "/m/"+mt, dueJS, body, maintenance.NewHandler(e.h.maint).UpdateDueDate)
	})
	mt = e.wartung(shown)
	run("Planer", "maintenance_tasks", "due_date", mt, func() {
		e.call(e.boss, "/p/{id}", "POST", "/p/"+mt, dueForm, "due_date="+shown, e.h.PlannerMaintSaveWeb)
	})
}

// Dasselbe am Wartungsplan („nächster Termin“).
func TestDueDatePlanUnchangedDoesNotOverwrite(t *testing.T) {
	e := newDueEnv(t)
	mh := maintenance.NewHandler(e.h.maint)
	shown := dueWorkday(t, e.pool, time.Now().AddDate(0, 0, 40)).Format(dayISO)
	other := dueWorkday(t, e.pool, time.Now().AddDate(0, 0, 50)).Format(dayISO)
	in := `{"name":"Due-Race` + e.sfx + `","type":"preventive","infrastructure_id":"` + e.asset + `","interval_unit":"month","interval_count":1,` +
		`"schedule_mode":"fixed","priority":"medium","lead_workdays":30,"next_due_at":"` + shown + `"}`
	if w := e.call(e.boss, "/plans", "POST", "/plans", dueJS, in, mh.CreatePlan); w.Code != http.StatusCreated {
		t.Fatalf("Plan: %d %s", w.Code, w.Body.String())
	}
	var plan string
	if err := e.pool.QueryRow(e.ctx, `SELECT id::text FROM maintenance_plans WHERE name = $1`, "Due-Race"+e.sfx).Scan(&plan); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM maintenance_tasks WHERE plan_id = $1::uuid`, plan)
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM maintenance_plans WHERE id = $1::uuid`, plan)
	})
	e.race("maintenance_plans", "next_due_at", plan, other, func() {
		w := e.call(e.boss, "/plans/{id}", "PUT", "/plans/"+plan, dueJS, in, mh.UpdatePlan)
		if w.Code != http.StatusOK {
			t.Errorf("speichern: %d %s", w.Code, w.Body.String())
		}
	})
	var next string
	if err := e.pool.QueryRow(e.ctx, `SELECT pdh_local_day(next_due_at)::text FROM maintenance_plans WHERE id = $1::uuid`, plan).Scan(&next); err != nil {
		t.Fatal(err)
	}
	if next != other {
		t.Errorf("nächster Termin %s, erwartet %s", next, other)
	}
}

// Zurücksetzen schreibt nie einen anderen gerechneten Tag als den angezeigten.
func TestDueDateStalePlannedDay(t *testing.T) {
	e := newDueEnv(t)
	id := e.ticket(e.asset, dueFriday)
	e.exec(`INSERT INTO due_shifts (ref_type, ref_id, planned_day, set_day, reason) VALUES ('ticket', $1::uuid, $2::date, $3::date, 'weekend')
		ON CONFLICT (ref_type, ref_id) DO UPDATE SET planned_day = excluded.planned_day, set_day = excluded.set_day, confirmed_at = NULL`,
		id, "2027-03-07", dueFriday)
	w := e.call(e.boss, "/tickets/{id}/due-shift/{action}", "POST", "/tickets/"+id+"/due-shift/reset", dueForm,
		"set="+dueFriday+"&planned="+dueSaturday, e.h.dueShiftAction(duedate.Ticket))
	if w.Code != http.StatusSeeOther || !strings.Contains(w.Header().Get("Location"), "stale=1") || e.due("tickets", id) != dueFriday {
		t.Errorf("%d %s %s", w.Code, w.Header().Get("Location"), e.due("tickets", id))
	}
}
