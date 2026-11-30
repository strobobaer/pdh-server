package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
)

// Ziele: Spalten des Boards der Art oder „done“; Rüstzeiten sind nicht verschiebbar.
func TestWorkMoveTargets(t *testing.T) {
	for kind, ok := range map[string][]string{
		"ticket":      {"open", "in_progress", "pending", "done"},
		"fault":       {"detected", "analyzing", "in_progress", "pending", "done"},
		"task":        {"open", "in_progress", "pending", "done"},
		"maintenance": {"open", "in_progress", "pending", "done"},
	} {
		k := workKinds[kind]
		for _, s := range ok {
			if !workMoveTarget(k, s) {
				t.Errorf("%s: %q sollte erlaubt sein", kind, s)
			}
		}
		for _, s := range []string{"resolved", "closed", "skipped", "", "running"} {
			if workMoveTarget(k, s) {
				t.Errorf("%s: %q darf kein Ziel sein", kind, s)
			}
		}
	}
	if workMoveKinds["setup"] {
		t.Error("Rüstzeiten dürfen nicht verschiebbar sein")
	}
	for k := range workMoveKinds {
		if _, ok := workKinds[k]; !ok {
			t.Errorf("unbekannte Art %q", k)
		}
		if _, ok := completionKinds[k]; !ok {
			t.Errorf("Art %q fehlt im Fertigstellen-Assistenten", k)
		}
	}
}

func TestReadWorkMoveRequest(t *testing.T) {
	req := httptest.NewRequest("POST", "/work/ticket/move", strings.NewReader(`{"status":" pending ","ids":["a","b","a"," "]}`))
	req.Header.Set("Content-Type", "application/json")
	in, err := readWorkMoveRequest(httptest.NewRecorder(), req)
	if err != nil || in.Status != "pending" || strings.Join(in.IDs, ",") != "a,b" {
		t.Fatalf("JSON: %+v %v", in, err)
	}
	form := url.Values{"status": {"done"}, "ids": {"x"}, "ids[]": {"y", "x"}}
	req = httptest.NewRequest("POST", "/work/ticket/move", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	in, err = readWorkMoveRequest(httptest.NewRecorder(), req)
	if err != nil || in.Status != "done" || strings.Join(in.IDs, ",") != "x,y" {
		t.Fatalf("Formular: %+v %v", in, err)
	}
	req = httptest.NewRequest("POST", "/work/ticket/move", strings.NewReader(`{kaputt`))
	req.Header.Set("Content-Type", "application/json")
	if _, err := readWorkMoveRequest(httptest.NewRecorder(), req); err == nil {
		t.Error("kaputtes JSON muss scheitern")
	}
}

// Gate: einzeln wie Bearbeiten der Art (Beteiligte dürfen), mehrere nur mit work.board_move.
func TestWorkMoveGateRules(t *testing.T) {
	id := "01234567-89ab-7def-8123-456789abcdef"
	for path, want := range map[string][2]string{
		"/work/ticket/" + id + "/move":      {"tickets.edit", "ticket"},
		"/work/fault/" + id + "/move":       {"faults.edit", "fault"},
		"/work/task/" + id + "/move":        {"tasks.edit", "task"},
		"/work/maintenance/" + id + "/move": {"maintenance.edit", "maintenance_task"},
		"/work/ticket/move":                 {permWorkBoardMove, ""},
		"/work/maintenance/move":            {permWorkBoardMove, ""},
	} {
		g, perm, ref, gotID, hit := matchGate("POST", path)
		if !hit || perm != want[0] || ref != want[1] {
			t.Errorf("%s: hit=%v perm=%q ref=%q", path, hit, perm, ref)
		}
		if want[1] != "" && (!g.involved || gotID != id) {
			t.Errorf("%s: Beteiligte müssen dürfen, id=%q", path, gotID)
		}
	}
	if _, _, _, _, hit := matchGate("POST", "/work/setup/"+id+"/move"); hit {
		t.Error("Rüstzeiten haben keine Verschiebe-Route")
	}
}

func TestWorkMoveCategoryOrdered(t *testing.T) {
	for _, c := range permCategoryOrder {
		if c == "Vorgänge" {
			return
		}
	}
	t.Error("Kategorie „Vorgänge“ fehlt in permCategoryOrder")
}

// Ohne Datenbank, unbekannte Art, falsches Ziel und Sammel-Verschiebung ohne Recht.
func TestWorkMoveHandlerRejects(t *testing.T) {
	h := &Handler{hasPermHook: func(*http.Request, string) bool { return false }}
	r := chi.NewRouter()
	r.Post("/work/{kind}/move", h.WorkMoveBulkWeb)
	r.Post("/work/{kind}/{id}/move", h.WorkMoveWeb)
	do := func(path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req = req.WithContext(context.WithValue(req.Context(), "user", &users.User{ID: "u1", Role: "worker"}))
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec
	}
	id := "01234567-89ab-7def-8123-456789abcdef"
	if rec := do("/work/setup/"+id+"/move", `{"status":"done"}`); rec.Code != http.StatusNotFound {
		t.Errorf("Rüstzeit: %d", rec.Code)
	}
	if rec := do("/work/ticket/"+id+"/move", `{"status":"done"}`); rec.Code != http.StatusNotFound {
		t.Errorf("ohne Datenbank: %d", rec.Code)
	}
	if rec := do("/work/ticket/move", `{"status":"done","ids":["`+id+`"]}`); rec.Code != http.StatusNotFound {
		t.Errorf("Sammel ohne Datenbank: %d", rec.Code)
	}
}
