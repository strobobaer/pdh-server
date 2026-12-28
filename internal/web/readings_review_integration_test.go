//go:build integration

// Anlagenwerte, Nachprüfung: Ungültigsetzen (Rechte, Punkt, Zählerbasis), Zählertausch nur mit Recht
// (Assistent, App, /api/v1), „ab Wert“ mit Rückdatierung, Vorwerte im Bau.
package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/readings"
	"pdh/internal/core/users"
	"pdh/internal/modules/maintenance"
	"pdh/pkg/middleware"
)

func (e *readEnv) task() string {
	return e.id(`INSERT INTO maintenance_tasks (title, infrastructure_id, due_date, created_by, assigned_to)
		VALUES ('W ' || $1::text, $2::uuid, CURRENT_DATE, $3::uuid, $3::uuid) RETURNING id::text`, e.sfx, e.asset, e.user)
}

// stepRef: Kennung des Messpunkts zum Feld am Auftrag.
func (e *readEnv) stepRef(task, field string) string {
	e.t.Helper()
	steps, err := e.h.maint.Steps(e.ctx, task)
	e.must(err)
	for _, s := range steps {
		if s.MeasureFieldID == field {
			return s.ID
		}
	}
	e.t.Fatal("kein Messpunkt")
	return ""
}

func (e *readEnv) save(task, ref, value string, reset bool) *maintenance.TaskStep {
	e.t.Helper()
	s, err := e.h.maint.SaveStepWith(e.ctx, maintenance.StepSave{TaskID: task, StepRef: ref, Value: value, UserID: e.user,
		MeterReset: reset, Note: "getauscht", MayReset: func(string) bool { return true }})
	e.must(err)
	return s
}

func (e *readEnv) readingID(value string) string {
	return e.id(`SELECT id::text FROM asset_readings WHERE infrastructure_id = $1::uuid AND value = $2 AND voided_at IS NULL`, e.asset, value)
}

func (e *readEnv) void(uid, asset, rid string) *httptest.ResponseRecorder {
	path := "/infrastructure/" + asset + "/readings/" + rid + "/void"
	return e.serve("/infrastructure/{id}/readings/{rid}/void", e.h.InfraReadingVoidWeb,
		e.req("POST", path, uid, url.Values{"reason": {"falsch abgelesen"}}))
}

func (e *readEnv) base(plan string) *float64 {
	e.t.Helper()
	var v *float64
	e.must(e.pool.QueryRow(e.ctx, `SELECT counter_base FROM maintenance_plans WHERE id = $1::uuid`, plan).Scan(&v))
	return v
}

func (e *readEnv) counterPlan(mode string, every float64, base *float64) string {
	e.t.Helper()
	id, err := e.h.maint.CreatePlan(e.ctx, &maintenance.PlanInput{Name: mode + " " + e.sfx, InfrastructureID: e.asset,
		IntervalUnit: maintenance.UnitMonth, IntervalCount: 1, CounterFieldID: e.hours, CounterMode: mode,
		CounterEvery: &every, CounterBase: base}, e.user)
	e.must(err)
	return id
}

func eqNum(p *float64, want float64) bool { return p != nil && *p == want }

