package web

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Paket G1: Die mitgelieferten Dashboards lesen nur geprüfte Sichten; personenbezogene sind getrennt und gesperrt.

var (
	statFromRe    = regexp.MustCompile(`(?i)\b(?:from|join)\s+([a-z_][a-z0-9_]*(?:\.[a-z_][a-z0-9_]*)?)`)
	statViewDefRe = regexp.MustCompile(`(?i)CREATE OR REPLACE VIEW (stat|stat_person|stat_stock|stat_purchase|stat_gauge)\.([a-z_]+)`)
)

type statDash struct {
	File       string
	UID        string
	Title      string
	Tags       []string
	Person     bool
	Panels     []statPanel
	Variables  []statVar
	Raw        string
	DashFolder string
}

type statPanel struct {
	ID         int    `json:"id"`
	Type       string `json:"type"`
	Title      string `json:"title"`
	Datasource *struct {
		UID string `json:"uid"`
	} `json:"datasource"`
	Targets []struct {
		RawSQL string `json:"rawSql"`
	} `json:"targets"`
	Panels []statPanel `json:"panels"` // Zeile (row) mit eingeklappten Panels
}

// flatPanels: alle Panels ohne die Zeilen, auch die eingeklappten.
func flatPanels(in []statPanel) (out []statPanel) {
	for _, p := range in {
		if p.Type != "row" {
			out = append(out, p)
		}
		out = append(out, flatPanels(p.Panels)...)
	}
	return out
}

type statVar struct {
	Name       string `json:"name"`
	Query      string `json:"query"`
	Datasource *struct {
		UID string `json:"uid"`
	} `json:"datasource"`
}

func loadStatDashboards(t *testing.T) []statDash {
	t.Helper()
	var out []statDash
	for _, dir := range []string{"dashboards", "dashboards-personen"} {
		files, _ := filepath.Glob(filepath.Join("..", "..", "grafana", "provisioning", dir, "*.json"))
		for _, f := range files {
			raw, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			var d struct {
				UID        string   `json:"uid"`
				Title      string   `json:"title"`
				Tags       []string `json:"tags"`
				Editable   bool     `json:"editable"`
				Panels     []statPanel
				Templating struct {
					List []statVar `json:"list"`
				} `json:"templating"`
			}
			if err := json.Unmarshal(raw, &d); err != nil {
				t.Fatalf("%s: kein gültiges JSON: %v", f, err)
			}
			if d.Editable {
				t.Errorf("%s: mitgelieferte Dashboards sind nicht bearbeitbar", f)
			}
			if grafanaLoadDashboards[d.UID] { // eigene Datenquelle und Sichten: grafana_load_test.go
				continue
			}
			out = append(out, statDash{File: f, UID: d.UID, Title: d.Title, Tags: d.Tags, Person: dir == "dashboards-personen",
				Panels: flatPanels(d.Panels), Variables: d.Templating.List, Raw: string(raw), DashFolder: dir})
		}
	}
	if len(out) < 4 {
		t.Fatalf("nur %d Dashboards gefunden", len(out))
	}
	return out
}

func statViewsOfMigration(t *testing.T) map[string]bool {
	t.Helper()
	out := map[string]bool{}
	for _, f := range []string{"453_statistics_views.up.sql", "457_statistics_time_daily.up.sql", "461_production_calendar.up.sql", "468_planned_stop.up.sql", "469_statistics_planned_records.up.sql", "567_statistics_energy_consumption.up.sql", "800_statistics_maintenance_stock.up.sql"} {
		b, err := os.ReadFile(filepath.Join("..", "..", "migrations", f))
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range statViewDefRe.FindAllStringSubmatch(string(b), -1) {
			out[strings.ToLower(m[1]+"."+m[2])] = true
		}
	}
	return out
}

