//go:build integration

// Prüfbefunde zu Passkeys und Ersatzcodes: Anmeldungen beenden, Grenze der Sitzungen, offene Einrichtung.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run PasskeyFinding ./internal/web/
package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"pdh/internal/core/users"
)

// earlySecond wartet auf den Anfang einer Sekunde: Die Grenze der Anmeldungen rechnet in Sekunden.
func earlySecond() {
	time.Sleep(time.Until(time.Now().Truncate(time.Second).Add(1020 * time.Millisecond)))
}

func (f *tfaEnv) valid(what string, tok *http.Cookie, want bool) {
	f.t.Helper()
	if tok == nil {
		f.t.Errorf("%s: keine Anmeldung ausgestellt", what)
		return
	}
	if in, _, _ := f.rights(tok, "tickets.view"); in != want {
		f.t.Errorf("%s: Anmeldung gilt = %v", what, in)
	}
}

// issued: eine Anmeldung der Person ohne den Umweg über die Seite (gleich in dieser Sekunde).
func (f *tfaEnv) issued(uid string) *http.Cookie {
	f.t.Helper()
	u, err := f.h.loadAccount(f.ctx, uid)
	f.must(err)
	tok, err := f.h.issueSession(u, "pwd", requestOrigin{})
	f.must(err)
	return &http.Cookie{Name: "pdh_token", Value: tok}
}

func (f *tfaEnv) backupLogin(login, code string) *http.Cookie {
	pending := setCookieValue(f.login(login), twoFACookie)
	return setCookieValue(f.serve(f.h.LoginTwoFactorPost, http.MethodPost, "/login/2fa", url.Values{"code": {code}}, pending), "pdh_token")
}

// Der Passkey ist schon weg: Die Meldung verspricht das Ende aller anderen Anmeldungen, also enden sie auch.
func TestPasskeyFindingAlreadyGone(t *testing.T) {
	f := newPKEnv(t)
	uid, login := authAccount(f.atEnv, "zz-pf1", "user", "richtig", false)
	secret, _ := f.enrol(uid)
	f.warm()
	tok := f.session(login, secret)
	k := f.passkey(tok, secret)
	id := f.id(`SELECT id::text FROM user_passkeys WHERE credential_id = $1`, k.id)
	phone := setCookieValue(f.use(k), "pdh_token")
	f.valid("Telefon vorher", phone, true)
	f.exec(`DELETE FROM user_passkeys WHERE id = $1::uuid`, id)
	rt := chi.NewRouter()
	rt.Post("/zwei-faktor/passkey/{id}/entfernen", f.h.PasskeyRemove)
	rec := f.asUser(rt.ServeHTTP, pkHost+"/zwei-faktor/passkey/"+id+"/entfernen", url.Values{"proof": {"richtig"}}, tok)
	if to := rec.Header().Get("Location"); !strings.HasSuffix(to, "msg=pk-weg") {
		t.Fatalf("entfernen: %s", to)
	}
	f.valid("Telefon", phone, false)
	f.valid("diese Anmeldung", setCookieValue(rec, "pdh_token"), true)
}

// Ein Ersatzcode beendet alle anderen Anmeldungen; die gerade benutzte bleibt.
func TestPasskeyFindingBackupEndsSessions(t *testing.T) {
	f := newPKEnv(t)
	uid, login := authAccount(f.atEnv, "zz-pf2", "admin", "richtig", false)
	secret, backup := f.enrol(uid)
	f.warm()
	apiStatus := func(tok *http.Cookie) int {
		_, st := f.h.apiAccount(httptest.NewRequest("GET", "/api/v1/tickets", nil), uid, f.h.parseSessionToken(tok.Value).iat)
		return st
	}

	other := f.session(login, secret)
	if st := apiStatus(other); st != 0 {
		t.Fatalf("Schnittstelle vorher: %d", st)
	}
	mine := f.backupLogin(login, backup[0])
	f.valid("andere Anmeldung nach Ersatzcode", other, false)
	f.valid("Anmeldung mit Ersatzcode", mine, true)
	if st := apiStatus(other); st != http.StatusUnauthorized {
		t.Errorf("Schnittstelle, andere Anmeldung: %d", st)
	}

	// neue Ersatzcodes mit einem Ersatzcode: diese Anmeldung läuft weiter
	other = f.session(login, secret)
	rec := f.asUser(f.h.TwoFactorCodes, "/zwei-faktor/codes", url.Values{"password": {"richtig"}, "code": {backup[1]}}, mine)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "<li><code>") {
		t.Fatalf("neue Ersatzcodes: %d %s", rec.Code, rec.Header().Get("Location"))
	}
	_, l, _ := strings.Cut(rec.Body.String(), "<li><code>")
	next, _, _ := strings.Cut(l, "</code>")
	mine = setCookieValue(rec, "pdh_token")
	f.valid("neue Ersatzcodes: andere", other, false)
	f.valid("neue Ersatzcodes: diese", mine, true)
	if mine == nil {
		return
	}

	// Abschalten scheitert (einziger Administrator), der Ersatzcode ist trotzdem verbraucht: diese Anmeldung bleibt
	f.exec(`DELETE FROM user_totp WHERE user_id <> $1::uuid`, uid)
	f.setSwitch("on")
	rec = f.asUser(f.h.TwoFactorDisable, "/zwei-faktor/abschalten", url.Values{"password": {"richtig"}, "code": {next}}, mine)
	if to := rec.Header().Get("Location"); !strings.HasSuffix(to, "err=letzter") {
		t.Fatalf("abschalten: %s", to)
	}
	f.valid("Abschalten abgelehnt: diese", setCookieValue(rec, "pdh_token"), true)
	f.setSwitch("off")
}

