package web

// Serverauslastung Stufe 3: Dashboard und Datenquelle stehen nur mit system.load_view offen.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestGrafanaLoadGuard(t *testing.T) {
	viewer := grafanaAccess{View: true, Restricted: true}
	viewerLoad := grafanaAccess{View: true, Restricted: true, Load: true}
	editor := grafanaAccess{View: true, Edit: true, Persons: true}
	full := grafanaAccess{View: true, Edit: true, Persons: true, Load: true}
	loadOnly := grafanaAccess{View: true, Edit: true, Load: true}
	screen := grafanaAccess{Wall: true}
	wall := map[string]bool{"pdh-serverauslastung": true}

	load := `{"queries":[{"refId":"A","datasource":{"type":"grafana-postgresql-datasource","uid":"pdh-server-load"},"rawSql":"x"}]}`
	mixed := `{"queries":[{"refId":"A","datasource":{"uid":"pdh-stat"}},{"refId":"B","datasource":{"uid":"PDH-SERVER-LOAD"}}]}`
	byName := `{"queries":[{"refId":"A","datasource":"PDH Serverauslastung"}]}`
	byID := `{"queries":[{"refId":"A","datasourceId":4}]}`
	stat := `{"queries":[{"refId":"A","datasource":{"uid":"pdh-stat"}}]}`
	rule := `{"name":"g","rules":[{"grafana_alert":{"data":[{"refId":"A","datasourceUid":"pdh-server-load"}]}}]}`
	ruleOther := `{"name":"g","rules":[{"grafana_alert":{"data":[{"refId":"A","datasourceUid":"pdh-stat"}]}}]}`
	save := `{"dashboard":{"panels":[{"datasource":{"uid":"pdh-server-load"}}]}}`
	const q = "/grafana/api/ds/query"
	const newQ = "/grafana/apis/query.grafana.app/v0alpha1/namespaces/default/query"

	for _, c := range []struct {
		name, method, path, body string
		a                        grafanaAccess
		want                     bool
	}{
		{"Dashboard ohne Recht", "GET", "/grafana/d/pdh-serverauslastung/x", "", editor, false},
		{"Dashboard Betrachter ohne Recht", "GET", "/grafana/d/PDH-Serverauslastung/x", "", viewer, false},
		{"Dashboard solo", "GET", "/grafana/d-solo/pdh-serverauslastung/x", "", editor, false},
		{"Dashboard API", "GET", "/grafana/api/dashboards/uid/pdh-serverauslastung", "", editor, false},
		{"Dashboard neue API", "GET", "/grafana/apis/dashboard.grafana.app/v1/namespaces/default/dashboards/pdh-serverauslastung/dto", "", editor, false},
		{"Bild rendern", "GET", "/grafana/render/d-solo/pdh-serverauslastung/x", "", editor, false},
		{"Dashboard mit Recht", "GET", "/grafana/d/pdh-serverauslastung/x", "", full, true},
		{"Dashboard Betrachter mit Recht", "GET", "/grafana/d/pdh-serverauslastung/x", "", viewerLoad, true},
		{"Wand nie", "GET", "/grafana/d/pdh-serverauslastung/x", "", screen, false},
		{"Wand: Abfrage", "POST", q, load, screen, false},

		{"Abfrage Editor ohne Recht (Explore)", "POST", q, load, editor, false},
		{"Abfrage Betrachter ohne Recht", "POST", q, load, viewer, false},
		{"Abfrage gemischt, Kennung groß", "POST", q, mixed, editor, false},
		{"Abfrage über Namen", "POST", q, byName, editor, false},
		{"Abfrage über Nummer", "POST", q, byID, editor, false},
		{"neue Abfrage-API", "POST", newQ, load, editor, false},
		{"neue Abfrage-API über Nummer", "POST", newQ, byID, editor, false},
		{"neue Abfrage-API andere Quelle", "POST", newQ, stat, editor, true},
		{"andere Quelle bleibt offen", "POST", q, stat, editor, true},
		{"Abfrage mit Recht", "POST", q, load, full, true},
		{"Abfrage Betrachter mit Recht", "POST", q, load, viewerLoad, true},
		{"Personenrecht fehlt, Auslastung da", "POST", q, load, loadOnly, true},

		{"Datenquelle lesen", "GET", "/grafana/api/datasources/uid/pdh-server-load", "", editor, false},
		{"Datenquelle ändern", "PUT", "/grafana/api/datasources/uid/pdh-server-load", "{}", editor, false},
		{"Datenquelle Proxy", "GET", "/grafana/api/datasources/proxy/uid/pdh-server-load/x", "", editor, false},
		{"Datenquelle über Namen", "GET", "/grafana/api/datasources/name/PDH%20Serverauslastung", "", editor, false},
		{"Datenquelle über Nummer", "PUT", "/grafana/api/datasources/4", "{}", editor, false},
		{"Datenquelle Betrachter mit Recht", "GET", "/grafana/api/datasources/uid/pdh-server-load", "", viewerLoad, true},
		{"Datenquelle Betrachter ohne Recht", "GET", "/grafana/api/datasources/uid/pdh-server-load", "", viewer, false},

		{"Alarmregel ohne Recht", "POST", "/grafana/api/ruler/grafana/api/v1/rules/abc", rule, editor, false},
		{"Alarmprobe ohne Recht", "POST", "/grafana/api/v1/eval", rule, editor, false},
		{"Alarmregel auch mit Recht nicht", "POST", "/grafana/api/ruler/grafana/api/v1/rules/abc", rule, full, false},
		{"Alarmregel bereitstellen auch nicht", "POST", "/grafana/api/v1/provisioning/alert-rules", rule, full, false},
		{"Alarmregel andere Quelle", "POST", "/grafana/api/ruler/grafana/api/v1/rules/abc", ruleOther, editor, true},
		{"Dashboard mit Quelle speichern ohne Recht", "POST", "/grafana/api/dashboards/db", save, editor, false},
		{"Dashboard mit Quelle speichern mit Recht", "POST", "/grafana/api/dashboards/db", save, full, true},
		{"Inhalt nicht lesbar", "POST", "/grafana/api/dashboards/db", "datasourceUid: pdh-server-load", editor, false},
		{"Anlegen mit der Kennung", "POST", "/grafana/api/datasources", `{"uid":"pdh-server-load"}`, editor, false},
		{"Quelle tief verschachtelt", "POST", "/grafana/api/dashboards/db", strings.Repeat(`{"a":`, 40) + `"pdh-server-load"` + strings.Repeat(`}`, 40), editor, false},

		{"Momentaufnahme lesen", "GET", "/grafana/api/snapshots/abc", "", editor, false},
		{"Momentaufnahmen auflisten", "GET", "/grafana/api/dashboard/snapshots", "", editor, false},
		{"Momentaufnahme Seite", "GET", "/grafana/dashboard/snapshot/abc", "", viewer, false},
		{"öffentliches Dashboard", "POST", "/grafana/api/public/dashboards/abc/panels/1/query", "{}", editor, false},
		{"Momentaufnahme mit allen Rechten", "GET", "/grafana/api/snapshots/abc", "", full, true},
		{"Oberfläche bleibt", "GET", "/grafana/public/build/app.js", "", viewer, true},
	} {
		got, why := grafanaGuard(c.method, c.path, []byte(c.body), c.a, wall)
		if got != c.want {
			t.Errorf("%s: %v (%s), erwartet %v", c.name, got, why, c.want)
		}
	}
}

