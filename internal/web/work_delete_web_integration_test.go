//go:build integration

package web

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/timecheck"
	"pdh/internal/modules/projects"
	"pdh/pkg/database"
)

// Löschen aus dem Menüband: gebuchte Zeit hält die Aufgabe, ohne Buchung ist sie weg; ein Projekt geht, seine Aufgaben bleiben.
func TestDeleteWebTaskAndProjectIntegration(t *testing.T) {
	e := newMCPDelEnv(t)
	e.h.projects = projects.NewService(projects.NewRepository(e.pool))
	boss := e.user("del-web", "admin", false)
	post := func(fn http.HandlerFunc, id string) *httptest.ResponseRecorder {
		rc := chi.NewRouteContext()
		rc.URLParams.Add("id", id)
		req := httptest.NewRequest("POST", "/x/"+id+"/delete-web", nil)
		rec := httptest.NewRecorder()
		fn(rec, req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rc)))
		return rec
	}
	booked := e.task("mit Zeit", boss, "")
	e.book(booked, boss)
	if rec := post(e.h.TaskDeleteWeb, booked); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "Zeit gebucht") || !e.exists(booked) {
		t.Errorf("gebuchte Zeit: %d %s", rec.Code, rec.Body.String())
	}
	free := e.task("frei", boss, "")
	if rec := post(e.h.TaskDeleteWeb, free); rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/tasks" || e.exists(free) {
		t.Errorf("ohne Buchung: %d %s", rec.Code, rec.Body.String())
	}
	pid := e.id(`INSERT INTO projects (name, created_by) VALUES ('del-web', $1::uuid) RETURNING id::text`, boss)
	member := e.task("im Projekt", boss, "")
	e.exec(`UPDATE tasks SET project_id = $2::uuid WHERE id = $1::uuid`, member, pid)
	if rec := post(e.h.ProjectDeleteWeb, pid); rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/projects" {
		t.Errorf("Projekt: %d %s", rec.Code, rec.Body.String())
	}
	if n := e.id(`SELECT count(*)::text FROM projects WHERE id = $1::uuid`, pid); n != "0" {
		t.Error("Projekt steht noch da")
	}
	if !e.exists(member) || e.id(`SELECT COALESCE(project_id::text, '-') FROM tasks WHERE id = $1::uuid`, member) != "-" {
		t.Error("Aufgabe des Projekts muss ohne Projekt bleiben")
	}
}

