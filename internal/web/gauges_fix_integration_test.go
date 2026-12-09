//go:build integration

// Messmittel 0.82.135, Nachbesserung: Zielprüfung je Teil, Recht unter der Zeilensperre, Frist nur durch
// Kalibrierung, ältere Kalibrierung, Ticket-Weg, Reiter der Liste, Migration (Einzelrechte, Nummern).
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run Gauge ./internal/web/
package web

import (
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"pdh/internal/core/users"
	"pdh/internal/modules/tickets"
)

func (e *gaugeEnv) loc(w interface{ Header() http.Header }) string { return w.Header().Get("Location") }

func TestGaugeTargetCheckedPerPart(t *testing.T) {
	e := newGaugeEnv(t)
	infA, infB := e.infra("GT-A", e.dA, ""), e.infra("GT-B", e.dB, "")
	p := e.person("gt1", "gauges.view@"+e.dA, "gauges.edit@"+e.dA)
	g := e.gauge("Ziel ", e.dA, "")
	post := func(path, pattern string, h http.HandlerFunc, f url.Values) string {
		w := e.serve(pattern, h, e.req("POST", path, p, f))
		return w.Header().Get("Location")
	}
	base := func(dept, infra string) url.Values {
		return url.Values{"name": {"Ziel neu " + e.sfx}, "department_id": {dept}, "infrastructure_id": {infra}}
	}
	// Abteilung A, aber Anlage in B: abgelehnt (früher überstimmte die Abteilung die Anlage)
	if l := post("/gauges/"+g+"/edit", "/gauges/{id}/edit", e.h.GaugeSaveWeb, base(e.dA, infB)); !strings.Contains(l, "fehler=") {
		t.Errorf("Anlage in B zu Abteilung A angenommen: %s", l)
	}
	if l := post("/gauges", "/gauges", e.h.GaugeSaveWeb, base(e.dA, infB)); !strings.Contains(l, "fehler=") {
		t.Errorf("Anlegen mit Anlage in B angenommen: %s", l)
	}
	// ohne jede Abteilung nur mit Recht überall
	if l := post("/gauges", "/gauges", e.h.GaugeSaveWeb, base("", "")); !strings.Contains(l, "fehler=") {
		t.Errorf("Anlegen ohne Abteilung mit Recht nur in A angenommen: %s", l)
	}
	if l := post("/gauges/"+g+"/edit", "/gauges/{id}/edit", e.h.GaugeSaveWeb, base(e.dA, infA)); strings.Contains(l, "fehler=") {
		t.Errorf("passendes Ziel abgelehnt: %s", l)
	}
	if n := e.count(`SELECT COUNT(*) FROM gauges WHERE infrastructure_id = $1::uuid`, infB); n != 0 {
		t.Errorf("%d Messmittel an der fremden Anlage", n)
	}
}

func TestGaugeEditKeepsDeadline(t *testing.T) {
	e := newGaugeEnv(t)
	g := e.gauge("Frist ", e.dA, "")
	e.setDue(g, 40, 30)
	e.exec(`UPDATE gauges SET last_calibrated = $2::date WHERE id = $1::uuid`, g, gaugeToday().AddDate(0, -3, 0))
	p := e.person("gfe", "gauges.view@"+e.dA, "gauges.edit@"+e.dA)
	var next, last time.Time
	e.must(e.pool.QueryRow(e.ctx, `SELECT next_due, last_calibrated FROM gauges WHERE id = $1::uuid`, g).Scan(&next, &last))
	f := url.Values{"name": {"Frist neu " + e.sfx}, "department_id": {e.dA}, "interval_months": {"6"},
		"last_calibrated": {"2020-01-01"}, "next_due": {"2031-01-01"}}
	w := e.serve("/gauges/{id}/edit", e.h.GaugeSaveWeb, e.req("POST", "/gauges/"+g+"/edit", p, f))
	if strings.Contains(w.Header().Get("Location"), "fehler=") {
		t.Fatalf("Speichern: %s", w.Header().Get("Location"))
	}
	var n2, l2 time.Time
	var months int
	e.must(e.pool.QueryRow(e.ctx, `SELECT next_due, last_calibrated, interval_months FROM gauges WHERE id = $1::uuid`, g).Scan(&n2, &l2, &months))
	if !n2.Equal(next) || !l2.Equal(last) {
		t.Errorf("Frist oder letzte Kalibrierung vom Formular überschrieben: %v / %v", n2, l2)
	}
	if months != 6 {
		t.Errorf("Intervall nicht gespeichert: %d", months)
	}
}

