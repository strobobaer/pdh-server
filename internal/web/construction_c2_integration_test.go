//go:build integration

// Befunde der Prüfung zu Projektmodus Teil C: Formular kommt beim Handler an, beim Zuweisen wird niemand
// ins Projekt aufgenommen, gespeicherte Anlage zählt, KI-Zugang, Sicht der Prüfliste, Termine, Migration.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run TestConstructionC ./internal/web/
package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"pdh/internal/core/users"
	"pdh/internal/modules/maintenance"
	"pdh/internal/modules/tickets"
)

type cGuardEnv struct {
	*b5Env
	h                   *Handler
	admin, m, y, ticket string
	role                string
	form                url.Values // was beim Handler ankam
	during              func()
	status              int
	router              *chi.Mux
}

// newCGuardEnv: Wurzel-Router wie im Server (Schreibnetz vor der Anmeldung), Anmeldung nur über das Cookie.
func newCGuardEnv(t *testing.T) *cGuardEnv {
	e := &cGuardEnv{b5Env: newB5Env(t)}
	cDrop(e.b5Env)
	tmpl := loadTestTemplates(t)
	e.role = "prg" + e.sfx
	e.admin = e.user("prga", "admin", false)
	e.m = e.user("prgm", e.role, false)
	e.y = e.user("prgy", e.role, false)
	for _, u := range []string{e.m, e.y} {
		e.grant(u, "infrastructure.view", "", true)
		e.grant(u, "tickets.view", "", true)
		e.grant(u, "tickets.edit", "", true)
	}
	e.member(e.m)
	e.build()
	e.ticket = e.id(`INSERT INTO tickets (title, infrastructure_id, created_by) VALUES ('C2 Ticket', $1::uuid, $2::uuid) RETURNING id::text`, e.presse, e.creator)
	e.warm()
	e.h = newB6Handler(e.b5Env)
	e.h.tmpl = tmpl
	e.router = chi.NewRouter()
	e.router.Use(e.h.ConstructionWriteGuard)
	capture := func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		e.form = r.PostForm
		if e.during != nil {
			e.during()
		}
		if e.status != 0 {
			http.Error(w, "kaputt", e.status)
		}
	}
	e.router.Post("/tickets", capture)
	e.router.Post("/tickets/{id}/edit", capture)
	e.router.Post("/tickets/{id}/infrastructure-web", capture)
	e.router.Post("/faults/{id}/people", capture)
	e.router.Post("/tasks/{id}/edit", capture)
	e.router.Post("/planner/maintenance-visits/{id}", capture)
	e.router.Post("/maintenance/visits/{id}/staff", capture)
	e.router.With(e.h.authMiddleware).Post("/records/{refType}/{id}/people", e.h.RecordPeopleWeb)
	return e
}

func (e *cGuardEnv) post(uid, path string, form url.Values) *httptest.ResponseRecorder {
	e.form = nil
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(&http.Cookie{Name: "pdh_token", Value: e.token(uid)})
	rec := httptest.NewRecorder()
	e.router.ServeHTTP(rec, req)
	return rec
}

func (e *cGuardEnv) isMember(uid string) bool {
	var ok bool
	e.must(e.pool.QueryRow(e.ctx, `SELECT EXISTS (SELECT 1 FROM project_members WHERE project_id = $1::uuid AND user_id = $2::uuid)`, e.project, uid).Scan(&ok))
	return ok
}

func (e *cGuardEnv) assignee() string {
	return e.id(`SELECT COALESCE(assigned_to::text, '') FROM tickets WHERE id = $1::uuid`, e.ticket)
}

