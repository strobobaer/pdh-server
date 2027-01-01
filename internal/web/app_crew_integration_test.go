//go:build integration

// Team-Gerät der PDH-App (app_crew.go) gegen eine echte PostgreSQL.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run TestAppCrew ./internal/web/
package web

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
)

type appCrewEnv struct {
	*appStockEnv
	crew, actor, at string // Kopfzeilen der nächsten Anfragen
	third           string
}

// newAppCrewEnv: Team aus drei Personen (uid, other, third); other und third bekommen dieselben Rechte wie uid.
func newAppCrewEnv(t *testing.T) *appCrewEnv {
	s := &appCrewEnv{appStockEnv: newAppMoreEnv(t)}
	h := s.h
	r := s.router.(*chi.Mux)
	g, w := r.With(h.AppAuth), r.With(h.AppAuth, h.AppWrite)
	g.Get("/api/app/v1/work", h.AppWorkAPI)
	w.Post("/api/app/v1/crew", h.AppCrewAPI)
	w.Post("/api/app/v1/work/{type}/{id}/start", h.AppWorkStartAPI)
	w.Post("/api/app/v1/work/{type}/{id}/actions", h.AppWorkActionAPI)
	w.Post("/api/app/v1/work/{type}/{id}/comments", h.AppWorkCommentAPI)
	w.Post("/api/app/v1/work/{type}/{id}/join", h.AppWorkJoinAPI)
	w.Post("/api/app/v1/work/{type}/{id}/leave", h.AppWorkLeaveAPI)
	w.Post("/api/app/v1/stock/bookings", h.AppStockBookAPI)
	s.router = http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		for k, v := range map[string]string{"X-PDH-Crew": s.crew, "X-PDH-Actor": s.actor, "X-PDH-Crew-At": s.at} {
			if v != "" {
				q.Header.Set(k, v)
			}
		}
		r.ServeHTTP(w, q)
	})
	s.third = s.user("dritte", "worker", false)
	for i, u := range []string{s.other, s.third} {
		s.exec(`UPDATE users SET first_name = $2, last_name = 'Team' WHERE id = $1::uuid`, u, []string{"Olaf", "Dora"}[i])
		s.exec(`INSERT INTO user_group_members (group_id, user_id) VALUES ($1::uuid, $2::uuid)`, s.group, u)
		s.same(u)
	}
	s.exec(`UPDATE app_devices SET team = true, group_id = $2::uuid WHERE id = $1::uuid`, s.devID, s.group)
	s.setTeam("1")
	t.Cleanup(func() {
		s.setTeam("0")
		_, _ = s.pool.Exec(s.ctx, `DELETE FROM time_entries WHERE user_id = $1::uuid`, s.third)
	})
	s.warm()
	return s
}

// same gibt u die Einzelrechte von uid.
func (s *appCrewEnv) same(u string) {
	s.exec(`DELETE FROM user_permissions WHERE user_id = $1::uuid`, u)
	s.exec(`INSERT INTO user_permissions (user_id, permission_id, granted, department_id)
		SELECT $1::uuid, permission_id, granted, department_id FROM user_permissions WHERE user_id = $2::uuid`, u, s.uid)
	s.warm()
}

func (s *appCrewEnv) setTeam(v string) {
	_, err := s.pool.Exec(s.ctx, `INSERT INTO app_settings (key, value, updated_at) VALUES ($1, $2, now())
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`, keyAppTeam, v)
	s.must(err)
}

func (s *appCrewEnv) pick(ids ...string) {
	s.t.Helper()
	s.crew, s.actor, s.at = "", "", ""
	s.crew = s.do("crew", map[string]any{"members": ids}, 200, "")["id"].(string)
}

