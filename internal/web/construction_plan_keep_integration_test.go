//go:build integration

// Wartungspläne an Anlagen im Bau (Projektmodus B1, Nachprüfung 2 von Aufgabe 6): Der Keep-Weg des
// Plan-Editors vergleicht nach Stelle – Bereich nur mit dem gespeicherten Bereich, eine Station im
// Bau nur als schon gespeichertes Paar aus Vorlage und Anlage. Kopieren eines Plans mit Station im
// Bau nur für Mitglieder. Je am echten Handler.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run 'TestConstructionPlan' ./internal/web/
package web

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
	"pdh/internal/modules/maintenance"
)

// planBodyAt: Körper des Plan-Editors mit Bereich area und Stationen als Paare (Vorlage, Anlage).
func (e *b6RoundEnv) planBodyAt(label, area string, pairs ...[2]string) string {
	var cl []string
	for _, p := range pairs {
		cl = append(cl, `{"template_id":"`+p[0]+`","infrastructure_id":"`+p[1]+`"}`)
	}
	return `{"name":"B6 Rundgang ` + label + ` ` + e.sfx + `","infrastructure_id":"` + area + `","is_round":true,"interval_unit":"week","interval_count":1,` +
		`"next_due_at":"2027-01-04","checklists":[` + strings.Join(cl, ",") + `]}`
}