func TestConstructionCGuardForm(t *testing.T) {
	e := newCGuardEnv(t)
	people := "/records/ticket/" + e.ticket + "/people"

	// das Formular kommt beim Handler an – beim Mitglied und beim Anlegen
	for name, c := range map[string]struct {
		uid, path string
		form      url.Values
	}{
		"Mitglied": {e.m, "/tickets/" + e.ticket + "/edit", url.Values{"assigned_to": {e.m}, "title": {"x"}}},
		"Anlegen":  {e.admin, "/tickets", url.Values{"infrastructure_id": {e.presse}, "assigned_to": {e.m}, "title": {"x"}}},
	} {
		if rec := e.post(c.uid, c.path, c.form); e.form.Get("title") != "x" || e.form.Get("assigned_to") == "" {
			t.Errorf("%s: Formular beim Handler %v (HTTP %d %s)", name, e.form, rec.Code, rec.Body.String())
		}
	}
	// echter Weg: gespeichert
	if rec := e.post(e.admin, people, url.Values{"assigned_to": {e.m}}); e.assignee() != e.m {
		t.Errorf("Zuständigkeit: HTTP %d %s, zugewiesen %q", rec.Code, rec.Body.String(), e.assignee())
	}
}

func TestConstructionCGuardMembership(t *testing.T) {
	e := newCGuardEnv(t)

	// Zuweisen nimmt niemanden ins Projekt auf, auch nicht mit dem früheren Feld
	add := url.Values{"infrastructure_id": {e.presse}, "assigned_to": {e.y}, "add_project_members": {"1"}}
	if rec := e.post(e.admin, "/tickets", add); rec.Code != http.StatusConflict || e.form != nil || e.isMember(e.y) {
		t.Errorf("Anlegen mit Nicht-Mitglied: HTTP %d, angekommen %v, Mitglied %v", rec.Code, e.form != nil, e.isMember(e.y))
	}
	// während des Speicherns lässt sich das Mitglied nicht entfernen
	var removeErr error
	e.during = func() {
		// Zeitgrenze in der Datenbank: Ein nur hier abgebrochenes Löschen führte der Server nach der Sperre noch aus.
		removeErr = pgx.BeginFunc(context.Background(), e.pool, func(tx pgx.Tx) error {
			if _, err := tx.Exec(context.Background(), `SET LOCAL lock_timeout = '700ms'`); err != nil {
				return err
			}
			_, err := tx.Exec(context.Background(), `DELETE FROM project_members WHERE project_id = $1::uuid AND user_id = $2::uuid`, e.project, e.m)
			return err
		})
	}
	if rec := e.post(e.m, "/tickets/"+e.ticket+"/edit", url.Values{"assigned_to": {e.m}}); e.form == nil || removeErr == nil || !e.isMember(e.m) {
		t.Errorf("Entfernen während des Speicherns: HTTP %d, Fehler %v, Mitglied %v", rec.Code, removeErr, e.isMember(e.m))
	}
}

// Umhängen und dabei nur ein Zuweisungsfeld ändern: die unveränderten Felder werden mitgeprüft.
func TestConstructionCGuardMoveKept(t *testing.T) {
	e := newCGuardEnv(t)
	frei := e.infra("C2 frei ", e.deptA, "")
	task := e.id(`INSERT INTO tasks (title, infrastructure_id, responsible_to, created_by) VALUES ('C2 Aufgabe', $1::uuid, $2::uuid, $3::uuid) RETURNING id::text`, frei, e.y, e.creator)
	save := func() (int, bool) {
		saved := false
		e.during = func() { saved = true }
		req := httptest.NewRequest(http.MethodPost, "/tasks/"+task+"/edit",
			strings.NewReader(`{"infrastructure_id":"`+e.presse+`","assigned_to_ids":["`+e.m+`"]}`))
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(&http.Cookie{Name: "pdh_token", Value: e.token(e.admin)})
		rec := httptest.NewRecorder()
		e.router.ServeHTTP(rec, req)
		return rec.Code, saved
	}
	if code, saved := save(); code != http.StatusConflict || saved {
		t.Errorf("unveränderte Verantwortliche außerhalb des Projekts: HTTP %d, gespeichert %v", code, saved)
	}
	// die ersetzte Zuständigenliste zählt nicht mehr
	e.exec(`UPDATE tasks SET responsible_to = NULL WHERE id = $1::uuid`, task)
	e.exec(`INSERT INTO task_assignees (task_id, user_id) VALUES ($1::uuid, $2::uuid)`, task, e.y)
	if code, saved := save(); !saved {
		t.Errorf("ersetzte Zuständige blockieren das Umhängen: HTTP %d", code)
	}
}