func TestGrafanaStatDashboards(t *testing.T) {
	views := statViewsOfMigration(t)
	if len(views) < 8 {
		t.Fatalf("nur %d Sichten in Migration 453", len(views))
	}
	uids := map[string]bool{}
	for _, d := range loadStatDashboards(t) {
		name := filepath.Base(d.File)
		if d.UID == "" || !grafanaUIDRe.MatchString(d.UID) || !strings.HasPrefix(d.UID, "pdh-") {
			t.Errorf("%s: Kennung %q", name, d.UID)
		}
		if uids[d.UID] {
			t.Errorf("%s: Kennung %s doppelt", name, d.UID)
		}
		uids[d.UID] = true
		if d.UID+".json" != name {
			t.Errorf("%s: Dateiname muss der Kennung folgen (%s.json)", name, d.UID)
		}
		if d.Title == "" || len(d.Raw) > 64<<10 {
			t.Errorf("%s: Titel fehlt oder Datei zu groß", name)
		}
		// Ordner und Kennzeichen: personenbezogen nur im eigenen Ordner und in der Liste des Durchreichers (und umgekehrt)
		if d.Person != grafanaPersonDashboards[d.UID] {
			t.Errorf("%s: personenbezogen (Ordner dashboards-personen) und grafanaPersonDashboards stimmen nicht überein", name)
		}
		wantDS, otherSchema := grafanaStatDS, "stat_person."
		wantSchema := "stat."
		if d.Person {
			wantDS, otherSchema, wantSchema = grafanaPersonDS, "stat.", "stat_person."
		}
		hasTag := false
		for _, tg := range d.Tags {
			if tg == "pdh" {
				hasTag = true
			}
		}
		if !hasTag {
			t.Errorf("%s: Schlagwort „pdh“ fehlt", name)
		}
		ids := map[int]bool{}
		// Fachbereiche: eigene Platzhalter-Quelle, und dazu genau das Schema des Bereichs
		schemaOf := map[string]string{wantDS: wantSchema}
		if !d.Person {
			for _, def := range grafanaAreas {
				schemaOf[def.ds] = def.area.Schema() + "."
			}
		}
		check := func(where, sql, wantSchema string) {
			if strings.TrimSpace(sql) == "" {
				t.Errorf("%s %s: leere Abfrage", name, where)
				return
			}
			low := strings.ToLower(sql)
			if strings.Contains(low, "public.") || strings.Contains(low, "pg_") || strings.Contains(low, "information_schema") ||
				strings.Contains(low, "current_setting") || strings.Contains(low, ";") {
				t.Errorf("%s %s: unerlaubter Bestandteil in %q", name, where, sql)
			}
			seen := 0
			for _, m := range statFromRe.FindAllStringSubmatch(sql, -1) {
				ref := strings.ToLower(m[1])
				if !strings.Contains(ref, ".") { // Unterabfrage-Name oder WITH-Name
					continue
				}
				seen++
				if !views[ref] {
					t.Errorf("%s %s: %s ist keine geprüfte Sicht (Migration 453)", name, where, ref)
				}
				if !strings.HasPrefix(ref, wantSchema) || strings.HasPrefix(ref, otherSchema) {
					t.Errorf("%s %s: %s gehört nicht zu diesem Dashboard (erwartet %s*)", name, where, ref, wantSchema)
				}
			}
			if seen == 0 && !strings.Contains(low, "select") {
				t.Errorf("%s %s: keine Sicht gefunden", name, where)
			}
		}
		for _, v := range d.Variables {
			if v.Datasource == nil || v.Datasource.UID != wantDS {
				t.Errorf("%s: Variable %s mit falscher Datenquelle", name, v.Name)
			}
			check("Variable "+v.Name, v.Query, wantSchema)
		}
		for _, p := range d.Panels {
			if p.ID <= 0 || ids[p.ID] {
				t.Errorf("%s: Panel-Nummer %d fehlt oder doppelt", name, p.ID)
			}
			ids[p.ID] = true
			if p.Title == "" {
				t.Errorf("%s: Panel %d ohne Titel", name, p.ID)
			}
			if p.Type == "text" {
				continue
			}
			if p.Datasource == nil || schemaOf[p.Datasource.UID] == "" {
				t.Errorf("%s: Panel %d (%s) mit falscher Datenquelle", name, p.ID, p.Title)
				continue
			}
			if len(p.Targets) == 0 {
				t.Errorf("%s: Panel %d ohne Abfrage", name, p.ID)
			}
			for i, tg := range p.Targets {
				check("Panel "+itoa(p.ID)+"/"+itoa(i), tg.RawSQL, schemaOf[p.Datasource.UID])
			}
		}
		// Datenquelle nur über die Kennung, nie als Variable oder Name (Betrachter könnten sie sonst umstellen)
		if strings.Contains(d.Raw, "${DS_") || strings.Contains(d.Raw, "\"datasource\": \"") {
			t.Errorf("%s: Datenquelle nur als Objekt mit uid", name)
		}
		if !d.Person && strings.Contains(strings.ToLower(d.Raw), "stat_person") {
			t.Errorf("%s: ein Dashboard für alle darf keine personenbezogene Sicht nennen", name)
		}
	}
	for uid := range grafanaPersonDashboards {
		if !uids[uid] {
			t.Errorf("grafanaPersonDashboards nennt %s, das es nicht gibt", uid)
		}
	}
}

