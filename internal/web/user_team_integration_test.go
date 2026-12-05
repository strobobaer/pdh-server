//go:build integration

// Vorgesetzte und Konten ihrer Mitarbeitenden (user_team.go): Anmeldedaten und Rechte ändert nur, wer
// das Konto verwalten darf.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run UserTeam ./internal/web/
package web

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
)

// teamEnv: Vorgesetzter ohne Recht (lead) → Mitarbeiter (emp) → dessen Mitarbeiter (sub);
// lead → ranghöhere Person (high); Verwalter mit niedrigerem Rang als sein Mitarbeiter (mgr → chief).
type teamEnv struct {
	*apiEnv
	r                                         chi.Router
	lead, emp, sub, high, mgr, chief, foreign string
	role                                      map[string]string
}

func newTeamEnv(t *testing.T) *teamEnv {
	a := newAPIEnv(t)
	e := &teamEnv{apiEnv: a, role: map[string]string{}}
	mk := func(name, role, manager string) string {
		id := a.user(name, role, false)
		a.exec(`UPDATE users SET manager_id = NULLIF($2, '')::uuid, rfid_uid = $3, nextcloud_user_id = $4, email = $5, first_name = 'Vor', last_name = 'Nach',
			department = '', phone = '111', personnel_no = $6, job_title = 'Schlosser', master_notes = 'Notiz' WHERE id = $1::uuid`,
			id, manager, e.card(name), "nc-"+name+a.sfx, name+a.sfx+"@werk.test", name+a.sfx)
		e.role[id] = role
		return id
	}
	e.lead = mk("vlead", a.roleTech, "")
	e.emp = mk("vemp", a.roleTech, e.lead)
	e.sub = mk("vsub", a.roleTech, e.emp)
	e.high = mk("vhigh", a.roleMgr, e.lead)
	e.mgr = mk("vmgr", a.roleMgr, "")
	e.chief = mk("vchief", "admin", e.mgr)
	e.foreign = mk("vforeign", a.roleTech, "")
	a.warm()
	h := a.h
	h.tmpl = loadTestTemplates(t)
	e.r = chi.NewRouter()
	e.r.Get("/users", h.Users)
	e.r.Get("/users/{id}", h.UserDetailPage)
	e.r.Post("/users/save-web", h.UserSaveWeb)
	e.r.Post("/users/{id}/master", h.UserMasterSaveWeb)
	e.r.Post("/users/{id}/groups", h.UserGroupsSaveWeb)
	e.r.Post("/users/{id}/mail-notifications", h.UserMailNotificationsWeb)
	wd, err := os.Getwd()
	a.must(err)
	a.must(os.Chdir("../.."))
	t.Cleanup(func() { _ = os.Chdir(wd) })
	return e
}

func (e *teamEnv) card(name string) string { return "KARTEGEHEIM-" + name + e.sfx }

// as: Anfrage als Person. Formulare gehen wie im Browser als multipart/form-data.
func (e *teamEnv) as(uid, method, path string, form url.Values) *httptest.ResponseRecorder {
	e.t.Helper()
	var b bytes.Buffer
	mw := multipart.NewWriter(&b)
	for k, vs := range form {
		for _, v := range vs {
			e.must(mw.WriteField(k, v))
		}
	}
	e.must(mw.Close())
	req := httptest.NewRequest(method, path, &b)
	return e.do(uid, req, mw.FormDataContentType())
}

// post: einfaches Formular (application/x-www-form-urlencoded, z. B. Gruppen).
func (e *teamEnv) post(uid, path string, form url.Values) *httptest.ResponseRecorder {
	return e.do(uid, httptest.NewRequest("POST", path, strings.NewReader(form.Encode())), "application/x-www-form-urlencoded")
}

func (e *teamEnv) do(uid string, req *http.Request, ctype string) *httptest.ResponseRecorder {
	req.Header.Set("Content-Type", ctype)
	req = withUser(req, &users.User{ID: uid, Role: users.Role(e.role[uid])})
	w := httptest.NewRecorder()
	e.r.ServeHTTP(w, req)
	return w
}

