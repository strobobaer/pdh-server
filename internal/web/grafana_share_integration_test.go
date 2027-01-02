//go:build integration

package web

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// Momentaufnahmen, öffentliche Dashboards, Datenquellen über Nummern und die Liste der Dashboards: gesperrt ist nur, was
// Auslastung oder Personendaten trägt; alles andere bleibt für Bearbeiter offen wie vor 0.82.471.
func TestGrafanaShareRightsIntegration(t *testing.T) {
	e := newSREnv(t)
	_ = coreServer(e)

	dash := func(uid, ds string) string {
		return `{"uid":"` + uid + `","title":"x","panels":[{"id":1,"title":"a","datasource":{"type":"grafana-postgresql-datasource","uid":"` + ds + `"}}]}`
	}
	dashboards := map[string]string{
		"pdh-betrieb":    dash("pdh-betrieb", "pdh-stat"),
		"eigenes":        `{"uid":"eigenes","title":"PDH Personen","panels":[{"title":"PDH Serverauslastung","datasource":{"uid":"pdh-stat"}}]}`,
		"kopie-last":     dash("kopie-last", "pdh-server-load"),
		"kopie-person":   dash("kopie-person", "pdh-stat-person"),
		"kopie-lager":    dash("kopie-lager", "pdh-stat-stock"),
		"waehlbar":       `{"uid":"waehlbar","elements":{"p":{"datasource":{"name":"${ds}"}}}}`,
		"bib-waehlbar":   `{"uid":"bib-waehlbar","panels":[{"libraryPanel":{"uid":"lib-wahl"}}]}`,
		"mit-bibliothek": `{"uid":"mit-bibliothek","panels":[{"libraryPanel":{"uid":"lib-last","name":"x"}}]}`,
		// jemand hat ein Personen-Panel ergänzt
		"pdh-serverauslastung": `{"uid":"pdh-serverauslastung","panels":[{"datasource":{"uid":"pdh-server-load"}},{"datasource":{"uid":"pdh-stat-person"}}]}`,
		"pdh-personen-zeit":    dash("pdh-personen-zeit", "pdh-stat-person"),
	}
	var mu sync.Mutex
	snaps := map[string]json.RawMessage{
		// Bestand vor der Kennzeichnung
		"alt-ok":     json.RawMessage(`{"uid":"pdh-betrieb","snapshot":{"originalUrl":"/d/pdh-betrieb"},"panels":[]}`),
		"alt-person": json.RawMessage(`{"uid":"kopie-person","snapshot":{"originalUrl":"/d/kopie-person"},"panels":[]}`),
		// zwischen 0.82.471 und 0.82.551 gekennzeichnet, ohne Fachbereiche
		"alt-zeichen":     json.RawMessage(`{"uid":"eigenes","pdhRechte":{"person":false,"load":false},"panels":[{"targets":[{"snapshot":[{"schema":{"meta":{"executedQueryString":"SELECT 1 FROM stat.faults"}},"data":{"values":[[1]]}}]}]}]}`),
		"alt-zeichen-roh": json.RawMessage(`{"uid":"eigenes","pdhRechte":{"person":false,"load":false},"panels":[{"targets":[{"snapshot":[{"schema":{"meta":{"executedQueryString":"SELECT stock_qty FROM spare_parts"}},"data":{"values":[[1]]}}]}]}]}`),
		"alt-werte":       json.RawMessage(`{"uid":"eigenes","panels":[{"snapshotData":[{"fields":[{"name":"x","values":[7]}]}]}]}`),
		"alt-weg":         json.RawMessage(`{"uid":"geloescht","snapshot":{"originalUrl":"/d/geloescht"},"panels":[]}`),
	}
	broken := false
	libCalls := 0
	many := []string{}
	for i := range 500 {
		many = append(many, fmt.Sprintf(`{"libraryPanel":{"uid":"viele-%d"}}`, i))
	}
	dashboards["viele"] = `{"uid":"viele","panels":[` + strings.Join(many, ",") + `]}`
	gf := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		defer mu.Unlock()
		p := strings.TrimPrefix(r.URL.Path, "/grafana")
		w.Header().Set("Content-Type", "application/json")
		notFound := func() { w.WriteHeader(http.StatusNotFound); _, _ = w.Write([]byte(`{"message":"Not found"}`)) }
		if r.Header.Get("X-WEBAUTH-USER") == grafanaSetupUser {
			switch {
			case broken:
				w.WriteHeader(http.StatusInternalServerError)
			case strings.HasPrefix(p, "/api/dashboards/uid/"):
				if d, ok := dashboards[strings.TrimPrefix(p, "/api/dashboards/uid/")]; ok {
					_, _ = w.Write([]byte(`{"meta":{"folderTitle":"PDH Personen"},"dashboard":` + d + `}`))
					return
				}
				notFound()
			case p == "/apis/dashboard.grafana.app/v2/namespaces/default/dashboards/nur-neu":
				_, _ = w.Write([]byte(`{"kind":"Dashboard","metadata":{"name":"nur-neu"},"spec":{"elements":{"p":{"spec":{"data":{"spec":{"queries":[{"spec":{"query":{"datasource":{"name":"pdh-server-load"}}}}]}}}}}}}`))
			case strings.HasPrefix(p, "/api/snapshots/"):
				d, ok := snaps[strings.TrimPrefix(p, "/api/snapshots/")]
				if !ok {
					notFound()
					return
				}
				_, _ = w.Write([]byte(`{"meta":{"isSnapshot":true},"dashboard":` + string(d) + `}`))
			case strings.HasPrefix(p, "/api/library-elements/viele-"):
				libCalls++
				_, _ = w.Write([]byte(`{"result":{"model":{}}}`))
			case p == "/api/dashboards/public-dashboards":
				_, _ = w.Write([]byte(`{"publicDashboards":[{"accessToken":"tok-ok","dashboardUid":"pdh-betrieb"},{"accessToken":"tok-last","dashboardUid":"kopie-last"},
					{"accessToken":"tok-beides","dashboardUid":"pdh-serverauslastung"},{"accessToken":"tok-neu","dashboardUid":"nur-neu"},
					{"accessToken":"tok-weg","dashboardUid":"geloescht"},{"accessToken":"tok-person","dashboardUid":"kopie-person"}],"totalCount":3,"page":1,"perPage":1000}`))
			case p == "/api/datasources":
				_, _ = w.Write([]byte(`[{"id":1,"uid":"pdh-stat"},{"id":2,"uid":"pdh-stat-person"},{"id":3,"uid":"pdh-postgres"},{"id":4,"uid":"pdh-server-load"},{"id":5,"uid":"pdh-fach-r-spg"}]`))
			case p == "/api/library-elements/lib-wahl":
				_, _ = w.Write([]byte(`{"result":{"uid":"lib-wahl","model":{"datasource":{"uid":"${ds}"}}}}`))
			case p == "/api/library-elements/lib-last":
				_, _ = w.Write([]byte(`{"result":{"uid":"lib-last","model":{"datasource":{"uid":"pdh-server-load"}}}}`))
			case p == "/api/search" && r.URL.Query().Get("dashboardIds") == "7":
				_, _ = w.Write([]byte(`[{"id":7,"uid":"pdh-serverauslastung"}]`))
			case p == "/api/search":
				_, _ = w.Write([]byte(`[{"id":5,"uid":"pdh-betrieb"}]`))
			default:
				notFound()
			}
			return
		}
		switch {
		case r.Method == "POST" && p == "/api/snapshots":
			var c struct {
				Dashboard json.RawMessage `json:"dashboard"`
			}
			_ = json.NewDecoder(bytes.NewReader(b)).Decode(&c) // wie Grafana: nur der erste Wert
			key := fmt.Sprintf("neu%d", len(snaps))
			snaps[key] = c.Dashboard
			_, _ = w.Write([]byte(`{"key":"` + key + `"}`))
		case r.Method == "GET" && (strings.HasPrefix(p, "/api/snapshots/") || strings.HasSuffix(p, "/dashboard")):
			seg := strings.Split(p, "/")
			key := seg[len(seg)-1]
			if key == "dashboard" {
				key = seg[len(seg)-2]
			}
			d, ok := snaps[key]
			if !ok {
				notFound()
				return
			}
			if strings.HasPrefix(p, "/apis/") { // so antwortet Grafana 13
				_, _ = w.Write([]byte(`{"kind":"Dashboard","metadata":{"namespace":"default"},"spec":` + string(d) + `,"status":{}}`))
				return
			}
			_, _ = w.Write([]byte(`{"meta":{"isSnapshot":true},"dashboard":` + string(d) + `}`))
		case r.Method == "GET" && strings.HasSuffix(p, "/dashboards") && strings.HasPrefix(p, "/apis/"):
			items := []string{}
			for uid, d := range dashboards {
				items = append(items, `{"metadata":{"name":"`+uid+`"},"spec":`+d+`}`)
			}
			_, _ = w.Write([]byte(`{"kind":"DashboardList","metadata":{"continue":"abc"},"items":[` + strings.Join(items, ",") + `]}`))
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	t.Cleanup(gf.Close)
	t.Setenv("PDH_GRAFANA_INTERNAL_URL", gf.URL)
	t.Setenv("PDH_GRAFANA_DB_PASSWORD", "")

	editor := e.user("gsedit", coreRole(e, "gs1", "statistics.view", "statistics.edit"), false)
	persons := e.user("gsperson", coreRole(e, "gs2", "statistics.view", "statistics.edit", "statistics.persons"), false)
	load := e.user("gsload", coreRole(e, "gs3", "statistics.view", "statistics.edit", "system.load_view"), false)
	full := e.user("gsfull", coreRole(e, "gs4", "statistics.view", "statistics.edit", "statistics.persons", "system.load_view",
		"inventory.view", permPurchaseView, permGaugesView, permToolingView, permToolingEdit, permToolingLabor), false)
	noCost := e.user("gsnocost", coreRole(e, "gs6", "statistics.view", "statistics.edit", "statistics.persons", "system.load_view",
		"inventory.view", permPurchaseView, permGaugesView, "tooling.admin"), false)
	viewer := e.user("gsview", coreRole(e, "gs5", "statistics.view"), false)
	e.warm()

	call := func(who, method, path, body string) (int, string) {
		req := httptest.NewRequest(method, path, strings.NewReader(body)).WithContext(coreReq(e, who).Context())
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept-Encoding", "gzip")
		w := httptest.NewRecorder()
		e.h.GrafanaProxy(w, req)
		return w.Code, w.Body.String()
	}
	const no, yes = http.StatusForbidden, http.StatusOK
	check := func(name, who, method, path, body string, want int) string {
		t.Helper()
		code, out := call(who, method, path, body)
		if code != want {
			t.Errorf("%s: HTTP %d statt %d: %.200s", name, code, want, out)
		}
		return out
	}
	snapOf := func(uid, extra string) string {
		return `{"name":"n","dashboard":{"uid":"` + uid + `","title":"n","panels":[{"datasource":{"type":"grafana","uid":"grafana"},"targets":[{"snapshot":[{"schema":{"meta":{` + extra + `}}}]}]}]}}`
	}
	create := func(name, who, uid, extra string) string {
		t.Helper()
		out := check(name, who, "POST", "/grafana/api/snapshots", snapOf(uid, extra), yes)
		var k struct{ Key string }
		_ = json.Unmarshal([]byte(out), &k)
		return "/grafana/api/snapshots/" + k.Key
	}

	// Anlegen: nur mit gesperrtem Inhalt abgelehnt
	plain := create("Bearbeiter: unbedenkliche Aufnahme", editor, "eigenes", "")
	check("Aufnahme des Lastdashboards ohne Recht", editor, "POST", "/grafana/api/snapshots", snapOf("pdh-serverauslastung", ""), no)
	check("Aufnahme einer Kopie des Lastdashboards", persons, "POST", "/grafana/api/snapshots", snapOf("kopie-last", ""), no)
	check("Aufnahme mit Bibliotheks-Panel der Last", persons, "POST", "/grafana/api/snapshots", snapOf("mit-bibliothek", ""), no)
	check("Aufnahme einer Personen-Kopie", load, "POST", "/grafana/api/snapshots", snapOf("kopie-person", ""), no)
	check("Aufnahme mit Abfragetext der Last", editor, "POST", "/grafana/api/snapshots", snapOf("eigenes", `"executedQueryString":"SELECT 1 FROM stat_load.minute"`), no)
	check("Aufnahme mit Anhang", persons, "POST", "/grafana/api/snapshots", snapOf("kopie-last", "")+" x", no)
	check("Last nie an den fremden Dienst", full, "POST", "/grafana/api/snapshots", strings.Replace(snapOf("kopie-last", ""), `{"name"`, `{"external":true,"name"`, 1), no)
	loadSnap := create("Aufnahme der Last mit Recht", load, "kopie-last", "")
	personSnap := create("Aufnahme Personen mit Recht", persons, "kopie-person", "")
	freshSnap := create("noch nicht gespeicherte Personen-Abfrage", full, "eigenes", `"executedQueryString":"SELECT 1 FROM stat_person.time_hours"`)

	check("Aufnahme des Lagers ohne Recht", persons, "POST", "/grafana/api/snapshots", snapOf("kopie-lager", ""), no)
	check("Aufnahme mit Abfragetext der Bestellungen", persons, "POST", "/grafana/api/snapshots", snapOf("eigenes", `"executedQueryString":"SELECT 1 FROM stat_purchase.purchases"`), no)
	stockSnap := create("Aufnahme des Lagers mit Recht", full, "kopie-lager", "")

	// Werte ohne nachweisbare Herkunft: gespeichert nur mit der Kennzeichnung der Bereiche, die die anlegende Person sieht
	values := func(meta string) string {
		return `{"name":"n","dashboard":{"uid":"eigenes","panels":[{"targets":[{"snapshot":[{"schema":{"meta":{` + meta + `}},"data":{"values":[[7]]}}]}]}]}}`
	}
	snap := func(name, who, body string) string {
		t.Helper()
		var k struct{ Key string }
		_ = json.Unmarshal([]byte(check(name, who, "POST", "/grafana/api/snapshots", body, yes)), &k)
		return "/grafana/api/snapshots/" + k.Key
	}
	bare := snap("Werte ohne Abfragetext", full, values(""))
	rawSnap := snap("Werte aus der freien Abfrage", full, values(`"executedQueryString":"SELECT stock_qty FROM spare_parts"`))
	statSnap := snap("Werte aus der Statistik", full, values(`"executedQueryString":"SELECT 1 FROM stat.faults"`))
	alias := snap("stat. nur als Kürzel und im Kommentar", full, values(`"executedQueryString":"SELECT stat.stock_qty FROM spare_parts stat -- FROM stat.faults"`))
	joined := snap("Statistik mit Rohtabelle", full, values(`"executedQueryString":"SELECT p.price FROM stat.faults JOIN tooling_items p ON true"`))
	rawRef := snap("Verweis auf PDH", full, `{"name":"n","dashboard":{"uid":"eigenes","panels":[{"datasource":{"uid":"pdh-postgres"}}]}}`)
	noArea := snap("ohne Fachrecht angelegt: kann keine Fachzahlen tragen", persons, values(`"executedQueryString":"SELECT name FROM spare_parts"`))

	// Lesen: der Inhalt entscheidet
	for _, c := range []struct {
		name, who, path string
		want            int
	}{
		{"unbedenklich", editor, plain, yes},
		{"unbedenklich, Betrachter", viewer, plain, yes},
		{"Last ohne Recht", editor, loadSnap, no},
		{"Last mit Personenrecht", persons, loadSnap, no},
		{"Last mit Recht", load, loadSnap, yes},
		{"Personen ohne Recht", load, personSnap, no},
		{"Personen mit Recht", persons, personSnap, yes},
		{"Personen aus dem Abfragetext", load, freshSnap, no},
		{"alles mit allen Rechten", full, loadSnap, yes},
		{"Lager ohne Recht", persons, stockSnap, no},
		{"Lager ohne Recht, Betrachter", viewer, stockSnap, no},
		{"Lager mit Recht", full, stockSnap, yes},
		{"Werte ohne Abfragetext, ohne Fachrecht", persons, bare, no},
		{"Werte ohne Abfragetext, alle Rechte", full, bare, yes},
		{"freie Abfrage, ohne Fachrecht", persons, rawSnap, no},
		{"freie Abfrage, alle Rechte", full, rawSnap, yes},
		{"stat. nur als Kürzel", persons, alias, no},
		{"Statistik mit Rohtabelle", persons, joined, no},
		{"Statistik mit Rohtabelle, alle Rechte", full, joined, yes},
		{"Werkzeugkosten möglich, Werkzeug-Administrator", noCost, joined, no},
		{"alte Kennzeichnung, Werkzeug-Administrator", noCost, "/grafana/api/snapshots/alt-zeichen-roh", no},
		{"Werte aus der Statistik", viewer, statSnap, yes},
		{"Verweis auf PDH", persons, rawRef, no},
		{"ohne Fachrecht angelegt", viewer, noArea, yes},
		{"alte Kennzeichnung, Statistik", viewer, "/grafana/api/snapshots/alt-zeichen", yes},
		{"alte Kennzeichnung, freie Abfrage", persons, "/grafana/api/snapshots/alt-zeichen-roh", no},
		{"alte Kennzeichnung, freie Abfrage, alle Rechte", full, "/grafana/api/snapshots/alt-zeichen-roh", yes},
		{"Bestand mit Werten ohne Abfragetext", persons, "/grafana/api/snapshots/alt-werte", no},
		{"Bestand unbedenklich", editor, "/grafana/api/snapshots/alt-ok", yes},
		{"Bestand Personen", editor, "/grafana/api/snapshots/alt-person", no},
		{"Bestand Personen mit Recht", persons, "/grafana/api/snapshots/alt-person", yes},
		{"Bestand ohne Vorlage: Herkunft unklar", editor, "/grafana/api/snapshots/alt-weg", no},
		{"Bestand ohne Vorlage, Personenrecht", persons, "/grafana/api/snapshots/alt-weg", no},
		{"Bestand ohne Vorlage, alle Rechte", full, "/grafana/api/snapshots/alt-weg", yes},
		{"neue Schnittstelle, Last", editor, strings.Replace(loadSnap, "/api/snapshots/", "/apis/dashboard.grafana.app/v0alpha1/namespaces/default/snapshots/", 1) + "/dashboard", no},
		{"neue Schnittstelle, unbedenklich", editor, strings.Replace(plain, "/api/snapshots/", "/apis/dashboard.grafana.app/v0alpha1/namespaces/default/snapshots/", 1) + "/dashboard", yes},
		{"Liste der Aufnahmen", editor, "/grafana/api/dashboard/snapshots", yes},
		{"Seite einer Aufnahme", viewer, "/grafana/dashboard/snapshot/abc", yes},
	} {
		check(c.name, c.who, "GET", c.path, "", c.want)
	}
	// Die Kennzeichnung hält auch, wenn das Dashboard danach geändert wird
	mu.Lock()
	keep := dashboards["kopie-last"]
	dashboards["kopie-last"] = dash("kopie-last", "pdh-stat")
	mu.Unlock()
	check("Last, Vorlage inzwischen geändert", editor, "GET", loadSnap, "", no)
	mu.Lock()
	dashboards["kopie-last"] = keep
	mu.Unlock()

	// Öffentliche Dashboards
	check("öffentlich unbedenklich lesen", editor, "GET", "/grafana/api/public/dashboards/tok-ok", "", yes)
	check("öffentlich unbedenklich abfragen", editor, "POST", "/grafana/api/public/dashboards/tok-ok/panels/1/query", "{}", yes)
	check("öffentlich Last", persons, "POST", "/grafana/api/public/dashboards/tok-last/panels/1/query", "{}", no)
	check("öffentlich Last mit Recht", load, "POST", "/grafana/api/public/dashboards/tok-last/panels/1/query", "{}", yes)
	check("öffentlich Personen", load, "GET", "/grafana/api/public/dashboards/tok-person", "", no)
	check("öffentlich: Lastdashboard mit Personen-Panel", load, "GET", "/grafana/api/public/dashboards/tok-beides", "", no)
	check("öffentlich: nur über die neue Schnittstelle lesbar", persons, "GET", "/grafana/api/public/dashboards/tok-neu", "", no)
	check("öffentlich: Dashboard weg", persons, "GET", "/grafana/api/public/dashboards/tok-weg", "", no)
	check("veröffentlichen: unbekanntes Dashboard", editor, "POST", "/grafana/api/dashboards/uid/geloescht/public-dashboards", `{"isEnabled":true}`, no)
	check("veröffentlichen: neuer Aufbau", persons, "POST", "/grafana/api/dashboards/uid/nur-neu/public-dashboards", `{"isEnabled":true}`, no)
	check("sehr viele Bibliotheks-Panels", editor, "POST", "/grafana/api/dashboards/uid/viele/public-dashboards", `{"isEnabled":true}`, no)
	if libCalls > 100 {
		t.Errorf("%d Rückfragen für einen Aufruf", libCalls)
	}

	// Bilder erzeugt Grafana am PDH vorbei: dieselbe Prüfung vorher
	key := func(p string) string {
		return "/grafana/render/dashboard/snapshot/" + strings.TrimPrefix(p, "/grafana/api/snapshots/")
	}
	check("Bild einer unbedenklichen Aufnahme", editor, "GET", key(plain), "", yes)
	check("Bild einer Last-Aufnahme", persons, "GET", key(loadSnap), "", no)
	check("Bild einer Personen-Aufnahme", load, "GET", key(personSnap), "", no)
	check("Bild einer unbekannten Aufnahme", editor, "GET", key("/grafana/api/snapshots/gibtsnicht"), "", no)
	check("Bild einer Last-Kopie", persons, "GET", "/grafana/render/d-solo/kopie-last/x?panelId=1", "", no)
	check("Bild eines unbedenklichen Dashboards", editor, "GET", "/grafana/render/d-solo/eigenes/x?panelId=1", "", yes)
	check("Bild mit wählbarer Datenquelle", persons, "GET", "/grafana/render/d/waehlbar/x?var-ds=pdh-server-load", "", no)
	check("Bild mit wählbarer Datenquelle im Bibliotheks-Panel", persons, "GET", "/grafana/render/d/bib-waehlbar/x?var-ds=pdh-server-load", "", no)
	check("Bild einer freien Abfrage", persons, "GET", "/grafana/render/explore?left=x", "", no)
	check("Bild über öffentliches Dashboard", persons, "GET", "/grafana/render/public-dashboards/tok-last", "", no)
	check("Bild für Betrachter: ohne Abteilungsgrenze", viewer, "GET", "/grafana/render/d-solo/pdh-betrieb/x", "", no)
	check("Bild mit allen Rechten", full, "GET", "/grafana/render/explore?left=x", "", yes)
	check("öffentlich unbekannt", editor, "GET", "/grafana/api/public/dashboards/gibtsnicht", "", no)
	check("veröffentlichen unbedenklich", editor, "POST", "/grafana/api/dashboards/uid/eigenes/public-dashboards", `{"isEnabled":true}`, yes)
	check("veröffentlichen Last-Kopie", persons, "POST", "/grafana/api/dashboards/uid/kopie-last/public-dashboards", `{"isEnabled":true}`, no)

	// Datenquellen über Nummern: mit Personenrecht wie bisher, nur nicht die Last
	byID := func(id string) string { return `{"queries":[{"refId":"A","datasourceId":` + id + `}]}` }
	check("Nummer: Statistik", persons, "POST", "/grafana/api/ds/query", byID("1"), yes)
	check("Nummer: Last", persons, "POST", "/grafana/api/ds/query", byID("4"), no)
	check("Nummer: unbekannt", persons, "POST", "/grafana/api/ds/query", byID("99"), no)
	check("Nummer ohne Personenrecht wie bisher", load, "POST", "/grafana/api/ds/query", byID("1"), no)
	check("Quelle 3 lesen", persons, "GET", "/grafana/api/datasources/3", "", yes)
	check("Quelle 4 lesen", persons, "GET", "/grafana/api/datasources/4", "", no)
	check("Quelle 4 Durchgriff", persons, "GET", "/grafana/api/datasources/proxy/4/x", "", no)
	check("Nummer: verborgene Quelle, alle Rechte", full, "POST", "/grafana/api/ds/query", byID("5"), no)
	check("verborgene Quelle über die Nummer umbenennen", full, "PUT", "/grafana/api/datasources/5", `{"uid":"meine","name":"meine"}`, no)
	check("Quelle 4 mit allen Rechten", full, "GET", "/grafana/api/datasources/4", "", yes)
	check("Dashboard-Nummer Last", persons, "GET", "/grafana/api/dashboards/id/7/versions", "", no)
	check("Dashboard-Nummer andere", persons, "GET", "/grafana/api/dashboards/id/5/versions", "", yes)
	check("Vergleich Last", persons, "POST", "/grafana/api/dashboards/calculate-diff", `{"base":{"dashboardId":7,"version":1},"new":{"dashboardId":5,"version":1}}`, no)
	check("Vergleich andere", persons, "POST", "/grafana/api/dashboards/calculate-diff", `{"base":{"dashboardId":5,"version":1},"new":{"dashboardId":5,"version":2}}`, yes)

	// Liste der Dashboards samt Inhalt: das Lastdashboard fehlt, der Rest bleibt
	const list = "/grafana/apis/dashboard.grafana.app/v1/namespaces/default/dashboards"
	out := check("Liste mit Personenrecht", persons, "GET", list, "", yes)
	if strings.Contains(out, `"name":"pdh-serverauslastung"`) || !strings.Contains(out, `"name":"pdh-betrieb"`) || !strings.Contains(out, `"continue":"abc"`) {
		t.Errorf("Liste ohne Lastrecht: %s", out)
	}
	if out = check("Liste mit allen Rechten", full, "GET", list, "", yes); !strings.Contains(out, `"name":"pdh-serverauslastung"`) {
		t.Errorf("Liste mit allen Rechten: %s", out)
	}
	check("Liste beobachten", persons, "GET", list+"?watch=true", "", no)
	check("Liste ohne Personenrecht wie bisher", load, "GET", list, "", no)

	// Antwortet Grafana auf Rückfragen nicht, bleibt Unklares zu
	mu.Lock()
	broken = true
	mu.Unlock()
	check("Rückfrage gestört: Aufnahme", editor, "POST", "/grafana/api/snapshots", snapOf("eigenes", ""), no)
	check("Rückfrage gestört: öffentlich", editor, "GET", "/grafana/api/public/dashboards/tok-ok", "", no)
	check("Rückfrage gestört: Nummer", persons, "GET", "/grafana/api/datasources/3", "", no)
	check("gekennzeichnete Aufnahme bleibt lesbar", editor, "GET", plain, "", yes)

	// zu groß: eigener Text
	big := `{"dashboard":{"title":"` + strings.Repeat("x", 33<<20) + `"}}`
	if code, out := call(editor, "POST", "/grafana/api/dashboards/db", big); code != http.StatusRequestEntityTooLarge || strings.Contains(out, "Abfrage") || !strings.Contains(out, "32 MB") {
		t.Errorf("zu groß: HTTP %d %s", code, out)
	}
	check("Import mit 10 MB", editor, "POST", "/grafana/api/dashboards/import", `{"dashboard":{"title":"`+strings.Repeat("x", 10<<20)+`"}}`, yes)
	check("zu groß, auch mit allen Rechten", full, "POST", "/grafana/api/dashboards/db", big, http.StatusRequestEntityTooLarge)
}

// Ein hängendes Grafana hält bei der Einrichtung der Datenquelle nicht alle Aufrufe auf.
func TestGrafanaLoadSourceHangingIntegration(t *testing.T) {
	e := newSREnv(t)
	_ = coreServer(e)
	release := make(chan struct{})
	var mu sync.Mutex
	setups := 0
	gf := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-WEBAUTH-USER") == grafanaSetupUser {
			mu.Lock()
			setups++
			mu.Unlock()
			select {
			case <-release:
			case <-r.Context().Done():
			}
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(gf.Close)
	var once sync.Once
	free := func() { once.Do(func() { close(release) }) }
	t.Cleanup(free)
	t.Setenv("PDH_GRAFANA_INTERNAL_URL", gf.URL)
	t.Setenv("PDH_GRAFANA_DB_PASSWORD", "x-hang")
	grafanaLoadReset()
	t.Cleanup(grafanaLoadReset)
	who := e.user("glhang", coreRole(e, "glh", "statistics.view", "statistics.edit", "system.load_view"), false)
	e.warm()

	start := time.Now()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req := httptest.NewRequest("GET", "/grafana/d/pdh-betrieb/x", nil).WithContext(coreReq(e, who).Context())
			w := httptest.NewRecorder()
			e.h.GrafanaProxy(w, req)
			if w.Code != http.StatusOK {
				t.Errorf("HTTP %d", w.Code)
			}
		}()
	}
	wg.Wait()
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("andere Dashboards warten %v auf die Einrichtung", d)
	}
	mu.Lock()
	n := setups
	mu.Unlock()
	if n > 2 { // je eine für die Serverauslastung und die Platzhalter der Fachbereiche
		t.Errorf("%d Einrichtungen gleichzeitig", n)
	}
	free()
}