func TestReadingVoidRightsStepAndCounterBase(t *testing.T) {
	e := newReadEnv(t)
	e.inRepoRoot()
	e.must(e.write(e.hours, "1000", time.Now().AddDate(0, 0, -30)))
	plan := e.counterPlan(maintenance.CounterEvery, 5000, nil)
	task := e.task()
	ref := e.stepRef(task, e.hours)
	e.save(task, ref, "10", true)
	if !eqNum(e.base(plan), 10) {
		t.Fatalf("Basis nach Tausch: %v", e.base(plan))
	}
	rid := e.readingID("10")
	viewer := e.person("vv", "infrastructure.view@"+e.dA)
	foreign := e.person("vf", "infrastructure.view@"+e.dB, "infrastructure.readings@"+e.dB)
	writer := e.person("vw", "infrastructure.view@"+e.dA, "infrastructure.readings@"+e.dA)
	if w := e.void(viewer, e.asset, rid); w.Code != http.StatusForbidden {
		t.Errorf("ohne Recht: %d", w.Code)
	}
	if w := e.void(foreign, e.asset, rid); w.Code != http.StatusForbidden {
		t.Errorf("fremde Abteilung: %d", w.Code)
	}
	if w := e.void(writer, e.asset, rid); w.Code != http.StatusForbidden {
		t.Errorf("fremder Wert ohne Bearbeiten: %d", w.Code)
	}
	boss := e.person("vb", "infrastructure.view@"+e.dA, "infrastructure.readings@"+e.dA, "infrastructure.edit@"+e.dA)
	other := e.infra("Andere ", e.dA, "")
	if w := e.void(boss, other, rid); w.Code != http.StatusNotFound {
		t.Errorf("Eintrag einer anderen Anlage: %d", w.Code)
	}
	if n := e.count(`SELECT COUNT(*) FROM asset_readings WHERE id = $1::uuid AND voided_at IS NULL`, rid); n != 1 {
		t.Fatal("abgelehntes Ungültigsetzen hat gewirkt")
	}

	// Ein Tausch, auf dem spätere Stände aufbauen, bleibt stehen.
	e.must(e.write(e.hours, "60", time.Time{}))
	e.void(boss, e.asset, rid)
	if n := e.count(`SELECT COUNT(*) FROM asset_readings WHERE id = $1::uuid AND voided_at IS NULL`, rid); n != 1 {
		t.Fatal("Tausch trotz späterer Stände ungültig gesetzt")
	}
	e.void(boss, e.asset, e.readingID("60"))

	if w := e.void(boss, e.asset, rid); w.Code != http.StatusOK {
		t.Fatalf("ungültig setzen: %d %s", w.Code, w.Body.String())
	}
	if !eqNum(e.base(plan), 1000) {
		t.Errorf("Basis nach Storno: %v", e.base(plan))
	}
	if n := e.count(`SELECT COUNT(*) FROM maintenance_task_steps WHERE task_id = $1::uuid AND measure_field_id = $2::uuid AND value = '' AND NOT done`,
		task, e.hours); n != 1 {
		t.Error("Prüfpunkt ist nicht wieder offen")
	}
	// Derselbe Wert lässt sich erneut speichern.
	e.save(task, e.stepRef(task, e.hours), "1010", false)
	if n := e.count(`SELECT COUNT(*) FROM asset_readings WHERE task_id = $1::uuid AND value = '1010' AND voided_at IS NULL`, task); n != 1 {
		t.Errorf("nach Storno neu gespeichert: %d", n)
	}
}

// Ein Plan ohne Ausgangswert darf nach einem Tausch nicht verstummen; „Tausch“ → „kein Tausch“ nimmt
// die Verschiebung zurück.
func TestReadingResetWithoutBaseAndCorrection(t *testing.T) {
	e := newReadEnv(t)
	plan := e.counterPlan(maintenance.CounterEvery, 100, nil)
	if e.base(plan) != nil {
		t.Fatalf("Basis erwartet leer: %v", *e.base(plan))
	}
	e.must(e.write(e.hours, "1000", time.Now().AddDate(0, 0, -30)))
	task := e.task()
	ref := e.stepRef(task, e.hours)
	s := e.save(task, ref, "10", true)
	if !eqNum(e.base(plan), 10) {
		t.Fatalf("Basis nach Tausch: %v", e.base(plan))
	}
	v := s.Version
	_, err := e.h.maint.SaveStepWith(e.ctx, maintenance.StepSave{TaskID: task, StepRef: s.ID, Value: "1020", UserID: e.user, Version: &v,
		MayReset: func(string) bool { return true }})
	e.must(err)
	if b := e.base(plan); b != nil && *b != 1000 {
		t.Errorf("Basis nach Berichtigung ohne Tausch: %v", *b)
	}
	// wieder als Tausch, dann läuft der neue Zähler weiter bis zum Auftrag
	v++
	_, err = e.h.maint.SaveStepWith(e.ctx, maintenance.StepSave{TaskID: task, StepRef: s.ID, Value: "10", UserID: e.user, Version: &v,
		MeterReset: true, Note: "getauscht", MayReset: func(string) bool { return true }})
	e.must(err)
	e.must(e.write(e.hours, "110", time.Time{}))
	_, err = e.h.maint.EnsureCounterPlans(e.ctx, e.asset, e.hours, e.user)
	e.must(err)
	if n := e.count(`SELECT COUNT(*) FROM maintenance_tasks WHERE plan_id = $1::uuid`, plan); n != 1 {
		t.Errorf("Auftrag nach Tausch: %d", n)
	}
}

