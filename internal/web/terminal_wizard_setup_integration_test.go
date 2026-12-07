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
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
	"pdh/internal/modules/ruesten"
)

// Rüsten als Assistent (Aufgabe 6): Seite, Leseroute mit Tasten und laufender Rüstzeit, JSON-Schreibweg (Start und Fertig)
// mit Einmal-Kennung, Person, Recht, Anlage im Baum; die alten Formularwege bleiben (terminal_setup_integration_test.go).
func TestTerminalWizardSetup(t *testing.T) {
	e := newATEnv(t)
	plant := e.infra("TWRAnlage", "", "")
	sub := e.infra("TWRUnter", "", plant)
	foreign := e.infra("TWRFremd", "", "")
	st := ruesten.NewStore(e.pool)
	reason := e.id(`SELECT id::text FROM setup_reasons WHERE key = 'changeover'`)
	b1 := &ruesten.Button{Name: "Formatwechsel" + e.sfx, ReasonID: reason, Active: true}
	b2 := &ruesten.Button{Name: "Werkzeugwechsel" + e.sfx, ReasonID: reason, Active: true}
	bf := &ruesten.Button{Name: "NurFremd" + e.sfx, ReasonID: reason, Active: true}
	for _, b := range []*ruesten.Button{b1, b2, bf} {
		e.must(st.SaveButton(e.ctx, b))
	}
	e.must(st.SetInfraButtons(e.ctx, plant, []string{b1.ID, b2.ID}))
	e.must(st.SetInfraButtons(e.ctx, foreign, []string{bf.ID}))
	term := e.user("twrterm", "terminal", true)
	anna := e.user("twranna", "terminal", false)
	e.exec(`UPDATE users SET first_name = 'Anna', last_name = 'Alt' WHERE id = $1::uuid`, anna)
	e.exec(`UPDATE users SET terminal_infrastructure_id = $2::uuid WHERE id = $1::uuid`, term, plant)
	e.warm()
	t.Cleanup(func() {
		bg := context.Background()
		e.pool.Exec(bg, `DELETE FROM terminal_card_sessions WHERE terminal_user_id = $1::uuid`, term)
		e.pool.Exec(bg, `DELETE FROM setup_times WHERE infrastructure_id = ANY($1::uuid[])`, []string{plant, sub, foreign})
		e.pool.Exec(bg, `DELETE FROM infra_setup_buttons WHERE infrastructure_id = ANY($1::uuid[])`, []string{plant, sub, foreign})
		e.pool.Exec(bg, `DELETE FROM setup_buttons WHERE name LIKE '%'||$1`, e.sfx)
		e.pool.Exec(bg, `DELETE FROM request_once WHERE user_id = $1::uuid`, term)
	})
	h := &Handler{db: e.pool, rbac: e.rb, users: users.NewService(users.NewRepository(e.pool), "test-secret", 1), jwtSecret: "test-geheim", tmpl: loadTestTemplates(t)}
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
	post := func(act string, fields map[string]string, asJSON, device bool) *httptest.ResponseRecorder {
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		for k, v := range fields {
			_ = mw.WriteField(k, v)
		}
		_ = mw.Close()
		req := httptest.NewRequest("POST", "/terminal/rusten/"+act, &body)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		if asJSON {
			req.Header.Set("Accept", "application/json")
		}
		return send(req, device)
	}
	start := func(extra map[string]string) *httptest.ResponseRecorder {
		f := map[string]string{"infra": plant, "button_id": b1.ID, "name": "AB", "tw_person": ""}
		for k, v := range extra {
			f[k] = v
		}
		return post("start", f, true, true)
	}
	finish := func(extra map[string]string) *httptest.ResponseRecorder {
		f := map[string]string{"infra": plant, "tw_person": ""}
		for k, v := range extra {
			f[k] = v
		}
		return post("finish", f, true, true)
	}
	reply := func(rec *httptest.ResponseRecorder) terminalWizReply {
		t.Helper()
		var rep terminalWizReply
		if err := json.Unmarshal(rec.Body.Bytes(), &rep); err != nil {
			t.Fatalf("keine JSON-Antwort (%d): %s", rec.Code, rec.Body.String())
		}
		return rep
	}
	count := func(where string, args ...any) int {
		var n int
		e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM setup_times WHERE infrastructure_id = ANY($1::uuid[]) `+where, append([]any{[]string{plant, sub, foreign}}, args...)...).Scan(&n))
		return n
	}
	plantData := func(id string) (map[string]any, string) {
		t.Helper()
		rec := get("/terminal/assistent/rusten/anlage?infra=" + id)
		var m map[string]any
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &m) != nil {
			t.Fatalf("Leseroute %s: %d %s", id, rec.Code, rec.Body.String())
		}
		return m, rec.Body.String()
	}
	const (
		k1 = "a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1"
		k2 = "a2a2a2a2a2a2a2a2a2a2a2a2a2a2a2a2"
		k3 = "a3a3a3a3a3a3a3a3a3a3a3a3a3a3a3a3"
		k4 = "a4a4a4a4a4a4a4a4a4a4a4a4a4a4a4a4"
	)

	// Seite mit Baum
	page := get("/terminal/assistent/rusten")
	m := regexp.MustCompile(`(?s)<script type="application/json" id="tw-data">(.*?)</script>`).FindStringSubmatch(page.Body.String())
	if page.Code != 200 || m == nil {
		t.Fatalf("Seite: %d %.500s", page.Code, page.Body.String())
	}
	var d terminalWizData
	e.must(json.Unmarshal([]byte(m[1]), &d))
	if d.Fn != "rusten" || d.Title != "Rüsten" || d.Root != plant || len(d.Nodes) != 2 || d.Pick != "" {
		t.Errorf("Anfangsdaten: %+v", d)
	}
	// Kachel auf „Neu“ führt zum Assistenten
	if body := get("/terminal/neu").Body.String(); !strings.Contains(body, `href="/terminal/assistent/rusten"`) {
		t.Error("Kachel Rüsten führt nicht zum Assistenten")
	}

	// Leseroute: Tasten (auch geerbte an der Unteranlage), nichts läuft = null, kein Fehler, Nachtragen möglich (Recht und Tasten da)
	pd, raw := plantData(plant)
	if pd["can"] != true || !strings.Contains(raw, `"running":null`) || pd["fault"] != "" || pd["nachtragen"] != true {
		t.Errorf("Leseroute: %s", raw)
	}
	bs, _ := pd["buttons"].([]any)
	if len(bs) != 2 {
		t.Fatalf("Tasten: %s", raw)
	}
	for _, x := range bs {
		bm, _ := x.(map[string]any)
		if bm["current"] != false || bm["id"] == "" || bm["name"] == "" {
			t.Errorf("Taste: %v", bm)
		}
	}
	if pd, _ := plantData(sub); len(pd["buttons"].([]any)) != 2 {
		t.Errorf("Leseroute Unteranlage (geerbt): %v", pd)
	}

	// Start ohne Karte: Terminal-Benutzer mit Kürzel
	rec := start(map[string]string{"once": k1})
	if rep := reply(rec); rec.Code != 200 || !rep.OK || rep.Message != "Rüsten gestartet." || rep.Again {
		t.Fatalf("Start: %d %+v", rec.Code, rep)
	}
	if n := count(`AND created_by = $2::uuid AND operator_name = 'AB' AND status = 'running'`, term); n != 1 {
		t.Fatalf("Rüstzeit nicht wie erwartet gespeichert: %d", n)
	}
	// dieselbe Taste mit neuer Kennung: läuft schon – 409, die Seite lädt die Anlage neu
	rec = start(map[string]string{"once": k2})
	if rep := reply(rec); rec.Code != 409 || rep.OK || rep.Step != "taste" || !rep.Reload || rep.Error != setupNotice("de", "same") || count(``) != 1 {
		t.Errorf("zweiter Start: %d %+v (%d Rüstzeiten)", rec.Code, rep, count(``))
	}
	// dieselbe Kennung: ok, again – keine zweite Rüstzeit
	rec = start(map[string]string{"once": k1})
	if rep := reply(rec); rec.Code != 200 || !rep.OK || !rep.Again || count(``) != 1 {
		t.Errorf("Wiederholung: %d %+v (%d Rüstzeiten)", rec.Code, rep, count(``))
	}
	// Leseroute zeigt die laufende Rüstzeit
	pd, raw = plantData(plant)
	run, _ := pd["running"].(map[string]any)
	if run == nil || !strings.Contains(fmt.Sprint(run["text"]), b1.Name) || run["overrun"] != false {
		t.Errorf("Leseroute mit laufender Rüstzeit: %s", raw)
	}
	cur := 0
	for _, x := range pd["buttons"].([]any) {
		bm := x.(map[string]any)
		if bm["current"] == true {
			cur++
			if bm["id"] != b1.ID {
				t.Errorf("falsche Taste läuft: %v", bm)
			}
		}
	}
	if cur != 1 {
		t.Errorf("laufende Taste: %d, erwartet 1 (%s)", cur, raw)
	}
	// Fertig, genau einmal
	rec = finish(map[string]string{"once": k3})
	if rep := reply(rec); rec.Code != 200 || !rep.OK || rep.Message != "Rüsten beendet." || rep.Again || count(`AND status <> 'running'`) != 1 {
		t.Errorf("Fertig: %d %+v", rec.Code, rep)
	}
	rec = finish(map[string]string{"once": k3})
	if rep := reply(rec); rec.Code != 200 || !rep.OK || !rep.Again {
		t.Errorf("Fertig wiederholt: %d %+v", rec.Code, rep)
	}
	// Fertig ohne laufende Rüstzeit: 409, neu laden
	rec = finish(map[string]string{"once": k4})
	if rep := reply(rec); rec.Code != 409 || rep.OK || rep.Step != "taste" || !rep.Reload || rep.Error != setupNotice("de", "none") {
		t.Errorf("Fertig ohne Rüstzeit: %d %+v", rec.Code, rep)
	}
	if pd, raw := plantData(plant); pd["running"] != nil || !strings.Contains(raw, `"running":null`) {
		t.Errorf("Leseroute nach Fertig: %s", raw)
	}

	// Ablehnungen: nichts angelegt
	before := count(``)
	caseN := 0 // je Fall eine eigene Einmal-Kennung, sonst lehnt schon die Kennung ab
	for _, c := range []struct {
		what   string
		fields map[string]string
		device bool
		status int
		step   string
		text   string
		reload bool
	}{
		{"Taste einer anderen Anlage", map[string]string{"button_id": bf.ID}, true, 422, "taste", setupNotice("de", "gone"), true},
		{"Taste unbekannt", map[string]string{"button_id": "keine-taste"}, true, 422, "taste", setupNotice("de", "gone"), true},
		{"fremde Anlage", map[string]string{"infra": foreign, "button_id": bf.ID}, true, 422, "wo", terminalReportWizTexts["tree"], false},
		{"keine Anlage", map[string]string{"infra": ""}, true, 422, "wo", terminalReportNotices["plant"], false},
		{"ohne Gerätesitzung", nil, false, 403, "taste", terminalReportWizTexts["device"], false},
		{"angezeigte Person, keine Karte", map[string]string{"tw_person": "Anna Alt"}, true, 409, "pruefen", terminalWizPersonGone, false},
	} {
		caseN++
		f := map[string]string{"infra": plant, "button_id": b1.ID, "name": "AB", "tw_person": "", "once": fmt.Sprintf("9%031d", caseN)}
		for k, v := range c.fields {
			f[k] = v
		}
		rec := post("start", f, true, c.device)
		rep := reply(rec)
		if rec.Code != c.status || rep.Step != c.step || rep.Error != c.text || rep.Reload != c.reload || rep.OK {
			t.Errorf("%s: %d %+v", c.what, rec.Code, rep)
		}
	}
	if count(``) != before {
		t.Errorf("Ablehnungen haben %d Rüstzeiten angelegt", count(``)-before)
	}
	// Leseroute einer fremden Anlage: 404
	if rec := get("/terminal/assistent/rusten/anlage?infra=" + foreign); rec.Code != 404 {
		t.Errorf("Leseroute fremde Anlage: %d", rec.Code)
	}

	// Kartensitzung: Person der Karte ist der Akteur (ihr Name steht als Bediener), das Kürzel gilt nicht; zeigt der Bildschirm eine andere Person, wird abgelehnt
	e.exec(`INSERT INTO terminal_card_sessions (terminal_user_id, person_id) VALUES ($1::uuid, $2::uuid)`, term, anna)
	rec = start(map[string]string{"once": "b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1", "tw_person": "Bert Bau"})
	if rep := reply(rec); rec.Code != 409 || rep.Person != "Anna Alt" || rep.Error != terminalWizPersonOther || count(``) != before {
		t.Errorf("angezeigt Bert, angemeldet Anna: %d %+v", rec.Code, rep)
	}
	rec = start(map[string]string{"once": "b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1", "tw_person": "Anna Alt"})
	if rep := reply(rec); rec.Code != 200 || !rep.OK || rep.Again {
		t.Fatalf("Start mit Karte: %d %+v", rec.Code, rep)
	}
	if n := count(`AND created_by = $2::uuid AND operator_name = 'Anna Alt' AND status = 'running'`, anna); n != 1 {
		t.Errorf("Akteur ist nicht die Person der Karte: %d", n)
	}
	rec = finish(map[string]string{"once": "b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2", "tw_person": "Anna Alt"})
	if rep := reply(rec); rec.Code != 200 || !rep.OK {
		t.Errorf("Fertig mit Karte: %d %+v", rec.Code, rep)
	}
	e.exec(`DELETE FROM terminal_card_sessions WHERE terminal_user_id = $1::uuid`, term)

	// Wechsel der Taste ohne Karte, mit Kürzel: die laufende Rüstzeit endet, die neue trägt das Kürzel (nur eine läuft)
	if rep := reply(start(map[string]string{"once": "e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1", "name": "AB"})); !rep.OK {
		t.Fatalf("Start vor dem Wechsel: %+v", rep)
	}
	rec = start(map[string]string{"once": "e2e2e2e2e2e2e2e2e2e2e2e2e2e2e2e2", "button_id": b2.ID, "name": "CD"})
	if rep := reply(rec); rec.Code != 200 || !rep.OK || rep.Again {
		t.Fatalf("Wechsel: %d %+v", rec.Code, rep)
	}
	if n := count(`AND status = 'running'`); n != 1 {
		t.Errorf("nach dem Wechsel laufen %d Rüstzeiten, erwartet 1", n)
	}
	if n := count(`AND status = 'running' AND operator_name = 'CD' AND button_id = $2::uuid`, b2.ID); n != 1 {
		t.Errorf("die neue Rüstzeit trägt Taste oder Kürzel nicht: %d", n)
	}
	if n := count(`AND status <> 'running' AND operator_name = 'AB' AND button_id = $2::uuid`, b1.ID); n < 1 {
		t.Errorf("die erste Rüstzeit wurde nicht beendet: %d", n)
	}
	finish(map[string]string{"once": "e3e3e3e3e3e3e3e3e3e3e3e3e3e3e3e3"})

	// ohne Accept: wie bisher Weiterleitung, nicht die JSON-Antwort
	oldReq := httptest.NewRequest("POST", "/terminal/rusten/start", strings.NewReader(url.Values{"infra": {plant}, "button_id": {b1.ID}}.Encode()))
	oldReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = send(oldReq, true)
	if loc := rec.Header().Get("Location"); rec.Code != 303 || !strings.Contains(loc, "/terminal/rusten?infra=") {
		t.Errorf("ohne Accept: %d %s", rec.Code, loc)
	}
	finish(map[string]string{"once": "c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3"})

	// Recht des Terminal-Benutzers fehlt: Leseroute nur can:false, Schreibweg 403 am Schritt taste
	e.grant(term, "setup.edit", "", false)
	e.warm()
	if pd, _ := plantData(plant); pd["can"] != false || len(pd) != 1 {
		t.Errorf("Leseroute ohne Recht verrät mehr als can:false: %v", pd)
	}
	before = count(``)
	rec = start(map[string]string{"once": "d4d4d4d4d4d4d4d4d4d4d4d4d4d4d4d4"})
	if rep := reply(rec); rec.Code != 403 || rep.Step != "taste" || rep.OK || rep.Error == "" || count(``) != before {
		t.Errorf("ohne Recht: %d %+v", rec.Code, rep)
	}

	// Schalter aus: Seite, Leseroute und POST 404
	e.exec(`INSERT INTO terminal_settings (user_id, fn_ruesten) VALUES ($1::uuid, false) ON CONFLICT (user_id) DO UPDATE SET fn_ruesten = false`, term)
	for what, rec := range map[string]*httptest.ResponseRecorder{
		"Seite":     get("/terminal/assistent/rusten"),
		"Leseroute": get("/terminal/assistent/rusten/anlage?infra=" + plant),
		"POST":      start(nil),
	} {
		if rec.Code != 404 {
			t.Errorf("Schalter aus, %s: %d", what, rec.Code)
		}
	}
}

// Rüstzeit nachtragen im Assistenten (Aufgabe 7): Seite mit den Auswahlwerten, Leseroute (nachtragen nur mit Recht und Tasten),
// JSON-Schreibweg POST /terminal/rusten/add mit Einmal-Kennung, Recht, Anlage im Baum und der Prüfung am Server (nur die Werte der
// Auswahl, die Dauer reicht nie über den Beginn hinaus). Eine Überschneidung mit einer laufenden Rüstzeit wird wie am Altweg
// nicht geprüft: die nachgetragene ist beendet, die laufende läuft weiter.
func TestTerminalWizardSetupAdd(t *testing.T) {
	e := newATEnv(t)
	plant := e.infra("TWNAnlage", "", "")
	sub := e.infra("TWNUnter", "", plant) // mit Unteranlage: die Anlage muss ausdrücklich gewählt sein
	foreign := e.infra("TWNFremd", "", "")
	bare := e.infra("TWNLeer", "", "")
	st := ruesten.NewStore(e.pool)
	reason := e.id(`SELECT id::text FROM setup_reasons WHERE key = 'changeover'`)
	b1 := &ruesten.Button{Name: "Formatwechsel" + e.sfx, ReasonID: reason, Active: true}
	b2 := &ruesten.Button{Name: "Werkzeugwechsel" + e.sfx, ReasonID: reason, Active: true}
	bf := &ruesten.Button{Name: "NurFremd" + e.sfx, ReasonID: reason, Active: true}
	for _, b := range []*ruesten.Button{b1, b2, bf} {
		e.must(st.SaveButton(e.ctx, b))
	}
	e.must(st.SetInfraButtons(e.ctx, plant, []string{b1.ID, b2.ID}))
	e.must(st.SetInfraButtons(e.ctx, foreign, []string{bf.ID}))
	term := e.user("twnterm", "terminal", true)
	term2 := e.user("twnterm2", "terminal", true) // Terminal einer Anlage ohne Rüsttasten
	anna := e.user("twnanna", "terminal", false)
	e.exec(`UPDATE users SET first_name = 'Anna', last_name = 'Alt' WHERE id = $1::uuid`, anna)
	e.exec(`UPDATE users SET terminal_infrastructure_id = $2::uuid WHERE id = $1::uuid`, term, plant)
	e.exec(`UPDATE users SET terminal_infrastructure_id = $2::uuid WHERE id = $1::uuid`, term2, bare)
	e.warm()
	t.Cleanup(func() {
		bg := context.Background()
		e.pool.Exec(bg, `DELETE FROM terminal_card_sessions WHERE terminal_user_id = ANY($1::uuid[])`, []string{term, term2})
		e.pool.Exec(bg, `DELETE FROM setup_times WHERE infrastructure_id = ANY($1::uuid[])`, []string{plant, sub, foreign, bare})
		e.pool.Exec(bg, `DELETE FROM infra_setup_buttons WHERE infrastructure_id = ANY($1::uuid[])`, []string{plant, foreign, bare})
		e.pool.Exec(bg, `DELETE FROM setup_buttons WHERE name LIKE '%'||$1`, e.sfx)
		e.pool.Exec(bg, `DELETE FROM request_once WHERE user_id = ANY($1::uuid[])`, []string{term, term2})
	})
	h := &Handler{db: e.pool, rbac: e.rb, users: users.NewService(users.NewRepository(e.pool), "test-secret", 1), jwtSecret: "test-geheim", tmpl: loadTestTemplates(t)}
	terminalTemplatePath = "../../web/templates/terminal.gohtml"
	r := chi.NewRouter()
	h.terminalRoutes(r)
	users1 := &users.User{ID: term, Role: users.Role("terminal"), IsSystemUser: true}
	users2 := &users.User{ID: term2, Role: users.Role("terminal"), IsSystemUser: true}
	send := func(tu *users.User, req *http.Request, device bool) *httptest.ResponseRecorder {
		if device {
			req.AddCookie(testDeviceCookie(h, tu.ID))
		}
		req = req.WithContext(context.WithValue(req.Context(), "user", tu))
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec
	}
	get := func(tu *users.User, target string) *httptest.ResponseRecorder {
		return send(tu, httptest.NewRequest("GET", target, nil), true)
	}
	post := func(act string, fields map[string]string, asJSON, device bool) *httptest.ResponseRecorder {
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		for k, v := range fields {
			_ = mw.WriteField(k, v)
		}
		_ = mw.Close()
		req := httptest.NewRequest("POST", "/terminal/rusten/"+act, &body)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		if asJSON {
			req.Header.Set("Accept", "application/json")
		}
		return send(users1, req, device)
	}
	onceN := 0
	fresh := func() string { onceN++; return fmt.Sprintf("d%031d", onceN) } // 32 Hex-Zeichen, je Aufruf neu
	add := func(extra map[string]string) *httptest.ResponseRecorder {
		f := map[string]string{"infra": plant, "button_id": b1.ID, "ago": "60", "dur": "30", "name": "AB", "tw_person": "", "once": fresh()}
		for k, v := range extra {
			f[k] = v
		}
		return post("add", f, true, true)
	}
	reply := func(rec *httptest.ResponseRecorder) terminalWizReply {
		t.Helper()
		var rep terminalWizReply
		if err := json.Unmarshal(rec.Body.Bytes(), &rep); err != nil {
			t.Fatalf("keine JSON-Antwort (%d): %s", rec.Code, rec.Body.String())
		}
		return rep
	}
	count := func(where string, args ...any) int {
		var n int
		e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM setup_times WHERE infrastructure_id = ANY($1::uuid[]) `+where, append([]any{[]string{plant, foreign, bare}}, args...)...).Scan(&n))
		return n
	}
	plantData := func(tu *users.User, id string) map[string]any {
		t.Helper()
		rec := get(tu, "/terminal/assistent/rusten/anlage?infra="+id)
		var m map[string]any
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &m) != nil {
			t.Fatalf("Leseroute %s: %d %s", id, rec.Code, rec.Body.String())
		}
		return m
	}

	// Seite: die festen Auswahlwerte stehen in den Anfangsdaten
	page := get(users1, "/terminal/assistent/rusten")
	m := regexp.MustCompile(`(?s)<script type="application/json" id="tw-data">(.*?)</script>`).FindStringSubmatch(page.Body.String())
	if page.Code != 200 || m == nil {
		t.Fatalf("Seite: %d %.500s", page.Code, page.Body.String())
	}
	var d terminalWizData
	e.must(json.Unmarshal([]byte(m[1]), &d))
	if len(d.Ago) != len(terminalSetupAgo) || len(d.Dur) != len(terminalSetupDur) || d.Ago[0].Value != "15" || d.Dur[0].Value != "5" {
		t.Errorf("Auswahlwerte in den Seitendaten: %+v / %+v", d.Ago, d.Dur)
	}

	// Leseroute: mit Recht und Tasten kann nachgetragen werden, ohne Tasten nicht
	if pd := plantData(users1, plant); pd["nachtragen"] != true {
		t.Errorf("Leseroute mit Tasten: %v", pd)
	}
	if pd := plantData(users2, bare); pd["can"] != true || pd["nachtragen"] != false || len(pd["buttons"].([]any)) != 0 {
		t.Errorf("Leseroute ohne Rüsttasten: %v", pd)
	}

	// Nachtragen ohne Karte, mit Kürzel: 200, beendete Rüstzeit, Beginn ≈ jetzt − 60 min, Dauer 30 min
	before := time.Now()
	rec := add(map[string]string{"once": "a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1"})
	if rep := reply(rec); rec.Code != 200 || !rep.OK || rep.Message != "Rüstzeit nachgetragen." || rep.Again {
		t.Fatalf("Nachtragen: %d %+v", rec.Code, rep)
	}
	var started, ended time.Time
	var status, button, operator, origin, createdBy string
	e.must(e.pool.QueryRow(e.ctx, `SELECT started_at, ended_at, status, button_id::text, operator_name, origin, created_by::text FROM setup_times
		WHERE infrastructure_id = $1::uuid ORDER BY created_at DESC LIMIT 1`, plant).Scan(&started, &ended, &status, &button, &operator, &origin, &createdBy))
	if d := started.Sub(before.Add(-60 * time.Minute)); d < -2*time.Minute || d > time.Minute {
		t.Errorf("Beginn %v, erwartet etwa jetzt − 60 min (%v)", started, before.Add(-60*time.Minute))
	}
	if ended.Sub(started) != 30*time.Minute || ended.After(time.Now().Add(time.Minute)) {
		t.Errorf("Ende %v, Beginn %v: Dauer %v, erwartet 30 min und nicht in der Zukunft", ended, started, ended.Sub(started))
	}
	if status != "done" || button != b1.ID || operator != "AB" || origin != "manual" || createdBy != term {
		t.Errorf("Rüstzeit: status=%s button=%s operator=%s origin=%s created_by=%s", status, button, operator, origin, createdBy)
	}
	// dieselbe Kennung: ok, again – keine zweite Rüstzeit
	rec = add(map[string]string{"once": "a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1"})
	if rep := reply(rec); rec.Code != 200 || !rep.OK || !rep.Again || count(``) != 1 {
		t.Errorf("Wiederholung: %d %+v (%d Rüstzeiten)", rec.Code, rep, count(``))
	}

	// Überschneidung wie am Altweg: keine Prüfung. Läuft eine Rüstzeit, bleibt sie; die nachgetragene (andere oder dieselbe Zeit) wird zusätzlich gespeichert
	if rep := reply(post("start", map[string]string{"infra": plant, "button_id": b2.ID, "name": "AB", "tw_person": "", "once": fresh()}, true, true)); !rep.OK {
		t.Fatalf("Start: %+v", rep)
	}
	if rep := reply(add(nil)); !rep.OK || rep.Again { // dieselbe Zeit, neue Kennung
		t.Errorf("zweites Nachtragen derselben Zeit: %+v", rep)
	}
	if n, run := count(`AND status = 'done'`), count(`AND status = 'running'`); n != 2 || run != 1 {
		t.Errorf("nach Überschneidung: %d beendete, %d laufende Rüstzeiten (erwartet 2 und 1)", n, run)
	}
	e.exec(`UPDATE setup_times SET status = 'done', ended_at = now() WHERE infrastructure_id = $1::uuid AND status = 'running'`, plant)

	// Ablehnungen: nichts gespeichert. Beginn außerhalb der Auswahl → 422 am Schritt „beginn“; Dauer außerhalb der Auswahl oder
	// über dem Beginn → 422 am Schritt „dauer“, je mit passendem Text (F6)
	before2 := count(``)
	badAgo, badDur := "Bitte antippen, wann es angefangen hat.", "Bitte antippen, wie lange es gedauert hat."
	for _, c := range []struct {
		what   string
		fields map[string]string
		device bool
		status int
		step   string
		text   string
		reload bool
	}{
		{"Dauer über dem Beginn", map[string]string{"ago": "15", "dur": "30"}, true, 422, "dauer", terminalSetupBadTimeAdd, false},
		{"Beginn nicht in der Auswahl", map[string]string{"ago": "45", "dur": "5"}, true, 422, "beginn", badAgo, false},
		{"Dauer nicht in der Auswahl", map[string]string{"ago": "60", "dur": "7"}, true, 422, "dauer", badDur, false},
		{"Beginn keine Zahl", map[string]string{"ago": "abc"}, true, 422, "beginn", badAgo, false},
		{"Beginn leer", map[string]string{"ago": ""}, true, 422, "beginn", badAgo, false},
		{"Dauer null", map[string]string{"dur": "0"}, true, 422, "dauer", badDur, false},
		{"Dauer keine Zahl", map[string]string{"dur": "x"}, true, 422, "dauer", badDur, false},
		{"Beginn negativ", map[string]string{"ago": "-60"}, true, 422, "beginn", badAgo, false},
		{"Beginn zu weit zurück", map[string]string{"ago": "960", "dur": "30"}, true, 422, "beginn", badAgo, false},
		{"Dauer zu lang", map[string]string{"ago": "480", "dur": "240"}, true, 422, "dauer", badDur, false},
		{"Taste einer anderen Anlage", map[string]string{"button_id": bf.ID}, true, 422, "nachtaste", setupNotice("de", "gone"), true},
		{"Taste unbekannt", map[string]string{"button_id": "keine-taste"}, true, 422, "nachtaste", setupNotice("de", "gone"), true},
		{"fremde Anlage", map[string]string{"infra": foreign, "button_id": bf.ID}, true, 422, "wo", terminalReportWizTexts["tree"], false},
		{"keine Anlage", map[string]string{"infra": ""}, true, 422, "wo", terminalReportNotices["plant"], false},
		{"ohne Gerätesitzung", nil, false, 403, "pruefen", terminalReportWizTexts["device"], false},
		{"angezeigte Person, keine Karte", map[string]string{"tw_person": "Anna Alt"}, true, 409, "pruefen", terminalWizPersonGone, false},
	} {
		f := map[string]string{"infra": plant, "button_id": b1.ID, "ago": "60", "dur": "30", "name": "AB", "tw_person": "", "once": fresh()}
		for k, v := range c.fields {
			f[k] = v
		}
		rec := post("add", f, true, c.device)
		rep := reply(rec)
		if rec.Code != c.status || rep.Step != c.step || rep.Error != c.text || rep.Reload != c.reload || rep.OK {
			t.Errorf("%s: %d %+v", c.what, rec.Code, rep)
		}
		// nie der Wortlaut der Datenbank oder des Programms
		if strings.Contains(strings.ToLower(rep.Error), "pq:") || strings.Contains(strings.ToLower(rep.Error), "sql") {
			t.Errorf("%s: Fehlertext mit Technik: %q", c.what, rep.Error)
		}
	}
	if count(``) != before2 {
		t.Errorf("Ablehnungen haben %d Rüstzeiten angelegt", count(``)-before2)
	}
	// Dauer gleich dem Beginn ist erlaubt (endet genau jetzt, nicht später)
	if rep := reply(add(map[string]string{"ago": "15", "dur": "15"})); !rep.OK {
		t.Errorf("ago 15 / dur 15: %+v", rep)
	}
	var latestEnd time.Time
	e.must(e.pool.QueryRow(e.ctx, `SELECT max(ended_at) FROM setup_times WHERE infrastructure_id = $1::uuid AND status = 'done'`, plant).Scan(&latestEnd))
	if latestEnd.After(time.Now().Add(time.Minute)) {
		t.Errorf("Ende in der Zukunft: %v", latestEnd)
	}

	// Kartensitzung: Person der Karte ist der Akteur (ihr Name steht als Bediener), das Kürzel gilt nicht; zeigt der Bildschirm eine andere Person, wird abgelehnt
	e.exec(`INSERT INTO terminal_card_sessions (terminal_user_id, person_id) VALUES ($1::uuid, $2::uuid)`, term, anna)
	n0 := count(``)
	rec = add(map[string]string{"tw_person": "Bert Bau"})
	if rep := reply(rec); rec.Code != 409 || rep.Person != "Anna Alt" || rep.Error != terminalWizPersonOther || count(``) != n0 {
		t.Errorf("angezeigt Bert, angemeldet Anna: %d %+v", rec.Code, rep)
	}
	rec = add(map[string]string{"tw_person": "Anna Alt", "name": "ZZ"})
	if rep := reply(rec); rec.Code != 200 || !rep.OK {
		t.Fatalf("Nachtragen mit Karte: %d %+v", rec.Code, rep)
	}
	if n := count(`AND created_by = $2::uuid AND operator_name = 'Anna Alt' AND status = 'done'`, anna); n != 1 {
		t.Errorf("Akteur ist nicht die Person der Karte: %d", n)
	}
	e.exec(`DELETE FROM terminal_card_sessions WHERE terminal_user_id = $1::uuid`, term)

	// ohne Accept: wie bisher Weiterleitung (Altweg), gleiche Prüfung der Auswahlwerte
	rec = post("add", map[string]string{"infra": plant, "button_id": b1.ID, "ago": "45", "dur": "5"}, false, true)
	if loc := rec.Header().Get("Location"); rec.Code != 303 || !strings.Contains(loc, "setup=badtime") {
		t.Errorf("Altweg mit Wert außerhalb der Auswahl: %d %s", rec.Code, loc)
	}

	// Recht des Terminal-Benutzers fehlt: Leseroute nur can:false (kein „nachtragen“), Schreibweg 403 am Schritt taste
	e.grant(term, "setup.edit", "", false)
	e.warm()
	if pd := plantData(users1, plant); pd["can"] != false || len(pd) != 1 {
		t.Errorf("Leseroute ohne Recht verrät mehr als can:false: %v", pd)
	}
	n0 = count(``)
	rec = add(nil)
	if rep := reply(rec); rec.Code != 403 || rep.Step != "pruefen" || rep.OK || rep.Error == "" || count(``) != n0 {
		t.Errorf("ohne Recht: %d %+v", rec.Code, rep)
	}

	// Schalter aus: Schreibweg 404
	e.exec(`INSERT INTO terminal_settings (user_id, fn_ruesten) VALUES ($1::uuid, false) ON CONFLICT (user_id) DO UPDATE SET fn_ruesten = false`, term)
	if rec := add(nil); rec.Code != 404 {
		t.Errorf("Schalter aus: %d", rec.Code)
	}
}
