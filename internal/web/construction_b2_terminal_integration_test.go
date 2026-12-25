//go:build integration

// Projektmodus B2, Terminals, Leitstand und Easy-Modus: Anlagen im Bau verraten ohne Mitgliedschaft
// nichts und sind nicht änderbar. „niemand“ = Terminal ohne Karte, „Fremde“ = Karte mit allen
// Rechten ohne Mitgliedschaft, „Mitglied“ = Karte eines Projektmitglieds.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration ./internal/web -run TestConstructionB2Terminal
package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
)

type b2tEnv struct {
	*b5Env
	h             *Handler
	root          http.Handler
	term, termH   string // Anlagenterminal an der Linie (im Bau) bzw. an der Halle darüber
	nm, m         string // Fremde, Mitglied (beide alle Rechte)
	fault, secret string // Störung an der Presse und ihr Titel
}

func newB2TEnv(t *testing.T) *b2tEnv {
	e := &b2tEnv{b5Env: newB5Env(t)}
	alt := terminalTemplatePath
	terminalTemplatePath = "web/templates/terminal.gohtml"
	t.Cleanup(func() { terminalTemplatePath = alt })
	role := "b2t" + e.sfx
	all := func(uid string) string {
		e.exec(`INSERT INTO user_permissions (user_id, permission_id, granted, department_id)
			SELECT $1::uuid, id, true, NULL FROM permissions WHERE key <> $2 AND key NOT LIKE '%.admin'`, uid, permConstruction)
		return uid
	}
	e.nm, e.m = all(e.user("b2nm", role, false)), all(e.user("b2m", role, false))
	e.term, e.termH = all(e.user("b2tl", "terminal", true)), all(e.user("b2th", "terminal", true))
	e.exec(`UPDATE users SET terminal_infrastructure_id = $2::uuid WHERE id = $1::uuid`, e.term, e.linie)
	e.exec(`UPDATE users SET terminal_infrastructure_id = $2::uuid WHERE id = $1::uuid`, e.termH, e.halle)
	e.secret = "GEHEIM-Störung " + e.sfx
	e.fault = e.id(`INSERT INTO faults (title, description, status, infrastructure_id, created_by) VALUES ($1, '', 'detected'::fault_status, $2::uuid, $3::uuid) RETURNING id::text`,
		e.secret, e.presse, e.creator)
	t.Cleanup(func() {
		bg := context.Background()
		ids := []string{e.halle, e.linie, e.presse}
		for _, q := range []string{
			`DELETE FROM faults WHERE infrastructure_id = ANY($1::uuid[])`,
			`DELETE FROM tickets WHERE infrastructure_id = ANY($1::uuid[])`,
			`DELETE FROM work_sessions WHERE infrastructure_id = ANY($1::uuid[])`,
		} {
			_, _ = e.pool.Exec(bg, q, ids)
		}
		_, _ = e.pool.Exec(bg, `DELETE FROM terminal_card_sessions WHERE terminal_user_id = ANY($1::uuid[])`, []string{e.term, e.termH})
	})
	e.member(e.m)
	e.build()
	e.warm()
	app := newCovApp(t, e.b5Env)
	e.h = app.h
	e.h.forgetConstruction()
	r := chi.NewRouter()
	e.h.terminalRoutes(r)
	r.Post("/e/{id}/setup/start", e.h.EasySetupStartWeb)
	r.Post("/e/{id}/setup/finish", e.h.EasySetupFinishWeb)
	r.Post("/e/{id}/setup/add", e.h.EasySetupAddWeb)
	e.root = e.h.PermissionGateMiddleware(e.h.ConstructionWriteGuard(r))
	return e
}

// card: Karte am Terminal ("" = niemand).
func (e *b2tEnv) card(term, person string) {
	e.t.Helper()
	e.exec(`DELETE FROM terminal_card_sessions WHERE terminal_user_id = $1::uuid`, term)
	if person != "" {
		e.must(e.h.cardSessionStart(e.ctx, term, person))
	}
}

func (e *b2tEnv) do(method, term, path string, form url.Values) (int, string) {
	req := httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
	if method != http.MethodGet {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if path != "/terminal/stoerung" && path != "/terminal/ticket" { // sonst der Weg des Assistenten mit Einmal-Kennung
			req.Header.Set("Accept", "application/json")
		}
	}
	if term != "" {
		req.AddCookie(testDeviceCookie(e.h, term))
		req = withUser(req, &users.User{ID: term, Role: "terminal", IsSystemUser: true})
	}
	rec := httptest.NewRecorder()
	e.root.ServeHTTP(rec, req)
	return rec.Code, rec.Body.String() + rec.Header().Get("Location")
}