func TestAppCrewPick(t *testing.T) {
	s := newAppCrewEnv(t)
	me := s.lib("me", 200)
	team := me["team"].(map[string]any)
	if team["crew"] != nil || len(team["people"].([]any)) != 3 || me["user"].(map[string]any)["id"] != "" {
		t.Fatalf("ohne auswahl: %v", me)
	}
	if m := s.lib("work", 428); m["code"] != "app_crew_required" {
		t.Errorf("ohne auswahl: %v", m)
	}
	outsider := s.user("fremd", "worker", false)
	for _, ids := range [][]string{nil, {outsider}, {s.uid, "x"}} {
		s.do("crew", map[string]any{"members": ids}, 422, "")
	}
	once := s.once()
	body := map[string]any{"members": []string{s.other, s.uid, s.other}}
	a, b := s.do("crew", body, 200, once), s.do("crew", body, 200, once)
	if a["id"] != b["id"] || len(b["members"].([]any)) != 2 || b["members"].([]any)[0] != s.other {
		t.Errorf("wiederholt: %v %v", a, b)
	}
	s.crew = a["id"].(string)
	me = s.lib("me", 200)
	if me["user"].(map[string]any)["id"] != s.other || me["team"].(map[string]any)["crew"] == nil {
		t.Errorf("die zuerst gewählte person handelt: %v", me)
	}
	s.actor = s.uid
	if id := s.lib("me", 200)["user"].(map[string]any)["id"]; id != s.uid {
		t.Errorf("handelnde person: %v", id)
	}
	s.actor = s.third
	s.lib("work", 428)
	s.actor = ""
	// abgelaufen: lesen nie, geschriebenes nur aus der Zeit der Auswahl
	s.seed()
	act := "work/ticket/" + s.idOf("tickets", "Ticket") + "/comments"
	s.exec(`UPDATE app_crews SET created_at = now() - interval '14 hours', expires_at = now() - interval '2 hours' WHERE id = $1::uuid`, s.crew)
	s.lib("work", 428)
	s.do(act, map[string]any{"text": "zu spaet"}, 428, "")
	s.at = time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	s.do(act, map[string]any{"text": "zu spaet"}, 428, "")
	s.at = time.Now().Add(-3 * time.Hour).UTC().Format(time.RFC3339)
	s.lib("work", 428)
	s.do(act, map[string]any{"text": "ohne Netz erfasst"}, 200, "")
	// aus dem Team genommen, höhere Rolle, deaktiviert
	s.pick(s.uid, s.other)
	s.exec(`DELETE FROM user_group_members WHERE group_id = $1::uuid AND user_id = $2::uuid`, s.group, s.other)
	s.lib("work", 428)
	s.exec(`INSERT INTO user_group_members (group_id, user_id) VALUES ($1::uuid, $2::uuid)`, s.group, s.other)
	s.lib("work", 200)
	s.exec(`UPDATE users SET role = 'admin' WHERE id = $1::uuid`, s.other)
	s.lib("work", 428)
	s.crew = ""
	s.do("crew", map[string]any{"members": []string{s.other}}, 422, "")
	s.exec(`UPDATE users SET role = 'worker' WHERE id = $1::uuid`, s.other)
	s.pick(s.uid, s.other)
	s.exec(`UPDATE users SET active = false WHERE id = $1::uuid`, s.other)
	s.lib("work", 428)
	s.exec(`UPDATE users SET active = true WHERE id = $1::uuid`, s.other)
	// fremde Auswahl
	good := s.crew
	s.crew = s.third
	s.lib("work", 428)
	s.crew = good
	// ausgeschaltet oder ohne Gruppe
	s.setTeam("0")
	if m := s.lib("me", 403); m["code"] != "app_team_off" {
		t.Errorf("aus: %v", m)
	}
	s.setTeam("1")
	s.exec(`UPDATE app_devices SET group_id = NULL WHERE id = $1::uuid`, s.devID)
	s.lib("me", 403)
	s.exec(`UPDATE app_devices SET group_id = $2::uuid WHERE id = $1::uuid`, s.devID, s.group)
	s.exec(`UPDATE users SET active = false WHERE id = $1::uuid`, s.uid)
	s.lib("me", 403)
	s.exec(`UPDATE users SET active = true WHERE id = $1::uuid`, s.uid)
	// persönliches Gerät kennt keine Auswahl
	s.exec(`UPDATE app_devices SET team = false WHERE id = $1::uuid`, s.devID)
	if m := s.lib("me", 200); m["team"] != nil || m["user"].(map[string]any)["id"] != s.uid {
		t.Errorf("persönlich: %v", m)
	}
	s.do("crew", map[string]any{"members": []string{s.uid}}, 403, "")
}