func TestReadingReachBackdated(t *testing.T) {
	e := newReadEnv(t)
	base := 600.0
	plan := e.counterPlan(maintenance.CounterReach, 500, &base)
	now := time.Now()
	e.must(e.write(e.hours, "700", now.AddDate(0, 0, -2)))
	e.must(e.write(e.hours, "400", now.AddDate(0, 0, -3)))
	if !eqNum(e.base(plan), 600) {
		t.Errorf("rückdatierter Wert hat „ab Wert“ scharf gemacht: %v", e.base(plan))
	}
	e.must(e.write(e.hours, "10", time.Time{}, func(x *readings.Entry) { x.Reset, x.Note = true, "getauscht" }))
	if !eqNum(e.base(plan), 10) {
		t.Errorf("jüngster Wert darunter: %v", e.base(plan))
	}
}

func TestReadingResetNeedsRight(t *testing.T) {
	e := newReadEnv(t)
	e.must(e.write(e.hours, "1000", time.Now().AddDate(0, 0, -30)))
	worker := e.person("aw", "maintenance.edit", "maintenance.view")
	body := `{"value":"5","reset":true,"note":"getauscht"}`
	stored := func() int {
		return e.count(`SELECT COUNT(*) FROM asset_readings WHERE infrastructure_id = $1::uuid AND meter_reset`, e.asset)
	}

	// /api/v1
	e.h.userByIDFn = func(_ context.Context, id string) (*users.User, error) {
		return &users.User{ID: id, Role: users.Role(e.role), Active: true}, nil
	}
	api := maintenance.NewHandler(e.h.maint)
	api.MeasureAccess = e.h.MeasureAccess
	task := e.task()
	ref := e.stepRef(task, e.hours)
	call := func(uid, method, path, b string) (int, string) {
		rt := chi.NewRouter()
		rt.Get("/tasks/{id}/steps", api.GetSteps)
		rt.Post("/tasks/{id}/steps/{stepID}", api.SaveStep)
		r := httptest.NewRequest(method, path, strings.NewReader(b))
		r.Header.Set("Content-Type", "application/json")
		r = r.WithContext(context.WithValue(r.Context(), middleware.UserIDKey, uid))
		w := httptest.NewRecorder()
		rt.ServeHTTP(w, r)
		return w.Code, w.Body.String()
	}
	if c, b := call(worker, "POST", "/tasks/"+task+"/steps/"+ref, body); c != http.StatusForbidden || stored() != 0 {
		t.Fatalf("/api/v1 ohne Recht: %d %s", c, b)
	}
	allowed := e.person("aa", "maintenance.edit", "maintenance.view", "infrastructure.view", "infrastructure.readings")
	if c, b := call(allowed, "POST", "/tasks/"+task+"/steps/"+ref, body); c != http.StatusOK || stored() != 1 {
		t.Fatalf("/api/v1 mit Recht: %d %s", c, b)
	}
	// einen Tausch zurücknehmen braucht dasselbe Recht
	id := e.id(`SELECT id::text FROM maintenance_task_steps WHERE task_id = $1::uuid AND measure_field_id = $2::uuid`, task, e.hours)
	if c, b := call(worker, "POST", "/tasks/"+task+"/steps/"+id, `{"value":"1001"}`); c != http.StatusForbidden || stored() != 1 {
		t.Errorf("Tausch ohne Recht zurücknehmen: %d %s", c, b)
	}
}