var loadFromRe = regexp.MustCompile(`(?i)\b(?:from|join)\s+([a-z_]+\.[a-z_]+)`)

func TestGrafanaLoadDashboardFile(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "grafana", "provisioning", "dashboards", "pdh-serverauslastung.json"))
	if err != nil {
		t.Fatal(err)
	}
	var d struct {
		UID        string
		Title      string
		Editable   bool
		Panels     []statPanel
		Templating struct{ List []statVar }
	}
	if err := json.Unmarshal(b, &d); err != nil {
		t.Fatal(err)
	}
	if d.UID != grafanaLoadUID || !grafanaLoadDashboards[d.UID] || d.Title != "Serverauslastung" || d.Editable {
		t.Errorf("Kopf: %q %q bearbeitbar=%v", d.UID, d.Title, d.Editable)
	}
	if len(d.Templating.List) != 1 || d.Templating.List[0].Name != "server" {
		t.Fatalf("Auswahl des Servers fehlt: %+v", d.Templating.List)
	}
	allowed := map[string]bool{"stat_load.servers": true, "stat_load.series": true, "stat_load.minute": true}
	check := func(where, sql string) {
		low := strings.ToLower(sql)
		for _, bad := range []string{"public.", "server_load", "pg_", "information_schema", ";", "stat.", "stat_person"} {
			if strings.Contains(low, bad) {
				t.Errorf("%s: unerlaubt %q in %q", where, bad, sql)
			}
		}
		for _, m := range loadFromRe.FindAllStringSubmatch(sql, -1) {
			if !allowed[strings.ToLower(m[1])] {
				t.Errorf("%s: %s ist keine Sicht der Auslastung", where, m[1])
			}
		}
		if !strings.Contains(low, "stat_load.") {
			t.Errorf("%s: liest keine Sicht: %q", where, sql)
		}
	}
	check("Auswahl", d.Templating.List[0].Query)
	all := ""
	for _, p := range d.Panels {
		if p.Datasource == nil || p.Datasource.UID != grafanaLoadDS || len(p.Targets) == 0 {
			t.Errorf("Panel %d (%s): Datenquelle oder Abfrage fehlt", p.ID, p.Title)
		}
		for _, tg := range p.Targets {
			check(p.Title, tg.RawSQL)
			all += tg.RawSQL
		}
	}
	for _, want := range []string{"'cpu'", "'mem.pct'", "disk.pct:", "net.rx:", "svc.mem:", "db.conn_pct", "db.size", "cache.used_pct", "nc.data", "${server:sqlstring}"} {
		if !strings.Contains(all, want) {
			t.Errorf("Dashboard zeigt %q nicht", want)
		}
	}
}
