//go:build integration

// Anlagenwerte (0.82.205): Plausibilität, Fälligkeit nach Zeit und Zähler, Zählerplan mit genau
// einem Auftrag, Messpunkte im Wartungsauftrag (Pflicht), automatisches Ticket, Rechte je
// Abteilung sowie Assistent und App.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run Reading ./internal/web/
package web

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"pdh/internal/core/readings"
	"pdh/internal/core/users"
	"pdh/internal/modules/maintenance"
	"pdh/internal/modules/tickets"
	"pdh/pkg/middleware"
)

type readEnv struct {
	*gaugeEnv
	set, asset, user string
	hours, press     string // Zähler „Betriebsstunden“, Messwert „Druck“
}

func newReadEnv(t *testing.T) *readEnv {
	g := newGaugeEnv(t)
	e := &readEnv{gaugeEnv: g}
	g.h.tickets = tickets.NewService(tickets.NewRepository(g.pool))
	g.h.maint = maintenance.NewService(maintenance.NewRepository(g.pool))
	e.user = g.user("rd", "admin", false)
	e.asset = g.infra("Presse ", g.dA, "")
	e.set = g.id(`INSERT INTO field_sets (name, module) VALUES ('Werte ' || $1::text, 'infrastructure') RETURNING id::text`, g.sfx)
	e.hours = g.id(`INSERT INTO field_defs (field_set_id, name, field_type, unit) VALUES ($1::uuid, 'Betriebsstunden', 'number', 'h') RETURNING id::text`, e.set)
	e.press = g.id(`INSERT INTO field_defs (field_set_id, name, field_type, unit) VALUES ($1::uuid, 'Druck', 'number', 'bar') RETURNING id::text`, e.set)
	g.exec(`INSERT INTO field_measures (field_id, kind, max_rise_per_day) VALUES ($1::uuid, 'counter', 100)`, e.hours)
	g.exec(`INSERT INTO field_measures (field_id, kind, min_value, max_value, required, ticket) VALUES ($1::uuid, 'measure', 2, 6, true, true)`, e.press)
	g.exec(`INSERT INTO record_field_sets (module, record_id, field_set_id) VALUES ('infrastructure', $1::uuid, $2::uuid)`, e.asset, e.set)
	t.Cleanup(func() {
		bg := context.Background()
		for _, q := range []string{
			`DELETE FROM tickets WHERE id IN (SELECT ticket_id FROM asset_reading_tickets WHERE infrastructure_id = $1::uuid)`,
			`DELETE FROM maintenance_tasks WHERE infrastructure_id = $1::uuid`,
			`DELETE FROM maintenance_plans WHERE infrastructure_id = $1::uuid`,
			`DELETE FROM asset_readings WHERE infrastructure_id = $1::uuid`,
		} {
			_, _ = g.pool.Exec(bg, q, e.asset)
		}
		_, _ = g.pool.Exec(bg, `DELETE FROM field_sets WHERE id = $1::uuid`, e.set)
	})
	return e
}

func (e *readEnv) write(field, value string, at time.Time, mod ...func(*readings.Entry)) error {
	x := readings.Entry{InfraID: e.asset, FieldID: field, Value: value, MeasuredAt: at, By: e.user, Source: "manual"}
	for _, m := range mod {
		m(&x)
	}
	return e.h.writeReading(e.ctx, x, nil)
}

func (e *readEnv) cfg(field string) readings.Config {
	e.t.Helper()
	c, err := readings.Get(e.ctx, e.pool, e.asset, field)
	e.must(err)
	return c
}