func TestGaugeOlderCalibrationOnlyHistory(t *testing.T) {
	e := newGaugeEnv(t)
	e.inRepoRoot()
	g := e.gauge("Nachtrag ", e.dA, "")
	cal := e.person("gnc", "gauges.view@"+e.dA, "gauges.calibrate@"+e.dA)
	today := gaugeToday()
	recent := today.AddDate(0, 0, -2)
	e.exec(`UPDATE gauges SET last_calibrated = $2::date, next_due = $3::date, interval_months = 12 WHERE id = $1::uuid`, g, recent, gaugeAddMonths(recent, 12))
	e.setDue(g, 5, 30) // Aufgabe soll existieren
	e.exec(`UPDATE gauges SET last_calibrated = $2::date WHERE id = $1::uuid`, g, recent)
	if _, err := e.h.runGaugeTasks(e.ctx); err != nil {
		t.Fatal(err)
	}
	var next0 time.Time
	e.must(e.pool.QueryRow(e.ctx, `SELECT next_due FROM gauges WHERE id = $1::uuid`, g).Scan(&next0))
	old := today.AddDate(0, -8, 0)
	for _, res := range []string{"ok", "not_calibratable"} {
		f := url.Values{"done_on": {old.Format("2006-01-02")}, "result": {res}}
		w := e.serve("/gauges/{id}/calibrate", e.h.GaugeCalibrateWeb, e.req("POST", "/gauges/"+g+"/calibrate", cal, f))
		if strings.Contains(w.Header().Get("Location"), "fehler=") {
			t.Fatalf("Nachtrag %s: %s", res, w.Header().Get("Location"))
		}
	}
	var status string
	var next, last time.Time
	var task *string
	e.must(e.pool.QueryRow(e.ctx, `SELECT status, next_due, last_calibrated, calib_task_id::text FROM gauges WHERE id = $1::uuid`, g).Scan(&status, &next, &last, &task))
	if status != "available" || !next.Equal(next0) || !last.Equal(recent) || task == nil {
		t.Errorf("Stamm durch ältere Kalibrierung verändert: %s %v %v task=%v", status, next, last, task)
	}
	if n := e.count(`SELECT COUNT(*) FROM gauge_calibrations WHERE gauge_id = $1::uuid`, g); n != 2 {
		t.Errorf("%d Kalibrierungen im Verlauf, erwartet 2", n)
	}
	if e.openTasks(e.number(g)) != 1 {
		t.Error("Aufgabe wegen einer älteren Kalibrierung geschlossen")
	}
}

func TestGaugeRetireWritesReturn(t *testing.T) {
	e := newGaugeEnv(t)
	g := e.gauge("Aus ", e.dA, "")
	e.setDue(g, 100, 30)
	adm := e.person("gra", "gauges.view@"+e.dA, "gauges.edit@"+e.dA, "gauges.issue@"+e.dA)
	holder := e.person("grh")
	w := e.serve("/gauges/{id}/issue", e.h.GaugeIssueWeb, e.req("POST", "/gauges/"+g+"/issue", adm, url.Values{"person_id": {holder}}))
	if strings.Contains(w.Header().Get("Location"), "fehler=") {
		t.Fatalf("Ausgabe: %s", w.Header().Get("Location"))
	}
	e.serve("/gauges/{id}/retire", e.h.GaugeRetireWeb, e.req("POST", "/gauges/"+g+"/retire", adm, url.Values{"note": {"defekt"}}))
	if e.status(g) != "retired" {
		t.Fatalf("Status %s", e.status(g))
	}
	if n := e.count(`SELECT COUNT(*) FROM gauge_moves WHERE gauge_id = $1::uuid AND action = 'return' AND person_id = $2::uuid`, g, holder); n != 1 {
		t.Errorf("Rücknahme beim Ausmustern fehlt (%d)", n)
	}
	// Reihenfolge im Verlauf: Ausgabe, Rücknahme, Ausmustern
	acts := e.id(`SELECT string_agg(action, ',' ORDER BY created_at, id) FROM gauge_moves WHERE gauge_id = $1::uuid`, g)
	if acts != "issue,return,retire" {
		t.Errorf("Verlauf %q", acts)
	}
}

