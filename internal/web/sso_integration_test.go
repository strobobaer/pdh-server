//go:build integration

// Anmeldung per SSO: nachgebildeter OpenID-Connect-Anbieter (httptest) gegen die Prüfdatenbank.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run SSO ./internal/web/
package web

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/golang-jwt/jwt/v5"

	"pdh/internal/core/users"
	"pdh/pkg/config"
)

// fakeIdP: Anbieter mit Discovery, Schlüsselsatz und Token-Endpunkt.
type fakeIdP struct {
	srv    *httptest.Server
	key    *rsa.PrivateKey
	nonce  string
	claims jwt.MapClaims // je Lauf gesetzt: sub, email, email_verified, name
	cid    string
	down   bool
}

func newFakeIdP(t *testing.T, cid string) *fakeIdP {
	t.Helper()
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeIdP{key: k, cid: cid}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		if f.down {
			http.Error(w, "weg", http.StatusServiceUnavailable)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer": f.srv.URL, "authorization_endpoint": f.srv.URL + "/authorize", "token_endpoint": f.srv.URL + "/token",
			"jwks_uri": f.srv.URL + "/jwks", "code_challenge_methods_supported": []string{"S256"},
			"id_token_signing_alg_values_supported": []string{"RS256"}, "response_types_supported": []string{"code"},
		})
	})
	mux.HandleFunc("/jwks", func(w http.ResponseWriter, r *http.Request) {
		n := k.PublicKey.N.Bytes()
		e := strconv.FormatInt(int64(k.PublicKey.E), 10)
		_ = e
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]any{{
			"kty": "RSA", "kid": "k1", "use": "sig", "alg": "RS256",
			"n": idpB64(n), "e": idpB64([]byte{0x01, 0x00, 0x01}),
		}}})
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.PostForm.Get("code_verifier") == "" || r.PostForm.Get("code") != "abc" {
			http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
			return
		}
		c := jwt.MapClaims{"iss": f.srv.URL, "aud": f.cid, "exp": time.Now().Add(5 * time.Minute).Unix(),
			"iat": time.Now().Unix(), "nonce": f.nonce}
		for kk, v := range f.claims {
			c[kk] = v
		}
		tk := jwt.NewWithClaims(jwt.SigningMethodRS256, c)
		tk.Header["kid"] = "k1"
		s, err := tk.SignedString(k)
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "at", "token_type": "Bearer", "id_token": s, "expires_in": 300})
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func idpB64(b []byte) string {
	const tbl = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"
	var sb strings.Builder
	for i := 0; i < len(b); i += 3 {
		var v uint32
		n := 0
		for j := 0; j < 3; j++ {
			v <<= 8
			if i+j < len(b) {
				v |= uint32(b[i+j])
				n++
			}
		}
		for j := 0; j < n+1; j++ {
			sb.WriteByte(tbl[(v>>(18-6*uint(j)))&63])
		}
	}
	return sb.String()
}

type ssoEnv struct {
	*atEnv
	h   *Handler
	idp *fakeIdP
	pid string
	r   http.Handler
	reg string // Administrator, der in Tests Kennungen vormerkt
}