func (e *b2tEnv) count(q string, args ...any) int {
	e.t.Helper()
	var n int
	e.must(e.pool.QueryRow(e.ctx, q, args...).Scan(&n))
	return n
}

// lacks: die Antwort nennt nichts aus der Anlage im Bau.
func (e *b2tEnv) lacks(what, body string, words ...string) {
	e.t.Helper()
	for _, w := range words {
		if i := strings.Index(body, w); i >= 0 {
			e.t.Errorf("%s nennt %q: …%s…", what, w, body[max(0, i-80):min(len(body), i+len(w)+40)])
		}
	}
}

func TestConstructionB2TerminalEasySetup(t *testing.T) {
	e := newB2TEnv(t)
	run := e.id(`INSERT INTO setup_times (infrastructure_id, started_at, reason_id, origin, status, max_minutes, grace_minutes, created_by)
		VALUES ($1::uuid, now(), (SELECT id FROM setup_reasons ORDER BY sort LIMIT 1), 'manual', 'running', 120, 15, $2::uuid) RETURNING id::text`, e.presse, e.creator)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM setup_times WHERE infrastructure_id = $1::uuid`, e.presse)
	})
	for _, p := range []string{"start", "finish", "add"} {
		code, body := e.do("POST", "", "/e/"+e.presse+"/setup/"+p, url.Values{"note": {"x"}, "ago": {"60"}, "dur": {"10"}})
		if code != http.StatusForbidden {
			t.Errorf("Easy %s an Anlage im Bau: %d", p, code)
		}
		e.lacks("Easy "+p, body, "B5 Presse")
	}
	if n := e.count(`SELECT count(*) FROM setup_times WHERE infrastructure_id = $1::uuid`, e.presse); n != 1 {
		t.Errorf("Rüstzeiten: %d", n)
	}
	if n := e.count(`SELECT count(*) FROM setup_times WHERE id = $1::uuid AND status = 'running'`, run); n != 1 {
		t.Error("laufende Rüstzeit wurde beendet")
	}
}

// Terminal an der Anlage im Bau: „Im Bau“, keine Funktionen, keine Namen; Mitglied mit Karte sieht alles.
func TestConstructionB2TerminalPages(t *testing.T) {
	e := newB2TEnv(t)
	pages := []string{"/terminal", "/terminal/info", "/terminal/neu", "/terminal/stoerung", "/terminal/ticket", "/terminal/stillstand",
		"/terminal/rusten", "/terminal/vorgaenge", "/terminal/zeit", "/terminal/hmi", "/terminal/wartung", "/terminal/schichtplan", "/terminal/assistent/stoerung"}
	words := []string{"B5 Linie", "B5 Presse", e.secret}
	for who, card := range map[string]string{"niemand": "", "Fremde": e.nm} {
		for _, p := range pages {
			e.card(e.term, card)
			code, body := e.do("GET", e.term, p, nil)
			if code == 200 && !strings.Contains(body, "Im Bau") && !strings.Contains(body, "Anlage im Bau") {
				t.Errorf("%s %s: ohne „Im Bau“", who, p)
			}
			e.lacks(who+" "+p, body, words...)
		}
		e.card(e.term, card)
		code, body := e.do("GET", e.term, "/terminal/info.json", nil)
		if code != http.StatusForbidden {
			t.Errorf("%s info.json: %d", who, code)
		}
		e.lacks(who+" info.json", body, words...)
	}
	e.card(e.term, e.m)
	if code, body := e.do("GET", e.term, "/terminal/info", nil); code != 200 || !strings.Contains(body, e.secret) || !strings.Contains(body, "B5 Linie") {
		t.Errorf("Mitglied /terminal/info: %d, Titel %v, Name %v", code, strings.Contains(body, e.secret), strings.Contains(body, "B5 Linie"))
	}
}

// Terminal über der Anlage im Bau: der gesperrte Ast fehlt in Liste und Anlagenwahl.
func TestConstructionB2TerminalSubtree(t *testing.T) {
	e := newB2TEnv(t)
	words := []string{"B5 Linie", "B5 Presse", e.secret}
	for _, p := range []string{"/terminal/info", "/terminal/info.json", "/terminal/stoerung", "/terminal/stillstand", "/terminal/rusten",
		"/terminal/vorgaenge", "/terminal/zeit?arbeit=1", "/terminal/hmi", "/terminal/assistent/stoerung"} {
		for who, card := range map[string]string{"niemand": "", "Fremde": e.nm} {
			e.card(e.termH, card)
			_, body := e.do("GET", e.termH, p, nil)
			e.lacks(who+" "+p, body, words...)
		}
	}
	e.card(e.termH, e.m)
	if code, body := e.do("GET", e.termH, "/terminal/info.json", nil); code != 200 || !strings.Contains(body, e.secret) {
		t.Errorf("Mitglied info.json: %d %s", code, body)
	}
	if code, body := e.do("GET", e.termH, "/terminal/stoerung", nil); code != 200 || !strings.Contains(body, "B5 Linie") {
		t.Errorf("Mitglied Anlagenwahl: %d", code)
	}
}

func TestConstructionB2TerminalWrites(t *testing.T) {
	e := newB2TEnv(t)
	faults := func() int {
		return e.count(`SELECT count(*) FROM faults WHERE infrastructure_id = ANY($1::uuid[])`, []string{e.linie, e.presse})
	}
	report := func(infra string) url.Values {
		return url.Values{"infra": {infra}, "text": {"Meldung vom Terminal " + e.sfx}, "name": {"ab"}, "kind": {"mechanical"}, "state": {"running"}}
	}
	cases := []struct {
		name, term, path string
		form             url.Values
	}{
		{"Störung, Anlage des Terminals", e.term, "/terminal/stoerung", report("")},
		{"Ticket, Anlage des Terminals", e.term, "/terminal/ticket", report("")},
		{"Störung, Unteranlage", e.termH, "/terminal/stoerung", report(e.presse)},
		{"Stillstand", e.term, "/terminal/stillstand/start", url.Values{}},
		{"Stillstand Unteranlage", e.termH, "/terminal/stillstand/start", url.Values{"infra": {e.presse}}},
		{"Rüsten", e.term, "/terminal/rusten/start", url.Values{}},
		{"Rüsten nachtragen", e.termH, "/terminal/rusten/add", url.Values{"infra": {e.presse}, "ago": {"60"}, "dur": {"10"}}},
		{"Zeit auf Anlage", e.termH, "/terminal/zeit/arbeit/start", url.Values{"type": {"plant"}, "id": {e.presse}}},
		{"Zeit auf Vorgang", e.termH, "/terminal/zeit/arbeit/start", url.Values{"type": {"fault"}, "id": {e.fault}}},
		{"Vorgang warten", e.termH, "/terminal/vorgaenge/warten", url.Values{"type": {"fault"}, "id": {e.fault}, "wait": {"1d"}}},
		{"Vorgang beginnen", e.termH, "/terminal/vorgaenge/start", url.Values{"type": {"fault"}, "id": {e.fault}}},
	}
	for who, card := range map[string]string{"niemand": "", "Fremde": e.nm} {
		for _, c := range cases {
			e.card(c.term, card)
			n := faults()
			code, body := e.do("POST", c.term, c.path, c.form)
			if code < 400 {
				t.Errorf("%s %s: %d", who, c.name, code)
			}
			e.lacks(who+" "+c.name, body, "B5 Linie", "B5 Presse", e.secret)
			if faults() != n {
				t.Errorf("%s %s: Störung angelegt", who, c.name)
			}
		}
	}
	ids := []string{e.linie, e.presse}
	for _, q := range []string{
		`SELECT count(*) FROM tickets WHERE infrastructure_id = ANY($1::uuid[])`,
		`SELECT count(*) FROM setup_times WHERE infrastructure_id = ANY($1::uuid[])`,
		`SELECT count(*) FROM work_sessions WHERE infrastructure_id = ANY($1::uuid[])`,
		`SELECT count(*) FROM faults WHERE infrastructure_id = ANY($1::uuid[]) AND status::text <> 'detected'`,
	} {
		if n := e.count(q, ids); n != 0 {
			t.Errorf("%s: %d", q, n)
		}
	}
	// Mitglied mit Karte: auch mit mitgeschickter Anlage (Schreibnetz bewertet die Karte, nicht das Terminal)
	for _, c := range []struct{ term, infra string }{{e.term, e.linie}, {e.termH, e.presse}} {
		e.card(c.term, e.m)
		n := faults()
		if code, body := e.do("POST", c.term, "/terminal/stoerung", report(c.infra)); code >= 400 || faults() != n+1 {
			t.Errorf("Mitglied Störung %q: %d %s", c.infra, code, body)
		}
	}
	e.card(e.termH, e.m)
	if code, body := e.do("POST", e.termH, "/terminal/vorgaenge/warten", url.Values{"type": {"fault"}, "id": {e.fault}, "wait": {"1d"}}); code >= 400 {
		t.Errorf("Mitglied warten: %d %s", code, body)
	}
}

func TestConstructionB2TerminalRights(t *testing.T) {
	e := newB2TEnv(t)
	r := httptest.NewRequest("GET", "/terminal/info", nil)
	r.AddCookie(testDeviceCookie(e.h, e.termH))
	r = withUser(r, &users.User{ID: e.termH, Role: "terminal", IsSystemUser: true})
	nm := &users.User{ID: e.nm, Role: users.Role("b2t" + e.sfx)}
	m := &users.User{ID: e.m, Role: users.Role("b2t" + e.sfx)}
	e.card(e.termH, "")
	if e.h.cardPersonCan(e.ctx, nm, "faults.view", "fault", e.fault) || !e.h.cardPersonCan(e.ctx, m, "faults.view", "fault", e.fault) {
		t.Error("cardPersonCan")
	}
	if e.h.terminalRoleCan(r, e.termH, "faults.view", e.presse) || e.h.terminalFreeCan(r, e.termH, "faults.view", e.presse) {
		t.Error("Terminal-Rolle ohne Karte darf an der Anlage im Bau")
	}
	if f, ti := e.h.terminalPerms(r, e.termH, "terminal", e.linie); f || ti {
		t.Error("terminalPerms")
	}
	if !e.h.zeitMayWait(e.ctx, m, zeitAskItem{Type: "fault", ID: e.fault}) || e.h.zeitMayWait(e.ctx, nm, zeitAskItem{Type: "fault", ID: e.fault}) {
		t.Error("zeitMayWait")
	}
	tree := terminalPlantTree{Nodes: map[string]terminalNode{}}
	for _, c := range []struct{ typ, ref, infra string }{{"plant", e.presse, e.presse}, {"fault", e.fault, e.presse}, {"fault", e.fault, ""}} {
		if got := e.h.zeitWhatFor(e.ctx, nil, tree, c.typ, c.ref, e.secret, c.infra); got != constructionNeutralName {
			t.Errorf("laufende Arbeit %s ohne Person: %q", c.typ, got)
		}
		if got := e.h.zeitWhatFor(e.ctx, m, tree, c.typ, c.ref, e.secret, c.infra); !strings.Contains(got, e.secret) {
			t.Errorf("laufende Arbeit %s Mitglied: %q", c.typ, got)
		}
	}
}

func TestConstructionB2TerminalHMIAndSensors(t *testing.T) {
	e := newB2TEnv(t)
	hmiName := "GEHEIM-HMI " + e.sfx
	hmi := e.id(`INSERT INTO infrastructure_hmis (infrastructure_id, name, host, port, terminal_view) VALUES ($1::uuid, $2, '10.0.0.9', 80, 'everyone') RETURNING id::text`, e.presse, hmiName)
	conn := e.id(`INSERT INTO import_export_connections (direction, kind, name, config, enabled) VALUES ('import', 'mqtt', $1, '{}', true) RETURNING id::text`, "B2-Conn "+e.sfx)
	slug := "b2-esp-" + e.sfx
	e.exec(`INSERT INTO esppdh_devices (slug, name, infrastructure_id, connection_id, board_key, mqtt_password_enc) VALUES ($1, $1, $2::uuid, $3::uuid, 'esp32dev', 'x')`, slug, e.presse, conn)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM infrastructure_hmis WHERE id = $1::uuid`, hmi)
		_, _ = e.pool.Exec(bg, `DELETE FROM esppdh_devices WHERE connection_id = $1::uuid`, conn)
		_, _ = e.pool.Exec(bg, `DELETE FROM import_export_connections WHERE id = $1::uuid`, conn)
	})
	for who, card := range map[string]string{"niemand": "", "Fremde": e.nm} {
		e.card(e.termH, card)
		_, list := e.do("GET", e.termH, "/terminal/hmi", nil)
		e.lacks(who+" HMI-Liste", list, hmiName, "B5 Presse")
		code, view := e.do("GET", e.termH, "/terminal/hmi/"+e.presse+"/"+hmi, nil)
		if code == 200 {
			t.Errorf("%s HMI-Ansicht: %d", who, code)
		}
		e.lacks(who+" HMI-Ansicht", view, hmiName)
		_, sens := e.do("GET", e.termH, "/terminal/sensors.json", nil)
		e.lacks(who+" Sensoren", sens, slug)
	}
	e.card(e.termH, e.m)
	if _, list := e.do("GET", e.termH, "/terminal/hmi", nil); !strings.Contains(list, hmiName) {
		t.Error("Mitglied sieht das HMI nicht")
	}
	if _, sens := e.do("GET", e.termH, "/terminal/sensors.json", nil); !strings.Contains(sens, slug) {
		t.Errorf("Mitglied Sensoren: %s", sens)
	}
}

