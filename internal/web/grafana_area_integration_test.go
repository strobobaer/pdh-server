//go:build integration

package web

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"pdh/internal/core/grafanadb"
)

// Lager, Bestellungen und Messmittel in Grafana mit den echten Rechten samt Abteilung: über welche Quelle fragt wer?
func TestGrafanaAreaRightsIntegration(t *testing.T) {
	e := newSREnv(t)
	_ = coreServer(e)
	ctx := context.Background()
	var mu sync.Mutex
	var created, queries []string
	refused := 0
	refuse := false // Grafana nimmt keine Datenquellen an
	gf := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		b, _ := io.ReadAll(r.Body)
		p := strings.TrimPrefix(r.URL.Path, "/grafana")
		switch {
		case p == "/api/datasources/uid/"+grafanaStatDS:
			_, _ = w.Write([]byte(`{"type":"grafana-postgresql-datasource","access":"proxy","url":"db:5432","jsonData":{"database":"pdh"}}`))
		case refuse && p == "/api/datasources":
			if strings.Contains(string(b), grafanaHiddenDS) {
				refused++
			}
			w.WriteHeader(http.StatusInternalServerError)
		case p == "/api/datasources" && r.Method == http.MethodPost:
			created = append(created, string(b))
		case p == "/api/ds/query":
			queries = append(queries, string(b))
		case r.Header.Get("X-WEBAUTH-USER") == grafanaSetupUser:
			http.NotFound(w, r)
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	t.Cleanup(gf.Close)
	const pw = "area-proxy-pw-123456"
	t.Setenv("PDH_GRAFANA_INTERNAL_URL", gf.URL)
	t.Setenv("PDH_GRAFANA_DB_PASSWORD", pw)
	reset := func() {
		grafanaLoadReset()
		grafanaDeptMu.Lock()
		clear(grafanaDeptDone)
		clear(grafanaFailed)
		grafanaDeptMu.Unlock()
	}
	reset()
	t.Cleanup(reset)

	n := 0
	person := func(dept string, grants ...string) string {
		t.Helper()
		n++
		id := e.user(fmt.Sprintf("gfa%d", n), coreRole(e, fmt.Sprintf("gfa%d", n), grants...), false)
		e.exec(`UPDATE users SET department_id = NULLIF($1, '')::uuid WHERE id = $2::uuid`, dept, id)
		return id
	}
	const view, edit, stock, order, gauge = "statistics.view", "statistics.edit", "inventory.view", permPurchaseView, permGaugesView
	all := person(e.dA, view, edit, stock, order, gauge)
	viewer := person(e.dA, view, stock, order, gauge)
	ownDept := person(e.dA, view, edit, stock+"@"+e.dA)
	otherDept := person(e.dA, view, edit, stock+"@"+e.dB)
	plain := person(e.dA, view, edit)
	plainViewer := person(e.dA, view)
	noDept := person("", view, stock)
	onlyStock := person(e.dA, view, edit, stock)
	onlyOrder := person(e.dA, view, edit, order)
	mixed := person(e.dA, view, edit, stock, order+"@"+e.dA)
	cost := person(e.dA, view, edit, stock, permToolingView, permToolingSharpen, permToolingLabor)
	costOnly := person(e.dA, view, edit, permToolingView, permToolingLabor)
	costDept := person(e.dA, view, edit, permToolingView, permToolingEdit, permToolingLabor+"@"+e.dA)
	toolAdmin := person(e.dA, view, edit, "tooling.admin")
	onlyGauge := person(e.dA, view, gauge)
	wall := person(e.dA, "statistics.wall", stock)
	e.warm()

	src := func(a grafanadb.Area, dept string) string {
		return grafanaHiddenDS + strings.ReplaceAll(strings.TrimPrefix(grafanadb.AreaRole(a, dept), "pdh_fach_"), "_", "-")
	}
	const s, p, g = grafanadb.AreaStock, grafanadb.AreaPurchase, grafanadb.AreaGauge
	for _, c := range []struct {
		name, who, ds, want string // want: Quelle, über die Grafana fragt; "" = 403
	}{
		{"Recht überall", all, grafanaStockDS, src(s, "")},
		{"Recht überall, Bestellungen", all, grafanaPurchaseDS, src(p, "")},
		{"Recht überall, Messmittel", all, grafanaGaugeDS, src(g, "")},
		{"Betrachter: nur eigene Abteilung", viewer, grafanaStockDS, src(s, e.dA)},
		{"Betrachter: Bestellungen", viewer, grafanaPurchaseDS, src(p, e.dA)},
		{"Recht nur in der eigenen Abteilung", ownDept, grafanaStockDS, src(s, e.dA)},
		{"Recht nur in einer anderen Abteilung", otherDept, grafanaStockDS, ""},
		{"Bearbeiter ohne Lagerrecht", plain, grafanaStockDS, ""},
		{"Betrachter ohne Lagerrecht", plainViewer, grafanaStockDS, ""},
		{"Betrachter ohne Abteilung", noDept, grafanaStockDS, ""},
		{"Bestellungen nur mit Lagerrecht", onlyStock, grafanaPurchaseDS, ""},
		{"Bestellungen ohne Lagerrecht", onlyOrder, grafanaPurchaseDS, ""},
		{"Bestellungen: das engere Recht gilt", mixed, grafanaPurchaseDS, src(p, e.dA)},
		{"Messmittel ohne Recht", onlyStock, grafanaGaugeDS, ""},
		{"Messmittel mit Recht", onlyGauge, grafanaGaugeDS, src(g, e.dA)},
		{"Wandbildschirm trotz Lagerrecht", wall, grafanaStockDS, ""},
		{"Quelle mit Daten selbst genannt", all, src(s, ""), ""},
		// freie Abfrage der Tabellen: nur mit dem Fachrecht überall läuft sie über eine Leserolle mit den Fachtabellen
		{"PDH mit allen Rechten", all, grafanaRawDS, grafanaHiddenDS + "r-spg"},
		{"PDH mit Lagerrecht", onlyStock, grafanaRawDS, grafanaHiddenDS + "r-s"},
		{"PDH: Bestellrecht nur in der Abteilung", mixed, grafanaRawDS, grafanaHiddenDS + "r-s"},
		{"PDH mit Werkzeugkosten", cost, grafanaRawDS, grafanaHiddenDS + "r-sc"},
		{"PDH: Kostenrecht ohne Schärfen und Bearbeiten", costOnly, grafanaRawDS, grafanaRawDS},
		{"PDH: Kostenrecht nur in der Abteilung", costDept, grafanaRawDS, grafanaRawDS},
		{"PDH: Werkzeug-Administrator ohne Kostenrecht", toolAdmin, grafanaRawDS, grafanaRawDS},
		{"PDH: Bestellrecht ohne Lagerrecht", onlyOrder, grafanaRawDS, grafanaRawDS},
		{"PDH: Lagerrecht nur in der Abteilung", ownDept, grafanaRawDS, grafanaRawDS},
		{"PDH ohne Fachrecht", plain, grafanaRawDS, grafanaRawDS},
		{"PDH als Betrachter trotz Fachrecht", viewer, grafanaRawDS, ""},
		{"Roh-Quelle selbst genannt", all, grafanaHiddenDS + "r-spg", ""},
	} {
		mu.Lock()
		queries = nil
		mu.Unlock()
		body := `{"queries":[{"refId":"A","datasource":{"uid":"` + c.ds + `"},"rawSql":"SELECT 1"}]}`
		req := httptest.NewRequest("POST", "/grafana/api/ds/query", strings.NewReader(body)).WithContext(coreReq(e, c.who).Context())
		w := httptest.NewRecorder()
		e.h.GrafanaProxy(w, req)
		mu.Lock()
		got := strings.Join(queries, "")
		mu.Unlock()
		if c.want == "" {
			if w.Code != http.StatusForbidden || got != "" {
				t.Errorf("%s: HTTP %d, durchgereicht %q", c.name, w.Code, got)
			}
			continue
		}
		if w.Code != http.StatusOK || !strings.Contains(got, `"uid":"`+c.want+`"`) || (c.ds != c.want && strings.Contains(got, c.ds)) {
			t.Errorf("%s: HTTP %d %s, Abfrage %q statt über %s", c.name, w.Code, w.Body, got, c.want)
		}
	}

	// Angelegt: Platzhalter mit pdh_stat (sieht nichts davon), Quellen mit eigener Leserolle und eigenem Kennwort
	grafanaLoadReset() // wartet die Einrichtung im Hintergrund ab
	mu.Lock()
	hidden, placeholders := 0, 0
	for _, c := range created {
		switch {
		case strings.Contains(c, `"uid":"`+grafanaHiddenDS):
			hidden++
			if strings.Contains(c, pw) || !strings.Contains(c, `"user":"pdh_fach_`) {
				t.Errorf("Quelle mit allgemeinem Zugang: %s", c)
			}
		case grafanaTestPlaceholder([]byte(c)):
			placeholders++
			if !strings.Contains(c, `"user":"`+grafanadb.StatRole+`"`) {
				t.Errorf("Platzhalter mit eigenem Zugang: %s", c)
			}
		}
	}
	mu.Unlock()
	if hidden != 9 || placeholders != len(grafanaAreas)-1 {
		t.Errorf("%d Quellen, %d Platzhalter angelegt: %v", hidden, placeholders, created)
	}

	// Lässt sich die Leserolle nicht anlegen, läuft „PDH“ ohne Fachtabellen weiter
	reset()
	mu.Lock()
	refuse, queries = true, nil
	mu.Unlock()
	req := httptest.NewRequest("POST", "/grafana/api/ds/query", strings.NewReader(`{"queries":[{"refId":"A","datasource":{"uid":"pdh-postgres"},"rawSql":"SELECT 1"}]}`)).WithContext(coreReq(e, all).Context())
	rec := httptest.NewRecorder()
	e.h.GrafanaProxy(rec, req)
	mu.Lock()
	if got := strings.Join(queries, ""); rec.Code != http.StatusOK || !strings.Contains(got, `"uid":"pdh-postgres"`) {
		t.Errorf("gestörte Einrichtung: HTTP %d, %q", rec.Code, got)
	}
	tries := refused
	mu.Unlock()
	// … und wiederholt die Einrichtung nicht bei jeder Abfrage
	again := httptest.NewRequest("POST", "/grafana/api/ds/query", strings.NewReader(`{"queries":[{"refId":"A","datasource":{"uid":"pdh-postgres"},"rawSql":"SELECT 1"}]}`)).WithContext(coreReq(e, all).Context())
	rec = httptest.NewRecorder()
	e.h.GrafanaProxy(rec, again)
	mu.Lock()
	if rec.Code != http.StatusOK || tries == 0 || refused != tries {
		t.Errorf("zweite Abfrage: HTTP %d, %d statt %d Versuche", rec.Code, refused, tries)
	}
	refuse = false
	mu.Unlock()

	// Seite, Kachel, Widget, Wandfreigabe
	tile := func(who string) bool {
		acc := e.h.grafanaAccessFor(coreReq(e, who))
		list, err := e.h.grafanaDashboardsFor(ctx, "/grafana", false, acc.Persons, acc.Load, acc.mayDash)
		e.must(err)
		for _, d := range list {
			if d.UID == grafanaMaterialUID {
				return true
			}
		}
		return false
	}
	for _, c := range []struct {
		name, who string
		want      bool
	}{{"alle Rechte", all, true}, {"Betrachter", viewer, true}, {"ohne Recht", plain, false}, {"andere Abteilung", otherDept, false}, {"Betrachter ohne Recht", plainViewer, false}} {
		req := httptest.NewRequest("GET", "/grafana/d/"+grafanaMaterialUID+"/x", nil).WithContext(coreReq(e, c.who).Context())
		w := httptest.NewRecorder()
		e.h.GrafanaProxy(w, req)
		if page := w.Code == http.StatusOK; page != c.want || tile(c.who) != c.want || e.h.grafanaMayShow(ctx, c.who, grafanaMaterialUID) != c.want {
			t.Errorf("%s: Seite %v, Kachel %v, Widget %v statt %v", c.name, page, tile(c.who), e.h.grafanaMayShow(ctx, c.who, grafanaMaterialUID), c.want)
		}
	}
	e.exec(`INSERT INTO statistics_wall (uid) VALUES ($1) ON CONFLICT DO NOTHING`, grafanaMaterialUID)
	t.Cleanup(func() { e.exec(`DELETE FROM statistics_wall WHERE uid = $1`, grafanaMaterialUID) })
	if e.h.statisticsWallUIDs(ctx)[grafanaMaterialUID] || e.h.grafanaMayShow(ctx, wall, grafanaMaterialUID) {
		t.Error("Wandbildschirm zeigt das Lager")
	}
}