func TestReadingAppResetAndHiddenPrev(t *testing.T) {
	a := newAppActEnv(t)
	set := a.id(`INSERT INTO field_sets (name, module) VALUES ('App-Werte ' || $1::text, 'infrastructure') RETURNING id::text`, a.sfx)
	field := a.id(`INSERT INTO field_defs (field_set_id, name, field_type, unit) VALUES ($1::uuid, 'Stunden', 'number', 'h') RETURNING id::text`, set)
	a.exec(`INSERT INTO field_measures (field_id, kind) VALUES ($1::uuid, 'counter')`, field)
	a.exec(`INSERT INTO record_field_sets (module, record_id, field_set_id) VALUES ('infrastructure', $1::uuid, $2::uuid)`, a.infra, set)
	a.exec(`INSERT INTO asset_readings (infrastructure_id, field_id, value, value_num, unit, measured_at, source)
		VALUES ($1::uuid, $2::uuid, '4711', 4711, 'h', now() - interval '10 days', 'manual')`, a.infra, field)
	a.seed()
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = a.pool.Exec(bg, `DELETE FROM asset_readings WHERE infrastructure_id = $1::uuid`, a.infra)
		_, _ = a.pool.Exec(bg, `DELETE FROM field_sets WHERE id = $1::uuid`, set)
	})
	a.grant(a.uid, "maintenance.edit", "", true)
	a.grant(a.uid, "infrastructure.readings", "", false) // die Rolle worker hat es sonst
	a.grant(a.uid, "infrastructure.edit", "", false)
	a.warm()
	mid := a.idOf("maintenance_tasks", "Wartung")
	code, d := a.detail("maintenance", mid)
	if code != 200 {
		t.Fatalf("%d %v", code, d)
	}
	steps, _ := d["steps"].([]any)
	if len(steps) != 1 {
		t.Fatalf("Punkte: %v", d["steps"])
	}
	ref := steps[0].(map[string]any)["id"].(string)
	rec, m := a.post("/api/app/v1/work/maintenance/"+mid+"/steps/"+ref, map[string]any{"value": "5", "reset": true, "note": "neu"}, "")
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("App ohne Recht: %d %v", rec.Code, m)
	}
	if n := a.count(`SELECT COUNT(*) FROM asset_readings WHERE infrastructure_id = $1::uuid`, a.infra); n != 1 {
		t.Errorf("Einträge: %d", n)
	}

	// Anlage im Bau, Person nicht im Projekt: kein Vorwert in der App
	project := a.id(`INSERT INTO projects (name, created_by) VALUES ('Bau ' || $1::text, $2::uuid) RETURNING id::text`, a.sfx, a.other)
	a.exec(`UPDATE infrastructure SET construction_project_id = $1::uuid, construction_since = NOW() WHERE id = $2::uuid`, project, a.infra)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = a.pool.Exec(bg, `UPDATE infrastructure SET construction_project_id = NULL, construction_since = NULL WHERE id = $1::uuid`, a.infra)
		_, _ = a.pool.Exec(bg, `DELETE FROM project_members WHERE project_id = $1::uuid`, project)
		_, _ = a.pool.Exec(bg, `DELETE FROM projects WHERE id = $1::uuid`, project)
	})
	_, d = a.detail("maintenance", mid)
	if raw, _ := json.Marshal(d); strings.Contains(string(raw), "4711") {
		t.Errorf("Vorwert einer Anlage im Bau: %s", raw)
	}
}