// Störungen, Tickets und Aufgaben mit dem Kennzeichen „geplant in produktionsfreier Zeit“ zählen wie im PDH nicht mit,
// sondern getrennt: Die Dashboards lesen diese Arten nur über die Sichten mit der Spalte planned und werten sie aus.
func TestGrafanaStatPlannedRecords(t *testing.T) {
	old := regexp.MustCompile(`\bstat\.(faults|tickets|tasks)(_production)?\b`)
	flagged := regexp.MustCompile(`\bstat\.(faults|tickets|tasks)_planned\b`)
	n := 0
	for _, d := range loadStatDashboards(t) {
		for _, p := range d.Panels {
			for _, tg := range p.Targets {
				if old.MatchString(tg.RawSQL) {
					t.Errorf("%s Panel %d (%s): Sicht ohne Kennzeichen „geplant“: %s", filepath.Base(d.File), p.ID, p.Title, tg.RawSQL)
				}
				if !flagged.MatchString(tg.RawSQL) {
					continue
				}
				n++
				if !regexp.MustCompile(`\bNOT planned\b|WHERE planned\b`).MatchString(tg.RawSQL) {
					t.Errorf("%s Panel %d (%s): planned wird nicht ausgewertet: %s", filepath.Base(d.File), p.ID, p.Title, tg.RawSQL)
				}
			}
		}
	}
	if n < 20 {
		t.Errorf("nur %d Abfragen auf die Sichten mit Kennzeichen", n)
	}
}

// Die personenbezogenen Sichten stehen nur im Schema stat_person; in den Sichten für alle kommen keine Personen vor.
func TestGrafanaStatViewsNoPersons(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "migrations", "453_statistics_views.up.sql"))
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	i := strings.Index(src, "CREATE OR REPLACE VIEW stat_person.")
	if i < 0 {
		t.Fatal("keine personenbezogene Sicht")
	}
	forAll := src[:i]
	for _, bad := range []string{"user_id", "first_name", "last_name", "username", "created_by", "assigned_to", "description", "title"} {
		// nur im Auswahlteil der Sichten, nicht im Kommentar oder in Spalten fremder Tabellen
		re := regexp.MustCompile(`(?m)^[^-\n]*\b` + bad + `\b`)
		if loc := re.FindStringIndex(forAll); loc != nil {
			line := forAll[strings.LastIndex(forAll[:loc[1]], "\n")+1 : loc[1]]
			if !strings.Contains(line, "te.user_id") { // time_entries.user_id nur im WHERE/GROUP der Wochensumme
				t.Errorf("Sichten für alle nennen %q: %s", bad, strings.TrimSpace(line))
			}
		}
	}
}

