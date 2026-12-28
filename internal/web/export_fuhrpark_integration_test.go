//go:build integration

// Export „Fuhrpark“ (0.82.470): Abteilungsgrenze beim Einrichten, Bedienen und Herunterladen, Kennungen, Widget.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run FleetExport ./internal/web/
package web

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"pdh/internal/core/scheduler"
	"pdh/internal/modules/energie"
)

type fleetEnv struct{ *ecEnv }

func newFleetEnv(t *testing.T) *fleetEnv {
	e := &fleetEnv{newECEnv(t)}
	e.h.jwtSecret = "t"
	if e.h.exportCron == nil {
		e.h.exportCron = scheduler.NewCronManager()
	}
	e.t.Cleanup(e.tidy)
	return e
}

// tidy räumt die Verbindungen dieses Tests auf, samt Dateien und Protokoll (Fremdschlüssel).
func (e *fleetEnv) tidy() {
	_, _ = e.pool.Exec(context.Background(), `DELETE FROM import_export_connections WHERE direction = 'export' AND name LIKE '%' || $1`, e.sfx)
}

// fleetPerson: Rechte für den Export; dept "" = überall.
func (e *fleetEnv) fleetPerson(name, dept string) string {
	at := ""
	if dept != "" {
		at = "@" + dept
	}
	uid := e.newFrameUser(name, "export.read"+at, "export.write"+at, "equipment.view"+at, "infrastructure.view"+at, ecArea, "bereich.daten")
	e.t.Cleanup(e.tidy) // vor der Person: sonst hängt sie noch an ihren Verbindungen
	return uid
}

// conn: Verbindung mit eindeutigem Namen.
func (e *fleetEnv) conn(name, dept string, enabled bool) string {
	e.t.Helper()
	return e.id(`INSERT INTO import_export_connections (direction, kind, name, enabled, config)
		VALUES ('export', 'fuhrpark', $1, $2, jsonb_build_object('filter_department_id', $3::text, 'has_header', 'false')) RETURNING id::text`, name+e.sfx, enabled, dept)
}

func (e *fleetEnv) reading(infra, field string, v float64, at time.Time) string {
	e.t.Helper()
	return e.id(`INSERT INTO asset_readings (infrastructure_id, field_id, value, value_num, measured_at)
		VALUES ($1::uuid, $2::uuid, $3::float8::text, $3::float8, $4) RETURNING id::text`, infra, field, v, at)
}

func (e *fleetEnv) post(uid, path, pattern string, fn http.HandlerFunc, form url.Values) *httptest.ResponseRecorder {
	e.t.Helper()
	if form == nil {
		form = url.Values{}
	}
	return e.serve(pattern, fn, e.req("POST", path, uid, form))
}

func fleetForm(name, dept string) url.Values {
	return url.Values{"kind": {fleetKind}, "name": {name}, "f_fuhrpark_filter_department_id": {dept}, "f_fuhrpark_target": {"pickup"}, "f_fuhrpark_decimal_comma": {"on"}}
}

// lines: Inhalt der jüngsten Datei einer Verbindung.
func (e *fleetEnv) lines(id string) (s string) {
	e.t.Helper()
	e.must(e.pool.QueryRow(e.ctx, `SELECT COALESCE((SELECT convert_from(content, 'UTF8') FROM energy_export_files
		WHERE connection_id = $1::uuid ORDER BY day DESC LIMIT 1), '')`, id).Scan(&s))
	return s
}

