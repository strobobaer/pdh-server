//go:build integration

package web

// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run TestAppAddress ./internal/web/

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"pdh/internal/core/users"
)

// Nur unter der Adresse der Web-App führt „/“ zum Startbildschirm.
func TestAppAddressOpensStart(t *testing.T) {
	tmpl := loadTestTemplates(t)
	s := newAppStartEnv(t)
	s.h.tmpl, s.h.jwtSecret, s.h.rbac = tmpl, "test", s.rb
	s.h.mailCfg.PublicURL, s.h.mailCfg.AppURL = "https://pdh.example", "https://app.pdh.example"
	app := func(host string) bool {
		r := httptest.NewRequest("GET", "/", nil)
		r.Host = host
		return s.h.onAppAddress(r)
	}
	for host, want := range map[string]bool{"app.pdh.example": true, "APP.pdh.example": true, "pdh.example": false, "boese.example": false} {
		if app(host) != want {
			t.Errorf("%s: %v", host, !want)
		}
	}
	r := httptest.NewRequest("GET", "/", nil)
	r.Host = "app.pdh.example"
	r.Header.Set("User-Agent", "Mozilla/5.0 (iPhone)") // am PC öffnet mit app.desktop das volle PDH (app_view_integration_test.go)
	rec := httptest.NewRecorder()
	s.h.Dashboard(rec, withUser(r, &users.User{ID: s.uid, Role: users.RoleAdmin}))
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != startURL {
		t.Errorf("Startseite: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	s.h.mailCfg.AppURL = ""
	if app("app.pdh.example") {
		t.Error("ohne Eintrag erkannt")
	}
}

// Ein Passkey der öffentlichen Adresse meldet auch unter der Web-App an, aber nur mit deren eigener Herkunft.
func TestAppAddressPasskeyLogin(t *testing.T) {
	const app = "https://app.pdh.example"
	f := newPKEnv(t)
	f.h.mailCfg.AppURL = app
	uid, login := authAccount(f.atEnv, "zz-pkapp", "admin", "richtig", false)
	secret, _ := f.enrol(uid)
	f.warm()
	k := f.passkey(f.session(login, secret), secret)
	use := func(origin string) *httptest.ResponseRecorder {
		rec := f.serve(f.h.LoginPasskeyStart, http.MethodPost, app+"/login/passkey/start", nil)
		var o struct {
			PublicKey struct{ Challenge, RpID string }
			Stand     string
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &o); err != nil || o.PublicKey.RpID != pkRP {
			t.Fatalf("Frage: %v %s", err, rec.Body.String())
		}
		k.origin = origin
		return f.serve(f.h.LoginPasskeyPost, http.MethodPost, app+"/login/passkey",
			url.Values{"stand": {o.Stand}, "antwort": {k.sign(o.PublicKey.Challenge)}}, setCookieValue(rec, passkeyCookie))
	}
	f.refused("fremde Herkunft", use("https://boese.pdh.example"))
	rec := use(app)
	if c := setCookieValue(rec, "pdh_token"); c == nil || c.Value == "" || strings.Contains(rec.Header().Get("Location"), "err") {
		t.Errorf("keine Anmeldung: %d %q", rec.Code, rec.Header().Get("Location"))
	}
}