func TestGrafanaGuard(t *testing.T) {
	view := grafanaAccess{View: true}
	edit := grafanaAccess{View: true, Edit: true}
	persons := grafanaAccess{View: true, Persons: true}
	wallA := grafanaAccess{Wall: true}
	wall := map[string]bool{"pdh-betrieb": true}
	person := `{"queries":[{"refId":"A","datasource":{"type":"grafana-postgresql-datasource","uid":"pdh-stat-person"},"rawSql":"x"}]}`
	stat := `{"queries":[{"refId":"A","datasource":{"uid":"pdh-stat"}}]}`
	mixed := `{"queries":[{"refId":"A","datasource":{"uid":"pdh-stat"}},{"refId":"B","datasource":{"uid":"PDH-STAT-PERSON"}}]}`
	byName := `{"queries":[{"refId":"A","datasource":"PDH Personen"}]}`
	byID := `{"queries":[{"refId":"A","datasourceId":3}]}`
	old := `{"queries":[{"refId":"A","datasource":{"uid":"pdh-postgres"}}]}`
	for _, c := range []struct {
		name, method, path, body string
		a                        grafanaAccess
		want                     bool
	}{
		{"Statistik sieht Dashboard", "GET", "/grafana/d/pdh-vorgaenge/x", "", view, true},
		{"Statistik sieht Person nicht", "GET", "/grafana/d/pdh-personen-zeit/x", "", view, false},
		{"Person: Kennung groß", "GET", "/grafana/d/PDH-PERSONEN-ZEIT/x", "", view, false},
		{"Person: solo", "GET", "/grafana/d-solo/pdh-personen-zeit/x", "", view, false},
		{"Person: API", "GET", "/grafana/api/dashboards/uid/pdh-personen-zeit", "", view, false},
		{"Person: API Unterpfad", "GET", "/grafana/api/dashboards/uid/pdh-personen-zeit/versions", "", view, false},
		{"Person: über Pfad mit ..", "GET", "/grafana/d/pdh-vorgaenge/../pdh-personen-zeit", "", view, false},
		{"Person: über Namen", "GET", "/grafana/api/dashboards/db/zeit-je-person", "", view, false},
		{"Person: alte Adresse", "GET", "/grafana/dashboard/db/zeit-je-person", "", view, false},
		{"Person mit Recht", "GET", "/grafana/d/pdh-personen-zeit/x", "", persons, true},
		{"Abfrage Statistik", "POST", "/grafana/api/ds/query", stat, view, true},
		{"PDH ohne Bearbeiten", "POST", "/grafana/api/ds/query", old, view, false},
		{"PDH mit Bearbeiten", "POST", "/grafana/api/ds/query", old, edit, true},
		{"PDH über Namen", "POST", "/grafana/api/ds/query", `{"queries":[{"refId":"A","datasource":"PDH"}]}`, view, false},
		{"Abfrage ohne Datenquelle", "POST", "/grafana/api/ds/query", `{"queries":[{"refId":"A","rawSql":"x"}]}`, view, false},
		{"keine Abfragen", "POST", "/grafana/api/ds/query", `{"queries":[]}`, view, false},
		{"zweite Schreibweise", "POST", "/grafana/api/ds/query", `{"queries":[{"refId":"A","datasource":{"uid":"pdh-stat"},"DataSource":{"uid":"pdh-postgres"}}]}`, view, false},
		{"Rechenausdruck", "POST", "/grafana/api/ds/query", `{"queries":[{"refId":"A","datasource":{"uid":"pdh-stat"}},{"refId":"B","datasource":{"type":"__expr__","uid":"__expr__"}}]}`, view, true},
		{"Alarm-Prüfweg", "POST", "/grafana/api/v1/eval", "", view, false},
		{"neue Abfrage-API", "POST", "/grafana/apis/query.grafana.app/v0alpha1/namespaces/default/query", "", view, false},
		{"Datenquelle PDH: Ressourcen", "GET", "/grafana/api/datasources/uid/pdh-postgres/resources/x", "", view, false},
		{"Datenquelle PDH: Durchgriff", "GET", "/grafana/api/datasources/proxy/uid/pdh-postgres/x", "", view, false},
		{"Statistik-Datenquelle prüfen", "GET", "/grafana/api/datasources/uid/pdh-stat/health", "", view, false},
		{"Messwerte der Oberfläche", "POST", "/grafana/api/frontend-metrics", "", view, true},
		{"eigene Einstellungen", "PUT", "/grafana/api/user/preferences", "", view, true},
		{"Dashboard speichern", "POST", "/grafana/api/dashboards/db", "", view, false},
		{"Bearbeiten: speichern", "POST", "/grafana/api/dashboards/db", "", edit, true},
		{"Abfrage Person", "POST", "/grafana/api/ds/query", person, view, false},
		{"Abfrage gemischt, Kennung groß", "POST", "/grafana/api/ds/query", mixed, view, false},
		{"Abfrage über Namen", "POST", "/grafana/api/ds/query", byName, view, false},
		{"Abfrage über Nummer", "POST", "/grafana/api/ds/query", byID, view, false},
		{"Abfrage kaputt", "POST", "/grafana/api/ds/query", "{", view, false},
		{"Abfrage Person mit Recht", "POST", "/grafana/api/ds/query", person, persons, true},
		{"Datenquelle über Kennung", "GET", "/grafana/api/datasources/uid/pdh-stat-person", "", view, false},
		{"Datenquelle Nummer", "GET", "/grafana/api/datasources/3", "", view, false},
		{"Datenquelle Proxy", "GET", "/grafana/api/datasources/proxy/uid/pdh-stat-person/x", "", view, false},
		{"Datenquelle Statistik lesen", "GET", "/grafana/api/datasources/uid/pdh-stat", "", view, true},
		{"Suche", "GET", "/grafana/api/search", "", view, true},
		{"Wand: freigegeben", "GET", "/grafana/d/pdh-betrieb/x?kiosk", "", wallA, true},
		{"Wand: nicht freigegeben", "GET", "/grafana/d/pdh-vorgaenge/x", "", wallA, false},
		{"Wand: Person nie", "GET", "/grafana/d/pdh-personen-zeit/x", "", wallA, false},
		{"Wand: API Dashboard freigegeben", "GET", "/grafana/api/dashboards/uid/pdh-betrieb", "", wallA, true},
		{"Wand: API Dashboard fremd", "GET", "/grafana/api/dashboards/uid/pdh-vorgaenge", "", wallA, false},
		{"Wand: Suche verboten", "GET", "/grafana/api/search", "", wallA, false},
		{"Wand: Datenquellen verboten", "GET", "/grafana/api/datasources", "", wallA, false},
		{"Wand: Abfrage Statistik", "POST", "/grafana/api/ds/query", stat, wallA, true},
		{"Wand: Abfrage alte Datenquelle", "POST", "/grafana/api/ds/query", old, wallA, false},
		{"Wand: Abfrage Person", "POST", "/grafana/api/ds/query", person, wallA, false},
		{"Wand: Abfrage ohne Datenquelle", "POST", "/grafana/api/ds/query", `{"queries":[{"refId":"A"}]}`, wallA, false},
		{"Wand: Dashboard schreiben", "POST", "/grafana/api/dashboards/db", "{}", wallA, false},
		{"Wand: Oberfläche", "GET", "/grafana/public/build/app.js", "", wallA, true},
		{"Wand: Admin-Bereich", "GET", "/grafana/admin/users", "", wallA, false},
	} {
		got, why := grafanaGuard(c.method, c.path, []byte(c.body), c.a, wall)
		if got != c.want {
			t.Errorf("%s: %v (%s), erwartet %v", c.name, got, why, c.want)
		}
	}
}