func TestReadingPlausibilityAndDue(t *testing.T) {
	e := newReadEnv(t)
	now := time.Now()
	e.must(e.write(e.hours, "1000", now.AddDate(0, 0, -40)))
	var lower *readings.LowerError
	if err := e.write(e.hours, "900", time.Time{}); !errors.As(err, &lower) {
		t.Fatalf("kleiner Stand: %v", err)
	}
	var rise *readings.RiseError
	if err := e.write(e.hours, "9000", now.AddDate(0, 0, -39)); !errors.As(err, &rise) {
		t.Fatalf("starker Anstieg: %v", err)
	}
	e.must(e.write(e.hours, "1100", now.AddDate(0, 0, -20)))
	e.must(e.write(e.hours, "10", now.AddDate(0, 0, -10), func(x *readings.Entry) { x.Reset, x.Note = true, "getauscht" }))
	e.must(e.write(e.hours, "60", now.AddDate(0, 0, -5)))
	// Zuwachs seit dem ersten Wert: 100 (bis Tausch) + 50 (danach), der Tausch zählt nicht
	got, ok, err := readings.CounterUsage(e.ctx, e.pool, e.asset, e.hours, now.AddDate(0, 0, -40))
	e.must(err)
	if !ok || got != 150 {
		t.Errorf("Zuwachs %v %v, erwartet 150", got, ok)
	}
	var cur string
	e.must(e.pool.QueryRow(e.ctx, `SELECT value FROM record_field_values WHERE record_id = $1::uuid AND field_id = $2::uuid`, e.asset, e.hours).Scan(&cur))
	if cur != "60" {
		t.Errorf("aktueller Wert %q", cur)
	}

	// Zeitzyklus: monatlich
	e.exec(`UPDATE field_measures SET cycle_type = 'time', cycle_unit = 'month', cycle_count = 1 WHERE field_id = $1::uuid`, e.press)
	e.must(e.write(e.press, "4", now.AddDate(0, 0, -5)))
	due := func(at time.Time) bool {
		last, err := readings.Last(e.ctx, e.pool, e.asset, e.press, "")
		e.must(err)
		d, err := readings.Due(e.ctx, e.pool, e.cfg(e.press), last, at)
		e.must(err)
		return d
	}
	if due(now) || !due(now.AddDate(0, 0, 40)) {
		t.Errorf("Zeitzyklus: heute %v, in 40 Tagen %v", due(now), due(now.AddDate(0, 0, 40)))
	}
	// Zählerzyklus: alle 100 h seit dem letzten Wert
	e.exec(`UPDATE field_measures SET cycle_type = 'counter', cycle_field_id = $2::uuid, cycle_count = 100 WHERE field_id = $1::uuid`, e.press, e.hours)
	if due(now) {
		t.Error("Zählerzyklus: ohne Zuwachs nicht fällig")
	}
	e.must(e.write(e.hours, "170", time.Time{}))
	if !due(now) {
		t.Error("Zählerzyklus: 110 h sind fällig")
	}
}