func TestConstructionCGuardAsset(t *testing.T) {
	e := newCGuardEnv(t)
	frei := e.infra("C2 frei ", e.deptA, "")

	// eine mitgeschickte fremde Anlage hebt die Prüfung nicht auf
	if rec := e.post(e.admin, "/records/ticket/"+e.ticket+"/people", url.Values{"assigned_to": {e.y}, "infrastructure_id": {frei}}); rec.Code != http.StatusConflict || e.assignee() != "" {
		t.Errorf("fremde Anlage im Formular: HTTP %d, zugewiesen %q", rec.Code, e.assignee())
	}
	// Umhängen an die Anlage im Bau prüft die schon Zuständigen
	e.exec(`UPDATE tickets SET infrastructure_id = $2::uuid, assigned_to = $3::uuid WHERE id = $1::uuid`, e.ticket, frei, e.y)
	if rec := e.post(e.admin, "/tickets/"+e.ticket+"/infrastructure-web", url.Values{"infrastructure_id": {e.presse}}); rec.Code != http.StatusConflict || e.form != nil {
		t.Errorf("Umhängen mit Nicht-Mitglied: HTTP %d, angekommen %v", rec.Code, e.form)
	}
	e.exec(`UPDATE tickets SET assigned_to = $2::uuid WHERE id = $1::uuid`, e.ticket, e.m)
	if rec := e.post(e.admin, "/tickets/"+e.ticket+"/infrastructure-web", url.Values{"infrastructure_id": {e.presse}}); e.form.Get("infrastructure_id") != e.presse {
		t.Errorf("Umhängen mit Mitglied: HTTP %d %s", rec.Code, rec.Body.String())
	}
}

func TestConstructionCMCP(t *testing.T) {
	e := newCGuardEnv(t)
	r := withUser(httptest.NewRequest(http.MethodPost, "/mcp", nil), &users.User{ID: e.admin, Role: "admin", Active: true})
	raw := func(m map[string]any) json.RawMessage { b, _ := json.Marshal(m); return b }
	_, err := e.h.mcpWorkCreate(r, raw(map[string]any{"type": "ticket", "title": "C2 KI " + e.sfx, "asset_id": e.presse, "assignees": []string{e.y}}))
	if err == nil || !strings.Contains(err.Error(), "Kein Projektmitglied") {
		t.Errorf("KI legt an: %v", err)
	}
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer func() { _ = tx.Rollback(context.Background()) }()
	if err := e.h.constructionAssignDenied(r.Context(), tx, e.presse, []string{e.m}); err != nil {
		t.Errorf("Mitglied: %v", err)
	}
	if err := e.h.constructionAssignDenied(r.Context(), tx, e.presse, []string{e.y}); err == nil {
		t.Error("Nicht-Mitglied: keine Ablehnung")
	}
}