// row: Anmeldedaten, Rechte und übrige Stammdaten eines Kontos, wie sie gespeichert sind.
func (e *teamEnv) row(id string) string {
	e.t.Helper()
	return e.id(`SELECT concat_ws('|', username, email, password_hash, role, is_system_user, rfid_uid, nextcloud_user_id, nextcloud_admin,
		personnel_no, job_title, cost_center_id, work_location, entry_date, exit_date, language, master_notes, live_translate, translate_lang,
		broker_tickets, broker_faults, broker_tasks, broker_maintenance, terminal_infrastructure_id, leitstand_id, mail_notifications)
		FROM users WHERE id = $1::uuid`, id)
}

func (e *teamEnv) profile(id string) string {
	e.t.Helper()
	return e.id(`SELECT concat_ws('|', first_name, last_name, department, phone, COALESCE(manager_id::text, '-'), on_call_duty, shift_locksmith_1,
		shift_locksmith_2, sharpening, heating_fill, shift_leader) FROM users WHERE id = $1::uuid`, id)
}

// way: die beiden Speicherwege; done = Antwort bei Erfolg.
type teamWay struct {
	name string
	done int
	send func(e *teamEnv, actor, target string, f url.Values) *httptest.ResponseRecorder
}

func teamWays() []teamWay {
	return []teamWay{
		{"save-web", http.StatusNoContent, func(e *teamEnv, actor, target string, f url.Values) *httptest.ResponseRecorder {
			f.Set("user_id", target)
			return e.as(actor, "POST", "/users/save-web", f)
		}},
		{"master", http.StatusSeeOther, func(e *teamEnv, actor, target string, f url.Values) *httptest.ResponseRecorder {
			f.Set("core_submitted", "1")
			return e.as(actor, "POST", "/users/"+target+"/master", f)
		}},
	}
}

func allowedForm(manager string) url.Values {
	return url.Values{"first_name": {"Neu"}, "last_name": {"Name"}, "phone": {"222"}, "department": {""}, "manager_id": {manager},
		"on_call_duty": {"on"}, "shift_locksmith_1": {"on"}, "shift_locksmith_2": {"on"}, "sharpening": {"on"}, "heating_fill": {"on"}, "shift_leader": {"on"}}
}

// Erlaubte Felder werden gespeichert, alles andere bleibt, auch wenn es im Formular fehlt.
func TestUserTeamLeadSavesAllowedFieldsOnly(t *testing.T) {
	e := newTeamEnv(t)
	for _, way := range teamWays() {
		for _, c := range []struct{ what, actor, target, manager string }{
			{"direkt", e.lead, e.emp, e.lead},
			{"indirekt", e.lead, e.sub, e.emp},
			{"ranghöherer Mitarbeiter", e.lead, e.high, e.lead},
			{"Verwalter mit niedrigerem Rang", e.mgr, e.chief, e.mgr},
		} {
			e.exec(`UPDATE users SET first_name = 'Vor', phone = '111', shift_leader = false WHERE id = $1::uuid`, c.target)
			before := e.row(c.target)
			w := way.send(e, c.actor, c.target, allowedForm(c.manager))
			if w.Code != way.done || strings.Contains(w.Header().Get("Location"), "err=") {
				t.Errorf("%s, %s: %d %s %s", way.name, c.what, w.Code, w.Header().Get("Location"), w.Body.String())
			}
			if got := e.row(c.target); got != before {
				t.Errorf("%s, %s: gesperrte Felder geändert\nvorher  %s\nnachher %s", way.name, c.what, before, got)
			}
			if got, want := e.profile(c.target), "Neu|Name||222|"+c.manager+"|t|t|t|t|t|t"; got != want {
				t.Errorf("%s, %s: Profil %s, erwartet %s", way.name, c.what, got, want)
			}
		}
	}
}

