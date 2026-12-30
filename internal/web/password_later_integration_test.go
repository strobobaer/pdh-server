//go:build integration

// Passwortwechsel verschieben („Später“, password_policy.go).
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run PasswordLater ./internal/web/
package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
)

const laterPolicy3 = `{"min_length":8,"max_age_days":90,"later_max":3,"change_on_first_login":true,"change_after_admin_reset":true}`

func (f *tfaEnv) laterUsed(uid string) string {
	return f.id(`SELECT password_later_used::text FROM users WHERE id = $1::uuid`, uid)
}

func (f *tfaEnv) later(cookies ...*http.Cookie) *httptest.ResponseRecorder {
	return f.serve(f.h.LoginChangePost, http.MethodPost, "/login/change", url.Values{"later": {"1"}, "next": {"/tickets"}}, cookies...)
}

// ask meldet mit Kennwort an und liefert das Wechsel-Token.
func (f *tfaEnv) ask(login string) *http.Cookie {
	f.t.Helper()
	rec := f.login(login)
	c := setCookieValue(rec, pwChangeCookie)
	if c == nil || setCookieValue(rec, "pdh_token") != nil {
		f.t.Fatalf("kein Pflichtwechsel: %d %s", rec.Code, rec.Header().Get("Location"))
	}
	return c
}

func (f *tfaEnv) changePage(c *http.Cookie) string {
	return f.serve(f.h.LoginChangePage, http.MethodGet, "/login/change", nil, c).Body.String()
}

func (f *tfaEnv) expire(uid string) {
	f.exec(`UPDATE users SET password_changed_at = now() - interval '200 days' WHERE id = $1::uuid`, uid)
}

// Abgelaufen: dreimal „Später“, danach nur noch der Wechsel; das Alter des Kennworts bleibt.
func TestPasswordLaterExpired(t *testing.T) {
	f := newTFAEnv(t)
	f.setting(users.PolicySettingKey, laterPolicy3)
	uid, login := authAccount(f.atEnv, "zz-spaeter", "user", "richtig", false)
	f.expire(uid)
	age := f.id(`SELECT password_changed_at::text FROM users WHERE id = $1::uuid`, uid)
	for _, left := range []string{"3", "2", "1"} {
		c := f.ask(login)
		if b := f.changePage(c); !strings.Contains(b, "Später (noch "+left+"-mal)") {
			t.Fatalf("Rest %s nicht angeboten", left)
		}
		rec := f.later(c)
		tok := setCookieValue(rec, "pdh_token")
		if tok == nil || rec.Header().Get("Location") != "/tickets" {
			t.Fatalf("Rest %s: %d %q", left, rec.Code, rec.Header().Get("Location"))
		}
		s := f.h.parseSessionToken(tok.Value)
		if in, _, _ := f.rights(tok, "tasks.read"); !in || s.amr != "pwd" || s.mfa {
			t.Errorf("Sitzung: angemeldet %v, %+v", in, s)
		}
	}
	if n := f.laterUsed(uid); n != "3" {
		t.Errorf("gezählt: %s", n)
	}
	if got := f.id(`SELECT password_changed_at::text FROM users WHERE id = $1::uuid`, uid); got != age {
		t.Error("„Später“ hat das Alter des Kennworts zurückgesetzt")
	}
	c := f.ask(login)
	if b := f.changePage(c); strings.Contains(b, `name="later"`) {
		t.Error("ohne Rest noch angeboten")
	}
	if rec := f.later(c); setCookieValue(rec, "pdh_token") != nil || !strings.Contains(rec.Body.String(), `name="password2"`) {
		t.Errorf("ohne Rest verschoben: %d", rec.Code)
	}
	if f.laterUsed(uid) != "3" {
		t.Error("abgewiesenes Verschieben gezählt")
	}
	// erfolgter Wechsel setzt den Zähler zurück
	if setCookieValue(f.changePassword(c, "Neu-Kennwort-2026!x"), "pdh_token") == nil {
		t.Fatal("Wechsel abgewiesen")
	}
	if n := f.laterUsed(uid); n != "0" {
		t.Errorf("nach dem Wechsel: %s", n)
	}
}

