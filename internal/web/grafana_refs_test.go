package web

import (
	"net/http/httptest"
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
		{"YAML umschrieben", "POST", conv, "datasource_uid: \"pdh\\x2dserver\\u002dload\"\n", editor, false},
		{"YAML mit allen Rechten: kein Alarm auf der Last", "POST", conv, "datasource_uid: pdh-server-load\n", full, false},
		{"eigenes Dashboard „alert“ mit Recht", "PUT", "/grafana/apis/dashboard.grafana.app/v1/namespaces/default/dashboards/alerts", `{"spec":{"panels":[{"datasource":{"uid":"pdh-server-load"}}]}}`, full, true},
	} {
		if got, why := grafanaGuard(c.method, c.path, []byte(c.body), c.a, nil); got != c.want {
			t.Errorf("%s: %v (%s), erwartet %v", c.name, got, why, c.want)
		}
	}
	// sehr tief verschachtelt: lesbar bis zur Grenze der JSON-Bibliothek, darüber abgelehnt – nie ein Absturz
	deep := func(n int) string { return strings.Repeat("[", n) + strings.Repeat("]", n) }
	if ok, why := grafanaGuard("POST", db, []byte(deep(5000)), editor, nil); !ok {
		t.Errorf("5000 Ebenen: %s", why)
	}
	if ok, _ := grafanaGuard("POST", db, []byte(deep(1<<20)), editor, nil); ok {
		t.Error("eine Million Ebenen durchgelassen")
	}
}

// Grafana liest nur den ersten JSON-Wert. Alles, was nicht genau ein gültiger Wert ist, bleibt deshalb draußen.
func TestGrafanaWriteOnlyWholeJSON(t *testing.T) {
	editor := grafanaAccess{View: true, Edit: true, Persons: true}
	full := grafanaAccess{View: true, Edit: true, Persons: true, Load: true}
	ref := `{"data":[{"datasourceUid":"pdh\u002dserver-load","x":"\u007f"}]}`
	raw := "{\"data\":[{\"datasourceUid\":\"pdh\\u002dserver-load\",\"x\":\"\x7f\"}]}"
	good := `{"data":[{"datasourceUid":"pdh-stat"}]}`
	for name, body := range map[string]string{
		"umschrieben": ref, "DEL": raw, "Anhang": ref + " junk", "DEL und Anhang": raw + " junk", "zwei Werte": good + ref,
		"zweiter Wert davor": ref + good, "BOM": "\ufeff" + ref, "doppelte Schlüssel": `{"data":[{"datasourceUid":"pdh-server-load","datasourceUid":"pdh-stat"}]}`,
		"Schlüssel groß": `{"DATA":[{"DATASOURCEUID":"PDH-Server-Load"}]}`, "Formular": "data=%7B%22datasourceUid%22%3A%22pdh%2Dserver%2Dload%22%7D",
		"YAML": "data:\n  - datasourceUid: pdh-server-load\n", "nur Anhang harmlos": good + " junk",
	} {
		for _, p := range []string{"/grafana/api/v1/eval", "/grafana/api/ruler/grafana/api/v1/rules/abc", "/grafana/api/v1/provisioning/alert-rules",
			"/grafana/apis/rules.alerting.grafana.app/v0alpha1/namespaces/default/alertrules", "/grafana/api/convert/prometheus/config/v1/rules/x"} {
			for who, a := range map[string]grafanaAccess{"ohne Lastrecht": editor, "mit allen Rechten": full} {
				if ok, _ := grafanaGuard("POST", p, []byte(body), a, nil); ok {
					t.Errorf("%s an %s %s durchgelassen", name, p, who)
				}
			}
		}
		if ok, _ := grafanaGuard("POST", "/grafana/api/dashboards/db", []byte(body), editor, nil); ok {
			t.Errorf("%s: Dashboard durchgelassen", name)
		}
	}
	for _, c := range []struct {
		name, method, path, body string
		a                        grafanaAccess
		want                     bool
	}{
		{"gültiges JSON", "POST", "/grafana/api/v1/eval", good, editor, true},
		{"gültiges JSON mit Leerraum", "POST", "/grafana/api/v1/eval", "\n" + good + "\n", full, true},
		{"YAML an die neue Schnittstelle", "POST", "/grafana/apis/dashboard.grafana.app/v1/namespaces/default/dashboards", "spec:\n  title: a\n", editor, true},
		{"YAML kaputt", "POST", "/grafana/apis/dashboard.grafana.app/v1/namespaces/default/dashboards", "a: [", editor, false},
		{"YAML: Kommentar und Titel", "POST", "/grafana/api/convert/prometheus/config/v1/rules/x", "# PDH Serverauslastung\ngroups:\n  - name: PDH Serverauslastung\n", editor, true},
		{"YAML kaputt am Umwandler", "POST", "/grafana/api/convert/prometheus/config/v1/rules/x", "a: \"\x7f", editor, false},

		{"PATCH: Titel heißt so", "PATCH", "/grafana/apis/dashboard.grafana.app/v1/namespaces/default/dashboards/x", `[{"op":"replace","path":"/spec/title","value":"PDH Serverauslastung"}]`, editor, true},
		{"PATCH zusammenführen: Titel", "PATCH", "/grafana/apis/folder.grafana.app/v1/namespaces/default/folders/x", `{"spec":{"title":"PDH Serverauslastung"}}`, editor, true},
		{"PATCH kopiert in eine Datenquelle", "PATCH", "/grafana/apis/dashboard.grafana.app/v1/namespaces/default/dashboards/x", `[{"op":"copy","from":"/spec/title","path":"/spec/panels/0/datasource/uid"}]`, editor, false},
		{"PATCH ganzes Panel", "PATCH", "/grafana/apis/dashboard.grafana.app/v1/namespaces/default/dashboards/x", `[{"op":"add","path":"/spec/panels/0","value":{"datasource":{"uid":"pdh-server-load"}}}]`, editor, false},
		{"Platzhalter, Panel heißt so", "POST", "/grafana/api/dashboards/db", `{"dashboard":{"panels":[{"title":"PDH Serverauslastung","datasource":{"uid":"${ds}"}}]}}`, editor, true},
	} {
		if got, why := grafanaGuard(c.method, c.path, []byte(c.body), c.a, nil); got != c.want {
			t.Errorf("%s: %v (%s), erwartet %v", c.name, got, why, c.want)
		}
	}
}

