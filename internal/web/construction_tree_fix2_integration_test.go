//go:build integration

// Anlagen im Bau – Korrekturrunde 2 von Aufgabe 6 (Projektmodus B1): Stationen eines schon
// gespeicherten Rundgangs (Name neutral für Nicht-Mitglieder, unverändert zurückschicken erlaubt) und
// zu tief verschachteltes JSON – je am echten Handler.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run 'TestConstructionSavedRound' ./internal/web/
package web

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
	"pdh/internal/modules/maintenance"
)

type b6RoundEnv struct {
	*b5Env
	role, x, m string
	h          *Handler
	svc        *maintenance.Service
	tpl        string
}

func newB6RoundEnv(t *testing.T) *b6RoundEnv {
	e := &b6RoundEnv{b5Env: newB5Env(t)}
	e.role = "b6k" + e.sfx
	e.x = e.user("b6kx", e.role, false) // Wartung und Anlagen überall, kein Mitglied
	e.m = e.user("b6km", e.role, false) // dasselbe, Mitglied
	for _, u := range []string{e.x, e.m} {
		for _, p := range []string{"maintenance.view", "maintenance.edit", "infrastructure.view"} {
			e.grant(u, p, "", true)
		}
	}
	e.member(e.m)
	e.build()
	e.warm()
	e.h = newB6Handler(e.b5Env)
	e.svc = maintenance.NewService(maintenance.NewRepository(e.pool))
	e.h.maint = e.svc
	tpl, err := e.svc.Repo().CreateTemplate(e.ctx, "B6 Sichtkontrolle "+e.sfx, "", e.creator)
	e.must(err)
	e.tpl = tpl.ID
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM maintenance_tasks WHERE plan_id IN (SELECT id FROM maintenance_plans WHERE name LIKE '%' || $1)`, e.sfx)
		_, _ = e.pool.Exec(bg, `DELETE FROM maintenance_plans WHERE name LIKE '%' || $1`, e.sfx)
		_, _ = e.pool.Exec(bg, `DELETE FROM maintenance_checklist_templates WHERE id = $1::uuid`, tpl.ID)
	})
	return e
}

// round: gespeicherter Rundgang über die Halle mit den Stationen (direkt im Dienst, wie ein Mitglied).
func (e *b6RoundEnv) round(label string, stations ...string) string {
	e.t.Helper()
	in := &maintenance.PlanInput{Name: "B6 Rundgang " + label + " " + e.sfx, InfrastructureID: e.halle, IsRound: true,
		IntervalUnit: maintenance.UnitWeek, IntervalCount: 1, NextDueAt: "2027-01-04"}
	for _, s := range stations {
		in.Checklists = append(in.Checklists, maintenance.PlanChecklistInput{TemplateID: e.tpl, InfrastructureID: s})
	}
	id, err := e.svc.CreatePlan(e.ctx, in, e.m)
	e.must(err)
	return id
}

func (e *b6RoundEnv) planBody(label string, stations ...string) string {
	var cl []string
	for _, s := range stations {
		cl = append(cl, `{"template_id":"`+e.tpl+`","infrastructure_id":"`+s+`"}`)
	}
	return `{"name":"B6 Rundgang ` + label + ` ` + e.sfx + `","infrastructure_id":"` + e.halle + `","is_round":true,"interval_unit":"week","interval_count":1,` +
		`"next_due_at":"2027-01-04","checklists":[` + strings.Join(cl, ",") + `]}`
}

// N1: Stationen eines gespeicherten Rundgangs heißen für Nicht-Mitglieder neutral – im Editor (Seite
// und Seiten-JSON), in der Liste der Pläne und der Rundgänge; die Kennung bleibt.
func TestConstructionSavedRoundNames(t *testing.T) {
	e := newB6RoundEnv(t)
	plan := e.round("N", e.presse, e.halle)
	e.h.tmpl = loadTestTemplates(t)
	t.Chdir("../..") // render liest web/templates relativ zum Arbeitsordner
	router := chi.NewRouter()
	router.Get("/maintenance", e.h.MaintenancePage)
	router.Get("/maintenance/plans/{id}", e.h.MaintenancePlanPage)
	name := func(id string) string { return e.id(`SELECT name FROM infrastructure WHERE id = $1::uuid`, id) }
	presse := name(e.presse)
	page := func(h *Handler, uid, path string) string {
		t.Helper()
		r := withUser(httptest.NewRequest(http.MethodGet, path, nil), &users.User{ID: uid, Role: users.Role(e.role)})
		rec := httptest.NewRecorder()
		router := router
		if h != e.h {
			router = chi.NewRouter()
			router.Get("/maintenance/plans/{id}", h.MaintenancePlanPage)
		}
		router.ServeHTTP(rec, r)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: HTTP %d %.300s", path, rec.Code, rec.Body.String())
		}
		return rec.Body.String()
	}
	for _, path := range []string{"/maintenance/plans/" + plan, "/maintenance?view=plans", "/maintenance?view=rounds"} {
		b := page(e.h, e.x, path)
		if strings.Contains(b, presse) {
			t.Errorf("%s: Nicht-Mitglied liest den Namen der Station im Bau", path)
		}
		if !strings.Contains(b, "Anlage im Bau") {
			t.Errorf("%s: neutraler Text fehlt", path)
		}
		if b := page(e.h, e.m, path); !strings.Contains(b, presse) {
			t.Errorf("%s: Mitglied sieht die Station nicht", path)
		}
	}
	if b := page(e.h, e.x, "/maintenance/plans/"+plan); !strings.Contains(b, e.presse) {
		t.Errorf("Kennung der Station fehlt im Editor (Zurückschicken unverändert)")
	}
	// Stand nicht ladbar: neutral
	hb := newB6Handler(e.b5Env)
	hb.maint, hb.tmpl = e.svc, e.h.tmpl
	hb.construction = &constructionCache{load: func(context.Context) (*constructionSnapshot, error) { return nil, context.DeadlineExceeded }}
	if b := page(hb, e.x, "/maintenance/plans/"+plan); strings.Contains(b, presse) {
		t.Errorf("Stand nicht ladbar: Name der Station sichtbar")
	}
}

// N2/N3: Ein Nicht-Mitglied speichert einen gespeicherten Rundgang mit unveränderter Station im Bau;
// neu zuordnen, umhängen und die Kennung aus einem anderen Plan bleiben verboten. Zu tief
// verschachteltes JSON bekommt einen eigenen Satz.
func TestConstructionSavedRoundKeep(t *testing.T) {
	e := newB6RoundEnv(t)
	planA := e.round("A", e.presse, e.halle) // mit Station im Bau
	planB := e.round("B", e.halle)           // ohne
	api := chi.NewRouter()
	api.Mount("/maintenance", maintenance.NewHandler(e.svc).Routes(cpSecret))
	root := e.h.PermissionGateMiddleware(e.h.ConstructionWriteGuard(e.h.APIDepartmentScope(http.StripPrefix("/api/v1", api))))
	send := func(uid, method, path, body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, bytes.NewReader([]byte(body)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+e.token(uid))
		rec := httptest.NewRecorder()
		root.ServeHTTP(rec, req)
		return rec
	}
	stations := func(plan string) string {
		return e.id(`SELECT COALESCE(string_agg(infrastructure_id::text, ',' ORDER BY sort_order), '') FROM maintenance_plan_checklists WHERE plan_id = $1::uuid`, plan)
	}
	before := stations(planA)
	// unverändert (nur umbenannt): erlaubt
	if rec := send(e.x, http.MethodPut, "/api/v1/maintenance/plans/"+planA, e.planBody("A2", e.presse, e.halle)); rec.Code != http.StatusOK || stations(planA) != before {
		t.Errorf("unverändert speichern: HTTP %d %.300s, Stationen %s", rec.Code, rec.Body.String(), stations(planA))
	}
	// neue Station im Bau dazu: abgelehnt
	if rec := send(e.x, http.MethodPut, "/api/v1/maintenance/plans/"+planA, e.planBody("A3", e.presse, e.halle, e.linie)); rec.Code != http.StatusForbidden || stations(planA) != before {
		t.Errorf("neue Station im Bau: HTTP %d, Stationen %s", rec.Code, stations(planA))
	}
	// Station auf eine andere gesperrte Anlage umhängen: abgelehnt
	if rec := send(e.x, http.MethodPut, "/api/v1/maintenance/plans/"+planA, e.planBody("A4", e.linie, e.halle)); rec.Code != http.StatusForbidden || stations(planA) != before {
		t.Errorf("umhängen auf gesperrte Anlage: HTTP %d, Stationen %s", rec.Code, stations(planA))
	}
	// Kennung aus einem anderen Plan hilft nicht
	beforeB := stations(planB)
	if rec := send(e.x, http.MethodPut, "/api/v1/maintenance/plans/"+planB, e.planBody("B2", e.presse, e.halle)); rec.Code != http.StatusForbidden || stations(planB) != beforeB {
		t.Errorf("Kennung aus anderem Plan: HTTP %d, Stationen %s", rec.Code, stations(planB))
	}
	// neuer Plan mit Station im Bau: abgelehnt
	if rec := send(e.x, http.MethodPost, "/api/v1/maintenance/plans", e.planBody("X", e.presse)); rec.Code != http.StatusForbidden {
		t.Errorf("neuer Plan mit Station im Bau: HTTP %d", rec.Code)
	}
	// Mitglied: neue Station im Bau dazu erlaubt
	if rec := send(e.m, http.MethodPut, "/api/v1/maintenance/plans/"+planB, e.planBody("B3", e.halle, e.linie)); rec.Code != http.StatusOK {
		t.Errorf("Mitglied: HTTP %d %.300s", rec.Code, rec.Body.String())
	}
	// N3: zu tief verschachtelt – eigener, zutreffender Satz
	deep := strings.Repeat(`{"x":`, constructionJSONMaxDepth+2) + `{"infrastructure_id":"` + e.presse + `"}` + strings.Repeat("}", constructionJSONMaxDepth+2)
	rec := send(e.x, http.MethodPost, "/api/v1/maintenance/plans", deep)
	var resp struct {
		Error string `json:"error"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	msg := resp.Error + rec.Body.String()
	if rec.Code != http.StatusForbidden || !strings.Contains(msg, "verschachtelt") || strings.Contains(msg, "zu groß") {
		t.Errorf("tief verschachtelt: HTTP %d %s", rec.Code, rec.Body.String())
	}
}