func newSSOEnv(t *testing.T) *ssoEnv {
	t.Helper()
	e := newATEnv(t)
	e.exec(`DELETE FROM auth_throttle`) // Labor-Datenbank: Bremse der Absender zurücksetzen
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM auth_throttle`) })
	t.Setenv("PDH_SETTINGS_KEY", strings.Repeat("k", 40))
	ssoTestLoopback = true
	t.Cleanup(func() { ssoTestLoopback = false })
	ssoDiscCache.mu.Lock()
	ssoDiscCache.m = map[string]*ssoCacheEntry{}
	ssoDiscCache.mu.Unlock()
	h := &Handler{db: e.pool, rbac: e.rb, jwtSecret: "test-geheim",
		users: users.NewService(users.NewRepository(e.pool), "test-geheim", 1), tmpl: loadTestTemplates(t)}
	h.authNetsFn = func(context.Context) authNetConfig { return authNetConfig{} }
	e.setting(ssoSettingExtra, "http://localhost")
	e.setting(ssoSettingOnly, "0")
	idp := newFakeIdP(t, "pdh-client")
	enc, err := config.EncryptSecret("geheim")
	e.must(err)
	e.exec(`DELETE FROM sso_providers WHERE kind = 'oidc'`)
	pid := e.id(`INSERT INTO sso_providers (kind, label, issuer, client_id, client_secret, enabled)
		VALUES ('oidc', 'Lab', $1, 'pdh-client', $2, true) RETURNING id::text`, idp.srv.URL, enc)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM sso_identities WHERE provider_id = $1::uuid`, pid)
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM sso_expected WHERE provider_id = $1::uuid`, pid)
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM sso_providers WHERE id = $1::uuid`, pid)
	})
	p, err := h.ssoProviderByID(e.ctx, pid)
	e.must(err)
	e.exec(`UPDATE sso_providers SET checked_at = now(), checked_fp = $2 WHERE id = $1::uuid`, pid, h.ssoFingerprint(p))
	rt := chi.NewRouter()
	rt.Get("/login/sso/start", h.SSOStart)
	rt.Get("/login/sso/callback/{id}", h.SSOCallback)
	// Wer Kennungen vormerkt: Administrator mit system.sso (wird beim Verbrauch neu geprüft).
	reg := e.user("ssoReg", "admin", false)
	e.must(e.rb.RefreshCache(e.ctx))
	return &ssoEnv{atEnv: e, h: h, idp: idp, pid: pid, r: rt, reg: reg}
}

func (s *ssoEnv) get(path string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodGet, "http://localhost"+path, nil)
	r.RemoteAddr = "127.0.0.1:5555"
	for _, c := range cookies {
		r.AddCookie(c)
	}
	w := httptest.NewRecorder()
	s.r.ServeHTTP(w, r)
	return w
}

// login: Start und Rückkehr mit den Angaben des Anbieters; liefert die Antwort der Rückkehr.
func (s *ssoEnv) login(claims jwt.MapClaims) *httptest.ResponseRecorder {
	s.t.Helper()
	w := s.get("/login/sso/start?p=" + s.pid)
	if w.Code != http.StatusFound {
		s.t.Fatalf("start: %d", w.Code)
	}
	loc, err := url.Parse(w.Header().Get("Location"))
	s.must(err)
	q := loc.Query()
	if q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" || q.Get("state") == "" || q.Get("nonce") == "" {
		s.t.Fatalf("start ohne PKCE/State/Nonce: %s", loc)
	}
	s.idp.nonce, s.idp.claims = q.Get("nonce"), claims
	var ck []*http.Cookie
	for _, c := range w.Result().Cookies() {
		if strings.Contains(c.Name, "pdh_sso") {
			ck = append(ck, c)
		}
	}
	if len(ck) == 0 {
		s.t.Fatal("kein State-Cookie")
	}
	return s.get("/login/sso/callback/"+s.pid+"?code=abc&state="+url.QueryEscape(q.Get("state")), ck...)
}

func hasSession(w *httptest.ResponseRecorder) bool {
	for _, c := range w.Result().Cookies() {
		if c.Name == "pdh_token" && c.Value != "" {
			return true
		}
	}
	return false
}

func (s *ssoEnv) person(name, role, email string) string {
	uid := s.user(name, role, false)
	s.exec(`UPDATE users SET email = $2 WHERE id = $1::uuid`, uid, email)
	return uid
}