// Fehlen auch erlaubte Textfelder, bleiben sie ebenfalls stehen.
func TestUserTeamLeadMissingFieldsKeepValues(t *testing.T) {
	e := newTeamEnv(t)
	for _, way := range teamWays() {
		w := way.send(e, e.lead, e.emp, url.Values{"first_name": {"Vor"}, "last_name": {"Nach"}})
		if w.Code != way.done {
			t.Errorf("%s: %d %s", way.name, w.Code, w.Body.String())
		}
		if got, want := e.profile(e.emp), "Vor|Nach||111|"+e.lead+"|f|f|f|f|f|f"; got != want {
			t.Errorf("%s: %s, erwartet %s", way.name, got, want)
		}
	}
}

// Ein abweichender Wert in einem gesperrten Feld: 403 mit Klartext, und gar nichts wird gespeichert.
func TestUserTeamLeadDeniedFields(t *testing.T) {
	e := newTeamEnv(t)
	for _, way := range teamWays() {
		for _, c := range []struct{ key, value, label string }{
			{"email", "angreifer@x.test", "E-Mail"},
			{"email", "", "E-Mail"},
			{"password", "Neues-Geheimnis-2026!", "Passwort"},
			{"rfid_uid", "ANGREIFERKARTE", "RFID-Karte"},
			{"rfid_uid", "", "RFID-Karte"},
			{"nextcloud_user_id", "angreifer", "Nextcloud-Benutzer"},
			{"nextcloud_admin", "on", "Administrator in Nextcloud"},
			{"is_system_user", "on", "Systemnutzer"},
			{"username", "anders", "Benutzername"},
			{"role", "admin", "Rolle"},
			{"personnel_no", "999", "Personalnummer"},
			{"notes", "anders", "Notizen"},
			{"broker_tickets", "on", "Broker"},
			{"terminal_manual_login", "card_only", "Terminal"},
			{"leitstand_id", "", "Leitstand"},
		} {
			for who, p := range map[string][2]string{"Vorgesetzter": {e.lead, e.emp}, "indirekt": {e.lead, e.sub}, "ranghöher": {e.lead, e.high}, "Verwalter unter Rang": {e.mgr, e.chief}} {
				if c.key == "role" && e.role[p[1]] == c.value {
					continue
				}
				before, prof := e.row(p[1]), e.profile(p[1])
				f := allowedForm("")
				f.Set(c.key, c.value)
				w := way.send(e, p[0], p[1], f)
				if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), c.label) || !strings.Contains(w.Body.String(), "Benutzerverwaltung") {
					t.Errorf("%s, %s, %s=%q: %d %q", way.name, who, c.key, c.value, w.Code, w.Body.String())
				}
				if strings.Contains(w.Body.String(), "KARTEGEHEIM") {
					t.Errorf("%s, %s: Kartennummer in der Antwort", way.name, c.key)
				}
				if e.row(p[1]) != before || e.profile(p[1]) != prof {
					t.Errorf("%s, %s, %s=%q: trotz Ablehnung gespeichert", way.name, who, c.key, c.value)
				}
			}
		}
	}
}

// Ein noch offenes altes Formular schickt die gesperrten Felder unverändert mit: geht durch.
func TestUserTeamLeadUnchangedLockedValues(t *testing.T) {
	e := newTeamEnv(t)
	for _, way := range teamWays() {
		f := allowedForm(e.lead)
		f.Set("email", "vemp"+e.sfx+"@werk.test")
		f.Set("username", "vemp"+e.sfx)
		f.Set("password", "")
		f.Set("role", e.roleTech)
		f.Set("rfid_uid", e.card("vemp"))
		f.Set("nextcloud_user_id", "nc-vemp"+e.sfx)
		f.Set("personnel_no", "vemp"+e.sfx)
		f.Set("job_title", "Schlosser")
		f.Set("notes", "Notiz")
		before := e.row(e.emp)
		if w := way.send(e, e.lead, e.emp, f); w.Code != way.done {
			t.Errorf("%s: %d %s", way.name, w.Code, w.Body.String())
		}
		if got := e.row(e.emp); got != before {
			t.Errorf("%s: %s → %s", way.name, before, got)
		}
	}
}