func TestAppCrewWork(t *testing.T) {
	s := newAppCrewEnv(t)
	s.seed()
	fid := s.idOf("faults", "Stoerung")
	names := func() []string {
		var out []string
		for _, x := range s.lib("work", 200)["items"].([]any) {
			if n, ok := strings.CutSuffix(fmt.Sprint(x.(map[string]any)["title"]), " "+s.sfx); ok {
				out = append(out, n)
			}
		}
		slices.Sort(out)
		return out
	}
	s.pick(s.other, s.uid)
	if got := names(); !slices.Equal(got, []string{"Aufgabe", "Stoerung", "Ticket", "Wartung"}) {
		t.Errorf("liste: %v", got)
	}
	// was eine Person nicht sieht, sieht das Team nicht
	s.pick(s.third, s.uid) // nicht beteiligt (other hat alles erstellt)
	s.grantOnly(s.third, "maintenance.view", false)
	if got := names(); slices.Contains(got, "Wartung") {
		t.Errorf("fremdes recht: %v", got)
	}
	s.same(s.third)
	// Abteilungsgrenze: Vorgang einer fremden Abteilung
	dA, dB := s.dept("KA"), s.dept("KB")
	s.exec(`UPDATE infrastructure SET department_id = $2::uuid WHERE id = $1::uuid`, s.infra, dA)
	s.exec(`UPDATE users SET department_id = $2::uuid WHERE id = $1::uuid`, s.uid, dA)
	s.exec(`UPDATE users SET department_id = $2::uuid WHERE id = $1::uuid`, s.third, dB)
	s.exec(`DELETE FROM user_permissions WHERE user_id = $1::uuid AND permission_id IN (SELECT id FROM permissions WHERE key = ANY($2))`, s.third, workViewPerms["fault"])
	for _, p := range workViewPerms["fault"] {
		s.grant(s.third, p, dB, true)
	}
	s.warm()
	s.lib("work/fault/"+fid, 403)
	if got := names(); slices.Contains(got, "Stoerung") {
		t.Errorf("fremde abteilung: %v", got)
	}
	s.pick(s.uid)
	s.lib("work/fault/"+fid, 200)
	s.exec(`UPDATE infrastructure SET department_id = NULL WHERE id = $1::uuid`, s.infra)
	s.exec(`UPDATE users SET department_id = NULL WHERE id = ANY($1::uuid[])`, []string{s.uid, s.third})
	s.same(s.third)
	s.pick(s.uid, s.other)
	// Beginnen macht alle zuständig, Einträge nennen alle
	p := "work/fault/" + fid
	s.exec(`UPDATE faults SET status = 'detected' WHERE id = $1::uuid`, fid)
	s.do(p+"/start", map[string]any{}, 200, "")
	inv := func() int {
		return s.count(`SELECT count(*) FROM record_assignees WHERE ref_type = 'fault' AND ref_id = $1::uuid AND user_id = ANY($2::uuid[])`, fid, []string{s.uid, s.other})
	}
	if n := inv(); n != 2 {
		t.Errorf("zuständig nach beginnen: %d", n)
	}
	s.do(p+"/actions", map[string]any{"text": "Lager getauscht"}, 200, "")
	s.do("work/ticket/"+s.idOf("tickets", "Ticket")+"/comments", map[string]any{"text": "laeuft wieder"}, 200, "")
	if n := s.count(`SELECT count(*) FROM record_history WHERE ref_type = 'ticket' AND origin_via = $1 AND place = $2`, appCrewOrigin, "G"+s.sfx); n != 1 {
		t.Errorf("verlauf am ticket: %d", n)
	}
	if n := s.count(`SELECT count(*) FROM fault_actions WHERE fault_id = $1::uuid AND description LIKE '%Lager getauscht%Olaf Team%'`, fid); n != 1 {
		t.Errorf("maßnahme nennt die übrigen nicht: %d", n)
	}
	if n := s.count(`SELECT count(*) FROM record_history WHERE ref_id = $1::uuid AND origin_via = $2 AND message LIKE '%Erika Muster, Olaf Team%'`, fid, appCrewOrigin); n != 2 {
		t.Errorf("verlauf: %d", n)
	}
	s.do(p+"/leave", map[string]any{}, 200, "")
	if n := inv(); n != 0 {
		t.Errorf("herausgenommen: %d", n)
	}
	s.do(p+"/join", map[string]any{}, 200, "")
	if n := inv(); n != 2 {
		t.Errorf("dazugekommen: %d", n)
	}
	// Abschluss: Zeit für alle, sofort gültig; ein weiterer Kollege bleibt unbestätigt
	if got := fmt.Sprint(s.lib(p+"/complete", 200)["colleagues"]); strings.Contains(got, s.other) || !strings.Contains(got, s.third) {
		t.Errorf("angebotene kollegen: %s", got)
	}
	body := map[string]any{"minutes": 30, "start": time.Now().Add(-3 * time.Hour).Format("2006-01-02T15:04"), "comment": "Fehler gesucht", "colleagues": []string{s.third}}
	s.do(p+"/complete", body, 200, "")
	valid := func(u string) int {
		return s.count(`SELECT count(*) FROM time_entries WHERE user_id = $1::uuid AND NOT pending`, u)
	}
	if valid(s.uid) != 1 || valid(s.other) != 1 || valid(s.third) != 0 || s.booked(s.third) != 1 {
		t.Error("zeiten beim abschluss")
	}
	if m := s.do(p+"/complete", body, 409, ""); m["code"] != "app_conflict" {
		t.Errorf("überschneidung: %v", m)
	}
}

