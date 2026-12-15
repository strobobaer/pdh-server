//go:build integration

package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
)

// Rechte-Matrix der Seite Tailnet mit echter Rechteverwaltung: ohne Recht und nur mit hmi.manage 403;
// nur Netzwerk: Zustand und Namen zum Lesen, keine Terminals; nur „Benutzer verwalten“: nur die Namen
// (änderbar); alles: alles.
func TestTailnetRightsMatrix(t *testing.T) {
	e := newATEnv(t)
	mk := func(name string, perms ...string) string {
		uid := e.user(name, "viewer", false)
		for _, p := range perms {
			e.grant(uid, p, "", true)
		}
		return uid
	}
	none := mk("tn0")
	hmi := mk("tn1", "hmi.manage")
	net := mk("tn2", "system.network")
	names := mk("tn3", "system.manage_users")
	all := mk("tn4", "system.network", "system.manage_users", "hmi.manage")
	e.warm()
	h := &Handler{db: e.pool, rbac: e.rb, jwtSecret: "test-geheim"}
	cases := []struct {
		name, uid                 string
		view, net, names, terms bool
	}{
		{"ohne Recht", none, false, false, false, false},
		{"nur hmi.manage", hmi, false, false, false, false},
		{"nur Netzwerk", net, true, true, false, false},
		{"nur Benutzer verwalten", names, true, false, true, false},
		{"alles", all, true, true, true, true},
	}
	for _, c := range cases {
		req := withUser(httptest.NewRequest("GET", tailnetPath, nil), &users.User{ID: c.uid, Role: users.Role("viewer")})
		n, nm, tm := h.tailnetRights(req)
		if n != c.net || nm != c.names || tm != c.terms || h.mayViewTailnet(req) != c.view {
			t.Errorf("%s: net=%v names=%v terms=%v view=%v", c.name, n, nm, tm, h.mayViewTailnet(req))
		}
		if !c.view { // Router: 403 vor jeder Ausgabe
			r := chi.NewRouter()
			r.Get(tailnetPath, h.TailnetPage)
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			if rec.Code != http.StatusForbidden {
				t.Errorf("%s: Seite liefert %d statt 403", c.name, rec.Code)
			}
		}
	}
}