// Plätze für große Inhalte: Betrachter belegen keine, die Weiterleitung auch nicht; sind alle belegt, sagt das die Meldung.
func TestGrafanaBigSlotsIntegration(t *testing.T) {
	e := newSREnv(t)
	_ = coreServer(e)
	hold := make(chan struct{})
	arrived := make(chan struct{}, 20)
	gf := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		if strings.HasSuffix(r.URL.Path, "/api/folders") {
			arrived <- struct{}{}
			<-hold
		}
		_, _ = w.Write([]byte(`{"dashboard":{"panels":[],"pdhRechte":{"person":false,"load":false}}}`))
	}))
	t.Cleanup(gf.Close)
	var once sync.Once
	free := func() { once.Do(func() { close(hold) }) }
	t.Cleanup(free)
	t.Setenv("PDH_GRAFANA_INTERNAL_URL", gf.URL)
	old := grafanaCheckTime
	grafanaCheckTime = time.Second
	t.Cleanup(func() { grafanaCheckTime = old })
	editor := e.user("gbedit", coreRole(e, "gb1", "statistics.view", "statistics.edit"), false)
	viewer := e.user("gbview", coreRole(e, "gb2", "statistics.view"), false)
	e.warm()
	do := func(who, method, path string, body io.Reader) (int, string) {
		req := httptest.NewRequest(method, path, body).WithContext(coreReq(e, who).Context())
		w := httptest.NewRecorder()
		e.h.GrafanaProxy(w, req)
		return w.Code, w.Body.String()
	}
	big := `{"title":"` + strings.Repeat("x", 2<<20) + `"}`
	save := func(when string) {
		t.Helper()
		if code, out := do(editor, "POST", "/grafana/api/dashboards/db", strings.NewReader(big)); code != http.StatusOK {
			t.Errorf("%s: HTTP %d %s", when, code, out)
		}
	}
	var wg sync.WaitGroup
	// Betrachter mit langsamem Inhalt ohne Längenangabe
	pipes := []*io.PipeWriter{}
	for range cap(grafanaBigSlots) {
		pr, pw := io.Pipe()
		pipes = append(pipes, pw)
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = do(viewer, "POST", "/grafana/api/frontend-metrics", pr)
		}()
		_, _ = pw.Write([]byte("{")) // die Anfrage liest gerade
	}
	save("Betrachter senden langsam")
	for _, p := range pipes {
		_ = p.Close()
	}
	wg.Wait()
	// Grafana nimmt große Inhalte an, antwortet aber nicht
	for range cap(grafanaBigSlots) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = do(editor, "POST", "/grafana/api/folders", strings.NewReader(big))
		}()
	}
	for range cap(grafanaBigSlots) {
		<-arrived
	}
	save("Weiterleitungen hängen")
	free()
	wg.Wait()
	// alle Plätze belegt
	for range cap(grafanaBigSlots) {
		grafanaBigSlots <- struct{}{}
	}
	resp := &http.Response{StatusCode: 200, ContentLength: -1, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("{}")),
		Request: httptest.NewRequest("GET", "/grafana/api/snapshots/x", nil)}
	err := grafanaCheckAnswer(resp, func(_ context.Context, b []byte) ([]byte, string) { return b, "" })
	for range cap(grafanaBigSlots) {
		<-grafanaBigSlots
	}
	out, _ := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != http.StatusServiceUnavailable || strings.Contains(string(out), "berechtigung") {
		t.Errorf("alle Plätze belegt: %v HTTP %d %s", err, resp.StatusCode, out)
	}
}