func TestFleetExportSetupDeptLimit(t *testing.T) {
	e := newFleetEnv(t)
	all, onlyA := e.fleetPerson("fxall", ""), e.fleetPerson("fxa", e.dA)
	mixed := e.newFrameUser("fxmix", "export.read", "export.write", "equipment.view@"+e.dA, "infrastructure.view", ecArea)
	e.warm()

	create := func(uid, name, dept string) bool {
		t.Helper()
		w := e.post(uid, "/export/connections", "/export/connections", e.h.ExportConnectionCreateWeb, fleetForm(name+e.sfx, dept))
		if w.Code != http.StatusSeeOther {
			t.Fatalf("%s: %d %s", name, w.Code, w.Body)
		}
		return e.count(`SELECT count(*) FROM import_export_connections WHERE name = $1`, name+e.sfx) == 1
	}
	for _, c := range []struct {
		name, uid, dept string
		ok              bool
	}{
		{"alle für alle", all, "", true}, {"alle für A", all, e.dA, true},
		{"A für alle", onlyA, "", false}, {"A für A", onlyA, e.dA, true}, {"A für B", onlyA, e.dB, false},
		{"gemischt für alle", mixed, "", false}, {"gemischt für A", mixed, e.dA, true},
	} {
		if got := create(c.uid, c.name, c.dept); got != c.ok {
			t.Errorf("%s: angelegt %v", c.name, got)
		}
	}

	wide, own := e.conn("FX-Alle ", "", true), e.conn("FX-A ", e.dA, true)
	dept := func(id string) (s string) {
		e.must(e.pool.QueryRow(e.ctx, `SELECT config->>'filter_department_id' FROM import_export_connections WHERE id = $1::uuid`, id).Scan(&s))
		return s
	}
	edit := func(id, d string) {
		t.Helper()
		e.post(onlyA, "/export/connections/"+id+"/edit-web", "/export/connections/{id}/edit-web", e.h.ExportConnectionEditWeb, fleetForm("FX-Neu "+e.sfx, d))
	}
	if edit(wide, e.dA); dept(wide) != "" {
		t.Error("fremder Export auf eigene Abteilung umgestellt")
	}
	if edit(own, ""); dept(own) != e.dA {
		t.Error("eigener Export auf alle ausgeweitet")
	}
	if edit(own, e.dB); dept(own) != e.dA {
		t.Error("eigener Export auf fremde Abteilung umgestellt")
	}

	// Seite und Aktionen an einem Export, der über die eigene Abteilung hinausgeht
	page := func(uid, id string) int {
		return e.serve("/export/connections/{id}/efficio", e.h.EfficioPage, e.req("GET", "/export/connections/"+id+"/efficio", uid, nil)).Code
	}
	e.inRepoRoot()
	if c := page(onlyA, wide); c != http.StatusFound {
		t.Errorf("Seite fremd: %d", c)
	}
	if c := page(onlyA, own); c != http.StatusOK {
		t.Errorf("Seite eigen: %d", c)
	}
	if c := page(all, wide); c != http.StatusOK {
		t.Errorf("Seite alle: %d", c)
	}
	for tail, fn := range map[string]http.HandlerFunc{
		"efficio/run-web": e.h.EfficioRunWeb, "efficio/test-web": e.h.EfficioTestWeb, "efficio/key-web": e.h.EfficioKeyWeb, "efficio/keys-web": e.h.FleetKeysWeb,
		"run-web": e.h.ExportRunWeb, "toggle-web": e.h.ExportConnectionToggleWeb, "delete-web": e.h.ExportConnectionDeleteWeb,
	} {
		if w := e.post(onlyA, "/export/connections/"+wide+"/"+tail, "/export/connections/{id}/"+tail, fn, nil); w.Code != http.StatusForbidden {
			t.Errorf("%s: %d", tail, w.Code)
		}
	}
	// Verbindungsseite, Prüfen und Copilot: dieselbe Grenze
	for _, c := range []struct {
		uid, id      string
		page, checks int
	}{{onlyA, wide, http.StatusFound, http.StatusForbidden}, {onlyA, own, http.StatusOK, http.StatusSeeOther}, {all, wide, http.StatusOK, http.StatusSeeOther}} {
		if w := e.serve("/export/connections/{id}", e.h.ExportConnectionPage, e.req("GET", "/export/connections/"+c.id, c.uid, nil)); w.Code != c.page {
			t.Errorf("Verbindungsseite: %d, erwartet %d", w.Code, c.page)
		}
		if w := e.post(c.uid, "/export/connections/"+c.id+"/checks", "/export/connections/{id}/checks", e.h.ExportConnectionChecksWeb, nil); w.Code != c.checks {
			t.Errorf("Prüfen: %d, erwartet %d", w.Code, c.checks)
		}
		if _, err := e.h.buildCopilotConn(e.ctx, e.req("GET", "/", c.uid, nil), "export", c.id); (err == nil) != (c.page == http.StatusOK) {
			t.Errorf("Copilot: %v", err)
		}
	}
	if n := e.count(`SELECT count(*) FROM import_export_connections WHERE id = $1::uuid AND enabled`, wide); n != 1 {
		t.Error("fremder Export verändert")
	}

	// Formular: „alle“ nur mit Rechten überall, sonst nur die eigenen Abteilungen
	form := func(uid string) string {
		return e.serve("/export", e.h.ExportPage, e.req("GET", "/export", uid, nil)).Body.String()
	}
	if b := form(all); !strings.Contains(b, `<option value="">alle Abteilungen`) || !strings.Contains(b, `value="`+e.dB+`"`) {
		t.Error("Formular mit allen Rechten")
	}
	if b := form(onlyA); strings.Contains(b, `<option value="">alle Abteilungen`) || strings.Contains(b, `value="`+e.dB+`"`) || !strings.Contains(b, `value="`+e.dA+`"`) {
		t.Error("Formular mit einer Abteilung")
	}
}