func TestReadingCounterPlanAndSteps(t *testing.T) {
	e := newReadEnv(t)
	e.must(e.write(e.hours, "1000", time.Now().AddDate(0, 0, -30)))
	every := 100.0
	plan, err := e.h.maint.CreatePlan(e.ctx, &maintenance.PlanInput{Name: "Öl " + e.sfx, InfrastructureID: e.asset,
		IntervalUnit: maintenance.UnitMonth, IntervalCount: 1, CounterFieldID: e.hours, CounterMode: maintenance.CounterEvery,
		CounterEvery: &every}, e.user)
	e.must(err)
	open := func() int {
		return e.count(`SELECT COUNT(*) FROM maintenance_tasks WHERE plan_id = $1::uuid AND status::text NOT IN ('done','skipped')`, plan)
	}
	if open() != 0 {
		t.Fatalf("Auftrag vor Erreichen des Zählers: %d", open())
	}
	step := func(v string) {
		e.must(e.write(e.hours, v, time.Time{}))
		_, err := e.h.maint.EnsureCounterPlans(e.ctx, e.asset, e.hours, e.user)
		e.must(err)
	}
	step("1050")
	if open() != 0 {
		t.Fatalf("1050: %d", open())
	}
	step("1100")
	step("1180")
	if open() != 1 {
		t.Fatalf("genau ein Auftrag erwartet, %d", open())
	}
	task := e.id(`SELECT id::text FROM maintenance_tasks WHERE plan_id = $1::uuid`, plan)

	// Ansehen schreibt nichts, zeigt aber die fälligen Messpunkte mit Vorwert
	steps, err := e.h.maint.Steps(e.ctx, task)
	e.must(err)
	if e.count(`SELECT COUNT(*) FROM maintenance_task_steps WHERE task_id = $1::uuid`, task) != 0 {
		t.Error("Ansehen hat Punkte angelegt")
	}
	refs := map[string]*maintenance.TaskStep{}
	for _, s := range steps {
		refs[s.MeasureFieldID] = s
	}
	pr, hr := refs[e.press], refs[e.hours]
	if pr == nil || hr == nil || !pr.Required || hr.Required || hr.PrevValue != "1180" || !maintenance.IsPreviewRef(pr.ID) {
		t.Fatalf("Vorschau: %+v %+v", pr, hr)
	}

	// Pflicht sperrt das Fertigmelden
	_, err = e.h.maint.AddAction(e.ctx, task, "Öl gewechselt", e.user)
	e.must(err)
	err = e.h.maint.CompleteTaskValidated(e.ctx, task, e.user, &maintenance.CompleteTaskInput{}, true)
	if err == nil || !strings.Contains(err.Error(), "Druck") {
		t.Fatalf("Pflichtwert fehlt, Fehler: %v", err)
	}
	save := func(ref, v string, in maintenance.StepSave) (*maintenance.TaskStep, error) {
		in.TaskID, in.StepRef, in.Value, in.UserID = task, ref, v, e.user
		return e.h.maint.SaveStepWith(e.ctx, in)
	}
	var lower *readings.LowerError
	if _, err := save(hr.ID, "5", maintenance.StepSave{}); !errors.As(err, &lower) {
		t.Fatalf("Zähler kleiner: %v", err)
	}
	s, err := save(pr.ID, "9", maintenance.StepSave{})
	e.must(err)
	if s.InRange == nil || *s.InRange {
		t.Errorf("9 bar muss außerhalb liegen: %+v", s.InRange)
	}
	// Ändern desselben Punkts: ein Verlaufseintrag
	v := s.Version
	_, err = save(s.ID, "9,5", maintenance.StepSave{Version: &v})
	e.must(err)
	if n := e.count(`SELECT COUNT(*) FROM asset_readings WHERE task_id = $1::uuid AND voided_at IS NULL`, task); n != 1 {
		t.Errorf("Verlaufseinträge zum Auftrag: %d", n)
	}
	e.must(e.h.maint.CompleteTaskValidated(e.ctx, task, e.user, &maintenance.CompleteTaskInput{}, true))
	// Ausgangswert fortgeschrieben, kein neuer Auftrag
	var base float64
	e.must(e.pool.QueryRow(e.ctx, `SELECT counter_base FROM maintenance_plans WHERE id = $1::uuid`, plan).Scan(&base))
	if base != 1180 || open() != 0 {
		t.Errorf("nach Erledigen: Basis %v, offen %d", base, open())
	}
	step("1279")
	if open() != 0 {
		t.Errorf("1279: %d", open())
	}
	step("1280")
	if open() != 1 {
		t.Errorf("1280: %d", open())
	}
}

