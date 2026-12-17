//go:build integration

// Messwerte und Wartungspläne (0.82.235): ein Messwert wird nur bei einem Plan abgefragt, neue Messwerte nimmt
// der vorhandene Plan sofort mit, ein ruhender Plan pausiert seine Messwerte, ohne Plan sind sie zurückgestellt.
package web

import (
	"testing"

	"pdh/internal/core/readings"
	"pdh/internal/modules/maintenance"
)

func (e *readEnv) mkPlan(name string) string {
	e.t.Helper()
	id, err := e.h.maint.CreatePlan(e.ctx, &maintenance.PlanInput{Name: name + " " + e.sfx, InfrastructureID: e.asset,
		IntervalUnit: maintenance.UnitMonth, IntervalCount: 1}, e.user)
	e.must(err)
	// die Reihenfolge „ältester Plan“ im Test eindeutig machen
	e.exec(`UPDATE maintenance_plans SET created_at = now() - ($2::int * interval '1 minute') WHERE id = $1::uuid`, id, -len(name))
	return id
}

// planTask: der offene Auftrag des Plans (entsteht mit dem Plan, sonst von Hand angelegt).
func (e *readEnv) planTask(plan string) string {
	e.t.Helper()
	if n := e.count(`SELECT COUNT(*) FROM maintenance_tasks WHERE plan_id = $1::uuid AND status = 'open'`, plan); n > 0 {
		return e.id(`SELECT id::text FROM maintenance_tasks WHERE plan_id = $1::uuid AND status = 'open' ORDER BY created_at LIMIT 1`, plan)
	}
	return e.id(`INSERT INTO maintenance_tasks (title, infrastructure_id, plan_id, due_date, created_by, assigned_to)
		VALUES ('P ' || $1::text, $2::uuid, $3::uuid, CURRENT_DATE, $4::uuid, $4::uuid) RETURNING id::text`, e.sfx, e.asset, plan, e.user)
}

func (e *readEnv) asks(task, field string) bool {
	e.t.Helper()
	steps, err := e.h.maint.Steps(e.ctx, task)
	e.must(err)
	for _, s := range steps {
		if s.MeasureFieldID == field {
			return true
		}
	}
	return false
}

func (e *readEnv) owner(field string) readings.PlanOwner {
	e.t.Helper()
	o, err := readings.LoadPlanOwners(e.ctx, e.pool, e.asset)
	e.must(err)
	return o.Of(field)
}

func (e *readEnv) setPlanFields(plan string, fields []string) {
	e.t.Helper()
	p, err := e.h.maint.GetPlan(e.ctx, plan)
	e.must(err)
	in := &maintenance.PlanInput{Name: p.Name, Type: p.Type, InfrastructureID: p.InfrastructureID, IntervalUnit: p.IntervalUnit,
		IntervalCount: p.IntervalCount, ScheduleMode: p.ScheduleMode, Priority: p.Priority, EstimatedMin: p.EstimatedMin,
		NextDueAt: p.NextDueAt.Local().Format("2006-01-02"), MeasureFields: &fields}
	e.must(e.h.maint.Repo().UpdatePlan(e.ctx, plan, in))
}

func (e *readEnv) holdOf(field string) string {
	e.t.Helper()
	e.inRepoRoot()
	r := e.req("GET", "/infrastructure/"+e.asset+"/readings", e.user, nil)
	d, err := e.h.loadInfraReadings(r, e.asset)
	e.must(err)
	for _, c := range d.Cards {
		if c.FieldID == field {
			return c.Hold
		}
	}
	e.t.Fatal("Karte fehlt")
	return ""
}

