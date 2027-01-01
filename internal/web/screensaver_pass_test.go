package web

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/golang-jwt/jwt/v5"

	"pdh/internal/core/cfaccess"
	"pdh/internal/core/users"
	"pdh/pkg/middleware"
)

// Der Schoner-Ausweis (Cookie pdh_saver) weist den Bildschirmschoner eines Geräts aus und hält fest,
// welche Person gesperrt ist. Er ist nie eine Anmeldung: keine Stelle, die ein Token dieses Servers
// prüft, nimmt ihn als Sitzung an – und er selbst nimmt kein anderes Token an.

func TestSaverPassNeverSession(t *testing.T) {
	h := &Handler{jwtSecret: "test-geheim"}
	now := time.Now()
	raw, err := h.issueSaverPass(saverPass{Device: "d1", LockUser: "u1", LockFP: strings.Repeat("a", 64),
		LockUntil: now.Add(time.Hour), Exp: now.Add(12 * time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	p, ok := h.parseSaverPass(raw)
	if !ok || p.Device != "d1" || p.LockUser != "u1" || !p.Locked(now) || p.Locked(now.Add(2*time.Hour)) || p.LockID() != "aaaaaaaaaaaa" {
		t.Fatalf("Ausweis: %+v ok=%v", p, ok)
	}
	if s := h.parseSessionToken(raw); s.problem == "" {
		t.Fatal("Ausweis als Sitzung angenommen")
	}
	// authMiddleware: als Cookie pdh_token → keine Sitzung
	called := false
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { called = true })
	for _, path := range []string{"/tickets", "/api/v1/tickets"} {
		r := httptest.NewRequest("GET", path, nil)
		r.AddCookie(&http.Cookie{Name: "pdh_token", Value: raw})
		w := httptest.NewRecorder()
		h.authMiddleware(next).ServeHTTP(w, r)
		if called || w.Code == http.StatusOK {
			t.Fatalf("%s mit Ausweis als Cookie: %d", path, w.Code)
		}
	}
	// middleware.Auth: als Bearer → 401
	r := httptest.NewRequest("GET", "/api/v1/tickets", nil)
	r.Header.Set("Authorization", "Bearer "+raw)
	w := httptest.NewRecorder()
	middleware.Auth("test-geheim")(next).ServeHTTP(w, r)
	if w.Code != http.StatusUnauthorized || called {
		t.Fatalf("middleware.Auth mit Ausweis: %d", w.Code)
	}
	// abgelaufen oder fremd signiert → ungültig
	old, _ := h.issueSaverPass(saverPass{Exp: now.Add(-time.Minute)})
	if _, ok := h.parseSaverPass(old); ok {
		t.Fatal("abgelaufener Ausweis gültig")
	}
	if _, ok := (&Handler{jwtSecret: "anders"}).parseSaverPass(raw); ok {
		t.Fatal("fremde Signatur angenommen")
	}
	// Cookie: HttpOnly, SameSite=Strict, nur /schoner
	rec := httptest.NewRecorder()
	setSaverPassCookie(rec, httptest.NewRequest("GET", "/schoner", nil), raw, now.Add(12*time.Hour))
	c := rec.Result().Cookies()[0]
	if c.Name != "pdh_saver" || !c.HttpOnly || c.SameSite != http.SameSiteStrictMode || c.Path != "/schoner" {
		t.Fatalf("Cookie: %+v", c)
	}
}

// saverTestSecret: Geheimnis der Tests (nie das echte).
const saverTestSecret = "test-geheim"

// saverTestClaims: gültiger Inhalt eines Ausweises (gesperrt), Zeiten relativ zu now.
func saverTestClaims(now time.Time) jwt.MapClaims {
	return jwt.MapClaims{
		"scope": saverPassScope, "dev": "d1", "lk": "u1", "lfp": strings.Repeat("b", 64),
		"lku": now.Add(time.Hour).Unix(), "exp": now.Add(2 * time.Hour).Unix(), "iat": now.Unix(), "jti": "0123456789abcdef01234567",
	}
}

func saverSign(t *testing.T, m jwt.SigningMethod, key any, c jwt.MapClaims) string {
	t.Helper()
	s, err := jwt.NewWithClaims(m, c).SignedString(key)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func saverHS256(t *testing.T, c jwt.MapClaims) string {
	return saverSign(t, jwt.SigningMethodHS256, []byte(saverTestSecret), c)
}

// with: Kopie von c mit geänderten (nil = entfernten) Einträgen.
func saverWith(c jwt.MapClaims, kv ...any) jwt.MapClaims {
	out := jwt.MapClaims{}
	for k, v := range c {
		out[k] = v
	}
	for i := 0; i+1 < len(kv); i += 2 {
		k := kv[i].(string)
		if kv[i+1] == nil {
			delete(out, k)
		} else {
			out[k] = kv[i+1]
		}
	}
	return out
}

// parseSaverPass nimmt nur einen echten Ausweis an: HS256, scope "schoner", kein sub, exp Pflicht,
// iat nicht in der Zukunft, nur die eigenen Angaben in gültiger Form – nie ein Sitzungs-, Geräte-,
// Terminal-, App-, KI- oder sonstiges Token.
func TestSaverPassParseRejectsEverythingElse(t *testing.T) {
	h := &Handler{jwtSecret: saverTestSecret}
	now := time.Now()
	base := saverTestClaims(now)
	if p, ok := h.parseSaverPass(saverHS256(t, base)); !ok || p.LockUser != "u1" || p.Device != "d1" || !p.Locked(now) || p.LockID() != "bbbbbbbbbbbb" {
		t.Fatalf("gültiger Ausweis abgelehnt: %+v ok=%v", p, ok)
	}
	// nicht gesperrt (abgemeldet): lk, lfp leer, lku 0
	if p, ok := h.parseSaverPass(saverHS256(t, saverWith(base, "lk", "", "lfp", "", "lku", 0))); !ok || p.Locked(now) || p.LockID() != "" {
		t.Fatalf("Ausweis ohne Sperre abgelehnt: %+v ok=%v", p, ok)
	}
	// iat knapp in der Zukunft (Uhren zweier Server) gilt noch
	if _, ok := h.parseSaverPass(saverHS256(t, saverWith(base, "iat", now.Add(30*time.Second).Unix()))); !ok {
		t.Fatal("iat 30 s in der Zukunft abgelehnt")
	}

	svc := users.NewService(nil, saverTestSecret, 1)
	issue := func(extra map[string]interface{}) string {
		s, err := svc.IssueToken(&users.User{ID: "01a18200-0000-7000-8000-000000000001", Role: users.RoleAdmin}, time.Hour, extra)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	none, err := jwt.NewWithClaims(jwt.SigningMethodNone, base).SignedString(jwt.UnsafeAllowNoneSignatureType)
	if err != nil {
		t.Fatal(err)
	}
	valid := saverHS256(t, base)
	cut := strings.LastIndexByte(valid, '.')
	for _, c := range []struct{ name, raw string }{
		{"leer", ""},
		{"kein JWT", "kaputt"},
		{"zwei Teile", valid[:cut]},
		{"Signatur verändert", valid[:cut+1] + "AAAA" + valid[cut+5:]},
		{"fremdes Geheimnis", saverSign(t, jwt.SigningMethodHS256, []byte("anders"), base)},
		{"alg none", none},
		{"HS384", saverSign(t, jwt.SigningMethodHS384, []byte(saverTestSecret), base)},
		{"HS512", saverSign(t, jwt.SigningMethodHS512, []byte(saverTestSecret), base)},
		{"RS256", saverSign(t, jwt.SigningMethodRS256, rsaKey, base)},
		{"Sitzung", issue(nil)},
		{"Gerätesitzung", issue(map[string]interface{}{"device": "dev-1"})},
		{"Terminal-PDH-Sitzung", issue(map[string]interface{}{"override": true, "tsess": "s1", "tdev": "dev-1"})},
		{"Fertigmeldung Leitstand", issue(map[string]interface{}{"scope": boardCompleteScope, "ref": "ticket:x"})},
		{"Fertigmeldung Terminal", issue(map[string]interface{}{"scope": boardCompleteScope, "ref": "ticket:x", "tv": "dev-1"})},
		{"Passwortwechsel", issue(map[string]interface{}{"scope": pwChangeScope})},
		{"Sitzung mit scope schoner", issue(map[string]interface{}{"scope": saverPassScope, "dev": "d1", "lk": "", "lfp": "", "lku": 0})},
		{"App-Token", "pdha_abcdefghijklmnopqrstuvwxyz0123456789ABCDEFG"},
		{"KI-Schlüssel", "pdhmcp_abcdefghijklmnopqrstuvwxyz0123456789ABCDEFG"},
		{"Ausweis mit sub", saverHS256(t, saverWith(base, "sub", "u1"))},
		{"Ausweis mit leerem sub", saverHS256(t, saverWith(base, "sub", ""))},
		{"Ausweis mit role", saverHS256(t, saverWith(base, "role", "admin"))},
		{"Ausweis mit device", saverHS256(t, saverWith(base, "device", "dev-1"))},
		{"Ausweis mit nbf", saverHS256(t, saverWith(base, "nbf", now.Unix()))},
		{"anderer scope", saverHS256(t, saverWith(base, "scope", boardCompleteScope))},
		{"ohne scope", saverHS256(t, saverWith(base, "scope", nil))},
		{"ohne exp", saverHS256(t, saverWith(base, "exp", nil))},
		{"abgelaufen", saverHS256(t, saverWith(base, "exp", now.Add(-time.Second).Unix(), "lku", now.Add(-time.Minute).Unix()))},
		{"exp als Text", saverHS256(t, saverWith(base, "exp", "morgen"))},
		{"ohne iat", saverHS256(t, saverWith(base, "iat", nil))},
		{"iat in der Zukunft", saverHS256(t, saverWith(base, "iat", now.Add(5*time.Minute).Unix()))},
		{"ohne jti", saverHS256(t, saverWith(base, "jti", nil))},
		{"jti leer", saverHS256(t, saverWith(base, "jti", ""))},
		{"ohne dev", saverHS256(t, saverWith(base, "dev", nil))},
		{"dev als Zahl", saverHS256(t, saverWith(base, "dev", 7))},
		{"dev mit Zeichen", saverHS256(t, saverWith(base, "dev", "d1<script>"))},
		{"dev zu lang", saverHS256(t, saverWith(base, "dev", strings.Repeat("d", 65)))},
		{"lk mit Zeichen", saverHS256(t, saverWith(base, "lk", "u1\nx"))},
		{"ohne lk", saverHS256(t, saverWith(base, "lk", nil))},
		{"lk ohne lfp", saverHS256(t, saverWith(base, "lfp", ""))},
		{"lfp kein Fingerabdruck", saverHS256(t, saverWith(base, "lfp", strings.Repeat("B", 64)))},
		{"lfp zu kurz", saverHS256(t, saverWith(base, "lfp", strings.Repeat("b", 63)))},
		{"lk ohne lku", saverHS256(t, saverWith(base, "lku", 0))},
		{"lku nach exp", saverHS256(t, saverWith(base, "lku", now.Add(3*time.Hour).Unix()))},
		{"lku gebrochen", saverHS256(t, saverWith(base, "lku", 1.5))},
		{"lku als Text", saverHS256(t, saverWith(base, "lku", "1"))},
		{"lfp ohne lk", saverHS256(t, saverWith(base, "lk", ""))},
		{"lku ohne lk", saverHS256(t, saverWith(base, "lk", "", "lfp", ""))},
	} {
		if p, ok := h.parseSaverPass(c.raw); ok {
			t.Errorf("%s: als Ausweis angenommen: %+v", c.name, p)
		}
	}
	// ohne Geheimnis gilt nichts
	if _, ok := (&Handler{}).parseSaverPass(valid); ok {
		t.Error("Ausweis ohne Geheimnis des Servers angenommen")
	}
}

// issueSaverPass stellt nur stimmige Ausweise aus: Ablauf Pflicht und in der Zukunft, Sperre nur mit
// Fingerabdruck und Frist (auf den Ablauf begrenzt), keine Angaben ohne gesperrte Person, kein sub.
func TestSaverPassIssue(t *testing.T) {
	h := &Handler{jwtSecret: saverTestSecret}
	now := time.Now()
	exp := now.Add(8 * time.Hour)
	// Fingerabdruck der Sitzung mit der vorhandenen Funktion (session_revoke.go)
	sess := testSessionToken(t, saverTestSecret, "u1", "pc", nil)
	fp := tokenFingerprint(sess)
	raw, err := h.issueSaverPass(saverPass{Device: "d1", LockUser: "u1", LockFP: fp, LockUntil: now.Add(24 * time.Hour), Exp: exp})
	if err != nil {
		t.Fatal(err)
	}
	p, ok := h.parseSaverPass(raw)
	if !ok || p.LockFP != fp || p.LockID() != fp[:12] || p.Exp.Unix() != exp.Unix() || p.LockUntil.Unix() != exp.Unix() {
		t.Fatalf("Ausweis: %+v ok=%v (Sperre muss auf den Ablauf begrenzt sein)", p, ok)
	}
	if !p.Locked(exp.Add(-time.Minute)) || p.Locked(exp.Add(time.Second)) {
		t.Errorf("Sperre bis zum Ablauf: %+v", p)
	}
	// genau die Angaben des Ausweises, kein sub
	tok, _, err := jwt.NewParser().ParseUnverified(raw, jwt.MapClaims{})
	if err != nil {
		t.Fatal(err)
	}
	claims := tok.Claims.(jwt.MapClaims)
	if _, has := claims["sub"]; has || len(claims) != 8 || claims["scope"] != saverPassScope || tok.Method.Alg() != "HS256" {
		t.Errorf("Inhalt des Ausweises: %v (%s)", claims, tok.Method.Alg())
	}
	for _, k := range []string{"scope", "dev", "lk", "lfp", "lku", "exp", "iat", "jti"} {
		if _, has := claims[k]; !has {
			t.Errorf("Angabe %q fehlt", k)
		}
	}
	// jeder Ausweis einmalig
	raw2, _ := h.issueSaverPass(saverPass{Device: "d1", LockUser: "u1", LockFP: fp, LockUntil: now.Add(time.Hour), Exp: exp})
	if raw2 == raw || tokenFingerprint(raw2) == tokenFingerprint(raw) {
		t.Error("zwei Ausweise gleich")
	}
	// ohne Sperre (abgemeldet), Vorgabe-Profil ohne Gerät
	raw3, err := h.issueSaverPass(saverPass{Exp: exp})
	if err != nil {
		t.Fatal(err)
	}
	if p, ok := h.parseSaverPass(raw3); !ok || p.Device != "" || p.LockUser != "" || p.Locked(now) || p.LockID() != "" || !p.LockUntil.IsZero() {
		t.Fatalf("Ausweis ohne Sperre: %+v ok=%v", p, ok)
	}
	for _, c := range []struct {
		name string
		h    *Handler
		p    saverPass
	}{
		{"ohne Geheimnis", &Handler{}, saverPass{Exp: exp}},
		{"ohne Ablauf", h, saverPass{}},
		{"Ablauf vorbei", h, saverPass{Exp: now.Add(-time.Minute)}},
		{"Sperre ohne Fingerabdruck", h, saverPass{LockUser: "u1", LockUntil: now.Add(time.Hour), Exp: exp}},
		{"Fingerabdruck ungültig", h, saverPass{LockUser: "u1", LockFP: "abc", LockUntil: now.Add(time.Hour), Exp: exp}},
		{"Sperre ohne Frist", h, saverPass{LockUser: "u1", LockFP: fp, Exp: exp}},
		{"Fingerabdruck ohne Person", h, saverPass{LockFP: fp, Exp: exp}},
		{"Frist ohne Person", h, saverPass{LockUntil: now.Add(time.Hour), Exp: exp}},
		{"Gerät mit Zeichen", h, saverPass{Device: "d 1", Exp: exp}},
		{"Person mit Zeichen", h, saverPass{LockUser: "u\"1", LockFP: fp, LockUntil: now.Add(time.Hour), Exp: exp}},
	} {
		if s, err := c.h.issueSaverPass(c.p); err == nil || s != "" {
			t.Errorf("%s: ausgestellt (%q, %v)", c.name, s, err)
		}
	}
}

// Cookie: HttpOnly, SameSite=Strict, nur unter /schoner, Secure wie die Sitzung der Nextcloud-Anmeldung
// (https am Server oder am Proxy), Laufzeit bis zum Ablauf; Löschen mit denselben Merkmalen.
func TestSaverPassCookie(t *testing.T) {
	h := &Handler{jwtSecret: saverTestSecret}
	now := time.Now()
	exp := now.Add(12 * time.Hour)
	raw, err := h.issueSaverPass(saverPass{Device: "d1", Exp: exp})
	if err != nil {
		t.Fatal(err)
	}
	httpsReq := httptest.NewRequest("GET", "/schoner", nil)
	httpsReq.TLS = &tls.ConnectionState{}
	proxyReq := httptest.NewRequest("GET", "/schoner", nil)
	proxyReq.Header.Set("X-Forwarded-Proto", "HTTPS")
	proxyReq.RemoteAddr = "127.0.0.1:5555" // Proxy auf diesem Rechner; von anderen Adressen zählt die Kopfzeile nie
	for _, c := range []struct {
		name   string
		r      *http.Request
		secure bool
	}{
		{"http", httptest.NewRequest("GET", "/schoner", nil), false},
		{"https", httpsReq, true},
		{"https am Proxy", proxyReq, true},
	} {
		rec := httptest.NewRecorder()
		setSaverPassCookie(rec, c.r, raw, exp)
		cs := rec.Result().Cookies()
		if len(cs) != 1 {
			t.Fatalf("%s: %d Cookies", c.name, len(cs))
		}
		ck := cs[0]
		if ck.Name != saverPassCookie || ck.Value != raw || ck.Path != "/schoner" || !ck.HttpOnly || ck.SameSite != http.SameSiteStrictMode || ck.Secure != c.secure || ck.Domain != "" {
			t.Errorf("%s: Cookie %+v", c.name, ck)
		}
		if ck.MaxAge <= 0 || ck.MaxAge > int(12*time.Hour/time.Second) || ck.MaxAge < int(12*time.Hour/time.Second)-5 {
			t.Errorf("%s: Max-Age %d", c.name, ck.MaxAge)
		}
		if ck.Expires.Unix() != exp.Unix() {
			t.Errorf("%s: Expires %v, erwartet %v", c.name, ck.Expires, exp)
		}

		rec = httptest.NewRecorder()
		clearSaverPassCookie(rec, c.r)
		cs = rec.Result().Cookies()
		if len(cs) != 1 {
			t.Fatalf("%s: Löschen setzt %d Cookies", c.name, len(cs))
		}
		ck = cs[0]
		if ck.Name != saverPassCookie || ck.Value != "" || ck.MaxAge >= 0 || ck.Path != "/schoner" || !ck.HttpOnly || ck.SameSite != http.SameSiteStrictMode || ck.Secure != c.secure {
			t.Errorf("%s: Löschen %+v", c.name, ck)
		}
	}
	// abgelaufen: nicht setzen, sondern löschen
	rec := httptest.NewRecorder()
	setSaverPassCookie(rec, httptest.NewRequest("GET", "/schoner", nil), raw, now.Add(-time.Second))
	if cs := rec.Result().Cookies(); len(cs) != 1 || cs[0].Value != "" || cs[0].MaxAge >= 0 {
		t.Errorf("abgelaufener Ausweis gesetzt: %+v", cs)
	}

	// saverPassFrom liest allein das Cookie pdh_saver
	req := httptest.NewRequest("GET", "/schoner", nil)
	req.AddCookie(&http.Cookie{Name: saverPassCookie, Value: raw})
	if p, ok, _ := h.saverPassFrom(req); !ok || p.Device != "d1" {
		t.Fatalf("saverPassFrom: %+v ok=%v", p, ok)
	}
	for name, r := range map[string]*http.Request{
		"ohne Cookie": httptest.NewRequest("GET", "/schoner", nil),
		"als pdh_token": func() *http.Request {
			r := httptest.NewRequest("GET", "/schoner", nil)
			r.AddCookie(&http.Cookie{Name: "pdh_token", Value: raw})
			return r
		}(),
		"als Bearer": func() *http.Request {
			r := httptest.NewRequest("GET", "/schoner", nil)
			r.Header.Set("Authorization", "Bearer "+raw)
			return r
		}(),
		"als Abfrage": httptest.NewRequest("GET", "/schoner?pdh_saver="+url.QueryEscape(raw)+"&token="+url.QueryEscape(raw), nil),
		"Sitzung im Cookie": func() *http.Request {
			r := httptest.NewRequest("GET", "/schoner", nil)
			r.AddCookie(&http.Cookie{Name: saverPassCookie, Value: testSessionToken(t, saverTestSecret, "u1", "pc", nil)})
			return r
		}(),
	} {
		if p, ok, _ := h.saverPassFrom(r); ok {
			t.Errorf("saverPassFrom %s: %+v", name, p)
		}
	}
}

// Jede Stelle, die ein Token dieses Servers prüft, lehnt den Ausweis als Anmeldung ab – als Cookie
// pdh_token, als Bearer und (wo es den Weg gäbe) als Abfrage-Parameter.
func TestSaverPassRejectedByEveryChecker(t *testing.T) {
	h := &Handler{jwtSecret: saverTestSecret}
	now := time.Now()
	raw, err := h.issueSaverPass(saverPass{Device: "d1", LockUser: "u1", LockFP: strings.Repeat("a", 64),
		LockUntil: now.Add(time.Hour), Exp: now.Add(12 * time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	const rid = "01a18200-0000-7000-8000-0000000000ab"
	// eigene Quelladresse: die Fehlversuchsgrenzen (App, Terminal) treffen keine anderen Tests
	req := func(method, target, via string) *http.Request {
		r := httptest.NewRequest(method, target, nil)
		r.RemoteAddr = "203.0.113.66:4711"
		switch via {
		case "cookie":
			r.AddCookie(&http.Cookie{Name: "pdh_token", Value: raw})
		case "bearer":
			r.Header.Set("Authorization", "Bearer "+raw)
		case "query":
			q := url.Values{"token": {raw}, "access_token": {raw}, "pdh_token": {raw}, "jwt": {raw}}
			if strings.Contains(target, "?") {
				r = httptest.NewRequest(method, target+"&"+q.Encode(), nil)
			} else {
				r = httptest.NewRequest(method, target+"?"+q.Encode(), nil)
			}
			r.RemoteAddr = "203.0.113.66:4711"
		case "return":
			r.AddCookie(&http.Cookie{Name: "pdh_return_token", Value: raw})
		case "pwchange":
			r.AddCookie(&http.Cookie{Name: pwChangeCookie, Value: raw})
		case "app":
			r.Header.Set("Authorization", appAuthTokenScheme+raw)
		}
		return r
	}
	vias := []string{"cookie", "bearer", "query"}

	// 1. Sitzungsprüfung der Oberfläche
	if s := h.parseSessionToken(raw); s.problem == "" || s.sub != "" {
		t.Errorf("parseSessionToken: %+v", s)
	}
	if h.tokenDevice(raw) != "" {
		t.Error("tokenDevice nennt ein Gerät")
	}
	for _, via := range vias {
		r := req("GET", "/tickets", via)
		if sub, _, dev := h.sessionToken(r); sub != "" || dev != "" {
			t.Errorf("sessionToken (%s): %q %q", via, sub, dev)
		}
		if h.sessionUser(r) != nil || h.sessionUserID(r) != "" {
			t.Errorf("sessionUser (%s): angenommen", via)
		}
	}
	// 2. authMiddleware (alle Seiten, auch Leitstand-Fertigmeldung und Terminal). Die Wege unter /schoner stehen
	// nicht mehr in der Liste: Seit Aufgabe 7 lässt authMiddleware sie ohne Sitzung durch (saverPublicPath), sie
	// prüfen selbst – Daten nur mit dem Ausweis im Cookie pdh_saver, nie aus pdh_token, Bearer oder Abfrage
	// (TestSaverRoutesOutsideAuth, TestSaverStartRefusals). Dass authMiddleware dabei keinen Benutzer setzt, prüft
	// der Teil 2b unten.
	for _, path := range []string{"/tickets", "/api/v1/tickets", "/terminal", "/terminal/vorgaenge", "/a/" + rid,
		"/complete/ticket/" + rid, "/complete/ticket/" + rid + "/steps/1", "/schoner/geraet", "/global/"} {
		for _, via := range vias {
			called := false
			w := httptest.NewRecorder()
			h.authMiddleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true })).ServeHTTP(w, req("GET", path, via))
			if called || w.Code == http.StatusOK {
				t.Errorf("authMiddleware %s (%s): durchgelassen, %d", path, via, w.Code)
			}
		}
	}
	// 2b. Die öffentlichen Wege unter /schoner: authMiddleware reicht sie durch, aber nie mit einem Benutzer
	for _, path := range []string{"/schoner", "/schoner/slides.json", "/schoner/start"} {
		for _, via := range vias {
			var got *users.User
			w := httptest.NewRecorder()
			h.authMiddleware(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				got, _ = r.Context().Value("user").(*users.User)
			})).ServeHTTP(w, req("GET", path, via))
			if got != nil {
				t.Errorf("authMiddleware %s (%s): Benutzer %q gesetzt", path, via, got.ID)
			}
		}
	}
	// 8. Testansicht eines Terminals: eigener Schlüssel, der Ausweis öffnet sie nie
	{
		r := req("GET", "/terminal", "")
		r.AddCookie(&http.Cookie{Name: testViewCookie, Value: raw})
		if _, _, ok := h.testViewClaims(r); ok {
			t.Error("testViewClaims: Schoner-Ausweis angenommen")
		}
	}
	// 3. Fertigmeldung am Leitstand/Terminal (Bearer mit Zweck)
	for _, via := range vias {
		r := req("POST", "/complete/ticket/"+rid, via)
		if h.boardTokenEnded(r) {
			t.Errorf("boardTokenEnded (%s): hält den Ausweis für eine abgelaufene Fertigmeldung", via)
		}
		if h.boardCompleteClaims(r) != nil || h.boardCompleteSub(r) != "" || h.boardCompleteUser(r) != nil {
			t.Errorf("boardComplete (%s): angenommen", via)
		}
		for _, p := range []string{"/api/v1/material/ticket/" + rid, "/api/v1/tickets/" + rid + "/pending-parts"} {
			r := req("GET", p, via)
			if _, _, _, ok := h.boardToken(r); ok || h.boardTokenFor(r, "ticket", rid) || h.materialToken(r, "ticket", rid, "u1") {
				t.Errorf("boardToken %s (%s): angenommen", p, via)
			}
		}
	}
	// 4. Benutzer einer Anfrage (Rechte-Sperre, Änderungshinweise, Protokoll)
	for _, p := range []string{"/tickets", "/api/v1/tickets", "/api/v1/tickets/" + rid} {
		for _, via := range vias {
			r := req("GET", p, via)
			if uid := h.requestActor(r); uid != "" {
				t.Errorf("requestActor %s (%s): %q", p, via, uid)
			}
			if uid, _ := h.webActor(r); uid != "" {
				t.Errorf("webActor %s (%s): %q", p, via, uid)
			}
			if uid, _ := h.apiActor(r); uid != "" {
				t.Errorf("apiActor %s (%s): %q", p, via, uid)
			}
			if uid, _ := h.apiTokenUser(r); uid != "" {
				t.Errorf("apiTokenUser %s (%s): %q", p, via, uid)
			}
		}
	}
	// 9. Zwei-Faktor: der Ausweis ist weder Zwischenstand der Anmeldung noch Nachweis oder Sitzung
	if _, err := h.passkeyOpen(raw, passkeyState{Use: passkeyUseLogin, Bind: "b"}); err == nil {
		t.Error("Ausweis gilt als Stand einer Passkey-Frage")
	}
	if h.appPackageTokenOK(raw) {
		t.Error("Ausweis gilt als Ladeschlüssel der App-Datei")
	}
	if h.jwtClaims(raw) != nil || h.enrolProved(raw, "u1") != "" || h.boardTokenSub(raw) != "" {
		t.Error("zwei-faktor nimmt den ausweis an")
	}
	pend := req("GET", "/login/2fa", "")
	pend.AddCookie(&http.Cookie{Name: twoFACookie, Value: raw})
	if p := h.secondStepUser(pend); p != nil {
		t.Error("zwischenstand der anmeldung nimmt den ausweis an")
	}
	// 5. Schnittstelle /api/v1: middleware.Auth – ohne und mit den Prüfungen des Betriebs
	apiPaths := []string{"/api/v1/tickets", "/api/v1/tickets/" + rid, "/api/v1/material/ticket/" + rid, "/api/v1/tickets/" + rid + "/pending-parts", "/api/v1/users/me"}
	checkAuth := func(label string) {
		for _, p := range apiPaths {
			for _, via := range vias {
				for _, method := range []string{"GET", "POST"} {
					called := false
					w := httptest.NewRecorder()
					middleware.Auth(saverTestSecret)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true })).ServeHTTP(w, req(method, p, via))
					if called || w.Code != http.StatusUnauthorized {
						t.Errorf("middleware.Auth %s %s %s (%s): %d, durchgelassen=%v", label, method, p, via, w.Code, called)
					}
				}
			}
		}
	}
	checkAuth("ohne Prüfungen")
	h.terminalRoutes(chi.NewRouter()) // meldet die Prüfungen bei middleware.Auth an – wie im Betrieb
	t.Cleanup(func() { middleware.SetAccountCheck(nil) })
	middleware.SetAccountCheck(func(*http.Request, string, int64) (string, int) { return "", 0 })
	checkAuth("mit Prüfungen")
	// Abteilungs-Filter der Schnittstelle davor: lässt nichts mit dem Ausweis durch
	for _, p := range []string{"/api/v1/tickets", "/api/v1/tickets/" + rid} {
		for _, via := range vias {
			called := false
			w := httptest.NewRecorder()
			h.APIDepartmentScope(middleware.Auth(saverTestSecret)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true }))).ServeHTTP(w, req("GET", p, via))
			if called || (w.Code != http.StatusUnauthorized && w.Code != http.StatusForbidden) {
				t.Errorf("APIDepartmentScope %s (%s): %d", p, via, w.Code)
			}
		}
	}
	// 6. „Zurück zum Systemnutzer“: der Ausweis als Rückkehr-Token wird nie zur Sitzung
	w := httptest.NewRecorder()
	h.OverrideLogoutWeb(w, req("POST", "/override/logout", "return"))
	for _, c := range w.Result().Cookies() {
		if (c.Name == "pdh_token" || c.Name == "pdh_user_id") && c.Value != "" {
			t.Errorf("OverrideLogoutWeb setzt %s=%q", c.Name, c.Value)
		}
	}
	w = httptest.NewRecorder()
	if h.pdhRestoreDeviceTo(w, req("GET", "/terminal", "return"), "/terminal") || len(w.Result().Cookies()) != 0 {
		t.Error("pdhRestoreDevice stellt aus dem Ausweis eine Gerätesitzung her")
	}
	r := req("GET", "/terminal", "return")
	r = r.WithContext(context.WithValue(r.Context(), "user", &users.User{ID: "u2", Role: users.RoleAdmin}))
	if id := h.terminalUserID(r); id != "" {
		t.Errorf("terminalUserID aus dem Ausweis: %q", id)
	}
	// 7. Passwortwechsel (zweckgebundenes Token im eigenen Cookie)
	if u, mfa, _ := h.pwChangeState(req("GET", "/login/change", "pwchange")); u != nil || mfa {
		t.Error("pwChangeState nimmt den Ausweis an")
	}
	// 8. App (/api/app/v1): nur „PDHApp pdha_…“, als Bearer oder PDHApp → 401
	for _, via := range []string{"app", "bearer", "cookie", "query"} {
		called := false
		w := httptest.NewRecorder()
		h.appAuth(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true })).ServeHTTP(w, req("GET", "/api/app/v1/me", via))
		if called || w.Code != http.StatusUnauthorized {
			t.Errorf("appAuth (%s): %d", via, w.Code)
		}
	}
	// 9. KI-Zugang (/mcp): nur „Bearer pdhmcp_…“
	for _, via := range vias {
		r := req("POST", "/mcp", via)
		if mcpBearer(r) != "" {
			t.Errorf("mcpBearer (%s): Ausweis als Schlüssel gelesen", via)
		}
		if _, _, ok := h.mcpAuth(r); ok {
			t.Errorf("mcpAuth (%s): angenommen", via)
		}
	}
	// 11. Eingang für Cloudflare-Geräte: Der Ausweis ist kein Nachweis von Cloudflare, auch nicht mit den richtigen Angaben darin
	t.Run("Cloudflare-Geräte", func(t *testing.T) {
		l := newWarpLab(t)
		l.h.jwtSecret = saverTestSecret
		if err := l.open(t); err != nil || !l.now().Open() {
			t.Fatal(err, l.now())
		}
		sign := warpSigner(t, l)
		in := func(proof string, cookie bool) bool {
			ok := false
			r := warpReq("intern.firma.de", proof)
			if cookie {
				r.AddCookie(&http.Cookie{Name: "CF_Authorization", Value: raw})
				r.AddCookie(&http.Cookie{Name: "pdh_token", Value: raw})
				r.Header.Set("Authorization", "Bearer "+raw)
			}
			l.h.WarpMiddleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { ok = true })).ServeHTTP(httptest.NewRecorder(), r)
			return ok
		}
		if !in(sign("a@firma.de", nil), false) { // Gegenprobe: Der Schlüssel ist da, abgewiesen wird wegen des Ausweises
			t.Fatal("echter Nachweis abgewiesen")
		}
		tok := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"iss": "https://firma.cloudflareaccess.com", "aud": l.now().AUD, "sub": "s1",
			"email": "a@firma.de", "type": "app", "exp": now.Add(time.Hour).Unix()})
		tok.Header["kid"] = "k1"
		own, err := tok.SignedString([]byte(saverTestSecret))
		if err != nil {
			t.Fatal(err)
		}
		for name, proof := range map[string]string{"Ausweis": raw, "mit dem Schlüssel des PDH unterschrieben": own} {
			if c, err := l.h.warpGate.verifier("firma").Verify(context.Background(), proof, l.now().AUD); !errors.Is(err, cfaccess.ErrInvalid) || c.Email != "" {
				t.Errorf("Verify, %s: %+v %v", name, c, err)
			}
			if c, err := l.h.warpGate.verifier("firma").VerifyService(context.Background(), proof, l.now().AUD); !errors.Is(err, cfaccess.ErrInvalid) || c.Service != "" {
				t.Errorf("VerifyService, %s: %+v %v", name, c, err)
			}
			if in(proof, false) {
				t.Errorf("Eingang, %s: durchgelassen", name)
			}
		}
		if in("", true) {
			t.Error("Eingang: Ausweis als Cookie oder Bearer durchgelassen")
		}
	})
	// 10. Terminal-Software (Geräte-Geheimnis als Bearer): ohne passendes Geheimnis 401
	for _, via := range vias {
		w := httptest.NewRecorder()
		if _, ok := h.terminalBearer(w, req("GET", "/api/terminal/v1/device", via)); ok || w.Code != http.StatusUnauthorized {
			t.Errorf("terminalBearer (%s): %d", via, w.Code)
		}
	}
}

