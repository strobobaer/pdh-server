//go:build integration

package web

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

// Momentaufnahmen, Nummern und Listen gegen ein echtes Grafana (PDH_TEST_GRAFANA_URL): Grafana bewahrt die Kennzeichnung
// auf, und die Rückfragen des PDH treffen die Schnittstellen der laufenden Fassung.
func TestGrafanaShareRealGrafana(t *testing.T) {
	gf := os.Getenv("PDH_TEST_GRAFANA_URL")
	if gf == "" {
		t.Skip("PDH_TEST_GRAFANA_URL nicht gesetzt")
	}
	e := newSREnv(t)
	_ = coreServer(e)
	t.Setenv("PDH_GRAFANA_INTERNAL_URL", gf)
	grafanaLoadReset()
	t.Cleanup(grafanaLoadReset)
	editor := e.user("gxedit", coreRole(e, "gx1", "statistics.view", "statistics.edit"), false)
	persons := e.user("gxperson", coreRole(e, "gx2", "statistics.view", "statistics.edit", "statistics.persons"), false)
	full := e.user("gxfull", coreRole(e, "gx4", "statistics.view", "statistics.edit", "statistics.persons", "system.load_view"), false)
	e.warm()
	call := func(who, method, path, body string) (int, string) {
		req := httptest.NewRequest(method, path, strings.NewReader(body)).WithContext(coreReq(e, who).Context())
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept-Encoding", "gzip")
		w := httptest.NewRecorder()
		e.h.GrafanaProxy(w, req)
		if w.Header().Get("Content-Encoding") == "gzip" { // ungeprüfte Antworten bleiben gepackt
			z, err := gzip.NewReader(w.Body)
			e.must(err)
			b, err := io.ReadAll(z)
			e.must(err)
			return w.Code, string(b)
		}
		return w.Code, w.Body.String()
	}
	// die Datenquelle der Auslastung ist da
	if code, out := call(full, "GET", "/grafana/api/dashboards/uid/pdh-serverauslastung", ""); code != http.StatusOK {
		t.Fatalf("Dashboard: HTTP %d %s", code, out)
	}
	snap := func(who, uid string) (int, string) {
		code, out := call(who, "POST", "/grafana/api/snapshots", `{"name":"e2e","expires":600,"dashboard":{"uid":"`+uid+`","title":"e2e","schemaVersion":39,"panels":[]}}`)
		var k struct{ Key string }
		_ = json.Unmarshal([]byte(out), &k)
		return code, k.Key
	}
	get := func(name, who, path string, want int) string {
		t.Helper()
		code, out := call(who, "GET", path, "")
		if code != want {
			t.Errorf("%s: HTTP %d statt %d %.300s", name, code, want, out)
		}
		return out
	}
	code, plain := snap(editor, "pdh-betrieb")
	if code != http.StatusOK || plain == "" {
		t.Fatalf("unbedenkliche Aufnahme: HTTP %d", code)
	}
	if out := get("unbedenklich lesen", editor, "/grafana/api/snapshots/"+plain, http.StatusOK); !strings.Contains(out, grafanaSealKey) {
		t.Errorf("Kennzeichnung fehlt: %.300s", out)
	}
	if code, _ := snap(editor, grafanaLoadUID); code != http.StatusForbidden {
		t.Errorf("Aufnahme der Last ohne Recht: HTTP %d", code)
	}
	code, secret := snap(full, grafanaLoadUID)
	if code != http.StatusOK || secret == "" {
		t.Fatalf("Aufnahme der Last mit Recht: HTTP %d", code)
	}
	get("Last lesen ohne Recht", editor, "/grafana/api/snapshots/"+secret, http.StatusForbidden)
	get("Last lesen mit Personenrecht", persons, "/grafana/api/snapshots/"+secret, http.StatusForbidden)
	get("Last lesen mit Recht", full, "/grafana/api/snapshots/"+secret, http.StatusOK)
	t.Cleanup(func() {
		for _, k := range []string{plain, secret} { // nur die eben angelegten
			_, _, _ = grafanaSetupCall(context.Background(), http.MethodDelete, "/api/snapshots/"+k, nil)
		}
	})

	// neue Schnittstelle: nur in neueren Fassungen
	const base = "/grafana/apis/dashboard.grafana.app/v1/namespaces/default/dashboards"
	code, out := call(persons, "GET", base, "")
	switch {
	case code == http.StatusNotFound: // Grafana 11 kennt sie nicht
	case code != http.StatusOK || !strings.Contains(out, "DashboardList") || strings.Contains(out, "stat_load.") || !strings.Contains(out, "pdh-betrieb"):
		t.Errorf("Liste: HTTP %d %.500s", code, out)
	default:
		get("Aufnahme über die neue Schnittstelle", editor, "/grafana/apis/dashboard.grafana.app/v0alpha1/namespaces/default/snapshots/"+secret+"/dashboard", http.StatusForbidden)
	}

	// laufende Nummern
	_, b, err := grafanaSetupCall(t.Context(), http.MethodGet, "/api/datasources", nil)
	e.must(err)
	var l []struct {
		ID  json.Number
		UID string
	}
	e.must(json.Unmarshal(b, &l))
	seen := 0
	for _, d := range l {
		want := http.StatusForbidden
		if d.UID == grafanaStatDS {
			want = 0
		} else if d.UID != grafanaLoadDS {
			continue
		}
		seen++
		code, out := call(persons, "POST", "/grafana/api/ds/query", `{"queries":[{"refId":"A","datasourceId":`+d.ID.String()+`,"format":"table","rawSql":"SELECT 1 AS x"}],"from":"now-1h","to":"now"}`)
		if want == http.StatusForbidden && code != want || want == 0 && code == http.StatusForbidden {
			t.Errorf("Nummer von %s: HTTP %d %.200s", d.UID, code, out)
		}
	}
	if seen != 2 {
		t.Errorf("Datenquellen: %s", b)
	}
	// Alarmregeln als YAML
	if code, out := call(editor, "POST", "/grafana/api/convert/prometheus/config/v1/rules/x", "datasource_uid: pdh-server-load\n"); code != http.StatusForbidden {
		t.Errorf("YAML mit gesperrter Quelle: HTTP %d %.200s", code, out)
	}
	// Grafana liest nur den ersten Wert: umschriebene Kennung, rohes DEL und Anhang
	for _, p := range []string{"/grafana/api/v1/eval", "/grafana/api/ruler/grafana/api/v1/rules/x"} {
		for _, who := range []string{editor, full} {
			body := `{"data":[{"refId":"A","datasourceUid":"pdh\u002dserver-load","model":{"rawSql":"SELECT 1","x":"` + "\x7f" + `"}}],"condition":"A"} junk`
			if code, out := call(who, "POST", p, body); code != http.StatusForbidden {
				t.Errorf("%s mit Anhang: HTTP %d %.200s", p, code, out)
			}
		}
	}
}
