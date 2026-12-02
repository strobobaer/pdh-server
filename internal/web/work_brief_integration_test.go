//go:build integration

// Kurzansicht /work/{art}/{id}/brief (work_brief.go) gegen die Labor-Datenbank:
// fremde Abteilung = nicht vorhanden, eigener Vorgang mit Menüband.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run TestWorkBrief ./internal/web/
package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

func TestWorkBriefDeptScope(t *testing.T) {
	e := newWFEnv(t)
	e.h.tmpl = loadTestTemplates(t)
	u := e.roleUser("wfbrief", e.deptA)
	e.warm()
	inA := e.ticket("Kurz A", "open", e.other)
	inB := e.ticket("Kurz B", "open", e.other)
	e.exec(`UPDATE tickets SET infrastructure_id = $2::uuid, description = 'Beschreibung A' WHERE id = $1::uuid`, inA, e.infraA)
	e.exec(`UPDATE tickets SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, inB, e.infraB)

	r := chi.NewRouter()
	r.Get("/work/{kind}/{id}/brief", e.h.WorkBrief)
	get := func(id string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, withUser(httptest.NewRequest("GET", "/work/ticket/"+id+"/brief", nil), u))
		return rec
	}
	if rec := get(inB); rec.Code != http.StatusNotFound || strings.Contains(rec.Body.String(), "Kurz B") {
		t.Errorf("fremde Abteilung: %d %s", rec.Code, rec.Body.String())
	}
	rec := get(inA)
	if rec.Code != http.StatusOK {
		t.Fatalf("eigener Vorgang: %d %s", rec.Code, rec.Body.String())
	}
	out := rec.Body.String()
	for _, want := range []string{`data-wa-brief-for="` + inA + `"`, "Beschreibung A", `<template class="wa-brief-ribbon">`, `aria-label="Bearbeiten"`, "/tickets/" + inA} {
		if !strings.Contains(out, want) {
			t.Errorf("Kurzansicht ohne %q:\n%s", want, out)
		}
	}
	if rec := get("kein-uuid"); rec.Code != http.StatusNotFound {
		t.Errorf("ungültige Kennung: %d", rec.Code)
	}
}
