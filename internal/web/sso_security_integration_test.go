//go:build integration

package web

// Sicherheitsprüfung des SSO-Pakets (Punkte 1–5): Bestätigung beim Verbinden und Lösen, Hinweis an die Person,
// Prüfung und Verfall der Vormerkungen, Rang bei Ausnahmen und fremden Bindungen, Secret erneuern und neuer Aussteller.

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/golang-jwt/jwt/v5"

	"pdh/internal/core/users"
)

// secReq: POST mit Formular, angemeldeter Person im Kontext und optionalen Cookies.
func (s *ssoEnv) secReq(path string, u *users.User, f url.Values, cookies ...*http.Cookie) *http.Request {
	r := httptest.NewRequest(http.MethodPost, "http://localhost"+path, strings.NewReader(f.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.RemoteAddr = "127.0.0.1:5555"
	for _, c := range cookies {
		r.AddCookie(c)
	}
	return withUserCtx(r, u)
}

func (s *ssoEnv) loadUser(uid string) *users.User {
	s.t.Helper()
	u, err := s.h.users.GetByID(s.ctx, uid)
	s.must(err)
	return u
}

// sessCookie: Sitzungs-Token der Person mit Anmeldeart amr, vor age ausgestellt.
func (s *ssoEnv) sessCookie(uid, amr string, age time.Duration) *http.Cookie {
	s.t.Helper()
	now := time.Now()
	tok, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"sub": uid, "iat": now.Add(-age).Unix(),
		"exp": now.Add(time.Hour).Unix(), "jti": "t-" + uid, "amr": amr}).SignedString([]byte("test-geheim"))
	s.must(err)
	return &http.Cookie{Name: "pdh_token", Value: tok}
}

func (s *ssoEnv) bind(uid, subject, via string) {
	s.t.Helper()
	s.exec(`INSERT INTO sso_identities (provider_id, issuer, subject, user_id, bound_via) SELECT id, issuer, $2, $1::uuid, $4 FROM sso_providers WHERE id = $3::uuid`,
		uid, subject+s.sfx, s.pid, via)
}

func (s *ssoEnv) count(q string, args ...any) int {
	s.t.Helper()
	var n int
	s.must(s.pool.QueryRow(s.ctx, q, args...).Scan(&n))
	return n
}

// noticeRec fängt die Hinweise an Personen ab.
type noticeRec struct {
	mu  sync.Mutex
	got map[string][]string
}

func (s *ssoEnv) catchNotices() *noticeRec {
	n := &noticeRec{got: map[string][]string{}}
	s.h.ssoPersonNoticeFn = func(uid, body string) {
		n.mu.Lock()
		defer n.mu.Unlock()
		n.got[uid] = append(n.got[uid], body)
	}
	return n
}

func (n *noticeRec) for_(uid string) []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.got[uid]
}