func (s *appCrewEnv) grantOnly(u, perm string, on bool) {
	s.exec(`DELETE FROM user_permissions WHERE user_id = $1::uuid AND permission_id = (SELECT id FROM permissions WHERE key = $2)`, u, perm)
	s.grant(u, perm, "", on)
	s.warm()
}

func TestAppCrewTime(t *testing.T) {
	s := newAppCrewEnv(t)
	s.seed()
	// at(3) ist jetzt, jede Stufe weniger eine Minute später: so liegt alles im laufenden Monat, auch am Monatsersten früh
	first := monthSlot(0)
	at := func(h int) string { return local(first.Add(time.Duration(3-h) * time.Minute)) }
	s.pick(s.uid, s.other)
	body := map[string]any{"start": at(3), "end": at(2), "kind": "other", "note": "Schichtübergabe"}
	once := s.once()
	for range 2 { // auch die Wiederholung nach verlorener Antwort nennt alle Einträge
		if m := s.do("time/entries", body, 200, once); len(m["entries"].([]any)) != 2 || len(m["people"].([]any)) != 2 {
			t.Errorf("einträge: %v", m)
		}
	}
	if s.booked(s.uid) != 1 || s.booked(s.other) != 1 || s.count(`SELECT count(*) FROM time_entries WHERE user_id = $1::uuid AND pending`, s.other) != 0 {
		t.Error("zeit nicht je einmal gebucht")
	}
	// Olaf ist belegt: niemand bekommt etwas, die Antwort nennt ihn
	s.exec(`DELETE FROM time_entries WHERE user_id = $1::uuid`, s.uid)
	m := s.do("time/entries", body, 409, "")
	if !strings.Contains(fmt.Sprint(m["error"]), "Olaf Team") || strings.Contains(fmt.Sprint(m["error"]), "Erika") || s.booked(s.uid) != 0 {
		t.Errorf("belegt: %v", m)
	}
	day := s.lib("time/day?d="+first.Format("2006-01-02"), 200)
	team := day["team"].([]any)
	if len(team) != 1 || len(team[0].(map[string]any)["busy"].([]any)) == 0 || strings.Contains(fmt.Sprint(team), "Schicht") {
		t.Errorf("belegte zeiten: %v", team)
	}
	s.exec(`DELETE FROM time_entries WHERE user_id = $1::uuid`, s.other)
	// Zurücknehmen: die Antwort nennt je Person ihren Eintrag
	m = s.do("time/entries", body, 200, "")
	for _, x := range m["entries"].([]any) {
		e := x.(map[string]any)
		s.actor = e["user"].(string)
		s.do("time/entries/"+e["id"].(string)+"/remove", map[string]any{}, 200, "")
	}
	s.actor = ""
	if s.booked(s.uid) != 0 || s.booked(s.other) != 0 {
		t.Error("nicht für beide zurückgenommen")
	}
	// Abbruch bei der zweiten Person nimmt die erste zurück
	s.grantOnly(s.other, "time.track", false)
	ref := map[string]any{"start": at(3), "end": at(2), "kind": "ref", "ref_type": "fault", "id": s.idOf("faults", "Stoerung"), "note": "x"}
	if rec, _ := s.post("/api/app/v1/time/entries", ref, ""); rec.Code == 200 && s.booked(s.other) != 1 || rec.Code != 200 && s.booked(s.uid)+s.booked(s.other) != 0 {
		t.Errorf("halb gebucht: %d %s", rec.Code, rec.Body.String())
	}
}