func TestReadingTicketOncePerViolation(t *testing.T) {
	e := newReadEnv(t)
	at := time.Now().AddDate(0, 0, -3)
	put := func(v string) {
		at = at.Add(time.Hour)
		e.must(e.write(e.press, v, at))
		id := e.id(`SELECT id::text FROM asset_readings WHERE infrastructure_id = $1::uuid AND field_id = $2::uuid ORDER BY measured_at DESC LIMIT 1`, e.asset, e.press)
		e.h.afterReading(e.ctx, id, e.user)
	}
	n := func() int {
		return e.count(`SELECT COUNT(*) FROM asset_reading_tickets WHERE infrastructure_id = $1::uuid`, e.asset)
	}
	put("4")
	if n() != 0 {
		t.Fatalf("im Bereich: %d Tickets", n())
	}
	put("9")
	put("10")
	if n() != 1 {
		t.Fatalf("genau ein Ticket erwartet, %d", n())
	}
	var origin, label, ticket string
	e.must(e.pool.QueryRow(e.ctx, `SELECT t.id::text, t.origin, t.origin_label FROM asset_reading_tickets a JOIN tickets t ON t.id = a.ticket_id
		WHERE a.infrastructure_id = $1::uuid`, e.asset).Scan(&ticket, &origin, &label))
	if origin == "" || label != readingsOriginLabel {
		t.Errorf("Herkunft %q %q", origin, label)
	}
	e.exec(`UPDATE tickets SET status = 'resolved' WHERE id = $1::uuid`, ticket)
	put("11")
	if n() != 2 {
		t.Errorf("nach dem Lösen ein neues Ticket: %d", n())
	}
	e.exec(`UPDATE field_measures SET ticket = false WHERE field_id = $1::uuid`, e.press)
	e.exec(`UPDATE tickets SET status = 'resolved' WHERE id IN (SELECT ticket_id FROM asset_reading_tickets WHERE infrastructure_id = $1::uuid)`, e.asset)
	put("12")
	if n() != 2 {
		t.Errorf("ohne Haken kein Ticket: %d", n())
	}
}

