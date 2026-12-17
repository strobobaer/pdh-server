//go:build integration

// Migration 393: Recht „Terminal zum Linux-Host öffnen“ nur für die Rolle Administrator (überall), nicht über den
// Bereichsadministrator „Dienste“; Protokolltabelle mit UUIDv7 und Abschluss hängengebliebener Zeilen.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run TestHostTermMigration ./internal/web/
package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// W1: Jedes Öffnen verlangt das Kennwort (gegen die Datenbank geprüft, mit Bremse); bei „Nur SSO“ zählt das Kennwort
// nur für Ausnahmen, sonst eine SSO-Neuanmeldung mit prompt=login und max_age=0 über die schon vorhandene Bindung –
// genau einmal und nur für die Sitzung, die sie begonnen hat.
func TestHostTermReauthPasswordAndSSO(t *testing.T) {
	s := newSSOEnv(t)
	uid, _ := s.pwUser("htRe", "admin")
	s.must(s.rb.RefreshCache(s.ctx))
	u := s.loadUser(uid)
	sess := s.sessCookie(uid, "pwd", 5*time.Second) // eben angemeldet – genügt trotzdem nicht
	open := func(pw string, c *http.Cookie) *httptest.ResponseRecorder {
		f := url.Values{}
		if pw != "" {
			f.Set("reauth_password", pw)
		}
		r := s.secReq("/services/terminal/open", u, f, c)
		r.Header.Set("X-PDH-Hostterm", "1")
		r.Header.Set("Origin", "http://localhost")
		w := httptest.NewRecorder()
		s.h.HostTerminalOpen(w, r)
		return w
	}
	htResetState()
	if w := open("", sess); !strings.Contains(w.Body.String(), "need_password") {
		t.Fatalf("frische Sitzung ohne Kennwort: %d %s", w.Code, w.Body.String())
	}
	s.exec(`DELETE FROM auth_throttle`)
	if w := open("falsch", sess); !strings.Contains(w.Body.String(), "wrong_password") {
		t.Fatalf("falsches Kennwort: %d %s", w.Code, w.Body.String())
	}
	s.exec(`DELETE FROM auth_throttle`)
	if w := open("Geheim-12345", sess); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "ticket") {
		t.Fatalf("richtiges Kennwort: %d %s", w.Code, w.Body.String())
	}

	// „Nur SSO“: das Kennwort dieser Person (keine Ausnahme) zählt nicht mehr
	s.setting(ssoSettingOnly, "1")
	s.exec(`DELETE FROM auth_throttle`)
	if w := open("Geheim-12345", sess); w.Code == http.StatusOK {
		t.Fatalf("Kennwort bei „Nur SSO“ angenommen: %s", w.Body.String())
	}
	s.bind(uid, "u-htre-", "self")
	if opts := s.h.hostTermSSOOptions(s.ctx, uid); len(opts) != 1 || opts[0].ID != s.pid {
		t.Fatalf("SSO-Knöpfe: %+v", opts)
	}
	// Neuanmeldung beginnen
	start := func(c *http.Cookie) (*url.URL, []*http.Cookie) {
		r := httptest.NewRequest(http.MethodGet, "http://localhost/services/terminal/sso?p="+s.pid, nil)
		r.RemoteAddr = "127.0.0.1:5555"
		r.AddCookie(c)
		w := httptest.NewRecorder()
		s.h.HostTerminalSSO(w, withUserCtx(r, u))
		loc, err := url.Parse(w.Header().Get("Location"))
		if w.Code != http.StatusFound || err != nil || !strings.HasPrefix(loc.String(), s.idp.srv.URL) {
			t.Fatalf("Neuanmeldung startet nicht: %d %s", w.Code, w.Header().Get("Location"))
		}
		var ck []*http.Cookie
		for _, x := range w.Result().Cookies() {
			if strings.Contains(x.Name, "pdh_sso") {
				ck = append(ck, x)
			}
		}
		return loc, ck
	}
	finish := func(loc *url.URL, ck []*http.Cookie, c *http.Cookie, claims jwt.MapClaims) string {
		s.idp.nonce, s.idp.claims = loc.Query().Get("nonce"), claims
		w := s.get("/login/sso/callback/"+s.pid+"?code=abc&state="+url.QueryEscape(loc.Query().Get("state")), append(ck, c)...)
		if hasSession(w) {
			t.Fatal("die Neuanmeldung darf keine neue Sitzung ausstellen")
		}
		return w.Header().Get("Location")
	}
	loc, ck := start(sess)
	if q := loc.Query(); q.Get("prompt") != "login" || q.Get("max_age") != "0" {
		t.Fatalf("Neuanmeldung ohne prompt=login/max_age=0: %s", loc)
	}
	// fremdes Konto beim Anbieter: keine Bestätigung
	if got := finish(loc, ck, sess, jwt.MapClaims{"sub": "u-fremd-" + s.sfx, "auth_time": time.Now().Unix()}); !strings.Contains(got, "/services/terminal?sso=") || strings.Contains(got, "sso=ok") {
		t.Fatalf("fremdes Konto: %s", got)
	}
	// ohne auth_time: keine Bestätigung
	loc, ck = start(sess)
	if got := finish(loc, ck, sess, jwt.MapClaims{"sub": "u-htre-" + s.sfx}); strings.Contains(got, "sso=ok") {
		t.Fatalf("ohne auth_time bestätigt: %s", got)
	}
	// alte Anmeldung beim Anbieter: keine Bestätigung
	loc, ck = start(sess)
	if got := finish(loc, ck, sess, jwt.MapClaims{"sub": "u-htre-" + s.sfx, "auth_time": time.Now().Add(-time.Hour).Unix()}); strings.Contains(got, "sso=ok") {
		t.Fatalf("alte Anmeldung bestätigt: %s", got)
	}
	// Rückkehr in einer anderen Sitzung: abgewiesen
	loc, ck = start(sess)
	other := s.sessCookie(uid, "pwd", 2*time.Minute)
	if got := finish(loc, ck, other, jwt.MapClaims{"sub": "u-htre-" + s.sfx, "auth_time": time.Now().Unix()}); strings.Contains(got, "sso=ok") {
		t.Fatalf("andere Sitzung bestätigt: %s", got)
	}
	if w := open("", sess); w.Code == http.StatusOK {
		t.Fatal("ohne gelungene Neuanmeldung ein Ticket")
	}
	// richtig: genau ein Ticket
	loc, ck = start(sess)
	if got := finish(loc, ck, sess, jwt.MapClaims{"sub": "u-htre-" + s.sfx, "auth_time": time.Now().Unix()}); got != "/services/terminal?sso=ok" {
		t.Fatalf("Neuanmeldung: %s", got)
	}
	if w := open("", sess); w.Code != http.StatusOK {
		t.Fatalf("nach der Neuanmeldung kein Ticket: %d %s", w.Code, w.Body.String())
	}
	if w := open("", sess); w.Code == http.StatusOK {
		t.Fatal("Neuanmeldung galt zweimal")
	}
	if n := s.count(`SELECT count(*) FROM sso_identities WHERE user_id = $1::uuid`, uid); n != 1 {
		t.Fatalf("die Neuanmeldung hat Bindungen verändert: %d", n)
	}
}