// Wege mit eigenem Formular (Wartung, Schnellanmeldung, Entsperren): die dort entstehende Anmeldung gilt.
func TestPasskeyFindingBackupOwnForms(t *testing.T) {
	f := newPKEnv(t)
	uid, _ := authAccount(f.atEnv, "zz-pf3", "user", "richtig", false)
	_, backup := f.enrol(uid)
	f.warm()
	other := f.issued(uid)
	u, err := f.h.loadAccount(f.ctx, uid)
	f.must(err)
	var mine *http.Cookie
	f.serve(func(_ http.ResponseWriter, r *http.Request) {
		p, msg := f.h.confirmSecondFactor(r, u, backup[0])
		if msg != "" {
			t.Fatalf("Ersatzcode abgewiesen: %s", msg)
		}
		tok, err := f.h.issueBrowserSession(r, p, "pwd", requestOrigin{}, true)
		f.must(err)
		mine = &http.Cookie{Name: "pdh_token", Value: tok}
	}, http.MethodPost, "/wartung/anmelden", nil)
	f.valid("andere", other, false)
	f.valid("diese", mine, true)
}

// Anmelden in derselben Sekunde nach dem Beenden: Die neue Anmeldung gilt, keine alte lebt wieder auf.
func TestPasskeyFindingSameSecond(t *testing.T) {
	f := newPKEnv(t)
	uid, login := authAccount(f.atEnv, "zz-pf4", "user", "richtig", false)
	f.enrol(uid)
	f.warm()

	earlySecond()
	old := f.issued(uid)
	f.must(ResetTwoFactor(f.ctx, f.pool, uid))
	f.valid("alte Anmeldung nach dem Zurücksetzen", old, false)
	direct := f.issued(uid)
	f.valid("neue Anmeldung", direct, true)
	f.valid("alte Anmeldung nach der neuen", old, false)
	f.must(ResetTwoFactor(f.ctx, f.pool, uid))
	f.valid("neue Anmeldung nach zweitem Zurücksetzen", direct, false)

	// über die Anmeldeseite (LoginPost lädt das Konto selbst)
	earlySecond()
	f.must(ResetTwoFactor(f.ctx, f.pool, uid))
	f.valid("Anmeldeseite", setCookieValue(f.login(login), "pdh_token"), true)

	// „Alle Anmeldungen beenden“ gleich danach setzt die Grenze nicht zurück
	admin, _ := authAccount(f.atEnv, "zz-pf5", "admin", "richtig", false)
	f.warm()
	atok := f.issued(admin)
	rt := chi.NewRouter()
	rt.Post("/users/{id}/end-sessions", f.h.UserEndSessionsWeb)
	earlySecond()
	old = f.issued(uid)
	f.must(ResetTwoFactor(f.ctx, f.pool, uid))
	if rec := f.asUser(rt.ServeHTTP, "/users/"+uid+"/end-sessions", nil, atok); rec.Code != http.StatusOK {
		t.Fatalf("beenden: %d %s", rec.Code, rec.Body.String())
	}
	f.valid("alte Anmeldung nach „Alle Anmeldungen beenden“", old, false)
	f.valid("neue danach", f.issued(uid), true)

	// das eigene Konto: diese Anmeldung bleibt
	earlySecond()
	self, own := f.issued(uid), f.issued(uid)
	rec := f.asUser(rt.ServeHTTP, "/users/"+uid+"/end-sessions", nil, own)
	f.valid("eigene Anmeldungen beenden: andere", self, false)
	f.valid("eigene Anmeldungen beenden: diese", setCookieValue(rec, "pdh_token"), true)
}