// Das Recht wird unter der Zeilensperre noch einmal geprüft: wandert das Messmittel zwischen Prüfung und
// Sperre in eine fremde Abteilung, wird nichts mehr gebucht.
func TestGaugeRightRecheckedUnderLock(t *testing.T) {
	e := newGaugeEnv(t)
	g := e.gauge("Sperre ", e.dA, "")
	e.setDue(g, 100, 30)
	issuer := e.person("gls", "gauges.view@"+e.dA, "gauges.issue@"+e.dA)
	worker := e.person("glw")
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer tx.Rollback(e.ctx)
	_, err = tx.Exec(e.ctx, `SELECT 1 FROM gauges WHERE id = $1::uuid FOR UPDATE`, g)
	e.must(err)
	done := make(chan int, 1)
	go func() {
		w := e.serve("/gauges/{id}/issue", e.h.GaugeIssueWeb, e.req("POST", "/gauges/"+g+"/issue", issuer, url.Values{"person_id": {worker}}))
		done <- w.Code
	}()
	time.Sleep(400 * time.Millisecond)
	_, err = tx.Exec(e.ctx, `UPDATE gauges SET department_id = $2::uuid WHERE id = $1::uuid`, g, e.dB)
	e.must(err)
	e.must(tx.Commit(e.ctx))
	select {
	case code := <-done:
		if code != http.StatusForbidden {
			t.Errorf("Antwort %d, erwartet 403", code)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Ausgabe hängt")
	}
	if e.status(g) != "available" || e.moves(g, "issue") != 0 {
		t.Errorf("trotz fremder Abteilung ausgegeben: %s", e.status(g))
	}
}

func TestGaugeMasterTabNeedsEdit(t *testing.T) {
	e := newGaugeEnv(t)
	e.inRepoRoot()
	g := e.gauge("Reiter ", e.dA, "")
	viewer := e.person("gmv", "gauges.view@"+e.dA)
	w := e.serve("/gauges/{id}", e.h.GaugePage, e.req("GET", "/gauges/"+g+"?tab=master", viewer, nil))
	if w.Code != http.StatusOK {
		t.Fatalf("Seite: %d", w.Code)
	}
	if strings.Contains(w.Body.String(), `/gauges/`+g+`/edit`) {
		t.Error("Betrachter bekommt das Bearbeiten-Formular")
	}
	// Ausgeben: die Personenauswahl ist gefüllt
	issuer := e.person("gmi", "gauges.view@"+e.dA, "gauges.issue@"+e.dA)
	other := e.person("gmo")
	e.h.users = users.NewService(users.NewRepository(e.pool), "test-secret", 1)
	e.setDue(g, 100, 30)
	w = e.serve("/gauges/{id}", e.h.GaugePage, e.req("GET", "/gauges/"+g+"?tab=moves", issuer, nil))
	if !strings.Contains(w.Body.String(), `value="`+other+`"`) {
		t.Error("Personenauswahl beim Ausgeben leer")
	}
	// die Liste behält den Reiter im Filter
	w = e.serve("/gauges", e.h.GaugesPage, e.req("GET", "/gauges?tab=gesperrt", issuer, nil))
	if !strings.Contains(w.Body.String(), `name="tab" value="gesperrt"`) {
		t.Error("Filterformular verliert den Reiter")
	}
}

func TestGaugeTabsAreExclusive(t *testing.T) {
	e := newGaugeEnv(t)
	today := gaugeToday()
	cases := map[string]struct {
		status string
		days   int
	}{"verfügbar": {"available", 100}, "ausgegeben": {"issued", 100}, "extern fällig": {"external", -5}, "ausgegeben überfällig": {"issued", -5}, "verfügbar überfällig": {"available", -5}}
	for name, c := range cases {
		g := e.gauge("Reiter-"+name+" ", e.dA, "")
		e.setDue(g, c.days, 30)
		e.exec(`UPDATE gauges SET status = $2 WHERE id = $1::uuid`, g, c.status)
		in := 0
		for _, d := range gaugeTabDefs {
			switch d.Key {
			case "verfuegbar", "ausgegeben", "extern", "gesperrt":
				in += e.count(`SELECT COUNT(*) FROM gauges g WHERE $1::date IS NOT NULL AND g.id = $2::uuid AND (`+d.Cond+`)`, today, g)
			}
		}
		if in != 1 {
			t.Errorf("%s: in %d der vier Zustands-Reiter", name, in)
		}
		st, _ := gaugeStateOf(c.status, gaugeTimePtr(today.AddDate(0, 0, c.days)), today, 30)
		_ = st
	}
}

func gaugeTimePtr(t time.Time) *time.Time { return &t }

func TestGaugeWidgetColorByDeadline(t *testing.T) {
	e := newGaugeEnv(t)
	ext := e.gauge("WExt ", e.dA, "")
	iss := e.gauge("WIss ", e.dA, "")
	e.setDue(ext, -4, 30)
	e.exec(`UPDATE gauges SET status = 'external' WHERE id = $1::uuid`, ext)
	e.setDue(iss, 10, 30)
	e.exec(`UPDATE gauges SET status = 'issued' WHERE id = $1::uuid`, iss)
	v := e.person("gwc", "gauges.view@"+e.dA)
	items, err := loadListGauges(e.h, e.ctx, v, WidgetInstance{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range items.([]listItem) {
		switch it.URL {
		case "/gauges/" + ext:
			if it.BadgeClass != "b-red" {
				t.Errorf("überfälliges externes Messmittel: %s", it.BadgeClass)
			}
		case "/gauges/" + iss:
			if it.BadgeClass != "b-amber" {
				t.Errorf("ausgegebenes im Vorlauf: %s", it.BadgeClass)
			}
		}
	}
}

func TestGaugeInfraTabSubtreeAndRight(t *testing.T) {
	e := newGaugeEnv(t)
	e.inRepoRoot()
	parent := e.infra("GI-P", e.dA, "")
	child := e.infra("GI-C", e.dA, parent)
	g := e.gauge("Kind ", e.dA, child)
	both := e.person("gib", "gauges.view@"+e.dA, "infrastructure.view@"+e.dA)
	onlyG := e.person("gig", "gauges.view@"+e.dA)
	w := e.serve("/infrastructure/{id}/gauges", e.h.InfraGaugesWeb, e.req("GET", "/infrastructure/"+parent+"/gauges", both, nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "/gauges/"+g) {
		t.Errorf("Messmittel der Unteranlage fehlt im Reiter der Anlage: %d", w.Code)
	}
	w = e.serve("/infrastructure/{id}/gauges", e.h.InfraGaugesWeb, e.req("GET", "/infrastructure/"+parent+"/gauges", onlyG, nil))
	if w.Code != http.StatusForbidden {
		t.Errorf("ohne Anlagenrecht: %d", w.Code)
	}
}

func TestGaugeTicketOnce(t *testing.T) {
	e := newGaugeEnv(t)
	e.inRepoRoot()
	e.h.tickets = tickets.NewService(tickets.NewRepository(e.pool))
	inf := e.infra("GK-A", e.dA, "")
	g := e.gauge("Ticket ", e.dA, inf)
	e.setDue(g, 100, 30)
	with := e.person("gtw", "gauges.view@"+e.dA, "gauges.calibrate@"+e.dA, "tickets.edit@"+e.dA)
	without := e.person("gto", "gauges.view@"+e.dA, "gauges.calibrate@"+e.dA)
	f := url.Values{"done_on": {gaugeToday().Format("2006-01-02")}, "result": {"out_of_tolerance"}}
	e.serve("/gauges/{id}/calibrate", e.h.GaugeCalibrateWeb, e.req("POST", "/gauges/"+g+"/calibrate", with, f))
	cid := e.id(`SELECT id::text FROM gauge_calibrations WHERE gauge_id = $1::uuid ORDER BY created_at DESC LIMIT 1`, g)
	cf := url.Values{"calibration_id": {cid}}
	if w := e.serve("/gauges/{id}/ticket", e.h.GaugeTicketWeb, e.req("POST", "/gauges/"+g+"/ticket", without, cf)); w.Code != http.StatusForbidden {
		t.Errorf("ohne Ticketrecht: %d", w.Code)
	}
	body := e.serve("/gauges/{id}", e.h.GaugePage, e.req("GET", "/gauges/"+g+"?tab=calib", without, nil)).Body.String()
	if strings.Contains(body, `/gauges/`+g+`/ticket`) {
		t.Error("Knopf ohne Recht sichtbar")
	}
	body = e.serve("/gauges/{id}", e.h.GaugePage, e.req("GET", "/gauges/"+g+"?tab=calib", with, nil)).Body.String()
	if !strings.Contains(body, `/gauges/`+g+`/ticket`) {
		t.Error("Knopf mit Recht fehlt")
	}
	for i := 0; i < 2; i++ { // zweimal drücken: nur ein Ticket
		e.serve("/gauges/{id}/ticket", e.h.GaugeTicketWeb, e.req("POST", "/gauges/"+g+"/ticket", with, cf))
	}
	if n := e.count(`SELECT COUNT(*) FROM tickets WHERE title LIKE '%' || $1 || '%'`, e.number(g)); n != 1 {
		t.Errorf("%d Tickets, erwartet 1", n)
	}
	t.Cleanup(func() { e.exec(`DELETE FROM gauge_calibrations WHERE gauge_id = $1::uuid`, g); e.exec(`DELETE FROM tickets WHERE title LIKE '%' || $1 || '%'`, e.number(g)) })
	body = e.serve("/gauges/{id}", e.h.GaugePage, e.req("GET", "/gauges/"+g+"?tab=calib", with, nil)).Body.String()
	if strings.Contains(body, `/gauges/`+g+`/ticket`) || !strings.Contains(body, `href="/tickets/`) {
		t.Error("nach dem Anlegen: Knopf weg, Verweis da")
	}
}

// Ohne Einsatzanlage zählt die Abteilung des Messmittels; das Ticket gehört genau zur genannten Kalibrierung.
func TestGaugeTicketDepartmentAndCalibrationID(t *testing.T) {
	e := newGaugeEnv(t)
	e.inRepoRoot()
	e.h.tickets = tickets.NewService(tickets.NewRepository(e.pool))
	gA := e.gauge("TicketD ", e.dA, "")
	gB := e.gauge("TicketD2 ", e.dA, "")
	e.setDue(gA, 100, 30)
	e.setDue(gB, 100, 30)
	t.Cleanup(func() {
		for _, g := range []string{gA, gB} {
			e.exec(`DELETE FROM gauge_calibrations WHERE gauge_id = $1::uuid`, g)
			e.exec(`DELETE FROM tickets WHERE title LIKE '%' || $1 || '%'`, e.number(g))
		}
	})
	// tickets.edit nur in B, gauges.calibrate in A: ohne Anlage zählt die Abteilung des Messmittels (A)
	wrong := e.person("gtd1", "gauges.view@"+e.dA, "gauges.calibrate@"+e.dA, "tickets.edit@"+e.dB)
	right := e.person("gtd2", "gauges.view@"+e.dA, "gauges.calibrate@"+e.dA, "tickets.edit@"+e.dA)
	noCal := e.person("gtd3", "gauges.view@"+e.dA, "tickets.edit@"+e.dA)
	bad := url.Values{"done_on": {gaugeToday().Format("2006-01-02")}, "result": {"out_of_tolerance"}}
	for _, g := range []string{gA, gB} {
		e.serve("/gauges/{id}/calibrate", e.h.GaugeCalibrateWeb, e.req("POST", "/gauges/"+g+"/calibrate", right, bad))
	}
	calA := e.id(`SELECT id::text FROM gauge_calibrations WHERE gauge_id = $1::uuid LIMIT 1`, gA)
	calB := e.id(`SELECT id::text FROM gauge_calibrations WHERE gauge_id = $1::uuid LIMIT 1`, gB)
	post := func(p, g, cal string) int {
		return e.serve("/gauges/{id}/ticket", e.h.GaugeTicketWeb, e.req("POST", "/gauges/"+g+"/ticket", p, url.Values{"calibration_id": {cal}})).Code
	}
	if c := post(wrong, gA, calA); c != http.StatusForbidden {
		t.Errorf("tickets.edit nur in fremder Abteilung: %d", c)
	}
	// Knopf: nicht ohne gauges.calibrate, nicht mit falscher Abteilung, mit passender ja
	btn := func(p string) bool {
		return strings.Contains(e.serve("/gauges/{id}", e.h.GaugePage, e.req("GET", "/gauges/"+gA+"?tab=calib", p, nil)).Body.String(), "/gauges/"+gA+"/ticket")
	}
	if btn(noCal) || btn(wrong) || !btn(right) {
		t.Errorf("Knopf: ohne calibrate=%v falsche Abteilung=%v passend=%v", btn(noCal), btn(wrong), btn(right))
	}
	if c := post(noCal, gA, calA); c != http.StatusForbidden {
		t.Errorf("ohne gauges.calibrate: %d", c)
	}
	// Kalibrierung eines anderen Messmittels und fehlende Kennung werden abgelehnt
	if c := post(right, gA, calB); c != http.StatusNotFound {
		t.Errorf("fremde Kalibrierung: %d", c)
	}
	if c := post(right, gA, ""); c != http.StatusBadRequest {
		t.Errorf("ohne Kalibrierung: %d", c)
	}
	if n := e.count(`SELECT COUNT(*) FROM gauge_calibrations WHERE ticket_id IS NOT NULL AND gauge_id IN ($1::uuid, $2::uuid)`, gA, gB); n != 0 {
		t.Fatalf("%d Verknüpfungen nach Ablehnungen", n)
	}
	post(right, gA, calA)
	if e.id(`SELECT COALESCE(ticket_id::text, '') FROM gauge_calibrations WHERE id = $1::uuid`, calA) == "" {
		t.Error("genannte Kalibrierung nicht verknüpft")
	}
	if e.id(`SELECT COALESCE(ticket_id::text, '') FROM gauge_calibrations WHERE id = $1::uuid`, calB) != "" {
		t.Error("fremde Kalibrierung verknüpft")
	}
}

func TestGaugeStoragePathHiddenAcrossDepartments(t *testing.T) {
	e := newGaugeEnv(t)
	e.inRepoRoot()
	node := e.id(`INSERT INTO storage_nodes (name, type, created_by, department_id)
		SELECT $1, (enum_range(NULL::storage_node_type))[1], (SELECT id FROM users LIMIT 1), $2::uuid RETURNING id::text`, "GeheimLager"+e.sfx, e.dB)
	t.Cleanup(func() { e.exec(`DELETE FROM storage_nodes WHERE id = $1::uuid`, node) })
	g := e.gauge("Lager ", e.dA, "")
	e.exec(`UPDATE gauges SET storage_node_id = $2::uuid WHERE id = $1::uuid`, g, node)
	v := e.person("gsv", "gauges.view@"+e.dA)
	w := e.serve("/gauges/{id}/brief", e.h.GaugeBrief, e.req("GET", "/gauges/"+g+"/brief", v, nil))
	if strings.Contains(w.Body.String(), "GeheimLager") {
		t.Error("Pfad eines Lagerorts in fremder Abteilung sichtbar")
	}
}

// Die Migration übernimmt Einzelrechte und persönliche Sperren und kürzt Nummern nie ab.
func TestGaugeMigrationUserRightsAndNumbers(t *testing.T) {
	e := newGaugeEnv(t)
	raw, err := os.ReadFile("../../migrations/269_gauges.up.sql")
	e.must(err)
	src := strings.ReplaceAll(string(raw), "\r\n", "\n")
	i := strings.Index(src, "INSERT INTO user_permissions")
	if i < 0 {
		t.Fatal("Einzelrechte fehlen in der Migration")
	}
	u := e.user("gmig", e.role, false)
	e.grant(u, "inventory.edit", e.dA, true)
	e.grant(u, "inventory.view", "", false) // persönliche Sperre
	_, err = e.pool.Exec(e.ctx, `DELETE FROM user_permissions WHERE user_id = $1::uuid AND permission_id IN (SELECT id FROM permissions WHERE key LIKE 'gauges.%')`, u)
	e.must(err)
	_, err = e.pool.Exec(e.ctx, src[i:])
	e.must(err)
	for _, k := range []string{"gauges.edit", "gauges.issue", "gauges.calibrate"} {
		if n := e.count(`SELECT COUNT(*) FROM user_permissions up JOIN permissions p ON p.id = up.permission_id AND p.key = $2
			WHERE up.user_id = $1::uuid AND up.granted AND up.department_id = $3::uuid`, u, k, e.dA); n != 1 {
			t.Errorf("%s nicht mit der Abteilung übernommen", k)
		}
	}
	if n := e.count(`SELECT COUNT(*) FROM user_permissions up JOIN permissions p ON p.id = up.permission_id AND p.key = 'gauges.view'
		WHERE up.user_id = $1::uuid AND NOT up.granted`, u); n != 1 {
		t.Error("persönliche Sperre nicht übernommen")
	}
	t.Cleanup(func() { e.exec(`DELETE FROM user_permissions WHERE user_id = $1::uuid`, u) })

	// Nummern: kein Abschneiden ab 100000
	e.exec(`SELECT setval('gauge_number_seq', GREATEST((SELECT last_value FROM gauge_number_seq), 99998))`)
	seen := map[string]bool{}
	for k := 0; k < 4; k++ {
		num := e.id(`SELECT gauge_next_number()`)
		if seen[num] {
			t.Errorf("Nummer %s doppelt", num)
		}
		seen[num] = true
		digits := num[3:]
		if len(digits) < 5 || (digits[0] == '0' && len(digits) > 5) {
			t.Errorf("Nummer %q", num)
		}
	}
}
