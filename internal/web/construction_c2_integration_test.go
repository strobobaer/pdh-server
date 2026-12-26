//go:build integration

// Befunde der Prüfung zu Projektmodus Teil C: Formular kommt beim Handler an, Aufnahme ins Projekt nur mit
// gespeichertem Vorgang, gespeicherte Anlage zählt, KI-Zugang, Sicht der Prüfliste, Termine, Migration.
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

	"pdh/internal/core/users"
	"pdh/internal/modules/maintenance"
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

	// das Formular kommt beim Handler an – beim Mitglied, beim Anlegen und mit dem Haken
	for name, c := range map[string]struct {
		uid, path string
		form      url.Values
	}{
		"Mitglied":  {e.m, "/tickets/" + e.ticket + "/edit", url.Values{"assigned_to": {e.m}, "title": {"x"}}},
		"Anlegen":   {e.admin, "/tickets", url.Values{"infrastructure_id": {e.presse}, "assigned_to": {e.m}, "title": {"x"}}},
		"mit Haken": {e.admin, "/tickets", url.Values{"infrastructure_id": {e.presse}, "assigned_to": {e.y}, "title": {"x"}, "add_project_members": {"1"}}},
	} {
		if rec := e.post(c.uid, c.path, c.form); e.form.Get("title") != "x" || e.form.Get("assigned_to") == "" {
			t.Errorf("%s: Formular beim Handler %v (HTTP %d %s)", name, e.form, rec.Code, rec.Body.String())
		}
	}
	e.exec(`DELETE FROM project_members WHERE project_id = $1::uuid AND user_id = $2::uuid`, e.project, e.y)

	// echter Weg: gespeichert und erst dann Mitglied
	if rec := e.post(e.admin, people, url.Values{"assigned_to": {e.y}, "add_project_members": {"1"}}); e.assignee() != e.y || !e.isMember(e.y) {
		t.Errorf("Zuständigkeit: HTTP %d %s, zugewiesen %q, Mitglied %v", rec.Code, rec.Body.String(), e.assignee(), e.isMember(e.y))
	}
}

func TestConstructionCGuardMembership(t *testing.T) {
	e := newCGuardEnv(t)
	add := url.Values{"infrastructure_id": {e.presse}, "assigned_to": {e.y}, "add_project_members": {"1"}}

	// Speichern schlägt fehl: keine Aufnahme
	e.status = http.StatusInternalServerError
	if rec := e.post(e.admin, "/tickets", add); e.form == nil || e.isMember(e.y) {
		t.Errorf("Fehler beim Anlegen: HTTP %d, angekommen %v, Mitglied %v", rec.Code, e.form != nil, e.isMember(e.y))
	}
	// Vorgang danach nicht zugewiesen: keine Aufnahme
	e.status = 0
	if e.post(e.admin, "/tickets/"+e.ticket+"/edit", url.Values{"assigned_to": {e.y}, "add_project_members": {"1"}}); e.isMember(e.y) {
		t.Error("nicht gespeicherte Zuweisung hat die Person aufgenommen")
	}
	// während des Speicherns lässt sich das Mitglied nicht entfernen
	var removeErr error
	e.during = func() {
		ctx, cancel := context.WithTimeout(context.Background(), 700*time.Millisecond)
		defer cancel()
		_, removeErr = e.pool.Exec(ctx, `DELETE FROM project_members WHERE project_id = $1::uuid AND user_id = $2::uuid`, e.project, e.m)
	}
	if rec := e.post(e.m, "/tickets/"+e.ticket+"/edit", url.Values{"assigned_to": {e.m}}); e.form == nil || removeErr == nil || !e.isMember(e.m) {
		t.Errorf("Entfernen während des Speicherns: HTTP %d, Fehler %v, Mitglied %v", rec.Code, removeErr, e.isMember(e.m))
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
	if err := e.h.constructionAssignDenied(r.Context(), e.presse, []string{e.m}); err != nil {
		t.Errorf("Mitglied: %v", err)
	}
	if err := e.h.constructionAssignDenied(r.Context(), e.presse, []string{e.y}); err == nil {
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

// Der klassische Rahmen bleibt, wie er war; der Haken „ins Projekt aufnehmen“ geht nur angehakt mit.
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
	got := render("construction-assign", constructionAssignData{CanAdd: true, Lang: "de"})
	if strings.Contains(got, `name="add_project_members"`) || !strings.Contains(got, "data-cm-add") {
		t.Errorf("Haken geht ungeprüft mit: %s", got)
	}
}
