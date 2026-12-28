//go:build integration

package web

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"pdh/internal/core/grafanadb"
)

// Serverauslastung in Grafana mit den echten Rechten: Durchreicher, Datenquelle, Kachel, Widget, Wandbildschirm.
func TestGrafanaServerLoadRightsIntegration(t *testing.T) {
	e := newSREnv(t)
	_ = coreServer(e)
	ctx := context.Background()

	var mu sync.Mutex
	var passed []string // durchgereichte Abfragen
	var created []string
	var fail bool
	gf := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		defer mu.Unlock()
		setup := r.Header.Get("X-WEBAUTH-USER") == grafanaSetupUser
		switch {
		case setup && r.URL.Path == "/grafana/api/datasources/uid/"+grafanaStatDS:
			if fail {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			_, _ = w.Write([]byte(`{"type":"grafana-postgresql-datasource","access":"proxy","url":"db:5432","jsonData":{"database":"pdh"}}`))
		case setup && r.Method == http.MethodGet:
			w.WriteHeader(http.StatusNotFound)
		case setup:
			created = append(created, string(b))
		default:
			passed = append(passed, r.Method+" "+r.URL.Path+" "+string(b))
		}
	}))
	t.Cleanup(gf.Close)
	const pw = "s3-geheim-grafana"
	t.Setenv("PDH_GRAFANA_INTERNAL_URL", gf.URL)
	t.Setenv("PDH_GRAFANA_DB_PASSWORD", pw)
	reset := func() {
		grafanaLoadMu.Lock()
		grafanaLoadNext = time.Time{}
		grafanaLoadMu.Unlock()
	}
	reset()
	t.Cleanup(reset)

	with := e.user("glwith", coreRole(e, "glw", "statistics.view", "statistics.edit", "system.load_view"), false)
	without := e.user("glwithout", coreRole(e, "glo", "statistics.view", "statistics.edit", "statistics.persons"), false)
	viewer := e.user("glview", coreRole(e, "glv", "statistics.view", "system.load_view"), false) // ohne Abteilung
	wallUser := e.user("glwall", coreRole(e, "glwa", "statistics.wall"), false)
	e.warm()

	call := func(who, method, path, body string) int {
		req := httptest.NewRequest(method, path, strings.NewReader(body)).WithContext(coreReq(e, who).Context())
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		e.h.GrafanaProxy(w, req)
		return w.Code
	}
	query := `{"queries":[{"refId":"A","datasource":{"uid":"pdh-server-load"},"rawSql":"SELECT 1"}],"from":"now-1h","to":"now"}`
	for _, who := range []string{without, wallUser} {
		for _, c := range [][3]string{
			{"GET", "/grafana/d/pdh-serverauslastung/x", ""},
			{"POST", "/grafana/api/ds/query", query},
			{"GET", "/grafana/api/datasources/uid/pdh-server-load", ""},
			{"POST", "/grafana/api/dashboards/db", `{"dashboard":{"panels":[{"datasource":{"uid":"pdh-server-load"}}]}}`},
		} {
			if code := call(who, c[0], c[1], c[2]); code != http.StatusForbidden {
				t.Errorf("ohne Recht %s %s: HTTP %d", c[0], c[1], code)
			}
		}
	}
	if len(passed) != 0 || len(created) != 0 {
		t.Fatalf("ohne Recht erreicht Grafana: %v / %v", passed, created)
	}

	// Grafana antwortet bei der Einrichtung nicht: die Anzeige läuft trotzdem, neuer Versuch später
	fail = true
	if code := call(with, "GET", "/grafana/d/pdh-serverauslastung/x", ""); code != http.StatusOK || len(created) != 0 {
		t.Errorf("Einrichtung gescheitert: HTTP %d, angelegt %d", code, len(created))
	}
	fail = false
	reset()
	if code := call(with, "POST", "/grafana/api/ds/query", query); code != http.StatusOK {
		t.Errorf("mit Recht: HTTP %d", code)
	}
	if len(created) != 1 || !strings.Contains(created[0], `"uid":"pdh-server-load"`) || !strings.Contains(created[0], `"name":"PDH Serverauslastung"`) ||
		!strings.Contains(created[0], `"user":"pdh_stat_load"`) || !strings.Contains(created[0], grafanadb.LoadPassword(pw)) || strings.Contains(created[0], pw) {
		t.Errorf("Datenquelle: %v", created)
	}
	// Betrachter ohne Abteilung: die Auslastung hat keine Abteilungen
	if code := call(viewer, "POST", "/grafana/api/ds/query", query); code != http.StatusOK {
		t.Errorf("Betrachter mit Recht: HTTP %d", code)
	}
	if len(created) != 1 {
		t.Errorf("Datenquelle erneut eingerichtet: %d", len(created))
	}
	if n := len(passed); n != 3 || !strings.Contains(passed[n-1], `"uid":"pdh-server-load"`) {
		t.Errorf("durchgereicht: %v", passed)
	}

	// Kachel
	tile := func(who string) bool {
		acc := e.h.grafanaAccessFor(coreReq(e, who))
		list, err := e.h.grafanaDashboardsFor(ctx, "/grafana", false, acc.Persons, acc.Load)
		e.must(err)
		for _, d := range list {
			if d.UID == grafanaLoadUID {
				return true
			}
		}
		return false
	}
	if !tile(with) || tile(without) {
		t.Errorf("Kachel: mit Recht %v, ohne %v", tile(with), tile(without))
	}
	list, err := e.h.grafanaDashboards(ctx, "/grafana", false) // Folien, Leitstand, Widget-Auswahl
	e.must(err)
	for _, d := range list {
		if d.UID == grafanaLoadUID {
			t.Error("Auslastung in der Liste ohne Person")
		}
	}
	// Widget und Folie
	if !e.h.grafanaMayShow(ctx, with, grafanaLoadUID) || e.h.grafanaMayShow(ctx, without, grafanaLoadUID) || e.h.grafanaMayShow(ctx, wallUser, grafanaLoadUID) {
		t.Error("Widget: Recht nicht geprüft")
	}
	// Wandbildschirm: auch eine von Hand eingetragene Freigabe zählt nicht
	e.exec(`INSERT INTO statistics_wall (uid) VALUES ($1) ON CONFLICT DO NOTHING`, grafanaLoadUID)
	t.Cleanup(func() { e.exec(`DELETE FROM statistics_wall WHERE uid = $1`, grafanaLoadUID) })
	if e.h.statisticsWallUIDs(ctx)[grafanaLoadUID] || e.h.grafanaMayShow(ctx, wallUser, grafanaLoadUID) {
		t.Error("Wandbildschirm zeigt die Auslastung")
	}
	if code := call(wallUser, "GET", "/grafana/d/pdh-serverauslastung/x", ""); code != http.StatusForbidden {
		t.Errorf("Wandbildschirm: HTTP %d", code)
	}

	// ohne Grafana: keine Einrichtung, kein Fehler
	t.Setenv("PDH_GRAFANA_INTERNAL_URL", "")
	reset()
	e.h.grafanaLoadSource(ctx)
	if len(created) != 1 {
		t.Error("ohne Grafana eingerichtet")
	}
}