// Selbst abschalten: auch eine Anmeldung derselben Sekunde endet, die eigene läuft weiter. Ebenso der zweite Schritt.
func TestPasskeyFindingDisableSameSecond(t *testing.T) {
	f := newPKEnv(t)
	uid, login := authAccount(f.atEnv, "zz-pf6", "user", "richtig", false)
	secret, _ := f.enrol(uid)
	f.warm()
	earlySecond()
	f.exec(`UPDATE users SET tokens_valid_after = date_trunc('second', now()) + interval '1 second' WHERE id = $1::uuid`, uid)
	pending := setCookieValue(f.login(login), twoFACookie)
	rec := f.serve(f.h.LoginTwoFactorPost, http.MethodPost, "/login/2fa", url.Values{"code": {f.code(secret)}}, pending)
	f.now = f.now.Add(time.Minute)
	mine := setCookieValue(rec, "pdh_token")
	if mine == nil {
		t.Error("zweiter Schritt: keine Anmeldung")
		mine = f.issued(uid)
	}
	f.valid("zweiter Schritt", mine, true)
	earlySecond()
	other := f.issued(uid)
	rec = f.asUser(f.h.TwoFactorDisable, "/zwei-faktor/abschalten", url.Values{"password": {"richtig"}, "code": {f.code(secret)}}, mine)
	if to := rec.Header().Get("Location"); !strings.HasSuffix(to, "msg=aus") {
		t.Fatalf("abschalten: %s", to)
	}
	f.valid("andere nach dem Abschalten", other, false)
	f.valid("diese nach dem Abschalten", setCookieValue(rec, "pdh_token"), true)
}

// Mehrere Beendigungen in derselben Sekunde: Jede beendet auch die Anmeldung, die gerade erst nach der vorigen entstand.
func TestPasskeyFindingManyEndsSameSecond(t *testing.T) {
	f := newPKEnv(t)
	uid, _ := authAccount(f.atEnv, "zz-pf10", "user", "richtig", false)
	f.warm()
	earlySecond()
	for i := range 6 {
		tok := f.issued(uid)
		f.valid("vor der Beendigung", tok, true)
		f.exec(endSessionsSQL, uid)
		f.valid("nach Beendigung "+strconv.Itoa(i+1), tok, false)
	}
	f.valid("neue danach", f.issued(uid), true)
}

// Einrichten nur mit dem Code aus der App; ein Ersatzcode bleibt dabei unverbraucht.
func TestPasskeyFindingSetupRefusesBackup(t *testing.T) {
	f := newPKEnv(t)
	uid, login := authAccount(f.atEnv, "zz-pf7", "user", "richtig", false)
	secret, backup := f.enrol(uid)
	f.warm()
	tok := f.session(login, secret)
	f.passkey(tok, secret)
	for _, code := range []string{backup[0], strings.ToUpper(backup[0]), " " + backup[0] + " "} {
		rec := f.asUser(f.h.PasskeySetup, pkHost+"/zwei-faktor/passkey/einrichten", url.Values{"password": {"richtig"}, "code": {code}}, tok)
		if to := rec.Header().Get("Location"); !strings.HasSuffix(to, "err=pk-app") {
			t.Errorf("Ersatzcode: %d %q", rec.Code, to)
		}
	}
	if n := f.id(`SELECT count(*)::text FROM user_totp_backup WHERE user_id = $1::uuid AND used_at IS NULL`, uid); n != "10" || f.count(uid) != "1" {
		t.Errorf("Ersatzcodes %s, Passkeys %s", n, f.count(uid))
	}
	f.valid("diese Anmeldung", tok, true)
}