func TestFleetExportFileAndKeys(t *testing.T) {
	e := newFleetEnv(t)
	onlyA, onlyB := e.fleetPerson("fka", e.dA), e.fleetPerson("fkb", e.dB)
	free, freeName := e.asset("FX-Frei ", "vehicle", "", "")
	bau, bauName := e.asset("FX-Bau ", "trailer", e.hall, "")
	press, pressName := e.asset("FX-Presse ", "pressure_device", e.hall, "")
	captureFields(e.atEnv, e.car, free, bau, press)
	e.warm()
	old := time.Now().AddDate(0, 0, -3)
	for i, id := range []string{e.car, e.other, free} {
		e.reading(id, e.km, float64(1000+i), old)
	}
	project := e.id(`INSERT INTO projects (name, created_by) VALUES ($1, $2::uuid) RETURNING id::text`, "FX-Projekt "+e.sfx, onlyA)
	e.exec(`UPDATE infrastructure SET construction_project_id = $1::uuid, construction_since = NOW() WHERE id = $2::uuid`, project, bau)
	t.Cleanup(func() {
		e.exec(`UPDATE infrastructure SET construction_project_id = NULL, construction_since = NULL WHERE id = $1::uuid`, bau)
	})

	own := e.conn("FX-Datei ", e.dA, true)
	ownB := e.conn("FX-Datei-B ", e.dB, true)
	if w := e.post(onlyB, "/export/connections/"+ownB+"/efficio/run-web", "/export/connections/{id}/efficio/run-web", e.h.EfficioRunWeb, nil); w.Code != http.StatusSeeOther {
		t.Fatalf("Gegenprobe: B darf seinen eigenen Export nicht bedienen: %d", w.Code)
	}
	base := "/export/connections/" + own + "/efficio"
	run := func() string {
		t.Helper()
		w := e.post(onlyA, base+"/run-web", "/export/connections/{id}/efficio/run-web", e.h.EfficioRunWeb, nil)
		if w.Code != http.StatusSeeOther || strings.Contains(w.Header().Get("Location"), "err=") {
			t.Fatalf("Lauf: %d %s", w.Code, w.Header().Get("Location"))
		}
		return e.lines(own)
	}
	got := run()
	key := e.id(`SELECT export_key FROM equipment_export_keys WHERE infrastructure_id = $1::uuid AND size = 'km'`, e.car)
	if !strings.Contains(got, ";"+key+";1000") || strings.Count(got, "\r\n") != 1 {
		t.Errorf("Datei nur mit dem Gerät der Abteilung: %q", got)
	}

	// Seite: Kennungen der eigenen Geräte, sonst keine
	e.inRepoRoot()
	body := e.serve("/export/connections/{id}/efficio", e.h.EfficioPage, e.req("GET", base, onlyA, nil)).Body.String()
	captureText(t, "Seite", body, []string{"Fuhrpark-CSV", e.carName, `value="` + key + `"`, "Kennungen speichern"}, []string{e.otherName, freeName, bauName, pressName})

	// Umbenennen lässt die Kennung, wie sie ist
	e.exec(`UPDATE infrastructure SET name = 'Umbenannt ' || name WHERE id = $1::uuid`, e.car)
	e.reading(e.car, e.km, 1500, old.Add(time.Hour))
	if got = run(); !strings.Contains(got, ";"+key+";1500") {
		t.Errorf("nach dem Umbenennen: %q", got)
	}

	keys := func(form url.Values) string {
		t.Helper()
		w := e.post(onlyA, base+"/keys-web", "/export/connections/{id}/efficio/keys-web", e.h.FleetKeysWeb, form)
		u, _ := url.Parse(w.Header().Get("Location"))
		if w.Code != http.StatusSeeOther || u.Fragment != "kennungen" {
			t.Fatalf("Kennungen: %d %s", w.Code, u)
		}
		return u.Query().Get("err")
	}
	want := "FX" + strings.TrimSpace(e.sfx) + "-KM"
	if msg := keys(url.Values{"key:" + e.car + "|km": {want}}); msg != "" {
		t.Errorf("Kennung ändern: %s", msg)
	}
	if n := e.count(`SELECT count(*) FROM equipment_export_keys WHERE export_key = $1 AND updated_by = $2::uuid`, want, onlyA); n != 1 {
		t.Error("Kennung nicht gespeichert")
	}
	if msg := keys(url.Values{"key:" + e.other + "|km": {"FREMD"}}); msg == "" {
		t.Error("Kennung eines Geräts außerhalb des Exports geändert")
	}

	// Herunterladen nur innerhalb der Grenze
	fid := e.id(`SELECT id::text FROM energy_export_files WHERE connection_id = $1::uuid LIMIT 1`, own)
	load := func(uid string) *httptest.ResponseRecorder {
		return e.serve("/export/connections/{id}/efficio/files/{fileId}", e.h.EfficioDownload, e.req("GET", base+"/files/"+fid, uid, nil))
	}
	if w := load(onlyA); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), key) {
		t.Errorf("Herunterladen: %d", w.Code)
	}
	if w := load(onlyB); w.Code != http.StatusForbidden {
		t.Errorf("Herunterladen fremd: %d", w.Code)
	}

	// ohne Abteilung: alle Fahrzeuge und Anhänger, keine Anlage im Bau, kein Druckgerät
	ms, err := e.h.fleetMeters(e.ctx, e.pool, nil)
	e.must(err)
	seen := map[string]bool{}
	for _, m := range ms {
		seen[m.InfraID] = true
	}
	if !seen[e.car] || !seen[e.other] || !seen[free] || seen[bau] || seen[press] {
		t.Errorf("alle Geräte: %v", seen)
	}

	// gelöschte Abteilung: der Export steht, statt alles zu liefern
	gone := e.conn("FX-Weg ", "99999999-9999-4999-8999-999999999999", true)
	cfgs, err := e.h.allFileExportConfigs(e.ctx)
	e.must(err)
	found := false
	for _, c := range cfgs {
		if c.ConnectionID == gone {
			t.Error("Export mit gelöschter Abteilung läuft")
		}
		found = found || c.ConnectionID == own && c.Daily != nil
	}
	if !found {
		t.Error("Fuhrpark-Export fehlt im Takt")
	}
	if eff, err := e.h.efficioConfigs(e.ctx); err != nil {
		t.Error(err)
	} else {
		for _, c := range eff {
			if c.Daily != nil {
				t.Error("Neurechnung der Messstellen bekommt Tagesdateien")
			}
		}
	}
}

