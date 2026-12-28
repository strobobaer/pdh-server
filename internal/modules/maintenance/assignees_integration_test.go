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
	in.AssignedTo, in.Assignees = nil, list // ohne widersprechende Einzelangabe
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

func (e *jpEnv) active(user string, on bool) {
	e.t.Helper()
	_, err := e.repo.db.Exec(e.ctx, `UPDATE users SET active = $2 WHERE id = $1::uuid`, user, on)
	e.must(err)
}

// Inzwischen inaktive Personen halten das Kopieren nicht auf: die Hauptperson bleibt, weitere kommen nur aktiv mit.
func TestDuplicatePlanWithInactive(t *testing.T) {
	e := jpNew(t)
	for _, c := range []struct{ off, want string }{{e.userA, "B"}, {e.userB, "B,A"}} {
		src := e.duePlan(e.userB, e.userA)
		e.active(c.off, false)
		id, err := e.svc.DuplicatePlan(e.ctx, src, e.userB)
		if err != nil {
			t.Fatalf("Kopie: %v", err)
		}
		if got := e.people(assignees.MaintPlan, id); got != c.want {
			t.Errorf("Kopie: %s, erwartet %s", got, c.want)
		}
		e.active(c.off, true)
	}
}

// Ausdrücklich gewählte inaktive Personen nimmt ein neuer Plan nicht an, auch nicht als Hauptperson.
func TestCreatePlanRefusesInactive(t *testing.T) {
	e := jpNew(t)
	e.active(e.userB, false)
	for _, list := range []assignees.IDs{{e.userB}, {e.userB, e.userA}, {e.userA, e.userB}} {
		in := e.input(UnitMonth, 1, time.Now())
		in.AssignedTo, in.Assignees = nil, list
		if id, err := e.svc.CreatePlan(e.ctx, in, e.userA); !IsInputError(err) {
			t.Errorf("inaktive Person angenommen: %s %v", id, err)
		}
	}
}

// Von Hand besetzter Termin: genau diese Person, keine weiteren aus dem Plan.
func TestVisitStaffedByHandNoOthers(t *testing.T) {
	for _, hand := range []bool{true, false} {
		e := jpNew(t)
		in := e.input(UnitMonth, 1, vday(2027, 2, 15))
		in.AssignedTo, in.Assignees = nil, assignees.IDs{e.userA, e.userB}
		lead := 5
		in.LeadWorkdays = &lead
		plan, err := e.svc.CreatePlan(e.ctx, in, e.userA)
		e.must(err)
		_, err = e.repo.db.Exec(e.ctx, `INSERT INTO maintenance_visits (plan_id, calc_day, day, assigned_to, staff_manual) VALUES ($1::uuid, '2027-02-15', '2027-02-15', $2::uuid, $3)`, plan, e.userA, hand)
		e.must(err)
		_, err = e.repo.EnsurePlanTasksAt(e.ctx, at(2027, 2, 8, 0, 30))
		e.must(err)
		want := map[bool]string{true: "A", false: "A,B"}[hand]
		if ts := e.openTasks(plan); len(ts) != 1 || e.people(assignees.Maintenance, ts[0].ID) != want {
			t.Fatalf("von Hand %v: %+v", hand, ts)
		}
	}
}

// Schnittstelle: widersprechen sich assigned_to und assignees, entscheidet der gespeicherte Stand.
func TestPlanSingleAgainstList(t *testing.T) {
	e := jpNew(t)
	str := func(s string) *string { return &s }
	for _, c := range []struct {
		name, want string
		single     *string
		list       assignees.IDs
	}{
		{"gelesene Liste, neue Hauptperson", "B", str(e.userB), assignees.IDs{e.userA, e.userB}},
		{"unveränderte Hauptperson, neue Liste", "B,A", str(e.userA), assignees.IDs{e.userB, e.userA}},
		{"Hauptperson geleert", "B", str(""), assignees.IDs{e.userA, e.userB}},
		{"nur Liste", "B,A", nil, assignees.IDs{e.userB, e.userA}},
	} {
		plan := e.duePlan(e.userA, e.userB)
		in := e.input(UnitMonth, 1, time.Now())
		in.AssignedTo, in.Assignees = c.single, c.list
		e.must(e.svc.UpdatePlan(e.ctx, plan, in, e.userA))
		p, err := e.repo.GetPlan(e.ctx, plan)
		e.must(err)
		if got := e.people(assignees.MaintPlan, plan); got != c.want || p.AssignedTo == nil || *p.AssignedTo != p.Assignees[0].ID {
			t.Errorf("%s: %s, erwartet %s", c.name, got, c.want)
		}
	}
	// beim Anlegen gibt es keinen Stand: die Einzelangabe ist die Hauptperson, die Liste folgt
	in := e.input(UnitMonth, 1, time.Now())
	in.AssignedTo, in.Assignees = str(e.userB), assignees.IDs{e.userA}
	id, err := e.svc.CreatePlan(e.ctx, in, e.userA)
	e.must(err)
	if got := e.people(assignees.MaintPlan, id); got != "B,A" {
		t.Errorf("neuer Plan: %s", got)
	}
	task, err := e.svc.CreateTask(e.ctx, &CreateTaskInput{Title: "zz", InfrastructureID: e.infra, AssignedTo: str(e.userB), Assignees: assignees.IDs{e.userA}}, e.userA)
	e.must(err)
	if got := e.people(assignees.Maintenance, task.ID); got != "B,A" {
		t.Errorf("neuer Auftrag: %s", got)
	}
}
