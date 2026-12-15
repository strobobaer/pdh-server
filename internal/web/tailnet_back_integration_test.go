//go:build integration

package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"pdh/internal/core/users"
)

// Der Kartenschalter von der Seite Tailnet führt dorthin zurück; ohne „back“ bleibt es bei Netzwerk.
func TestCardModeBackToTailnet(t *testing.T) {
	e := newATEnv(t)
	h := &Handler{db: e.pool, rbac: e.rb, jwtSecret: "test-geheim"}
	h.hasPermHook = func(_ *http.Request, p string) bool { return p != "" }
	e.setting(keyAuthCardsTailnetOnly, "0")
	h.forgetAuthNets()
	t.Cleanup(h.forgetAuthNets)
	// kein aktives Terminal im Tailnet in diesem Zustand erzwingen: „aus“ geht immer
	w := netAuthDo(h.NetworkCardModeWeb, "", users.RoleAdmin, url.Values{"on": {"0"}, "back": {"tailnet"}})
	if loc := w.Header().Get("Location"); w.Code != http.StatusSeeOther || !strings.HasPrefix(loc, "/admin/network/tailnet?n=card-off") {
		t.Fatalf("mit back=tailnet: %d %s", w.Code, loc)
	}
	w = netAuthDo(h.NetworkCardModeWeb, "", users.RoleAdmin, url.Values{"on": {"0"}, "back": {"https://evil.example/"}})
	if loc := w.Header().Get("Location"); !strings.HasPrefix(loc, "/admin/network?n=card-off") {
		t.Fatalf("fremdes back muss ignoriert werden: %s", loc)
	}
	w = netAuthDo(h.NetworkCardModeWeb, "", users.RoleAdmin, url.Values{"on": {"0"}})
	if loc := w.Header().Get("Location"); !strings.HasPrefix(loc, "/admin/network?n=card-off") {
		t.Fatalf("ohne back: %s", loc)
	}
}