// Punkt 1: Verbinden und Lösen unter „Mein Konto“ nur mit Bestätigung; Hinweis an die Person.
func TestSSOSecurityReauthLinkUnlink(t *testing.T) {
	s := newSSOEnv(t)
	notes := s.catchNotices()
	uid, _ := s.pwUser("secRe", "viewer")
	u := s.loadUser(uid)
	link := func(f url.Values, c ...*http.Cookie) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		s.h.SSOAccountLink(w, s.secReq("/account/sso/link", u, f, c...))
		return w
	}
	base := url.Values{"provider": {s.pid}}
	for name, c := range map[string][]*http.Cookie{
		"ohne Sitzung":     nil,
		"Kartensitzung":    {s.sessCookie(uid, "card", time.Minute)},
		"gemerktes Gerät":  {s.sessCookie(uid, "remember", time.Minute)},
		"alte Sitzung":     {s.sessCookie(uid, "pwd", 30*time.Minute)},
		"über Systemkonto": {s.sessCookie(uid, "pwd", time.Minute), {Name: "pdh_return_token", Value: "x"}},
	} {
		if w := link(base, c...); !strings.Contains(w.Header().Get("Location"), "sso=bestaetigen") {
			t.Errorf("%s: Verbinden ohne Bestätigung: %d %s", name, w.Code, w.Header().Get("Location"))
		}
	}
	s.exec(`DELETE FROM auth_throttle`)
	bad := url.Values{"provider": {s.pid}, "reauth_password": {"falsch"}}
	if w := link(bad); !strings.Contains(w.Header().Get("Location"), "sso=bestaetigen") {
		t.Fatalf("falsches Kennwort: %s", w.Header().Get("Location"))
	}
	s.exec(`DELETE FROM auth_throttle`)
	good := url.Values{"provider": {s.pid}, "reauth_password": {"Geheim-12345"}}
	// Kartensitzung plus richtiges Kennwort: weiter zum Anbieter (Verbinden läuft immer in einer Sitzung).
	if w := link(good, s.sessCookie(uid, "card", time.Minute)); !strings.HasPrefix(w.Header().Get("Location"), s.idp.srv.URL) {
		t.Fatalf("mit Kennwort nicht zum Anbieter: %d %s", w.Code, w.Header().Get("Location"))
	}
	if w := link(base, s.sessCookie(uid, "pwd", time.Minute)); !strings.HasPrefix(w.Header().Get("Location"), s.idp.srv.URL) {
		t.Fatalf("frische Sitzung nicht zum Anbieter: %d %s", w.Code, w.Header().Get("Location"))
	}

	// Lösen: ohne Bestätigung bleibt die Bindung, mit Kennwort fällt sie weg und die Person wird benachrichtigt.
	s.bind(uid, "u-secre-", "self")
	unlink := func(f url.Values, c ...*http.Cookie) string {
		w := httptest.NewRecorder()
		s.h.SSOAccountUnlink(w, s.secReq("/account/sso/unlink", u, f, c...))
		return w.Header().Get("Location")
	}
	if loc := unlink(base, s.sessCookie(uid, "card", time.Minute)); !strings.Contains(loc, "sso=bestaetigen") {
		t.Fatalf("Lösen aus Kartensitzung: %s", loc)
	}
	if n := s.count(`SELECT count(*) FROM sso_identities WHERE user_id = $1::uuid`, uid); n != 1 {
		t.Fatalf("Bindung ohne Bestätigung gelöst: %d", n)
	}
	s.exec(`DELETE FROM auth_throttle`)
	if loc := unlink(good); !strings.Contains(loc, "sso=entbunden") {
		t.Fatalf("Lösen mit Kennwort: %s", loc)
	}
	if got := notes.for_(uid); len(got) != 1 || !strings.Contains(got[0], "gelöst") {
		t.Fatalf("Hinweis an die Person fehlt: %v", got)
	}
}

// Punkt 2: Vormerkungen – Ersteller wird beim Verbrauch geprüft, Verfall nach 30 Tagen, Hinweis bei der Bindung.
func TestSSOSecurityExpectedConsume(t *testing.T) {
	s := newSSOEnv(t)
	notes := s.catchNotices()
	expect := func(uid, mail, by string) {
		s.exec(`INSERT INTO sso_expected (provider_id, user_id, kind, value, created_by) VALUES ($1::uuid, $2::uuid, 'email', $3, $4::uuid)`, s.pid, uid, mail, by)
	}
	nokonto := func(w *httptest.ResponseRecorder) bool {
		return !hasSession(w) && strings.Contains(w.Header().Get("Location"), "sso=nokonto")
	}

	t.Run("Ersteller ohne Recht", func(t *testing.T) {
		mail := "sec1" + s.sfx + "@firma.test"
		uid := s.person("secE1", "viewer", mail)
		by := s.user("secBy1", "viewer", false)
		expect(uid, mail, by)
		if w := s.login(jwt.MapClaims{"sub": "u-sec1-" + s.sfx, "email": mail, "email_verified": true}); !nokonto(w) {
			t.Fatalf("Vormerkung eines Erstellers ohne system.sso hat verbunden: %s", w.Header().Get("Location"))
		}
		if n := s.count(`SELECT count(*) FROM sso_expected WHERE user_id = $1::uuid`, uid); n != 0 {
			t.Fatal("ungültige Vormerkung nicht gelöscht")
		}
	})

	t.Run("Ersteller mit niedrigerem Rang", func(t *testing.T) {
		mail := "sec2" + s.sfx + "@firma.test"
		uid := s.person("secE2", "admin", mail)
		by := s.user("secBy2", "manager", false)
		s.grant(by, permSSO, "", true)
		s.must(s.rb.RefreshCache(s.ctx))
		expect(uid, mail, by)
		if w := s.login(jwt.MapClaims{"sub": "u-sec2-" + s.sfx, "email": mail, "email_verified": true}); !nokonto(w) {
			t.Fatalf("Vormerkung eines rangniedrigeren Erstellers hat verbunden: %s", w.Header().Get("Location"))
		}
	})

	t.Run("abgelaufen", func(t *testing.T) {
		mail := "sec3" + s.sfx + "@firma.test"
		uid := s.person("secE3", "viewer", mail)
		expect(uid, mail, s.reg)
		s.exec(`UPDATE sso_expected SET created_at = now() - interval '31 days' WHERE user_id = $1::uuid`, uid)
		if w := s.login(jwt.MapClaims{"sub": "u-sec3-" + s.sfx, "email": mail, "email_verified": true}); !nokonto(w) {
			t.Fatalf("abgelaufene Vormerkung hat verbunden: %s", w.Header().Get("Location"))
		}
	})

	t.Run("gültig, mit Hinweis", func(t *testing.T) {
		mail := "sec4" + s.sfx + "@firma.test"
		uid := s.person("secE4", "viewer", mail)
		expect(uid, mail, s.reg)
		if w := s.login(jwt.MapClaims{"sub": "u-sec4-" + s.sfx, "email": mail, "email_verified": true}); !hasSession(w) {
			t.Fatalf("gültige Vormerkung verbindet nicht: %s", w.Header().Get("Location"))
		}
		if got := notes.for_(uid); len(got) != 1 || !strings.Contains(got[0], "verbunden") {
			t.Fatalf("Hinweis bei der Bindung fehlt: %v", got)
		}
	})
}

