//go:build integration

package maintenance

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"pdh/internal/core/assignees"
)

func (e *jpEnv) people(refType, id string) string {
	e.t.Helper()
	ids, err := assignees.List(e.ctx, e.repo.db, refType, id)
	e.must(err)
	return strings.NewReplacer(e.userA, "A", e.userB, "B").Replace(strings.Join(ids, ","))
}

func (e *jpEnv) duePlan(list ...string) string {
	e.t.Helper()
	in := e.input(UnitMonth, 1, time.Now())
	in.Assignees = list
	id, err := e.svc.CreatePlan(e.ctx, in, e.userA)
	e.must(err)
	return id
}

// Der Plan ist die Vorgabe: neue Aufträge bekommen alle Zuständigen, offene folgen einer
// Änderung – außer ihre Besetzung wurde von Hand geändert.
func TestPlanAssigneesAreDefault(t *testing.T) {
	e := jpNew(t)
	plan := e.duePlan(e.userB, e.userA)
	p, err := e.repo.GetPlan(e.ctx, plan)
	e.must(err)
	if len(p.Assignees) != 2 || p.AssignedTo == nil || *p.AssignedTo != e.userB || p.AssigneeMore != 1 {
		t.Fatalf("Plan: %+v", p)
	}
	ts := e.openTasks(plan)
	if len(ts) != 1 {
		t.Fatalf("%d Aufträge", len(ts))
	}
	task := ts[0].ID
	if got := e.people(assignees.Maintenance, task); got != "B,A" {
		t.Fatalf("neuer Auftrag: %s", got)
	}

	in := e.input(UnitMonth, 1, p.NextDueAt.Local())
	in.Assignees = assignees.IDs{e.userA}
	e.must(e.svc.UpdatePlan(e.ctx, plan, in, e.userA))
	if got := e.people(assignees.Maintenance, task); got != "A" {
		t.Fatalf("Auftrag folgt dem Plan nicht: %s", got)
	}

	_, err = e.repo.db.Exec(e.ctx, `UPDATE maintenance_tasks SET staff_manual = true WHERE id = $1::uuid`, task)
	e.must(err)
	in = e.input(UnitMonth, 1, p.NextDueAt.Local())
	in.Assignees = assignees.IDs{e.userA, e.userB}
	e.must(e.svc.UpdatePlan(e.ctx, plan, in, e.userA))
	if got := e.people(assignees.Maintenance, task); got != "A" {
		t.Fatalf("von Hand besetzter Auftrag überschrieben: %s", got)
	}
}

// Ältere Wege schicken nur assigned_to: die Hauptperson wechselt, die übrigen bleiben.
func TestPlanSinglePersonKeepsOthers(t *testing.T) {
	e := jpNew(t)
	plan := e.duePlan(e.userA, e.userB)
	in := e.input(UnitMonth, 1, time.Now())
	in.AssignedTo = nil
	e.must(e.svc.UpdatePlan(e.ctx, plan, in, e.userA))
	if got := e.people(assignees.MaintPlan, plan); got != "B" {
		t.Fatalf("nach dem Leeren rückt die nächste Person nach: %s", got)
	}
	if ts := e.openTasks(plan); len(ts) != 1 || e.people(assignees.Maintenance, ts[0].ID) != "B" {
		t.Fatalf("Auftrag: %v", ts)
	}
}

func TestDuplicatePlanKeepsAssignees(t *testing.T) {
	e := jpNew(t)
	id, err := e.svc.DuplicatePlan(e.ctx, e.duePlan(e.userB, e.userA), e.userA)
	e.must(err)
	if got := e.people(assignees.MaintPlan, id); got != "B,A" {
		t.Fatalf("Kopie: %s", got)
	}
}

// Nur mit Gruppe besetzter Termin: der Auftrag bekommt keine Person aus dem Plan.
func TestVisitOnlyGroupNoPeople(t *testing.T) {
	e := jpNew(t)
	in := e.input(UnitMonth, 1, vday(2027, 2, 15))
	in.Assignees = assignees.IDs{e.userA, e.userB}
	lead := 5
	in.LeadWorkdays = &lead
	plan, err := e.svc.CreatePlan(e.ctx, in, e.userA)
	e.must(err)
	_, err = e.repo.db.Exec(e.ctx, `INSERT INTO maintenance_visits (plan_id, calc_day, day, assigned_group_id, staff_manual) VALUES ($1::uuid, '2027-02-15', '2027-02-15', $2::uuid, true)`, plan, e.group)
	e.must(err)
	_, err = e.repo.EnsurePlanTasksAt(e.ctx, at(2027, 2, 8, 0, 30))
	e.must(err)
	ts := e.openTasks(plan)
	if len(ts) != 1 || e.people(assignees.Maintenance, ts[0].ID) != "" || ts[0].AssignedGroupID == nil {
		t.Fatalf("Auftrag: %+v", ts)
	}
}

func TestCreateTaskWithAssignees(t *testing.T) {
	e := jpNew(t)
	var in CreateTaskInput
	e.must(json.Unmarshal([]byte(`{"title":"zz","infrastructure_id":"`+e.infra+`","assignees":[{"id":"`+e.userB+`","name":"x"},"`+e.userA+`"]}`), &in))
	task, err := e.svc.CreateTask(e.ctx, &in, e.userA)
	e.must(err)
	if got := e.people(assignees.Maintenance, task.ID); got != "B,A" {
		t.Fatalf("Auftrag: %s", got)
	}
	full, err := e.svc.GetTaskByID(e.ctx, task.ID)
	e.must(err)
	if len(full.Assignees) != 2 || full.AssigneeMore != 1 {
		t.Fatalf("gelesen: %+v", full)
	}
	in.Assignees = assignees.IDs{"00000000-0000-7000-8000-000000000001"}
	if _, err := e.svc.CreateTask(e.ctx, &in, e.userA); !IsInputError(err) {
		t.Fatalf("unbekannte Person: %v", err)
	}
	ch, err := e.svc.Accept(e.ctx, task.ID, e.userA, e.userA)
	e.must(err)
	if got := e.people(assignees.Maintenance, task.ID); got != "A,B" || len(ch.Removed) != 0 {
		t.Fatalf("Annehmen: %s %+v", got, ch)
	}
}
