//go:build integration

// Vorgesetzte und Konten ihrer Mitarbeitenden (user_team.go): Anmeldedaten und Rechte ändert nur, wer
// das Konto verwalten darf.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run UserTeam ./internal/web/
package web

import (
	"bytes"
	"context"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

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
	e.r.Get("/records/history/{module}/{id}", h.RecordHistoryWeb)
	e.r.Get("/records/fields/{module}/{id}", h.RecordFieldsWeb)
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

// refused: Grund, aus dem die Anfrage abgelehnt wurde ("" = gespeichert). Das Fenster der Benutzerliste
// bekommt 403 bzw. 400 mit Klartext, der Reiter Stammdaten kehrt mit der Meldung ins Formular zurück.
func refused(w *httptest.ResponseRecorder) string {
	if w.Code >= 400 {
		return w.Body.String()
	}
	u, _ := url.Parse(w.Header().Get("Location"))
	if n := u.Query().Get("note"); n != "" { // feste Meldung (masterRefused)
		return n
	}
	return u.Query().Get("err")
}

func allowedForm(manager string) url.Values {
	return url.Values{"duties_submitted": {"1"}, "first_name": {"Neu"}, "last_name": {"Name"}, "phone": {"222"}, "department": {""}, "manager_id": {manager},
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
			if w.Code != way.done || refused(w) != "" {
				t.Errorf("%s, %s: %d %s", way.name, c.what, w.Code, refused(w))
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
		// auch die Kästchen: nur mit duties_submitted heißt „fehlt“ auch „kein Haken“
		e.exec(`UPDATE users SET shift_leader = true, sharpening = true WHERE id = $1::uuid`, e.emp)
		for _, f := range []url.Values{{"first_name": {"Vor"}, "last_name": {"Nach"}}, {"first_name": {"Vor"}}, {}} {
			if w := way.send(e, e.lead, e.emp, f); w.Code != way.done || refused(w) != "" {
				t.Errorf("%s: %d %s", way.name, w.Code, refused(w))
			}
			if got, want := e.profile(e.emp), "Vor|Nach||111|"+e.lead+"|f|f|f|t|f|t"; got != want {
				t.Errorf("%s: %s, erwartet %s", way.name, got, want)
			}
		}
		if w := way.send(e, e.lead, e.emp, url.Values{"duties_submitted": {"1"}, "sharpening": {"on"}}); refused(w) != "" || !strings.HasSuffix(e.profile(e.emp), "|f|f|f|t|f|f") {
			t.Errorf("%s: Haken entfernen: %s %s", way.name, refused(w), e.profile(e.emp))
		}
		if w := way.send(e, e.lead, e.emp, url.Values{"last_name": {" "}}); refused(w) == "" {
			t.Errorf("%s: leerer Nachname gespeichert", way.name)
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
			{"rfid_uid", "<gespeichert>", "RFID-Karte"}, // auch der richtige Wert: sonst ließe er sich erraten
			{"nextcloud_user_id", "angreifer", "Nextcloud-Benutzer"},
			{"nextcloud_user_id", "<gespeichert>", "Nextcloud-Benutzer"},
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
				value := c.value
				if value == "<gespeichert>" {
					value = e.id(`SELECT CASE WHEN $2 = 'rfid_uid' THEN rfid_uid ELSE nextcloud_user_id END FROM users WHERE id = $1::uuid`, p[1], c.key)
				}
				f.Set(c.key, value)
				w := way.send(e, p[0], p[1], f)
				if msg := refused(w); way.name == "save-web" && w.Code != http.StatusForbidden || !strings.Contains(msg, "„"+c.label) || !strings.Contains(msg, "Benutzerverwaltung") {
					t.Errorf("%s, %s, %s=%q: %d %q", way.name, who, c.key, c.value, w.Code, msg)
				}
				if strings.Contains(refused(w), "KARTEGEHEIM") {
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
		f.Set("personnel_no", "vemp"+e.sfx)
		f.Set("job_title", "Schlosser")
		f.Set("notes", "Notiz")
		before := e.row(e.emp)
		if w := way.send(e, e.lead, e.emp, f); w.Code != way.done || refused(w) != "" {
			t.Errorf("%s: %d %s", way.name, w.Code, refused(w))
		}
		if got := e.row(e.emp); got != before {
			t.Errorf("%s: %s → %s", way.name, before, got)
		}
	}
}

// Fremde Personen und das eigene Konto ohne Recht: gesperrt wie bisher (Reiter Stammdaten: zurück mit Meldung).
func TestUserTeamStrangersAndOwnAccount(t *testing.T) {
	e := newTeamEnv(t)
	for _, way := range teamWays() {
		for what, p := range map[string][2]string{"fremd": {e.lead, e.foreign}, "eigenes Konto": {e.emp, e.emp}, "nach oben": {e.emp, e.lead}, "Verwalter nach oben": {e.mgr, e.high}} {
			prof := e.profile(p[1])
			w := way.send(e, p[0], p[1], allowedForm(""))
			if ok := w.Code == http.StatusForbidden || way.name == "master" && refused(w) != ""; !ok {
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
			if w.Code != way.done || refused(w) != "" {
				t.Fatalf("%s: %d %s", way.name, w.Code, refused(w))
			}
			got := e.id(`SELECT concat_ws('|', email, (SELECT count(*)::text FROM user_cards c WHERE c.user_id = users.id AND c.uid_hash = pdh_card_hash($2)), nextcloud_user_id, first_name) FROM users WHERE id = $1::uuid`, target, "NEU"+tag) // die Karte steht als angelernte Karte (Hash) in user_cards
			if want := tag + "@neu.test|1|ncneu" + tag + "|Neu"; got != want {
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
	if w := e.as(e.lead, "POST", "/users/"+e.emp+"/master", f); w.Code != http.StatusSeeOther || refused(w) != "" {
		t.Fatalf("%d %s", w.Code, refused(w))
	}
	if n := e.id(`SELECT count(*)::text FROM record_history WHERE ref_type = 'user' AND ref_id = $1::uuid AND field_name IN ('Durchwahl', 'Mobil (dienstlich)')`, e.emp); n != "2" {
		t.Errorf("Historie der Rufnummern: %s Einträge", n)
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
	for s, want := range map[string]bool{maskUID(e.card("vemp")): true, e.card("vemp"): false, e.card("vmgr"): false, e.card("vchief"): false, e.card("vhigh"): false, `id="user-form"`: true} {
		if strings.Contains(list, s) != want {
			t.Errorf("Benutzerliste des Verwalters, %q: erwartet %v", s, want)
		}
	}
	page := e.as(e.mgr, "GET", "/users/"+e.emp, nil).Body.String()
	for _, s := range []string{maskUID(e.card("vemp")), `name="password"`, `name="email"`, `name="is_system_user"`, "/users/" + e.emp + "/groups"} {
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

// Seite der Person für Vorgesetzte: „keine Abteilung“ steht nicht zur Wahl (außer die Person hat heute keine),
// und der Reiter „Feldsätze“ fragt die Zusatzfelder nicht an (die Verwaltung bekäme sie, Vorgesetzte 403).
func TestUserTeamPageDepartmentChoiceAndFields(t *testing.T) {
	e := newTeamEnv(t)
	own := e.dept("Eigene")
	e.exec(`UPDATE users SET department_id = $2::uuid WHERE id = $1::uuid`, e.emp, own)
	none := `<option value="">– keine –</option>`
	// Person MIT Abteilung: Benutzerverwaltung sieht „keine“, Vorgesetzte nicht
	if p := e.as(e.mgr, "GET", "/users/"+e.emp, nil).Body.String(); !strings.Contains(p, none) {
		t.Error("Benutzerverwaltung sieht „– keine –“ bei einer Person mit Abteilung nicht")
	}
	page := e.as(e.lead, "GET", "/users/"+e.emp, nil).Body.String()
	if strings.Contains(page, none) {
		t.Error("Vorgesetzte bekommen „keine“ als Abteilung angeboten, obwohl die Person eine hat")
	}
	if strings.Contains(page, "/records/fields/user/") || strings.Contains(page, `data-tab="fields"`) {
		t.Error("Vorgesetzte fragen die Zusatzfelder an, dürfen sie aber nicht sehen")
	}
	e.exec(`UPDATE users SET department_id = NULL WHERE id = $1::uuid`, e.emp)
	if page = e.as(e.lead, "GET", "/users/"+e.emp, nil).Body.String(); !strings.Contains(page, none) {
		t.Error("Person ohne Abteilung: „keine“ muss als unveränderter Zustand wählbar bleiben")
	}
	page = e.as(e.mgr, "GET", "/users/"+e.emp, nil).Body.String()
	if !strings.Contains(page, none) || !strings.Contains(page, "/records/fields/user/"+e.emp) {
		t.Error("Benutzerverwaltung verliert „keine“ oder die Feldsätze")
	}
	if w := e.as(e.lead, "GET", "/records/fields/user/"+e.emp, nil); w.Code != http.StatusForbidden {
		t.Errorf("Abruf der Zusatzfelder ohne Recht: %d", w.Code)
	}
}

// Abteilung: Wer dort App-Geräte freigeben darf, holt sich niemanden dorthin (sonst gäbe er danach ein
// eigenes Handy für die Person frei). Und es entstehen keine neuen Abteilungen.
func TestUserTeamDepartment(t *testing.T) {
	e := newTeamEnv(t)
	own, free, sub, old := e.dept("Eigene"), e.dept("Freie"), e.dept("Unter"), e.dept("Stillgelegt")
	e.exec(`UPDATE departments SET parent_id = $2::uuid WHERE id = $1::uuid`, sub, own)
	e.exec(`UPDATE departments SET active = false WHERE id = $1::uuid`, old)
	for _, p := range []string{e.lead, e.mgr} {
		e.grant(p, permAppAdmin, own, true)
	}
	e.warm()
	set := func(id, dept string) {
		e.exec(`UPDATE users SET department_id = NULLIF($2, '')::uuid WHERE id = $1::uuid`, id, dept)
	}
	deptOf := func(id string) string {
		return e.id(`SELECT COALESCE(department_id::text, '') FROM users WHERE id = $1::uuid`, id)
	}
	count := func() string { return e.id(`SELECT count(*)::text FROM departments WHERE name LIKE '%' || $1`, e.sfx) }
	n := count()
	for _, way := range teamWays() {
		for _, c := range []struct{ what, actor, target, from, name, to, refuse string }{
			{"in die eigene", e.lead, e.emp, free, "Eigene", free, "App-Geräte"},
			{"in eine Unterabteilung", e.lead, e.emp, free, "Unter", free, "App-Geräte"},
			{"ohne Abteilung in die eigene", e.lead, e.sub, "", "Eigene", "", "App-Geräte"},
			{"andere Schreibweise", e.lead, e.emp, free, " eIGENE", free, "App-Geräte"},
			{"Verwalter unter Rang", e.mgr, e.chief, free, "Eigene", free, "App-Geräte"},
			{"schon im Bereich", e.lead, e.emp, sub, "Eigene", own, ""},
			{"aus der eigenen heraus", e.lead, e.emp, own, "Freie", free, ""},
			{"unverändert", e.lead, e.emp, own, "Eigene", own, ""},
			{"stillgelegte bleibt", e.lead, e.emp, old, "Stillgelegt", old, ""},
			{"in eine stillgelegte", e.lead, e.emp, free, "Stillgelegt", free, "gibt es nicht"},
			{"erfundene", e.lead, e.emp, free, "Erfunden", free, "gibt es nicht"},
			{"Verwalter mit Rang darf", e.mgr, e.emp, free, "Eigene", own, ""},
		} {
			set(c.target, c.from)
			f := url.Values{"first_name": {"Anders"}, "last_name": {"Nach"}, "department": {c.name + e.sfx}}
			if c.actor == e.mgr && c.target == e.emp {
				f.Set("username", "vemp"+e.sfx)
				f.Set("manager_id", e.lead)
				f.Set("email", "vemp"+e.sfx+"@werk.test")
			}
			e.exec(`UPDATE users SET first_name = 'Vor', manager_id = $2::uuid WHERE id = $1::uuid`, c.target, map[string]string{e.emp: e.lead, e.sub: e.emp, e.chief: e.mgr}[c.target])
			w := way.send(e, c.actor, c.target, f)
			msg := refused(w)
			if (msg == "") != (c.refuse == "") || !strings.Contains(msg, c.refuse) || c.refuse == "App-Geräte" && way.name == "save-web" && w.Code != http.StatusForbidden {
				t.Errorf("%s, %s: %d %q", way.name, c.what, w.Code, msg)
			}
			if got := deptOf(c.target); got != c.to {
				t.Errorf("%s, %s: Abteilung %q, erwartet %q", way.name, c.what, got, c.to)
			}
			if first := e.id(`SELECT first_name FROM users WHERE id = $1::uuid`, c.target); (first == "Vor") != (c.refuse != "") {
				t.Errorf("%s, %s: Vorname %s", way.name, c.what, first)
			}
		}
		set(e.emp, own)
		// „keine Abteilung“ setzt nur die Benutzerverwaltung (Entscheidung 05.12.2026): Vorgesetzte dürfen umsetzen, nie leeren
		if w := way.send(e, e.lead, e.emp, url.Values{"department": {""}}); !strings.Contains(refused(w), "Benutzerverwaltung") || deptOf(e.emp) != own {
			t.Errorf("%s: Abteilung leeren muss abgelehnt werden: %q, Abteilung %q", way.name, refused(w), deptOf(e.emp))
		}
		// nur Leerzeichen zählt als leer
		if w := way.send(e, e.lead, e.emp, url.Values{"department": {"   "}}); !strings.Contains(refused(w), "Benutzerverwaltung") || deptOf(e.emp) != own {
			t.Errorf("%s: Abteilung aus Leerzeichen muss abgelehnt werden: %q, Abteilung %q", way.name, refused(w), deptOf(e.emp))
		}
		// hat die Person schon keine Abteilung, bleibt „keine“ als unveränderter Zustand möglich
		set(e.emp, "")
		if w := way.send(e, e.lead, e.emp, url.Values{"department": {""}}); refused(w) != "" || deptOf(e.emp) != "" {
			t.Errorf("%s: leer bleibt leer: %s", way.name, refused(w))
		}
		set(e.emp, own)
	}
	if got := count(); got != n {
		t.Errorf("Abteilungen: vorher %s, jetzt %s", n, got)
	}
	// mit dem Recht überall ändert sich durch die Abteilung nichts
	e.exec(`UPDATE user_permissions SET department_id = NULL WHERE user_id = $1::uuid`, e.lead)
	e.warm()
	set(e.emp, free)
	if w := teamWays()[0].send(e, e.lead, e.emp, url.Values{"department": {"Eigene" + e.sfx}}); refused(w) != "" || deptOf(e.emp) != own {
		t.Errorf("Recht überall: %s", refused(w))
	}
}

// Historie der Person: die Nextcloud-Kennung sehen nur die Person selbst und wer das Konto verwaltet.
func TestUserTeamHistoryHidesNextcloudID(t *testing.T) {
	e := newTeamEnv(t)
	for _, id := range []string{e.emp, e.chief} {
		e.h.addHistory(e.ctx, "user", id, "update", "nextcloud_user_id", "ncalt-geheim", "ncneu-geheim", "Nextcloud-Konto „ncneu-geheim“ angelegt", "")
		e.h.addHistory(e.ctx, "user", id, "update", "Profilbild", "", "", "Profilbild geändert", "")
	}
	t.Cleanup(func() {
		_, _ = e.pool.Exec(e.ctx, `DELETE FROM record_history WHERE ref_type = 'user' AND ref_id IN ($1::uuid, $2::uuid)`, e.emp, e.chief)
	})
	for _, c := range []struct {
		what, actor, target string
		sees                bool
	}{
		{"Vorgesetzter", e.lead, e.emp, false}, {"Verwalter unter Rang", e.mgr, e.chief, false},
		{"Person selbst", e.emp, e.emp, true}, {"Verwalter", e.mgr, e.emp, true},
	} {
		for _, mode := range []string{"", "?ls_history=kind", "?ls_history=person"} {
			w := e.as(c.actor, "GET", "/records/history/user/"+c.target+mode, nil)
			body := w.Body.String()
			if w.Code != http.StatusOK || !strings.Contains(body, "Profilbild geändert") || !strings.Contains(body, "Nextcloud-Konto") {
				t.Fatalf("%s: %d %s", c.what, w.Code, body)
			}
			if strings.Contains(body, "geheim") != c.sees {
				t.Errorf("%s%s: Kennung sichtbar = %v", c.what, mode, !c.sees)
			}
		}
	}
}

// Eine Schleife in den Vorgesetzten (A über B über A) lässt die Suche enden.
func TestUserTeamManagerLoopEnds(t *testing.T) {
	e := newTeamEnv(t)
	e.exec(`UPDATE users SET manager_id = $2::uuid WHERE id = $1::uuid`, e.lead, e.sub) // lead → emp → sub → lead
	ctx, cancel := context.WithTimeout(e.ctx, 5*time.Second)
	defer cancel()
	if ok, err := e.h.users.IsSubordinate(ctx, e.lead, e.foreign); err != nil || ok {
		t.Errorf("IsSubordinate: %v %v", ok, err)
	}
	ids, err := e.h.users.SubordinateIDs(ctx, e.lead)
	if err != nil || len(ids) != 3 {
		t.Errorf("SubordinateIDs: %v %v", ids, err)
	}
}

// Zwischen Öffnen und Speichern: Die Person ist nicht mehr unterstellt, oder das Konto ist weg.
func TestUserTeamChecksWhileSaving(t *testing.T) {
	e := newTeamEnv(t)
	load := func() *users.User {
		u, err := e.h.users.GetByID(e.ctx, e.emp)
		e.must(err)
		return u
	}
	save := func(u *users.User) error {
		req := httptest.NewRequest("POST", "/", strings.NewReader("first_name=Anders&last_name=Nach"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		e.must(req.ParseForm())
		return e.h.saveTeamProfile(withUser(req, &users.User{ID: e.lead, Role: users.Role(e.roleTech)}), u)
	}
	u := load()
	e.exec(`UPDATE users SET manager_id = $2::uuid WHERE id = $1::uuid`, e.emp, e.foreign)
	if err := save(u); err == nil || teamStatus(err) != http.StatusForbidden || teamNote(err) != noteTeamMoved {
		t.Errorf("nicht mehr unterstellt: %v", err)
	}
	e.exec(`UPDATE users SET manager_id = $2::uuid, active = false WHERE id = $1::uuid`, e.emp, e.lead)
	if err := save(u); err == nil || teamNote(err) != noteAccountGone {
		t.Errorf("deaktiviertes Konto gespeichert: %v", err)
	}
	if got := e.id(`SELECT first_name FROM users WHERE id = $1::uuid`, e.emp); got != "Vor" {
		t.Errorf("trotzdem gespeichert: %s", got)
	}
	e.exec(`UPDATE users SET active = true WHERE id = $1::uuid`, e.emp)
	// nur gesendete Spalten: eine gleichzeitige Änderung der Verwaltung an anderen Feldern bleibt
	u = load()
	e.exec(`UPDATE users SET phone = '999', email = $2, shift_leader = true WHERE id = $1::uuid`, e.emp, "neu"+e.sfx+"@werk.test")
	e.must(save(u))
	if got := e.id(`SELECT concat_ws('|', first_name, phone, email, shift_leader) FROM users WHERE id = $1::uuid`, e.emp); got != "Anders|999|neu"+e.sfx+"@werk.test|t" {
		t.Errorf("gleichzeitige Änderung überschrieben: %s", got)
	}
}

// Speichern durch die Verwaltung lässt ein Passwort stehen, das die Person gerade selbst geändert hat.
func TestUserTeamManagerKeepsNewPassword(t *testing.T) {
	e := newTeamEnv(t)
	u, err := e.h.users.GetByID(e.ctx, e.emp)
	e.must(err)
	e.setPassword(e.emp, "Selbst-Gewählt-2026!")
	u.Phone = "444"
	e.must(e.h.users.UpdateWithPassword(e.ctx, u, ""))
	if !users.VerifyPassword(e.id(`SELECT password_hash FROM users WHERE id = $1::uuid`, e.emp), "Selbst-Gewählt-2026!") {
		t.Error("Passwort überschrieben")
	}
	e.must(e.h.users.UpdateWithPassword(e.ctx, u, "Von-Verwaltung-2026!"))
	if !users.VerifyPassword(e.id(`SELECT password_hash FROM users WHERE id = $1::uuid`, e.emp), "Von-Verwaltung-2026!") {
		t.Error("neues Passwort nicht gesetzt")
	}
}

// Kennungen in anderer Schreibweise: die eigene bleibt verboten, eine andere wird in Standardform gespeichert.
func TestUserTeamManagerIDSpelling(t *testing.T) {
	e := newTeamEnv(t)
	for _, way := range teamWays() {
		for _, raw := range []string{strings.ToUpper(e.emp), "{" + e.emp + "}", "keine-kennung"} {
			if w := way.send(e, e.lead, e.emp, url.Values{"manager_id": {raw}}); refused(w) == "" {
				t.Errorf("%s: %q gespeichert", way.name, raw)
			}
		}
		if got := e.id(`SELECT manager_id::text FROM users WHERE id = $1::uuid`, e.emp); got != e.lead {
			t.Errorf("%s: Vorgesetzte/r jetzt %s", way.name, got)
		}
		// unveränderter Vorgesetzter in Großschreibung: nichts zu prüfen, nichts geändert
		if w := way.send(e, e.lead, e.emp, url.Values{"manager_id": {strings.ToUpper(e.lead)}}); w.Code != way.done || refused(w) != "" {
			t.Errorf("%s: unverändert: %d %s", way.name, w.Code, refused(w))
		}
		if w := way.send(e, e.lead, e.emp, url.Values{"manager_id": {" " + strings.ToUpper(e.high) + " "}}); w.Code != way.done || refused(w) != "" {
			t.Errorf("%s: anderer Vorgesetzter: %d %s", way.name, w.Code, refused(w))
		}
		if got := e.id(`SELECT manager_id::text FROM users WHERE id = $1::uuid`, e.emp); got != e.high {
			t.Errorf("%s: gespeichert %s, erwartet %s", way.name, got, e.high)
		}
		e.exec(`UPDATE users SET manager_id = $2::uuid WHERE id = $1::uuid`, e.emp, e.lead)
	}
}

// Ohne duties_submitted setzt nur „on“ einen Haken; leere oder andere Werte ändern nichts.
func TestUserTeamDutiesWithoutMarker(t *testing.T) {
	e := newTeamEnv(t)
	for _, way := range teamWays() {
		e.exec(`UPDATE users SET shift_leader = true, sharpening = false WHERE id = $1::uuid`, e.emp)
		for _, v := range []string{"", "off", "0", "false"} {
			if w := way.send(e, e.lead, e.emp, url.Values{"shift_leader": {v}}); w.Code != way.done || refused(w) != "" {
				t.Errorf("%s, %q: %d %s", way.name, v, w.Code, refused(w))
			}
			if got := e.profile(e.emp); !strings.HasSuffix(got, "|f|f|t") {
				t.Errorf("%s, %q: Haken verändert: %s", way.name, v, got)
			}
		}
		if w := way.send(e, e.lead, e.emp, url.Values{"sharpening": {"on"}}); refused(w) != "" || !strings.HasSuffix(e.profile(e.emp), "|t|f|t") {
			t.Errorf("%s: Haken setzen: %s %s", way.name, refused(w), e.profile(e.emp))
		}
	}
}

// Ist die Person beim Speichern im Reiter Stammdaten nicht mehr unterstellt, führt der Rücksprung nicht auf
// das Formular (dort gäbe es nur 403), sondern auf ihre Seite oder die Liste – mit der Meldung.
func TestUserTeamGoneRedirect(t *testing.T) {
	e := newTeamEnv(t)
	master := func(actor, target string) *httptest.ResponseRecorder {
		return e.as(actor, "POST", "/users/"+target+"/master", url.Values{"core_submitted": {"1"}, "first_name": {"Anders"}, "last_name": {"Nach"}})
	}
	follow := func(actor string, w *httptest.ResponseRecorder) (string, string) {
		t.Helper()
		loc := w.Header().Get("Location")
		if loc == "" {
			t.Fatalf("keine Weiterleitung: %d %s", w.Code, w.Body.String())
		}
		page := e.as(actor, "GET", loc, nil)
		if page.Code != http.StatusOK {
			t.Fatalf("%s: %d", loc, page.Code)
		}
		return loc, page.Body.String()
	}
	const msg = "nicht mehr unterstellt" // vor dem Speichern (Handler) und beim Speichern (saveTeamProfile)
	// Vorgesetzter ohne Recht: zur Liste, noch mit anderen Unterstellten (high)
	e.exec(`UPDATE users SET manager_id = $2::uuid WHERE id = $1::uuid`, e.emp, e.foreign)
	w := master(e.lead, e.emp)
	loc, body := follow(e.lead, w)
	if w.Code != http.StatusSeeOther || loc != "/users?note="+noteNoMaster || !strings.Contains(body, msg) {
		t.Errorf("Liste: %d %s, Meldung da = %v", w.Code, loc, strings.Contains(body, msg))
	}
	// … und ganz ohne Unterstellte: die Liste zeigt nur die Meldung, ohne Meldung geht es zur Startseite
	e.exec(`UPDATE users SET manager_id = $2::uuid WHERE id = $1::uuid`, e.high, e.foreign)
	w = master(e.lead, e.emp)
	loc, body = follow(e.lead, w)
	if loc != "/users?note="+noteNoMaster || !strings.Contains(body, msg) || strings.Contains(body, e.emp) {
		t.Errorf("leere Liste: %s, Meldung da = %v", loc, strings.Contains(body, msg))
	}
	// ohne oder mit unbekanntem Kennzeichen und mit freiem Text: keine Meldung, ohne Unterstellte zur Startseite
	for _, q := range []string{"", "?note=gibtsnicht", "?err=Bitte+Kennwort+an+x@y+senden", "?note=Bitte+Kennwort+senden"} {
		if w := e.as(e.lead, "GET", "/users"+q, nil); w.Code != http.StatusFound || w.Header().Get("Location") != "/" {
			t.Errorf("%q: %d %s", q, w.Code, w.Header().Get("Location"))
		}
	}
	if w := e.as(e.mgr, "GET", "/users?err=Bitte+Kennwort+senden&note=gibtsnicht", nil); w.Code != http.StatusOK || strings.Contains(w.Body.String(), "Bitte Kennwort") || strings.Contains(w.Body.String(), "rec-msg err") {
		t.Errorf("freier Text in der Liste: %d", w.Code)
	}
	// Verwalter mit niedrigerem Rang sieht die Person weiter: auf ihre Seite, Reiter Übersicht
	e.exec(`UPDATE users SET manager_id = $2::uuid WHERE id = $1::uuid`, e.chief, e.foreign)
	w = master(e.mgr, e.chief)
	loc, body = follow(e.mgr, w)
	if loc != "/users/"+e.chief+"?tab=overview&note="+noteNoMaster || !strings.Contains(body, msg) {
		t.Errorf("Seite der Person: %s, Meldung da = %v", loc, strings.Contains(body, msg))
	}
	// Konto beim Speichern stillgelegt: immer zur Liste, auch wenn man die Person noch sieht
	e.exec(`UPDATE users SET manager_id = $2::uuid WHERE id = $1::uuid`, e.chief, e.mgr)
	e.exec(`UPDATE users SET active = false WHERE id = $1::uuid`, e.chief)
	w = master(e.mgr, e.chief)
	loc, body = follow(e.mgr, w)
	if loc != "/users?note="+noteAccountGone || !strings.Contains(body, "Das Konto gibt es nicht mehr.") {
		t.Errorf("Konto weg: %d %s, Meldung da = %v", w.Code, loc, strings.Contains(body, "Das Konto gibt es nicht mehr."))
	}
	e.exec(`UPDATE users SET active = true WHERE id = $1::uuid`, e.chief)
	// Konto erst in der Transaktion weg (saveTeamProfile meldet account_gone), die Person ist beim
	// Rücksprung aber wieder bzw. noch sichtbar: trotzdem zur Liste, nie auf ihre Seite.
	gone := httptest.NewRecorder()
	req := withUser(httptest.NewRequest("POST", "/users/"+e.chief+"/master", nil), &users.User{ID: e.mgr, Role: users.Role(e.role[e.mgr])})
	e.h.masterRefused(gone, req, e.chief, e.role[e.chief], noteAccountGone)
	loc, body = follow(e.mgr, gone)
	if loc != "/users?note="+noteAccountGone || !strings.Contains(body, "Das Konto gibt es nicht mehr.") {
		t.Errorf("Konto in der Transaktion weg: %s, Meldung da = %v", loc, strings.Contains(body, "Das Konto gibt es nicht mehr."))
	}
	if got := e.id(`SELECT concat_ws('|', (SELECT first_name FROM users WHERE id = $1::uuid), (SELECT first_name FROM users WHERE id = $2::uuid))`, e.emp, e.chief); got != "Vor|Vor" {
		t.Errorf("trotzdem gespeichert: %s", got)
	}
}