// Rundgang: Der Vorwert einer Station im Bau geht nicht an Nicht-Mitglieder (Assistent, /api/v1).
func TestReadingStationUnderConstruction(t *testing.T) {
	e := newReadEnv(t)
	station := e.infra("Station ", e.dA, e.asset)
	e.exec(`INSERT INTO record_field_sets (module, record_id, field_set_id) VALUES ('infrastructure', $1::uuid, $2::uuid)`, station, e.set)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM asset_readings WHERE infrastructure_id = $1::uuid`, station)
		_, _ = e.pool.Exec(bg, `DELETE FROM maintenance_tasks WHERE infrastructure_id = $1::uuid`, e.asset)
		_, _ = e.pool.Exec(bg, `DELETE FROM maintenance_plans WHERE infrastructure_id = $1::uuid`, e.asset)
	})
	e.must(e.h.writeReading(e.ctx, readings.Entry{InfraID: station, FieldID: e.hours, Value: "4711", By: e.user, Source: "manual"}, nil))
	plan := e.id(`INSERT INTO maintenance_plans (name, infrastructure_id, created_by, is_round)
		VALUES ('Rundgang ' || $1::text, $2::uuid, $3::uuid, true) RETURNING id::text`, e.sfx, e.asset, e.user)
	tpl := e.id(`INSERT INTO maintenance_checklist_templates (name, created_by) VALUES ('Sicht ' || $1::text, $2::uuid) RETURNING id::text`, e.sfx, e.user)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM maintenance_checklist_templates WHERE id = $1::uuid`, tpl)
	})
	e.exec(`INSERT INTO maintenance_plan_checklists (plan_id, template_id, infrastructure_id) VALUES ($1::uuid, $2::uuid, $3::uuid)`, plan, tpl, station)
	task := e.task()
	e.exec(`UPDATE maintenance_tasks SET plan_id = $1::uuid WHERE id = $2::uuid`, plan, task)
	worker := e.person("sw", "maintenance.view", "maintenance.edit", "infrastructure.view")
	prev := func(uid string) string {
		e.t.Helper()
		steps, err := e.h.maint.Steps(e.h.stepContext(e.req("GET", "/x", uid, nil)), task)
		e.must(err)
		for _, s := range steps {
			if s.MeasureFieldID == e.hours && s.StationInfraID == station {
				return s.PrevValue
			}
		}
		t.Fatalf("kein Stationspunkt: %+v", steps)
		return ""
	}
	if got := prev(worker); got != "4711" {
		t.Fatalf("ohne Bau: %q", got)
	}
	project := e.id(`INSERT INTO projects (name, created_by) VALUES ('Bau ' || $1::text, $2::uuid) RETURNING id::text`, e.sfx, e.user)
	e.exec(`UPDATE infrastructure SET construction_project_id = $1::uuid, construction_since = NOW() WHERE id = $2::uuid`, project, station)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `UPDATE infrastructure SET construction_project_id = NULL, construction_since = NULL WHERE id = $1::uuid`, station)
		_, _ = e.pool.Exec(bg, `DELETE FROM project_members WHERE project_id = $1::uuid`, project)
		_, _ = e.pool.Exec(bg, `DELETE FROM projects WHERE id = $1::uuid`, project)
	})
	if got := prev(worker); got != "" {
		t.Errorf("Vorwert der Station im Bau: %q", got)
	}
	// auch die Meldung zum später erfassten Stand nennt ihn nicht
	e.must(e.h.writeReading(e.ctx, readings.Entry{InfraID: station, FieldID: e.hours, Value: "4800", By: e.user, Source: "manual",
		MeasuredAt: time.Now().Add(time.Hour)}, nil))
	ref := ""
	steps, err := e.h.maint.Steps(e.ctx, task)
	e.must(err)
	for _, s := range steps {
		if s.MeasureFieldID == e.hours && s.StationInfraID == station {
			ref = s.ID
		}
	}
	_, err = e.h.maint.SaveStepWith(e.h.stepContext(e.req("GET", "/x", worker, nil)), maintenance.StepSave{TaskID: task, StepRef: ref,
		Value: "4900", UserID: worker, ConfirmRise: true})
	if err == nil || !strings.Contains(err.Error(), "später erfasster Stand") || strings.Contains(err.Error(), "4800") {
		t.Errorf("Meldung verrät den Stand: %v", err)
	}
}