func TestConstructionPlanKeepByPosition(t *testing.T) {
	e := newB6RoundEnv(t)
	tpl2, err := e.svc.Repo().CreateTemplate(e.ctx, "B6 Zweite Liste "+e.sfx, "", e.creator)
	e.must(err)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM maintenance_checklist_templates WHERE id = $1::uuid`, tpl2.ID)
	})
	plan := e.round("P", e.presse, e.halle) // Bereich Halle, Station Presse im Bau
	api := chi.NewRouter()
	api.Mount("/maintenance", maintenance.NewHandler(e.svc).Routes(cpSecret))
	root := e.h.PermissionGateMiddleware(e.h.ConstructionWriteGuard(e.h.APIDepartmentScope(http.StripPrefix("/api/v1", api))))
	put := func(uid, body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodPut, "/api/v1/maintenance/plans/"+plan, bytes.NewReader([]byte(body)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+e.token(uid))
		rec := httptest.NewRecorder()
		root.ServeHTTP(rec, req)
		return rec
	}
	state := func() string {
		return e.id(`SELECT COALESCE(mp.infrastructure_id::text, '') || '|' || COALESCE((SELECT string_agg(pc.template_id::text || ':' || COALESCE(pc.infrastructure_id::text, ''), ',' ORDER BY pc.sort_order)
			FROM maintenance_plan_checklists pc WHERE pc.plan_id = mp.id), '') FROM maintenance_plans mp WHERE mp.id = $1::uuid`, plan)
	}
	stored := [][2]string{{e.tpl, e.presse}, {e.tpl, e.halle}}
	before := state()

	// Plan in den Bau verlegen: Bereich = gespeicherte Station im Bau
	if rec := put(e.x, e.planBodyAt("V", e.presse, stored...)); rec.Code != http.StatusForbidden || state() != before {
		t.Errorf("Bereich auf Station im Bau: HTTP %d, Stand %s", rec.Code, state())
	}
	// neue Checkliste an der gespeicherten Station im Bau
	if rec := put(e.x, e.planBodyAt("N", e.halle, append(stored, [2]string{tpl2.ID, e.presse})...)); rec.Code != http.StatusForbidden || state() != before {
		t.Errorf("neue Checkliste an Station im Bau: HTTP %d, Stand %s", rec.Code, state())
	}
	// andere Anlage im Bau in einem Feld, das weder Bereich noch Station ist
	odd := strings.TrimSuffix(e.planBodyAt("O", e.halle, stored...), "}") + `,"infra":"` + e.linie + `"}`
	if rec := put(e.x, odd); rec.Code != http.StatusForbidden || state() != before {
		t.Errorf("Anlage im Bau in einem fremden Feld: HTTP %d, Stand %s", rec.Code, state())
	}
	// unverändert (nur umbenannt): erlaubt
	if rec := put(e.x, e.planBodyAt("U", e.halle, stored...)); rec.Code != http.StatusOK || state() != before {
		t.Errorf("unverändert speichern: HTTP %d %.300s, Stand %s", rec.Code, rec.Body.String(), state())
	}
	// Station im Bau entfernen: erlaubt
	if rec := put(e.x, e.planBodyAt("E", e.halle, stored[1])); rec.Code != http.StatusOK {
		t.Errorf("Station entfernen: HTTP %d %.300s", rec.Code, rec.Body.String())
	}
	if want := e.halle + "|" + e.tpl + ":" + e.halle; state() != want {
		t.Errorf("nach dem Entfernen: %s, erwartet %s", state(), want)
	}
	// Mitglied: neue Checkliste an der Station im Bau erlaubt
	if rec := put(e.m, e.planBodyAt("M", e.halle, stored[1], [2]string{tpl2.ID, e.presse})); rec.Code != http.StatusOK {
		t.Errorf("Mitglied: HTTP %d %.300s", rec.Code, rec.Body.String())
	}
}

// Kopieren eines Plans mit Station im Bau: nur für Mitglieder; Nicht-Mitglieder bekommen die
// Meldung „Anlage im Bau“ und es entsteht kein Plan.
func TestConstructionPlanDuplicate(t *testing.T) {
	e := newB6RoundEnv(t)
	plan := e.round("D", e.presse, e.halle)
	plain := e.round("F", e.halle)
	t.Cleanup(func() { // Kopien heißen „… Kopie“ und fallen nicht unter das Aufräumen der Umgebung
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM maintenance_tasks WHERE plan_id IN (SELECT id FROM maintenance_plans WHERE name LIKE '%' || $1 || ' Kopie')`, e.sfx)
		_, _ = e.pool.Exec(bg, `DELETE FROM maintenance_plans WHERE name LIKE '%' || $1 || ' Kopie'`, e.sfx)
	})
	router := chi.NewRouter()
	router.Post("/maintenance/plans/{id}/duplicate-web", e.h.MaintenancePlanDuplicateWeb)
	dup := func(uid, id string) *httptest.ResponseRecorder {
		t.Helper()
		req := withUser(httptest.NewRequest(http.MethodPost, "/maintenance/plans/"+id+"/duplicate-web", nil), &users.User{ID: uid, Role: users.Role(e.role)})
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}
	copies := func(label string) int {
		var n int
		e.must(e.pool.QueryRow(e.ctx, `SELECT COUNT(*) FROM maintenance_plans WHERE name = $1`, "B6 Rundgang "+label+" "+e.sfx+" Kopie").Scan(&n))
		return n
	}
	rec := dup(e.x, plan)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "im Bau") || copies("D") != 0 {
		t.Errorf("Nicht-Mitglied kopiert Plan mit Station im Bau: HTTP %d %.200s, Kopien %d", rec.Code, rec.Body.String(), copies("D"))
	}
	if rec := dup(e.x, plain); rec.Code != http.StatusSeeOther || copies("F") != 1 {
		t.Errorf("Nicht-Mitglied kopiert Plan ohne Bau: HTTP %d %.200s", rec.Code, rec.Body.String())
	}
	if rec := dup(e.m, plan); rec.Code != http.StatusSeeOther || copies("D") != 1 {
		t.Errorf("Mitglied kopiert: HTTP %d %.200s", rec.Code, rec.Body.String())
	}
	// unbekannter Plan: kein roher Datenbanktext
	rec = dup(e.m, "00000000-0000-0000-0000-000000000001")
	if rec.Code < 400 || strings.Contains(strings.ToLower(rec.Body.String()), "no rows") {
		t.Errorf("unbekannter Plan: HTTP %d %.200s", rec.Code, rec.Body.String())
	}
}