// Ein Wandbildschirm zeigt nie ein personenbezogenes Dashboard, auch wenn es freigegeben wurde.
func TestGrafanaWallNeverPersons(t *testing.T) {
	wall := map[string]bool{"pdh-personen-zeit": true}
	if ok, _ := grafanaGuard("GET", "/grafana/d/pdh-personen-zeit/x", nil, grafanaAccess{Wall: true}, wall); ok {
		t.Error("personenbezogenes Dashboard am Wandbildschirm")
	}
}

func TestGrafanaIsDsQuery(t *testing.T) {
	r, _ := http.NewRequest("POST", "/grafana/api/ds/query", nil)
	if !grafanaIsDsQuery(r) {
		t.Error("ds/query nicht erkannt")
	}
	r, _ = http.NewRequest("GET", "/grafana/api/ds/query", nil)
	if grafanaIsDsQuery(r) {
		t.Error("GET ist keine Abfrage")
	}
	r, _ = http.NewRequest("POST", "/grafana/api//ds/../ds/query", nil)
	if !grafanaIsDsQuery(r) {
		t.Error("Pfad nicht bereinigt")
	}
}

func TestGrafanaUIDFromURL(t *testing.T) {
	for in, want := range map[string]string{
		"/grafana/d/pdh-betrieb/x?kiosk": "pdh-betrieb", "/grafana/d-solo/pdh-betrieb/x?panelId=2": "pdh-betrieb",
		"https://g.firma.de/d/abc/x": "abc", "/grafana/api/health": "", "": "",
	} {
		if got := grafanaUIDFromURL(in); got != want {
			t.Errorf("%q: %q, erwartet %q", in, got, want)
		}
	}
}

