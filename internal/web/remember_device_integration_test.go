//go:build integration

package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRememberDevice(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	uid := e.user("merk", "viewer", false)

	page := func(cookies ...*http.Cookie) *http.Request {
		r := saverHTTP("GET", "/tickets", "", cookies...)
		r.Header.Set("Accept", "text/html")
		return r
	}
	remember := func() *http.Cookie {
		w := httptest.NewRecorder()
		h.rememberDevice(w, saverHTTP("POST", "/login", ""), uid)
		c := cookieOf(w, rememberCookie)
		if c == nil || !c.HttpOnly || c.MaxAge <= 0 || !strings.HasPrefix(c.Value, uid+".") {
			t.Fatalf("Cookie: %+v", c)
		}
		return &http.Cookie{Name: rememberCookie, Value: c.Value}
	}
	restore := func(c *http.Cookie) (bool, *httptest.ResponseRecorder) {
		w := httptest.NewRecorder()
		ok := h.restoreRemembered(w, page(c), func(string) string { return "/tickets" })
		return ok, w
	}

	c := remember()
	ok, w := restore(c)
	if !ok || w.Code != http.StatusFound || cookieOf(w, sessionCookieName) == nil {
		t.Fatalf("Wiederanmeldung: %v %d", ok, w.Code)
	}
	if kept := cookieOf(w, rememberCookie); kept == nil || kept.Value != c.Value {
		t.Fatal("gemerktes Cookie verloren")
	}

	// Schoner läuft: nichts; entsperrt: wieder
	r := saverHTTP("POST", "/schoner/start", "", c)
	e.must(h.pauseDevice(r, true))
	if ok, _ := restore(c); ok {
		t.Fatal("trotz Schoner angemeldet")
	}
	e.must(h.pauseDevice(r, false))
	if ok, _ := restore(c); !ok {
		t.Fatal("nach dem Entsperren nicht angemeldet")
	}

	// für Auto-Logout: nur das eigene, vorhandene Gerät zählt
	if !h.deviceRemembered(saverHTTP("GET", "/", "", c), uid) || h.deviceRemembered(saverHTTP("GET", "/", "", c), "x") || h.deviceRemembered(saverHTTP("GET", "/", ""), uid) {
		t.Fatal("deviceRemembered")
	}

	// Abmelden vergisst das Gerät, auch für eine Kopie des Cookies
	h.forgetDevice(httptest.NewRecorder(), saverHTTP("GET", "/logout", "", c))
	if ok, _ := restore(c); ok {
		t.Fatal("nach dem Abmelden angemeldet")
	}

	// neues Passwort und gesperrtes Konto vergessen alle
	for _, q := range []string{
		`UPDATE users SET password_hash = 'neu' WHERE id = $1::uuid`,
		`UPDATE users SET active = false WHERE id = $1::uuid`,
	} {
		e.exec(`UPDATE users SET active = true WHERE id = $1::uuid`, uid)
		c = remember()
		e.exec(q, uid)
		if n := e.id(`SELECT count(*)::text FROM login_devices WHERE user_id = $1::uuid`, uid); n != "0" {
			t.Fatalf("%s: noch %s Geräte", q, n)
		}
	}
	e.exec(`UPDATE users SET active = true WHERE id = $1::uuid`, uid)

	// abgelaufen
	c = remember()
	e.exec(`UPDATE login_devices SET expires_at = now() - interval '1 minute' WHERE user_id = $1::uuid`, uid)
	if ok, _ := restore(c); ok {
		t.Fatal("abgelaufen angemeldet")
	}

	// anderer Benutzer am selben Browser: Cookie weg; derselbe: bleibt
	other := e.user("merk2", "viewer", false)
	c = remember()
	for id, gone := range map[string]bool{uid: false, other: true} {
		w := httptest.NewRecorder()
		setSessionCookie(w, saverHTTP("POST", "/login", "", c), &http.Cookie{Value: e.saverLogin(h, id), Path: "/"})
		cc := cookieOf(w, rememberCookie)
		if (cc != nil && cc.MaxAge < 0) != gone {
			t.Fatalf("Benutzer %s: %+v", id, cc)
		}
	}

	// Systembenutzer nie
	sys := e.user("merkSys", "viewer", true)
	w2 := httptest.NewRecorder()
	h.rememberDevice(w2, saverHTTP("POST", "/login", ""), sys)
	if sc := cookieOf(w2, rememberCookie); sc != nil {
		if ok, _ := restore(&http.Cookie{Name: rememberCookie, Value: sc.Value}); ok {
			t.Fatal("Systembenutzer angemeldet")
		}
	}

	// Abruf im Hintergrund (kein Seitenaufruf) meldet nicht an
	c = remember()
	if h.restoreRemembered(httptest.NewRecorder(), saverHTTP("GET", "/api/x", "", c), func(string) string { return "/" }) {
		t.Fatal("Hintergrundabruf angemeldet")
	}
}

func TestDeviceLabel(t *testing.T) {
	for ua, want := range map[string]string{
		"Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) Version/18.0 Mobile Safari/604.1": "iPhone · Safari",
		"Mozilla/5.0 (Windows NT 10.0) AppleWebKit Chrome/130 Safari/537 Edg/130":                 "Windows · Edge",
		"": "",
	} {
		if got := deviceLabel(ua); got != want {
			t.Errorf("%q: %q", ua, got)
		}
	}
}