// Folien: Terminal und Schoner sind keine Person, auch wenn ihr Benutzer alle Rechte hat.
func TestConstructionB2TerminalSlides(t *testing.T) {
	e := newB2TEnv(t)
	now := time.Now()
	task := "GEHEIM-Aufgabe " + e.sfx
	proj := "GEHEIM-Projekt " + e.sfx
	maint := "GEHEIM-Wartung " + e.sfx
	plan := "GEHEIM-Plan " + e.sfx
	e.exec(`INSERT INTO tasks (title, status, infrastructure_id, due_date, created_by) VALUES ($1, 'open', $2::uuid, CURRENT_DATE, $3::uuid)`, task, e.presse, e.creator)
	e.exec(`INSERT INTO projects (name, infrastructure_id, start_date, end_date, status, created_by) VALUES ($1, $2::uuid, CURRENT_DATE, CURRENT_DATE + 5, 'active', $3::uuid)`, proj, e.presse, e.creator)
	e.exec(`INSERT INTO maintenance_tasks (title, status, infrastructure_id, due_date, created_by) VALUES ($1, 'open', $2::uuid, now(), $3::uuid)`, maint, e.presse, e.creator)
	mp := e.id(`INSERT INTO maintenance_plans (name, infrastructure_id, created_by) VALUES ($1, $2::uuid, $3::uuid) RETURNING id::text`, plan, e.presse, e.creator)
	e.exec(`INSERT INTO maintenance_visits (plan_id, calc_day, day, state) VALUES ($1::uuid, CURRENT_DATE + 1, CURRENT_DATE + 1, 'planned')`, mp)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM tasks WHERE title = $1`, task)
		_, _ = e.pool.Exec(bg, `DELETE FROM projects WHERE name = $1`, proj)
		_, _ = e.pool.Exec(bg, `DELETE FROM maintenance_tasks WHERE title = $1`, maint)
		_, _ = e.pool.Exec(bg, `DELETE FROM maintenance_plans WHERE id = $1::uuid`, mp)
	})
	gi, err := e.h.loadGlobalInfra(e.ctx)
	e.must(err)
	set := map[string]bool{e.presse: true, e.halle: true}
	wall := slideViewer{UserID: e.termH, Role: "terminal"}
	if got := e.h.terminalPermittedInfra(gi, wall, "faults.view", set); len(got) != 1 || got[0] != e.halle {
		t.Errorf("Folien-Anlagen am Terminal: %v", got)
	}
	member := slideViewer{UserID: e.m, Role: "b2t" + e.sfx, Person: true}
	if got := e.h.terminalPermittedInfra(gi, member, "faults.view", set); len(got) != 2 {
		t.Errorf("Folien-Anlagen für das Mitglied: %v", got)
	}

	rows := func(v slideViewer) string {
		var out []string
		today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)
		sc := planScope{Lock: lockScope(e.h.viewerSight(e.ctx, v)), Depts: []string{e.deptA}}
		tasks, _, _, err := e.h.taskRows(e.ctx, today, today.AddDate(0, 0, 7), sc)
		e.must(err)
		for _, x := range tasks {
			out = append(out, x.Item.Title)
		}
		bars, _, err := e.h.projectBars(e.ctx, today, today.AddDate(0, 0, 30), false, sc)
		e.must(err)
		for _, b := range bars {
			out = append(out, b.Name)
		}
		e.must(e.h.planMaintRows(e.ctx, today, today.AddDate(0, 0, 7), now, sc.Depts, false, sc.Lock, func(_, _, _, _, item string) { out = append(out, item) }))
		return strings.Join(out, "|")
	}
	got := rows(wall)
	e.lacks("Folien am Terminal", got, task, proj, maint, plan, "B5 Presse")
	for _, w := range []string{task, proj, maint, plan} {
		if !strings.Contains(rows(member), w) {
			t.Errorf("Mitglied-Vorschau ohne %q", w)
		}
	}
	sc, err := e.h.planSlideScope(e.ctx, wall, "tasks.view", nil)
	e.must(err)
	if len(sc.Lock.Blocked) == 0 {
		t.Error("planSlideScope ohne Bau-Sperre")
	}

	s := terminalSlide{Kind: slideKindVorgaenge, Title: "B2 " + e.sfx, ShowFaults: true, Active: true, InfraIDs: []string{e.presse}}
	e.must(e.h.saveTerminalSlide(e.ctx, &s))
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM terminal_slides WHERE id = $1::uuid`, s.ID) })
	if ok, err := e.h.vorgangAllowed(e.ctx, e.termH, "fault", e.presse); ok || err != nil {
		t.Errorf("Vorgang aus Folie an Anlage im Bau: %v %v", ok, err)
	}
	for _, c := range []struct {
		uid  string
		sees bool
	}{{e.nm, false}, {e.m, true}} {
		r := chi.NewRouter()
		r.Get("/terminal-slides/{id}", e.h.TerminalSlideEditPage)
		req := withUser(httptest.NewRequest("GET", "/terminal-slides/"+s.ID, nil), &users.User{ID: c.uid, Role: users.Role("b2t" + e.sfx)})
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != 200 || strings.Contains(rec.Body.String(), "B5 Presse") != c.sees {
			t.Errorf("Folienseite (Mitglied %v): %d, Name %v", c.sees, rec.Code, strings.Contains(rec.Body.String(), "B5 Presse"))
		}
	}
}