func TestConstructionCChecklistSight(t *testing.T) {
	e := newB5Env(t)
	cDrop(e)
	other := e.dept("C2 andere ")
	e.exec(`UPDATE infrastructure SET department_id = $2::uuid WHERE id = $1::uuid`, e.presse, other)
	u := e.user("prsu", "prs"+e.sfx, false) // Sonderrecht, sieht nur Abteilung A, kein Mitglied
	e.grant(u, "infrastructure.construction", "", true)
	e.grant(u, "infrastructure.view", e.deptA, true)
	e.grant(u, "faults.view", e.deptA, true)
	e.build()
	e.exec(`INSERT INTO faults (title, infrastructure_id, created_by) VALUES ('C2 verdeckt', $1::uuid, $2::uuid)`, e.presse, e.creator)
	ob := e.id(`INSERT INTO infra_obligations (infrastructure_id, kind, title) VALUES ($1::uuid, 'specification', 'C2 verdeckt') RETURNING id::text`, e.presse)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM infra_obligations WHERE id = $1::uuid`, ob)
	})
	e.warm()
	h := newB6Handler(e)
	r := withUser(httptest.NewRequest(http.MethodGet, "/", nil), &users.User{ID: u, Role: users.Role("prs" + e.sfx), Active: true})
	list, err := h.handoverChecks(r, e.pool, "de", e.linie)
	e.must(err)
	for _, it := range list.Items {
		if strings.HasPrefix(it.Label, "Keine offenen") && (!it.OK || strings.Contains(it.Detail, "offen")) {
			t.Errorf("verdeckte Störung gezählt: %+v", it)
		}
		if strings.HasPrefix(it.Label, "Pflichtenheft") && (!it.Unknown || strings.Contains(it.Detail, "abgenommen")) {
			t.Errorf("verdecktes Pflichtenheft gezählt: %+v", it)
		}
	}
}

// Die Mitgliedschaft wird in der Schreibtransaktion geprüft: ein gleichzeitiges Entfernen kommt nicht durch.
func TestConstructionCMCPRemoved(t *testing.T) {
	e := newCGuardEnv(t)
	e.h.tickets = tickets.NewService(tickets.NewRepository(e.pool))
	r := withUser(httptest.NewRequest(http.MethodPost, "/mcp", nil), &users.User{ID: e.admin, Role: "admin", Active: true})
	raw := func(m map[string]any) json.RawMessage { b, _ := json.Marshal(m); return b }
	stand, err := e.h.mcpWorkStand(e.ctx, "ticket", e.ticket)
	e.must(err)
	for name, call := range map[string]func() error{
		"ändern": func() error {
			_, err := e.h.mcpWorkUpdate(r, raw(map[string]any{"type": "ticket", "id": e.ticket, "stand": stand, "assignees": []string{e.m}}))
			return err
		},
		"anlegen": func() error {
			_, err := e.h.mcpWorkCreate(r, raw(map[string]any{"type": "ticket", "title": "C2 KI " + e.sfx, "asset_id": e.presse, "assignees": []string{e.m}}))
			return err
		},
	} {
		e.exec(`INSERT INTO project_members (project_id, user_id) VALUES ($1::uuid, $2::uuid) ON CONFLICT DO NOTHING`, e.project, e.m)
		e.h.forgetConstruction()
		tx, err := e.pool.Begin(e.ctx)
		e.must(err)
		_, err = tx.Exec(e.ctx, `DELETE FROM project_members WHERE project_id = $1::uuid AND user_id = $2::uuid`, e.project, e.m)
		e.must(err)
		done := make(chan error, 1)
		go func() { done <- call() }()
		time.Sleep(800 * time.Millisecond)
		e.must(tx.Commit(e.ctx))
		if err := <-done; err == nil || !strings.Contains(err.Error(), "Kein Projektmitglied") {
			t.Errorf("KI %s während des Entfernens: %v", name, err)
		}
	}
}

// Wer nicht alles sieht, braucht immer einen Grund – ob es Verborgenes gibt oder nicht, verrät nichts.
func TestConstructionCHandoverPartial(t *testing.T) {
	for _, hidden := range []bool{true, false} {
		t.Run(map[bool]string{true: "verborgen offen", false: "nichts offen"}[hidden], func(t *testing.T) {
			e := newB5Env(t)
			cDrop(e)
			other := e.dept("C2 andere ")
			e.exec(`UPDATE infrastructure SET department_id = $2::uuid WHERE id = $1::uuid`, e.presse, other)
			u := e.user("prhp", "prp"+e.sfx, false)
			e.grant(u, "infrastructure.construction", "", true)
			e.grant(u, "infrastructure.view", e.deptA, true)
			e.grant(u, "infrastructure.edit", e.deptA, true)
			e.grant(u, "faults.view", e.deptA, true)
			e.member(u)
			e.exec(`UPDATE users SET ui_frame = 'new' WHERE id = $1::uuid`, u)
			assets := []string{e.linie}
			if !hidden {
				assets = append(assets, e.presse)
			}
			for _, asset := range assets {
				e.exec(`INSERT INTO infra_obligations (infrastructure_id, kind, title, status, last_done)
					SELECT $1::uuid, k, 'C2 erfüllt', CASE WHEN k = 'specification' THEN 'accepted' ELSE '' END, CURRENT_DATE
					FROM unnest(ARRAY['specification','risk_assessment','acceptance','cybersecurity']) k`, asset)
			}
			t.Cleanup(func() {
				_, _ = e.pool.Exec(context.Background(), `DELETE FROM infra_obligations WHERE infrastructure_id = ANY($1::uuid[])`, []string{e.linie, e.presse})
			})
			e.build()
			e.warm()
			h := newB6Handler(e)
			h.constructionSwitch = true
			h.tmpl = loadTestTemplates(t)
			router := chi.NewRouter()
			router.Post("/infrastructure/{id}/construction/off", h.InfraConstructionOffWeb)
			usr := &users.User{ID: u, Role: users.Role("prp" + e.sfx), Active: true}
			r := withUser(httptest.NewRequest(http.MethodGet, "/", nil), usr)
			list, err := h.handoverChecks(r, e.pool, "de", e.linie)
			e.must(err)
			rec := httptest.NewRecorder()
			h.renderFragment(rec, "construction-card", constructionCard{Show: true, CanSwitch: true, On: true, NewFrame: true, InfraID: e.linie, Handover: &list})
			if got := rec.Body.String(); list.Open != 0 || !strings.Contains(got, `name="reason"`) || !strings.Contains(got, "nicht alles") {
				t.Errorf("Karte (offen %d): %s", list.Open, got)
			}
			v, err := loadListHandover(h, context.WithValue(e.ctx, "user", usr), u, WidgetInstance{}, func(string) bool { return true })
			e.must(err)
			if items, _ := v.([]listItem); len(items) == 0 || strings.Contains(items[0].Sub, "bereit") {
				t.Errorf("Widget: %+v", v)
			}
			// auch mit sichtbaren offenen Punkten bleibt der Hinweis
			fault := e.id(`INSERT INTO faults (title, infrastructure_id, created_by) VALUES ('C2 sichtbar', $1::uuid, $2::uuid) RETURNING id::text`, e.linie, e.creator)
			v, err = loadListHandover(h, context.WithValue(e.ctx, "user", usr), u, WidgetInstance{}, func(string) bool { return true })
			e.must(err)
			if items, _ := v.([]listItem); len(items) == 0 || !strings.Contains(items[0].Sub, "offene Punkte") || !strings.Contains(items[0].Sub, "soweit für dich sichtbar") {
				t.Errorf("Widget mit offenen Punkten: %+v", v)
			}
			e.exec(`DELETE FROM faults WHERE id = $1::uuid`, fault)
			post := func(form url.Values) string {
				req := withUser(httptest.NewRequest(http.MethodPost, "/infrastructure/"+e.linie+"/construction/off", strings.NewReader(form.Encode())), usr)
				req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
				rec := httptest.NewRecorder()
				router.ServeHTTP(rec, req)
				s, _ := url.QueryUnescape(rec.Header().Get("Location"))
				return s
			}
			mark := func() string {
				return e.id(`SELECT COALESCE(construction_project_id::text, '') FROM infrastructure WHERE id = $1::uuid`, e.linie)
			}
			if loc := post(url.Values{}); mark() == "" || !strings.Contains(loc, "nicht alles") {
				t.Fatalf("ohne Grund übergeben: %s", loc)
			}
			if loc := post(url.Values{"reason": {"Rest folgt"}}); mark() != "" {
				t.Fatalf("mit Grund: %s", loc)
			}
			msg := e.id(`SELECT message FROM record_history WHERE ref_type = 'infrastructure' AND ref_id = $1::uuid
				AND message LIKE 'Projektmodus beendet%' ORDER BY created_at DESC LIMIT 1`, e.linie)
			if !strings.Contains(msg, "Rest folgt") || strings.Contains(msg, "Offene Punkte") {
				t.Errorf("Historie: %s", msg)
			}
		})
	}
}

// Nur die gesperrte Mitgliedschaft zählt: wer erst nach der Sperre aufgenommen wird, gilt nicht als Mitglied.
func TestConstructionCLockedOnly(t *testing.T) {
	e := newCGuardEnv(t)
	denied := func() error {
		tx, err := e.pool.Begin(e.ctx)
		e.must(err)
		defer func() { _ = tx.Rollback(context.Background()) }()
		return e.h.constructionAssignDenied(e.ctx, tx, e.presse, []string{e.y})
	}
	constructionAfterLock = func() {
		e.exec(`INSERT INTO project_members (project_id, user_id) VALUES ($1::uuid, $2::uuid) ON CONFLICT DO NOTHING`, e.project, e.y)
	}
	t.Cleanup(func() { constructionAfterLock = func() {} })
	if err := denied(); err == nil {
		t.Error("nach der Sperre aufgenommen: nicht abgelehnt")
	}
	constructionAfterLock = func() {}
	// die Projektleitung zählt ohne Eintrag in der Mitgliederliste
	e.exec(`DELETE FROM project_members WHERE project_id = $1::uuid AND user_id = $2::uuid`, e.project, e.y)
	e.exec(`UPDATE projects SET responsible_to = $2::uuid WHERE id = $1::uuid`, e.project, e.y)
	if err := denied(); err != nil {
		t.Errorf("Projektleitung: %v", err)
	}
}

// Nach der Übergabe gilt die Arbeitstag-Regel: der Rhythmus bleibt, der Termin liegt am Arbeitstag davor.
func TestConstructionCResumeWorkday(t *testing.T) {
	e := newB5Env(t)
	cDrop(e)
	admin := e.user("prrw", "admin", false)
	e.warm()
	svc := maintenance.NewService(maintenance.NewRepository(e.pool))
	sat := time.Now().AddDate(0, 0, 14)
	sat = time.Date(sat.Year(), sat.Month(), sat.Day()+int((time.Saturday-sat.Weekday()+7)%7), 0, 0, 0, 0, time.Local)
	plan, err := svc.CreatePlan(e.ctx, &maintenance.PlanInput{Name: "C2 Woche " + e.sfx, InfrastructureID: e.presse, IntervalUnit: maintenance.UnitWeek,
		IntervalCount: 1, NextDueAt: time.Now().Format("2006-01-02"), Priority: maintenance.PrioMedium, Type: maintenance.PlanPreventive}, admin)
	e.must(err)
	e.exec(`DELETE FROM maintenance_tasks WHERE plan_id = $1::uuid`, plan)
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	_, err = svc.Repo().ResumeAfterHandover(e.ctx, tx, []string{e.presse}, sat, true)
	e.must(err)
	e.must(tx.Commit(e.ctx))
	next := sat.AddDate(0, 0, 7).Format("2006-01-02")
	if got := e.id(`SELECT pdh_local_day(next_due_at)::text FROM maintenance_plans WHERE id = $1::uuid`, plan); got != next {
		t.Errorf("Rhythmustag %s statt %s", got, next)
	}
	want := sat.AddDate(0, 0, 6).Format("2006-01-02")
	if got := e.id(`SELECT COALESCE((SELECT day::text FROM maintenance_visits WHERE plan_id = $1::uuid AND state = 'planned' AND calc_day = $2::date), '')`, plan, next); got != want {
		t.Errorf("Termin am %q statt %s", got, want)
	}
}

// Geplante Wartungstermine: wer dort neu besetzt wird, muss Mitglied sein.
func TestConstructionCGuardVisit(t *testing.T) {
	e := newCGuardEnv(t)
	plan := e.id(`INSERT INTO maintenance_plans (name, infrastructure_id, interval_unit, interval_count, next_due_at, created_by)
		VALUES ('C2 Termin ' || $2, $1::uuid, 'month', 1, NOW() + interval '30 days', $3::uuid) RETURNING id::text`, e.presse, e.sfx, e.creator)
	visit := e.id(`INSERT INTO maintenance_visits (plan_id, calc_day, day) VALUES ($1::uuid, CURRENT_DATE + 30, CURRENT_DATE + 30) RETURNING id::text`, plan)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM maintenance_visits WHERE plan_id = $1::uuid`, plan)
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM maintenance_plans WHERE id = $1::uuid`, plan)
	})
	planner := "/planner/maintenance-visits/" + visit
	staff := func(person string) (int, bool) {
		reached := false
		e.during = func() { reached = true }
		defer func() { e.during = nil }()
		req := httptest.NewRequest(http.MethodPost, "/maintenance/visits/"+visit+"/staff", strings.NewReader(`{"assigned_to":"`+person+`"}`))
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(&http.Cookie{Name: "pdh_token", Value: e.token(e.admin)})
		rec := httptest.NewRecorder()
		e.router.ServeHTTP(rec, req)
		return rec.Code, reached
	}
	if rec := e.post(e.admin, planner, url.Values{"assigned_to": {e.y}, "due_date": {"2030-01-07"}}); rec.Code != http.StatusConflict || e.form != nil {
		t.Errorf("Planer mit Nicht-Mitglied: HTTP %d, angekommen %v", rec.Code, e.form)
	}
	if code, reached := staff(e.y); code != http.StatusConflict || reached {
		t.Errorf("Besetzung mit Nicht-Mitglied: HTTP %d, angekommen %v", code, reached)
	}
	if rec := e.post(e.admin, planner, url.Values{"assigned_to": {e.m}, "due_date": {"2030-01-07"}}); e.form.Get("assigned_to") != e.m {
		t.Errorf("Planer mit Mitglied: HTTP %d %s", rec.Code, rec.Body.String())
	}
	// wer schon am Termin steht, bleibt unbehelligt
	e.exec(`UPDATE maintenance_visits SET assigned_to = $2::uuid WHERE id = $1::uuid`, visit, e.y)
	if code, reached := staff(e.y); !reached {
		t.Errorf("bisherige Person: HTTP %d", code)
	}
}

// Unvollständiger Stand (Ladefehler): eine darin fehlende Anlage im Bau wird trotzdem nicht frei zugewiesen.
func TestConstructionCGuardDegraded(t *testing.T) {
	e := newCGuardEnv(t)
	e.h.construction = &constructionCache{load: func(context.Context) (*constructionSnapshot, error) {
		return &constructionSnapshot{Degraded: true, Infra: map[string]constructionInfo{}, People: map[string]map[string]bool{},
			Lead: map[string]string{}, Name: map[string]string{}}, nil
	}}
	if rec := e.post(e.admin, "/records/ticket/"+e.ticket+"/people", url.Values{"assigned_to": {e.y}}); e.assignee() != "" {
		t.Errorf("Zuweisung bei unvollständigem Stand: HTTP %d, zugewiesen %q", rec.Code, e.assignee())
	}
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer func() { _ = tx.Rollback(context.Background()) }()
	if err := e.h.constructionAssignDenied(e.ctx, tx, e.presse, []string{e.y}); err == nil {
		t.Error("KI-Zugang bei unvollständigem Stand: nicht abgelehnt")
	}
	// Anlagen ohne Bau bleiben zuweisbar
	frei := e.infra("C2 frei ", e.deptA, "")
	if err := e.h.constructionAssignDenied(e.ctx, tx, frei, []string{e.y}); err != nil {
		t.Errorf("Anlage ohne Bau: %v", err)
	}
}

func TestConstructionCResume(t *testing.T) {
	e := newB5Env(t)
	cDrop(e)
	admin := e.user("prrv", "admin", false)
	e.warm()
	svc := maintenance.NewService(maintenance.NewRepository(e.pool))
	now := time.Now()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)
	next := today.AddDate(0, 0, 40)
	plan, err := svc.CreatePlan(e.ctx, &maintenance.PlanInput{Name: "C2 Plan " + e.sfx, InfrastructureID: e.presse, IntervalUnit: maintenance.UnitMonth,
		IntervalCount: 3, NextDueAt: next.Format("2006-01-02"), Priority: maintenance.PrioMedium, Type: maintenance.PlanPreventive}, admin)
	e.must(err)
	e.exec(`DELETE FROM maintenance_tasks WHERE plan_id = $1::uuid`, plan)
	_, err = svc.GenerateYearPlan(e.ctx, plan, admin)
	e.must(err)
	// ein Termin wurde vor die Übergabe vorgezogen: der Rhythmustag darf nicht verloren gehen
	e.exec(`UPDATE maintenance_visits SET day = $3::date, date_manual = TRUE WHERE plan_id = $1::uuid AND calc_day = $2::date`,
		plan, next.Format("2006-01-02"), today.AddDate(0, 0, -5).Format("2006-01-02"))
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	_, err = svc.Repo().ResumeAfterHandover(e.ctx, tx, []string{e.linie, e.presse}, today, false)
	e.must(err)
	e.must(tx.Commit(e.ctx))
	var n int
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM maintenance_visits WHERE plan_id = $1::uuid AND state = 'planned' AND calc_day = $2::date`,
		plan, next.Format("2006-01-02")).Scan(&n))
	if n != 1 {
		t.Errorf("vorgezogener Termin verloren: %d geplante Termine am %s", n, next.Format("2006-01-02"))
	}

	// Pläne an weiterhin gekennzeichneten Anlagen bleiben unberührt (nur ohne Auslöser herstellbar)
	tx, err = e.pool.Begin(e.ctx)
	e.must(err)
	defer func() { _ = tx.Rollback(context.Background()) }()
	_, err = tx.Exec(e.ctx, `ALTER TABLE infrastructure DISABLE TRIGGER trg_infra_construction_check`)
	e.must(err)
	_, err = tx.Exec(e.ctx, `UPDATE infrastructure SET construction_project_id = $1::uuid, construction_since = NOW() WHERE id = $2::uuid`, e.project, e.presse)
	e.must(err)
	ids, err := svc.Repo().ResumeAfterHandover(e.ctx, tx, []string{e.linie, e.presse}, today, false)
	e.must(err)
	if len(ids) != 0 {
		t.Errorf("Plan im Bau wurde zurückgesetzt: %v", ids)
	}
}

