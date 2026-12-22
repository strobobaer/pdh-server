//go:build integration

// Stillstandszeit an den übrigen Wegen der Fertigmeldung (resolve_downtime.go) gegen die Labor-Datenbank:
// Seite „Beheben“ (POST /faults/{id}/resolve), Schnittstelle (POST /api/v1/faults/{id}/resolve) und App-Abschluss.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run ResolveDowntime ./internal/web/
package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"pdh/internal/modules/faults"
	"pdh/pkg/middleware"
)

// rdForm: Anfrage an die Seite „Beheben“; der Statuscode steht im Rückgabewert, der Text im Körper.
func (e *cdEnv) rdForm(fault string, vals url.Values) (int, string) {
	e.t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/faults/"+fault+"/resolve", strings.NewReader(vals.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rc := chi.NewRouteContext()
	rc.URLParams.Add("id", fault)
	req = withUser(req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rc)), e.workerU)
	w := httptest.NewRecorder()
	e.h.FaultResolve(w, req)
	return w.Code, w.Body.String()
}

// rdFault: Störung mit einer Maßnahme (ohne sie lässt das Modul das Beheben nicht zu).
func (e *cdEnv) rdFault(withInfra bool) string {
	id := e.fault(withInfra)
	e.exec(`INSERT INTO fault_actions (fault_id, description, created_by) VALUES ($1::uuid, 'Pumpe geprüft', $2::uuid)`, id, e.worker)
	return id
}

func rdVals(extra map[string]string) url.Values {
	v := url.Values{"resolution": {"Pumpe getauscht"}, "no_parts_needed": {"on"}}
	for k, x := range extra {
		v.Set(k, x)
	}
	return v
}

// rdAPI: Anfrage an die Schnittstelle (faults.Handler mit der Verdrahtung aus main.go).
func (e *cdEnv) rdAPI(fault string, body map[string]any) (int, map[string]any) {
	e.t.Helper()
	fh := faults.NewHandler(e.h.faults)
	fh.Downtime = e.h.FaultResolveDowntimeHook()
	r := chi.NewRouter()
	r.Post("/api/v1/faults/{id}/resolve", fh.Resolve)
	b, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/faults/"+fault+"/resolve", strings.NewReader(string(b)))
	req.Header.Set("Content-Type", "application/json")
	req = withUser(req, e.workerU)
	req = req.WithContext(context.WithValue(req.Context(), middleware.UserIDKey, e.worker))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	var m map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &m)
	if d, ok := m["data"].(map[string]any); ok { // Erfolg: {"success":true,"data":{…}}
		return w.Code, d
	}
	return w.Code, m
}

func TestResolveDowntimeWeb(t *testing.T) {
	e := newCDEnv(t)
	e.grant(e.worker, permDowntimeEdit, "", true)
	e.warm()

	// leer: wie bisher, kein Stillstand
	f := e.rdFault(true)
	if code, body := e.rdForm(f, rdVals(nil)); code != 200 || !strings.Contains(body, "Störung gelöst") || e.downtimes(f) != 0 {
		t.Fatalf("leer: %d %s", code, body)
	}
	// 30 Minuten: ein Stillstand, Herkunft manuell
	g := e.rdFault(true)
	code, body := e.rdForm(g, rdVals(map[string]string{"downtime_minutes": "30"}))
	if code != 200 || !strings.Contains(body, "Stillstand von") || e.downtimes(g) != 1 {
		t.Fatalf("30 min: %d %s (%d Stillstände)", code, body, e.downtimes(g))
	}
	if n := e.countQ(`SELECT count(*)::int FROM downtimes WHERE fault_id = $1::uuid AND origin = 'manual' AND ended_at - started_at = interval '30 minutes'`, g); n != 1 {
		t.Errorf("Stillstand stimmt nicht (%d)", n)
	}
	// ungültig und keine Zahl: Abbruch, Störung bleibt offen
	for _, bad := range []string{"-5", "abc", "999999"} {
		k := e.rdFault(true)
		if code, body := e.rdForm(k, rdVals(map[string]string{"downtime_minutes": bad})); code != http.StatusBadRequest || e.status("faults", k) != "detected" {
			t.Errorf("Dauer %s: %d %s", bad, code, body)
		}
	}
	// ohne Anlage
	n := e.rdFault(false)
	if code, _ := e.rdForm(n, rdVals(map[string]string{"downtime_minutes": "10"})); code != http.StatusBadRequest || e.status("faults", n) != "detected" {
		t.Errorf("ohne Anlage: %d", code)
	}
	// vorhandener Stillstand: kein zweiter, Fertigmeldung gilt, Hinweis
	v := e.rdFault(true)
	e.exec(`INSERT INTO downtimes (infrastructure_id, reason_name, started_at, ended_at, origin, fault_id)
		VALUES ($1::uuid, 'Abgleich', now() - interval '5 days', now() - interval '5 days' + interval '45 minutes', 'sync', $2::uuid)`, e.infra, v)
	code, body = e.rdForm(v, rdVals(map[string]string{"downtime_minutes": "60"}))
	if code != 200 || !strings.Contains(body, "schon einen Stillstand") || e.downtimes(v) != 1 || e.status("faults", v) != "resolved" {
		t.Errorf("vorhanden: %d %s", code, body)
	}
}

