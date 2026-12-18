package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// TestLoggerPreservesFlusher stellt sicher, dass ResponseWriter, die durch
// Logger() laufen, weiterhin http.Flusher implementieren - Server-Sent-
// Events-Endpunkte (Broker-Status, MQTT-Sniffer) pruefen das per Type-
// Assertion und schlugen fehl, als statusRecorder Flush() fehlte, obwohl
// der zugrunde liegende Writer es unterstuetzt (httptest.ResponseRecorder
// implementiert http.Flusher).
func TestLoggerPreservesFlusher(t *testing.T) {
	handler := Logger(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := w.(http.Flusher); !ok {
			t.Error("ResponseWriter innerhalb von Logger() implementiert http.Flusher nicht mehr")
		}
	}))
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
}

// Ein App-Token (Authorization: PDHApp …) gilt an /api/v1 nicht: kein Bearer,
// also 401, auch wenn es wie ein JWT aussähe.
func TestAuthRejectsAppToken(t *testing.T) {
	called := false
	h := Auth("geheim")(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { called = true }))
	for _, tok := range []string{"pdha_abcdefghijklmnopqrstuvwxyz0123456789ABCDEFG", "x.y.z"} {
		req := httptest.NewRequest("GET", "/api/v1/users/me", nil)
		req.Header.Set("Authorization", "PDHApp "+tok)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized || called {
			t.Errorf("App-Token %q: %d (Handler aufgerufen: %v)", tok, rec.Code, called)
		}
	}
}

func TestAuthRejectsDeviceToken(t *testing.T) {
	mk := func(extra jwt.MapClaims) string {
		claims := jwt.MapClaims{"sub": "u1", "role": "viewer", "exp": time.Now().Add(time.Hour).Unix()}
		for k, v := range extra {
			claims[k] = v
		}
		s, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte("geheim"))
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	h := Auth("geheim")(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	call := func(tok string, cookie bool) int {
		req := httptest.NewRequest("GET", "/api/v1/x", nil)
		if cookie {
			req.AddCookie(&http.Cookie{Name: "pdh_token", Value: tok})
		} else {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	for _, cookie := range []bool{false, true} {
		if c := call(mk(nil), cookie); c != http.StatusNoContent {
			t.Errorf("normales Token (cookie=%v): %d", cookie, c)
		}
		if c := call(mk(jwt.MapClaims{"device": "dev-1"}), cookie); c != http.StatusUnauthorized {
			t.Errorf("Geräte-Token (cookie=%v): %d", cookie, c)
		}
	}
}

// Ein Token ohne Person (Claim sub fehlt oder ist leer) ist keine Anmeldung: 401 – auch mit Zweck
// (z. B. der Ausweis des Bildschirmschoners, scope "schoner") und auf den Wegen, die ein Token mit dem
// Zweck „board-complete“ nutzen dürfte.
func TestAuthRejectsTokenWithoutSub(t *testing.T) {
	now := time.Now()
	mk := func(c jwt.MapClaims) string {
		s, err := jwt.NewWithClaims(jwt.SigningMethodHS256, c).SignedString([]byte("geheim"))
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	exp := now.Add(time.Hour).Unix()
	toks := map[string]string{
		"Schoner-Ausweis":        mk(jwt.MapClaims{"scope": "schoner", "dev": "d1", "lk": "u1", "lfp": "aa", "lku": exp, "exp": exp, "iat": now.Unix(), "jti": "x"}),
		"ohne sub":               mk(jwt.MapClaims{"role": "admin", "exp": exp}),
		"sub leer":               mk(jwt.MapClaims{"sub": "", "role": "admin", "exp": exp}),
		"sub keine Zeichenkette": mk(jwt.MapClaims{"sub": 7, "role": "admin", "exp": exp}),
		"Zweck ohne sub":         mk(jwt.MapClaims{"scope": "board-complete", "ref": "ticket:t1", "exp": exp}),
	}
	called := false
	h := Auth("geheim")(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { called = true }))
	for name, tok := range toks {
		for _, path := range []string{"/api/v1/tickets", "/api/v1/material/ticket/t1", "/api/v1/tickets/t1/pending-parts"} {
			for _, cookie := range []bool{false, true} {
				called = false
				req := httptest.NewRequest("GET", path, nil)
				if cookie {
					req.AddCookie(&http.Cookie{Name: "pdh_token", Value: tok})
				} else {
					req.Header.Set("Authorization", "Bearer "+tok)
				}
				rec := httptest.NewRecorder()
				h.ServeHTTP(rec, req)
				if rec.Code != http.StatusUnauthorized || called {
					t.Errorf("%s an %s (cookie=%v): %d, durchgelassen=%v", name, path, cookie, rec.Code, called)
				}
			}
		}
	}
}

// Konto hinter dem Token: deaktiviert = 401, nicht prüfbar = 503, sonst zählt die jetzige Rolle.
func TestAuthAccountCheck(t *testing.T) {
	tok, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"sub": "u1", "role": "admin", "exp": time.Now().Add(time.Hour).Unix()}).SignedString([]byte("geheim"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { SetAccountCheck(nil) })
	for _, c := range []struct {
		name     string
		role     string
		status   int
		wantCode int
		wantRole string
	}{
		{"aktiv mit neuer Rolle", "viewer", 0, http.StatusOK, "viewer"},
		{"Rolle aus dem Token", "", 0, http.StatusOK, "admin"},
		{"deaktiviert", "", http.StatusUnauthorized, http.StatusUnauthorized, ""},
		{"nicht prüfbar", "", http.StatusServiceUnavailable, http.StatusServiceUnavailable, ""},
	} {
		SetAccountCheck(func(_ *http.Request, sub string, _ int64) (string, int) {
			if sub != "u1" {
				t.Errorf("%s: geprüft wird %q", c.name, sub)
			}
			return c.role, c.status
		})
		role := ""
		h := Auth("geheim")(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { role, _ = r.Context().Value(RoleKey).(string) }))
		req := httptest.NewRequest("GET", "/api/v1/x", nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != c.wantCode || role != c.wantRole {
			t.Errorf("%s: %d mit Rolle %q, erwartet %d mit %q", c.name, rec.Code, role, c.wantCode, c.wantRole)
		}
	}
}

// F15 (C5.kl1): nil entfernt die Prüfung auf zurückgezogene Tokens (wie SetAccountCheck) – vorher blieb ein Zeiger
// auf eine nil-Funktion stehen, und die nächste Anfrage mit Token wäre abgestürzt.
func TestSetSessionRevokedCheckNil(t *testing.T) {
	SetSessionRevokedCheck(func(*http.Request, string) bool { return true })
	SetSessionRevokedCheck(nil)
	if sessionRevokedCheck.Load() != nil {
		t.Fatal("Prüfung nach nil noch gesetzt")
	}
}