func TestSSOLoginFlow(t *testing.T) {
	s := newSSOEnv(t)

	t.Run("ohne Konto abgewiesen", func(t *testing.T) {
		w := s.login(jwt.MapClaims{"sub": "u-niemand", "email": "niemand" + s.sfx + "@firma.test", "email_verified": true})
		if hasSession(w) || !strings.Contains(w.Header().Get("Location"), "sso=nokonto") {
			t.Fatalf("erwartet nokonto ohne Sitzung: %d %s", w.Code, w.Header().Get("Location"))
		}
	})

	t.Run("gleiche E-Mail ohne Vormerkung verbindet nicht", func(t *testing.T) {
		mail := "emil" + s.sfx + "@firma.test"
		s.person("ssoEmil", "viewer", mail)
		w := s.login(jwt.MapClaims{"sub": "u-emil-" + s.sfx, "email": mail, "email_verified": true})
		if hasSession(w) || !strings.Contains(w.Header().Get("Location"), "sso=nokonto") {
			t.Fatalf("gleiche E-Mail allein darf nicht verbinden: %s", w.Header().Get("Location"))
		}
	})

	t.Run("Verbindung über vorgemerkte E-Mail, danach über die Kennung", func(t *testing.T) {
		mail := "anna" + s.sfx + "@firma.test"
		uid := s.person("ssoAnna", "viewer", mail)
		s.exec(`INSERT INTO sso_expected (provider_id, user_id, kind, value, created_by) VALUES ($1::uuid, $2::uuid, 'email', $3, $4::uuid)`, s.pid, uid, mail, s.reg)
		w := s.login(jwt.MapClaims{"sub": "u-anna-" + s.sfx, "email": mail, "email_verified": true, "name": "Anna"})
		if !hasSession(w) {
			t.Fatalf("keine Sitzung: %d %s", w.Code, w.Header().Get("Location"))
		}
		var n, left int
		s.must(s.pool.QueryRow(s.ctx, `SELECT count(*) FROM sso_identities WHERE user_id = $1::uuid AND bound_via = 'expected'`, uid).Scan(&n))
		if n != 1 {
			t.Fatalf("Bindung fehlt: %d", n)
		}
		s.must(s.pool.QueryRow(s.ctx, `SELECT count(*) FROM sso_expected WHERE user_id = $1::uuid`, uid).Scan(&left))
		if left != 0 {
			t.Fatal("Vormerkung nach der Bindung nicht verbraucht")
		}
		// Zweite Anmeldung: ohne E-Mail im Token, nur die Kennung zählt.
		w = s.login(jwt.MapClaims{"sub": "u-anna-" + s.sfx})
		if !hasSession(w) {
			t.Fatalf("zweite Anmeldung ohne Sitzung: %s", w.Header().Get("Location"))
		}
		// Anderes Konto beim Anbieter mit derselben E-Mail, aber anderer Kennung: nicht anmelden.
		w = s.login(jwt.MapClaims{"sub": "u-fremd-" + s.sfx, "email": mail, "email_verified": true})
		if hasSession(w) {
			t.Fatal("anderes Konto beim Anbieter hat sich angemeldet")
		}
	})

	t.Run("unbestätigte E-Mail genügt der Vormerkung nicht", func(t *testing.T) {
		mail := "bert" + s.sfx + "@firma.test"
		uid := s.person("ssoBert", "viewer", mail)
		s.exec(`INSERT INTO sso_expected (provider_id, user_id, kind, value, created_by) VALUES ($1::uuid, $2::uuid, 'email', $3, $4::uuid)`, s.pid, uid, mail, s.reg)
		w := s.login(jwt.MapClaims{"sub": "u-bert-" + s.sfx, "email": mail, "email_verified": false})
		if hasSession(w) {
			t.Fatal("unbestätigte E-Mail genügt nicht")
		}
	})

	t.Run("vorgemerkte Kennung (sub) verbindet einmal", func(t *testing.T) {
		uid := s.person("ssoCora", "admin", "cora"+s.sfx+"@firma.test")
		s.exec(`INSERT INTO sso_expected (provider_id, user_id, kind, value, created_by) VALUES ($1::uuid, $2::uuid, 'sub', $3, $4::uuid)`, s.pid, uid, "u-cora-"+s.sfx, s.reg)
		if w := s.login(jwt.MapClaims{"sub": "u-cora-fremd-" + s.sfx}); hasSession(w) {
			t.Fatal("andere Kennung hat sich verbunden")
		}
		if w := s.login(jwt.MapClaims{"sub": "u-cora-" + s.sfx}); !hasSession(w) {
			t.Fatalf("vorgemerkte Kennung verbindet nicht: %s", w.Header().Get("Location"))
		}
	})

	t.Run("falsche Zustandskennung", func(t *testing.T) {
		w := s.get("/login/sso/start?p=" + s.pid)
		var ck []*http.Cookie
		for _, c := range w.Result().Cookies() {
			ck = append(ck, c)
		}
		w = s.get("/login/sso/callback/"+s.pid+"?code=abc&state=falsch", ck...)
		if hasSession(w) || w.Code != http.StatusFound {
			t.Fatalf("falscher state: %d", w.Code)
		}
	})

	t.Run("ohne Cookie", func(t *testing.T) {
		w := s.get("/login/sso/callback/" + s.pid + "?code=abc&state=x")
		if hasSession(w) {
			t.Fatal("ohne Cookie angemeldet")
		}
	})
}