// Vorlagen mit Personenbezug erscheinen nur mit dem Recht.
func TestWidgetTemplatesPersonsHidden(t *testing.T) {
	defs := func(t string) (WidgetDef, bool) { return widgetDef(t) }
	without := func(p string) bool { return p != permStatPersons }
	with := func(string) bool { return true }
	has := func(can func(string) bool) bool {
		for _, v := range widgetTemplatesFor("de", defs, can, true) {
			if v.Persons {
				return true
			}
		}
		return false
	}
	if has(without) {
		t.Error("personenbezogene Vorlage ohne das Recht sichtbar")
	}
	if !has(with) {
		t.Error("personenbezogene Vorlage mit Recht fehlt")
	}
}

// Rechte und Zeilen der Statistik-Seite: mitgelieferte Dashboards lassen sich nicht löschen (Quelle in Migration 453).
func TestStatMigrationSeedsDashboards(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "migrations", "453_statistics_views.up.sql"))
	if err != nil {
		t.Fatal(err)
	}
	for uid := range grafanaPersonDashboards {
		if !strings.Contains(string(b), "'"+uid+"', true") {
			t.Errorf("Migration kennzeichnet %s nicht als personenbezogen", uid)
		}
	}
	for _, uid := range []string{grafanaVorgaengeUID, grafanaAnlagenUID, grafanaBetriebUID, grafanaPersonenUID} {
		if !strings.Contains(string(b), "'"+uid+"'") {
			t.Errorf("Migration legt %s nicht an", uid)
		}
	}
	b, err = os.ReadFile(filepath.Join("..", "..", "migrations", "800_statistics_maintenance_stock.up.sql"))
	if err != nil {
		t.Fatal(err)
	}
	for _, uid := range []string{grafanaStoerungenUID, grafanaWartungUID, grafanaMaterialUID} {
		if !strings.Contains(string(b), "'"+uid+"'") {
			t.Errorf("Migration 800 legt %s nicht an", uid)
		}
	}
}

// Jedes mitgelieferte Dashboard gibt es ganz als Vorlage, und eine Vorlage nennt nur vorhandene Panels.
func TestGrafanaTemplatesMatchDashboards(t *testing.T) {
	panels, whole := map[string]map[string]bool{}, map[string]bool{}
	for _, d := range loadStatDashboards(t) {
		panels[d.UID] = map[string]bool{}
		for _, p := range d.Panels {
			panels[d.UID][itoa(p.ID)] = true
		}
	}
	for _, v := range widgetTemplates {
		ids, ok := panels[v.Config["dash"]]
		if v.Type != "grafana" || !ok {
			continue
		}
		if p := v.Config["panel"]; p == "" || p == "0" {
			whole[v.Config["dash"]] = true
		} else if !ids[p] {
			t.Errorf("Vorlage %s: Panel %s gibt es in %s nicht", v.Key, p, v.Config["dash"])
		}
	}
	for uid := range panels {
		if !whole[uid] {
			t.Errorf("%s: Vorlage für das ganze Dashboard fehlt", uid)
		}
	}
}

// Datenquellen-Verweise der mitgelieferten Dashboards: Der Typ muss das Postgres-Modul von Grafana sein (nicht die Kennung
// der Datenquelle), sonst kann Grafana die Datenquelle nicht zuordnen und alle Felder bleiben leer.
func TestGrafanaStatDatasourceType(t *testing.T) {
	re := regexp.MustCompile(`"datasource":\s*\{[^{}]*"type":\s*"([^"]*)"[^{}]*"uid":\s*"(pdh[^"]*)"`)
	n := 0
	for _, d := range loadStatDashboards(t) {
		for _, m := range re.FindAllStringSubmatch(string(d.Raw), -1) {
			n++
			if m[1] != "grafana-postgresql-datasource" {
				t.Errorf("%s: Datenquelle %s hat Typ %q (erwartet grafana-postgresql-datasource)", filepath.Base(d.File), m[2], m[1])
			}
		}
	}
	if n < 10 {
		t.Errorf("nur %d Datenquellen-Verweise gefunden", n)
	}
}