// Andere Arten: Bestehende Exporte liefern unverändert nur Fahrzeuge und Anhänger; mit Auswahl kommen die Geräte der
// gewählten Arten dazu – innerhalb derselben Abteilungsgrenze.
func TestFleetExportTypes(t *testing.T) {
	e := newFleetEnv(t)
	onlyA := e.fleetPerson("fta", e.dA)
	press, pressName := e.asset("FT-Presse ", "pressure_device", e.hall, "")
	alien, alienName := e.asset("FT-Fremd ", "pressure_device", "", e.dB)
	captureFields(e.atEnv, e.car, press, alien)
	// Druckgeräte haben von selbst keinen Zähler: Feldsatz des Fahrzeugs von Hand zuweisen
	for _, id := range []string{press, alien} {
		e.exec(`INSERT INTO record_field_sets (module, record_id, field_set_id) SELECT 'infrastructure', $1::uuid, field_set_id FROM field_defs WHERE id = $2::uuid`, id, e.km)
		t.Cleanup(func() {
			_, _ = e.pool.Exec(context.Background(), `DELETE FROM record_field_sets WHERE module = 'infrastructure' AND record_id = $1::uuid`, id)
		})
	}
	e.warm()
	for _, id := range []string{e.car, press, alien} {
		e.reading(id, e.km, 1000, time.Now().AddDate(0, 0, -3))
	}
	id := e.conn("FT-Datei ", e.dA, true) // Einrichtung ohne das neue Feld
	base := "/export/connections/" + id
	run := func() string {
		t.Helper()
		if w := e.post(onlyA, base+"/efficio/run-web", "/export/connections/{id}/efficio/run-web", e.h.EfficioRunWeb, nil); strings.Contains(w.Header().Get("Location"), "err=") {
			t.Fatalf("Lauf: %s", w.Header().Get("Location"))
		}
		return e.lines(id)
	}
	types := func() (s string) {
		e.must(e.pool.QueryRow(e.ctx, `SELECT COALESCE(config->>'equipment_types', 'fehlt') FROM import_export_connections WHERE id = $1::uuid`, id).Scan(&s))
		return s
	}
	edit := func(v ...string) string {
		t.Helper()
		f := fleetForm("FT-Datei "+e.sfx, e.dA)
		if len(v) > 0 {
			f.Set("f_fuhrpark_equipment_types", v[0])
		}
		return e.post(onlyA, base+"/edit-web", "/export/connections/{id}/edit-web", e.h.ExportConnectionEditWeb, f).Header().Get("Location")
	}
	before := run()
	if strings.Count(before, "\r\n") != 1 {
		t.Fatalf("alte Einrichtung: %q", before)
	}
	if edit("vehicle,trailer"); types() != "" {
		t.Errorf("Vorgabe gespeichert als %q", types())
	}
	if got := run(); got != before {
		t.Errorf("Vorgabe ausdrücklich gewählt ändert die Datei: %q statt %q", got, before)
	}
	for _, bad := range []string{"-", "line"} {
		if edit(bad); types() != "" {
			t.Errorf("%q gespeichert", bad)
		}
	}
	files := e.count(`SELECT count(*) FROM energy_export_files WHERE connection_id = $1::uuid`, id)
	if edit("vehicle,pressure_device"); types() != "vehicle,pressure_device" {
		t.Fatalf("Auswahl: %q", types())
	}
	got := run()
	key := e.id(`SELECT export_key FROM equipment_export_keys WHERE infrastructure_id = $1::uuid AND size = 'km'`, press)
	if !strings.Contains(got, strings.TrimSpace(before)) || !strings.Contains(got, ";"+key+";1000") || strings.Count(got, "\r\n") != 2 {
		t.Errorf("mit Druckgeräten: %q", got)
	}
	if n := e.count(`SELECT count(*) FROM energy_export_files WHERE connection_id = $1::uuid`, id); n < files {
		t.Errorf("andere Auswahl hat Dateien entfernt: %d statt %d", n, files)
	}
	e.inRepoRoot()
	body := e.serve("/export/connections/{id}/efficio", e.h.EfficioPage, e.req("GET", base+"/efficio", onlyA, nil)).Body.String()
	captureText(t, "Seite", body, []string{pressName, "Fahrzeug, Druckgerät"}, []string{alienName})
	// eine Seite aus der Zeit vor der Auswahl schickt das Feld nicht mit
	if edit(); types() != "vehicle,pressure_device" {
		t.Errorf("ohne Feld gespeichert: %q", types())
	}
	// herausgenommen: Die vorhandenen Dateien behalten die Zeilen
	edit("vehicle")
	if again := run(); again != got {
		t.Errorf("Art herausgenommen: %q statt %q", again, got)
	}
}

