//go:build integration

package web

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
	"pdh/internal/modules/faults"
	"pdh/internal/modules/tickets"
)

// Terminal-Assistent, Muster: Seite und Leseroute mit einer Test-Definition „probe“ (sie steht nicht in terminalWizardDefs, sondern nur in diesem Test).
func TestTerminalWizardFrame(t *testing.T) {
	e := newATEnv(t)
	plant := e.infra("WZAnlage", "", "")
	sub := e.infra("WZUnter", "", plant)
	sub2 := e.infra("WZUnter2", "", sub)
	hidden := e.infra("WZVersteckt", "", plant)
	inactive := e.infra("WZInaktiv", "", plant)
	underInactive := e.infra("WZUnterInaktiv", "", inactive)
	denied := e.infra("WZGesperrt", "", plant)
	foreign := e.infra("WZFremd", "", "")
	leaf := e.infra("WZBlatt", "", "")
	e.exec(`UPDATE infrastructure SET hidden_at = NOW() WHERE id = $1::uuid`, hidden)
	e.exec(`UPDATE infrastructure SET active = false WHERE id = $1::uuid`, inactive)
	term := e.user("wzterm", "terminal", true)
	termLeaf := e.user("wzleaf", "terminal", true)
	termGlobal := e.user("wzglob", "terminal", true)
	termNone := e.user("wznone", "terminal", true)
	normal := e.user("wznormal", "admin", false)
	e.exec(`UPDATE users SET terminal_infrastructure_id = $2::uuid WHERE id = $1::uuid`, term, plant)
	e.exec(`UPDATE users SET terminal_infrastructure_id = $2::uuid WHERE id = $1::uuid`, termLeaf, leaf)
	e.exec(`UPDATE users SET terminal_infrastructure_id = $2::uuid WHERE id = $1::uuid`, termGlobal, plant)
	e.warm()
	h := &Handler{db: e.pool, rbac: e.rb, users: users.NewService(users.NewRepository(e.pool), "test-secret", 1), jwtSecret: "test-geheim", tmpl: loadTestTemplates(t)}
	e.must(h.saveTerminalGlobalScreen(e.ctx, termGlobal, true))
	terminalTemplatePath = "../../web/templates/terminal.gohtml"

	for _, d := range terminalWizardDefs {
		if d.Fn == "probe" {
			t.Fatal("terminalWizardDefs enthält die Testfunktion probe")
		}
	}
	def := terminalWizardDef{
		Fn: "probe", Switch: "stoerung", Title: "Probe",
		Actor: func(h *Handler, r *http.Request, uid, infra string) setupActor {
			return setupActor{ID: uid, Can: infra != denied && infra != foreign}
		},
		Plant: func(h *Handler, r *http.Request, uid, infra string) map[string]any {
			return map[string]any{"echo": infra}
		},
	}
	r := chi.NewRouter()
	h.terminalRoutes(r) // wie im Betrieb: ohne Einträge keine Wizard-Route
	probe := chi.NewRouter()
	probe.Get("/terminal/assistent/probe", h.terminalFnRoute("stoerung", h.TerminalWizardPage(def)))
	probe.Get("/terminal/assistent/probe/anlage", h.terminalFnRoute("stoerung", h.TerminalWizardPlant(def)))

	do := func(rt http.Handler, uid, target string, device bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", target, nil)
		if device {
			req.AddCookie(testDeviceCookie(h, uid))
		}
		req = req.WithContext(context.WithValue(req.Context(), "user", &users.User{ID: uid, Role: users.Role("terminal"), IsSystemUser: uid != normal}))
		rec := httptest.NewRecorder()
		rt.ServeHTTP(rec, req)
		return rec
	}
	data := func(rec *httptest.ResponseRecorder) terminalWizData {
		t.Helper()
		if rec.Code != 200 {
			t.Fatalf("Seite: %d %s", rec.Code, rec.Body.String())
		}
		m := regexp.MustCompile(`(?s)<script type="application/json" id="tw-data">(.*?)</script>`).FindStringSubmatch(rec.Body.String())
		if m == nil {
			t.Fatalf("tw-data fehlt: %.500s", rec.Body.String())
		}
		var d terminalWizData
		if err := json.Unmarshal([]byte(m[1]), &d); err != nil {
			t.Fatal(err)
		}
		return d
	}

	// ohne Eintrag keine Route
	if rec := do(r, term, "/terminal/assistent/probe", true); rec.Code != 404 {
		t.Errorf("Route ohne Eintrag: %d", rec.Code)
	}
	if rec := do(r, term, "/terminal/terminal-wizard.js", true); rec.Code != 200 || rec.Header().Get("Content-Type") != "text/javascript; charset=utf-8" {
		t.Errorf("Skript: %d %s", rec.Code, rec.Header().Get("Content-Type"))
	}

	// Knoten: nur sichtbare, aktive, von der Wurzel erreichbare Anlagen
	d := data(do(probe, term, "/terminal/assistent/probe", true))
	got := map[string]string{}
	for _, n := range d.Nodes {
		got[n.ID] = n.Parent
	}
	want := map[string]string{plant: "", sub: plant, sub2: sub, denied: plant}
	if len(got) != len(want) {
		t.Errorf("Knoten: %v – erwartet: %v", got, want)
	}
	for id, parent := range want {
		if p, ok := got[id]; !ok || p != parent {
			t.Errorf("Knoten %s: Eltern %q (da: %v), erwartet %q", id, p, ok, parent)
		}
	}
	for _, bad := range []string{hidden, inactive, underInactive, foreign, leaf} {
		if _, ok := got[bad]; ok {
			t.Errorf("Knoten %s darf nicht dabei sein", bad)
		}
	}
	if d.Root != plant || d.Fn != "probe" || d.Title != "Probe" || d.Pick != "" || d.Home != "/terminal/info" || d.Back != "/terminal/neu" || !d.Device {
		t.Errorf("Anfangsdaten: %+v", d)
	}
	if d.Nodes[0].ID != plant {
		t.Error("Wurzel nicht zuerst")
	}

	// Terminal-Anlage ohne Unteranlagen: pick = Wurzel
	if d := data(do(probe, termLeaf, "/terminal/assistent/probe", true)); d.Pick != leaf || len(d.Nodes) != 1 {
		t.Errorf("Anlage ohne Unteranlagen: %+v", d)
	}

	// globales Terminal und Terminal ohne Anlage, Browser ohne Gerätesitzung, normaler Benutzer
	for _, c := range []struct {
		name, uid string
		device    bool
		code      int
	}{{"global", termGlobal, true, 404}, {"ohne Anlage", termNone, true, 404}, {"normaler Benutzer", normal, false, 403}} {
		for _, target := range []string{"/terminal/assistent/probe", "/terminal/assistent/probe/anlage?infra=" + plant} {
			if rec := do(probe, c.uid, target, c.device); rec.Code != c.code {
				t.Errorf("%s %s: %d (erwartet %d)", c.name, target, rec.Code, c.code)
			}
		}
	}

	// Leseroute
	rec := do(probe, term, "/terminal/assistent/probe/anlage?infra="+foreign, true)
	var rep terminalWizReply
	_ = json.Unmarshal(rec.Body.Bytes(), &rep)
	if rec.Code != 404 || rep.Step != "wo" || rep.Error == "" || rec.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("fremde Anlage: %d %s", rec.Code, rec.Body.String())
	}
	if rec := do(probe, term, "/terminal/assistent/probe/anlage", true); rec.Code != 404 {
		t.Errorf("ohne infra: %d", rec.Code)
	}
	rec = do(probe, term, "/terminal/assistent/probe/anlage?infra="+sub2, true)
	var ok map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &ok)
	if rec.Code != 200 || ok["can"] != true || ok["echo"] != sub2 || len(ok) != 2 {
		t.Errorf("erlaubt: %d %s", rec.Code, rec.Body.String())
	}
	rec = do(probe, term, "/terminal/assistent/probe/anlage?infra="+denied, true)
	var no map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &no)
	if rec.Code != 200 || no["can"] != false || len(no) != 1 {
		t.Errorf("ohne Recht: %d %s", rec.Code, rec.Body.String())
	}

	// Seite ohne Recht an der Terminal-Anlage selbst: Hinweis statt Assistent
	deniedDef := def
	deniedDef.Actor = func(h *Handler, r *http.Request, uid, infra string) setupActor { return setupActor{ID: uid} }
	pd := chi.NewRouter()
	pd.Get("/terminal/assistent/probe", h.TerminalWizardPage(deniedDef))
	if b := do(pd, term, "/terminal/assistent/probe", true).Body.String(); !regexp.MustCompile(`Keine Berechtigung`).MatchString(b) || regexp.MustCompile(`id="tw-data"`).MatchString(b) {
		t.Error("ohne Recht: Assistent statt Hinweis")
	}
}