// Ein Wechsel-Token zählt genau einmal – auch gleichzeitig, im zweiten Tab und nach erneutem Absenden.
func TestPasswordLaterOnce(t *testing.T) {
	f := newTFAEnv(t)
	f.setting(users.PolicySettingKey, laterPolicy3)
	uid, login := authAccount(f.atEnv, "zz-sptab", "user", "richtig", false)
	f.expire(uid)
	a, b := f.ask(login), f.ask(login)
	var wg sync.WaitGroup
	var mu sync.Mutex
	var toks []*http.Cookie
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(c *http.Cookie) {
			defer wg.Done()
			if tok := setCookieValue(f.later(c), "pdh_token"); tok != nil {
				mu.Lock()
				toks = append(toks, tok)
				mu.Unlock()
			}
		}([]*http.Cookie{a, b}[i%2])
	}
	wg.Wait()
	if len(toks) != 1 || f.laterUsed(uid) != "1" {
		t.Fatalf("Sitzungen %d, gezählt %s", len(toks), f.laterUsed(uid))
	}
	if rec := f.later(a); setCookieValue(rec, "pdh_token") != nil || f.laterUsed(uid) != "1" {
		t.Error("verbrauchtes Token gilt noch einmal")
	}
	// Doppelklick bzw. zweiter Tab mit bestehender Sitzung: weiter, ohne zu zählen und ohne neue Sitzung
	for _, cs := range [][]*http.Cookie{{toks[0], a}, {toks[0]}} {
		rec := f.later(cs...)
		if rec.Header().Get("Location") != "/tickets" || setCookieValue(rec, "pdh_token") != nil || f.laterUsed(uid) != "1" {
			t.Errorf("mit Sitzung: %d %q", rec.Code, rec.Header().Get("Location"))
		}
	}
	// die Sitzung einer anderen Person im selben Browser hilft nicht weiter
	_, ologin := authAccount(f.atEnv, "zz-spfremd", "user", "richtig", false)
	if rec := f.later(setCookieValue(f.login(ologin), "pdh_token"), a); rec.Header().Get("Location") != "" {
		t.Error("mit fremder Sitzung weitergeleitet")
	}
	if rec := f.later(); setCookieValue(rec, "pdh_token") != nil || rec.Header().Get("Location") != "" {
		t.Error("ohne Token und Sitzung weitergeleitet")
	}
}

