//go:build integration

package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
)

// T3: Die Speichern-Route hinter Recht, Seitenherkunft, Spiegel- und Wartungssperre; unveränderte Werte
// lassen updated_at stehen.
func TestTerminalTailnetRoute(t *testing.T) {
	e := newATEnv(t)
	allUser := e.user("tw", "viewer", false)
	e.grant(allUser, "system.manage_users", "", true)
	deptUser := e.user("td", "viewer", false)
	e.grant(deptUser, "system.manage_users", e.dept("TN "), true)
	e.warm()
	h := &Handler{db: e.pool, rbac: e.rb, users: users.NewService(users.NewRepository(e.pool), "test-secret", 1), jwtSecret: "test-geheim"}
	h.mirrorPeerFetch = func(context.Context) (haStatus, error) { return haStatus{}, nil } // ohne pdh-ha: Rechnername
	self := h.dataNetServerName()
	key := keyTerminalTailnetPrefix + self
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM app_settings WHERE key = $1`, key) })
	_, _ = e.pool.Exec(e.ctx, `DELETE FROM app_settings WHERE key = $1`, key)

	r := chi.NewRouter()
	r.Post("/core/settings/terminal/tailnet", h.TerminalTailnetWeb)
	post := func(hh http.Handler, uid, body string, hdr map[string]string) *httptest.ResponseRecorder {
		req := withUser(httptest.NewRequest("POST", "/core/settings/terminal/tailnet", strings.NewReader(body)), &users.User{ID: uid, Role: users.Role("viewer")})
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		hh.ServeHTTP(rec, req)
		return rec
	}
	stored := func() string {
		var v string
		_ = e.pool.QueryRow(e.ctx, `SELECT value FROM app_settings WHERE key = $1`, key).Scan(&v)
		return v
	}
	form := url.Values{"tailnet." + self: {"https://pdh.t-1.ts.net"}}.Encode()

	if rec := post(r, deptUser, form, nil); rec.Code != http.StatusForbidden || stored() != "" {
		t.Errorf("Recht nur in einer Abteilung: %d, gespeichert %q", rec.Code, stored())
	}
	if rec := post(r, allUser, form, map[string]string{"Sec-Fetch-Site": "cross-site"}); rec.Code != http.StatusForbidden || stored() != "" {
		t.Errorf("fremde Seite: %d, gespeichert %q", rec.Code, stored())
	}
	if rec := post(r, allUser, form, map[string]string{"Sec-Fetch-Site": "same-origin"}); rec.Code != http.StatusSeeOther || stored() != "https://pdh.t-1.ts.net" {
		t.Fatalf("Speichern: %d, gespeichert %q", rec.Code, stored())
	}
	// Unbekannter Server: nichts wird gespeichert, Meldung nennt ihn
	bad := url.Values{"tailnet." + self: {"https://neu.t-1.ts.net"}, "tailnet.nirgendwo": {"https://x.t-1.ts.net"}}.Encode()
	rec := post(r, allUser, bad, nil)
	if loc, _ := url.QueryUnescape(rec.Header().Get("Location")); !strings.Contains(loc, "nirgendwo") || stored() != "https://pdh.t-1.ts.net" {
		t.Errorf("unbekannter Server: %s, gespeichert %q", loc, stored())
	}
	// Unverändert speichern: updated_at bleibt; geänderter Wert setzt es neu
	e.exec(`UPDATE app_settings SET updated_at = NOW() - interval '10 days' WHERE key = $1`, key)
	post(r, allUser, form, nil)
	var age time.Duration
	e.must(e.pool.QueryRow(e.ctx, `SELECT NOW() - updated_at FROM app_settings WHERE key = $1`, key).Scan(&age))
	if age < 9*24*time.Hour {
		t.Errorf("unveränderter Wert hat updated_at zurückgesetzt (%v)", age)
	}
	post(r, allUser, url.Values{"tailnet." + self: {"https://pdh2.t-1.ts.net"}}.Encode(), nil)
	e.must(e.pool.QueryRow(e.ctx, `SELECT NOW() - updated_at FROM app_settings WHERE key = $1`, key).Scan(&age))
	if age > time.Hour || stored() != "https://pdh2.t-1.ts.net" {
		t.Errorf("geänderter Wert: Alter %v, Wert %q", age, stored())
	}
	// Leer löscht
	post(r, allUser, url.Values{"tailnet." + self: {""}}.Encode(), nil)
	if stored() != "" {
		t.Errorf("leer: %q", stored())
	}

	// Spiegel: abgewiesen wie die Schwesterroute
	hm := &Handler{db: e.pool, rbac: e.rb, users: h.users, jwtSecret: h.jwtSecret}
	hm.SetMirror(MirrorInfo{On: true})
	rm := chi.NewRouter()
	rm.Post("/core/settings/terminal/tailnet", hm.TerminalTailnetWeb)
	rm.Post("/core/settings/terminal", hm.TerminalSettingsWeb)
	for _, p := range []string{"/core/settings/terminal/tailnet", "/core/settings/terminal"} {
		req := withUser(httptest.NewRequest("POST", p, strings.NewReader(form)), &users.User{ID: allUser, Role: users.Role("viewer")})
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		hm.MirrorMiddleware(rm).ServeHTTP(rec, req)
		if rec.Code != http.StatusConflict {
			t.Errorf("Spiegel %s: %d", p, rec.Code)
		}
	}
	if stored() != "" {
		t.Errorf("Spiegel hat gespeichert: %q", stored())
	}

	// Wartung: gesperrt
	hw, _ := maintTestHandler(t, lockedView())
	rw := chi.NewRouter()
	rw.Post("/core/settings/terminal/tailnet", h.TerminalTailnetWeb)
	if rec := post(hw.MaintLockMiddleware(rw), allUser, form, nil); rec.Code != http.StatusServiceUnavailable && rec.Code != http.StatusSeeOther {
		t.Errorf("Wartung: %d", rec.Code)
	} else if stored() != "" {
		t.Errorf("Wartung hat gespeichert: %q", stored())
	}
}
