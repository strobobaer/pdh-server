package web

import (
	"strings"
	"testing"
)

// Ändernde Aufrufe: gesperrt ist nur, wer eine gesperrte Datenquelle nennt – nicht, wer etwas so benennt.
func TestGrafanaWriteRefs(t *testing.T) {
	editor := grafanaAccess{View: true, Edit: true, Persons: true} // ohne Serverauslastung
	noPers := grafanaAccess{View: true, Edit: true, Load: true}
	full := grafanaAccess{View: true, Edit: true, Persons: true, Load: true}
	const db = "/grafana/api/dashboards/db"
	const imp = "/grafana/api/dashboards/import"
	const conv = "/grafana/api/convert/prometheus/config/v1/rules/x"
	for _, c := range []struct {
		name, method, path, body string
		a                        grafanaAccess
		want                     bool
	}{
		{"Ordner heißt wie die Quelle", "POST", "/grafana/api/folders", `{"title":"PDH Serverauslastung"}`, editor, true},
		{"Panel und Schlagwort heißen so", "POST", db, `{"dashboard":{"title":"PDH Serverauslastung","tags":["pdh-server-load"],"panels":[{"title":"PDH Serverauslastung","type":"text","datasource":{"uid":"pdh-stat"}}]}}`, editor, true},
		{"Ordner heißt PDH Personen", "POST", "/grafana/api/folders", `{"title":"PDH Personen"}`, noPers, true},
		{"Text als Name", "POST", db, `{"dashboard":{"panels":[{"datasource":"PDH Serverauslastung"}]}}`, editor, false},
		{"Objekt", "POST", db, `{"dashboard":{"panels":[{"panels":[{"targets":[{"datasource":{"uid":"pdh-server-load"}}]}]}]}}`, editor, false},
		{"Objekt, Name statt Kennung", "POST", db, `{"dashboard":{"panels":[{"datasource":{"name":"PDH Serverauslastung"}}]}}`, editor, false},
		{"datasourceUid", "POST", "/grafana/api/ruler/grafana/api/v1/rules/x", `{"rules":[{"grafana_alert":{"data":[{"DataSourceUID":"pdh-stat-person"}]}}]}`, noPers, false},
		{"Aufzeichnungsregel", "POST", "/grafana/api/ruler/grafana/api/v1/rules/x", `{"rules":[{"grafana_alert":{"record":{"target_datasource_uid":"pdh-server-load"}}}]}`, editor, false},
		{"Import: Eingabe", "POST", imp, `{"dashboard":{"__inputs":[{"name":"DS_X","label":"X","type":"datasource"}],"panels":[{"datasource":"${DS_X}"}]},"inputs":[{"name":"DS_X","type":"datasource","value":"pdh-server-load"}]}`, editor, false},
		{"Import: Eingabe als Konstante", "POST", imp, `{"dashboard":{"panels":[{"datasource":"${C}"}]},"inputs":[{"name":"C","type":"constant","value":"pdh-server-load"}]}`, editor, false},
		{"Import: nur Beschriftung", "POST", imp, `{"dashboard":{"__inputs":[{"name":"DS_X","label":"PDH Serverauslastung","type":"datasource"}]},"inputs":[{"name":"DS_X","type":"datasource","value":"pdh-stat"}]}`, editor, true},
		{"Variable als Datenquelle", "POST", db, `{"dashboard":{"templating":{"list":[{"name":"q","type":"datasource","current":{"text":"PDH Serverauslastung","value":"pdh-server-load"}}]}}}`, editor, false},
		{"Platzhalter auf Textvariable", "POST", db, `{"dashboard":{"templating":{"list":[{"name":"q","type":"custom","query":"pdh-server-load"}]},"panels":[{"datasource":{"uid":"$q"}}]}}`, editor, false},
		{"Schema v2", "PUT", "/grafana/apis/dashboard.grafana.app/v2/namespaces/default/dashboards/x", `{"spec":{"elements":{"p":{"spec":{"data":{"spec":{"queries":[{"spec":{"query":{"kind":"DataQuery","datasource":{"name":"pdh-server-load"}}}}]}}}}}}}`, editor, false},
		{"JSON Patch", "PATCH", "/grafana/apis/dashboard.grafana.app/v1/namespaces/default/dashboards/x", `[{"op":"replace","path":"/spec/panels/0/datasource/uid","value":"pdh-server-load"}]`, editor, false},
		{"JSON Patch über Umweg", "PATCH", "/grafana/apis/dashboard.grafana.app/v1/namespaces/default/dashboards/x", `[{"op":"add","path":"/spec/title","value":"pdh-server-load"},{"op":"copy","from":"/spec/title","path":"/spec/panels/0/datasource/uid"}]`, editor, false},
		{"doppeltes Feld", "POST", db, `{"dashboard":{"panels":[{"datasource":{"uid":"pdh-server-load"},"datasource":{"type":"x"}}]}}`, editor, false},
		{"Korrelation", "POST", "/grafana/api/datasources/uid/pdh-stat/correlations", `{"targetUID":"pdh-server-load"}`, editor, false},

		{"YAML-Alarmregeln", "POST", conv, "groups:\n  - name: PDH\n    rules:\n      - alert: Test\n        expr: up == 0\n", editor, true},
		{"YAML mit gesperrter Quelle", "POST", conv, "groups:\n  - name: a\n    datasource_uid: pdh-server-load\n", editor, false},
		{"YAML umschrieben", "POST", conv, "a: \"pdh\\x2dserver\\u002dload\"\n", editor, false},
		{"YAML mit allen Rechten: kein Alarm auf der Last", "POST", conv, "a: pdh-server-load\n", full, false},
		{"Bild hochladen", "POST", "/grafana/api/storage/upload", "--b\r\nContent-Disposition: form-data; name=\"file\"; filename=\"a.png\"\r\n\r\n\x89PNG\x00\xff\r\n--b--", editor, true},
		{"Hochladen mit gesperrter Quelle", "POST", "/grafana/api/storage/upload", "--b\r\n\r\n{\"uid\":\"pdh-server-load\"}\r\n--b--", editor, false},
		{"eigenes Dashboard „alert“ mit Recht", "PUT", "/grafana/apis/dashboard.grafana.app/v1/namespaces/default/dashboards/alerts", `{"spec":{"panels":[{"datasource":{"uid":"pdh-server-load"}}]}}`, full, true},
	} {
		if got, why := grafanaGuard(c.method, c.path, []byte(c.body), c.a, nil); got != c.want {
			t.Errorf("%s: %v (%s), erwartet %v", c.name, got, why, c.want)
		}
	}
	// sehr tief verschachtelt: kein Absturz
	if ok, _ := grafanaGuard("POST", db, []byte(strings.Repeat("[", 1<<20)), editor, nil); !ok {
		t.Log("abgelehnt")
	}
}