// Obergrenzen des Ausweises: Laufzeit höchstens 24 h, Sperrfrist höchstens 480 min ab Ausstellung (je plus die
// Uhren-Toleranz) – auch ein mit dem Geheimnis signierter Ausweis mit längerer Laufzeit gilt nicht; der
// Aussteller stellt keinen solchen aus und kürzt die Sperrfrist.
func TestSaverPassLifetimeCap(t *testing.T) {
	h := &Handler{jwtSecret: saverTestSecret}
	now := time.Now()
	base := saverTestClaims(now)
	for _, c := range []struct {
		name string
		c    jwt.MapClaims
		ok   bool
	}{
		{"24 h", saverWith(base, "exp", now.Add(24*time.Hour).Unix()), true},
		{"24 h plus Toleranz", saverWith(base, "exp", now.Add(24*time.Hour+saverPassSkew).Unix()), true},
		{"über 24 h", saverWith(base, "exp", now.Add(24*time.Hour+saverPassSkew+time.Minute).Unix()), false},
		{"ein Jahr", saverWith(base, "exp", now.Add(365*24*time.Hour).Unix()), false},
		{"Ausstellung lange her", saverWith(base, "iat", now.Add(-25*time.Hour).Unix()), false},
		{"Sperre 480 min", saverWith(base, "exp", now.Add(9*time.Hour).Unix(), "lku", now.Add(480*time.Minute).Unix()), true},
		{"Sperre über 480 min", saverWith(base, "exp", now.Add(9*time.Hour).Unix(), "lku", now.Add(480*time.Minute+saverPassSkew+time.Minute).Unix()), false},
		{"ohne Sperre lange Laufzeit", saverWith(base, "lk", "", "lfp", "", "lku", 0, "exp", now.Add(30*time.Hour).Unix()), false},
	} {
		if _, ok := h.parseSaverPass(saverHS256(t, c.c)); ok != c.ok {
			t.Errorf("%s: angenommen=%v, want %v", c.name, ok, c.ok)
		}
	}
	fp := strings.Repeat("c", 64)
	if s, err := h.issueSaverPass(saverPass{Exp: now.Add(25 * time.Hour)}); err == nil || s != "" {
		t.Error("Ausweis über 24 h ausgestellt")
	}
	raw, err := h.issueSaverPass(saverPass{LockUser: "u1", LockFP: fp, LockUntil: now.Add(20 * time.Hour), Exp: now.Add(20 * time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	p, ok := h.parseSaverPass(raw)
	if !ok || p.LockUntil.After(now.Add(480*time.Minute+time.Second)) || p.LockUntil.Before(now.Add(479*time.Minute)) {
		t.Fatalf("Sperrfrist nicht auf 480 min gekürzt: %+v ok=%v", p, ok)
	}
}

// jwtCheckSite: so viele Aufrufe, die ein JWT prüfen, stehen in der Deklaration (n), und wo sie in
// TestSaverPassRejectedByEveryChecker abgedeckt sind (bzw. dass es der Parser des Ausweises selbst ist).
type jwtCheckSite struct {
	n       int
	covered string
}

// jwtCheckSites: alle Stellen außerhalb von Tests, die ein JWT prüfen (Datei:Deklaration, Zählung wie
// jwtCheckCalls). Eine Kette wie jwt.NewParser(…).ParseWithClaims(…) zählt zwei Aufrufe.
var jwtCheckSites = map[string]jwtCheckSite{
	"internal/web/dept_scope.go:apiTokenClaims":                     {1, "Teil 4 (apiTokenUser) und 5"},
	"internal/web/global_dashboard_complete.go:boardCompleteClaims": {1, "Teil 3"},
	"internal/web/global_dashboard_complete.go:boardTokenEnded":     {1, "Teil 3"},
	"internal/web/handler.go:tokenDevice":                           {1, "Teil 1"},
	"internal/web/handler.go:parseSessionToken":                     {1, "Teil 1 und 2"},
	"internal/web/handler.go:OverrideLogoutWeb":                     {1, "Teil 6"},
	"internal/web/password_policy.go:pwChangeState":                 {1, "Teil 7"},
	"internal/web/terminal_location.go:terminalOwnID":               {1, "Teil 6"},
	"internal/web/terminal_test_view.go:testViewClaims":             {1, "Teil 8"},
	"internal/core/cfaccess/cfaccess.go:check":                      {1, "Teil 11 (Nachweis von Cloudflare)"},
	"pkg/middleware/middleware.go:Auth":                             {1, "Teil 5"},
	"internal/web/screensaver_pass.go:parseSaverPass":               {2, "der Ausweis selbst"},
	"internal/web/app_package.go:appPackageTokenOK":                 {1, "Teil 9 (eigener Schlüssel)"},
	"internal/web/passkey.go:passkeyOpen":                           {1, "Teil 9 (eigener Schlüssel)"},
	"internal/web/twofa.go:jwtClaims":                               {1, "Teil 9"},
	"internal/web/twofa.go:boardTokenSub":                           {1, "Teil 9"},
	"internal/web/twofa_login.go:secondStepUser":                    {1, "Teil 9 (eigener Schlüssel)"},
	"internal/web/twofa_page.go:enrolProved":                        {1, "Teil 9 (eigener Schlüssel)"},
	// keine Anmeldung: liest nur die Kennung der Sitzungskette, um nach einem Rückzug zu fragen
	"internal/web/session_revoke.go:sessionChain": {2, "nimmt nichts als Anmeldung an"},
	// keine Anmeldung: liest nur sub aus dem selbst ausgestellten Token und löscht höchstens das gemerkte Cookie
	"internal/web/remember_device.go:dropForeignRemember": {2, "nimmt nichts als Anmeldung an"},
}

// jwtCheckCalls zählt in einer Datei die Aufrufe, die ein JWT prüfen (jwtName.Parse*, jwtName.NewParser,
// ParseWithClaims/ParseUnverified an einem Parser), je umgebender Deklaration: Funktionen und Methoden mit
// ihrem Namen, Variablen und Konstanten auf Paketebene (samt Funktionsliteralen darin) als "var <Namen>",
// Typen als "type <Name>". Gezählt wird je Aufruf – eine zweite Prüfstelle in einer bekannten Funktion fällt auf.
func jwtCheckCalls(f *ast.File, jwtName string) map[string]int {
	out := map[string]int{}
	count := func(key string, root ast.Node) {
		ast.Inspect(root, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			hit := false
			if id, ok := sel.X.(*ast.Ident); ok && jwtName != "" && id.Name == jwtName &&
				(strings.HasPrefix(sel.Sel.Name, "Parse") || sel.Sel.Name == "NewParser") {
				hit = true
			}
			if sel.Sel.Name == "ParseWithClaims" || sel.Sel.Name == "ParseUnverified" {
				hit = true
			}
			if hit {
				out[key]++
			}
			return true
		})
	}
	for _, decl := range f.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			count(d.Name.Name, d)
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				switch s := spec.(type) {
				case *ast.ValueSpec:
					names := make([]string, 0, len(s.Names))
					for _, n := range s.Names {
						names = append(names, n.Name)
					}
					count("var "+strings.Join(names, ","), s)
				case *ast.TypeSpec:
					count("type "+s.Name.Name, s)
				}
			}
		}
	}
	return out
}