// Hochgeladene Dateien: Bilder (auch SVG) gehen durch, anderes nur vollständig lesbar und ohne gesperrte Datenquelle.
func TestGrafanaUpload(t *testing.T) {
	editor := grafanaAccess{View: true, Edit: true, Persons: true}
	part := func(b, content string) string {
		return "--" + b + "\r\nContent-Disposition: form-data; name=\"file\"; filename=\"a\"\r\n\r\n" + content + "\r\n--" + b + "--\r\n"
	}
	const ct = "multipart/form-data; boundary=b"
	for _, c := range []struct {
		name, ctype, body string
		want              bool
	}{
		{"PNG", ct, part("b", "\x89PNG\r\n\x1a\n\x00\xff"), true},
		{"SVG", ct, part("b", "<svg xmlns=\"http://www.w3.org/2000/svg\" viewBox=\"0 0 1 1\"><path d='M0: {'/></svg>"), true},
		{"SVG mit Kopfzeile", ct, part("b", "\ufeff\n<?xml version=\"1.0\"?>\n<svg a=\"b: c\">\n\t<g/></svg>"), true},
		{"JSON", ct, part("b", `{"uid":"pdh-stat"}`), true},
		{"gesperrte Quelle", ct, part("b", `{"uid":"pdh\u002dserver-load"}`), false},
		{"weder Bild noch lesbar", ct, part("b", "\x00\x01\x7f"), false},
		{"Trennzeichen nur aus dem Kopf", "multipart/form-data; boundary=echt", "--falsch\r\n" + part("echt", `{"uid":"pdh-server-load"}`), false},
		{"anderes Trennzeichen", "multipart/form-data; boundary=echt", part("b", "\x89PNG\r\n\x1a\n"), false},
		{"ohne Trennzeichen", "multipart/form-data", part("b", "x"), false},
		{"kein Formular", "application/json", `{"uid":"pdh-stat"}`, false},
	} {
		r := httptest.NewRequest("POST", "/grafana/api/storage/upload", nil)
		r.Header.Set("Content-Type", c.ctype)
		if why := grafanaUploadDenied(r, []byte(c.body), editor); (why == "") != c.want {
			t.Errorf("%s: %q, erlaubt erwartet: %v", c.name, why, c.want)
		}
	}
}
