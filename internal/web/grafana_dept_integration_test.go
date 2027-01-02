//go:build integration

package web

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"pdh/internal/core/grafanadb"
)

// Der Durchreicher: Betrachter fragen über die Datenquelle ihrer Abteilung (sie wird dabei angelegt), ohne Abteilung
// gibt es nichts, mit Bearbeitungsrecht bleibt die Abfrage unverändert.
func TestGrafanaDeptProxyIntegration(t *testing.T) {
	e := newSREnv(t)
	_ = coreServer(e)
	ctx := context.Background()
	var mu sync.Mutex
	var created, queries []string
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		b, _ := io.ReadAll(r.Body)
		switch {
		case r.Method == "GET" && r.URL.Path == "/grafana/api/datasources/uid/pdh-stat":
			_, _ = w.Write([]byte(`{"type":"grafana-postgresql-datasource","access":"proxy","url":"db:5432","jsonData":{"database":"pdh"}}`))
		case r.Method == "GET":
			http.NotFound(w, r)
		case r.URL.Path == "/grafana/api/datasources":
			if r.Header.Get("X-WEBAUTH-ROLE") != "Admin" {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			if !grafanaTestPlaceholder(b) {
				created = append(created, string(b))
			}
		case r.URL.Path == "/grafana/api/ds/query":
			queries = append(queries, string(b))
		}
	}))
	t.Cleanup(fake.Close)
	t.Setenv("PDH_GRAFANA_INTERNAL_URL", fake.URL)
	t.Setenv("PDH_GRAFANA_DB_PASSWORD", "dept-proxy-pw-123456")

	view := e.user("gfdv", coreRole(e, "gfdview", "statistics.view", "statistics.persons"), false)
	nodept := e.user("gfdn", coreRole(e, "gfdnone", "statistics.view"), false)
	edit := e.user("gfde", coreRole(e, "gfdedit", "statistics.view", "statistics.edit"), false)
	e.exec(`UPDATE users SET department_id = $1::uuid WHERE id = $2::uuid`, e.dA, view)
	e.exec(`UPDATE users SET department_id = NULL WHERE id = $1::uuid`, nodept)
	e.warm()
	role := grafanadb.DeptRole(e.dA)
	uid := "pdh-stat-" + strings.TrimPrefix(role, "pdh_stat_d")

	if a := e.h.grafanaAccessFor(coreReq(e, view)); !a.Restricted || a.Persons {
		t.Errorf("Betrachter: %+v", a)
	}
	if a := e.h.grafanaAccessFor(coreReq(e, edit)); a.Restricted {
		t.Errorf("Bearbeiten: %+v", a)
	}
	body := `{"queries":[{"refId":"A","datasource":{"uid":"pdh-stat"}}]}`
	call := func(r *http.Request) int {
		req := httptest.NewRequest("POST", "/grafana/api/ds/query", strings.NewReader(body)).WithContext(r.Context())
		w := httptest.NewRecorder()
		e.h.GrafanaProxy(w, req)
		return w.Code
	}
	if c := call(coreReq(e, view)); c != http.StatusOK {
		t.Fatalf("Betrachter: HTTP %d", c)
	}
	if c := call(coreReq(e, nodept)); c != http.StatusForbidden {
		t.Errorf("ohne Abteilung: HTTP %d statt 403", c)
	}
	if c := call(coreReq(e, edit)); c != http.StatusOK {
		t.Errorf("Bearbeiten: HTTP %d", c)
	}
	if len(queries) != 2 || !strings.Contains(queries[0], `"uid":"`+uid+`"`) || !strings.Contains(queries[1], `"uid":"pdh-stat"`) {
		t.Errorf("Abfragen: %v", queries)
	}
	if len(created) != 1 {
		t.Fatalf("Datenquellen angelegt: %v", created)
	}
	mustContain(t, "Datenquelle", created[0], `"uid":"`+uid+`"`, `"user":"`+role+`"`, `"url":"db:5432"`, `"database":"pdh"`)
	var exists bool
	if err := e.h.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_roles WHERE rolname = $1)`, role).Scan(&exists); err != nil || !exists {
		t.Errorf("Datenbankbenutzer der Abteilung fehlt: %v %v", exists, err)
	}
}