// Vergebenes Kennwort: sofort wechseln – auch wenn danach noch der Wechsel verlangt wird. Aufforderung: verschiebbar.
func TestPasswordLaterReasons(t *testing.T) {
	f := newTFAEnv(t)
	f.setting(users.PolicySettingKey, laterPolicy3)
	uid, login := authAccount(f.atEnv, "zz-spgrund", "user", "richtig", false)
	u, err := f.h.users.GetByID(f.ctx, uid)
	f.must(err)
	strict := func(what string) {
		t.Helper()
		c := f.ask(login)
		if strings.Contains(f.changePage(c), `name="later"`) || setCookieValue(f.later(c), "pdh_token") != nil {
			t.Errorf("%s: verschiebbar", what)
		}
	}
	hash := u.PasswordHash
	pw := func() { // zurück auf das Kennwort, das f.login benutzt
		f.exec(`UPDATE users SET password_hash = $2 WHERE id = $1::uuid`, uid, hash)
	}
	f.must(f.h.users.UpdateWithPassword(f.ctx, u, "Vergeben-2026!"))
	pw()
	strict("zurückgesetzt")
	f.expire(uid)
	strict("zurückgesetzt und abgelaufen")
	f.must(f.h.users.SetMustChange(f.ctx, uid, true))
	strict("zurückgesetzt, dann verlangt")
	f.must(f.h.users.RequireChangeAll(f.ctx))
	strict("zurückgesetzt, dann Aufforderung an alle")

	// auch ohne offenen Zwang bleibt es vergeben: erlassen und abgelaufen bzw. nie verlangt und abgelaufen
	f.must(f.h.users.SetMustChange(f.ctx, uid, false))
	strict("zurückgesetzt, erlassen, abgelaufen")
	f.setting(users.PolicySettingKey, strings.Replace(laterPolicy3, `"change_after_admin_reset":true`, `"change_after_admin_reset":false`, 1))
	f.must(f.h.users.UpdateWithPassword(f.ctx, u, "Vergeben-2027!"))
	pw()
	if st := f.h.users.PasswordState(f.ctx, uid); st.Required() {
		t.Errorf("ohne „muss ändern“ schon fällig: %+v", st)
	}
	f.expire(uid)
	strict("vergeben ohne „muss ändern“, abgelaufen")
	f.setting(users.PolicySettingKey, laterPolicy3)

	// eigenes Kennwort, dann verlangt: verschiebbar
	f.must(f.h.users.SetPassword(f.ctx, uid, "Eigenes-2026!"))
	pw()
	f.must(f.h.users.SetMustChange(f.ctx, uid, true))
	if setCookieValue(f.later(f.ask(login)), "pdh_token") == nil || f.laterUsed(uid) != "1" {
		t.Error("verlangter Wechsel nicht verschiebbar")
	}
	if f.id(`SELECT must_change_password::text FROM users WHERE id = $1::uuid`, uid) != "true" {
		t.Error("„Später“ hat die Aufforderung gelöscht")
	}
	// 0 = sofort, auch mit einem Token von vorher
	c := f.ask(login)
	f.setting(users.PolicySettingKey, strings.Replace(laterPolicy3, `"later_max":3`, `"later_max":0`, 1))
	if setCookieValue(f.later(c), "pdh_token") != nil {
		t.Error("nach dem Abschalten verschoben")
	}
	strict("Anzahl 0")

	// neu angelegt
	f.setting(users.PolicySettingKey, laterPolicy3)
	nu, err := f.h.users.Register(f.ctx, &users.CreateUserInput{Username: "zz-spneu" + f.sfx, Email: "zz-spneu" + f.sfx + "@x", Password: "Vergeben-2026!", FirstName: "ZZ", LastName: "Neu", Role: "user"})
	f.must(err)
	f.t.Cleanup(func() { _, _ = f.pool.Exec(context.Background(), `DELETE FROM users WHERE id = $1::uuid`, nu.ID) })
	if st := f.h.users.PasswordState(f.ctx, nu.ID); !st.MustChange || st.LaterLeft != 0 {
		t.Errorf("neu angelegt: %+v", st)
	}
}

// Verlangen und Erlassen setzen den Zähler nie zurück – auch nicht am eigenen Konto über die Oberfläche; ein verbrauchtes
// Token gilt nie wieder. Von vorn zählt es nur nach einem echten Wechsel.
func TestPasswordLaterAskAgain(t *testing.T) {
	f := newTFAEnv(t)
	f.setting(users.PolicySettingKey, laterPolicy3)
	uid, login := authAccount(f.atEnv, "zz-spneuauf", "admin", "richtig", false)
	f.warm()
	u, err := f.h.loadAccount(f.ctx, uid)
	f.must(err)
	web := func(on string) {
		t.Helper()
		rt := chi.NewRouter()
		rt.Post("/users/{id}/password-change", func(w http.ResponseWriter, r *http.Request) { f.h.UserRequirePasswordChangeWeb(w, withUser(r, u)) })
		if rec := f.serve(rt.ServeHTTP, http.MethodPost, "/users/"+uid+"/password-change", url.Values{"on": {on}}); rec.Code != http.StatusOK {
			t.Fatalf("on=%s: %d %s", on, rec.Code, rec.Body.String())
		}
	}
	f.expire(uid)
	used := f.ask(login)
	if setCookieValue(f.later(used), "pdh_token") == nil {
		t.Fatal("nicht verschoben")
	}
	check := func(what string) {
		t.Helper()
		if n := f.laterUsed(uid); n != "1" {
			t.Errorf("%s: Zähler %s", what, n)
		}
		if setCookieValue(f.later(used), "pdh_token") != nil || f.laterUsed(uid) != "1" {
			t.Fatalf("%s: verbrauchtes Token gilt wieder", what)
		}
	}
	web("1")
	check("abgelaufen, dann verlangt")
	f.exec(`UPDATE users SET password_changed_at = now() WHERE id = $1::uuid`, uid) // nur noch die Aufforderung zählt
	web("0")
	web("1")
	check("erlassen und wieder verlangt")
	web("0")
	f.must(f.h.users.RequireChangeAll(f.ctx))
	check("erlassen, dann an alle")

	// ein Token von vor dem Wechsel gilt danach nicht mehr
	old := f.ask(login)
	hash := f.id(`SELECT password_hash FROM users WHERE id = $1::uuid`, uid)
	f.must(f.h.users.SetPassword(f.ctx, uid, "Eigenes-2026!"))
	f.exec(`UPDATE users SET password_hash = $2 WHERE id = $1::uuid`, uid, hash)
	f.expire(uid)
	if setCookieValue(f.later(old), "pdh_token") != nil || f.laterUsed(uid) != "0" {
		t.Error("Token von vor dem Wechsel gilt noch")
	}
}

