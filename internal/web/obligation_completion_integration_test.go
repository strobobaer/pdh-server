//go:build integration

// Fertigstellen-Assistent bei einem Auftrag aus einer Prüfpflicht.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration ./internal/web -run ObligationOrder
package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
)

func TestObligationOrderAssistantAsksResult(t *testing.T) {
	e := newOOEnv(t)
	infra := e.infra("OOA-Anlage", "", "")
	uid := e.user("ooa", "viewer", false)
	e.grant(uid, "maintenance.edit", "", true)
	e.grant(uid, "maintenance.complete", "", true)
	e.warm()
	e.cleanupObligations(infra)
	e.cleanupOrders(infra)
	oid := e.due(infra, "inspection", "OOA", uid, true)
	e.generate()
	task := e.id(`SELECT id::text FROM maintenance_tasks WHERE obligation_id = $1::uuid`, oid)
	t.Cleanup(func() { _, _ = e.pool.Exec(e.ctx, `DELETE FROM time_entries WHERE ref_id = $1::uuid`, task) })

	rt := chi.NewRouter()
	rt.Get("/complete/{type}/{id}", e.h.CompletionInfoWeb)
	rt.Post("/complete/{type}/{id}", e.h.CompletionWeb)
	call := func(method, body string) (int, map[string]any) {
		req := withUser(httptest.NewRequest(method, "/complete/maintenance/"+task, strings.NewReader(body)), &users.User{ID: uid, Role: users.Role("viewer")})
		rec := httptest.NewRecorder()
		rt.ServeHTTP(rec, req)
		out := map[string]any{}
		e.must(json.Unmarshal(rec.Body.Bytes(), &out))
		return rec.Code, out
	}

	code, info := call(http.MethodGet, "")
	data, _ := info["data"].(map[string]any)
	ob, _ := data["obligation"].(map[string]any)
	if code != 200 || ob == nil || ob["title"] != "OOA"+e.sfx || ob["infra_id"] != infra {
		t.Fatalf("Angaben: %d %v", code, info)
	}
	body := `{"comment":"geprüft","minutes":15,"no_parts":true,"finish":true`
	code, res := call(http.MethodPost, body+`}`)
	if code != http.StatusBadRequest || !strings.Contains(res["error"].(string), "Ergebnis der Prüfung") {
		t.Fatalf("ohne Ergebnis: %d %v", code, res)
	}
	if n := e.count(`SELECT count(*) FROM time_entries WHERE ref_id = $1::uuid`, task); n != 0 {
		t.Errorf("Zeit trotz Ablehnung gebucht: %d", n)
	}
	code, res = call(http.MethodPost, body+`,"check_result":"defects","check_note":"Riss"}`)
	check, _ := res["check"].(map[string]any)
	if code != 200 || res["closed"] != true || check == nil || check["defects"] != true || check["infra_id"] != infra {
		t.Fatalf("Abschluss: %d %v", code, res)
	}
	if n := e.count(`SELECT count(*) FROM infra_obligation_log WHERE task_id = $1::uuid AND note = 'Riss'`, task); n != 1 {
		t.Errorf("Nachweis fehlt")
	}
}
