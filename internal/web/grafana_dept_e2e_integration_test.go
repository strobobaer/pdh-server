//go:build integration

package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"pdh/internal/core/grafanadb"
)

// Ende zu Ende gegen ein echtes Grafana (nur wenn PDH_TEST_GRAFANA_URL gesetzt ist; Grafana mit
// grafana/provisioning, Auth-Proxy und Unterpfad /grafana/, Datenbank = Testdatenbank).
func TestGrafanaDeptRealGrafana(t *testing.T) {
	gf := os.Getenv("PDH_TEST_GRAFANA_URL")
	if gf == "" {
		t.Skip("PDH_TEST_GRAFANA_URL nicht gesetzt")
	}
	e := newSREnv(t)
	_ = coreServer(e)
	ctx := context.Background()
	pw := os.Getenv("PDH_GRAFANA_DB_PASSWORD")
	t.Setenv("PDH_GRAFANA_INTERNAL_URL", gf)
	if err := grafanadb.EnsureStatReaders(ctx, e.h.db, pw); err != nil {
		t.Fatal(err)
	}
	mine := e.id(`INSERT INTO infrastructure (name, type, department_id) VALUES ('e2e-eigene', 'device', $1::uuid) RETURNING id::text`, e.dA)
	none := e.id(`INSERT INTO infrastructure (name, type) VALUES ('e2e-ohne', 'device') RETURNING id::text`)
	t.Cleanup(func() { e.exec(`DELETE FROM infrastructure WHERE id IN ($1::uuid, $2::uuid)`, mine, none) })
	view := e.user("gfev2", coreRole(e, "gfe2view", "statistics.view"), false)
	edit := e.user("gfee2", coreRole(e, "gfe2edit", "statistics.view", "statistics.edit"), false)
	e.exec(`UPDATE users SET department_id = $1::uuid WHERE id = $2::uuid`, e.dA, view)
	e.warm()

	query := func(who, ds string) (int, string) {
		body := `{"queries":[{"refId":"A","datasource":{"type":"grafana-postgresql-datasource","uid":"` + ds + `"},"datasourceId":1,"format":"table","rawSql":"SELECT asset_name FROM stat.assets WHERE asset_name LIKE 'e2e-%' ORDER BY 1"}],"from":"now-1h","to":"now"}`
		base := coreReq(e, who)
		req := httptest.NewRequest("POST", "/grafana/api/ds/query", strings.NewReader(body)).WithContext(base.Context())
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		e.h.GrafanaProxy(w, req)
		return w.Code, w.Body.String()
	}
	for i := 0; i < 2; i++ { // zweimal: anlegen und auffrischen
		code, out := query(view, grafanaStatDS)
		if code != http.StatusOK || !strings.Contains(out, "e2e-eigene") || strings.Contains(out, "e2e-ohne") {
			t.Fatalf("Betrachter, Lauf %d: HTTP %d %s", i+1, code, out)
		}
		grafanaDeptMu.Lock()
		grafanaDeptDone = map[string]time.Time{}
		grafanaDeptMu.Unlock()
	}
	if code, out := query(edit, grafanaStatDS); code != http.StatusOK || !strings.Contains(out, "e2e-eigene") || !strings.Contains(out, "e2e-ohne") {
		t.Errorf("Bearbeiten sieht alles: HTTP %d %s", code, out)
	}
	if code, _ := query(view, "pdh-postgres"); code != http.StatusForbidden {
		t.Errorf("Betrachter an „PDH“: HTTP %d statt 403", code)
	}
}