// Direkt auf das Projekt gebuchte oder laufende Zeit hält das Projekt – im Menüband wie über die Schnittstelle.
func TestProjectKeptWithTimeIntegration(t *testing.T) {
	e := newMCPDelEnv(t)
	svc := projects.NewService(projects.NewRepository(e.pool))
	e.h.projects = svc
	api := projects.NewHandler(svc)
	boss := e.user("del-prj", "admin", false)
	call := func(fn http.HandlerFunc, id string) *httptest.ResponseRecorder {
		rc := chi.NewRouteContext()
		rc.URLParams.Add("id", id)
		req := httptest.NewRequest("POST", "/x", nil)
		rec := httptest.NewRecorder()
		fn(rec, req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rc)))
		return rec
	}
	pid := e.id(`INSERT INTO projects (name, created_by) VALUES ('del-prj', $1::uuid) RETURNING id::text`, boss)
	task := e.task("nimmt die Zeit am Ende", boss, "") // räumt sich samt Zeit selbst auf
	e.exec(`INSERT INTO time_entries (user_id, ref_type, ref_id, description, started_at) VALUES ($1::uuid, 'project', $2::uuid, 'x', now() - interval '1 hour')`, boss, pid)
	both := map[string]http.HandlerFunc{"Menüband": e.h.ProjectDeleteWeb, "Schnittstelle": api.Delete}
	for name, fn := range both {
		if rec := call(fn, pid); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "läuft gerade Zeit") {
			t.Errorf("%s, laufend: %d %s", name, rec.Code, rec.Body)
		}
	}
	e.exec(`UPDATE time_entries SET ended_at = now(), duration_min = 60 WHERE ref_id = $1::uuid`, pid)
	for name, fn := range both {
		if rec := call(fn, pid); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "Abgeschlossen") {
			t.Errorf("%s, gebucht: %d %s", name, rec.Code, rec.Body)
		}
	}
	if n := e.id(`SELECT count(*)::text FROM projects WHERE id = $1::uuid`, pid); n != "1" {
		t.Fatal("Projekt mit gebuchter Zeit ist weg")
	}
	e.exec(`UPDATE time_entries SET ref_type = 'task', ref_id = $2::uuid WHERE ref_id = $1::uuid`, pid, task)
	if err := timecheck.TargetGone(e.ctx, e.pool, "project", pid); err != nil {
		t.Errorf("vorhandenes Projekt: %v", err)
	}
	// Läuft gerade eine Buchung, wartet das Löschen nicht endlos und löscht nichts
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	if _, err := tx.Exec(e.ctx, `INSERT INTO time_entries (user_id, ref_type, ref_id, description, started_at) VALUES ($1::uuid, 'project', $2::uuid, 'x', now())`, boss, pid); err != nil {
		t.Error(err)
	}
	if rec := call(e.h.ProjectDeleteWeb, pid); rec.Code != http.StatusConflict {
		t.Errorf("während einer Buchung: %d %s", rec.Code, rec.Body)
	}
	_ = tx.Rollback(e.ctx)
	if rec := call(e.h.ProjectDeleteWeb, pid); rec.Code != http.StatusSeeOther {
		t.Errorf("ohne Zeit: %d %s", rec.Code, rec.Body)
	}
	var gone *database.Refusal
	if err := timecheck.TargetGone(e.ctx, e.pool, "project", pid); !errors.As(err, &gone) {
		t.Errorf("gelöschtes Projekt: %v", err)
	}
}

// Nur der Status: mit dem Recht am Projekt, mit Eintrag im Verlauf, nie über eine fremde Änderung hinweg.
func TestProjectStatusWebIntegration(t *testing.T) {
	e := newMCPDelEnv(t)
	e.h.projects = projects.NewService(projects.NewRepository(e.pool))
	boss, other := e.user("st-prj", "admin", false), e.user("st-no", "technician", false)
	e.warm()
	pid := e.id(`INSERT INTO projects (name, status, created_by) VALUES ('st-prj', 'planning', $1::uuid) RETURNING id::text`, boss)
	t.Cleanup(func() { _ = e.h.projects.Delete(context.Background(), pid) })
	set := func(uid, id, old, to string) int {
		u, err := e.h.userByID(e.ctx, uid)
		e.must(err)
		rt := chi.NewRouter()
		rt.Post("/projects/{id}/status", e.h.ProjectStatusWeb)
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "/projects/"+id+"/status", strings.NewReader(url.Values{"old": {old}, "status": {to}}.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rt.ServeHTTP(rec, req.WithContext(context.WithValue(req.Context(), "user", u)))
		return rec.Code
	}
	for _, c := range []struct {
		uid, id, old, to string
		want             int
	}{
		{other, pid, "planning", "active", http.StatusForbidden},
		{boss, pid, "planning", "erfunden", http.StatusBadRequest},
		{boss, "019a0000-0000-7000-8000-000000000000", "planning", "active", http.StatusNotFound},
		{boss, pid, "planning", "active", http.StatusNoContent},
		{boss, pid, "planning", "paused", http.StatusConflict},  // die Seite zeigte noch „In Planung“
		{boss, pid, "planning", "active", http.StatusNoContent}, // schon so: nichts zu tun
	} {
		if got := set(c.uid, c.id, c.old, c.to); got != c.want {
			t.Errorf("%s → %s: %d statt %d", c.old, c.to, got, c.want)
		}
	}
	if got := e.id(`SELECT p.status::text || ' ' || count(h.*) || ' ' || min(h.old_value) || '>' || min(h.new_value) FROM projects p LEFT JOIN record_history h ON h.ref_type = 'project' AND h.ref_id = p.id
		WHERE p.id = $1::uuid GROUP BY p.status`, pid); got != "active 1 In Planung>Aktiv" {
		t.Errorf("Stand und Verlauf: %s", got)
	}
}