func TestFleetExportWidget(t *testing.T) {
	e := newFleetEnv(t)
	all, onlyA := e.fleetPerson("fwall", ""), e.fleetPerson("fwa", e.dA)
	none := e.newFrameUser("fwn", "equipment.view", "infrastructure.view", ecArea)
	e.warm()
	wide, own := e.conn("FW-Alle ", "", true), e.conn("FW-A ", e.dA, true)
	off, gone := e.conn("FW-Aus ", "", false), e.conn("FW-Weg ", "99999999-9999-4999-8999-999999999999", true)
	e.exec(`INSERT INTO energy_export_runs (connection_id, started_at, result, message) VALUES ($1::uuid, now() - interval '14 minutes', 'error', 'x')`, own) // der nächste Lauf kommt nach 15
	items := func(list []listItem) map[string]string {
		out := map[string]string{}
		for _, it := range list {
			for name, id := range map[string]string{"alle": wide, "A": own, "aus": off, "weg": gone} {
				if strings.Contains(it.URL, id) {
					out[name] = it.Badge
				}
			}
		}
		return out
	}
	every, err := e.h.fileExportItems(e.req("GET", "/", all, nil)) // ungekürzt: in der Testdatenbank stehen noch andere Exporte
	e.must(err)
	if got := items(every); got["alle"] != "in Ordnung" || got["A"] != "Fehler" || got["aus"] != "aus" || got["weg"] != "Einstellungen prüfen" {
		t.Errorf("alle: %v", got)
	}
	if got := items(e.widget(onlyA, "list_file_exports").([]listItem)); len(got) != 1 || got["A"] != "Fehler" {
		t.Errorf("Abteilung A: %v", got)
	}
	if got := items(e.widget(none, "list_file_exports").([]listItem)); len(got) != 0 {
		t.Errorf("ohne Recht: %v", got)
	}
}