func TestHostTermMigrationRightOnlyAdmin(t *testing.T) {
	e := newATEnv(t)
	rows, err := e.pool.Query(e.ctx, `SELECT r.key, rp.department_id IS NULL FROM role_permissions rp
		JOIN roles r ON r.id = rp.role_id JOIN permissions p ON p.id = rp.permission_id WHERE p.key = 'services.terminal'`)
	e.must(err)
	var roles []string
	for rows.Next() {
		var k string
		var everywhere bool
		e.must(rows.Scan(&k, &everywhere))
		if !everywhere {
			t.Errorf("Rolle %s hat das Recht nur in einer Abteilung", k)
		}
		roles = append(roles, k)
	}
	rows.Close()
	if len(roles) != 1 || roles[0] != "admin" {
		t.Fatalf("Rollen mit services.terminal: %v, erwartet nur admin", roles)
	}

	admin := e.user("ht-admin", "admin", false)
	e.warm()
	if !e.rb.HasPermissionForUser(admin, "admin", permHostTerminal) {
		t.Error("Administrator hat das Recht nicht")
	}
	// Bereichsadministrator „Dienste“ als Einzelrecht: schließt das Terminal NICHT ein
	worker := e.user("ht-dienste", "worker", false)
	sa := e.id(`SELECT id::text FROM permissions WHERE key = 'services.admin'`)
	e.exec(`INSERT INTO user_permissions (user_id, permission_id, granted, department_id) VALUES ($1::uuid, $2::uuid, TRUE, NULL)`, worker, sa)
	e.t.Cleanup(func() { _, _ = e.pool.Exec(e.ctx, `DELETE FROM user_permissions WHERE user_id = $1::uuid`, worker) })
	e.must(e.rb.RefreshCache(e.ctx))
	if !e.rb.HasPermissionForUser(worker, "worker", "services.view") {
		t.Fatal("Vorbedingung: services.admin schließt services.view ein")
	}
	if e.rb.HasPermissionForUser(worker, "worker", permHostTerminal) {
		t.Error("services.admin darf das Terminal nicht einschließen")
	}
}

