package web

import (
	"strings"
	"testing"
)

// Für Betrachter wird die Statistik-Datenquelle durch die ihrer Abteilung ersetzt, alles andere bleibt.
func TestGrafanaRewriteDs(t *testing.T) {
	in := `{"queries":[{"refId":"A","datasource":{"type":"grafana-postgresql-datasource","uid":"pdh-stat"},"maxDataPoints":1234567890123,"rawSql":"SELECT 'pdh-stat'"},{"refId":"B","datasource":{"uid":"__expr__"}}],"from":"now-6h"}`
	out, ok := grafanaRewriteDs([]byte(in), map[string]string{grafanaStatDS: "pdh-stat-abc"})
	if !ok {
		t.Fatal("nicht umgeschrieben")
	}
	s := string(out)
	mustContain(t, "Abteilung", s, `"uid":"pdh-stat-abc"`, `"uid":"__expr__"`, `1234567890123`, `SELECT 'pdh-stat'`)
	if strings.Contains(s, `"uid":"pdh-stat"`) {
		t.Errorf("Datenquelle für alle steht noch drin: %s", s)
	}
	if _, ok := grafanaRewriteDs([]byte(`{`), map[string]string{grafanaStatDS: "x"}); ok {
		t.Error("kaputter Aufruf")
	}
}

// Ohne Bearbeitungsrecht keine Nebenwege an eine Datenquelle (Ressourcen, Prüfung), auch nicht an die erlaubte.
func TestGrafanaViewerNoDatasourceSubpaths(t *testing.T) {
	view := grafanaAccess{View: true, Restricted: true}
	for path, want := range map[string]bool{
		"/grafana/api/datasources/uid/pdh-stat":           true,
		"/grafana/api/datasources/uid/pdh-stat/resources": false,
		"/grafana/api/datasources/uid/pdh-stat/health":    false,
	} {
		if ok, why := grafanaGuard("GET", path, nil, view, nil); ok != want {
			t.Errorf("%s: %v (%s)", path, ok, why)
		}
	}
}