// Schnittstelle: PUT ohne counter_field_id lässt den Zählerplan einen Zählerplan bleiben; ein
// ungültiger Zähler legt keinen Plan an.
func TestReadingPlanAPIKeepsCounter(t *testing.T) {
	e := newReadEnv(t)
	e.must(e.write(e.hours, "1000", time.Now().AddDate(0, 0, -3)))
	plan := e.counterPlan(maintenance.CounterEvery, 100, nil)
	api := maintenance.NewHandler(e.h.maint)
	rt := chi.NewRouter()
	rt.Put("/plans/{id}", api.UpdatePlan)
	body, err := json.Marshal(map[string]any{"name": "neu " + e.sfx, "infrastructure_id": e.asset, "interval_unit": "month", "interval_count": 2})
	e.must(err)
	r := httptest.NewRequest("PUT", "/plans/"+plan, strings.NewReader(string(body)))
	r = r.WithContext(context.WithValue(r.Context(), middleware.UserIDKey, e.user))
	w := httptest.NewRecorder()
	rt.ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	if n := e.count(`SELECT COUNT(*) FROM maintenance_plans WHERE id = $1::uuid AND counter_field_id = $2::uuid AND counter_every = 100`,
		plan, e.hours); n != 1 {
		t.Error("aus dem Zählerplan wurde ein Zeitplan")
	}

	// mitgeschicktes counter_every ohne counter_field_id gilt
	body, err = json.Marshal(map[string]any{"name": "neu " + e.sfx, "infrastructure_id": e.asset, "interval_unit": "month", "interval_count": 2, "counter_every": 250})
	e.must(err)
	r = httptest.NewRequest("PUT", "/plans/"+plan, strings.NewReader(string(body)))
	w = httptest.NewRecorder()
	rt.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), middleware.UserIDKey, e.user)))
	if n := e.count(`SELECT COUNT(*) FROM maintenance_plans WHERE id = $1::uuid AND counter_field_id = $2::uuid AND counter_every = 250`, plan, e.hours); w.Code != http.StatusOK || n != 1 {
		t.Errorf("counter_every verworfen: %d %s", w.Code, w.Body.String())
	}

	every := 10.0
	_, err = e.h.maint.CreatePlan(e.ctx, &maintenance.PlanInput{Name: "kaputt " + e.sfx, InfrastructureID: e.asset,
		IntervalUnit: maintenance.UnitMonth, IntervalCount: 1, CounterFieldID: e.press, CounterMode: maintenance.CounterEvery,
		CounterEvery: &every}, e.user)
	if err == nil {
		t.Fatal("Messwert als „alle“-Zähler angenommen")
	}
	if n := e.count(`SELECT COUNT(*) FROM maintenance_plans WHERE name = 'kaputt ' || $1::text`, e.sfx); n != 0 {
		t.Errorf("Plan trotz Fehler angelegt: %d", n)
	}
}

// Zusammenspiel mit mehreren Zuständigen und Wiedervorlage: Das automatische Ticket hat keine Person,
// ein wartendes Ticket zählt als offen; ein wartender Zählerauftrag bekommt keinen zweiten und der
// Abschluss räumt die Wiedervorlage weg und schreibt die Basis fort.
func TestReadingWithWaitAndAssignees(t *testing.T) {
	e := newReadEnv(t)
	at := time.Now().AddDate(0, 0, -3)
	put := func(v string) {
		at = at.Add(time.Hour)
		e.must(e.write(e.press, v, at))
	}
	put("9")
	ticket := e.id(`SELECT ticket_id::text FROM asset_reading_tickets WHERE infrastructure_id = $1::uuid`, e.asset)
	if n := e.count(`SELECT COUNT(*) FROM record_assignees WHERE ref_id = $1::uuid`, ticket); n != 0 {
		t.Errorf("automatisches Ticket mit Zuständigen: %d", n)
	}
	e.exec(`UPDATE tickets SET status = 'pending', wait_until = CURRENT_DATE + 7 WHERE id = $1::uuid`, ticket)
	put("10")
	if n := e.count(`SELECT COUNT(*) FROM asset_reading_tickets WHERE infrastructure_id = $1::uuid`, e.asset); n != 1 {
		t.Errorf("zweites Ticket trotz wartendem: %d", n)
	}

	e.must(e.write(e.hours, "1000", time.Now().AddDate(0, 0, -30)))
	plan := e.counterPlan(maintenance.CounterEvery, 100, nil)
	e.must(e.write(e.hours, "1100", time.Time{}))
	task := e.id(`SELECT id::text FROM maintenance_tasks WHERE plan_id = $1::uuid`, plan)
	e.exec(`UPDATE maintenance_tasks SET status = 'pending', wait_until = CURRENT_DATE + 7 WHERE id = $1::uuid`, task)
	e.must(e.write(e.hours, "1150", time.Time{}))
	_, err := e.h.maint.EnsureCounterPlans(e.ctx, e.asset, e.hours, e.user)
	e.must(err)
	if n := e.count(`SELECT COUNT(*) FROM maintenance_tasks WHERE plan_id = $1::uuid`, plan); n != 1 {
		t.Fatalf("Aufträge zum wartenden Plan: %d", n)
	}
	e.save(task, e.stepRef(task, e.press), "4", false)
	_, err = e.h.maint.AddAction(e.ctx, task, "erledigt", e.user)
	e.must(err)
	e.must(e.h.maint.CompleteTaskValidated(e.ctx, task, e.user, &maintenance.CompleteTaskInput{}, true))
	if n := e.count(`SELECT COUNT(*) FROM maintenance_tasks WHERE id = $1::uuid AND status::text = 'done' AND wait_until IS NULL`, task); n != 1 {
		t.Error("Wiedervorlage nach dem Abschluss nicht geräumt")
	}
	if !eqNum(e.base(plan), 1150) {
		t.Errorf("Basis: %v", e.base(plan))
	}
}

