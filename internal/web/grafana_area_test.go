package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Lager, Bestellungen und Messmittel: was der Durchreicher am Aufruf allein entscheidet.
func TestGrafanaAreaGuard(t *testing.T) {
	yes := grafanaAreaRight{May: true, All: true}
	own := grafanaAreaRight{May: true}
	none := grafanaAccess{View: true, Restricted: true}
	stock := grafanaAccess{View: true, Restricted: true, Area: grafanaAreaRights{grafanaStock: own}}
	editor := grafanaAccess{View: true, Edit: true, Persons: true, Load: true} // alles außer den Fachbereichen
	full := editor
	full.Area = grafanaAreaRights{yes, yes, yes, yes}
	wall := grafanaAccess{Wall: true}
	query := func(ds string) string {
		return `{"queries":[{"refId":"A","datasource":{"uid":"` + ds + `"},"rawSql":"SELECT 1"}]}`
	}
	save := func(ds string) string {
		return `{"dashboard":{"panels":[{"datasource":{"uid":"` + ds + `"}}]}}`
	}
	free := map[string]bool{"pdh-betrieb": true}
	for _, c := range []struct {
		name         string
		a            grafanaAccess
		method, path string
		body         string
		want         bool
	}{
		{"Dashboard ohne Recht", none, "GET", "/grafana/d/pdh-material-lager/x", "", false},
		{"Dashboard ohne Recht, Bearbeiter", editor, "GET", "/grafana/api/dashboards/uid/PDH-Material-Lager", "", false},
		{"Dashboard ohne Recht, neue Schnittstelle", editor, "GET", "/grafana/apis/dashboard.grafana.app/v1/namespaces/default/dashboards/pdh-material-lager/dto", "", false},
		{"Dashboard mit Recht", stock, "GET", "/grafana/d/pdh-material-lager/x", "", true},
		{"Wartung ohne Fachrecht", none, "GET", "/grafana/d/pdh-wartung-termine/x", "", true},
		{"Lager ohne Recht", none, "POST", "/grafana/api/ds/query", query("pdh-stat-stock"), false},
		{"Lager ohne Recht, Bearbeiter", editor, "POST", "/grafana/api/ds/query", query("pdh-stat-stock"), false},
		{"Lager über den Namen", editor, "POST", "/grafana/api/ds/query", query("PDH Lager"), false},
		{"Lager über die neue Abfrage", editor, "POST", "/grafana/apis/query.grafana.app/v0alpha1/namespaces/default/query", query("pdh-stat-stock"), false},
		{"Lager mit Recht", stock, "POST", "/grafana/api/ds/query", query("pdh-stat-stock"), true},
		{"Bestellungen nur mit Lagerrecht", stock, "POST", "/grafana/api/ds/query", query("pdh-stat-purchase"), false},
		{"Messmittel nur mit Lagerrecht", stock, "POST", "/grafana/api/ds/query", query("pdh-stat-gauge"), false},
		{"alles mit allen Rechten", full, "POST", "/grafana/api/ds/query", query("pdh-stat-gauge"), true},
		// Die Quellen mit den Daten nennt nie jemand selbst
		{"Datenquelle selbst genannt", full, "POST", "/grafana/api/ds/query", query("pdh-fach-s-all"), false},
		{"Datenquelle selbst genannt, Betrachter", stock, "POST", "/grafana/api/ds/query", query("pdh-fach-s-all"), false},
		{"Name selbst genannt", full, "POST", "/grafana/api/ds/query", query("PDH Fach s-all"), false},
		{"lesen", full, "GET", "/grafana/api/datasources/uid/pdh-fach-s-all", "", false},
		{"lesen über den Namen", full, "GET", "/grafana/api/datasources/name/PDH Fach s-all", "", false},
		{"Durchgriff", full, "GET", "/grafana/api/datasources/proxy/uid/PDH-FACH-s-all/x", "", false},
		{"Dashboard darauf speichern", editor, "POST", "/grafana/api/dashboards/db", save("pdh-fach-s-all"), false},
		{"Platzhalter speichern", editor, "POST", "/grafana/api/dashboards/db", save("pdh-stat-stock"), true},
		{"Dashboard darauf speichern, alle Rechte", full, "POST", "/grafana/api/dashboards/db", save("pdh-fach-r-spg"), false},
		{"neue Schnittstelle, alle Rechte", full, "POST", "/grafana/apis/dashboard.grafana.app/v1/namespaces/default/dashboards", save("PDH Fach r-s"), false},
		{"Alarmprobe darauf, alle Rechte", full, "POST", "/grafana/api/v1/eval", `{"data":[{"datasourceUid":"pdh-fach-r-s"}]}`, false},
		{"Datenquelle darauf umbenennen, alle Rechte", full, "PUT", "/grafana/api/datasources/uid/eigene", `{"uid":"pdh-fach-r-s"}`, false},
		{"Alarm auf „PDH“, alle Rechte", full, "POST", "/grafana/api/ruler/grafana/api/v1/rules/x", `{"grafana_alert":{"data":[{"datasourceUid":"pdh-postgres"}]}}`, true},
		{"eigene Quelle mit Formular, alle Rechte", full, "POST", "/grafana/api/datasources/uid/eigene/resources/api/v1/query", "query=up", true},
		{"unlesbar speichern, alle Rechte", full, "POST", "/grafana/api/dashboards/db", "query=up", false},
		{"Alarm darauf", full, "POST", "/grafana/api/ruler/grafana/api/v1/rules/x", `{"grafana_alert":{"data":[{"datasourceUid":"pdh-fach-p-all"}]}}`, false},
		// Wandbildschirm
		{"Wand: Dashboard", wall, "GET", "/grafana/d/pdh-material-lager/x", "", false},
		{"Wand: Abfrage", wall, "POST", "/grafana/api/ds/query", query("pdh-stat-stock"), false},
		{"Wand: Statistik", wall, "POST", "/grafana/api/ds/query", query("pdh-stat"), true},
	} {
		if ok, why := grafanaGuard(c.method, c.path, []byte(c.body), c.a, free); ok != c.want {
			t.Errorf("%s: %v statt %v (%s)", c.name, ok, c.want, why)
		}
	}
	r := httptest.NewRequest(http.MethodPost, "/grafana/api/ds/query", strings.NewReader("{}"))
	r.Header.Set("X-Datasource-Uid", "pdh-fach-s-all")
	if grafanaHeaderDenied(r, full) == "" {
		t.Error("Kopfzeile mit verborgener Quelle geht durch")
	}
}
