//go:build integration

package web

import (
	"context"
	"html"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/pkg/config"
)

// TestSSOKeycloakLab: echter Anbieter (Keycloak aus deploy/lab/keycloak). Läuft nur mit PDH_TEST_KEYCLOAK
// (Aussteller, z. B. http://127.0.0.1:8180/realms/pdh), sonst übersprungen.
func TestSSOKeycloakLab(t *testing.T) {
	iss := strings.TrimRight(os.Getenv("PDH_TEST_KEYCLOAK"), "/")
	if iss == "" {
		t.Skip("PDH_TEST_KEYCLOAK nicht gesetzt (Keycloak-Labor nicht gestartet)")
	}
	e := newATEnv(t)
	t.Setenv("PDH_SETTINGS_KEY", strings.Repeat("k", 40))
	ssoTestLoopback = true
	t.Cleanup(func() { ssoTestLoopback = false })
	h := e.saverH()
	h.authNetsFn = func(context.Context) authNetConfig { return authNetConfig{} }
	e.setting(ssoSettingExtra, "http://localhost")
	enc, err := config.EncryptSecret("lab-secret")
	e.must(err)
	e.exec(`DELETE FROM sso_providers WHERE kind = 'oidc'`)
	pid := e.id(`INSERT INTO sso_providers (kind, label, issuer, client_id, client_secret, enabled)
		VALUES ('oidc', 'Keycloak', $1, 'pdh-sso', $2, true) RETURNING id::text`, iss, enc)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM sso_identities WHERE provider_id = $1::uuid`, pid)
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM sso_expected WHERE provider_id = $1::uuid`, pid)
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM sso_providers WHERE id = $1::uuid`, pid)
	})
	p, err := h.ssoProviderByID(e.ctx, pid)
	e.must(err)
	e.exec(`UPDATE sso_providers SET checked_at = now(), checked_fp = $2 WHERE id = $1::uuid`, pid, h.ssoFingerprint(p))
	annaMail := "anna@firma.test"
	annaID := e.user("kcAnna", "viewer", false)
	e.exec(`UPDATE users SET email = $2 WHERE id = $1::uuid`, annaID, annaMail)
	// Erste Verbindung nur über eine Vormerkung (Korrekturrunde 2), hier die bestätigte E-Mail. Vorgemerkt von einer
	// Person mit system.sso und höherem Rang – das wird beim Verbrauch neu geprüft.
	reg := e.user("kcReg", "admin", false)
	e.must(e.rb.RefreshCache(e.ctx))
	e.exec(`INSERT INTO sso_expected (provider_id, user_id, kind, value, created_by) VALUES ($1::uuid, $2::uuid, 'email', $3, $4::uuid)`, pid, annaID, annaMail, reg)

	// Discovery und Schlüssel wie bei „Prüfen“.
	ctx, cancel := context.WithTimeout(e.ctx, 20*time.Second)
	defer cancel()
	d, err := ssoFetchDiscovery(ctx, iss)
	if err != nil {
		t.Fatalf("discovery: %v", err)
	}
	if d.Issuer != iss {
		t.Fatalf("issuer weicht ab: %s", d.Issuer)
	}
	okS256 := false
	for _, m := range d.CodeChallengeMethods {
		okS256 = okS256 || m == "S256"
	}
	if !okS256 {
		t.Fatal("Keycloak meldet kein S256")
	}

	rt := chi.NewRouter()
	rt.Get("/login/sso/start", h.SSOStart)
	rt.Get("/login/sso/callback/{id}", h.SSOCallback)

	run := func(user, pw string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, "http://localhost/login/sso/start?p="+pid, nil)
		r.RemoteAddr = "127.0.0.1:5555"
		w := httptest.NewRecorder()
		rt.ServeHTTP(w, r)
		if w.Code != http.StatusFound {
			t.Fatalf("start: %d", w.Code)
		}
		var ck []*http.Cookie
		ck = append(ck, w.Result().Cookies()...)
		cb := keycloakLogin(t, w.Header().Get("Location"), user, pw)
		u, err := url.Parse(cb)
		e.must(err)
		r2 := httptest.NewRequest(http.MethodGet, "http://localhost"+u.RequestURI(), nil)
		r2.RemoteAddr = "127.0.0.1:5555"
		for _, c := range ck {
			r2.AddCookie(c)
		}
		w2 := httptest.NewRecorder()
		rt.ServeHTTP(w2, r2)
		return w2
	}

	w := run("anna", "anna-lab")
	if !hasSession(w) {
		t.Fatalf("Anmeldung mit Keycloak ohne Sitzung: %s", w.Header().Get("Location"))
	}
	// Unbestätigte E-Mail (bert): keine Verbindung.
	bertID := e.user("kcBert", "viewer", false)
	e.exec(`UPDATE users SET email = 'bert@firma.test' WHERE id = $1::uuid`, bertID)
	e.exec(`INSERT INTO sso_expected (provider_id, user_id, kind, value, created_by) VALUES ($1::uuid, $2::uuid, 'email', 'bert@firma.test', $3::uuid)`, pid, bertID, reg)
	if w := run("bert", "bert-lab"); hasSession(w) {
		t.Fatal("unbestätigte E-Mail darf sich nicht verbinden")
	}
}

// keycloakLogin: Anmeldeformular von Keycloak ausfüllen und die Weiterleitung zur Rückkehradresse abfangen.
func keycloakLogin(t *testing.T, authURL, user, pw string) string {
	t.Helper()
	jar, _ := cookiejar.New(nil)
	var last string
	cl := &http.Client{Jar: jar, Timeout: 20 * time.Second, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if strings.HasPrefix(req.URL.String(), "http://localhost/") {
			last = req.URL.String()
			return http.ErrUseLastResponse
		}
		return nil
	}}
	resp, err := cl.Get(authURL)
	if err != nil {
		t.Fatalf("authorize: %v", err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	m := regexp.MustCompile(`action="([^"]+)"`).FindSubmatch(b)
	if m == nil {
		t.Fatalf("kein Anmeldeformular: %.200s", b)
	}
	action := html.UnescapeString(string(m[1]))
	resp, err = cl.PostForm(action, url.Values{"username": {user}, "password": {pw}, "credentialId": {""}})
	if err != nil {
		if last == "" {
			t.Fatalf("anmelden: %v", err)
		}
	} else {
		resp.Body.Close()
	}
	if last == "" {
		t.Fatalf("Keycloak leitete nicht zur Rückkehradresse weiter")
	}
	return last
}
