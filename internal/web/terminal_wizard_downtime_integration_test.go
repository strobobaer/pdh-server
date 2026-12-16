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

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
	"pdh/internal/modules/stillstand"
)

// Stillstand als Assistent (Aufgabe 5): Seite, Leseroute mit Gründen und laufendem Stillstand, JSON-Schreibweg
// (Start und Ende) mit Einmal-Kennung, Person, Recht, Anlage im Baum; die alten Formularwege bleiben (terminal_downtime_integration_test.go).
func TestTerminalWizardDowntime(t *testing.T) {
	e := newATEnv(t)
	plant := e.infra("TWDAnlage", "", "")
	sub := e.infra("TWDUnter", "", plant)
	foreign := e.infra("TWDFremd", "", "")
	st := stillstand.NewStore(e.pool)
	rs := &stillstand.Reason{Name: "Material fehlt" + e.sfx, Active: true}
	other := &stillstand.Reason{Name: "Nur fremd" + e.sfx, Active: true}
	e.must(st.SaveReason(e.ctx, rs))
	e.must(st.SaveReason(e.ctx, other))
	e.must(st.SetInfraReasons(e.ctx, plant, []string{rs.ID}))
	e.must(st.SetInfraReasons(e.ctx, foreign, []string{other.ID}))
	term := e.user("twdterm", "terminal", true)
	anna := e.user("twdanna", "terminal", false)
	e.exec(`UPDATE users SET first_name = 'Anna', last_name = 'Alt' WHERE id = $1::uuid`, anna)
	e.exec(`UPDATE users SET terminal_infrastructure_id = $2::uuid WHERE id = $1::uuid`, term, plant)
	e.warm()
	t.Cleanup(func() {
		bg := context.Background()
		e.pool.Exec(bg, `DELETE FROM terminal_card_sessions WHERE terminal_user_id = $1::uuid`, term)
		e.pool.Exec(bg, `DELETE FROM downtimes WHERE infrastructure_id = ANY($1::uuid[])`, []string{plant, sub, foreign})
		e.pool.Exec(bg, `DELETE FROM infra_downtime_reasons WHERE infrastructure_id = ANY($1::uuid[])`, []string{plant, sub, foreign})
		e.pool.Exec(bg, `DELETE FROM downtime_reasons WHERE name LIKE '%'||$1`, e.sfx)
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
	// post: multipart wie das Skript; json = mit Accept: application/json
	post := func(act string, fields map[string]string, asJSON, device bool) *httptest.ResponseRecorder {
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		for k, v := range fields {
			_ = mw.WriteField(k, v)
		}
		_ = mw.Close()
		req := httptest.NewRequest("POST", "/terminal/stillstand/"+act, &body)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		if asJSON {
			req.Header.Set("Accept", "application/json")
		}
		return send(req, device)
	}
	start := func(extra map[string]string) *httptest.ResponseRecorder {
		f := map[string]string{"infra": plant, "reason_id": rs.ID, "name": "AB", "tw_person": ""}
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
		e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM downtimes WHERE infrastructure_id = ANY($1::uuid[]) `+where, append([]any{[]string{plant, sub, foreign}}, args...)...).Scan(&n))
		return n
	}
	plantData := func(id string) (map[string]any, string) {
		t.Helper()
		rec := get("/terminal/assistent/stillstand/anlage?infra=" + id)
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
	page := get("/terminal/assistent/stillstand")
	m := regexp.MustCompile(`(?s)<script type="application/json" id="tw-data">(.*?)</script>`).FindStringSubmatch(page.Body.String())
	if page.Code != 200 || m == nil {
		t.Fatalf("Seite: %d %.500s", page.Code, page.Body.String())
	}
	var d terminalWizData
	e.must(json.Unmarshal([]byte(m[1]), &d))
	if d.Fn != "stillstand" || d.Title != "Stillstand" || d.Root != plant || len(d.Nodes) != 2 || d.Pick != "" {
		t.Errorf("Anfangsdaten: %+v", d)
	}
	// Kachel auf „Neu“ führt zum Assistenten
	if body := get("/terminal/neu").Body.String(); !strings.Contains(body, `href="/terminal/assistent/stillstand"`) {
		t.Error("Kachel Stillstand führt nicht zum Assistenten")
	}

	// Leseroute: Gründe der Anlage (auch geerbte an der Unteranlage), kein laufender Stillstand = null
	pd, raw := plantData(plant)
	if pd["can"] != true || fmt.Sprint(pd["reasons"]) != fmt.Sprintf("[map[id:%s name:%s]]", rs.ID, rs.Name) || !strings.Contains(raw, `"running":null`) {
		t.Errorf("Leseroute: %s", raw)
	}
	if pd, _ := plantData(sub); fmt.Sprint(pd["reasons"]) != fmt.Sprintf("[map[id:%s name:%s]]", rs.ID, rs.Name) {
		t.Errorf("Leseroute Unteranlage (geerbt): %v", pd)
	}

	// Start ohne Karte: Terminal-Benutzer mit Kürzel
	rec := start(map[string]string{"once": k1})
	if rep := reply(rec); rec.Code != 200 || !rep.OK || rep.Message != "Stillstand gemeldet." || rep.Again {
		t.Fatalf("Start: %d %+v", rec.Code, rep)
	}
	if n := count(`AND created_by = $2::uuid AND actor_name = 'AB' AND reason_id = $3::uuid AND ended_at IS NULL`, term, rs.ID); n != 1 {
		t.Fatalf("Stillstand nicht wie erwartet gespeichert: %d", n)
	}
	// zweiter Start mit neuer Kennung: läuft schon – 409, die Seite lädt die Anlage neu
	rec = start(map[string]string{"once": k2})
	if rep := reply(rec); rec.Code != 409 || rep.OK || rep.Step != "grund" || !rep.Reload || rep.Error != downtimeNotice("running") || count(``) != 1 {
		t.Errorf("zweiter Start: %d %+v (%d Stillstände)", rec.Code, rep, count(``))
	}
	// derselbe Start mit derselben Kennung: ok, again – kein zweiter Stillstand
	rec = start(map[string]string{"once": k1})
	if rep := reply(rec); rec.Code != 200 || !rep.OK || !rep.Again || count(``) != 1 {
		t.Errorf("Wiederholung: %d %+v (%d Stillstände)", rec.Code, rep, count(``))
	}
	// Leseroute zeigt den laufenden Stillstand
	pd, raw = plantData(plant)
	run, _ := pd["running"].(map[string]any)
	if run == nil || run["reason"] != rs.Name || !regexp.MustCompile(`^seit \d\d:\d\d Uhr$`).MatchString(fmt.Sprint(run["since"])) {
		t.Errorf("Leseroute mit laufendem Stillstand: %s", raw)
	}
	// Ende, genau einmal
	rec = finish(map[string]string{"once": k3})
	if rep := reply(rec); rec.Code != 200 || !rep.OK || rep.Message != "Stillstand beendet." || rep.Again || count(`AND ended_at IS NOT NULL`) != 1 {
		t.Errorf("Ende: %d %+v", rec.Code, rep)
	}
	rec = finish(map[string]string{"once": k3})
	if rep := reply(rec); rec.Code != 200 || !rep.OK || !rep.Again {
		t.Errorf("Ende wiederholt: %d %+v", rec.Code, rep)
	}
	// Ende ohne laufenden Stillstand: 409, neu laden
	rec = finish(map[string]string{"once": k4})
	if rep := reply(rec); rec.Code != 409 || rep.OK || rep.Step != "grund" || !rep.Reload || rep.Error != downtimeNotice("none") {
		t.Errorf("Ende ohne Stillstand: %d %+v", rec.Code, rep)
	}
	if pd, raw := plantData(plant); pd["running"] != nil || !strings.Contains(raw, `"running":null`) {
		t.Errorf("Leseroute nach dem Ende: %s", raw)
	}

	// Ablehnungen: nichts angelegt
	before := count(``)
	onceN := 0 // je Fall eine eigene Einmal-Kennung, sonst lehnt schon die Kennung ab
	for _, c := range []struct {
		what   string
		fields map[string]string
		device bool
		status int
		step   string
		text   string
		reload bool
	}{
		{"Grund einer anderen Anlage", map[string]string{"reason_id": other.ID}, true, 422, "grund", downtimeNotice("gone"), true},
		{"Grund unbekannt", map[string]string{"reason_id": "kein-grund"}, true, 422, "grund", downtimeNotice("gone"), true},
		{"fremde Anlage", map[string]string{"infra": foreign, "reason_id": other.ID}, true, 422, "wo", "Diese Anlage gibt es an diesem Terminal nicht.", false},
		{"keine Anlage", map[string]string{"infra": ""}, true, 422, "wo", terminalReportNotices["plant"], false},
		{"ohne Gerätesitzung", nil, false, 403, "grund", "Diese Seite ist nur für das Terminal selbst bestimmt.", false},
		{"angezeigte Person, keine Karte", map[string]string{"tw_person": "Anna Alt"}, true, 409, "pruefen", terminalWizPersonGone, false},
	} {
		onceN++
		f := map[string]string{"infra": plant, "reason_id": rs.ID, "name": "AB", "tw_person": "", "once": fmt.Sprintf("9%031d", onceN)}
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
		t.Errorf("Ablehnungen haben %d Stillstände angelegt", count(``)-before)
	}
	// Leseroute einer fremden Anlage: 404 mit Schritt wo
	if rec := get("/terminal/assistent/stillstand/anlage?infra=" + foreign); rec.Code != 404 {
		t.Errorf("Leseroute fremde Anlage: %d", rec.Code)
	}

	// Kartensitzung: Person der Karte ist der Akteur, das Kürzel gilt nicht; zeigt der Bildschirm eine andere Person, wird abgelehnt
	e.exec(`INSERT INTO terminal_card_sessions (terminal_user_id, person_id) VALUES ($1::uuid, $2::uuid)`, term, anna)
	rec = start(map[string]string{"once": "b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1", "tw_person": "Bert Bau"})
	if rep := reply(rec); rec.Code != 409 || rep.Person != "Anna Alt" || rep.Error != terminalWizPersonOther || count(``) != before {
		t.Errorf("angezeigt Bert, angemeldet Anna: %d %+v", rec.Code, rep)
	}
	rec = start(map[string]string{"once": "b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1", "tw_person": "Anna Alt"})
	if rep := reply(rec); rec.Code != 200 || !rep.OK || rep.Again {
		t.Fatalf("Start mit Karte: %d %+v", rec.Code, rep)
	}
	if n := count(`AND created_by = $2::uuid AND actor_name = '' AND ended_at IS NULL`, anna); n != 1 {
		t.Errorf("Akteur ist nicht die Person der Karte: %d", n)
	}
	rec = finish(map[string]string{"once": "b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2", "tw_person": "Anna Alt"})
	if rep := reply(rec); rec.Code != 200 || !rep.OK {
		t.Errorf("Ende mit Karte: %d %+v", rec.Code, rep)
	}
	e.exec(`DELETE FROM terminal_card_sessions WHERE terminal_user_id = $1::uuid`, term)

	// ohne Accept: wie bisher Weiterleitung, nicht die JSON-Antwort
	oldReq := httptest.NewRequest("POST", "/terminal/stillstand/start", strings.NewReader(url.Values{"infra": {plant}, "reason_id": {rs.ID}}.Encode()))
	oldReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = send(oldReq, true)
	if loc := rec.Header().Get("Location"); rec.Code != 303 || !strings.Contains(loc, "down=started") {
		t.Errorf("ohne Accept: %d %s", rec.Code, loc)
	}
	finish(map[string]string{"once": "c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3"})

	// Recht des Terminal-Benutzers fehlt: Leseroute nur can:false, Schreibweg 403 am Schritt grund
	e.grant(term, "downtime.edit", "", false)
	e.warm()
	if pd, _ := plantData(plant); pd["can"] != false || len(pd) != 1 {
		t.Errorf("Leseroute ohne Recht verrät mehr als can:false: %v", pd)
	}
	before = count(``)
	rec = start(map[string]string{"once": "d4d4d4d4d4d4d4d4d4d4d4d4d4d4d4d4"})
	if rep := reply(rec); rec.Code != 403 || rep.Step != "grund" || rep.OK || rep.Error == "" || count(``) != before {
		t.Errorf("ohne Recht: %d %+v", rec.Code, rep)
	}

	// Schalter aus: Seite, Leseroute und POST 404
	e.exec(`INSERT INTO terminal_settings (user_id, fn_stillstand) VALUES ($1::uuid, false) ON CONFLICT (user_id) DO UPDATE SET fn_stillstand = false`, term)
	for what, rec := range map[string]*httptest.ResponseRecorder{
		"Seite":     get("/terminal/assistent/stillstand"),
		"Leseroute": get("/terminal/assistent/stillstand/anlage?infra=" + plant),
		"POST":      start(nil),
	} {
		if rec.Code != 404 {
			t.Errorf("Schalter aus, %s: %d", what, rec.Code)
		}
	}
}