// Terminal: mit Kennwort angemeldet öffnet sich das PDH erst nach dem fälligen Wechsel, auch wenn er verschoben ist;
// die Kartensitzung (stempeln, buchen) bleibt. Mit der Karte wie bisher.
func TestPasswordLaterTerminalPDH(t *testing.T) {
	x := newPDHEnv(t)
	var old string
	_ = x.e.pool.QueryRow(x.e.ctx, `SELECT value FROM app_settings WHERE key = $1`, users.PolicySettingKey).Scan(&old)
	t.Cleanup(func() {
		_, _ = x.e.pool.Exec(context.Background(), `DELETE FROM app_settings WHERE key = $1`, users.PolicySettingKey)
		if old != "" {
			_, _ = x.e.pool.Exec(context.Background(), `INSERT INTO app_settings (key, value) VALUES ($1, $2)`, users.PolicySettingKey, old)
		}
	})
	x.e.exec(`INSERT INTO app_settings (key, value) VALUES ($1, $2) ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`, users.PolicySettingKey, laterPolicy3)
	set := func(must, assigned bool, days, used int) {
		x.e.exec(`UPDATE users SET must_change_password = $2, password_assigned = $3, password_changed_at = now() - make_interval(days => $4::int), password_later_used = $5 WHERE id = $1::uuid`,
			x.person, must, assigned, days, used)
	}
	login := func(pw bool) { x.e.must(x.h.cardSessionStartVia(x.e.ctx, x.term, x.person, pw)) }
	start := func() *httptest.ResponseRecorder {
		return x.do("POST", "/terminal/pdh", url.Values{"next": {"/"}}, x.devCookie)
	}
	for what, c := range map[string]struct {
		must, assigned bool
		days, used     int
	}{
		"verlangt": {true, false, 0, 0}, "vergeben": {true, true, 0, 0}, "abgelaufen": {false, false, 200, 0},
		"verschoben": {false, false, 200, 1}, "aufgebraucht": {true, false, 0, 3},
	} {
		set(c.must, c.assigned, c.days, c.used)
		login(true)
		rec := start()
		if b := rec.Body.String(); rec.Code != http.StatusForbidden || pdhTicketRe.MatchString(b) || !strings.Contains(b, "/terminal\"") || !strings.Contains(b, `role="alert"`) {
			t.Errorf("%s: %d %s", what, rec.Code, b)
		}
		if p, err := x.h.cardSessionPerson(x.e.ctx, x.term); err != nil || p == nil || p.ID != x.person {
			t.Errorf("%s: Anmeldung am Terminal beendet", what)
		}
		login(false)
		if rec := start(); rec.Code != http.StatusOK {
			t.Errorf("%s, mit Karte: %d", what, rec.Code)
		}
	}
	// zwischen Ticket und Einlösen fällig geworden: auch der zweite Schritt prüft
	set(false, false, 0, 0)
	login(true)
	tk := x.ticket(t, "/")
	set(true, false, 0, 0)
	if rec, cs := x.open(tk, x.devCookie); cs != nil || rec.Code != http.StatusForbidden {
		t.Errorf("zweiter Schritt: %d", rec.Code)
	}
	set(false, false, 0, 0)
	if _, cs := x.open(tk, x.devCookie); cs == nil {
		t.Error("nach dem Wechsel nicht geöffnet")
	}
}