// Fällige Messung löst allein einen Auftrag aus: höchstens einer je Anlage, nicht bei offenem oder
// anstehendem Auftrag, nicht im Bau, nicht nach einem Abschluss ohne Wert.
func TestReadingAutoTask(t *testing.T) {
	e := newReadEnv(t)
	ensure := func() string {
		t.Helper()
		id, err := e.h.maint.EnsureMeasureTask(e.ctx, e.asset)
		e.must(err)
		return id
	}
	tasks := func() int {
		return e.count(`SELECT COUNT(*) FROM maintenance_tasks WHERE infrastructure_id = $1::uuid AND measure_auto IS NOT NULL`, e.asset)
	}
	drop := func() { e.exec(`DELETE FROM maintenance_tasks WHERE infrastructure_id = $1::uuid`, e.asset) }
	e.exec(`UPDATE field_measures SET cycle_type = 'time', cycle_unit = 'month', cycle_count = 1 WHERE field_id = $1::uuid`, e.press)
	if ensure() != "" {
		t.Fatal("Auftrag ohne Haken")
	}
	e.exec(`UPDATE field_measures SET auto_task = true, cycle_type = 'each' WHERE field_id = $1::uuid`, e.press)
	if ensure() != "" {
		t.Fatal("Auftrag bei „bei jeder Wartung“")
	}
	e.exec(`UPDATE field_measures SET cycle_type = 'time' WHERE field_id = $1::uuid`, e.press)
	_, err := maintenance.NewRepository(e.pool).EnsureMeasureTasks(e.ctx, time.Now())
	e.must(err)
	ensure()
	if tasks() != 1 {
		t.Fatalf("Aufträge: %d", tasks())
	}
	task := e.id(`SELECT id::text FROM maintenance_tasks WHERE infrastructure_id = $1::uuid`, e.asset)
	e.stepRef(task, e.press)

	// abgeschlossen ohne Wert: erst nach dem nächsten Zyklus wieder
	e.exec(`UPDATE maintenance_tasks SET status = 'done', completed_at = NOW() WHERE id = $1::uuid`, task)
	if ensure() != "" {
		t.Fatal("sofort wieder angelegt")
	}
	e.exec(`UPDATE maintenance_tasks SET completed_at = NOW() - INTERVAL '40 days' WHERE id = $1::uuid`, task)
	if ensure() == "" {
		t.Fatal("nach dem Zyklus kein neuer Auftrag")
	}
	drop()

	// offener Auftrag bald fällig deckt ab, ein ferner nicht
	other := e.task()
	if ensure() != "" {
		t.Fatal("Auftrag trotz offenem")
	}
	e.exec(`UPDATE maintenance_tasks SET due_date = CURRENT_DATE + 60 WHERE id = $1::uuid`, other)
	if ensure() == "" {
		t.Fatal("ferner Auftrag deckt ab")
	}
	drop()

	// anstehender Plantermin
	plan := e.id(`INSERT INTO maintenance_plans (name, infrastructure_id, created_by, next_due_at)
		VALUES ('P ' || $1::text, $2::uuid, $3::uuid, CURRENT_DATE + 3) RETURNING id::text`, e.sfx, e.asset, e.user)
	if ensure() != "" {
		t.Fatal("Auftrag trotz anstehendem Termin")
	}
	e.exec(`UPDATE maintenance_plans SET next_due_at = CURRENT_DATE + 60 WHERE id = $1::uuid`, plan)

	// übergeordnete Anlage im Bau
	parent := e.infra("Halle ", e.dA, "")
	project := e.id(`INSERT INTO projects (name, created_by) VALUES ('Bau ' || $1::text, $2::uuid) RETURNING id::text`, e.sfx, e.user)
	e.exec(`UPDATE infrastructure SET parent_id = $2::uuid WHERE id = $1::uuid`, e.asset, parent)
	e.exec(`UPDATE infrastructure SET construction_project_id = $2::uuid, construction_since = NOW() WHERE id = $1::uuid`, parent, project)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `UPDATE infrastructure SET parent_id = NULL WHERE id = $1::uuid`, e.asset)
		_, _ = e.pool.Exec(bg, `UPDATE infrastructure SET construction_project_id = NULL, construction_since = NULL WHERE id = $1::uuid`, parent)
		_, _ = e.pool.Exec(bg, `DELETE FROM projects WHERE id = $1::uuid`, project)
	})
	if ensure() != "" {
		t.Fatal("Auftrag im Bau")
	}
	e.exec(`UPDATE infrastructure SET construction_project_id = NULL, construction_since = NULL WHERE id = $1::uuid`, parent)

	// Abweichung an der Anlage schaltet ab
	e.exec(`INSERT INTO infra_measures (infrastructure_id, field_id, auto_task) VALUES ($1::uuid, $2::uuid, false)`, e.asset, e.press)
	if ensure() != "" {
		t.Fatal("Auftrag trotz Abweichung „nein“")
	}
}