// Eine vor Ersatzcode oder Zurücksetzen begonnene Einrichtung lässt sich danach nicht abschließen – auch nicht, wenn die
// Anfrage ihre Anmeldung schon vorher geprüft hat (stale) oder die Person frisch geladen ist.
func TestPasskeyFindingOpenSetup(t *testing.T) {
	f := newPKEnv(t)
	uid, login := authAccount(f.atEnv, "zz-pf8", "user", "richtig", false)
	secret, backup := f.enrol(uid)
	f.warm()
	ends := map[string]func(){
		"Ersatzcode": func() {
			res, err := f.h.totpCheck(f.ctx, uid, backup[0], "")
			if err != nil || !res.Backup {
				t.Fatalf("Ersatzcode: %+v %v", res, err)
			}
			backup = backup[1:]
		},
		"Zurücksetzen": func() {
			f.must(ResetTwoFactor(f.ctx, f.pool, uid))
			secret, backup = f.enrol(uid)
		},
	}
	for name, end := range ends {
		for _, stale := range []bool{true, false} {
			tok := f.session(login, secret)
			u, err := f.h.loadAccount(f.ctx, uid)
			f.must(err)
			ask, state, _ := f.setup(tok, secret)
			ans := (&softKey{}).create(t, ask)
			end()
			if !stale {
				u, err = f.h.loadAccount(f.ctx, uid)
				f.must(err)
			}
			rec := f.serve(func(w http.ResponseWriter, r *http.Request) {
				f.h.PasskeyConfirm(w, r.WithContext(context.WithValue(r.Context(), "user", u)))
			}, http.MethodPost, pkHost+"/zwei-faktor/passkey/bestaetigen", url.Values{"stand": {state}, "antwort": {ans}, "name": {"n"}}, tok)
			if to := rec.Header().Get("Location"); !strings.HasSuffix(to, "err=pk-alt") || f.count(uid) != "0" {
				t.Errorf("%s (stale %v): %q, Passkeys %s", name, stale, to, f.count(uid))
			}
			f.exec(`DELETE FROM user_passkeys WHERE user_id = $1::uuid`, uid)
			f.now = f.now.Add(time.Minute)
		}
	}
}

// Ohne Passkey unter dieser Adresse öffnet die installierte Website wieder den Leitstand.
func TestPasskeyFindingDueWithoutPasskey(t *testing.T) {
	f := newPKEnv(t)
	uid, login := authAccount(f.atEnv, "zz-pf9", "user", "richtig", false)
	secret, _ := f.enrol(uid)
	f.warm()
	open := func() string {
		r := httptest.NewRequest(http.MethodGet, pkHost+"/tickets", nil)
		r.Header.Set("Sec-Fetch-Dest", "document")
		r.AddCookie(&http.Cookie{Name: pwaCookie, Value: "1"})
		r.AddCookie(&http.Cookie{Name: passkeyKnown, Value: "1"})
		w := httptest.NewRecorder()
		f.h.authMiddleware(http.NotFoundHandler()).ServeHTTP(w, r)
		return w.Header().Get("Location")
	}
	f.passkey(f.session(login, secret), secret)
	if to := open(); !strings.HasPrefix(to, "/login") {
		t.Errorf("mit Passkey: %q", to)
	}
	f.exec(`DELETE FROM user_passkeys WHERE rp_id = $1`, pkRP)
	if to := open(); to != "/global/" {
		t.Errorf("ohne Passkey: %q", to)
	}
}

// Ein Datenbankfehler beim Laden des Kontos ist kein Fehlversuch.
func TestPasskeyFindingAccountError(t *testing.T) {
	f := newPKEnv(t)
	uid, login := authAccount(f.atEnv, "zz-pfa", "user", "richtig", false)
	secret, _ := f.enrol(uid)
	f.warm()
	k := f.passkey(f.session(login, secret), secret)
	broken, err := pgxpool.New(f.ctx, os.Getenv("PDH_TEST_DSN"))
	f.must(err)
	broken.Close()
	good := f.h.users
	check := func() (v passkeyVerdict) {
		a := f.start()
		f.serve(func(_ http.ResponseWriter, r *http.Request) { v = f.h.passkeyCheck(r, nil) }, http.MethodPost, pkHost+"/login/passkey",
			url.Values{"stand": {a.state}, "antwort": {k.sign(a.challenge)}}, a.cookie)
		return v
	}
	f.h.users = users.NewService(users.NewRepository(broken), f.h.jwtSecret, 1)
	for i := 0; i < 30; i++ {
		if v := check(); v.err == nil || v.res.Wait > 0 {
			t.Errorf("Versuch %d: kein Fehler gemeldet: %+v", i, v)
			break
		}
	}
	f.h.users = good
	if v := check(); v.err != nil || !v.res.OK {
		t.Errorf("danach gebremst oder abgewiesen: %+v", v)
	}
	k.user = make([]byte, 16) // unbekanntes Konto zählt weiter als Fehlversuch
	if v := check(); v.err != nil || v.res.OK || v.res.Unchecked || v.why != "konto unbekannt" {
		t.Errorf("unbekanntes Konto: %+v", v)
	}
}

