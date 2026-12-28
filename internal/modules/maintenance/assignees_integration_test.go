//go:build integration

package maintenance

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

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
		e.must(pgx.BeginFunc(e.ctx, e.repo.db, func(tx pgx.Tx) error { return assignees.VisitsFollowPlan(e.ctx, tx, plan) })) // wie fillVisits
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

// Geplante Termine führen eine eigene Liste: neue und nicht von Hand besetzte folgen dem Plan,
// Besetzen ersetzt nur die Hauptperson, „niemand“ entfernt alle, der Auftrag übernimmt die Liste des Termins.
func TestVisitAssignees(t *testing.T) {
	e := jpNew(t)
	in := e.input(UnitMonth, 1, vday(2026, 12, 1))
	in.AssignedTo, in.Assignees = nil, assignees.IDs{e.userA, e.userB}
	zero := 0
	in.LeadWorkdays = &zero
	plan, err := e.svc.CreatePlan(e.ctx, in, e.userA)
	e.must(err)
	_, err = e.repo.db.Exec(e.ctx, `DELETE FROM maintenance_tasks WHERE plan_id = $1::uuid`, plan)
	e.must(err)
	_, err = e.repo.GenerateYearPlan(e.ctx, plan, e.userA, e.now)
	e.must(err)
	vs := planned(e.visits(plan))
	for _, v := range vs {
		if e.people(assignees.Visit, v.ID) != "A,B" || len(v.Assignees) != 2 || v.Assignees[1].Name != "Bert Plan" || len(v.People()) != 2 {
			t.Fatalf("neuer Termin: %+v", v)
		}
	}
	first, second, third := vs[0], vs[1], vs[2]
	// nur die Gruppe ändern: Personen unverändert
	staff := func(id string, s VisitStaff) (before, after *Visit) {
		t.Helper()
		before, after, err := e.repo.StaffVisit(e.ctx, id, s, e.userA)
		e.must(err)
		return before, after
	}
	before, after := staff(first.ID, VisitStaff{Group: &e.group})
	if before.GroupID != nil || after.GroupID == nil || *after.GroupID != e.group || len(before.Assignees) != 2 || len(after.Assignees) != 2 || !after.StaffManual {
		t.Fatalf("Stand davor und danach: %+v → %+v", before, after)
	}
	if got := e.people(assignees.Visit, first.ID); got != "A,B" {
		t.Fatalf("nur Gruppe: %s", got)
	}
	// weitere Person wird Hauptperson: ersetzt die bisherige
	if before, after = staff(second.ID, VisitStaff{Person: e.userB}); len(before.Assignees) != 2 || len(after.Assignees) != 1 || after.Assignees[0].Name != "Bert Plan" {
		t.Fatalf("Stand davor und danach: %+v → %+v", before, after)
	}
	if got := e.people(assignees.Visit, second.ID); got != "B" {
		t.Fatalf("Bert statt Anna: %s", got)
	}
	// nichts geändert: gilt nicht als von Hand besetzt
	if _, after = staff(third.ID, VisitStaff{}); after.StaffManual || len(after.Assignees) != 2 {
		t.Fatalf("ohne Änderung: %+v", after)
	}
	// inzwischen von jemand anderem verschoben: nichts wird geschrieben
	if _, _, err := e.repo.MoveStaffVisit(e.ctx, third.ID, vday(2027, 2, 3), VisitStaff{Person: StaffNobody, Seen: third.Day.AddDate(0, 0, 1)}, e.userA, e.now); err == nil || !strings.Contains(err.Error(), msgVisitMoved) {
		t.Errorf("alter Tag überschreibt die Verschiebung: %v", err)
	}
	_, _, err = e.repo.MoveStaffVisit(e.ctx, third.ID, vday(2027, 2, 3), VisitStaff{Person: StaffNobody, Seen: third.Day}, e.userA, e.now)
	e.must(err)
	v, err := e.repo.GetVisit(e.ctx, third.ID)
	e.must(err)
	if v.AssignedTo != nil || len(v.Assignees) != 0 || !v.Day.Equal(vday(2027, 2, 3)) || !v.DateManual || !v.StaffManual {
		t.Fatalf("niemand: %+v", v)
	}
	// Plan ändert die Reihenfolge: nur nicht von Hand besetzte Termine folgen
	in.Assignees = assignees.IDs{e.userB, e.userA}
	e.must(e.svc.UpdatePlan(e.ctx, plan, in, e.userA))
	for _, v := range planned(e.visits(plan)) {
		want := map[string]string{first.ID: "A,B", second.ID: "B", third.ID: ""}
		w, hand := want[v.ID]
		if !hand {
			w = "B,A"
		}
		if got := e.people(assignees.Visit, v.ID); got != w || (w != "" && *v.AssignedTo != v.Assignees[0].ID) {
			t.Fatalf("nach Planänderung %s: %s statt %s", v.Day.Format("2006-01-02"), got, w)
		}
	}
	// der Auftrag übernimmt die Liste des Termins, auch des von Hand besetzten
	_, err = e.repo.EnsurePlanTasksAt(e.ctx, at(2026, 12, 1, 0, 30))
	e.must(err)
	if ts := e.openTasks(plan); len(ts) != 1 || e.people(assignees.Maintenance, ts[0].ID) != "A,B" {
		t.Fatalf("Auftrag: %+v", ts)
	}
	// zurück zum Plan: wieder die Liste des Plans
	e.must(e.repo.ResetVisit(e.ctx, second.ID, e.userA, e.now))
	for _, v := range planned(e.visits(plan)) {
		if v.CalcDay.Equal(second.CalcDay) && e.people(assignees.Visit, v.ID) != "B,A" {
			t.Fatalf("zurück zum Plan: %s", e.people(assignees.Visit, v.ID))
		}
	}
	// kein Rest nach dem Löschen, keine Hinweise
	var rest, hints int
	_, err = e.repo.db.Exec(e.ctx, `DELETE FROM maintenance_visits WHERE plan_id = $1::uuid`, plan)
	e.must(err)
	e.must(e.repo.db.QueryRow(e.ctx, `SELECT (SELECT count(*) FROM record_assignees ra WHERE ra.ref_type = 'maintenance_visit' AND NOT EXISTS (SELECT 1 FROM maintenance_visits v WHERE v.id = ra.ref_id)),
		(SELECT count(*) FROM record_change_queue WHERE module = 'maintenance_visit')`).Scan(&rest, &hints))
	if rest != 0 || hints != 0 {
		t.Fatalf("Reste %d, Hinweise %d", rest, hints)
	}
}