// Die anderen Kennwort-Wege bieten kein „Später“ und bleiben zu, auch nach dem Verschieben.
func TestPasswordLaterOtherWays(t *testing.T) {
	f := newTFAEnv(t)
	f.setting(users.PolicySettingKey, laterPolicy3)
	uid, login := authAccount(f.atEnv, "zz-spweg", "user", "richtig", false)
	f.expire(uid)
	if setCookieValue(f.later(f.ask(login)), "pdh_token") == nil {
		t.Fatal("nicht verschoben")
	}
	u, err := f.h.loadAccount(f.ctx, uid)
	f.must(err)
	if due, _ := f.h.passwordChangeDue(httptest.NewRequest(http.MethodGet, "/", nil), u); !due {
		t.Error("nach „Später“ gilt der Wechsel als erledigt")
	}
	uh := users.NewHandler(f.h.users, f.h.rbac)
	uh.LoginCheck = f.h.apiLoginCheck
	rt := chi.NewRouter()
	rt.Post("/api/v1/users/login", uh.Login)
	r := httptest.NewRequest(http.MethodPost, "/api/v1/users/login", strings.NewReader(`{"email":"`+login+`","password":"richtig","later":"1"}`))
	r.RemoteAddr = f.a.inR(5)
	rec := httptest.NewRecorder()
	rt.ServeHTTP(rec, r)
	if rec.Code != http.StatusForbidden || strings.Contains(rec.Body.String(), `"token"`) {
		t.Errorf("Schnittstelle: %d %s", rec.Code, rec.Body.String())
	}
	if f.laterUsed(uid) != "1" {
		t.Error("andere Wege zählen mit")
	}
}