// Punkt 2: Rollen- und Rechteänderung löschen Vormerkungen; Beförderung löst Bindungen aus Vormerkungen.
func TestSSOSecurityRoleChangeTriggers(t *testing.T) {
	s := newSSOEnv(t)
	uid := s.person("secTr", "viewer", "sectr"+s.sfx+"@firma.test")
	expect := func() {
		s.exec(`INSERT INTO sso_expected (provider_id, user_id, kind, value, created_by) VALUES ($1::uuid, $2::uuid, 'email', $3, $4::uuid)
			ON CONFLICT DO NOTHING`, s.pid, uid, "sectr"+s.sfx+"@firma.test", s.reg)
	}
	exp := func() int { return s.count(`SELECT count(*) FROM sso_expected WHERE user_id = $1::uuid`, uid) }
	expect()
	s.exec(`UPDATE users SET first_name = 'Neu' WHERE id = $1::uuid`, uid)
	if exp() != 1 {
		t.Fatal("andere Änderung hat die Vormerkung gelöscht")
	}
	s.exec(`UPDATE users SET role = 'technician' WHERE id = $1::uuid`, uid)
	if exp() != 0 {
		t.Fatal("Rollenwechsel löscht die Vormerkung nicht")
	}
	expect()
	s.grant(uid, "tickets.view", "", true)
	if exp() != 0 {
		t.Fatal("Rechteänderung löscht die Vormerkung nicht")
	}
	// Beförderung: über eine Vormerkung entstandene Bindung fällt weg, selbst verbundene bleibt.
	s.bind(uid, "u-sectr-exp-", "expected")
	var lv, lt int
	s.must(s.pool.QueryRow(s.ctx, `SELECT (SELECT level FROM roles WHERE key = 'admin'), (SELECT level FROM roles WHERE key = 'technician')`).Scan(&lv, &lt))
	if lv <= lt {
		t.Skip("Rangstufen der Testrollen unerwartet")
	}
	s.exec(`UPDATE users SET role = 'admin' WHERE id = $1::uuid`, uid)
	if n := s.count(`SELECT count(*) FROM sso_identities WHERE user_id = $1::uuid`, uid); n != 0 {
		t.Fatalf("Bindung aus Vormerkung bleibt nach Beförderung: %d", n)
	}
	s.bind(uid, "u-sectr-self-", "self")
	s.exec(`UPDATE users SET role = 'manager' WHERE id = $1::uuid`, uid) // Herabstufung
	s.exec(`UPDATE users SET role = 'admin' WHERE id = $1::uuid`, uid)   // Beförderung
	if n := s.count(`SELECT count(*) FROM sso_identities WHERE user_id = $1::uuid`, uid); n != 1 {
		t.Fatalf("selbst verbundene Bindung bei Beförderung gelöst: %d", n)
	}
}

// Punkt 4: Rang wie mayManageAccount bei Ausnahmen und fremden Bindungen.
func TestSSOSecurityRank(t *testing.T) {
	s := newSSOEnv(t)
	actorID := s.person("secRkA", "manager", "secrka"+s.sfx+"@firma.test")
	s.grant(actorID, permSSO, "", true)
	s.must(s.rb.RefreshCache(s.ctx))
	actor := s.loadUser(actorID)
	if !s.h.ssoAdminAll(withUserCtx(httptest.NewRequest(http.MethodGet, "/", nil), actor)) {
		t.Skip("Einzelrecht system.sso wirkt nicht")
	}
	high := s.person("secRkH", "admin", "secrkh"+s.sfx+"@firma.test")
	low := s.person("secRkL", "viewer", "secrkl"+s.sfx+"@firma.test")
	exempt := func(id string) string {
		w := httptest.NewRecorder()
		s.h.SSOExemptSave(w, s.secReq("/admin/sso/exempt", actor, url.Values{"user_id": {id}, "on": {"1"}}))
		return w.Header().Get("Location")
	}
	if loc := exempt(high); !strings.Contains(loc, "msg=rank") {
		t.Fatalf("Ausnahme für höheren Rang nicht abgelehnt: %s", loc)
	}
	if n := s.count(`SELECT count(*) FROM users WHERE id = $1::uuid AND sso_password_exempt`, high); n != 0 {
		t.Fatal("Ausnahme für höheren Rang gesetzt")
	}
	if loc := exempt(low); strings.Contains(loc, "msg=rank") {
		t.Fatalf("Ausnahme für niedrigeren Rang abgelehnt: %s", loc)
	}
	s.bind(high, "u-secrkh-", "self")
	r := s.secReq("/users/"+high+"/sso/unlink", actor, url.Values{"provider": {s.pid}})
	rc := chi.NewRouteContext()
	rc.URLParams.Add("id", high)
	r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rc))
	w := httptest.NewRecorder()
	s.h.SSOUserUnlink(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("fremde Bindung höheren Rangs gelöst: %d %s", w.Code, w.Header().Get("Location"))
	}
	if n := s.count(`SELECT count(*) FROM sso_identities WHERE user_id = $1::uuid`, high); n != 1 {
		t.Fatal("Bindung trotz Ablehnung weg")
	}
}