func TestMeasurePlanOwnership(t *testing.T) {
	e := newReadEnv(t)
	e.exec(`UPDATE field_measures SET required = false, ticket = false WHERE field_id = $1::uuid`, e.press)

	// ohne Plan: zurückgestellt (kein „eigener Auftrag“)
	if o := e.owner(e.press); !o.None {
		t.Fatalf("ohne Plan: %+v", o)
	}
	if h := e.holdOf(e.press); h != "deferred" {
		t.Fatalf("Hinweis ohne Plan: %q", h)
	}
	// mit „Eigener Auftrag, wenn fällig“ gilt das alte Verhalten (kein Hinweis)
	e.exec(`UPDATE field_measures SET auto_task = true, cycle_type = 'time', cycle_unit = 'week', cycle_count = 1 WHERE field_id = $1::uuid`, e.press)
	if h := e.holdOf(e.press); h != "" {
		t.Fatalf("mit Eigenem Auftrag: %q", h)
	}
	e.exec(`UPDATE field_measures SET auto_task = false, cycle_type = 'each' WHERE field_id = $1::uuid`, e.press)

	// ein Plan: er fragt alles ab; ein Messwert, der erst nach dem Plan entsteht, kommt sofort mit – auch im offenen Auftrag
	a := e.mkPlan("Alt")
	ta := e.planTask(a)
	if !e.asks(ta, e.press) {
		t.Fatal("der einzige Plan fragt den Druck nicht ab")
	}
	temp := e.id(`INSERT INTO field_defs (field_set_id, name, field_type, unit) VALUES ($1::uuid, 'Temperatur', 'number', '°C') RETURNING id::text`, e.set)
	e.exec(`INSERT INTO field_measures (field_id, kind) VALUES ($1::uuid, 'measure')`, temp)
	if !e.asks(ta, temp) {
		t.Fatal("neuer Messwert fehlt im offenen Auftrag des vorhandenen Plans")
	}
	if h := e.holdOf(temp); h != "" {
		t.Fatalf("Hinweis bei vorhandenem Plan: %q", h)
	}
	// … und im nächsten Auftrag (ein neuer Auftrag desselben Plans)
	next := e.id(`INSERT INTO maintenance_tasks (title, infrastructure_id, plan_id, due_date, created_by, assigned_to)
		VALUES ('N ' || $1::text, $2::uuid, $3::uuid, CURRENT_DATE + 30, $4::uuid, $4::uuid) RETURNING id::text`, e.sfx, e.asset, a, e.user)
	if !e.asks(next, temp) || !e.asks(next, e.press) {
		t.Fatal("nächster Auftrag fragt nicht alles ab")
	}

	// zweiter Plan: ohne Zuordnung bleibt alles beim ältesten (nie doppelt, nie gar nicht)
	b := e.mkPlan("Neuer-Plan")
	tb := e.planTask(b)
	if e.asks(tb, e.press) || e.asks(tb, temp) || !e.asks(ta, e.press) || !e.asks(ta, temp) {
		t.Fatal("Vorgabe: alles beim ältesten Plan")
	}
	// der zweite Plan nimmt den Druck auf: nur noch dort
	e.setPlanFields(b, []string{e.press})
	if !e.asks(tb, e.press) || e.asks(ta, e.press) || !e.asks(ta, temp) || e.asks(tb, temp) {
		t.Fatal("Zuordnung wirkt nicht")
	}
	choices, err := e.h.maint.Repo().PlanMeasureChoices(e.ctx, b)
	e.must(err)
	if !choices.Show || !choices.Editable || len(choices.Items) != 3 {
		t.Fatalf("Angebot im Plan-Editor: %+v", choices)
	}
	first, err := e.h.maint.Repo().PlanMeasureChoices(e.ctx, a)
	e.must(err)
	if !first.Show || first.Editable {
		t.Fatalf("der älteste Plan ist nur Übersicht: %+v", first)
	}
	// Haken wieder weg: zurück zur Vorgabe
	e.setPlanFields(b, []string{})
	if e.asks(tb, e.press) || !e.asks(ta, e.press) {
		t.Fatal("Rückfall auf den ältesten Plan fehlt")
	}
	e.setPlanFields(b, []string{e.press})

	// ruht der zuständige Plan, ist der Messwert pausiert: nirgends sonst abgefragt, bis der Plan wieder läuft
	e.must(e.h.maint.SetPlanActive(e.ctx, b, false))
	if o := e.owner(e.press); !o.Paused || o.PlanID != "" {
		t.Fatalf("pausiert: %+v", o)
	}
	if e.asks(ta, e.press) {
		t.Fatal("ein pausierter Messwert wird bei einem anderen Plan abgefragt")
	}
	if h := e.holdOf(e.press); h != "paused" {
		t.Fatalf("Hinweis Pausiert: %q", h)
	}
	e.must(e.h.maint.SetPlanActive(e.ctx, b, true))
	tb = e.planTask(b)
	if !e.asks(tb, e.press) || e.holdOf(e.press) != "" {
		t.Fatal("nach dem Fortsetzen fragt der Plan wieder ab")
	}

	// alle Pläne ruhen: pausiert (nicht zurückgestellt)
	e.must(e.h.maint.SetPlanActive(e.ctx, b, false))
	e.must(e.h.maint.SetPlanActive(e.ctx, a, false))
	if h := e.holdOf(temp); h != "paused" {
		t.Fatalf("alle Pläne ruhen: %q", h)
	}
	e.must(e.h.maint.SetPlanActive(e.ctx, a, true))

	// endgültig gelöscht: die Messwerte gehen an den ältesten verbleibenden Plan zurück
	e.exec(`DELETE FROM maintenance_tasks WHERE plan_id = $1::uuid`, b)
	e.exec(`DELETE FROM maintenance_plans WHERE id = $1::uuid`, b)
	if n := e.count(`SELECT COUNT(*) FROM infra_measure_plans WHERE infrastructure_id = $1::uuid`, e.asset); n != 0 {
		t.Fatalf("Zuordnung nach dem Löschen: %d", n)
	}
	if !e.asks(e.planTask(a), e.press) {
		t.Fatal("nach dem Löschen fragt der älteste Plan den Druck ab")
	}
	// kein Plan mehr: zurückgestellt
	e.exec(`DELETE FROM maintenance_tasks WHERE plan_id = $1::uuid`, a)
	e.exec(`DELETE FROM maintenance_plans WHERE id = $1::uuid`, a)
	if h := e.holdOf(e.press); h != "deferred" {
		t.Fatalf("kein Plan mehr: %q", h)
	}
}

