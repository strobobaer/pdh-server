//go:build integration

package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"pdh/internal/modules/projects"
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