// Fremde Personen und das eigene Konto ohne Recht: gesperrt wie bisher.
func TestUserTeamStrangersAndOwnAccount(t *testing.T) {
	e := newTeamEnv(t)
	for _, way := range teamWays() {
		for what, p := range map[string][2]string{"fremd": {e.lead, e.foreign}, "eigenes Konto": {e.emp, e.emp}, "nach oben": {e.emp, e.lead}, "Verwalter nach oben": {e.mgr, e.high}} {
			prof := e.profile(p[1])
			w := way.send(e, p[0], p[1], allowedForm(""))
			if ok := w.Code == http.StatusForbidden; !ok {
				t.Errorf("%s, %s: %d", way.name, what, w.Code)
			}
			if e.profile(p[1]) != prof {
				t.Errorf("%s, %s: gespeichert", way.name, what)
			}
		}
	}
}

// Verwalter (Recht und Rang) und das eigene Konto mit Recht: alles wie bisher.
func TestUserTeamManagerUnchanged(t *testing.T) {
	e := newTeamEnv(t)
	for i, way := range teamWays() {
		for _, target := range []string{e.emp, e.mgr} {
			tag := strings.Repeat("a", i+1) + target[len(target)-12:]
			f := allowedForm("")
			f.Set("username", e.id(`SELECT username FROM users WHERE id = $1::uuid`, target))
			f.Set("email", tag+"@neu.test")
			f.Set("password", "Neues-Geheimnis-2026!")
			f.Set("rfid_uid", "NEU"+tag)
			f.Set("nextcloud_user_id", "ncneu"+tag)
			f.Set("role", e.role[target])
			w := way.send(e, e.mgr, target, f)
			if w.Code != way.done || strings.Contains(w.Header().Get("Location"), "err=") {
				t.Fatalf("%s: %d %s %s", way.name, w.Code, w.Header().Get("Location"), w.Body.String())
			}
			got := e.id(`SELECT concat_ws('|', email, rfid_uid, nextcloud_user_id, first_name) FROM users WHERE id = $1::uuid`, target)
			if want := tag + "@neu.test|NEU" + tag + "|ncneu" + tag + "|Neu"; got != want {
				t.Errorf("%s: %s, erwartet %s", way.name, got, want)
			}
			if !users.VerifyPassword(e.id(`SELECT password_hash FROM users WHERE id = $1::uuid`, target), "Neues-Geheimnis-2026!") {
				t.Errorf("%s: Passwort nicht gesetzt", way.name)
			}
		}
	}
}