func TestHostTermMigrationSessionsTable(t *testing.T) {
	e := newATEnv(t)
	u := e.user("ht-prot", "admin", false)
	server := "ht-test-" + e.sfx
	e.t.Cleanup(func() { _, _ = e.pool.Exec(e.ctx, `DELETE FROM host_terminal_sessions WHERE server = $1`, server) })
	old := e.id(`INSERT INTO host_terminal_sessions (user_id, user_name, server, shell_user, started_at, remote_addr)
		VALUES ($1::uuid, 'ht-prot', $2, 'pdh', now() - interval '2 hours', '192.0.2.9') RETURNING id::text`, u, server)
	running := e.id(`INSERT INTO host_terminal_sessions (user_id, user_name, server, shell_user, started_at, remote_addr)
		VALUES ($1::uuid, 'ht-prot', $2, 'pdh', now() - interval '2 hours', '192.0.2.9') RETURNING id::text`, u, server)
	if v := e.id(`SELECT substr($1::text, 15, 1)`, old); v != "7" {
		t.Errorf("Kennung %s ist keine UUIDv7", old)
	}
	h := &Handler{db: e.pool}
	hostTermMarkActive(running, true)
	defer hostTermMarkActive(running, false)
	h.hostTermCloseStale(e.ctx, server)
	reason := func(id string) string {
		return e.id(`SELECT COALESCE(end_reason, '') FROM host_terminal_sessions WHERE id = $1::uuid`, id)
	}
	if r := reason(old); r != "restart" {
		t.Errorf("hängengebliebene Zeile: Grund %q, erwartet restart", r)
	}
	if r := reason(running); r != "" {
		t.Errorf("laufende Sitzung wurde geschlossen: %q", r)
	}
	found := false
	for _, row := range h.hostTermRecent(e.ctx) {
		if row.Server == server {
			found = true
			if row.Who == "" || row.Addr != "192.0.2.9" {
				t.Errorf("Zeile unvollständig: %+v", row)
			}
		}
	}
	if !found {
		t.Error("Letzte Sitzungen zeigen die Testzeilen nicht")
	}
	// Löschen der Person lässt das Protokoll stehen (Name bleibt)
	e.exec(`DELETE FROM host_terminal_sessions WHERE id = $1::uuid`, running)
	e.exec(`UPDATE host_terminal_sessions SET user_id = NULL WHERE id = $1::uuid`, old)
	if n := e.id(`SELECT user_name FROM host_terminal_sessions WHERE id = $1::uuid`, old); n != "ht-prot" {
		t.Errorf("Name nach Lösen der Person: %q", n)
	}
}