// Störung melden und Ticket erstellen als Assistent (Aufgaben 3 und 4): Seite, Leseroute, JSON-Schreibweg mit
// Einmal-Kennung und Person – für beide Arten derselbe Ablauf (terminalWizReportCase).
func TestTerminalWizardFault(t *testing.T)  { terminalWizReportCase(t, "fault") }
func TestTerminalWizardTicket(t *testing.T) { terminalWizReportCase(t, "ticket") }

func terminalWizReportCase(t *testing.T, typ string) {
	fn, table, perm, other := "stoerung", "faults", "faults.edit", "ticket"
	pageTitle, doneMsg, redirect, preset, presetKind := "Störung melden", "Störung gemeldet – danke.", "done=fault", "Lager klemmt TWF", "mechanical"
	if typ == "ticket" {
		fn, table, perm, other = "ticket", "tickets", "tickets.edit", "fault"
		pageTitle, doneMsg, redirect, preset, presetKind = "Ticket erstellen", "Ticket erstellt – danke.", "done=ticket", "Ersatzteil fehlt TWF", ""
	}
	e := newATEnv(t)
	dRoot, dSub := e.dept("TWFWurzel"), e.dept("TWFUnter")
	plant := e.infra("TWFAnlage", dRoot, "")
	sub := e.infra("TWFUnter", dSub, plant)
	foreign := e.infra("TWFFremd", "", "")
	term := e.user("twfterm", "terminal", true)
	anna := e.user("twfanna", "terminal", false)
	bert := e.user("twfbert", "terminal", false)
	e.exec(`UPDATE users SET first_name = 'Anna', last_name = 'Alt' WHERE id = $1::uuid`, anna)
	e.exec(`UPDATE users SET first_name = 'Bert', last_name = 'Bau' WHERE id = $1::uuid`, bert)
	e.exec(`UPDATE users SET terminal_infrastructure_id = $2::uuid WHERE id = $1::uuid`, term, plant)
	e.warm()
	t.Cleanup(func() {
		bg := context.Background()
		e.pool.Exec(bg, `DELETE FROM terminal_card_sessions WHERE terminal_user_id = $1::uuid`, term)
		e.pool.Exec(bg, `DELETE FROM record_history WHERE created_by = ANY($1::uuid[])`, []string{term, anna, bert})
		e.pool.Exec(bg, `DELETE FROM `+table+` WHERE infrastructure_id = ANY($1::uuid[])`, []string{plant, sub, foreign})
		e.pool.Exec(bg, `DELETE FROM request_once WHERE user_id = $1::uuid`, term)
	})
	var textID, ticketText string
	e.must(e.pool.QueryRow(e.ctx, `INSERT INTO easy_report_texts (text, report_type, kind, sort) VALUES ($1, $2, $3, 9999) RETURNING id::text`, preset, typ, presetKind).Scan(&textID))
	e.must(e.pool.QueryRow(e.ctx, `INSERT INTO easy_report_texts (text, report_type, kind, sort) VALUES ('Nur andere Art TWF', $1, '', 9999) RETURNING id::text`, other).Scan(&ticketText))
	e.exec(`INSERT INTO infra_easy_texts (infrastructure_id, text_id) VALUES ($1::uuid, $2::uuid), ($1::uuid, $3::uuid)`, sub, textID, ticketText)
	t.Cleanup(func() {
		e.pool.Exec(context.Background(), `DELETE FROM easy_report_texts WHERE id = ANY($1::uuid[])`, []string{textID, ticketText})
	})
	h := &Handler{db: e.pool, rbac: e.rb, users: users.NewService(users.NewRepository(e.pool), "test-secret", 1), jwtSecret: "test-geheim", tmpl: loadTestTemplates(t),
		faults: faults.NewService(faults.NewRepository(e.pool), nil), tickets: tickets.NewService(tickets.NewRepository(e.pool))}
	terminalTemplatePath = "../../web/templates/terminal.gohtml"
	r := chi.NewRouter()
	h.terminalRoutes(r)
	tu := &users.User{ID: term, Role: users.Role("terminal"), IsSystemUser: true}
	send := func(req *http.Request, device bool) *httptest.ResponseRecorder {
		if device {
			req.AddCookie(testDeviceCookie(h, term))
		}
		req = req.WithContext(context.WithValue(req.Context(), "user", tu))
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec
	}
	get := func(target string) *httptest.ResponseRecorder {
		return send(httptest.NewRequest("GET", target, nil), true)
	}
	// post: immer multipart wie das Skript; json = mit Accept: application/json
	post := func(fields map[string]string, asJSON, device bool) *httptest.ResponseRecorder {
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		for k, v := range fields {
			_ = mw.WriteField(k, v)
		}
		_ = mw.Close()
		req := httptest.NewRequest("POST", "/terminal/"+fn, &body)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		if asJSON {
			req.Header.Set("Accept", "application/json")
		}
		return send(req, device)
	}
	form := func(extra map[string]string) map[string]string {
		f := map[string]string{"infra": sub, "text_id": "", "text": "Förderband steht still", "kind": "mechanical", "state": "stopped", "name": "MK7", "tw_person": ""}
		for k, v := range extra {
			f[k] = v
		}
		return f
	}
	reply := func(rec *httptest.ResponseRecorder) terminalWizReply {
		t.Helper()
		var rep terminalWizReply
		if err := json.Unmarshal(rec.Body.Bytes(), &rep); err != nil {
			t.Fatalf("keine JSON-Antwort (%d): %s", rec.Code, rec.Body.String())
		}
		return rep
	}
	count := func() int {
		var n int
		e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM `+table+` WHERE infrastructure_id = ANY($1::uuid[])`, []string{plant, sub, foreign}).Scan(&n))
		return n
	}
	plantData := func(id string) map[string]any {
		t.Helper()
		rec := get("/terminal/assistent/" + fn + "/anlage?infra=" + id)
		var m map[string]any
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &m) != nil {
			t.Fatalf("Leseroute %s: %d %s", id, rec.Code, rec.Body.String())
		}
		return m
	}

	// Seite mit Baum
	page := get("/terminal/assistent/" + fn)
	m := regexp.MustCompile(`(?s)<script type="application/json" id="tw-data">(.*?)</script>`).FindStringSubmatch(page.Body.String())
	if page.Code != 200 || m == nil {
		t.Fatalf("Seite: %d %.500s", page.Code, page.Body.String())
	}
	var d terminalWizData
	e.must(json.Unmarshal([]byte(m[1]), &d))
	if d.Fn != fn || d.Title != pageTitle || d.Root != plant || len(d.Nodes) != 2 || d.Pick != "" {
		t.Errorf("Anfangsdaten: %+v", d)
	}
	// Leseroute: Meldetext nur an der Unteranlage, nur Texte dieser Art
	if pd := plantData(sub); pd["can"] != true || fmt.Sprint(pd["texts"]) != fmt.Sprintf("[map[id:%s kind:%s label:%s]]", textID, presetKind, preset) {
		t.Errorf("Leseroute Unteranlage: %v", pd)
	}
	if pd := plantData(plant); pd["can"] != true || fmt.Sprint(pd["texts"]) != "[]" {
		t.Errorf("Leseroute Terminal-Anlage: %v", pd)
	}

	// gemeldet, ohne Karte: Terminal-Benutzer mit Kürzel in der Beschreibung
	rec := post(form(map[string]string{"once": "a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1", "text_id": textID, "text": ""}), true, true)
	if rep := reply(rec); rec.Code != 200 || !rep.OK || rep.Message != doneMsg || rep.Again {
		t.Fatalf("gemeldet: %d %+v", rec.Code, rep)
	}
	var by, desc, title string
	e.must(e.pool.QueryRow(e.ctx, `SELECT created_by::text, description, title FROM `+table+` WHERE infrastructure_id = $1::uuid`, sub).Scan(&by, &desc, &title))
	if by != term || !strings.Contains(desc, "MK7") || title != preset {
		t.Errorf("%s: Ersteller %s (erwartet %s), Titel %q, Beschreibung %q", typ, by, term, title, desc)
	}
	var origin string
	e.must(e.pool.QueryRow(e.ctx, `SELECT origin FROM `+table+` WHERE infrastructure_id = $1::uuid`, sub).Scan(&origin))
	if origin != "terminal" {
		t.Errorf("%s: Herkunft %q, erwartet \"terminal\"", typ, origin)
	}
	// dieselbe Kennung zweimal: eine Störung, zweite Antwort again
	rec = post(form(map[string]string{"once": "a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1", "text_id": textID, "text": ""}), true, true)
	if rep := reply(rec); rec.Code != 200 || !rep.OK || !rep.Again || count() != 1 {
		t.Errorf("Wiederholung: %d %+v, %d Einträge", rec.Code, rep, count())
	}
	// dieselbe Kennung an einer anderen Anlage: fremd (409), nie „schon gemeldet“ für die erste Anlage, nichts angelegt (F3)
	rec = post(form(map[string]string{"once": "a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1", "infra": plant}), true, true)
	if rep := reply(rec); rec.Code != 409 || rep.OK || rep.Again || rep.Step != "pruefen" || count() != 1 {
		t.Errorf("gleiche Kennung, andere Anlage: %d %+v, %d Einträge", rec.Code, rep, count())
	}
	// ohne oder mit ungültiger Kennung: 400, nichts angelegt – auch zweimal nicht (F2)
	for _, f := range []map[string]string{form(nil), form(nil), form(map[string]string{"once": "kein-hex"})} {
		rec = post(f, true, true)
		if rep := reply(rec); rec.Code != 400 || rep.OK || rep.Error != terminalOnceMissing || count() != 1 {
			t.Errorf("ohne gültige Kennung: %d %+v, %d Einträge", rec.Code, rep, count())
		}
	}

	// Ablehnungen: nichts angelegt
	before := count()
	for i, c := range []struct {
		what   string
		fields map[string]string
		device bool
		status int
		step   string
		text   string
		reload bool
	}{
		{"2 Zeichen ohne Meldetext", form(map[string]string{"text": "ab"}), true, 422, "text", terminalReportNotices["input"], false},
		{"ohne Art", form(map[string]string{"kind": ""}), true, 422, "art", terminalReportNotices["input"], false},
		{"ohne Zustand", form(map[string]string{"state": "x"}), true, 422, "zustand", terminalReportNotices["input"], false},
		{"fremde Anlage", form(map[string]string{"infra": foreign}), true, 422, "wo", "Diese Anlage gibt es an diesem Terminal nicht.", false},
		{"keine Anlage", form(map[string]string{"infra": ""}), true, 422, "wo", terminalReportNotices["plant"], false},
		{"Ticket-Meldetext", form(map[string]string{"text_id": ticketText}), true, 422, "was", "Diesen Meldetext gibt es an dieser Anlage nicht (mehr).", true},
		{"Meldetext an der Terminal-Anlage", form(map[string]string{"infra": plant, "text_id": textID}), true, 422, "was", "Diesen Meldetext gibt es an dieser Anlage nicht (mehr).", true},
		{"ohne Gerätesitzung", form(nil), false, 403, "pruefen", "Diese Seite ist nur für das Terminal selbst bestimmt.", false},
		{"angezeigte Person, keine Karte", form(map[string]string{"tw_person": "Anna Alt", "once": "f6f6f6f6f6f6f6f6f6f6f6f6f6f6f6f6"}), true, 409, "pruefen", terminalWizPersonGone, false},
	} {
		if c.fields["once"] == "" { // die Kennung prüft der Server vor allen Fachprüfungen (G4): hier geht es um diese
			c.fields["once"] = fmt.Sprintf("c%031x", i)
		}
		rec := post(c.fields, true, c.device)
		rep := reply(rec)
		if rec.Code != c.status || rep.Step != c.step || rep.Error != c.text || rep.Reload != c.reload || rep.OK {
			t.Errorf("%s: %d %+v", c.what, rec.Code, rep)
		}
	}
	if count() != before {
		t.Errorf("Ablehnungen haben %d Einträge angelegt", count()-before)
	}
	// Bremse: 429 am Schritt Prüfen
	terminalLimit.mu.Lock()
	for i := 0; i < 30; i++ {
		terminalLimit.hits["asset:"+sub] = append(terminalLimit.hits["asset:"+sub], time.Now())
	}
	terminalLimit.mu.Unlock()
	rec = post(form(map[string]string{"once": "f7f7f7f7f7f7f7f7f7f7f7f7f7f7f7f7"}), true, true)
	if rep := reply(rec); rec.Code != 429 || rep.Step != "pruefen" || rep.Error != terminalReportNotices["rate"] || count() != before {
		t.Errorf("Bremse: %d %+v", rec.Code, rep)
	}
	terminalLimit.mu.Lock()
	delete(terminalLimit.hits, "asset:"+sub)
	terminalLimit.mu.Unlock()

	// zu große Fotos (Körper über der Grenze): 413 mit dem einen Text am Schritt Foto, nichts angelegt, die Kennung bleibt frei
	var bigBody bytes.Buffer
	bmw := multipart.NewWriter(&bigBody)
	onceBig := "e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5"
	for k, v := range form(map[string]string{"once": onceBig}) {
		_ = bmw.WriteField(k, v)
	}
	bw, _ := bmw.CreateFormFile("files", "foto1.jpg")
	_, _ = bw.Write(make([]byte, terminalFormMax+1024))
	_ = bmw.Close()
	bigReq := httptest.NewRequest("POST", "/terminal/"+fn, &bigBody)
	bigReq.Header.Set("Content-Type", bmw.FormDataContentType())
	bigReq.Header.Set("Accept", "application/json")
	rec = send(bigReq, true)
	if rep := reply(rec); rec.Code != 413 || rep.Step != "foto" || rep.Error != terminalPhotosTooBig || rep.OK || count() != before {
		t.Errorf("zu große Fotos: %d %+v (%d Einträge neu)", rec.Code, rep, count()-before)
	}
	rec = post(form(map[string]string{"once": onceBig}), true, true)
	if rep := reply(rec); rec.Code != 200 || !rep.OK || rep.Again || count() != before+1 {
		t.Errorf("Kennung nach 413: %d %+v (%d Einträge neu)", rec.Code, rep, count()-before)
	}
	before = count()

	// Kartensitzung A, dann B: angelegt wird von B
	e.exec(`INSERT INTO terminal_card_sessions (terminal_user_id, person_id) VALUES ($1::uuid, $2::uuid)`, term, anna)
	e.exec(`UPDATE terminal_card_sessions SET person_id = $2::uuid WHERE terminal_user_id = $1::uuid`, term, bert)
	// der Bildschirm zeigt noch A: abgelehnt, mit der Person von jetzt
	rec = post(form(map[string]string{"tw_person": "Anna Alt", "once": "b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2"}), true, true)
	if rep := reply(rec); rec.Code != 409 || rep.Step != "pruefen" || rep.Person != "Bert Bau" || rep.Error != terminalWizPersonOther || count() != before {
		t.Errorf("angezeigt A, angemeldet B: %d %+v", rec.Code, rep)
	}
	// keine Person angezeigt, aber Karte angemeldet: abgelehnt, nichts angelegt
	rec = post(form(map[string]string{"once": "c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3"}), true, true)
	if rep := reply(rec); rec.Code != 409 || rep.Person != "Bert Bau" || count() != before {
		t.Errorf("keine Person angezeigt, Karte angemeldet: %d %+v", rec.Code, rep)
	}
	// dieselbe Kennung nach der Ablehnung: wird jetzt ausgeführt (Ablehnung hält die Kennung nicht fest)
	rec = post(form(map[string]string{"tw_person": "Bert Bau", "once": "b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2", "text": "Kette gerissen TWF"}), true, true)
	if rep := reply(rec); rec.Code != 200 || !rep.OK || rep.Again {
		t.Fatalf("Person B: %d %+v", rec.Code, rep)
	}
	e.must(e.pool.QueryRow(e.ctx, `SELECT created_by::text, description FROM `+table+` WHERE infrastructure_id = $1::uuid AND title = 'Kette gerissen TWF'`, sub).Scan(&by, &desc))
	if by != bert || strings.Contains(desc, "MK7") {
		t.Errorf("mit Karte B: Ersteller %s (erwartet B %s), Beschreibung %q (Kürzel darf nicht stehen)", by, bert, desc)
	}
	e.exec(`DELETE FROM terminal_card_sessions WHERE terminal_user_id = $1::uuid`, term)

	// ohne Accept: wie bisher Weiterleitung
	if loc := post(form(nil), false, true).Header().Get("Location"); !strings.Contains(loc, redirect) {
		t.Errorf("ohne Accept: %s", loc)
	}

	// Terminal-Benutzer mit dem Recht nur in der Abteilung der Wurzel: an der Unteranlage kein Recht
	e.grant(term, perm, dRoot, true)
	e.warm()
	if pd := plantData(sub); pd["can"] != false || len(pd) != 1 {
		t.Errorf("Leseroute ohne Recht verrät mehr als can:false: %v", pd)
	}
	if pd := plantData(plant); pd["can"] != true {
		t.Errorf("Leseroute an der Wurzel: %v", pd)
	}
	before = count()
	rec = post(form(map[string]string{"once": "d4d4d4d4d4d4d4d4d4d4d4d4d4d4d4d4"}), true, true)
	if rep := reply(rec); rec.Code != 403 || rep.Step != "pruefen" || rep.Error != terminalReportNotices["perm"] || count() != before {
		t.Errorf("ohne Recht an der Unteranlage: %d %+v (%d Einträge neu)", rec.Code, rep, count()-before)
	}

	// Schalter dieser Funktion aus: Seite, Leseroute und POST 404
	e.exec(`INSERT INTO terminal_settings (user_id, fn_`+fn+`) VALUES ($1::uuid, false) ON CONFLICT (user_id) DO UPDATE SET fn_`+fn+` = false`, term)
	for what, rec := range map[string]*httptest.ResponseRecorder{
		"Seite":     get("/terminal/assistent/" + fn),
		"Leseroute": get("/terminal/assistent/" + fn + "/anlage?infra=" + plant),
		"POST":      post(form(map[string]string{"infra": plant}), true, true),
	} {
		if rec.Code != 404 {
			t.Errorf("Schalter aus, %s: %d", what, rec.Code)
		}
	}
}