// Andere Abteilung: Die bisherigen Dateien enthalten fremde Geräte und sind weg, der Export beginnt neu.
func TestFleetExportDeptChange(t *testing.T) {
	e := newFleetEnv(t)
	all := e.fleetPerson("fdall", "")
	e.warm()
	old := time.Now().AddDate(0, 0, -3)
	e.reading(e.car, e.km, 1000, old)
	e.reading(e.other, e.km, 2000, old)
	id := e.conn("FD ", "", true)
	base := "/export/connections/" + id
	run := func() string {
		t.Helper()
		w := e.post(all, base+"/efficio/run-web", "/export/connections/{id}/efficio/run-web", e.h.EfficioRunWeb, nil)
		if w.Code != http.StatusSeeOther || strings.Contains(w.Header().Get("Location"), "err=") {
			t.Fatalf("Lauf: %d %s", w.Code, w.Header().Get("Location"))
		}
		return e.lines(id)
	}
	edit := func(dept string) string {
		t.Helper()
		w := e.post(all, base+"/edit-web", "/export/connections/{id}/edit-web", e.h.ExportConnectionEditWeb, fleetForm("FD "+e.sfx, dept))
		u, _ := url.Parse(w.Header().Get("Location"))
		return u.Query().Get("notice")
	}
	left := func() int {
		return e.count(`SELECT (SELECT count(*) FROM energy_export_files WHERE connection_id = $1::uuid)
			+ (SELECT count(*) FROM energy_export_state WHERE connection_id = $1::uuid)`, id)
	}
	if got := run(); !strings.Contains(got, ";1000") || !strings.Contains(got, ";2000") {
		t.Fatalf("alle: %q", got)
	}
	e.exec(`UPDATE energy_export_runs SET message = '[FREMD-KM] ausgelassen' WHERE connection_id = $1::uuid`, id)
	if msg := edit(""); left() == 0 || strings.Contains(msg, "Abteilung") {
		t.Errorf("gleiche Abteilung: Dateien weg, %q", msg)
	}
	if msg := edit(e.dA); left() != 0 || !strings.Contains(msg, "Abteilung") {
		t.Errorf("auf A: %d übrig, %q", left(), msg)
	}
	if n := e.count(`SELECT count(*) FROM energy_export_runs WHERE connection_id = $1::uuid AND message LIKE '%FREMD%'`, id); n != 0 {
		t.Error("Protokoll nennt noch Kennungen fremder Geräte")
	}
	if got := run(); !strings.Contains(got, ";1000") || strings.Contains(got, ";2000") {
		t.Errorf("nach dem Wechsel auf A: %q", got)
	}
	edit(e.dB)
	if got := run(); strings.Contains(got, ";1000") || !strings.Contains(got, ";2000") {
		t.Errorf("nach dem Wechsel auf B: %q", got)
	}

	// Ein Lauf, der noch mit der alten Einrichtung geladen ist, schreibt nichts mehr.
	_, kind, _, cfg, err := e.h.efficioRow(e.ctx, id)
	e.must(err)
	ec, err := e.h.fileExportConfig(e.ctx, id, kind, cfg)
	e.must(err)
	edit(e.dA)
	if _, err := e.h.efficioExporter().Run(e.ctx, ec); !errors.Is(err, energie.ErrConfigChanged) || left() != 0 {
		t.Errorf("Lauf mit alter Abteilung: %v, %d übrig", err, left())
	}
}