// Zweiter Faktor, Zeitarbeit und gesperrtes Konto gelten auch für „Später“.
func TestPasswordLaterSameChecks(t *testing.T) {
	f := newTFAEnv(t)
	f.setting(users.PolicySettingKey, laterPolicy3)
	uid, login := authAccount(f.atEnv, "zz-sp2fa", "user", "richtig", false)
	f.expire(uid)
	early := f.ask(login) // vor dem Einrichten ausgestellt: ohne Nachweis
	secret, _ := f.enrol(uid)
	rec := f.later(early)
	if setCookieValue(rec, "pdh_token") != nil || rec.Header().Get("Location") != "/login/2fa" || f.laterUsed(uid) != "0" {
		t.Fatalf("„Später“ ohne Code: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	rec = f.serve(f.h.LoginTwoFactorPost, http.MethodPost, "/login/2fa", url.Values{"code": {f.code(secret)}}, setCookieValue(f.login(login), twoFACookie))
	c := setCookieValue(rec, pwChangeCookie)
	if c == nil {
		t.Fatal("nach dem Code kein Wechsel")
	}
	tok := setCookieValue(f.later(c), "pdh_token")
	if tok == nil || !f.h.parseSessionToken(tok.Value).mfa {
		t.Error("nach dem Code: keine Sitzung mit zweitem Faktor")
	}

	eid, elogin := authAccount(f.atEnv, "zz-spext", "user", "richtig", false)
	f.expire(eid)
	c = f.ask(elogin)
	f.exec(`UPDATE users SET is_external = true, agency_name = 'ZZ', valid_until = current_date + 5, login_mode = 'card' WHERE id = $1::uuid`, eid)
	if setCookieValue(f.later(c), "pdh_token") != nil {
		t.Error("„nur Karte“: mit Kennwort verschoben")
	}
	oid, ologin := authAccount(f.atEnv, "zz-spaus", "user", "richtig", false)
	f.expire(oid)
	c = f.ask(ologin)
	f.exec(`UPDATE users SET active = false WHERE id = $1::uuid`, oid)
	if setCookieValue(f.later(c), "pdh_token") != nil || f.laterUsed(oid) != "0" {
		t.Error("gesperrtes Konto verschoben")
	}
}

// „Nur SSO“: auch „Später“ mit einem schon ausgestellten Token gibt keine Sitzung.
func TestPasswordLaterOnlySSO(t *testing.T) {
	s := newSSOEnv(t)
	rt := routeSSO(s)
	s.setting(users.PolicySettingKey, laterPolicy3)
	uid, login := s.pwUser("ssoSp", "viewer")
	s.exec(`UPDATE users SET password_changed_at = now() - interval '200 days' WHERE id = $1::uuid`, uid)
	s.exec(`DELETE FROM auth_throttle`)
	c := setCookieValue(s.postForm(rt, "/login", url.Values{"email": {login}, "password": {"Geheim-12345"}}), pwChangeCookie)
	if c == nil {
		t.Fatal("kein Pflichtwechsel")
	}
	s.setting(ssoSettingOnly, "1")
	r := httptest.NewRequest(http.MethodPost, "http://localhost/login/change", strings.NewReader("later=1"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.RemoteAddr = "127.0.0.1:5555"
	r.AddCookie(c)
	w := httptest.NewRecorder()
	rt.ServeHTTP(w, r)
	if hasSession(w) {
		t.Error("„Nur SSO“: mit Kennwort verschoben")
	}
}

// Die Richtlinie ändert nur, wer sie bisher ändern durfte; fehlt das Feld, bleibt die Anzahl.
func TestPasswordLaterPolicySave(t *testing.T) {
	f := newTFAEnv(t)
	f.setting(users.PolicySettingKey, laterPolicy3)
	aid, _ := authAccount(f.atEnv, "zz-spadm", "admin", "richtig", false)
	uid, _ := authAccount(f.atEnv, "zz-spusr", "user", "richtig", false)
	f.warm()
	save := func(id string, vals url.Values) int {
		u, err := f.h.loadAccount(f.ctx, id)
		f.must(err)
		return f.serve(func(w http.ResponseWriter, r *http.Request) { f.h.PasswordPolicySaveWeb(w, withUser(r, u)) }, http.MethodPost, "/admin/server-config/password-policy", vals).Code
	}
	for _, c := range []struct {
		id   string
		vals url.Values
		want int
	}{
		{uid, url.Values{"later_max": {"9"}}, 3},
		{aid, url.Values{"later_max": {"5"}}, 5},
		{aid, url.Values{"later_max": {"99"}}, 10},
		{aid, url.Values{"min_length": {"9"}}, 10},
		{aid, url.Values{"later_max": {" "}}, 10},
		{aid, url.Values{"later_max": {"x"}}, 10},
		{aid, url.Values{"later_max": {"-1"}}, 0},
	} {
		code := save(c.id, c.vals)
		if got := f.h.users.Policy(f.ctx).LaterMax; got != c.want || (c.id == uid && code != http.StatusForbidden) {
			t.Errorf("%v: %d, erwartet %d (HTTP %d)", c.vals, got, c.want, code)
		}
	}
}

// Migration 670: unbekannter Grund gilt als vergeben; ohne Eintrag im Kennwortverlauf kam der Zwang nur aus einer Aufforderung.
func TestPasswordLaterMigration(t *testing.T) {
	f := newTFAEnv(t)
	sql, err := os.ReadFile("migrations/670_password_later.up.sql")
	f.must(err)
	known, _ := authAccount(f.atEnv, "zz-spmig1", "user", "richtig", false)
	asked, _ := authAccount(f.atEnv, "zz-spmig2", "user", "richtig", false)
	free, _ := authAccount(f.atEnv, "zz-spmig3", "user", "richtig", false)
	f.exec(`INSERT INTO password_history (user_id, password_hash) VALUES ($1::uuid, 'x'), ($2::uuid, 'x')`, known, free)
	f.exec(`UPDATE users SET must_change_password = true WHERE id = ANY($1::uuid[])`, []string{known, asked})
	tx, err := f.pool.Begin(f.ctx)
	f.must(err)
	defer func() { _ = tx.Rollback(f.ctx) }()
	_, err = tx.Exec(f.ctx, `ALTER TABLE users DROP COLUMN password_assigned, DROP COLUMN password_later_used, DROP COLUMN password_later_seq`)
	f.must(err)
	for i := 0; i < 2; i++ {
		_, err = tx.Exec(f.ctx, string(sql))
		f.must(err)
		for id, want := range map[string]bool{known: true, asked: false, free: false} {
			var got bool
			f.must(tx.QueryRow(f.ctx, `SELECT password_assigned FROM users WHERE id = $1::uuid`, id).Scan(&got))
			if got != want {
				t.Errorf("Lauf %d, Konto %s: %v", i+1, id, got)
			}
		}
		// eine Aufforderung nach dem Update bleibt verschiebbar, auch wenn die Migration noch einmal läuft
		_, err = tx.Exec(f.ctx, `UPDATE users SET must_change_password = true WHERE id = $1::uuid`, free)
		f.must(err)
	}
}