func TestReadingRightsPerDepartment(t *testing.T) {
	e := newReadEnv(t)
	writer := e.person("rw", "infrastructure.view@"+e.dA, "infrastructure.readings@"+e.dA)
	viewer := e.person("rv", "infrastructure.view@"+e.dA)
	foreign := e.person("rf", "infrastructure.view@"+e.dB, "infrastructure.readings@"+e.dB)
	e.inRepoRoot()
	path := "/infrastructure/" + e.asset + "/readings"
	post := func(uid, v string) int {
		return e.serve("/infrastructure/{id}/readings", e.h.InfraReadingSaveWeb,
			e.req("POST", path, uid, url.Values{"field": {e.press}, "value": {v}})).Code
	}
	if c := post(viewer, "4"); c != http.StatusForbidden {
		t.Errorf("ohne Recht: %d", c)
	}
	if c := post(foreign, "4"); c != http.StatusForbidden {
		t.Errorf("fremde Abteilung: %d", c)
	}
	if c := post(writer, "4,5"); c != http.StatusOK {
		t.Errorf("mit Recht: %d", c)
	}
	if n := e.count(`SELECT COUNT(*) FROM asset_readings WHERE infrastructure_id = $1::uuid`, e.asset); n != 1 {
		t.Errorf("Einträge: %d", n)
	}
	w := e.serve("/infrastructure/{id}/readings", e.h.InfraReadingsWeb, e.req("GET", path, viewer, nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "4,5") || strings.Contains(w.Body.String(), "Wert eintragen") {
		t.Errorf("Ansicht ohne Schreibrecht: %d %s", w.Code, w.Body.String())
	}
	if w := e.serve("/infrastructure/{id}/readings", e.h.InfraReadingsWeb, e.req("GET", path, foreign, nil)); w.Code == http.StatusOK {
		t.Errorf("fremde Abteilung sieht Werte: %d", w.Code)
	}
}

// Reiter „Messwerte“ ohne Messgrößen: Er nennt die Messstellen der Anlage – nur mit dem Recht, sie zu sehen.
func TestReadingTabNamesMeters(t *testing.T) {
	e := newReadEnv(t)
	bare := e.infra("Ofen ", e.dA, "")
	key := "RDM-" + e.sfx
	e.exec(`INSERT INTO energy_meters (meter_key, name, infrastructure_id, kind, unit, formula) VALUES ($1, 'Strom Ofen', $2::uuid, 'instant', 'A', '')`, key, bare)
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM energy_meters WHERE meter_key = $1`, key) })
	sees := e.person("rme", "infrastructure.view@"+e.dA, "energy.view@"+e.dA)
	blind := e.person("rmo", "infrastructure.view@"+e.dA)
	e.inRepoRoot()
	page := func(uid string) string {
		return e.serve("/infrastructure/{id}/readings", e.h.InfraReadingsWeb, e.req("GET", "/infrastructure/"+bare+"/readings", uid, nil)).Body.String()
	}
	if s := page(sees); !strings.Contains(s, "/energy/meters?q="+key) {
		t.Errorf("Messstelle fehlt: %s", s)
	}
	if s := page(blind); strings.Contains(s, key) || !strings.Contains(s, "keine Messgrößen") {
		t.Errorf("ohne Recht: %s", s)
	}
}

// Assistent: kleinerer Zählerstand fragt nach (409 „lower“), mit Grund wird gespeichert.
func TestReadingCompletionStepAsks(t *testing.T) {
	e := newReadEnv(t)
	e.must(e.write(e.hours, "1000", time.Now().AddDate(0, 0, -30)))
	task := e.id(`INSERT INTO maintenance_tasks (title, infrastructure_id, due_date, created_by, assigned_to) VALUES ('W ' || $1::text, $2::uuid, CURRENT_DATE, $3::uuid, $3::uuid) RETURNING id::text`, e.sfx, e.asset, e.user)
	worker := e.person("rc", "maintenance.edit", "maintenance.view")
	steps, err := e.h.maint.Steps(e.ctx, task)
	e.must(err)
	var ref string
	for _, s := range steps {
		if s.MeasureFieldID == e.hours {
			ref = s.ID
		}
	}
	if ref == "" {
		t.Fatal("kein Messpunkt für den Zähler")
	}
	e.inRepoRoot()
	post := func(uid, body string) (int, string) {
		r := httptest.NewRequest("POST", "/complete/maintenance/"+task+"/steps/"+ref, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		ctx := context.WithValue(r.Context(), "user", &users.User{ID: uid, Role: users.Role(e.role)})
		r = r.WithContext(context.WithValue(ctx, middleware.UserIDKey, uid))
		w := e.serve("/complete/{type}/{id}/steps/{stepID}", e.h.CompletionStepWeb, r)
		return w.Code, w.Body.String()
	}
	if c, _ := post(e.person("rn", "maintenance.view"), `{"value":"1001","version":0}`); c != http.StatusForbidden {
		t.Errorf("ohne Recht: %d", c)
	}
	c, b := post(worker, `{"value":"5","version":0}`)
	if c != http.StatusConflict || !strings.Contains(b, `"ask":"lower"`) {
		t.Fatalf("Rückfrage Zähler: %d %s", c, b)
	}
	if c, b = post(worker, `{"value":"5","version":0,"reset":true,"note":"getauscht"}`); c != http.StatusForbidden {
		t.Fatalf("Zählertausch ohne Recht: %d %s", c, b)
	}
	techie := e.person("rt", "maintenance.edit", "maintenance.view", "infrastructure.view", "infrastructure.readings")
	c, b = post(techie, `{"value":"5","version":0,"reset":true,"note":"getauscht"}`)
	if c != http.StatusOK {
		t.Fatalf("Zählertausch: %d %s", c, b)
	}
	if n := e.count(`SELECT COUNT(*) FROM asset_readings WHERE task_id = $1::uuid AND meter_reset AND note = 'getauscht'`, task); n != 1 {
		t.Errorf("Eintrag mit Tausch: %d", n)
	}
}