func TestConstructionB2TerminalGuestCalendar(t *testing.T) {
	e := newB2TEnv(t)
	plan, proj := "GEHEIM-Plan "+e.sfx, "GEHEIM-Projekt "+e.sfx
	day := time.Now().AddDate(0, 0, 3)
	mp := e.id(`INSERT INTO maintenance_plans (name, infrastructure_id, created_by) VALUES ($1, $2::uuid, $3::uuid) RETURNING id::text`, plan, e.presse, e.creator)
	e.exec(`INSERT INTO maintenance_visits (plan_id, calc_day, day, state) VALUES ($1::uuid, $2::date, $2::date, 'planned')`, mp, day.Format(dayISO))
	e.exec(`INSERT INTO projects (name, infrastructure_id, start_date, end_date, status, created_by) VALUES ($1, $2::uuid, CURRENT_DATE, CURRENT_DATE + 9, 'active', $3::uuid)`, proj, e.presse, e.creator)
	slug := "b2cal" + e.sfx
	board := e.id(`INSERT INTO leitstaende (slug, name, department_id, types) VALUES ($1, $1, $2::uuid, 'maintenance,project') RETURNING id::text`, slug, e.deptA)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM leitstaende WHERE id = $1::uuid`, board)
		_, _ = e.pool.Exec(bg, `DELETE FROM maintenance_plans WHERE id = $1::uuid`, mp)
		_, _ = e.pool.Exec(bg, `DELETE FROM projects WHERE name = $1`, proj)
	})
	r := httptest.NewRequest(http.MethodGet, "/global/calendar?b="+slug+"&days=14", nil)
	cal := e.h.buildCalendar(r, e.h.boardBySlug(r, slug))
	for _, row := range cal.ProjectRows {
		if row.Name == proj {
			t.Error("Gast sieht das Projekt an der Anlage im Bau")
		}
	}
	for name := range planChips(cal) {
		e.lacks("Gastkalender", name, plan, "B5 Presse")
	}
	for _, chips := range planChips(cal) {
		for _, c := range chips {
			e.lacks("Gastkalender", c.Title+" "+c.Tip, plan, "B5 Presse")
		}
	}
}