// Der Zähler des Wächters findet auch Prüfstellen in Funktionen auf Paketebene und zählt eine zweite Stelle
// in derselben Funktion.
func TestJWTCheckCallsCountsEverySite(t *testing.T) {
	const src = `package x

import j "github.com/golang-jwt/jwt/v5"

var lose = func(s string) { _, _ = j.Parse(s, nil) }

var a, b = j.NewParser(), 1

func eins(s string, p *j.Parser) {
	_, _ = j.Parse(s, nil)
	_, _ = p.ParseWithClaims(s, nil, nil)
}

type T struct{}

func (T) zwei(s string) { _ = func() { _, _, _ = new(j.Parser).ParseUnverified(s, nil) } }

func ohne() { _ = j.MapClaims{} }
`
	f, err := parser.ParseFile(token.NewFileSet(), "x.go", src, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	got := jwtCheckCalls(f, "j")
	want := map[string]int{"var lose": 1, "var a,b": 1, "eins": 2, "zwei": 1}
	if len(got) != len(want) {
		t.Errorf("gefunden %v, want %v", got, want)
	}
	for k, n := range want {
		if got[k] != n {
			t.Errorf("%s: %d Aufrufe, want %d (gefunden %v)", k, got[k], n, got)
		}
	}
}

// Wächter: Kommt eine neue Stelle hinzu, die ein JWT prüft (jwt.Parse, jwt.ParseWithClaims, jwt.NewParser,
// ParseWithClaims/ParseUnverified an einem Parser) – auch eine weitere in einer schon bekannten Funktion oder
// eine in einer Funktion auf Paketebene – oder eine andere JWT-Bibliothek, muss sie in
// TestSaverPassRejectedByEveryChecker aufgenommen und hier eingetragen werden – sonst könnte sie den Ausweis
// als Anmeldung annehmen.
func TestJWTCheckSitesKnown(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]int{}
	fset := token.NewFileSet()
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := d.Name()
		if d.IsDir() {
			if path != root && (strings.HasPrefix(name, ".") || name == "vendor" || name == "node_modules" || name == "testdata") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		jwtName := ""
		for _, imp := range f.Imports {
			p := strings.Trim(imp.Path.Value, `"`)
			low := strings.ToLower(p)
			if p == "github.com/golang-jwt/jwt/v5" {
				jwtName = "jwt"
				if imp.Name != nil {
					jwtName = imp.Name.Name
				}
			} else if strings.Contains(low, "jwt") || strings.Contains(low, "jose") || strings.Contains(low, "paseto") {
				t.Errorf("%s: weitere Token-Bibliothek %q – Prüfstellen in TestSaverPassRejectedByEveryChecker aufnehmen", rel, p)
			}
		}
		for k, n := range jwtCheckCalls(f, jwtName) {
			found[rel+":"+k] += n
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	var unknown, gone, more []string
	for k, n := range found {
		site, ok := jwtCheckSites[k]
		switch {
		case !ok:
			unknown = append(unknown, k)
		case n != site.n:
			more = append(more, k)
		}
	}
	for k := range jwtCheckSites {
		if found[k] == 0 {
			gone = append(gone, k)
		}
	}
	sort.Strings(unknown)
	sort.Strings(gone)
	sort.Strings(more)
	for _, k := range unknown {
		t.Errorf("neue Stelle prüft ein JWT: %s (%d Aufrufe) – in TestSaverPassRejectedByEveryChecker aufnehmen (der Schoner-Ausweis darf dort nicht als Anmeldung gelten) und in jwtCheckSites eintragen", k, found[k])
	}
	for _, k := range more {
		t.Errorf("%s prüft jetzt %d-mal ein JWT (bekannt: %d) – die geänderte Stelle in TestSaverPassRejectedByEveryChecker abdecken und die Zahl in jwtCheckSites anpassen", k, found[k], jwtCheckSites[k].n)
	}
	for _, k := range gone {
		t.Errorf("Stelle %s prüft kein JWT mehr – aus jwtCheckSites entfernen", k)
	}
}