func TestSSOOnlyPasswords(t *testing.T) {
	s := newSSOEnv(t)
	ctx := s.ctx
	uid := s.person("ssoPw", "viewer", "pw"+s.sfx+"@firma.test")
	u, err := s.h.users.GetByID(ctx, uid)
	s.must(err)

	if s.h.ssoPasswordDenied(ctx, u, "passwort") {
		t.Fatal("ohne Nur SSO darf nichts gesperrt sein")
	}
	s.setting(ssoSettingOnly, "1")
	for _, m := range []string{"passwort", "api", "wartung", "override", "unbekannt"} {
		if !s.h.ssoPasswordDenied(ctx, u, m) {
			t.Fatalf("%s müsste bei Nur SSO gesperrt sein", m)
		}
	}
	for _, m := range []string{"passwort-aendern", saverUnlockMethod, "terminal-kennwort", "terminal-karte"} {
		if s.h.ssoPasswordDenied(ctx, u, m) {
			t.Fatalf("%s muss bei Nur SSO ausgenommen sein", m)
		}
	}
	s.exec(`UPDATE users SET sso_password_exempt = true WHERE id = $1::uuid`, uid)
	if s.h.ssoPasswordDenied(ctx, u, "passwort") {
		t.Fatal("ausgenommene Person darf sich mit Passwort anmelden")
	}
	s.exec(`UPDATE users SET sso_password_exempt = false WHERE id = $1::uuid`, uid)
	// Kein Anbieter angeboten: fail-closed, das Kennwort bleibt gesperrt (nur Ausnahmen und der Notfallschalter öffnen).
	s.exec(`UPDATE sso_providers SET enabled = false WHERE id = $1::uuid`, s.pid)
	if !s.h.ssoPasswordDenied(ctx, u, "passwort") {
		t.Fatal("ohne angebotenen Anbieter muss Nur SSO weiter sperren (fail-closed)")
	}
	s.exec(`UPDATE sso_providers SET enabled = true WHERE id = $1::uuid`, s.pid)
	// Notfallschalter der Umgebung.
	t.Setenv("PDH_AUTH_SSO_ONLY", "off")
	if s.h.ssoPasswordDenied(ctx, u, "passwort") {
		t.Fatal("PDH_AUTH_SSO_ONLY=off muss die Sperre aufheben")
	}
}