// Ein anderer Plan deckt eine fällige Messung nicht ab: Nur der zuständige Plan zählt (Auftrag zur fälligen Messung).
func TestMeasureAutoCoveredByOwner(t *testing.T) {
	e := newReadEnv(t)
	e.exec(`UPDATE field_measures SET required = false, ticket = false, auto_task = true, cycle_type = 'time', cycle_unit = 'week', cycle_count = 1 WHERE field_id = $1::uuid`, e.press)
	a := e.mkPlan("Alt")
	b := e.mkPlan("Neuer-Plan")
	e.setPlanFields(b, []string{e.press})
	// a hat einen Auftrag, der heute fällig ist; b nichts in den nächsten Tagen
	e.exec(`DELETE FROM maintenance_tasks WHERE plan_id = ANY($1::uuid[])`, []string{a, b})
	e.exec(`INSERT INTO maintenance_tasks (title, infrastructure_id, plan_id, due_date, created_by, assigned_to)
		VALUES ('A ' || $1::text, $2::uuid, $3::uuid, CURRENT_DATE, $4::uuid, $4::uuid)`, e.sfx, e.asset, a, e.user)
	e.exec(`UPDATE maintenance_plans SET next_due_at = now() + interval '200 days' WHERE id = ANY($1::uuid[])`, []string{a, b})
	id, err := e.h.maint.EnsureMeasureTask(e.ctx, e.asset)
	e.must(err)
	if id == "" {
		t.Fatal("der Auftrag des anderen Plans darf die Messung des zuständigen Plans nicht abdecken")
	}
	// jetzt deckt der zuständige Plan selbst ab
	e.exec(`UPDATE maintenance_tasks SET status = 'done', completed_at = now() - interval '30 days' WHERE id = $1::uuid`, id)
	e.exec(`INSERT INTO maintenance_tasks (title, infrastructure_id, plan_id, due_date, created_by, assigned_to)
		VALUES ('B ' || $1::text, $2::uuid, $3::uuid, CURRENT_DATE, $4::uuid, $4::uuid)`, e.sfx, e.asset, b, e.user)
	if id2, err := e.h.maint.EnsureMeasureTask(e.ctx, e.asset); err != nil || id2 != "" {
		t.Fatalf("der zuständige Plan hat einen Auftrag: %q %v", id2, err)
	}
}