// TestAppCrewOwnText: die Zeit gilt sofort, den Text trägt jede Person selbst nach.
func TestAppCrewOwnText(t *testing.T) {
	s := newAppCrewEnv(t)
	s.seed()
	// at(6) ist jetzt, jede Stufe weniger eine Minute später: so liegt alles im laufenden Monat, auch am Monatsersten früh
	first := monthSlot(0)
	at := func(h int) string { return local(first.Add(time.Duration(6-h) * time.Minute)) }
	s.pick(s.uid, s.other)
	r := chi.NewRouter()
	r.Post("/time/{id}/text", s.h.TimeTextWeb)
	r.Post("/time/{id}/edit-web", s.h.TimeEditWeb)
	write := func(u, path string, v url.Values) int {
		q := httptest.NewRequest("POST", path, strings.NewReader(v.Encode()))
		q.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, withUser(q, &users.User{ID: u, Role: "worker"}))
		return rec.Code
	}
	open := func(u string) int {
		return s.count(`SELECT count(*) FROM time_entries WHERE user_id = $1::uuid AND text_open AND NOT pending`, u)
	}
	desc := func(id string) string {
		return s.id(`SELECT description || CASE WHEN text_open THEN ' (offen)' ELSE '' END FROM time_entries WHERE id = $1::uuid`, id)
	}
	entries := func(m map[string]any) map[string]string {
		out := map[string]string{}
		for _, x := range m["entries"].([]any) {
			e := x.(map[string]any)
			out[e["user"].(string)] = e["id"].(string)
		}
		return out
	}
	fid := s.idOf("faults", "Stoerung")
	got := entries(s.do("time/entries", map[string]any{"start": at(6), "end": at(5), "kind": "ref", "ref_type": "fault", "id": fid, "note": "zählt nicht", "own_text": true}, 200, ""))
	mine, his := got[s.uid], got[s.other]
	if open(s.uid) != 1 || open(s.other) != 1 || strings.Contains(desc(mine), "zählt nicht") {
		t.Fatalf("nicht offen: %q %q", desc(mine), desc(his))
	}
	// nur die eigene Buchung, nur einmal, nie leer
	path := "/time/" + his + "/text"
	for _, c := range []struct {
		user, text string
		want       int
	}{{s.uid, "fremd", 404}, {s.other, "  ", 400}, {s.other, strings.Repeat("ä", 501), 400}, {s.other, "Dichtung  getauscht", 204}, {s.other, "noch einmal", 404}} {
		if code := write(c.user, path, url.Values{"text": {c.text}}); code != c.want {
			t.Errorf("%q: %d statt %d", c.text, code, c.want)
		}
	}
	if d := desc(his); !strings.HasPrefix(d, "Störung: Stoerung") || !strings.HasSuffix(d, " – Dichtung getauscht") {
		t.Errorf("text: %q", d)
	}
	// Die Seite der Person bietet das Nachtragen an, die andere hat nichts mehr offen
	page := func(u string) TimePageData {
		d := TimePageData{Entries: []TimeEntryView{{ID: mine}, {ID: his}}}
		s.h.timeTextOpen(withUser(httptest.NewRequest("GET", "/time", nil), &users.User{ID: u, Role: "worker"}), &d)
		return d
	}
	if d := page(s.uid); len(d.TextOpen) != 1 || d.TextOpen[0].ID != mine || !d.Entries[0].TextOpen || d.Entries[1].TextOpen {
		t.Errorf("karte: %+v", d.TextOpen)
	}
	if d := page(s.other); len(d.TextOpen) != 0 {
		t.Errorf("karte trotz text: %+v", d.TextOpen)
	}
	// Bearbeiten: nur ein geänderter Text gilt als nachgetragen
	form := url.Values{"started_at": {at(6)}, "ended_at": {at(5)}, "description": {strings.TrimSuffix(desc(mine), " (offen)")}}
	if code := write(s.uid, "/time/"+mine+"/edit-web", form); code != 200 || open(s.uid) != 1 {
		t.Errorf("unverändert: %d, offen %d", code, open(s.uid))
	}
	form.Set("description", "Selbst geschrieben")
	if code := write(s.uid, "/time/"+mine+"/edit-web", form); code != 200 || open(s.uid) != 0 {
		t.Errorf("geändert: %d, offen %d", code, open(s.uid))
	}
	// Sonstiges geht ohne Text; ohne own_text gilt die Notiz für alle
	got = entries(s.do("time/entries", map[string]any{"start": at(4), "end": at(3), "kind": "other", "own_text": true}, 200, ""))
	if write(s.uid, "/time/"+got[s.uid]+"/text", url.Values{"text": {"Rundgang"}}) != 204 || desc(got[s.uid]) != "Rundgang" {
		t.Errorf("sonstiges: %q", desc(got[s.uid]))
	}
	got = entries(s.do("time/entries", map[string]any{"start": at(3), "end": at(2), "kind": "other", "note": "Aufgeräumt"}, 200, ""))
	if desc(got[s.uid]) != "Aufgeräumt" || desc(got[s.other]) != "Aufgeräumt" {
		t.Errorf("text für alle: %q %q", desc(got[s.uid]), desc(got[s.other]))
	}
	// Abschluss-Assistent: offen nur bei den Gewählten, nicht beim dazugewählten Kollegen
	before := open(s.uid)
	s.do("work/fault/"+fid+"/complete", map[string]any{"minutes": 30, "start": local(recentSlot(0)), "comment": "Fehler gesucht", "colleagues": []string{s.third}, "own_text": true}, 200, "")
	if open(s.uid) != before+1 || s.count(`SELECT count(*) FROM time_entries WHERE user_id = $1::uuid AND text_open`, s.other) != 2 ||
		s.count(`SELECT count(*) FROM time_entries WHERE user_id = $1::uuid AND text_open`, s.third) != 0 || s.booked(s.third) != 1 {
		t.Error("assistent: offene texte")
	}
}

