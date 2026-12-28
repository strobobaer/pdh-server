//go:build integration

// Zwei-Faktor-Anmeldung: halbe Anmeldung, Codes, Beschränkung auf die Stammabteilung, gleitende Frist.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run TwoFactor ./internal/web/
package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/golang-jwt/jwt/v5"

	"pdh/internal/core/rbac"
	"pdh/internal/core/totp"
	"pdh/internal/core/users"
)

type tfaEnv struct {
	*atEnv
	h   *Handler
	a   runAddr
	now time.Time
}

func newTFAEnv(t *testing.T) *tfaEnv {
	t.Helper()
	e := newATEnv(t)
	h := authDBHandler(e)
	h.users = users.NewService(users.NewRepository(e.pool), h.jwtSecret, 1)
	h.tmpl = loadTestTemplates(t)
	f := &tfaEnv{atEnv: e, h: h, a: runAddrs(e), now: time.Now()}
	h.authNowFn = func() time.Time { return f.now }
	t.Chdir("../..")
	old := e.id(`SELECT COALESCE((SELECT value FROM app_settings WHERE key = 'security.two_factor'), 'off')`)
	t.Cleanup(func() { e.exec(`UPDATE app_settings SET value = $1 WHERE key = 'security.two_factor'`, old) })
	f.setSwitch("off")
	return f
}

func (f *tfaEnv) setSwitch(v string) {
	f.setting(twoFactorSetting, v)
	f.h.twoFactorForget()
}

// enrol richtet den zweiten Faktor ein und liefert Geheimnis und Ersatzcodes.
func (f *tfaEnv) enrol(uid string) ([]byte, []string) {
	f.t.Helper()
	// läuft vor dem Entfernen der Konten: sonst hält die Sperre „letzter Administrator“ sie zurück
	f.t.Cleanup(func() {
		f.setSwitch("off")
		f.must(ResetTwoFactor(f.ctx, f.pool, uid))
	})
	secret, err := f.h.totpPending(f.ctx, uid, false)
	f.must(err)
	res, err := f.h.totpCheck(f.ctx, uid, totp.Code(secret, totp.Step(f.now)), totpPrint(secret))
	f.must(err)
	if !res.OK || len(res.Codes) != 10 {
		f.t.Fatalf("einrichten: %+v", res)
	}
	f.now = f.now.Add(time.Minute)
	return secret, res.Codes
}

func (f *tfaEnv) code(secret []byte) string { return totp.Code(secret, totp.Step(f.now)) }

