//go:build integration

package web

import (
	"errors"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"pdh/internal/modules/it"
	"pdh/internal/modules/tasks"
)

// Teiländerung einer Aufgabe über die Schnittstelle: Leeres wird abgelehnt und nichts gespeichert, Fehlendes bleibt.
func TestTaskEditRefusesEmptyKeepsMissing(t *testing.T) {
	e := newTLEnv(t)
	uid := e.newFrameUser("b497", "tooling.view", "tooling.sharpen", "tasks.view", "tasks.edit")
	id := e.taskOf(e.orderOK(uid, "auftrag", "b497", nil, e.tool("Blatt ", e.dA, "")))
	e.h.tasks = tasks.NewService(tasks.NewRepository(e.pool))
	rt := chi.NewRouter()
	rt.Post("/api/v1/tasks/{id}/edit", tasks.NewHandler(e.h.tasks).Update)
	state := func() string {
		return e.str(`SELECT title || '|' || COALESCE(description, '') || '|' || COALESCE(due_date::text, '') FROM tasks WHERE id = $1::uuid`, id)
	}
	send := func(body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/api/v1/tasks/"+id+"/edit", strings.NewReader(body)).WithContext(e.req("POST", "/", uid, nil).Context())
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		rt.ServeHTTP(w, r)
		return w
	}
	wantCode(t, "Ausgangsstand", send(`{"title":"Alter Titel","description":"alt","due_date":"2027-03-01"}`), 200)
	for _, c := range []struct {
		body, field, want string
		code              int
	}{
		{`{"title":"","description":"neu"}`, "title", "Alter Titel|alt|2027-03-01", 400},
		{`{"title":"   "}`, "title", "Alter Titel|alt|2027-03-01", 400},
		{`{"due_date":"morgen"}`, "due_date", "Alter Titel|alt|2027-03-01", 400},
		{`{"description":"neu"}`, "", "Alter Titel|neu|2027-03-01", 200},
		{`{"title":"Neuer Titel"}`, "", "Neuer Titel|neu|2027-03-01", 200},
		{`{"Title":""}`, "title", "Neuer Titel|neu|2027-03-01", 400},
		{`{"Description":""}`, "", "Neuer Titel||2027-03-01", 200},
	} {
		if w := send(c.body); w.Code != c.code || w.Header().Get("X-PDH-Field") != c.field || state() != c.want {
			t.Errorf("%s: %d, Feld %q, Stand %q: %s", c.body, w.Code, w.Header().Get("X-PDH-Field"), state(), w.Body)
		}
	}
}

// Ein inzwischen gelöschtes IT-Gerät meldet beim Statuswechsel keinen Erfolg.
func TestITStatusOfMissingAsset(t *testing.T) {
	e := newTLEnv(t)
	err := it.NewRepository(e.pool).UpdateStatus(t.Context(), "00000000-0000-4000-8000-000000000497", it.StatusActive)
	var own interface{ HTTPStatus() int }
	if !errors.As(err, &own) || own.HTTPStatus() != 404 {
		t.Errorf("%v", err)
	}
}

// Fehlende Angaben beim Schärfen nennen das Feld; die Firma zählt am Reiter auch ihre Sendungen.
func TestToolingRefusalNamesField(t *testing.T) {
	e := newTLEnv(t)
	uid := e.newFrameUser("b497t", "tooling.view", "tooling.sharpen", "directory.view")
	id := e.tool("Blatt ", e.dA, "")
	w := e.order(uid, "versand", "f1", nil, id)
	if w.Header().Get("X-PDH-Field") != "service_id" || !strings.Contains(w.Body.String(), `data-field="service_id"`) {
		t.Errorf("Versand ohne Schärfdienst: %d, Feld %q", w.Code, w.Header().Get("X-PDH-Field"))
	}
	if w = e.order(uid, "versand", "f2", nil); w.Header().Get("X-PDH-Field") != "ids" {
		t.Errorf("nichts angekreuzt: Feld %q", w.Header().Get("X-PDH-Field"))
	}
	firm := e.service("Schärferei ")
	e.orderOK(uid, "versand", "f3", url.Values{"service_id": {firm}}, id)
	r := e.req("GET", "/directory/"+firm, uid, nil)
	d := e.h.toolingTab(r, true, toolingByPartner, firm)
	e.h.toolingTabShipments(r, &d, firm)
	if d.Count() != 1 {
		t.Errorf("Zahl am Reiter: %d", d.Count())
	}
}
