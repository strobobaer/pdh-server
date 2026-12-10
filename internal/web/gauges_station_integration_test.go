//go:build integration

// Messmittel 0.82.151: „Einsatzort (fest verbaut)“, Kalibrierstelle extern/intern (Prüfdienst und
// Interne Prüfstelle), interne Kalibrierung nur durch Prüfverantwortliche, Versenden, Übernahme der
// bisher genutzten Partner in der Migration.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run Gauge ./internal/web/
package web

import (
	"context"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
)

// lab: Abteilung als interne Prüfstelle mit Prüfverantwortlichen.
func (e *gaugeEnv) lab(name string, officers ...string) string {
	e.t.Helper()
	d := e.dept(name)
	e.exec(`UPDATE departments SET is_test_lab = true WHERE id = $1::uuid`, d)
	for _, u := range officers {
		e.exec(`INSERT INTO department_test_officers (department_id, user_id) VALUES ($1::uuid, $2::uuid)`, d, u)
	}
	return d
}

func (e *gaugeEnv) partner(name string, service bool) string {
	e.t.Helper()
	id := e.id(`INSERT INTO business_partners (name, kind, is_test_service) VALUES ($1, 'supplier', $2) RETURNING id::text`, name+e.sfx, service)
	e.t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM business_partners WHERE id = $1::uuid`, id)
	})
	return id
}

// post: POST auf /gauges/{id}/<weg>; Ergebnis "403", sonst die Zieladresse der Weiterleitung.
func (e *gaugeEnv) post(way string, fn http.HandlerFunc, uid, id string, f url.Values) string {
	w := e.serve("/gauges/{id}/"+way, fn, e.req("POST", "/gauges/"+id+"/"+way, uid, f))
	if w.Code == http.StatusForbidden {
		return "403"
	}
	return w.Header().Get("Location")
}

func (e *gaugeEnv) str(q string, args ...any) string { e.t.Helper(); return e.id(q, args...) }

func TestGaugeStationFixedLocation(t *testing.T) {
	e := newGaugeEnv(t)
	e.inRepoRoot()
	plant := e.infra("GS-Halle", e.dA, "")
	node := e.id(`INSERT INTO storage_nodes (name, type, created_by) VALUES ('GS-Schrank' || $1::text, 'lagerort', $2::uuid) RETURNING id::text`, e.sfx, e.person("gsn", "gauges.view"))
	t.Cleanup(func() { e.exec(`DELETE FROM storage_nodes WHERE id = $1::uuid`, node) })
	g := e.gauge("Fest ", e.dA, "")
	p := e.person("gsf", "gauges.view", "gauges.edit")
	save := func(f url.Values) string {
		f.Set("name", "Fest "+e.sfx)
		return e.post("edit", e.h.GaugeSaveWeb, p, g, f)
	}
	if l := save(url.Values{"storage_node_id": {"einsatzort"}}); !strings.Contains(l, "fehler=") {
		t.Errorf("fest verbaut ohne Anlage und Abteilung angenommen: %s", l)
	}
	if l := save(url.Values{"storage_node_id": {"einsatzort"}, "infrastructure_id": {plant}, "department_id": {e.dA}}); strings.Contains(l, "fehler=") {
		t.Fatalf("fest verbaut an der Anlage abgelehnt: %s", l)
	}
	row := func() string {
		return e.str(`SELECT fixed_in_place::text || ' ' || COALESCE(storage_node_id::text, '-') FROM gauges WHERE id = $1::uuid`, g)
	}
	if got := row(); got != "true -" {
		t.Errorf("gespeichert: %s", got)
	}
	for path, fn := range map[string]http.HandlerFunc{"/gauges/" + g: e.h.GaugePage, "/gauges/" + g + "/brief": e.h.GaugeBrief} {
		pat := "/gauges/{id}"
		if strings.HasSuffix(path, "brief") {
			pat += "/brief"
		}
		w := e.serve(pat, fn, e.req("GET", path, p, nil))
		if !strings.Contains(w.Body.String(), "Einsatzort: GS-Halle"+e.sfx) {
			t.Errorf("%s: Anzeige „Einsatzort: …“ fehlt (%d)", path, w.Code)
		}
	}
	w := e.serve("/gauges", e.h.GaugesPage, e.req("GET", "/gauges?export=csv&q="+e.sfx, p, nil))
	if !strings.Contains(w.Body.String(), "Einsatzort: GS-Halle"+e.sfx) {
		t.Errorf("Export: %s", w.Body.String())
	}
	// nur Abteilung
	if l := save(url.Values{"storage_node_id": {"einsatzort"}, "department_id": {e.dA}}); strings.Contains(l, "fehler=") {
		t.Fatalf("fest verbaut in der Abteilung abgelehnt: %s", l)
	}
	w = e.serve("/gauges/{id}/brief", e.h.GaugeBrief, e.req("GET", "/gauges/"+g+"/brief", p, nil))
	if !strings.Contains(w.Body.String(), "fest verbaut: GA"+e.sfx) {
		t.Errorf("Anzeige „fest verbaut: …“ fehlt: %s", w.Body.String())
	}
	// wieder an einen Lagerort
	if l := save(url.Values{"storage_node_id": {node}, "department_id": {e.dA}}); strings.Contains(l, "fehler=") {
		t.Fatalf("Lagerort: %s", l)
	}
	if got := row(); got != "false "+node {
		t.Errorf("nach Lagerort: %s", got)
	}
}

func TestGaugeStationSaveChecksFlag(t *testing.T) {
	e := newGaugeEnv(t)
	g := e.gauge("Stelle ", e.dA, "")
	p := e.person("gss", "gauges.view", "gauges.edit")
	ok, no := e.partner("Dienst ", true), e.partner("Handel ", false)
	lab, plain := e.lab("Messlabor"), e.dept("Büro")
	save := func(f url.Values) string {
		f.Set("name", "Stelle "+e.sfx)
		f.Set("department_id", e.dA)
		return e.post("edit", e.h.GaugeSaveWeb, p, g, f)
	}
	station := func() string {
		return e.str(`SELECT COALESCE(calib_partner_id::text, '-') || ' ' || COALESCE(calib_department_id::text, '-') FROM gauges WHERE id = $1::uuid`, g)
	}
	if l := save(url.Values{"calib_source": {"extern"}, "calib_partner_id": {no}}); !strings.Contains(l, "fehler=") {
		t.Errorf("Partner ohne Prüfdienst angenommen: %s", l)
	}
	if l := save(url.Values{"calib_source": {"intern"}, "calib_department_id": {plain}}); !strings.Contains(l, "fehler=") {
		t.Errorf("Abteilung ohne Kennzeichen angenommen: %s", l)
	}
	if l := save(url.Values{"calib_source": {"intern"}}); !strings.Contains(l, "fehler=") {
		t.Errorf("intern ohne Prüfstelle angenommen: %s", l)
	}
	// ohne Skript: eine Wahl in der nicht eingestellten Liste wird abgelehnt statt still verworfen
	if l := save(url.Values{"calib_source": {"extern"}, "calib_department_id": {lab}}); !strings.Contains(l, "fehler=") {
		t.Errorf("interne Wahl bei „Extern“ still verworfen: %s", l)
	}
	if l := save(url.Values{"calib_source": {"intern"}, "calib_department_id": {lab}, "calib_partner_id": {ok}}); !strings.Contains(l, "fehler=") {
		t.Errorf("externe Wahl bei „Intern“ still verworfen: %s", l)
	}
	if l := save(url.Values{"calib_source": {"intern"}, "calib_department_id": {lab}}); strings.Contains(l, "fehler=") {
		t.Fatalf("interne Prüfstelle abgelehnt: %s", l)
	}
	if got := station(); got != "- "+lab {
		t.Errorf("intern gespeichert: %s", got)
	}
	// Kennzeichen entfernt: der gespeicherte Wert bleibt beim Speichern erhalten
	e.exec(`UPDATE departments SET is_test_lab = false WHERE id = $1::uuid`, lab)
	if l := save(url.Values{"calib_source": {"intern"}, "calib_department_id": {lab}}); strings.Contains(l, "fehler=") {
		t.Errorf("gespeicherte Prüfstelle verworfen: %s", l)
	}
	if l := save(url.Values{"calib_source": {"extern"}, "calib_partner_id": {ok}}); strings.Contains(l, "fehler=") || station() != ok+" -" {
		t.Errorf("Wechsel auf extern: %s %s", l, station())
	}
	e.exec(`UPDATE business_partners SET is_test_service = false WHERE id = $1::uuid`, ok)
	if l := save(url.Values{"calib_source": {"extern"}, "calib_partner_id": {ok}}); strings.Contains(l, "fehler=") || station() != ok+" -" {
		t.Errorf("gespeicherter Partner verworfen: %s %s", l, station())
	}
	if _, err := e.pool.Exec(e.ctx, `UPDATE gauges SET calib_department_id = $2::uuid, calib_partner_id = $3::uuid, fixed_in_place = false WHERE id = $1::uuid`, g, lab, no); err == nil {
		t.Error("Datenbank nimmt beide Kalibrierstellen an")
	}
}

func TestGaugeStationInternalCalibrationRights(t *testing.T) {
	e := newGaugeEnv(t)
	officer := e.person("gso", "gauges.view", "gauges.calibrate")
	other := e.person("gsx", "gauges.view", "gauges.calibrate")
	admin := e.person("gsa", "gauges.view", "gauges.calibrate", "gauges.admin")
	noRight := e.person("gsn", "gauges.view")
	lab := e.lab("Prüfraum", officer, noRight)
	g := e.gauge("Intern ", e.dA, "")
	done := gaugeToday().Format("2006-01-02")
	cal := func(uid, source string) string {
		f := url.Values{"done_on": {done}, "result": {"ok"}, "calib_source": {source}, "calib_department_id": {lab}}
		return e.post("calibrate", e.h.GaugeCalibrateWeb, uid, g, f)
	}
	n := func() int {
		return e.count(`SELECT COUNT(*) FROM gauge_calibrations WHERE gauge_id = $1::uuid AND calib_department_id = $2::uuid`, g, lab)
	}
	if r := cal(noRight, "intern"); r != "403" {
		t.Errorf("Prüfverantwortlich ohne gauges.calibrate: %s", r)
	}
	if r := cal(other, "intern"); r != "403" && !strings.Contains(r, "fehler=") {
		t.Errorf("fremde Person durfte intern kalibrieren: %s", r)
	}
	// auch ohne Angabe der Quelle (alte Formulare, Skripte) gilt die Regel
	if r := cal(other, ""); r != "403" && !strings.Contains(r, "fehler=") {
		t.Errorf("ohne calib_source an der Regel vorbei: %s", r)
	}
	if n() != 0 {
		t.Fatalf("%d interne Kalibrierungen ohne Berechtigung", n())
	}
	if r := cal(officer, "intern"); strings.Contains(r, "fehler=") || r == "403" {
		t.Fatalf("Prüfverantwortlicher: %s", r)
	}
	if r := cal(admin, "intern"); strings.Contains(r, "fehler=") || r == "403" {
		t.Fatalf("Messmittel-Administrator: %s", r)
	}
	if n() != 2 {
		t.Errorf("%d interne Kalibrierungen, erwartet 2", n())
	}
	// eine Abteilung ohne Kennzeichen wird abgelehnt
	plain := e.dept("Lager")
	f := url.Values{"done_on": {done}, "result": {"ok"}, "calib_source": {"intern"}, "calib_department_id": {plain}}
	if r := e.post("calibrate", e.h.GaugeCalibrateWeb, admin, g, f); !strings.Contains(r, "fehler=") {
		t.Errorf("Abteilung ohne Kennzeichen angenommen: %s", r)
	}
	// externe Kalibrierung: nur gekennzeichnete Partner, ohne Prüfverantwortung
	f = url.Values{"done_on": {done}, "result": {"ok"}, "calib_source": {"extern"}, "partner_id": {e.partner("Nur Handel ", false)}}
	if r := e.post("calibrate", e.h.GaugeCalibrateWeb, other, g, f); !strings.Contains(r, "fehler=") {
		t.Errorf("Partner ohne Prüfdienst angenommen: %s", r)
	}
	f.Set("partner_id", e.partner("Labor ", true))
	if r := e.post("calibrate", e.h.GaugeCalibrateWeb, other, g, f); strings.Contains(r, "fehler=") || r == "403" {
		t.Errorf("externe Kalibrierung: %s", r)
	}
}

func TestGaugeStationSendInternal(t *testing.T) {
	e := newGaugeEnv(t)
	e.inRepoRoot()
	issuer := e.person("gsi", "gauges.view", "gauges.issue")
	lab, plain := e.lab("Messraum"), e.dept("Versand")
	g := e.gauge("Versand ", e.dA, "")
	e.setDue(g, 100, 30)
	send := func(f url.Values) string { return e.post("send", e.h.GaugeSendWeb, issuer, g, f) }
	if r := send(url.Values{"calib_source": {"intern"}, "calib_department_id": {plain}}); !strings.Contains(r, "fehler=") {
		t.Errorf("Abteilung ohne Kennzeichen: %s", r)
	}
	if r := send(url.Values{"calib_source": {"extern"}, "partner_id": {e.partner("Händler ", false)}}); !strings.Contains(r, "fehler=") {
		t.Errorf("Partner ohne Prüfdienst: %s", r)
	}
	if r := send(url.Values{"calib_source": {"intern"}, "calib_department_id": {lab}}); strings.Contains(r, "fehler=") || e.status(g) != "external" {
		t.Fatalf("Versand intern: %s %s", r, e.status(g))
	}
	w := e.serve("/gauges/{id}", e.h.GaugePage, e.req("GET", "/gauges/"+g+"?tab=moves", issuer, nil))
	if !strings.Contains(w.Body.String(), "Messraum"+e.sfx) {
		t.Error("Verlauf nennt die interne Prüfstelle nicht")
	}
	if r := e.post("receive", e.h.GaugeReceiveWeb, issuer, g, url.Values{}); strings.Contains(r, "fehler=") || e.status(g) != "available" {
		t.Fatalf("Zurück: %s %s", r, e.status(g))
	}
	if n := e.count(`SELECT COUNT(*) FROM gauge_moves WHERE gauge_id = $1::uuid AND calib_department_id = $2::uuid AND action IN ('send','receive')`, g, lab); n != 2 {
		t.Errorf("%d Verlaufseinträge mit Prüfstelle, erwartet 2", n)
	}
}

// Liegt das Messmittel bei der internen Prüfstelle, hilft Weglassen der Stelle nicht an der Regel vorbei.
func TestGaugeStationAtLabNeedsOfficer(t *testing.T) {
	e := newGaugeEnv(t)
	e.inRepoRoot()
	officer := e.person("gal", "gauges.view", "gauges.calibrate")
	other := e.person("gam", "gauges.view", "gauges.calibrate")
	boss := e.person("gab", "system.manage_users")
	lab := e.lab("Werkslabor", officer)
	g := e.gauge("Liegt ", e.dA, "")
	e.exec(`UPDATE gauges SET status = 'external', external_since = CURRENT_DATE, calib_department_id = $2::uuid WHERE id = $1::uuid`, g, lab)
	editor := e.person("gae", "gauges.view", "gauges.edit")
	w0 := e.post("edit", e.h.GaugeSaveWeb, editor, g, url.Values{"name": {"Liegt"}, "department_id": {e.dA}, "calib_source": {"extern"}})
	if got := e.str(`SELECT COALESCE(calib_department_id::text, '-') FROM gauges WHERE id = $1::uuid`, g); got != lab {
		t.Errorf("Pruefstelle waehrend der Kalibrierung geaendert: %s (%s)", got, w0)
	}
	done := gaugeToday().Format("2006-01-02")
	n := func() int { return e.count(`SELECT COUNT(*) FROM gauge_calibrations WHERE gauge_id = $1::uuid`, g) }
	cal := func(uid string, f url.Values) string {
		f.Set("done_on", done)
		f.Set("result", "ok")
		return e.post("calibrate", e.h.GaugeCalibrateWeb, uid, g, f)
	}
	for _, f := range []url.Values{{"calib_source": {"extern"}}, {}} {
		if r := cal(other, f); !strings.Contains(r, "fehler=") {
			t.Errorf("an der Regel vorbei (%v): %s", f, r)
		}
	}
	if n() != 0 || e.status(g) != "external" {
		t.Fatalf("%d Kalibrierungen, Zustand %s", n(), e.status(g))
	}
	del := func() string {
		w := e.serve("/admin/departments/{id}/delete", e.h.DepartmentDeleteWeb, e.req("POST", "/admin/departments/"+lab+"/delete", boss, url.Values{}))
		return w.Header().Get("Location")
	}
	if l := del(); !strings.Contains(l, "err=") {
		t.Errorf("Prüfstelle mit Messmitteln gelöscht: %s", l)
	}
	if r := cal(officer, url.Values{"calib_source": {"extern"}}); strings.Contains(r, "fehler=") || r == "403" {
		t.Fatalf("Prüfverantwortlicher ohne Angabe: %s", r)
	}
	if c := e.count(`SELECT COUNT(*) FROM gauge_calibrations WHERE gauge_id = $1::uuid AND calib_department_id = $2::uuid`, g, lab); c != 1 {
		t.Errorf("Prüfstelle nicht an der Kalibrierung: %d", c)
	}
	w := e.serve("/gauges/{id}", e.h.GaugePage, e.req("GET", "/gauges/"+g+"?tab=history", officer, nil))
	if c := strings.Count(w.Body.String(), "Werkslabor"+e.sfx+" (intern)"); c != 2 { // Kalibrierung und Rückkehr, je einmal
		t.Errorf("Prüfstelle %d-mal in der Historie, erwartet 2", c)
	}
	if l := del(); strings.Contains(l, "err=") {
		t.Errorf("Prüfstelle ohne liegende Messmittel nicht löschbar: %s", l)
	}
}

// Ein älterer Server (Spiegel, Rollentausch) kennt die neuen Spalten nicht: wählt er einen Partner oder
// Lagerort, weicht die neue Angabe, statt dass sein Speichern an der Prüfregel scheitert.
func TestGaugeStationOlderServerWrite(t *testing.T) {
	e := newGaugeEnv(t)
	g := e.gauge("Alt ", e.dA, "")
	lab, p := e.lab("Altlabor"), e.partner("Altpartner ", true)
	node := e.id(`INSERT INTO storage_nodes (name, type, created_by) VALUES ('GS-Alt' || $1::text, 'lagerort', $2::uuid) RETURNING id::text`, e.sfx, e.person("gsn", "gauges.view"))
	t.Cleanup(func() { e.exec(`DELETE FROM storage_nodes WHERE id = $1::uuid`, node) })
	e.exec(`UPDATE gauges SET calib_department_id = $2::uuid, fixed_in_place = true WHERE id = $1::uuid`, g, lab)
	e.exec(`UPDATE gauges SET calib_partner_id = $2::uuid, storage_node_id = $3::uuid WHERE id = $1::uuid`, g, p, node)
	if got := e.str(`SELECT COALESCE(calib_department_id::text, '-') || ' ' || fixed_in_place::text FROM gauges WHERE id = $1::uuid`, g); got != "- false" {
		t.Errorf("nach dem Speichern eines älteren Servers: %s", got)
	}
}

// Die Migration kennzeichnet alle schon als Kalibrierstelle verwendeten Partner als Prüfdienst.
func TestGaugeStationMigrationBackfill(t *testing.T) {
	e := newGaugeEnv(t)
	master, calib, unused := e.partner("Stamm ", false), e.partner("Schein ", false), e.partner("Ohne ", false)
	g := e.gauge("Übernahme ", e.dA, "")
	e.exec(`UPDATE gauges SET calib_partner_id = $2::uuid WHERE id = $1::uuid`, g, master)
	e.exec(`INSERT INTO gauge_calibrations (gauge_id, done_on, result, partner_id) VALUES ($1::uuid, CURRENT_DATE, 'ok', $2::uuid)`, g, calib)
	sql, err := os.ReadFile("../../migrations/275_gauge_stations.up.sql")
	e.must(err)
	_, err = e.pool.Exec(e.ctx, string(sql)) // wiederholbar
	e.must(err)
	flag := func(id string) string {
		return e.str(`SELECT is_test_service::text FROM business_partners WHERE id = $1::uuid`, id)
	}
	if flag(master) != "true" || flag(calib) != "true" || flag(unused) != "false" {
		t.Errorf("Übernahme: Stamm=%s Kalibrierung=%s unbenutzt=%s", flag(master), flag(calib), flag(unused))
	}
}

// Pflege: Kennzeichen und Prüfverantwortliche an der Abteilung (system.manage_users), Prüfdienst am Partner.
func TestGaugeStationMaintainFlags(t *testing.T) {
	e := newGaugeEnv(t)
	boss := e.person("gsm", "system.manage_users", "directory.edit")
	officer := e.person("gsmo")
	d := e.dept("Pflege")
	save := func(uid string, f url.Values) int {
		f.Set("id", d)
		f.Set("name", "Pflege"+e.sfx)
		return e.serve("/admin/departments", e.h.DepartmentSaveWeb, e.req("POST", "/admin/departments", uid, f)).Code
	}
	if c := save(officer, url.Values{"is_test_lab": {"1"}}); c != http.StatusForbidden {
		t.Errorf("ohne Recht: %d", c)
	}
	save(boss, url.Values{"is_test_lab": {"1"}, "officer_ids": {officer}})
	if n := e.count(`SELECT COUNT(*) FROM departments d JOIN department_test_officers o ON o.department_id = d.id WHERE d.id = $1::uuid AND d.is_test_lab AND o.user_id = $2::uuid`, d, officer); n != 1 {
		t.Errorf("Prüfstelle nicht gespeichert: %d", n)
	}
	save(boss, url.Values{})
	if n := e.count(`SELECT COUNT(*) FROM department_test_officers WHERE department_id = $1::uuid`, d); n != 0 {
		t.Errorf("Prüfverantwortliche nicht entfernt: %d", n)
	}
	p := e.partner("Pflegepartner ", false)
	f := url.Values{"name": {"Pflegepartner " + e.sfx}, "kind": {"supplier"}, "is_test_service": {"on"}}
	e.serve("/directory/{id}/edit", e.h.PartnerUpdateWeb, e.req("POST", "/directory/"+p+"/edit", boss, f))
	if got := e.str(`SELECT is_test_service::text FROM business_partners WHERE id = $1::uuid`, p); got != "true" {
		t.Errorf("Prüfdienst nicht gespeichert: %s", got)
	}
}
