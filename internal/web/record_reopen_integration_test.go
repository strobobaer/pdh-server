//go:build integration

package web

import (
	"context"
	"net/http"
	"testing"
	"time"

	"pdh/internal/core/users"
	"pdh/internal/modules/maintenance"
)

// Wartung „Wieder öffnen“ (Festlegung 4): der erneute Abschluss eines wieder geöffneten
// Auftrags plant nicht neu – next_due_at des Plans bleibt, es entsteht kein weiterer Auftrag.
func TestReopenMaintenanceNoReschedule(t *testing.T) {
	f := newSetupFx(t)
	ctx := context.Background()
	uid, infra := f.user(), f.infra("WR")
	repo := maintenance.NewRepository(f.pool)
	svc := maintenance.NewService(repo)
	planID, err := svc.CreatePlan(ctx, &maintenance.PlanInput{Name: "Reopen " + f.sfx, InfrastructureID: infra,
		IntervalUnit: maintenance.UnitWeek, IntervalCount: 1, NextDueAt: time.Now().Format("2006-01-02"), EstimatedMin: 10}, uid)
	f.must(err)
	t.Cleanup(func() {
		c := context.Background()
		f.pool.Exec(c, `DELETE FROM record_history WHERE ref_id IN (SELECT id FROM maintenance_tasks WHERE plan_id = $1::uuid)`, planID)
		f.pool.Exec(c, `DELETE FROM maintenance_task_actions WHERE task_id IN (SELECT id FROM maintenance_tasks WHERE plan_id = $1::uuid)`, planID)
		f.pool.Exec(c, `DELETE FROM maintenance_task_steps WHERE task_id IN (SELECT id FROM maintenance_tasks WHERE plan_id = $1::uuid)`, planID)
		f.pool.Exec(c, `DELETE FROM maintenance_visits WHERE plan_id = $1::uuid`, planID)
		f.pool.Exec(c, `DELETE FROM maintenance_tasks WHERE plan_id = $1::uuid`, planID)
		f.pool.Exec(c, `DELETE FROM maintenance_plans WHERE id = $1::uuid`, planID)
	})
	openTask := func() string {
		ts, err := repo.FindTasks(ctx, maintenance.TaskFilter{PlanID: planID, Open: true})
		f.must(err)
		if len(ts) != 1 {
			t.Fatalf("%d offene Aufträge, erwartet 1", len(ts))
		}
		return ts[0].ID
	}
	complete := func(id string) {
		_, err := svc.AddAction(ctx, id, "Geprüft", uid)
		f.must(err)
		f.must(svc.Complete(ctx, id, uid, &maintenance.CompleteTaskInput{NoPartsNeeded: true}))
	}
	// Stand des Plans: nächster Termin, letzte Durchführung (setzt nur ScheduleNext), Aufträge
	planState := func() (next, last time.Time, tasks int) {
		f.must(f.pool.QueryRow(ctx, `SELECT next_due_at, COALESCE(last_executed_at, 'epoch'), (SELECT count(*) FROM maintenance_tasks WHERE plan_id = $1::uuid)
			FROM maintenance_plans WHERE id = $1::uuid`, planID).Scan(&next, &last, &tasks))
		return
	}

	first := openTask()
	complete(first) // erster Abschluss: Folgetermin und Folgeauftrag
	next1, last1, n1 := planState()
	if n1 != 2 {
		t.Fatalf("nach dem ersten Abschluss %d Aufträge, erwartet 2", n1)
	}
	f.must2(f.pool.Exec(ctx, `UPDATE maintenance_tasks SET archived_at = now() WHERE id = $1::uuid`, first))

	u := &users.User{ID: uid, FirstName: "Rita", Role: "technician", Active: true}
	if w, out := reopenCall(t, f.h, u, http.MethodPost, "maintenance_task", first, reopenForm("open", "open", "Protokoll fehlte")); !out.Success {
		t.Fatalf("Wieder öffnen: %d %+v", w.Code, out)
	}
	var reopened bool
	var status string
	f.must(f.pool.QueryRow(ctx, `SELECT status::text, reopened FROM maintenance_tasks WHERE id = $1::uuid`, first).Scan(&status, &reopened))
	if status != "open" || !reopened {
		t.Fatalf("nach Wieder öffnen: %s reopened=%v", status, reopened)
	}

	time.Sleep(20 * time.Millisecond) // last_executed_at = NOW() wäre sonst womöglich gleich
	complete(first)                   // erneuter Abschluss: keine Folgeplanung
	next2, last2, n2 := planState()
	if !next2.Equal(next1) || !last2.Equal(last1) || n2 != n1 {
		t.Fatalf("erneuter Abschluss plant neu: next_due_at %v → %v, letzte Durchführung %v → %v, Aufträge %d → %d", next1, next2, last1, last2, n1, n2)
	}
	// auch Überspringen eines wieder geöffneten Auftrags plant nicht neu
	if next, err := svc.TaskSkipped(ctx, first, uid); err != nil || next != nil {
		t.Fatalf("Überspringen: %v %v", next, err)
	}
}