func TestAppCrewStockAndChat(t *testing.T) {
	s := newAppCrewEnv(t)
	s.seed()
	node := s.node("Regal ", "regal", "", "")
	part := s.part("Lager ", node, 5)
	s.allow("inventory.view", "inventory.book", "chat.use")
	s.pick(s.uid, s.other)
	body := map[string]any{"art": "out", "ref": "fault:" + s.idOf("faults", "Stoerung"), "items": appPos(part, node, "1")}
	if rec, _ := s.post("/api/app/v1/stock/bookings", body, ""); rec.Code != 403 {
		t.Errorf("nur eine person darf buchen: %d", rec.Code)
	}
	s.same(s.other)
	in := map[string]any{"art": "in", "items": appPos(part, node, "2")}
	s.do("stock/bookings", in, 200, "")
	if q := s.qty(part, node); q != 7 {
		t.Errorf("einmal gebucht: %v", q)
	}
	if n := s.count(`SELECT count(*) FROM stock_movements WHERE part_id = $1::uuid AND notes LIKE '%Olaf Team%'`, part); n != 1 {
		t.Errorf("namen an der buchung: %d", n)
	}
	// Chat
	conv := func(kind, name string, who ...string) string {
		id := s.id(`INSERT INTO chat_conversations (kind, name) VALUES ($1, $2) RETURNING id::text`, kind, name+s.sfx)
		t.Cleanup(func() { _, _ = s.pool.Exec(s.ctx, `DELETE FROM chat_conversations WHERE id = $1::uuid`, id) })
		for _, u := range who {
			s.exec(`INSERT INTO chat_members (conversation_id, user_id) VALUES ($1::uuid, $2::uuid)`, id, u)
		}
		return id
	}
	both, mine := conv("group", "alle", s.uid, s.other), conv("group", "nur eine", s.uid)
	private := conv("direct", "", s.uid, s.other)
	got := fmt.Sprint(s.lib("chat", 200))
	if !strings.Contains(got, both) || strings.Contains(got, mine) || strings.Contains(got, private) {
		t.Errorf("unterhaltungen: %s", got)
	}
	for _, id := range []string{mine, private} {
		s.lib("chat/"+id+"/messages", 404)
		s.do("chat/"+id+"/messages", map[string]any{"body": "x"}, 404, "")
	}
	s.do("chat/direct", map[string]any{"user": s.third}, 403, "")
	s.actor = s.other
	s.do("chat/"+both+"/messages", map[string]any{"body": "von Olaf"}, 200, "")
	if n := s.count(`SELECT count(*) FROM chat_messages WHERE conversation_id = $1::uuid AND user_id = $2::uuid`, both, s.other); n != 1 {
		t.Errorf("absender: %d", n)
	}
	s.actor = s.uid
	if n := s.lib("chat/unread", 200)["unread"]; n != 1.0 {
		t.Errorf("ungelesen: %v", n)
	}
}