func TestConstructionCMigration(t *testing.T) {
	e := newB5Env(t)
	sql, err := os.ReadFile("../../migrations/503_obligation_acceptance.up.sql")
	e.must(err)
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer func() { _ = tx.Rollback(context.Background()) }()
	_, err = tx.Exec(e.ctx, `ALTER TABLE infra_obligations ADD CONSTRAINT c2_fremd CHECK (kind <> 'zzz')`)
	e.must(err)
	_, err = tx.Exec(e.ctx, string(sql))
	e.must(err)
	var n int
	e.must(tx.QueryRow(e.ctx, `SELECT count(*) FROM pg_constraint WHERE conrelid = 'infra_obligations'::regclass AND conname = 'c2_fremd'`).Scan(&n))
	if n != 1 {
		t.Error("Migration 503 hat einen fremden CHECK gelöscht")
	}
}

// Der klassische Rahmen bleibt, wie er war; beim Zuweisen gibt es keinen Haken zum Aufnehmen.
func TestConstructionCFrames(t *testing.T) {
	e := newCGuardEnv(t)
	render := func(name string, data any) string {
		rec := httptest.NewRecorder()
		e.h.renderFragment(rec, name, data)
		return rec.Body.String()
	}
	card := constructionCard{Show: true, CanSwitch: true, On: true, InfraID: e.linie, Handover: &handoverList{}}
	if old := render("construction-card", card); !strings.Contains(old, "Projektmodus beenden") || strings.Contains(old, "In Betrieb übergeben") {
		t.Errorf("klassischer Rahmen: %s", old)
	}
	card.NewFrame = true
	if got := render("construction-card", card); !strings.Contains(got, "In Betrieb übergeben") {
		t.Errorf("neuer Rahmen: %s", got)
	}
	got := render("construction-assign", constructionAssignData{Lang: "de"})
	if strings.Contains(got, "checkbox") || !strings.Contains(got, "data-cm-warn") {
		t.Errorf("Zuweisungs-Hinweis: %s", got)
	}
}

// Ein Lesefehler beim Vorgang oder Termin darf die Mitgliedsprüfung nicht überspringen.
func TestConstructionCGuardReadError(t *testing.T) {
	e := newCGuardEnv(t)
	ctx, cancel := context.WithCancel(e.ctx)
	cancel()
	for _, path := range []string{"/maintenance/visits/" + e.ticket + "/staff", "/records/ticket/" + e.ticket + "/people"} {
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, path, strings.NewReader(url.Values{"assigned_to": {e.y}}.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		if _, refused := e.h.constructionAssignCheck(rec, req); !refused {
			t.Errorf("%s: Lesefehler lässt die Zuweisung durch (HTTP %d)", path, rec.Code)
		}
	}
}