// Punkte 3 und 5: Secret erneuern ohne Abschalten; neuer Aussteller verlangt ein neues Secret.
func TestSSOSecuritySecretAndIssuer(t *testing.T) {
	s := newSSOEnv(t)
	adminID, _ := s.pwUser("secSec", "admin")
	admin := s.loadUser(adminID)
	p0, err := s.h.ssoProviderByID(s.ctx, s.pid)
	s.must(err)
	var oldEnc string
	s.must(s.pool.QueryRow(s.ctx, `SELECT client_secret FROM sso_providers WHERE id = $1::uuid`, s.pid).Scan(&oldEnc))
	save := func(f url.Values) string {
		w := httptest.NewRecorder()
		s.h.SSOProviderSave(w, s.secReq("/admin/sso/provider", admin, f))
		return w.Header().Get("Location")
	}
	f := url.Values{"id": {s.pid}, "label": {p0.Label}, "issuer": {p0.Issuer}, "client_id": {p0.ClientID},
		"client_secret": {"neues-geheim"}, "enabled": {"on"}}
	if loc := save(f); !strings.Contains(loc, "msg=saved") {
		t.Fatalf("Secret erneuern bei eingeschaltetem Anbieter: %s", loc)
	}
	p1, err := s.h.ssoProviderByID(s.ctx, s.pid)
	s.must(err)
	var newEnc string
	s.must(s.pool.QueryRow(s.ctx, `SELECT client_secret FROM sso_providers WHERE id = $1::uuid`, s.pid).Scan(&newEnc))
	if !p1.Enabled || !s.h.ssoChecked(p1) || newEnc == oldEnc {
		t.Fatalf("nach dem Erneuern: an=%v geprüft=%v geändert=%v", p1.Enabled, s.h.ssoChecked(p1), newEnc != oldEnc)
	}
	f2 := url.Values{"id": {s.pid}, "label": {p0.Label}, "issuer": {"http://127.0.0.1:1/anderer"}, "client_id": {p0.ClientID}}
	if loc := save(f2); !strings.Contains(loc, "msg=newsecret") {
		t.Fatalf("neuer Aussteller ohne Secret nicht abgelehnt: %s", loc)
	}
	p2, err := s.h.ssoProviderByID(s.ctx, s.pid)
	s.must(err)
	if p2.Issuer != p0.Issuer {
		t.Fatal("Aussteller trotz Ablehnung geändert")
	}
}

// Punkt 3: Deaktivieren über die Schnittstelle prüft unter der Sperre, dass ein Notzugang bleibt.
func TestSSOSecurityAPIDeactivateKeepsBreakGlass(t *testing.T) {
	s := newSSOEnv(t)
	actorID := s.person("secDeA", "admin", "secdea"+s.sfx+"@firma.test")
	uid, _ := s.pwUser("secDeT", "admin")
	s.exec(`UPDATE users SET sso_password_exempt = true WHERE id = $1::uuid`, uid)
	s.must(s.rb.RefreshCache(s.ctx))
	s.setting(ssoSettingOnly, "1")
	if s.h.ssoHoldersAfter(s.ctx, ssoMod{DropUser: uid}) != 0 {
		t.Skip("weitere Notzugänge in der Prüfdatenbank")
	}
	r := withUserCtx(httptest.NewRequest(http.MethodDelete, "/api/v1/users/"+uid, nil), s.loadUser(actorID))
	_, release, code, _ := s.h.apiUserDeactivate(r, uid)
	if release != nil {
		release()
	}
	if code != http.StatusConflict {
		t.Fatalf("letzter Notzugang über die Schnittstelle deaktivierbar: %d", code)
	}
}
