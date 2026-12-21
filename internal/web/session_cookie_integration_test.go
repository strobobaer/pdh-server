//go:build integration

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

	"github.com/golang-jwt/jwt/v5"
	"golang.org/x/crypto/bcrypt"

	"pdh/internal/core/users"
	"pdh/internal/ha"
)

// Jeder Weg, der eine Sitzung setzt, löscht den Ausweis des Bildschirmschoners (session_cookie.go) – hier die Wege
// mit Datenbank: Kurzsitzung (Kennwort und Karte), Gerätesitzung des Terminals aus dem Rückkehr-Cookie, Leitstand,
// Anmeldung während der Wartung, Nextcloud-Anmeldung, Pflichtwechsel des Kennworts.
func TestSessionWaysClearSaverPass(t *testing.T) {
	e := newATEnv(t)
	h, a := e.saverUnlockH()
	pass := &http.Cookie{Name: saverPassCookie, Value: "egal"}
	n := 0
	from := func(r *http.Request) *http.Request {
		n++
		r.RemoteAddr = a.inR(n) + ":5000"
		r.AddCookie(pass)
		return r
	}
	form := func(path string, v url.Values) *http.Request {
		r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(v.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		return from(r)
	}
	gotSession := func(t *testing.T, name string, w *httptest.ResponseRecorder) {
		t.Helper()
		if c := cookieOf(w, "pdh_token"); c == nil || c.Value == "" {
			t.Fatalf("%s: keine Sitzung (%d %s, Location %q)", name, w.Code, w.Body, w.Header().Get("Location"))
		}
		saverCleared(t, name, w)
	}
	// Konto mit Kennwort (Administrator: darf Kurzsitzung und Wartung)
	account := func(name, pw string) (string, string) {
		uid := e.user(name, "admin", false)
		b, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.MinCost)
		e.must(err)
		e.exec(`UPDATE users SET password_hash = $2, must_change_password = false WHERE id = $1::uuid`, uid, string(b))
		e.grant(uid, "system.override", "", true)
		e.warm()
		t.Cleanup(func() {
			_, _ = e.pool.Exec(context.Background(), `DELETE FROM auth_throttle WHERE key LIKE 'konto:%:'||$1`, uid)
		})
		return uid, name + e.sfx
	}

	sysUID := e.user("scSys", "terminal", true)
	sys, err := h.userByID(e.ctx, sysUID)
	e.must(err)

	t.Run("Kurzsitzung mit Kennwort", func(t *testing.T) {
		_, login := account("scOvP", "Richtig-123")
		r := form("/override-login", url.Values{"email": {login}, "password": {"Richtig-123"}})
		r.AddCookie(&http.Cookie{Name: "pdh_token", Value: "systemsitzung"})
		w := httptest.NewRecorder()
		h.OverrideLoginWeb(w, withUser(r, sys))
		gotSession(t, "Kurzsitzung mit Kennwort", w)
	})

	t.Run("Kurzsitzung mit Karte", func(t *testing.T) {
		uid, _ := account("scOvK", "Richtig-123")
		e.exec(`INSERT INTO user_cards (user_id, uid_hash) VALUES ($1::uuid, pdh_card_hash('SC-OV-`+e.sfx+`'))`, uid)
		r := form("/override-login/rfid", url.Values{"uid": {"SC-OV-" + e.sfx}})
		r.AddCookie(&http.Cookie{Name: "pdh_token", Value: "systemsitzung"})
		w := httptest.NewRecorder()
		h.OverrideLoginRFIDWeb(w, withUser(r, sys))
		gotSession(t, "Kurzsitzung mit Karte", w)
	})

	t.Run("Gerätesitzung des Terminals aus dem Rückkehr-Cookie", func(t *testing.T) {
		term := e.user("scTerm", "terminal", true)
		secret, err := newDeviceSecret()
		e.must(err)
		dev := e.id(`INSERT INTO terminal_devices (user_id, name, secret_sha256) VALUES ($1::uuid, 'ZZ-Ausweis', $2) RETURNING id::text`, term, hashDeviceSecret(secret))
		terminalDevices.forget(dev)
		t.Cleanup(func() {
			_, _ = e.pool.Exec(context.Background(), `DELETE FROM terminal_devices WHERE id = $1::uuid`, dev)
			terminalDevices.forget(dev)
		})
		c := jwt.MapClaims{"sub": term, "device": dev, "iat": time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix()}
		devTok, err := jwt.NewWithClaims(jwt.SigningMethodHS256, c).SignedString([]byte(h.jwtSecret))
		e.must(err)
		r := from(httptest.NewRequest(http.MethodGet, "/tickets", nil))
		r.AddCookie(&http.Cookie{Name: "pdh_return_token", Value: devTok})
		w := httptest.NewRecorder()
		if !h.pdhRestoreDevice(w, r) {
			t.Fatal("Gerätesitzung nicht wiederhergestellt")
		}
		gotSession(t, "Gerätesitzung des Terminals", w)
	})

	t.Run("Leitstand", func(t *testing.T) {
		h.boardPickFn = func(context.Context) bool { return true } // privates Netz zählt am Leitstand nur mit dem Rückfall als Kartennetz
		defer func() { h.boardPickFn = nil }()
		uid, _ := account("scBoard", "Richtig-123")
		e.exec(`INSERT INTO user_cards (user_id, uid_hash) VALUES ($1::uuid, pdh_card_hash('SC-LS-`+e.sfx+`'))`, uid)
		r := from(httptest.NewRequest(http.MethodPost, "/global/open", strings.NewReader(`{"rfid_uid":"SC-LS-`+e.sfx+`","next":"/"}`)))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.GlobalDashboardOpen(w, r)
		gotSession(t, "Leitstand", w)
	})

	t.Run("Anmeldung während der Wartung", func(t *testing.T) {
		_, login := account("scMaint", "Richtig-123")
		h.mlock.admin = func(*users.User) bool { return true }
		h.mlock.pwDue = func(*http.Request, *users.User) (bool, string) { return false, "" }
		t.Cleanup(func() { h.mlock.admin, h.mlock.pwDue = nil, nil })
		w := httptest.NewRecorder()
		h.maintLoginPost(w, form("/wartung/anmelden", url.Values{"email": {login}, "password": {"Richtig-123"}}), ha.UpdateView{})
		gotSession(t, "Anmeldung während der Wartung", w)
	})

	t.Run("Nextcloud", func(t *testing.T) {
		ncUID, _ := account("scNc", "Richtig-123")
		e.exec(`UPDATE users SET nextcloud_user_id = $2 WHERE id = $1::uuid`, ncUID, "nc-"+e.sfx)
		t.Setenv("PDH_NEXTCLOUD_SSO_SECRET", "nc-test-geheim")
		ts := strconv.FormatInt(time.Now().Unix(), 10)
		ncUser := "nc-" + e.sfx
		q := url.Values{"user": {ncUser}, "ts": {ts}, "sig": {signNextcloudSSO("nc-test-geheim", ncUser, ts)}}
		w := httptest.NewRecorder()
		h.NextcloudSSO(w, from(httptest.NewRequest(http.MethodGet, "/nextcloud/sso?"+q.Encode(), nil)))
		gotSession(t, "Nextcloud", w)
	})

	t.Run("Pflichtwechsel des Kennworts", func(t *testing.T) {
		uid, _ := account("scPw", "Richtig-123")
		u, err := h.users.GetByID(e.ctx, uid)
		e.must(err)
		tok, err := h.users.IssueToken(u, pwChangeTTL, map[string]interface{}{"scope": pwChangeScope})
		e.must(err)
		r := form("/login/change", url.Values{"password": {"Neu-Kennwort-2026!x"}, "password2": {"Neu-Kennwort-2026!x"}})
		r.AddCookie(&http.Cookie{Name: pwChangeCookie, Value: tok})
		w := httptest.NewRecorder()
		h.LoginChangePost(w, r)
		gotSession(t, "Pflichtwechsel des Kennworts", w)
	})
}

