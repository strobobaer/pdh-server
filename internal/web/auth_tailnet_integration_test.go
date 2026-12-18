//go:build integration

package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"pdh/internal/core/users"
)

// Karten nur über das Tailnet: Herkunft der Terminals merken und der Schalter auf der Seite Netzwerk.
func TestCardModeSwitch(t *testing.T) {
	oldTerm := terminalFailLimit
	terminalFailLimit = newFailLimiter(50, 5*time.Minute)
	t.Cleanup(func() { terminalFailLimit = oldTerm })
	e := newATEnv(t)
	h := &Handler{db: e.pool, rbac: e.rb, users: users.NewService(users.NewRepository(e.pool), "test-secret", 1), jwtSecret: "test-geheim"}
	h.hasPermHook = func(_ *http.Request, p string) bool { return p != "" }
	e.setting(keyAuthCardsTailnetOnly, "0")
	// Netzstand selbst festlegen: 10.10.30.0/24 zählt als innerhalb, egal was im Labor sonst steht
	segName := "ZZ-Werk Tailnet " + e.sfx
	e.exec(`INSERT INTO net_segments (name, subnet, counts_inside) VALUES ($1, '10.10.30.0/24', true)`, segName)
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM net_segments WHERE name = $1`, segName) })
	h.forgetAuthNets()
	t.Cleanup(h.forgetAuthNets)
	if o := classifyOrigin(netip.MustParseAddr("10.10.30.5"), viaDirect, h.authNets(e.ctx)); terminalOriginValue(o) != "innen" {
		t.Fatalf("10.10.30.5 muss als innerhalb gelten: %+v", o)
	}
	viewer := e.user("cmv", "viewer", false)
	admin := e.user("cma", "admin", false)
	term := e.user("cmt", "viewer", true)
	e.warm()

	// Gate: ohne system.server_config abgelehnt, mit kommt man durch
	gateCode := func(uid string) int {
		t.Helper()
		h2 := &Handler{db: e.pool, rbac: e.rb, users: h.users, jwtSecret: "test-geheim"} // mit Benutzerdienst, sonst lehnt das Gate jede Anmeldung ab
		gate := h2.PermissionGateMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusTeapot) }))
		tok, _ := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"sub": uid, "iat": time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix()}).SignedString([]byte(h2.jwtSecret))
		r := httptest.NewRequest("POST", "/admin/network/card-mode", strings.NewReader("on=1"))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.AddCookie(&http.Cookie{Name: "pdh_token", Value: tok})
		w := httptest.NewRecorder()
		gate.ServeHTTP(w, r)
		return w.Code
	}
	if c := gateCode(viewer); c != http.StatusForbidden {
		t.Fatalf("ohne system.server_config: %d, erwartet 403", c)
	}
	if c := gateCode(admin); c != http.StatusTeapot {
		t.Fatalf("mit system.server_config: %d, erwartet Durchlass (418)", c)
	}

	set := func(on string) *httptest.ResponseRecorder {
		return netAuthDo(h.NetworkCardModeWeb, "", users.RoleAdmin, url.Values{"on": {on}})
	}
	tailnetOnly := func() bool {
		h.forgetAuthNets()
		return h.authNets(context.Background()).TailnetOnly
	}
	// Admin, noch kein Terminal aus dem Tailnet: abgelehnt mit Grund, Einstellung bleibt aus
	w := set("1")
	if w.Code != http.StatusSeeOther || !strings.Contains(w.Header().Get("Location"), "e=card-none") {
		t.Fatalf("ohne Tailnet-Terminal: %d %s", w.Code, w.Header().Get("Location"))
	}
	if tailnetOnly() {
		t.Fatal("die Einstellung darf nicht eingeschaltet sein")
	}

	// Statusabfrage eines gekoppelten Terminals
	secret, err := newDeviceSecret()
	e.must(err)
	devID := e.id(`INSERT INTO terminal_devices (user_id, name, secret_sha256) VALUES ($1::uuid, 'ZZ-Pi Tailnet', $2) RETURNING id::text`, term, hashDeviceSecret(secret))
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM terminal_devices WHERE id = $1::uuid`, devID) })
	status := func(addr, route string) {
		t.Helper()
		req := httptest.NewRequest("GET", "/api/terminal/v1/device", nil)
		req.RemoteAddr = addr + ":4000"
		req.Header.Set("Authorization", "Bearer "+secret)
		if route != "" {
			req.Header.Set("X-Terminal-Route", route)
		}
		rec := httptest.NewRecorder()
		h.TerminalDeviceAPI(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("Statusabfrage: %d", rec.Code)
		}
	}
	lastOrigin := func() string {
		t.Helper()
		var o *string
		e.must(e.pool.QueryRow(e.ctx, `SELECT last_origin FROM terminal_devices WHERE id = $1::uuid`, devID).Scan(&o))
		if o == nil {
			return ""
		}
		return *o
	}
	if got := lastOrigin(); got != "" {
		t.Fatalf("vor der ersten Meldung: %q", got)
	}
	status("100.101.1.2", "")
	if got := lastOrigin(); got != "tailnet" {
		t.Fatalf("aus dem Tailnet: %q, erwartet tailnet", got)
	}

	// Admin: einschalten geht, ausschalten geht
	if w := set("1"); w.Code != http.StatusSeeOther || !strings.Contains(w.Header().Get("Location"), "n=card-on") {
		t.Fatalf("einschalten: %d %s", w.Code, w.Header().Get("Location"))
	}
	if !tailnetOnly() {
		t.Fatal("authNets().TailnetOnly muss wahr sein")
	}
	if w := set("0"); w.Code != http.StatusSeeOther || !strings.Contains(w.Header().Get("Location"), "n=card-off") {
		t.Fatalf("ausschalten: %d %s", w.Code, w.Header().Get("Location"))
	}
	if tailnetOnly() {
		t.Fatal("authNets().TailnetOnly muss falsch sein")
	}

	// nur die Adresse zählt: X-Terminal-Route: tailnet von einer Firmenadresse ergibt „innen“
	status("10.10.30.5", "tailnet")
	if got := lastOrigin(); got != "innen" {
		t.Fatalf("Firmenadresse mit Kopfzeile tailnet: %q, erwartet innen", got)
	}
	// das Terminal kommt jetzt nicht mehr über das Tailnet: Einschalten wird wieder abgelehnt
	if w := set("1"); !strings.Contains(w.Header().Get("Location"), "e=card-none") {
		t.Fatalf("einschalten ohne Tailnet-Meldung: %s", w.Header().Get("Location"))
	}
	// eine alte Tailnet-Meldung (über 10 min) zählt nicht
	status("100.101.1.2", "")
	e.exec(`UPDATE terminal_devices SET last_origin_at = now() - interval '11 minutes' WHERE id = $1::uuid`, devID)
	if via, other, err := h.tailnetTerminals(e.ctx); err != nil || len(via) != 0 || len(other) == 0 {
		t.Fatalf("alte Meldung: via=%d other=%d err=%v", len(via), len(other), err)
	}
}