func (f *tfaEnv) serve(fn http.HandlerFunc, method, path string, vals url.Values, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(vals.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.RemoteAddr = f.a.inR(3)
	for _, c := range cookies {
		r.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	f.h.TwoFactorMiddleware(fn).ServeHTTP(rec, r)
	return rec
}

func (f *tfaEnv) login(login string, extra ...*http.Cookie) *httptest.ResponseRecorder {
	return f.serve(f.h.LoginPost, http.MethodPost, "/login", url.Values{"email": {login}, "password": {"richtig"}, "merken": {"1"}}, extra...)
}

// rights: was die Sitzung des Cookies darf.
func (f *tfaEnv) rights(tok *http.Cookie, perm string) (loggedIn, everywhere bool, depts []string) {
	f.serve(func(_ http.ResponseWriter, r *http.Request) {
		if u := f.h.sessionUser(r); u != nil {
			loggedIn = true
			everywhere, depts = f.h.rbac.Scope(u.ID, string(u.Role), perm)
		}
	}, http.MethodGet, "/", nil, tok)
	return
}

func signClaims(t *testing.T, secret string, claims jwt.MapClaims) string {
	t.Helper()
	s, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(secret))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestTwoFactorHalfLogin(t *testing.T) {
	f := newTFAEnv(t)
	uid, login := authAccount(f.atEnv, "zz-tfa", "admin", "richtig", false)
	secret, backup := f.enrol(uid)
	f.warm()

	rec := f.login(login)
	if setCookieValue(rec, "pdh_token") != nil || setCookieValue(rec, rememberCookie) != nil || setCookieValue(rec, "pdh_user_id") != nil {
		t.Fatalf("Sitzung ohne Code: %d %v", rec.Code, rec.Result().Cookies())
	}
	pending := setCookieValue(rec, twoFACookie)
	if pending == nil || rec.Header().Get("Location") != "/login/2fa" {
		t.Fatalf("kein zweiter Schritt: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	// der Zwischenstand ist nirgends eine Anmeldung
	if in, _, _ := f.rights(&http.Cookie{Name: "pdh_token", Value: pending.Value}, "system.manage_users"); in {
		t.Fatal("Zwischenstand gilt als Sitzung")
	}
	post := func(code string) *httptest.ResponseRecorder {
		return f.serve(f.h.LoginTwoFactorPost, http.MethodPost, "/login/2fa", url.Values{"code": {code}}, pending)
	}
	if rec = post("000000"); setCookieValue(rec, "pdh_token") != nil {
		t.Fatal("falscher Code angenommen")
	}
	good := f.code(secret)
	rec = post(good)
	tok := setCookieValue(rec, "pdh_token")
	if tok == nil || setCookieValue(rec, rememberCookie) != nil {
		t.Fatalf("richtiger Code: %d %s", rec.Code, rec.Body.String())
	}
	if in, all, _ := f.rights(tok, "system.manage_users"); !in || !all {
		t.Fatalf("Sitzung mit Code: %v %v", in, all)
	}
	if rec = post(good); setCookieValue(rec, "pdh_token") != nil {
		t.Fatal("Code zweimal angenommen")
	}
	// Ersatzcode genau einmal
	f.now = f.now.Add(time.Hour)
	if rec = post(strings.ToUpper(backup[0])); setCookieValue(rec, "pdh_token") == nil {
		t.Fatal("Ersatzcode abgelehnt")
	}
	if rec = post(backup[0]); setCookieValue(rec, "pdh_token") != nil {
		t.Fatal("Ersatzcode zweimal angenommen")
	}
	// der Ersatzcode hat auch die halbe Anmeldung beendet: neu beginnen
	if rec = f.serve(f.h.LoginTwoFactorPage, http.MethodGet, "/login/2fa", nil, pending); !strings.Contains(rec.Body.String(), "abgelaufen") {
		t.Error("halbe Anmeldung überlebt den Ersatzcode")
	}
	if pending = setCookieValue(f.login(login), twoFACookie); pending == nil {
		t.Fatal("kein neuer zweiter Schritt")
	}
	if rec = post(backup[0]); setCookieValue(rec, "pdh_token") != nil {
		t.Fatal("Ersatzcode nach neuer Anmeldung noch einmal angenommen")
	}
	// Bremse: danach auch der richtige Code nicht
	f.now = f.now.Add(time.Hour)
	for i := 0; i < 6; i++ {
		post("111111")
	}
	if rec = post(f.code(secret)); setCookieValue(rec, "pdh_token") != nil {
		t.Fatal("keine Bremse")
	}
	f.now = f.now.Add(2 * time.Hour)
	if rec = post(f.code(secret)); setCookieValue(rec, "pdh_token") == nil {
		t.Fatal("nach der Wartezeit abgelehnt")
	}
	// Geheimnis und Ersatzcodes stehen nicht im Klartext
	enc := f.id(`SELECT secret_enc FROM user_totp WHERE user_id = $1::uuid`, uid)
	if strings.Contains(enc, totp.EncodeSecret(secret)) {
		t.Error("Geheimnis im Klartext")
	}
	if n := f.id(`SELECT count(*)::text FROM user_totp_backup WHERE user_id = $1::uuid AND code_hash = $2`, uid, backup[1]); n != "0" {
		t.Error("Ersatzcode im Klartext")
	}
	// Schnittstelle: Kennwort allein reicht nie
	if t2, _, status, _ := f.h.apiLoginCheck(insideReq(f.a.inR(4)), login, "richtig"); t2 != "" || status != http.StatusUnauthorized {
		t.Errorf("Schnittstelle: %d %q", status, t2)
	}
}

func TestTwoFactorLimitsToHomeDepartment(t *testing.T) {
	f := newTFAEnv(t)
	home := f.dept("ZZ-Heim")
	uid, login := authAccount(f.atEnv, "zz-ohne", "admin", "richtig", false)
	f.exec(`UPDATE users SET department_id = $2::uuid WHERE id = $1::uuid`, uid, home)
	f.warm()

	tok := setCookieValue(f.login(login), "pdh_token")
	if tok == nil {
		t.Fatal("ohne zweiten Faktor muss die Anmeldung gehen")
	}
	if _, all, _ := f.rights(tok, "system.manage_users"); !all {
		t.Fatal("Schalter aus: nichts ändert sich")
	}
	// Schalter an, aber kein Administrator mit zweitem Faktor → Einrichten beim Anmelden
	other, _ := authAccount(f.atEnv, "zz-chef", "admin", "richtig", false)
	f.enrol(other)
	f.setSwitch("on")
	in, all, depts := f.rights(tok, "system.manage_users")
	if !in || all || len(depts) != 0 {
		t.Fatalf("Verwaltung ohne zweiten Faktor: in=%v all=%v %v", in, all, depts)
	}
	_, all, depts = f.rights(tok, "infrastructure.view")
	if all || len(depts) != 1 || depts[0] != home {
		t.Fatalf("nur Stammabteilung: all=%v %v", all, depts)
	}
	// Token aus Kennwort an der Schnittstelle: ebenso beschränkt
	api, _, status, msg := f.h.apiLoginCheck(insideReq(f.a.inR(4)), login, "richtig")
	if api == "" {
		t.Fatalf("%d %s", status, msg)
	}
	if _, all, _ = f.rights(&http.Cookie{Name: "pdh_token", Value: api}, "system.manage_users"); all {
		t.Error("Schnittstellen-Token mit Verwaltungsrecht")
	}
	// ohne Stammabteilung: keine Abteilungsrechte
	f.exec(`UPDATE users SET department_id = NULL WHERE id = $1::uuid`, uid)
	_, all, depts = f.rights(tok, "infrastructure.view")
	if all || len(depts) > 1 || (len(depts) == 1 && depts[0] == home) {
		t.Errorf("ohne Stammabteilung: all=%v %v", all, depts)
	}
}

func TestTwoFactorLastAdmin(t *testing.T) {
	f := newTFAEnv(t)
	uid, _ := authAccount(f.atEnv, "zz-letzter", "admin", "richtig", false)
	f.enrol(uid)
	others := f.id(`SELECT COALESCE(string_agg(t.user_id::text, ','), '') FROM user_totp t JOIN users u ON u.id = t.user_id
		WHERE u.role::text = 'admin' AND u.active AND t.confirmed_at IS NOT NULL AND u.id <> $1::uuid`, uid)
	if others != "" {
		t.Skip("weitere Administratoren mit zweitem Faktor in der Datenbank")
	}
	f.setSwitch("on")
	for _, q := range []string{
		`UPDATE users SET active = false WHERE id = $1::uuid`,
		`UPDATE users SET role = 'user' WHERE id = $1::uuid`,
		`DELETE FROM users WHERE id = $1::uuid`,
	} {
		if _, err := f.pool.Exec(f.ctx, q, uid); err == nil {
			t.Errorf("letzter Administrator mit zweitem Faktor: %s", q)
		}
	}
	f.setSwitch("off")
	f.exec(`UPDATE users SET active = false WHERE id = $1::uuid`, uid)
}

func TestTwoFactorInstalledApp(t *testing.T) {
	f := newTFAEnv(t)
	_, login := authAccount(f.atEnv, "zz-app", "user", "richtig", false)
	app := &http.Cookie{Name: pwaCookie, Value: "1"}
	rec := f.login(login, app)
	tok := setCookieValue(rec, "pdh_token")
	if tok == nil || setCookieValue(rec, rememberCookie) != nil {
		t.Fatalf("App: Sitzung %v, gemerkt %v", tok != nil, setCookieValue(rec, rememberCookie) != nil)
	}
	s := f.h.parseSessionToken(tok.Value)
	if left := time.Until(time.Unix(s.exp, 0)); !s.pwa || left < 23*time.Hour || left > 24*time.Hour {
		t.Fatalf("gleitende Frist: pwa=%v %v", s.pwa, left)
	}
	// Benutzung verlängert (erst wenn mindestens 5 Minuten vergangen sind)
	claims := f.h.jwtClaims(tok.Value)
	claims["exp"] = time.Now().Add(time.Hour).Unix()
	old := &http.Cookie{Name: "pdh_token", Value: signClaims(t, f.h.jwtSecret, claims)}
	rec = f.serve(f.h.SessionActive, http.MethodPost, "/session/aktiv", nil, old, app)
	fresh := setCookieValue(rec, "pdh_token")
	if fresh == nil || time.Until(time.Unix(f.h.parseSessionToken(fresh.Value).exp, 0)) < 23*time.Hour {
		t.Fatalf("keine Verlängerung: %d", rec.Code)
	}
	// Hintergrundabfragen verlängern nicht
	rec = f.serve(func(w http.ResponseWriter, r *http.Request) { f.h.sessionUser(r) }, http.MethodGet, "/api/poll", nil, old, app)
	if setCookieValue(rec, "pdh_token") != nil {
		t.Fatal("Abfrage hat verlängert")
	}
	// abgelaufen bleibt abgelaufen
	claims["exp"] = time.Now().Add(-time.Minute).Unix()
	dead := &http.Cookie{Name: "pdh_token", Value: signClaims(t, f.h.jwtSecret, claims)}
	if rec = f.serve(f.h.SessionActive, http.MethodPost, "/session/aktiv", nil, dead, app); rec.Code != http.StatusUnauthorized || setCookieValue(rec, "pdh_token") != nil {
		t.Fatalf("abgelaufen: %d", rec.Code)
	}
	// Abmelden beendet die ganze Kette, auch ältere Verlängerungen
	f.serve(f.h.Logout, http.MethodGet, "/logout", nil, fresh)
	if in, _, _ := f.rights(old, "infrastructure.view"); in && !f.revoked(old.Value) {
		t.Error("ältere Sitzung der Kette nicht zurückgezogen")
	}
	if !f.revoked(old.Value) || !f.revoked(fresh.Value) {
		t.Error("Kette nicht zurückgezogen")
	}
	// normaler Browser: keine Verlängerung, keine gleitende Frist
	tok = setCookieValue(f.login(login), "pdh_token")
	if s := f.h.parseSessionToken(tok.Value); s.pwa {
		t.Error("Browser als App gekennzeichnet")
	}
	if rec = f.serve(f.h.SessionActive, http.MethodPost, "/session/aktiv", nil, tok); setCookieValue(rec, "pdh_token") != nil {
		t.Error("Browser-Sitzung verlängert")
	}
}

func (f *tfaEnv) revoked(raw string) bool { return f.h.sessionTokenRevoked(f.ctx, raw) }

func TestTwoFactorReset(t *testing.T) {
	f := newTFAEnv(t)
	uid, login := authAccount(f.atEnv, "zz-reset", "user", "richtig", false)
	secret, _ := f.enrol(uid)
	pending := setCookieValue(f.login(login), twoFACookie)
	tok := setCookieValue(f.serve(f.h.LoginTwoFactorPost, http.MethodPost, "/login/2fa", url.Values{"code": {f.code(secret)}}, pending), "pdh_token")
	if tok == nil {
		t.Fatal("Anmeldung")
	}
	var app, other string
	const addApp = `INSERT INTO app_devices (user_id, public_key, key_fingerprint, platform, label)
		VALUES ($1::uuid, 'zz', gen_random_uuid()::text, 'android', 'ZZ') RETURNING id::text`
	f.must(f.pool.QueryRow(f.ctx, addApp, uid).Scan(&app))
	stranger, _ := authAccount(f.atEnv, "zz-reset2", "user", "richtig", false)
	f.must(f.pool.QueryRow(f.ctx, addApp, stranger).Scan(&other))
	f.must(ResetTwoFactor(f.ctx, f.pool, uid))
	for id, want := range map[string]bool{app: true, other: false} { // nur die Apps dieser Person
		var gone bool
		f.must(f.pool.QueryRow(f.ctx, `SELECT revoked_at IS NOT NULL FROM app_devices WHERE id = $1::uuid`, id).Scan(&gone))
		if gone != want {
			t.Errorf("App abgemeldet: %v, erwartet %v", gone, want)
		}
	}
	if in, _, _ := f.rights(tok, "infrastructure.view"); in {
		t.Error("Sitzung nach dem Zurücksetzen noch gültig")
	}
	if has, err := f.h.totpActive(f.ctx, uid); err != nil || has {
		t.Errorf("zweiter Faktor noch da: %v %v", has, err)
	}
}

func setCookieValue(rec *httptest.ResponseRecorder, name string) *http.Cookie {
	for _, c := range rec.Result().Cookies() {
		if c.Name == name && c.Value != "" {
			return c
		}
	}
	return nil
}

// session: Anmeldung samt Code; asUser ruft den Handler wie hinter der Anmeldung auf.
func (f *tfaEnv) session(login string, secret []byte) *http.Cookie {
	f.t.Helper()
	rec := f.login(login)
	if p := setCookieValue(rec, twoFACookie); p != nil {
		rec = f.serve(f.h.LoginTwoFactorPost, http.MethodPost, "/login/2fa", url.Values{"code": {f.code(secret)}}, p)
		f.now = f.now.Add(time.Minute)
	}
	tok := setCookieValue(rec, "pdh_token")
	if tok == nil {
		f.t.Fatalf("Anmeldung %s: %d %s", login, rec.Code, rec.Body.String())
	}
	return tok
}

func (f *tfaEnv) asUser(fn http.HandlerFunc, path string, vals url.Values, tok *http.Cookie) *httptest.ResponseRecorder {
	return f.serve(func(w http.ResponseWriter, r *http.Request) {
		u := f.h.sessionUser(r)
		if u == nil {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		fn(w, r.WithContext(context.WithValue(r.Context(), "user", u)))
	}, http.MethodPost, path, vals, tok)
}

func TestTwoFactorSwitchAndEnrol(t *testing.T) {
	f := newTFAEnv(t)
	admin, adminLogin := authAccount(f.atEnv, "zz-schalter", "admin", "richtig", false)
	_, plainLogin := authAccount(f.atEnv, "zz-neu", "admin", "richtig", false)
	f.warm()
	on := url.Values{"on": {"1"}}
	state := func() bool { f.h.twoFactorForget(); return f.h.twoFactorOn(f.ctx) }

	// ohne eigenen zweiten Faktor nicht einschaltbar
	plain := f.session(plainLogin, nil)
	f.asUser(f.h.TwoFactorSwitchSave, "/zwei-faktor/schalter", on, plain)
	if state() {
		t.Fatal("eingeschaltet ohne zweiten Faktor")
	}

	// einrichten: ohne Kennwort kein Schlüssel, Bestätigen nur mit Nachweis
	rec := f.asUser(f.h.TwoFactorSetup, "/zwei-faktor/einrichten", url.Values{"password": {"falsch"}}, plain)
	if strings.Contains(rec.Body.String(), "data:image/png") {
		t.Fatal("Schlüssel ohne Kennwort")
	}
	rec = f.asUser(f.h.TwoFactorConfirm, "/zwei-faktor/bestaetigen", url.Values{"code": {"000000"}}, plain)
	if strings.Contains(rec.Body.String(), "data:image/png") {
		t.Fatal("Schlüssel ohne Nachweis")
	}

	secret, _ := f.enrol(admin)
	tok := f.session(adminLogin, secret)
	f.asUser(f.h.TwoFactorSwitchSave, "/zwei-faktor/schalter", on, tok)
	if !state() {
		t.Fatal("nicht eingeschaltet")
	}
	// Seite zeigt Zahlen und Konten
	rec = f.asUser(f.h.TwoFactorPage, "/zwei-faktor", nil, tok)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "/zwei-faktor/schalter") {
		t.Fatalf("Seite: %d", rec.Code)
	}
	// Konto ohne zweiten Faktor: darf weder zurücksetzen noch ausschalten
	f.asUser(f.h.TwoFactorSwitchSave, "/zwei-faktor/schalter", url.Values{"on": {"0"}}, plain)
	if !state() {
		t.Fatal("von beschränkter Sitzung ausgeschaltet")
	}
	f.asUser(func(w http.ResponseWriter, r *http.Request) {
		rc := chi.NewRouteContext()
		rc.URLParams.Add("id", admin)
		f.h.TwoFactorResetUser(w, r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rc)))
	}, "/zwei-faktor/zuruecksetzen/"+admin, nil, plain)
	if has, _ := f.h.totpActive(f.ctx, admin); !has {
		t.Fatal("von beschränkter Sitzung zurückgesetzt")
	}
}

func TestTwoFactorForcedEnrolment(t *testing.T) {
	f := newTFAEnv(t)
	n := f.id(`SELECT count(*)::text FROM user_totp t JOIN users u ON u.id = t.user_id
		WHERE u.role::text = 'admin' AND u.active AND t.confirmed_at IS NOT NULL`)
	if n != "0" {
		t.Skip("weitere Administratoren mit zweitem Faktor in der Datenbank")
	}
	uid, login := authAccount(f.atEnv, "zz-zwang", "admin", "richtig", false)
	f.warm()
	f.setSwitch("on")
	rec := f.login(login)
	pending := setCookieValue(rec, twoFACookie)
	if setCookieValue(rec, "pdh_token") != nil || pending == nil {
		t.Fatalf("Einrichten beim Anmelden fehlt: %d", rec.Code)
	}
	rec = f.serve(f.h.LoginTwoFactorPage, http.MethodGet, "/login/2fa", nil, pending)
	if !strings.Contains(rec.Body.String(), "data:image/png") {
		t.Fatal("kein QR-Code")
	}
	secret, err := f.h.totpPending(f.ctx, uid, false)
	f.must(err)
	rec = f.serve(f.h.LoginTwoFactorPost, http.MethodPost, "/login/2fa", url.Values{"code": {f.code(secret)}}, pending)
	if setCookieValue(rec, "pdh_token") == nil || strings.Count(rec.Body.String(), "<code") < 10 {
		t.Fatalf("nach dem Einrichten: %d %s", rec.Code, rec.Body.String())
	}
}

func TestTwoFactorCardAndCoupledAccess(t *testing.T) {
	f := newTFAEnv(t)
	uid, _ := authAccount(f.atEnv, "zz-karte", "admin", "richtig", false)
	other, _ := authAccount(f.atEnv, "zz-karte2", "admin", "richtig", false)
	f.enrol(uid)
	f.enrol(other)
	card := "ZZ-2FA" + f.sfx
	f.exec(`INSERT INTO user_cards (user_id, uid_hash) VALUES ($1::uuid, pdh_card_hash($2))`, uid, card)
	f.warm()
	f.setSwitch("on")

	// Karte: auch ein Administrator mit zweitem Faktor bekommt keine Verwaltungsrechte
	tok := setCookieValue(f.serve(f.h.LoginRFIDWeb, http.MethodPost, "/login/rfid", url.Values{"uid": {card}}), "pdh_token")
	if tok == nil {
		t.Fatal("Anmeldung mit Karte")
	}
	if in, all, _ := f.rights(tok, "system.manage_users"); !in || all {
		t.Fatalf("Karte: in=%v all=%v", in, all)
	}

	// KI-Zugang: nur ein Schlüssel aus einer Sitzung mit zweitem Faktor zählt als „mit“
	for _, full := range []bool{false, true} {
		ctx, _ := withTFA(f.ctx)
		if full {
			tfaFull(ctx, uid)
		}
		secret := mcpTokenPrefix + "zz2fa" + f.sfx + strconv.FormatBool(full) + strings.Repeat("a", 30)
		if _, err := f.h.mcpInsertToken(ctx, uid, "ZZ", secret, mcpScopeRead, 1); err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(http.MethodPost, "/mcp", nil)
		r.Header.Set("Authorization", "Bearer "+secret)
		_, u, ok := f.h.mcpAuth(r)
		if !ok {
			t.Fatalf("Schlüssel nicht angenommen (mit=%v)", full)
		}
		if rbac.IsLimited(string(u.Role)) == full {
			t.Errorf("KI-Schlüssel mit=%v: Rolle %q", full, u.Role)
		}
	}
}