// K5: Kartenweg am Spiegel – die eigene Karte einer Person ohne Spiegel-Recht gilt wie eine unbekannte (gleiche
// Antwort, kein Cookie, kein Rückzug in der Datenbank); ein Administrator entsperrt mit seiner Karte.
func TestSaverUnlockMirrorCard(t *testing.T) {
	e := newATEnv(t)
	h, a := e.saverUnlockH()
	e.setting("screensaver.on", "true")
	plain := e.saverPerson("suMcP", "")
	admin := e.saverPerson("suMcA", "")
	e.exec(`INSERT INTO user_cards (user_id, uid_hash) VALUES ($1::uuid, pdh_card_hash('MC-P-`+e.sfx+`'))`, plain)
	e.exec(`INSERT INTO user_cards (user_id, uid_hash) VALUES ($1::uuid, pdh_card_hash('MC-A-`+e.sfx+`'))`, admin)
	_, plainPass := e.saverLocked(h, plain)
	adminTok, adminPass := e.saverLockedLost(h, admin)
	fp := tokenFingerprint(adminTok)

	m := e.saverH() // Spiegel, der nur Administratoren anlässt
	m.authNetsFn = h.authNetsFn
	m.mirror = MirrorInfo{On: true, Restricted: true}
	m.mirrorAdminFn = func(r *http.Request) bool {
		u, _ := r.Context().Value("user").(*users.User)
		return u != nil && u.ID == admin
	}
	unknown := saverUnlockFrom(m, a.inR(1), `{"art":"karte","karte":"MC-GIBTSNICHT-`+e.sfx+`"}`, plainPass)
	own := saverUnlockFrom(m, a.inR(2), `{"art":"karte","karte":"MC-P-`+e.sfx+`"}`, plainPass)
	if unknown.Code != http.StatusUnauthorized || own.Code != unknown.Code || own.Body.String() != unknown.Body.String() || len(own.Result().Cookies()) != 0 {
		t.Fatalf("Spiegel, eigene Karte ohne Recht: unbekannt %d %s, eigene %d %s", unknown.Code, unknown.Body, own.Code, own.Body)
	}
	w := saverUnlockFrom(m, a.inR(3), `{"art":"karte","karte":"MC-A-`+e.sfx+`"}`, adminPass)
	if w.Code != http.StatusOK || cookieOf(w, "pdh_token") == nil {
		t.Fatalf("Spiegel, Administrator mit Karte: %d %s", w.Code, w.Body)
	}
	var n int
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM session_revocations WHERE token_hash = $1`, fp).Scan(&n))
	if n != 0 {
		t.Error("Spiegel hat den Rückzug in die Datenbank geschrieben")
	}
	if m.sessionUser(saverHTTP("GET", "/tickets", "", tokCookie(adminTok))) != nil {
		t.Error("Spiegel: Token beim Sperren gilt nach dem Entsperren mit Karte")
	}
}