func TestSSOOutageWatch(t *testing.T) {
	s := newSSOEnv(t)
	ctx := s.ctx
	s.setting(ssoSettingOnly, "1")
	s.setting(ssoSettingOutageSince, "")
	s.setting(ssoSettingOutageOpen, "")
	var notes []string
	s.h.ssoNoticeFn = func(b string) { notes = append(notes, b) }
	down := true
	s.h.ssoProbeFn = func(context.Context, ssoProvider) error {
		if down {
			return &ssoFetchError{Outage: true, Msg: "nicht erreichbar"}
		}
		return nil
	}
	t0 := time.Now()
	s.h.ssoWatchOnce(ctx, t0)
	if s.h.ssoOutageOpen(ctx) {
		t.Fatal("sofort geöffnet")
	}
	s.h.ssoWatchOnce(ctx, t0.Add(4*time.Minute))
	if s.h.ssoOutageOpen(ctx) {
		t.Fatal("vor 5 Minuten geöffnet")
	}
	s.h.ssoWatchOnce(ctx, t0.Add(6*time.Minute))
	if !s.h.ssoOutageOpen(ctx) || len(notes) != 1 {
		t.Fatalf("nach 5 Minuten müsste offen sein (offen=%v, Meldungen=%d)", s.h.ssoOutageOpen(ctx), len(notes))
	}
	if s.h.ssoOnly(ctx) {
		t.Fatal("bei Ausfall darf Nur SSO nicht gelten")
	}
	down = false
	s.h.ssoWatchOnce(ctx, t0.Add(7*time.Minute))
	if s.h.ssoOutageOpen(ctx) || len(notes) != 2 {
		t.Fatalf("beim Zurückkommen sofort schließen (offen=%v, Meldungen=%d)", s.h.ssoOutageOpen(ctx), len(notes))
	}
	// Ein Fehler, der kein Ausfall ist (z. B. 404), zählt nicht.
	s.h.ssoProbeFn = func(context.Context, ssoProvider) error { return &ssoFetchError{Msg: "discovery liefert http 404"} }
	s.h.ssoWatchOnce(ctx, t0.Add(20*time.Minute))
	s.h.ssoWatchOnce(ctx, t0.Add(40*time.Minute))
	if s.h.ssoOutageOpen(ctx) {
		t.Fatal("ein 404 ist kein Ausfall")
	}
}

func TestSSONextcloudOneTime(t *testing.T) {
	s := newSSOEnv(t)
	t.Setenv("PDH_NEXTCLOUD_SSO_SECRET", "nc-test-geheim")
	uid := s.person("ssoNc", "viewer", "nc"+s.sfx+"@firma.test")
	ncUser := "nc-" + s.sfx
	s.exec(`UPDATE users SET nextcloud_user_id = $2 WHERE id = $1::uuid`, uid, ncUser)
	seq := int64(0)
	call := func(user string) *httptest.ResponseRecorder {
		seq++
		ts := strconv.FormatInt(time.Now().Unix()+seq, 10)
		q := url.Values{"user": {user}, "ts": {ts}, "sig": {signNextcloudSSO("nc-test-geheim", user, ts)}}
		r := httptest.NewRequest(http.MethodGet, "http://localhost/sso/nextcloud?"+q.Encode(), nil)
		r.RemoteAddr = "127.0.0.1:5555"
		w := httptest.NewRecorder()
		s.h.NextcloudSSO(w, r)
		return w
	}
	first := call(ncUser)
	if !hasSession(first) {
		t.Fatalf("erster Aufruf ohne Sitzung: %d", first.Code)
	}
	// Derselbe Link (gleiche Sekunde, gleiche Signatur) gilt nur einmal.
	seq++
	ts := strconv.FormatInt(time.Now().Unix()+seq, 10)
	q := url.Values{"user": {ncUser}, "ts": {ts}, "sig": {signNextcloudSSO("nc-test-geheim", ncUser, ts)}}
	one := func() *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, "http://localhost/sso/nextcloud?"+q.Encode(), nil)
		r.RemoteAddr = "127.0.0.1:5555"
		w := httptest.NewRecorder()
		s.h.NextcloudSSO(w, r)
		return w
	}
	if !hasSession(one()) {
		t.Fatal("neuer Link gilt nicht")
	}
	if hasSession(one()) {
		t.Fatal("derselbe Link gilt ein zweites Mal")
	}
	// Der Benutzername des PDH reicht nicht mehr als Zuordnung.
	if hasSession(call("ssoNc" + s.sfx)) {
		t.Fatal("Zuordnung über den Benutzernamen")
	}
	// Bei Nur SSO ohne Erlaubnis gesperrt, mit Erlaubnis offen.
	s.setting(ssoSettingOnly, "1")
	if hasSession(call(ncUser)) {
		t.Fatal("Nextcloud-Start bei Nur SSO ohne Erlaubnis")
	}
	s.setting(ssoSettingNCOK, "1")
	s.exec(`DELETE FROM auth_throttle`) // die Fehlversuche oben haben den Absender gebremst
	if !hasSession(call(ncUser)) {
		t.Fatal("Nextcloud-Start mit Erlaubnis gesperrt")
	}
}