func TestAppCrewSign(t *testing.T) {
	e := newAFEnv(t)
	g := e.id(`INSERT INTO user_groups (name) VALUES ($1) RETURNING id::text`, "FG"+e.sfx)
	d := e.dev(e.user)
	e.exec(`INSERT INTO user_group_members (group_id, user_id) VALUES ($1::uuid, $2::uuid), ($1::uuid, $3::uuid)`, g, e.user, e.other)
	e.exec(`UPDATE app_devices SET team = true, group_id = $2::uuid WHERE id = $1::uuid`, d.id, g)
	e.exec(`INSERT INTO app_settings (key, value) VALUES ($1, '1') ON CONFLICT (key) DO UPDATE SET value = '1'`, keyAppTeam)
	crew := e.id(`INSERT INTO app_crews (device_id, expires_at) VALUES ($1::uuid, now() + interval '1 hour') RETURNING id::text`, d.id)
	e.exec(`INSERT INTO app_crew_members (crew_id, user_id, pos) VALUES ($1::uuid, $2::uuid, 1), ($1::uuid, $3::uuid, 2)`, crew, e.user, e.other)
	inner := e.art
	e.art = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Header.Set("X-PDH-Crew", crew)
		inner.ServeHTTP(w, r)
	})
	t.Cleanup(func() {
		_, _ = e.pool.Exec(e.ctx, `UPDATE app_settings SET value = '0' WHERE key = $1`, keyAppTeam)
		_, _ = e.pool.Exec(e.ctx, `DELETE FROM user_groups WHERE id = $1::uuid`, g)
	})
	cid := e.uuid()
	if code, m := e.create(e.user, cid, afFull); code != 200 {
		t.Fatalf("entwurf: %d %v", code, m)
	} else {
		sign := func(who string) (int, map[string]any) {
			return e.file(e.user, cid, e.uuid(), fmt.Sprintf("kind=sign&key=unterschrift&version=%d%s", afVersion(m), who), afSignBody(t, afSignPNG(t), afFull))
		}
		for _, who := range []string{"", "&signer=" + e.outsider} {
			c, a := sign(who)
			e.want(c, a, 422, "app_invalid_input")
		}
		if c, a := sign("&signer=" + e.other); c != 200 {
			t.Fatalf("unterschrift: %d %v", c, a)
		}
	}
	if n := e.count(`SELECT count(*) FROM form_signatures s JOIN form_instances i ON i.id = s.instance_id WHERE i.created_by = $1::uuid AND s.signer_user_id = $2::uuid`, e.user, e.other); n != 1 {
		t.Errorf("unterschrieben hat nicht die gewählte person: %d", n)
	}
}