// Ende zu Ende gegen ein echtes Grafana (nur mit PDH_TEST_GRAFANA_URL, wie TestGrafanaDeptRealGrafana): Datenquelle
// anlegen und auffrischen, Dashboard aus der Bereitstellung, Abfrage mit echten Werten, Sperre ohne Recht.
func TestGrafanaLoadRealGrafana(t *testing.T) {
	gf := os.Getenv("PDH_TEST_GRAFANA_URL")
	if gf == "" {
		t.Skip("PDH_TEST_GRAFANA_URL nicht gesetzt")
	}
	e := newSREnv(t)
	_ = coreServer(e)
	ctx := context.Background()
	pw := os.Getenv("PDH_GRAFANA_DB_PASSWORD")
	t.Setenv("PDH_GRAFANA_INTERNAL_URL", gf)
	if err := grafanadb.EnsureReader(ctx, e.h.db, pw); err != nil {
		t.Fatal(err)
	}
	if err := grafanadb.EnsureStatReaders(ctx, e.h.db, pw); err != nil {
		t.Fatal(err)
	}
	e.exec(`INSERT INTO server_load_minute (node, metric, at, value) VALUES ('e2e-s3', 'cpu', date_trunc('minute', now()), 42.5)
		ON CONFLICT (node, metric, at) DO UPDATE SET value = EXCLUDED.value`)
	with := e.user("glrw", coreRole(e, "glr1", "statistics.view", "statistics.edit", "system.load_view"), false)
	without := e.user("glro", coreRole(e, "glr2", "statistics.view", "statistics.edit"), false)
	viewer := e.user("glrv", coreRole(e, "glr3", "statistics.view", "system.load_view"), false)
	e.warm()

	call := func(who, method, path, body string) (int, string) {
		req := httptest.NewRequest(method, path, strings.NewReader(body)).WithContext(coreReq(e, who).Context())
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		e.h.GrafanaProxy(w, req)
		return w.Code, w.Body.String()
	}
	query := `{"queries":[{"refId":"A","datasource":{"type":"grafana-postgresql-datasource","uid":"pdh-server-load"},"format":"table","rawQuery":true,` +
		`"rawSql":"SELECT avg FROM stat_load.series($__timeFrom(), $__timeTo()) WHERE metric = 'cpu' AND node = 'e2e-s3'"}],"from":"now-1h","to":"now"}`
	for i := 0; i < 2; i++ { // zweimal: anlegen und auffrischen
		grafanaLoadMu.Lock()
		grafanaLoadNext = time.Time{}
		grafanaLoadMu.Unlock()
		if code, out := call(with, "POST", "/grafana/api/ds/query", query); code != http.StatusOK || !strings.Contains(out, "42.5") {
			t.Fatalf("mit Recht, Lauf %d: HTTP %d %s", i+1, code, out)
		}
	}
	if code, out := call(viewer, "POST", "/grafana/api/ds/query", query); code != http.StatusOK || !strings.Contains(out, "42.5") {
		t.Errorf("Betrachter mit Recht: HTTP %d %s", code, out)
	}
	if code, _ := call(without, "POST", "/grafana/api/ds/query", query); code != http.StatusForbidden {
		t.Errorf("ohne Recht: HTTP %d", code)
	}
	if code, out := call(with, "GET", "/grafana/api/dashboards/uid/pdh-serverauslastung", ""); code != http.StatusOK || !strings.Contains(out, "Serverauslastung") {
		t.Errorf("Dashboard aus der Bereitstellung: HTTP %d %.300s", code, out)
	}
	// die allgemeine Datenquelle „PDH“ kommt auch für Bearbeiter nicht an die Werte
	raw := `{"queries":[{"refId":"A","datasource":{"type":"grafana-postgresql-datasource","uid":"pdh-postgres"},"format":"table","rawQuery":true,` +
		`"rawSql":"SELECT value FROM public.server_load_minute"}],"from":"now-1h","to":"now"}`
	if code, out := call(without, "POST", "/grafana/api/ds/query", raw); strings.Contains(out, "42.5") || !strings.Contains(out, "permission denied") {
		t.Errorf("„PDH“ liest die Messwerte: HTTP %d %s", code, out)
	}
}