// Ein Ersatzcode meldet alle PDH-Apps der Person ab: die benutzte und die freigegebene, noch nicht abgeholte. Fremde
// und schon gesperrte Geräte bleiben, wie sie sind.
func TestPasskeyFindingBackupEndsApps(t *testing.T) {
	f := newPKEnv(t)
	uid, login := authAccount(f.atEnv, "zz-pf-app", "user", "richtig", false)
	other, _ := authAccount(f.atEnv, "zz-pf-app2", "user", "richtig", false)
	_, backup := f.enrol(uid)
	f.grant(uid, permAppUse, "", true)
	f.warm()
	device := func(owner, name string, token any, revoked bool) string {
		_, pub := appTestKey(t)
		id := f.id(`INSERT INTO app_devices (user_id, public_key, key_fingerprint, token_sha256, platform, label, revoked_at)
			VALUES ($1::uuid, $2, $3, $4, 'android', $5, CASE WHEN $6 THEN now() - interval '1 day' END) RETURNING id::text`,
			owner, pub, appKeyFingerprint(pub), token, name, revoked)
		t.Cleanup(func() {
			appDeviceCache.forget(id)
			_, _ = f.pool.Exec(context.Background(), `DELETE FROM app_devices WHERE id = $1::uuid`, id)
		})
		return id
	}
	used := device(uid, "Pixel", hashAppToken("pdha_zz-"+f.sfx), false)
	waiting := device(uid, "", nil, false)
	old := device(uid, "Alt", nil, true)
	foreign := device(other, "Fremd", nil, false)
	was := f.id(`SELECT revoked_at::text FROM app_devices WHERE id = $1::uuid`, old)
	// im Zwischenspeicher gilt das Gerät noch
	if ok, err := appDeviceCache.activeErr(f.ctx, used, uid, f.h.appDeviceActive); err != nil || !ok {
		t.Fatalf("Gerät vorher: %v %v", ok, err)
	}
	if f.backupLogin(login, "falsch-falsc") != nil {
		t.Fatal("falscher Code angenommen")
	}
	if n := f.id(`SELECT count(*)::text FROM app_devices WHERE user_id = $1::uuid AND revoked_at IS NULL`, uid); n != "2" {
		t.Fatalf("falscher Code hat Geräte abgemeldet: %s gelten", n)
	}

	f.valid("Anmeldung mit Ersatzcode", f.backupLogin(login, backup[0]), true)
	for _, id := range []string{used, waiting} {
		if f.id(`SELECT (revoked_at IS NOT NULL AND revoked_by = user_id)::text FROM app_devices WHERE id = $1::uuid`, id) != "true" {
			t.Errorf("Gerät %s gilt weiter", id)
		}
	}
	if ok, err := appDeviceCache.activeErr(f.ctx, used, uid, f.h.appDeviceActive); err != nil || ok {
		t.Errorf("Zwischenspeicher: Gerät gilt weiter (%v)", err)
	}
	if f.id(`SELECT revoked_at::text FROM app_devices WHERE id = $1::uuid`, old) != was {
		t.Error("früher gesperrtes Gerät geändert")
	}
	if f.id(`SELECT (revoked_at IS NULL)::text FROM app_devices WHERE id = $1::uuid`, foreign) != "true" {
		t.Error("fremdes Gerät abgemeldet")
	}
	if n := f.id(`SELECT count(*)::text FROM record_history WHERE ref_type = 'user' AND ref_id = $1::uuid AND action = 'app_device_revoked'`, uid); n != "2" {
		t.Errorf("Verlauf: %s Einträge", n)
	}
	f.noted(uid, "PDH-App") // auch ohne Passkeys kommt der Hinweis

	// ohne Geräte und Passkeys: kein Hinweis
	f.valid("zweiter Ersatzcode", f.backupLogin(login, backup[1]), true)
	if len(f.notes) != 0 {
		t.Errorf("Hinweis ohne Anlass: %q", f.notes)
	}
}
