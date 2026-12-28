//go:build integration

package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

// Nach dem Einarbeiten von main (0.82.214): „Angemeldet bleiben“ (remember_device.go) öffnet bei „Nur SSO“
// keine Sitzung mehr für Personen ohne Ausnahme – das Cookie stammt aus einer Kennwort-Anmeldung.
func TestSSORememberedDeviceOnlySSO(t *testing.T) {
	s := newSSOEnv(t)
	rt := routeSSO(s)
	uid, login := s.pwUser("ssoRem", "viewer")
	w := s.postForm(rt, "/login", url.Values{"email": {login}, "password": {"Geheim-12345"}, "merken": {"1"}})
	var remember *http.Cookie
	for _, c := range w.Result().Cookies() {
		if c.Name == rememberCookie && c.Value != "" {
			remember = c
		}
	}
	if remember == nil {
		t.Fatal("ohne Nur SSO muss „Angemeldet bleiben“ ein Gerät merken")
	}
	visit := func() *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, "http://localhost/", nil)
		r.Header.Set("Accept", "text/html")
		r.AddCookie(remember)
		r.RemoteAddr = "127.0.0.1:5555"
		rec := httptest.NewRecorder()
		rt.ServeHTTP(rec, r)
		return rec
	}
	if !hasSession(visit()) {
		t.Fatal("ohne Nur SSO meldet das gemerkte Gerät wieder an")
	}
	s.setting(ssoSettingOnly, "1")
	if hasSession(visit()) {
		t.Fatal("bei Nur SSO darf das gemerkte Gerät ohne Ausnahme keine Sitzung öffnen")
	}
	s.exec(`UPDATE users SET sso_password_exempt = true WHERE id = $1::uuid`, uid)
	if !hasSession(visit()) {
		t.Fatal("eine Ausnahme bleibt mit dem gemerkten Gerät angemeldet")
	}
}

// Zeitarbeitskräfte (external_users.go): nach dem Einsatzende oder bei „nur Karte“ keine Sitzung per SSO.
func TestSSOFinishExternalUser(t *testing.T) {
	s := newSSOEnv(t)
	routeSSO(s)
	uid, _ := s.pwUser("ssoExt", "viewer")
	finish := func() *httptest.ResponseRecorder {
		u, err := s.h.users.GetByID(s.ctx, uid)
		s.must(err)
		r := httptest.NewRequest(http.MethodGet, "http://localhost/login/sso/callback/x", nil)
		r.RemoteAddr = "127.0.0.1:5555"
		rec := httptest.NewRecorder()
		s.h.ssoFinish(rec, r, u, "sso", "test", map[string]interface{}{"sso": "test"}, "/", true)
		return rec
	}
	if !hasSession(finish()) {
		t.Fatal("ein gewöhnliches Konto bekommt eine Sitzung")
	}
	s.exec(`UPDATE users SET is_external = true, valid_until = (now() - interval '2 days')::date WHERE id = $1::uuid`, uid)
	if hasSession(finish()) {
		t.Fatal("nach dem Einsatzende keine Sitzung per SSO")
	}
}