// Dienstliche Rufnummern gehören zum Telefon.
func TestUserTeamLeadPhones(t *testing.T) {
	e := newTeamEnv(t)
	f := allowedForm(e.lead)
	f.Set("phone_internal", "33")
	f.Set("phone_mobile", "0170 1")
	if w := e.as(e.lead, "POST", "/users/"+e.emp+"/master", f); w.Code != http.StatusSeeOther {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	if got := e.id(`SELECT phone_internal || '|' || phone_mobile FROM users WHERE id = $1::uuid`, e.emp); got != "33|0170 1" {
		t.Errorf("Rufnummern: %s", got)
	}
}

// Gruppen machen an Vorgängen beteiligt (Rechte), E-Mail-Statusmeldungen gehören zum Konto.
func TestUserTeamGroupsAndMail(t *testing.T) {
	e := newTeamEnv(t)
	g := e.id(`INSERT INTO user_groups (name) VALUES ($1) RETURNING id::text`, "vgrp"+e.sfx)
	t.Cleanup(func() { _, _ = e.pool.Exec(e.ctx, `DELETE FROM user_groups WHERE id = $1::uuid`, g) })
	member := func(id string) string {
		return e.id(`SELECT count(*)::text FROM user_group_members WHERE user_id = $1::uuid`, id)
	}
	for _, p := range [][2]string{{e.lead, e.emp}, {e.mgr, e.chief}} {
		if w := e.post(p[0], "/users/"+p[1]+"/groups", url.Values{"group_ids": {g}}); w.Code != http.StatusForbidden || member(p[1]) != "0" {
			t.Errorf("Gruppen durch Vorgesetzten: %d, Gruppen %s", w.Code, member(p[1]))
		}
		if w := e.as(p[0], "POST", "/users/"+p[1]+"/mail-notifications", url.Values{"on": {"1"}}); w.Code != http.StatusForbidden {
			t.Errorf("Statusmeldungen durch Vorgesetzten: %d", w.Code)
		}
	}
	if w := e.post(e.mgr, "/users/"+e.emp+"/groups", url.Values{"group_ids": {g}}); w.Code != http.StatusSeeOther || member(e.emp) != "1" {
		t.Errorf("Gruppen durch Verwalter: %d", w.Code)
	}
	if w := e.as(e.emp, "POST", "/users/"+e.emp+"/mail-notifications", url.Values{"on": {"1"}}); w.Code != http.StatusOK {
		t.Errorf("eigene Statusmeldungen: %d", w.Code)
	}
}

// Kartennummer, Kennwortfeld und Nextcloud-Kennung stehen für Vorgesetzte nicht im HTML.
func TestUserTeamPagesHideLogin(t *testing.T) {
	e := newTeamEnv(t)
	secret := []string{"KARTEGEHEIM", `name="password"`, `name="rfid_uid"`, `name="nextcloud_user_id"`, `name="is_system_user"`, `name="email"`, "nc-vemp", "nc-vchief", "nc-vhigh", "nc-vsub"}
	for _, p := range [][2]string{{e.lead, e.emp}, {e.lead, e.sub}, {e.lead, e.high}, {e.mgr, e.chief}} {
		w := e.as(p[0], "GET", "/users/"+p[1], nil)
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `action="/users/`+p[1]+`/master"`) {
			t.Fatalf("Detailseite: %d", w.Code)
		}
		for _, s := range append(secret, "/users/"+p[1]+"/groups", "mail-notifications", "/terminal-pin", "/password-change") {
			if strings.Contains(w.Body.String(), s) {
				t.Errorf("Detailseite für Vorgesetzte enthält %q", s)
			}
		}
		if !strings.Contains(w.Body.String(), "Anmeldedaten ändert die Benutzerverwaltung.") {
			t.Error("Hinweis fehlt")
		}
	}
	list := e.as(e.lead, "GET", "/users", nil).Body.String()
	if !strings.Contains(list, `data-id="`+e.emp+`"`) || !strings.Contains(list, `data-id="`+e.sub+`"`) {
		t.Fatal("Mitarbeitende fehlen in der Liste")
	}
	for _, s := range append(secret, "data-rfid", "data-nextcloud", `data-can-manage="true"`, `id="user-form"`) {
		if strings.Contains(list, s) {
			t.Errorf("Benutzerliste für Vorgesetzte enthält %q", s)
		}
	}
	// Verwalter: Liste mit dem Bearbeiten-Fenster; die Karte der ranghöheren Person bleibt weg, die des eigenen Kontos ist da
	list = e.as(e.mgr, "GET", "/users", nil).Body.String()
	for s, want := range map[string]bool{e.card("vemp"): true, e.card("vmgr"): true, e.card("vchief"): false, e.card("vhigh"): false, `id="user-form"`: true} {
		if strings.Contains(list, s) != want {
			t.Errorf("Benutzerliste des Verwalters, %q: erwartet %v", s, want)
		}
	}
	page := e.as(e.mgr, "GET", "/users/"+e.emp, nil).Body.String()
	for _, s := range []string{e.card("vemp"), `name="password"`, `name="email"`, `name="is_system_user"`, "/users/" + e.emp + "/groups"} {
		if !strings.Contains(page, s) {
			t.Errorf("Detailseite des Verwalters: %q fehlt", s)
		}
	}
	// Person selbst ohne Recht: kein Stammdaten-Formular, keine Karte (wie bisher)
	page = e.as(e.emp, "GET", "/users/"+e.emp, nil).Body.String()
	if strings.Contains(page, "KARTEGEHEIM") || strings.Contains(page, `action="/users/`+e.emp+`/master"`) || !strings.Contains(page, "mail-notifications") {
		t.Error("eigenes Konto verändert")
	}
}