// Zwei Fuhrpark-Exporte dürfen sich am selben Ziel nicht überschreiben.
func TestFleetExportSameTarget(t *testing.T) {
	e := newFleetEnv(t)
	all := e.fleetPerson("fsall", "")
	e.warm()
	n := 0
	create := func(kv ...string) string {
		t.Helper()
		n++
		f := fleetForm("FS"+strconv.Itoa(n)+" "+e.sfx, "")
		for k, v := range captureKV(kv...) {
			f["f_fuhrpark_"+k] = v
		}
		before := e.count(`SELECT count(*) FROM import_export_connections WHERE name LIKE 'FS%' || $1`, e.sfx)
		w := e.post(all, "/export/connections", "/export/connections", e.h.ExportConnectionCreateWeb, f)
		if e.count(`SELECT count(*) FROM import_export_connections WHERE name LIKE 'FS%' || $1`, e.sfx) > before {
			return ""
		}
		u, _ := url.Parse(w.Header().Get("Location"))
		return u.Query().Get("notice")
	}
	host := "fs" + strings.TrimSpace(e.sfx) + ".example"
	for _, c := range []struct {
		name string
		kv   []string
		ok   bool
	}{
		{"erster", []string{"target", "ftp", "ftp_host", host, "ftp_folder", "/ein"}, true},
		{"gleiches Ziel", []string{"target", "ftp", "ftp_host", strings.ToUpper(host), "ftp_folder", "/ein/"}, false},
		{"gleiches Ziel über SFTP", []string{"target", "sftp", "ftp_host", host, "ftp_folder", "/ein", "file_prefix", "FUHRPARK"}, false},
		{"anderer Name", []string{"target", "ftp", "ftp_host", host, "ftp_folder", "/ein", "file_prefix", "wagen"}, true},
		{"anderer Ordner", []string{"target", "ftp", "ftp_host", host, "ftp_folder", "/zwei"}, true},
		{"Abholen", nil, true}, {"Abholen 2", nil, true},
	} {
		msg := create(c.kv...)
		if (msg == "") != c.ok {
			t.Errorf("%s: %q", c.name, msg)
		}
		if !c.ok && (!strings.Contains(msg, "Dateiname beginnt mit") || strings.Contains(msg, "FS1")) {
			t.Errorf("%s: Meldung %q", c.name, msg)
		}
	}
	id := e.id(`SELECT id::text FROM import_export_connections WHERE name = $1`, "FS1 "+e.sfx)
	f := fleetForm("FS1 neu "+e.sfx, "")
	f.Set("f_fuhrpark_target", "ftp")
	f.Set("f_fuhrpark_ftp_host", host)
	f.Set("f_fuhrpark_ftp_folder", "/ein")
	e.post(all, "/export/connections/"+id+"/edit-web", "/export/connections/{id}/edit-web", e.h.ExportConnectionEditWeb, f)
	if e.count(`SELECT count(*) FROM import_export_connections WHERE name = $1`, "FS1 neu "+e.sfx) != 1 {
		t.Error("eigene Verbindung nicht mehr speicherbar")
	}
	f.Set("f_fuhrpark_file_prefix", "wagen")
	e.post(all, "/export/connections/"+id+"/edit-web", "/export/connections/{id}/edit-web", e.h.ExportConnectionEditWeb, f)
	if e.count(`SELECT count(*) FROM import_export_connections WHERE id = $1::uuid AND config->>'file_prefix' = 'wagen'`, id) != 0 {
		t.Error("beim Bearbeiten auf ein belegtes Ziel umgestellt")
	}
}

// „Prüfen“: Exporte mit Dateien haben weder Felder noch einen Zeitplan zum Einstellen.
func TestFileExportChecksWithoutMappings(t *testing.T) {
	e := newFleetEnv(t)
	for _, kind := range []string{fleetKind, efficioKind} {
		id := e.id(`INSERT INTO import_export_connections (direction, kind, name, enabled, config) VALUES ('export', $1, $2, true, '{}') RETURNING id::text`, kind, "FC "+kind+e.sfx)
		rep, err := e.h.runConnectionChecks(e.ctx, id, "export")
		e.must(err)
		for _, it := range rep.Items {
			if it.Group == "Zuordnungen" || it.Name == "Zeitplan" {
				t.Errorf("%s: %+v", kind, it)
			}
		}
	}
}
