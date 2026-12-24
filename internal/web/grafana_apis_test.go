package web

import (
	"io"
	"net/http/httptest"
	"strings"
	"testing"
)

// Grafana 13 schickt neben der Kennung der Datenquelle deren Nummer mit. Die Nummer fällt vor der Prüfung weg (geprüft
// und weitergeleitet wird derselbe Inhalt); eine Abfrage nur mit Nummer bleibt abgelehnt.
func TestGrafanaQueryDropsNumberNextToUID(t *testing.T) {
	read := func(body string) ([]byte, string) {
		r := httptest.NewRequest("POST", "/grafana/api/ds/query", strings.NewReader(body))
		b, ok := grafanaReadBody(r)
		if !ok {
			t.Fatal("nicht gelesen")
		}
		sent, _ := io.ReadAll(r.Body)
		if string(sent) != string(b) || r.ContentLength != int64(len(b)) {
			t.Errorf("weitergeleitet wird etwas anderes als geprüft: %s / %s", sent, b)
		}
		return b, string(b)
	}
	view := grafanaAccess{View: true, Restricted: true}
	b, s := read(`{"queries":[{"refId":"A","datasource":{"uid":"pdh-stat"},"datasourceId":1,"rawSql":"SELECT 1 < 2"}],"from":"1795529996816"}`)
	if strings.Contains(s, "datasourceId") || !strings.Contains(s, "SELECT 1 < 2") || !strings.Contains(s, "1795529996816") {
		t.Errorf("bereinigt: %s", s)
	}
	if ok, why := grafanaGuard("POST", "/grafana/api/ds/query", b, view, nil); !ok {
		t.Errorf("Abfrage mit Kennung und Nummer abgelehnt: %s", why)
	}
	for _, only := range []string{
		`{"queries":[{"refId":"A","datasourceId":2}]}`,
		`{"queries":[{"refId":"A","datasource":{"uid":""},"datasourceId":2}]}`,
		`{"queries":[{"refId":"A","datasource":{"uid":"pdh-stat"}}],"datasourceId":2}`,
	} {
		b, _ := read(only)
		if ok, _ := grafanaGuard("POST", "/grafana/api/ds/query", b, view, nil); ok {
			t.Errorf("durchgelassen: %s", only)
		}
	}
}

// Grafana 13 holt Dashboards über /apis/…: Dort gelten dieselben Grenzen wie auf den alten Wegen.
func TestGrafanaGuardNewerAPIs(t *testing.T) {
	const (
		base  = "/grafana/apis/dashboard.grafana.app/v2/namespaces/default/dashboards"
		flags = "/grafana/apis/features.grafana.app/v0alpha1/namespaces/default/ofrep/v1/evaluate/flags"
	)
	view := grafanaAccess{View: true, Restricted: true}
	edit := grafanaAccess{View: true, Edit: true}
	all := grafanaAccess{View: true, Edit: true, Persons: true}
	screen := grafanaAccess{Wall: true}
	wall := map[string]bool{"pdh-anlagen": true}
	for _, c := range []struct {
		name, method, path string
		a                  grafanaAccess
		want               bool
	}{
		{"Betrachter: Dashboard", "GET", base + "/pdh-anlagen/dto", view, true},
		{"Betrachter: Personen-Dashboard", "GET", base + "/pdh-personen-zeit/dto", view, false},
		{"Bearbeiter ohne Personenrecht", "GET", base + "/pdh-personen-zeit", edit, false},
		{"mit Personenrecht", "GET", base + "/pdh-personen-zeit/dto", all, true},
		{"Liste samt Inhalten", "GET", base, view, false},
		{"Liste mit Personenrecht", "GET", base, all, true},
		{"Beobachten", "GET", "/grafana/apis/dashboard.grafana.app/v2/watch/namespaces/default/dashboards", edit, false},
		{"neu anlegen bleibt möglich", "POST", base, edit, true},
		{"Schalter lesen", "POST", flags, view, true},
		{"Betrachter schreibt nicht", "PUT", base + "/pdh-anlagen", view, false},
		{"Wand: freigegeben", "GET", base + "/pdh-anlagen/dto", screen, true},
		{"Wand: nicht freigegeben", "GET", base + "/pdh-lager/dto", screen, false},
		{"Wand: Personen", "GET", base + "/pdh-personen-zeit/dto", screen, false},
		{"Wand: Liste", "GET", base, screen, false},
		{"Wand: Wegweiser", "GET", "/grafana/apis/dashboard.grafana.app/", screen, true},
		{"Wand: Schalter", "POST", flags, screen, true},
		{"Wand: ändern", "DELETE", base + "/pdh-anlagen", screen, false},
	} {
		if got, why := grafanaGuard(c.method, c.path, nil, c.a, wall); got != c.want {
			t.Errorf("%s: %v (%s), erwartet %v", c.name, got, why, c.want)
		}
	}
}
