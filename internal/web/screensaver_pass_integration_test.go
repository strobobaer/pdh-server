//go:build integration

package web

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"pdh/internal/core/users"
	"pdh/pkg/middleware"
)

// Wie im Betrieb verdrahtet (Datenbank, Benutzerdienst, Prüfungen bei middleware.Auth): Der Ausweis einer
// echten gesperrten Person – mit dem Fingerabdruck ihrer echten Sitzung – ist an keiner Stelle eine
// Anmeldung, auch nicht an den Wegen mit eigenen Geheimnissen (Terminal, Datennetz, App, KI-Zugang).
func TestSaverPassNeverSessionWired(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	h.terminalRoutes(chi.NewRouter())
	middleware.SetAccountCheck(h.apiAccount)
	t.Cleanup(func() { middleware.SetAccountCheck(nil) })
	uid := e.user("spPerson", "admin", false)
	e.warm()

	sess, err := h.users.IssueToken(&users.User{ID: uid, Role: users.RoleAdmin}, time.Hour, nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	raw, err := h.issueSaverPass(saverPass{Device: "d1", LockUser: uid, LockFP: tokenFingerprint(sess), LockUntil: now.Add(time.Hour), Exp: now.Add(12 * time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	mk := func(method, path, tok string, bearer bool) *http.Request {
		r := httptest.NewRequest(method, path, strings.NewReader("on=1"))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.RemoteAddr = "203.0.113.67:4711"
		if bearer {
			r.Header.Set("Authorization", "Bearer "+tok)
		} else {
			r.AddCookie(&http.Cookie{Name: "pdh_token", Value: tok})
		}
		return r
	}
	// Gegenprobe: die echte Sitzung gilt überall
	if u := h.sessionUser(mk("GET", "/tickets", sess, false)); u == nil || u.ID != uid {
		t.Fatal("Gegenprobe: Sitzung nicht angenommen")
	}
	api := func(tok string, bearer bool) int {
		w := httptest.NewRecorder()
		middleware.Auth(h.jwtSecret)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) })).ServeHTTP(w, mk("GET", "/api/v1/tickets", tok, bearer))
		return w.Code
	}
	if c := api(sess, true); c != http.StatusTeapot {
		t.Fatalf("Gegenprobe: Schnittstelle mit Sitzung %d", c)
	}

	for _, bearer := range []bool{false, true} {
		if u := h.sessionUser(mk("GET", "/tickets", raw, bearer)); u != nil {
			t.Errorf("sessionUser (bearer=%v): %s", bearer, u.ID)
		}
		if c := api(raw, bearer); c != http.StatusUnauthorized {
			t.Errorf("middleware.Auth (bearer=%v): %d", bearer, c)
		}
		for _, p := range []string{"/tickets", "/api/v1/tickets", "/terminal"} {
			called := false
			w := httptest.NewRecorder()
			h.authMiddleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true })).ServeHTTP(w, mk("GET", p, raw, bearer))
			if called || w.Code == http.StatusOK {
				t.Errorf("authMiddleware %s (bearer=%v): %d", p, bearer, w.Code)
			}
		}
		// Rechte-Sperre samt der Anmeldung der Route (wie im Betrieb: Sperre im Wurzel-Router, dahinter
		// authMiddleware bzw. middleware.Auth): ein schreibender Weg erreicht die Route nie. Liest die
		// Anmeldung der Route den Ausweis (Cookie an den Seiten, Bearer oder Cookie an der Schnittstelle),
		// lehnt schon die Sperre ab – Anmeldedaten ohne bestimmbaren Benutzer.
		for _, c := range []struct {
			path     string
			auth     func(http.Handler) http.Handler
			gateSees bool
		}{
			{"/terminal-slides/01a18200-0000-7000-8000-0000000000aa/schoner", h.authMiddleware, !bearer},
			{"/api/v1/faults/01a18200-0000-7000-8000-0000000000aa/resolve", middleware.Auth(h.jwtSecret), true},
			{"/api/v1/tickets", middleware.Auth(h.jwtSecret), false}, // offener Weg ohne Regel: Anmeldung der Route
		} {
			reached := false
			w := httptest.NewRecorder()
			h.PermissionGateMiddleware(c.auth(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached = true }))).ServeHTTP(w, mk("POST", c.path, raw, bearer))
			if reached || w.Code == http.StatusOK {
				t.Errorf("Sperre + Anmeldung %s (bearer=%v): durchgelassen, %d", c.path, bearer, w.Code)
			}
			if !c.gateSees {
				continue
			}
			w = httptest.NewRecorder()
			h.PermissionGateMiddleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) })).ServeHTTP(w, mk("POST", c.path, raw, bearer))
			if w.Code == http.StatusTeapot {
				t.Errorf("PermissionGateMiddleware %s (bearer=%v): Ausweis als Anmeldung durchgelassen", c.path, bearer)
			}
		}
		if id := h.requestActor(mk("GET", "/api/v1/tickets", raw, bearer)); id != "" {
			t.Errorf("requestActor (bearer=%v): %q", bearer, id)
		}
	}
	// Terminal-Software: Geräte-Geheimnis (SHA-256 in terminal_devices) – der Ausweis ist keines
	w := httptest.NewRecorder()
	if _, ok := h.terminalBearer(w, mk("GET", "/api/terminal/v1/device", raw, true)); ok || w.Code != http.StatusUnauthorized {
		t.Errorf("terminalBearer: %d", w.Code)
	}
	// Datennetz: Kennung und Geheimnis des Clients
	if _, err := h.dataNetAuth(e.ctx, uuid.NewString(), raw); !errors.Is(err, errDataNetToken) {
		t.Errorf("dataNetAuth: %v", err)
	}
	// KI-Zugang: nur pdhmcp_-Schlüssel
	if _, _, ok := h.mcpAuth(mk("POST", "/mcp", raw, true)); ok {
		t.Error("mcpAuth nimmt den Ausweis an")
	}
	// App: nur „PDHApp pdha_…“
	for _, hdr := range []string{"Bearer " + raw, appAuthTokenScheme + raw} {
		r := httptest.NewRequest("GET", "/api/app/v1/me", nil)
		r.RemoteAddr = "203.0.113.67:4711"
		r.Header.Set("Authorization", hdr)
		w := httptest.NewRecorder()
		h.appAuth(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) })).ServeHTTP(w, r)
		if w.Code != http.StatusUnauthorized {
			t.Errorf("appAuth %q…: %d", hdr[:7], w.Code)
		}
	}
}