// Die alten Routen führen mit back=tailnet auf die Seite Tailnet zurück; fremde Ziele zählen nie.
func TestTailnetOldRoutesBack(t *testing.T) {
	e := newATEnv(t)
	allUser := e.user("tb", "viewer", false)
	e.grant(allUser, "system.manage_users", "", true)
	e.warm()
	h := &Handler{db: e.pool, rbac: e.rb, users: users.NewService(users.NewRepository(e.pool), "test-secret", 1), jwtSecret: "test-geheim"}
	self := h.dataNetServerName()
	h.mirrorPeerFetch = func(context.Context) (haStatus, error) { return haStatus{}, nil }
	key := keyTerminalTailnetPrefix + self
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM app_settings WHERE key = $1`, key) })
	_, _ = e.pool.Exec(e.ctx, `DELETE FROM app_settings WHERE key = $1`, key)
	post := func(uid string, form url.Values) *httptest.ResponseRecorder {
		req := withUser(httptest.NewRequest("POST", "/core/settings/terminal/tailnet", strings.NewReader(form.Encode())), &users.User{ID: uid, Role: users.Role("viewer")})
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		h.TerminalTailnetWeb(rec, req)
		return rec
	}
	loc := func(rec *httptest.ResponseRecorder) string { l, _ := url.QueryUnescape(rec.Header().Get("Location")); return l }

	if l := loc(post(allUser, url.Values{"back": {"tailnet"}, "tailnet." + self: {"https://pdh.t-1.ts.net"}})); l != "/admin/network/tailnet?n=names" {
		t.Errorf("gültig: %s", l)
	}
	if l := loc(post(allUser, url.Values{"back": {"tailnet"}, "tailnet." + self: {"http://x.ts.net"}})); !strings.HasPrefix(l, "/admin/network/tailnet?") || !strings.Contains(l, "m=invalid") || strings.Contains(l, "x.ts.net") || strings.Contains(l, "t.") {
		t.Errorf("ungültig (nie der Rohwert in der Adresse): %s", l)
	}
	if l := loc(post(allUser, url.Values{"back": {"tailnet"}, "tailnet.nirgendwo": {"https://x.t-1.ts.net"}})); !strings.Contains(l, "m=") || !strings.HasPrefix(l, "/admin/network/tailnet") {
		t.Errorf("unbekannter Server: %s", l)
	}
	if l := loc(post(allUser, url.Values{"back": {"https://evil.example/"}, "tailnet." + self: {"https://pdh.t-1.ts.net"}})); !strings.HasPrefix(l, "/core/settings") {
		t.Errorf("fremdes back: %s", l)
	}
	// Widerspruch: Spiegel ohne Verbund
	hm := &Handler{db: e.pool, rbac: e.rb, users: h.users, jwtSecret: h.jwtSecret}
	hm.SetMirror(MirrorInfo{On: true})
	hm.mirrorPeerFetch = func(context.Context) (haStatus, error) { return haStatus{}, nil }
	req := withUser(httptest.NewRequest("POST", "/x", strings.NewReader("back=tailnet&tailnet."+self+"=https%3A%2F%2Fa.t-1.ts.net")), &users.User{ID: allUser, Role: users.Role("viewer")})
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	hm.TerminalTailnetWeb(rec, req)
	if l := loc(rec); !strings.HasPrefix(l, "/admin/network/tailnet?") || !strings.Contains(l, "m=contra") {
		t.Errorf("Widerspruch: %s", l)
	}
	// ohne Recht
	noRight := e.user("tb2", "viewer", false)
	e.warm()
	if rec := post(noRight, url.Values{"back": {"tailnet"}}); rec.Code != http.StatusForbidden {
		t.Errorf("ohne Recht: %d", rec.Code)
	}
}

// Kartenschalter von der Seite Tailnet: Einschalten ohne Terminal im Tailnet meldet „card-none“ dorthin,
// Ausschalten meldet „card-off“; ohne Recht 403.
func TestTailnetCardSwitchBack(t *testing.T) {
	e := newATEnv(t)
	h := &Handler{db: e.pool, rbac: e.rb, jwtSecret: "test-geheim"}
	h.hasPermHook = func(_ *http.Request, p string) bool { return p != "" }
	e.setting(keyAuthCardsTailnetOnly, "0")
	h.forgetAuthNets()
	t.Cleanup(h.forgetAuthNets)
	w := netAuthDo(h.NetworkCardModeWeb, "", users.RoleAdmin, url.Values{"on": {"1"}, "back": {"tailnet"}})
	l := w.Header().Get("Location")
	if !strings.HasPrefix(l, "/admin/network/tailnet?") || !(strings.Contains(l, "e=card-") || strings.Contains(l, "n=card-on")) {
		t.Errorf("on=1: %s", l)
	}
	e.setting(keyAuthCardsTailnetOnly, "0")
	h.forgetAuthNets()
	w = netAuthDo(h.NetworkCardModeWeb, "", users.RoleAdmin, url.Values{"on": {"0"}, "back": {"tailnet"}})
	if l := w.Header().Get("Location"); l != "/admin/network/tailnet?n=card-off" {
		t.Errorf("on=0: %s", l)
	}
	h.hasPermHook = func(*http.Request, string) bool { return false }
	if w := netAuthDo(h.NetworkCardModeWeb, "", users.RoleAdmin, url.Values{"on": {"0"}, "back": {"tailnet"}}); w.Code != http.StatusForbidden {
		t.Errorf("ohne Recht: %d", w.Code)
	}
}

// Am Spiegel sperrt die Middleware direkte POSTs auf beide alten Routen (Namen und Kartenschalter).
// Echter Aufbau wie cmd/server/main.go: r.Use(webHandler.MirrorMiddleware) (Zeile 464) vor
// r.Mount("/", webHandler.Routes()) (Zeile 576).
func TestTailnetOldRoutesMirrorBlocked(t *testing.T) {
	e := newATEnv(t)
	allUser := e.user("tm", "viewer", false)
	e.grant(allUser, "system.manage_users", "", true)
	e.warm()
	hm := &Handler{db: e.pool, rbac: e.rb, users: users.NewService(users.NewRepository(e.pool), "test-secret", 1), jwtSecret: "test-geheim"}
	hm.hasPermHook = func(*http.Request, string) bool { return true }
	hm.SetMirror(MirrorInfo{On: true})
	root := chi.NewRouter()
	root.Use(hm.MirrorMiddleware)
	root.Mount("/", hm.Routes())
	for _, p := range []string{"/core/settings/terminal/tailnet", "/admin/network/card-mode"} {
		req := withUser(httptest.NewRequest("POST", p, strings.NewReader("back=tailnet&on=0")), &users.User{ID: allUser, Role: users.RoleAdmin})
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		root.ServeHTTP(rec, req)
		if rec.Code != http.StatusConflict {
			t.Errorf("Spiegel %s: %d statt der Sperrantwort 409", p, rec.Code)
		}
	}
	// Gegenprobe: ohne Spiegel erreicht der echte Router die Route (nicht 409)
	hn := &Handler{db: e.pool, rbac: e.rb, users: hm.users, jwtSecret: "test-geheim"}
	hn.hasPermHook = hm.hasPermHook
	rn := chi.NewRouter()
	rn.Use(hn.MirrorMiddleware)
	rn.Mount("/", hn.Routes())
	req := withUser(httptest.NewRequest("POST", "/admin/network/card-mode", strings.NewReader("on=x")), &users.User{ID: allUser, Role: users.RoleAdmin})
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	rn.ServeHTTP(rec, req)
	// ohne Spiegel erreicht der echte Router die Anmeldeprüfung: ohne Anmeldung genau 302 auf den Leitstand
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/global/" {
		t.Errorf("ohne Spiegel: %d %q statt 302 /global/", rec.Code, rec.Header().Get("Location"))
	}
}

// Kartenschalter: ungültiger on-Wert oder unlesbares Formular schreibt nichts (400).
func TestCardModeInvalidInput(t *testing.T) {
	e := newATEnv(t)
	h := &Handler{db: e.pool, rbac: e.rb, jwtSecret: "test-geheim"}
	h.hasPermHook = func(_ *http.Request, p string) bool { return p != "" }
	e.setting(keyAuthCardsTailnetOnly, "1")
	h.forgetAuthNets()
	t.Cleanup(h.forgetAuthNets)
	for _, on := range []string{"", "2", "x", "true"} {
		w := netAuthDo(h.NetworkCardModeWeb, "", users.RoleAdmin, url.Values{"on": {on}, "back": {"tailnet"}})
		if w.Code != http.StatusBadRequest {
			t.Errorf("on=%q: %d statt 400", on, w.Code)
		}
	}
	var v string
	e.must(e.pool.QueryRow(e.ctx, `SELECT value FROM app_settings WHERE key = $1`, keyAuthCardsTailnetOnly).Scan(&v))
	if v != "1" {
		t.Errorf("Schalter verändert: %q", v)
	}
	// kaputt kodiertes Formular
	req := httptest.NewRequest(http.MethodPost, "/x", strings.NewReader("on=%zz"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	h.NetworkCardModeWeb(rec, withUser(req, &users.User{ID: pdhSystemUserID, Role: users.RoleAdmin}))
	if rec.Code != http.StatusBadRequest {
		t.Errorf("unlesbares Formular: %d", rec.Code)
	}
}