func TestAppCrewApprove(t *testing.T) {
	e := newAppAdmEnv(t)
	dept, foreign := e.dept("T"), e.dept("F")
	admin := e.au("tadm", "admin", "")
	mgr := e.au("tmgr", "manager", dept)
	e.grant(mgr.ID, permAppAdmin, dept, true)
	lead, far := e.au("tlead", "technician", dept), e.au("tfar", "viewer", foreign)
	e.warm()
	group := func(name string, who ...string) string {
		id := e.id(`INSERT INTO user_groups (name) VALUES ($1) RETURNING id::text`, name+e.sfx)
		t.Cleanup(func() { _, _ = e.pool.Exec(e.ctx, `DELETE FROM user_groups WHERE id = $1::uuid`, id) })
		for _, u := range who {
			e.exec(`INSERT INTO user_group_members (group_id, user_id) VALUES ($1::uuid, $2::uuid)`, id, u)
		}
		return id
	}
	own, mixed, empty := group("Eigen", lead.ID), group("Gemischt", lead.ID, far.ID), group("Leer")
	set := func(v string) {
		e.exec(`INSERT INTO app_settings (key, value) VALUES ($1, $2) ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`, keyAppTeam, v)
	}
	t.Cleanup(func() { _, _ = e.pool.Exec(e.ctx, `UPDATE app_settings SET value = '0' WHERE key = $1`, keyAppTeam) })
	set("0")
	rq := e.request(dept)
	form := func(g string) url.Values {
		return url.Values{"confirm_code": {rq.Code}, "user_id": {lead.ID}, "types[]": {"fault"}, "kind": {"team"}, "group_id": {g}, "may_create": {"on"}}
	}
	page := func() string { return e.do("GET", "/app/requests/"+rq.ID, mgr, nil).Body.String() }
	post := func(g string) *httptest.ResponseRecorder {
		return e.do("POST", "/app/requests/"+rq.ID+"/approve", mgr, form(g))
	}
	if strings.Contains(page(), `name="kind" value`) || post(own).Code != 422 {
		t.Error("ausgeschaltet und trotzdem möglich")
	}
	set("1")
	if p := page(); !strings.Contains(p, own) || strings.Contains(p, mixed) || strings.Contains(p, empty) {
		t.Error("wählbare teams")
	}
	for _, g := range []string{"", "x", mixed, empty} {
		if rec := post(g); rec.Code != 422 || !strings.Contains(rec.Body.String(), "Bitte ein Team wählen.") {
			t.Errorf("%q: %d", g, rec.Code)
		}
	}
	if rec := post(own); rec.Code != http.StatusSeeOther {
		t.Fatalf("freigeben: %d %.300s", rec.Code, rec.Body.String())
	}
	if n := e.count(`SELECT count(*) FROM app_devices WHERE request_id = $1::uuid AND team AND may_create AND group_id = $2::uuid AND user_id = $3::uuid`, rq.ID, own, lead.ID); n != 1 {
		t.Error("gerät nicht als team-gerät angelegt")
	}
	if p := e.do("GET", "/app/devices", admin, nil).Body.String(); !strings.Contains(p, "Team-Gerät: Eigen"+e.sfx) || !strings.Contains(p, `name="team"`) {
		t.Error("geräteliste ohne team")
	}
}