// Ein nicht von Hand besetzter Termin ist kein eigener Stand: Der Auftrag nimmt die Liste des Plans.
func TestOrderFromPlanUnlessStaffed(t *testing.T) {
	e := jpNew(t)
	in := e.input(UnitMonth, 1, vday(2026, 12, 1))
	in.AssignedTo, in.Assignees = nil, assignees.IDs{e.userA, e.userB}
	zero := 0
	in.LeadWorkdays = &zero
	plan, err := e.svc.CreatePlan(e.ctx, in, e.userA)
	e.must(err)
	for _, q := range []string{`DELETE FROM maintenance_tasks WHERE plan_id = $1::uuid`} {
		_, err = e.repo.db.Exec(e.ctx, q, plan)
		e.must(err)
	}
	_, err = e.repo.GenerateYearPlan(e.ctx, plan, e.userA, e.now)
	e.must(err)
	first := planned(e.visits(plan))[0]
	// zurückgebliebene Liste am Termin, ohne „von Hand“
	_, err = e.repo.db.Exec(e.ctx, `DELETE FROM record_assignees WHERE ref_type = 'maintenance_visit' AND ref_id = $1::uuid AND user_id = $2::uuid`, first.ID, e.userB)
	e.must(err)
	_, err = e.repo.EnsurePlanTasksAt(e.ctx, at(2026, 12, 1, 0, 30))
	e.must(err)
	if ts := e.openTasks(plan); len(ts) != 1 || e.people(assignees.Maintenance, ts[0].ID) != "A,B" {
		t.Fatalf("Auftrag: %+v", ts)
	}
}