func TestResolveDowntimeAPI(t *testing.T) {
	e := newCDEnv(t)
	e.grant(e.worker, permDowntimeEdit, "", true)
	e.warm()

	// ohne Angabe: wie bisher
	f := e.rdFault(true)
	if code, m := e.rdAPI(f, map[string]any{"resolution": "ok", "no_parts_needed": true}); code != 200 || m["status"] != "resolved" || m["downtime"] != nil || e.downtimes(f) != 0 {
		t.Fatalf("ohne: %d %v", code, m)
	}
	// 30 Minuten
	g := e.rdFault(true)
	code, m := e.rdAPI(g, map[string]any{"resolution": "ok", "no_parts_needed": true, "downtime_minutes": 30})
	if code != 200 || m["status"] != "resolved" || !strings.Contains(m["downtime"].(string), "Stillstand von") || e.downtimes(g) != 1 {
		t.Fatalf("30 min: %d %v", code, m)
	}
	// ungültig: 400, Störung bleibt offen
	for _, bad := range []int{-1, completionDowntimeMaxMin + 1} {
		k := e.rdFault(true)
		if code, m := e.rdAPI(k, map[string]any{"resolution": "ok", "no_parts_needed": true, "downtime_minutes": bad}); code != http.StatusBadRequest || e.status("faults", k) != "detected" {
			t.Errorf("Dauer %d: %d %v", bad, code, m)
		}
	}
	// ohne Anlage: 400
	n := e.rdFault(false)
	if code, _ := e.rdAPI(n, map[string]any{"resolution": "ok", "no_parts_needed": true, "downtime_minutes": 5}); code != http.StatusBadRequest || e.status("faults", n) != "detected" {
		t.Errorf("ohne Anlage: %d", code)
	}
	// fremder Grund: 400
	r := e.rdFault(true)
	if code, _ := e.rdAPI(r, map[string]any{"resolution": "ok", "no_parts_needed": true, "downtime_minutes": 5, "downtime_reason_id": "kein-uuid"}); code != http.StatusBadRequest || e.status("faults", r) != "detected" {
		t.Errorf("Grund: %d", code)
	}
}

func TestResolveDowntimeNeedsRight(t *testing.T) {
	e := newCDEnv(t)
	e.grant(e.worker, permDowntimeEdit, "", false)
	e.warm()
	f := e.rdFault(true)
	if code, _ := e.rdAPI(f, map[string]any{"resolution": "ok", "no_parts_needed": true, "downtime_minutes": 30}); code != http.StatusForbidden || e.status("faults", f) != "detected" || e.downtimes(f) != 0 {
		t.Errorf("API ohne Recht: %d", code)
	}
	if code, _ := e.rdForm(f, rdVals(map[string]string{"downtime_minutes": "30"})); code != http.StatusForbidden || e.status("faults", f) != "detected" {
		t.Errorf("Seite ohne Recht: %d", code)
	}
	// ohne Dauer geht es wie bisher
	if code, m := e.rdAPI(f, map[string]any{"resolution": "ok", "no_parts_needed": true}); code != 200 || m["status"] != "resolved" {
		t.Errorf("ohne Dauer: %d %v", code, m)
	}
}

// App: POST /api/app/v1/work/fault/{id}/finish mit downtime_minutes.
func TestResolveDowntimeApp(t *testing.T) {
	e := newAppActEnv(t)
	e.grant(e.uid, permDowntimeEdit, "", true)
	e.warm()
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM downtimes WHERE infrastructure_id = $1::uuid`, e.infra) })
	e.seed()
	fid := e.idOf("faults", "Stoerung")
	// ungültig: 422, Störung bleibt offen, keine Maßnahme
	rec, m := e.post("/api/app/v1/work/fault/"+fid+"/finish", map[string]any{"text": "fertig", "no_parts": true, "downtime_minutes": -3}, "")
	e.wantCode(rec, m, 422, "app_invalid_input")
	if s := e.id(`SELECT status::text FROM faults WHERE id = $1::uuid`, fid); s == "resolved" {
		t.Errorf("Störung trotz Fehler gelöst")
	}
	if n := e.count(`SELECT COUNT(*) FROM fault_actions WHERE fault_id = $1::uuid`, fid); n != 0 {
		t.Errorf("Maßnahmen trotz Fehler: %d", n)
	}
	// 20 Minuten
	rec, m = e.post("/api/app/v1/work/fault/"+fid+"/finish", map[string]any{"text": "fertig", "no_parts": true, "downtime_minutes": 20}, "")
	if rec.Code != 200 || m["status"] != "resolved" || !strings.Contains(m["hint"].(string), "Stillstand von") {
		t.Fatalf("20 min: %d %s", rec.Code, rec.Body.String())
	}
	if n := e.count(`SELECT COUNT(*) FROM downtimes WHERE fault_id = $1::uuid AND ended_at - started_at = interval '20 minutes'`, fid); n != 1 {
		t.Errorf("Stillstände: %d", n)
	}
}

// Ohne das Recht: 403 app_no_permission mit Meldung, Störung bleibt offen.
func TestResolveDowntimeAppNeedsRight(t *testing.T) {
	e := newAppActEnv(t)
	e.grant(e.uid, permDowntimeEdit, "", false)
	e.warm()
	e.seed()
	fid := e.idOf("faults", "Stoerung")
	rec, m := e.post("/api/app/v1/work/fault/"+fid+"/finish", map[string]any{"text": "fertig", "no_parts": true, "downtime_minutes": 20}, "")
	e.wantCode(rec, m, 403, "app_no_permission")
	if s := e.id(`SELECT status::text FROM faults WHERE id = $1::uuid`, fid); s == "resolved" {
		t.Errorf("Störung trotz fehlendem Recht gelöst")
	}
	// ohne Dauer klappt es
	if rec, m := e.post("/api/app/v1/work/fault/"+fid+"/finish", map[string]any{"text": "fertig", "no_parts": true}, ""); rec.Code != 200 || m["status"] != "resolved" {
		t.Errorf("ohne Dauer: %d %s", rec.Code, rec.Body.String())
	}
}