// Ticket-Gruppe: Auswahl an der Messgröße, sonst die an der Anlage, sonst die Instandhaltung.
func TestReadingTicketGroupOrder(t *testing.T) {
	e := newReadEnv(t)
	group := func(name string) string {
		id := e.id(`INSERT INTO user_groups (name) VALUES ($1::text || $2::text) RETURNING id::text`, name, e.sfx)
		t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM user_groups WHERE id = $1::uuid`, id) })
		return id
	}
	group("Instandhaltung ")
	atAsset, atField := group("ZZ Anlage "), group("ZZ Feld ")
	got := func() string {
		id, err := readings.TicketGroup(e.ctx, e.pool, e.cfg(e.press))
		e.must(err)
		return id
	}
	if e.count(`SELECT COUNT(*) FROM user_groups WHERE id = NULLIF($1, '')::uuid AND name ILIKE '%instandhalt%'`, got()) != 1 {
		t.Error("ohne Auswahl nicht die Instandhaltung")
	}
	planner := e.person("tg", "infrastructure.view", "infrastructure.edit", "fieldsets.manage")
	post := func(path, pattern string, fn http.HandlerFunc, v url.Values) {
		w := e.serve(pattern, fn, e.req("POST", path, planner, v))
		if w.Code >= 400 {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
		}
	}
	post("/infrastructure/"+e.asset+"/measures/"+e.press, "/infrastructure/{id}/measures/{field}", e.h.InfraMeasureSaveWeb,
		url.Values{"active": {"1"}, "group": {atAsset}, "auto_task": {"1"}})
	if got() != atAsset || !e.cfg(e.press).Auto {
		t.Error("Angaben an der Anlage wirken nicht")
	}
	post("/core/fieldsets/fields/"+e.press+"/measure", "/core/fieldsets/fields/{fieldId}/measure", e.h.FieldMeasureSaveWeb,
		url.Values{"active": {"1"}, "kind": {"measure"}, "cycle_type": {"time"}, "cycle_count": {"1"}, "group": {atField}, "auto_task": {"1"}})
	if got() != atField {
		t.Error("die Auswahl an der Messgröße geht nicht vor")
	}
	if e.count(`SELECT COUNT(*) FROM field_measures WHERE field_id = $1::uuid AND auto_task AND ticket_group_id = $2::uuid`, e.press, atField) != 1 {
		t.Error("Messgröße nicht gespeichert")
	}
}