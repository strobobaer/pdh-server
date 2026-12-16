package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"pdh/internal/core/users"
)

// Die Wege unter /schoner: öffentlich nur genau diese fünf (eigene Prüfung im Handler), am Spiegel nehmen
// Start und Entsperren Schreibanfragen an (wie Anmelden/Abmelden), Gerät zuordnen braucht screensaver.assign.
func TestSaverRoutesWired(t *testing.T) {
	const id = "01a18200-0000-7000-8000-0000000000ab"
	for _, p := range []string{"/schoner", "/schoner/slides.json", "/schoner/slides/" + id + "/image", "/schoner/start", "/schoner/entsperren",
		"/schoner/pc/koppeln", "/schoner/pc/anmelden", "/schoner/pc/abmelden", "/schoner/pc/programm", "/schoner/pc/datei/ABCD-EFGH"} {
		if !saverPublicPath(p) {
			t.Errorf("saverPublicPath(%q) = false", p)
		}
	}
	for _, p := range []string{"/schoner/geraet", "/schonerx", "/schoner/", "/schoner/slides.json/x", "/schoner/start/x",
		"/schoner/slides//image", "/schoner/slides/" + id + "/image/x", "/schoner/slides/a/b/image", "/schoner/slides/" + id,
		"/schoner/x", "/Schoner", "/tickets", "/api/v1/schoner", "/schoner/geraet/x", "/schoner/pc", "/schoner/pc/",
		"/schoner/pc/x", "/schoner/pc/datei/", "/schoner/pc/datei/a/b", "/schoner/pc/koppeln/x", "/schoner/pc/ws"} {
		if saverPublicPath(p) {
			t.Errorf("saverPublicPath(%q) = true", p)
		}
	}
	for _, p := range []string{"/schoner/start", "/schoner/entsperren", "/schoner/pc/anmelden"} {
		if !mirrorAllowedWrite(p) {
			t.Errorf("mirrorAllowedWrite(%q) = false", p)
		}
	}
	for _, p := range []string{"/schoner/geraet", "/schoner", "/schoner/slides.json", "/schoner/pc/koppeln", "/schoner/pc/abmelden"} {
		if mirrorAllowedWrite(p) {
			t.Errorf("mirrorAllowedWrite(%q) = true", p)
		}
	}
	if _, perm, ref, _, ok := matchGate("POST", "/schoner/geraet"); !ok || perm != permSaverAssign || ref != "" {
		t.Errorf("matchGate POST /schoner/geraet: %v %q %q", ok, perm, ref)
	}
	for _, p := range []string{"/schoner/start", "/schoner/entsperren"} {
		if _, _, _, _, ok := matchGate("POST", p); ok {
			t.Errorf("matchGate POST %s: Regel gefunden (Start und Entsperren brauchen kein Recht)", p)
		}
	}
	want := map[string]bool{"GET /schoner": false, "POST /schoner/start": false, "POST /schoner/entsperren": false,
		"GET /schoner/slides.json": false, "GET /schoner/slides/{id}/image": false, "GET /schoner/geraet": false, "POST /schoner/geraet": false,
		"POST /schoner/pc/koppeln": false, "POST /schoner/pc/anmelden": false, "POST /schoner/pc/abmelden": false,
		"GET /schoner/pc/programm": false, "GET /schoner/pc/datei/{code}": false}
	if err := chi.Walk((&Handler{}).Routes(), func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		if _, ok := want[method+" "+route]; ok {
			want[method+" "+route] = true
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for k, found := range want {
		if !found {
			t.Errorf("Route %s fehlt", k)
		}
	}
}

// saverRouteHandler: Handler ohne Datenbank mit eingeschaltetem Schoner.
func saverRouteHandler() *Handler {
	h := &Handler{jwtSecret: saverTestSecret}
	h.saverCache.set(saverSettings{On: true, IdleMin: 10, LockMin: 60, PassHours: 12, Wake: true})
	return h
}

func saverServe(hd http.Handler, method, path, ct string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	var body *strings.Reader
	if ct != "" {
		body = strings.NewReader(`{"gesperrt":true}`)
	} else {
		body = strings.NewReader("")
	}
	r := httptest.NewRequest(method, path, body)
	r.RemoteAddr = "203.0.113.66:4711"
	if ct != "" {
		r.Header.Set("Content-Type", ct)
	}
	for _, c := range cookies {
		r.AddCookie(c)
	}
	w := httptest.NewRecorder()
	hd.ServeHTTP(w, r)
	return w
}

// Durch den ganzen Router ohne Sitzung: Die Wege unter /schoner hängen nicht an der Sitzungsprüfung (kein
// Umleiten), antworten selbst und liefern ohne gültigen Ausweis keine Daten; sie setzen nie ein Cookie.
func TestSaverRoutesOutsideAuth(t *testing.T) {
	h := saverRouteHandler()
	rt := h.Routes()
	now := time.Now()
	raw, err := h.issueSaverPass(saverPass{Exp: now.Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	const id = "01a18200-0000-7000-8000-0000000000ab"
	noCookies := func(name string, w *httptest.ResponseRecorder) {
		t.Helper()
		if n := len(w.Result().Cookies()); n != 0 {
			t.Errorf("%s: %d Cookies gesetzt", name, n)
		}
	}
	// Seite: ohne Ausweis nur der Rahmen (Uhr und Logo kommen mit Aufgabe 11), eigener Kopf
	w := saverServe(rt, "GET", "/schoner", "")
	if w.Code != http.StatusOK || w.Header().Get("Content-Security-Policy") != "frame-ancestors 'self'; frame-src 'self'" ||
		w.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("GET /schoner: %d CSP=%q CC=%q", w.Code, w.Header().Get("Content-Security-Policy"), w.Header().Get("Cache-Control"))
	}
	noCookies("GET /schoner", w)
	// Daten nur mit Ausweis im eigenen Cookie
	for name, cookies := range map[string][]*http.Cookie{
		"ohne Ausweis":        nil,
		"Ausweis als Token":   {{Name: "pdh_token", Value: raw}},
		"Sitzung als Ausweis": {{Name: saverPassCookie, Value: testSessionToken(t, saverTestSecret, "u1", "x", nil)}},
		"Unsinn":              {{Name: saverPassCookie, Value: "x.y.z"}},
	} {
		for _, p := range []string{"/schoner/slides.json", "/schoner/slides/" + id + "/image"} {
			w := saverServe(rt, "GET", p, "", cookies...)
			if w.Code != http.StatusUnauthorized {
				t.Errorf("%s %s: %d, want 401", name, p, w.Code)
			}
			noCookies(name+" "+p, w)
		}
	}
	// Start ohne Sitzung: 401, keine Cookies; mit dem Ausweis als Token ebenso
	for name, cookies := range map[string][]*http.Cookie{"ohne Sitzung": nil, "Ausweis als Token": {{Name: "pdh_token", Value: raw}}} {
		w := saverServe(rt, "POST", "/schoner/start", "application/json", cookies...)
		if w.Code != http.StatusUnauthorized {
			t.Errorf("start %s: %d, want 401", name, w.Code)
		}
		noCookies("start "+name, w)
	}
	// Entsperren ohne Ausweis: verwerfen (409), keine Cookies; der Ausweis als Token zählt nicht
	for name, cookies := range map[string][]*http.Cookie{"ohne Ausweis": nil, "Ausweis als Token": {{Name: "pdh_token", Value: raw}}} {
		w := saverServe(rt, "POST", "/schoner/entsperren", "application/json", cookies...)
		if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), `"verwerfen":true`) {
			t.Errorf("entsperren %s: %d %s, want 409 verwerfen", name, w.Code, w.Body)
		}
		noCookies("entsperren "+name, w)
	}
	// Gerät zuordnen bleibt hinter der Sitzungsprüfung
	if w := saverServe(rt, "GET", "/schoner/geraet", ""); w.Code != http.StatusFound {
		t.Errorf("GET /schoner/geraet ohne Sitzung: %d, want 302", w.Code)
	}
	// Spiegel: Start geht an den Handler (401 ohne Sitzung), Gerät zuordnen nicht (409)
	h.mirror = MirrorInfo{On: true}
	mrt := h.MirrorMiddleware(rt)
	if w := saverServe(mrt, "POST", "/schoner/start", "application/json"); w.Code != http.StatusUnauthorized {
		t.Errorf("Spiegel start: %d, want 401", w.Code)
	}
	if w := saverServe(mrt, "POST", "/schoner/geraet", "application/json"); w.Code != http.StatusConflict {
		t.Errorf("Spiegel geraet: %d, want 409", w.Code)
	}
	if w := saverServe(mrt, "GET", "/schoner/slides.json", ""); w.Code != http.StatusUnauthorized {
		t.Errorf("Spiegel slides.json: %d, want 401", w.Code)
	}
	// Windows-Programm am Spiegel: Koppeln und Abmelden 503 „spiegel“ als JSON (409 hieße dort „Code aufgebraucht“)
	for _, p := range []string{"/schoner/pc/koppeln", "/schoner/pc/abmelden"} {
		w := saverServe(mrt, "POST", p, "application/json")
		if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), `"kind":"spiegel"`) {
			t.Errorf("Spiegel %s: %d %s, want 503 spiegel", p, w.Code, w.Body)
		}
		noCookies("Spiegel "+p, w)
	}
}

// Ohne Datenbank: Ablehnungen des Windows-Programms vor jedem Datenbankzugriff – 415 ohne JSON, 400 bei fremden
// Feldern, 403 „aussen“ von außerhalb, 401 Programmdatei ohne Ausweis, 403 mit dem Ausweis eines Browsers.
func TestSaverPCRefusalsNoDB(t *testing.T) {
	h := saverRouteHandler()
	rt := h.Routes()
	post := func(path, ct, body, addr string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest("POST", path, strings.NewReader(body))
		r.RemoteAddr = addr
		if ct != "" {
			r.Header.Set("Content-Type", ct)
		}
		w := httptest.NewRecorder()
		rt.ServeHTTP(w, r)
		if n := len(w.Result().Cookies()); n != 0 {
			t.Errorf("%s: %d Cookies gesetzt", path, n)
		}
		return w
	}
	inside := "10.20.30.5:5000"
	for _, p := range []string{"/schoner/pc/koppeln", "/schoner/pc/anmelden", "/schoner/pc/abmelden"} {
		if w := post(p, "text/plain", "{}", inside); w.Code != http.StatusUnsupportedMediaType {
			t.Errorf("%s ohne JSON: %d, want 415", p, w.Code)
		}
		if w := post(p, "application/json", `{"fremd":1}`, inside); w.Code != http.StatusBadRequest {
			t.Errorf("%s fremdes Feld: %d, want 400", p, w.Code)
		}
	}
	if w := post("/schoner/pc/koppeln", "application/json", `{"code":"ABCD-EFGH-JKLM","name":"PC-1"}`, "203.0.113.66:4711"); w.Code != http.StatusForbidden ||
		!strings.Contains(w.Body.String(), `"kind":"aussen"`) {
		t.Errorf("koppeln von außen: %d %s", w.Code, w.Body)
	}
	if w := post("/schoner/pc/anmelden", "application/json", `{"secret":"x"}`, "203.0.113.66:4711"); w.Code != http.StatusForbidden ||
		!strings.Contains(w.Body.String(), `"kind":"aussen"`) {
		t.Errorf("anmelden von außen: %d %s", w.Code, w.Body)
	}
	if w := saverServe(rt, "GET", "/schoner/pc/programm", ""); w.Code != http.StatusUnauthorized {
		t.Errorf("programm ohne Ausweis: %d, want 401", w.Code)
	}
	raw, err := h.issueSaverPass(saverPass{Device: "01a18200-0000-7000-8000-0000000000ab", Exp: time.Now().Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	if w := saverServe(rt, "GET", "/schoner/pc/programm", "", &http.Cookie{Name: saverPassCookie, Value: raw}); w.Code != http.StatusForbidden {
		t.Errorf("programm mit Browser-Ausweis: %d, want 403", w.Code)
	}
	if w := saverServe(rt, "GET", "/schoner/pc/datei/ABCDEFGHJKLMNPQRSTUVWXYZ", ""); w.Code != http.StatusForbidden {
		t.Errorf("Download von außen: %d, want 403", w.Code)
	}
}

func TestSaverAllowPrefixes(t *testing.T) {
	got := saverAllowPrefixes("frame-src 'self' https://grafana.example.com https://intra.example.com:8443 http://alt.example.com https://pdh.example.com data:", "pdh.example.com:443")
	want := []string{"https://grafana.example.com", "https://intra.example.com:8443"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("saverAllowPrefixes = %v, want %v", got, want)
	}
	if got := saverAllowPrefixes("frame-src 'self'", "pdh"); len(got) != 0 {
		t.Errorf("nur self: %v", got)
	}
}

// Start ohne Datenbank: die Reihenfolge der Ablehnungen (415, 409, 401, 403) und kein Cookie bei einer Ablehnung.
func TestSaverStartRefusals(t *testing.T) {
	h := saverRouteHandler()
	h.userByIDFn = func(_ context.Context, id string) (*users.User, error) {
		return &users.User{ID: id, Role: "viewer", IsSystemUser: id == "sys"}, nil
	}
	start := func(ct string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
		t.Helper()
		w := saverServe(http.HandlerFunc(h.SaverStart), "POST", "/schoner/start", ct, cookies...)
		if w.Code != http.StatusOK && len(w.Result().Cookies()) != 0 {
			t.Errorf("Ablehnung %d setzt Cookies", w.Code)
		}
		return w
	}
	n := 0
	next := func() int { n++; return n }
	tok := func(sub string) *http.Cookie {
		return &http.Cookie{Name: "pdh_token", Value: testSessionToken(t, saverTestSecret, sub, sub+strconv.Itoa(next()), nil)}
	}
	for _, ct := range []string{"", "text/plain", "application/x-www-form-urlencoded", "multipart/form-data; boundary=x", "application/jsonp", "application/json-seq", "text/json"} {
		if w := start(ct, tok("u1")); w.Code != http.StatusUnsupportedMediaType {
			t.Errorf("Content-Type %q: %d, want 415", ct, w.Code)
		}
	}
	if w := start("application/json", tok("sys")); w.Code != http.StatusForbidden {
		t.Errorf("Systembenutzer: %d, want 403", w.Code)
	}
	if w := start("application/json", tok("u1"), &http.Cookie{Name: "pdh_return_token", Value: "x"}); w.Code != http.StatusForbidden {
		t.Errorf("Kurzsitzung: %d, want 403", w.Code)
	}
	if w := start("application/json", tok("u1"), &http.Cookie{Name: boardVisitCookie, Value: "1"}); w.Code != http.StatusForbidden {
		t.Errorf("Leitstand-Besuch: %d, want 403", w.Code)
	}
	// Kurzsitzung am Claim erkannt, auch ohne Rückkehr-Cookie (das der Browser weglassen kann)
	override := &http.Cookie{Name: "pdh_token", Value: testSessionToken(t, saverTestSecret, "u1", "ov"+strconv.Itoa(next()), map[string]any{"override": true})}
	if w := start("application/json", override); w.Code != http.StatusForbidden {
		t.Errorf("Kurzsitzung ohne Rückkehr-Cookie: %d, want 403", w.Code)
	}
	if w := start("application/json; charset=utf-8", tok("u1")); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"gesperrt":true`) {
		t.Errorf("Start: %d %s", w.Code, w.Body)
	}
	h.saverCache.set(saverSettings{On: false, IdleMin: 10, LockMin: 60, PassHours: 12})
	if w := start("application/json", tok("u1")); w.Code != http.StatusConflict {
		t.Errorf("ausgeschaltet: %d, want 409", w.Code)
	}
}

// Entsperren ohne Datenbank: die ersten Schritte der festen Reihenfolge – 415 ohne JSON, dann 409 „verwerfen“ ohne
// gültigen, gesperrten Ausweis, bei einer gültigen Sitzung und für eine unbekannte oder deaktivierte Person. Keine
// Ablehnung setzt ein Cookie, und keine kommt bis zur Prüfung des Kennworts.
func TestSaverUnlockRefusals(t *testing.T) {
	h := saverRouteHandler()
	h.userByIDFn = func(_ context.Context, id string) (*users.User, error) {
		switch id {
		case "01a18200-0000-7000-8000-0000000000a1":
			return &users.User{ID: id, Role: "viewer", Active: true}, nil
		case "01a18200-0000-7000-8000-0000000000a2":
			return &users.User{ID: id, Role: "viewer", Active: false}, nil
		case "01a18200-0000-7000-8000-0000000000a3":
			return &users.User{ID: id, Role: "terminal", Active: true, IsSystemUser: true}, nil
		}
		return nil, pgx.ErrNoRows
	}
	h.verifyFn = func(string, string) bool { t.Error("Kennwort geprüft, obwohl abgelehnt werden muss"); return false }
	now := time.Now()
	fp := strings.Repeat("d", 64)
	pass := func(p saverPass) *http.Cookie {
		t.Helper()
		raw, err := h.issueSaverPass(p)
		if err != nil {
			t.Fatal(err)
		}
		return &http.Cookie{Name: saverPassCookie, Value: raw}
	}
	locked := func(uid string) *http.Cookie {
		return pass(saverPass{LockUser: uid, LockFP: fp, LockUntil: now.Add(time.Hour), Exp: now.Add(2 * time.Hour)})
	}
	unlock := func(ct string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest("POST", "/schoner/entsperren", strings.NewReader(`{"art":"passwort","kennwort":"x"}`))
		r.RemoteAddr = "10.20.30.5:5000"
		if ct != "" {
			r.Header.Set("Content-Type", ct)
		}
		for _, c := range cookies {
			r.AddCookie(c)
		}
		w := httptest.NewRecorder()
		h.SaverUnlock(w, r)
		if n := len(w.Result().Cookies()); n != 0 {
			t.Errorf("Ablehnung %d setzt %d Cookies", w.Code, n)
		}
		return w
	}
	person := "01a18200-0000-7000-8000-0000000000a1"
	for _, ct := range []string{"", "text/plain", "application/x-www-form-urlencoded", "text/json"} {
		if w := unlock(ct, locked(person)); w.Code != http.StatusUnsupportedMediaType {
			t.Errorf("Content-Type %q: %d, want 415", ct, w.Code)
		}
	}
	discard := func(name string, w *httptest.ResponseRecorder) {
		t.Helper()
		if w.Code != http.StatusConflict || strings.TrimSpace(w.Body.String()) != `{"verwerfen":true}` {
			t.Errorf("%s: %d %s, want 409 {\"verwerfen\":true}", name, w.Code, w.Body)
		}
	}
	discard("ohne Ausweis", unlock("application/json"))
	discard("Unsinn", unlock("application/json", &http.Cookie{Name: saverPassCookie, Value: "x.y.z"}))
	discard("ohne Sperre", unlock("application/json", pass(saverPass{Exp: now.Add(time.Hour)})))
	discard("Sperrfrist vorbei", unlock("application/json", pass(saverPass{LockUser: person, LockFP: fp, LockUntil: now.Add(-time.Second), Exp: now.Add(time.Hour)})))
	discard("Ausweis als Token", unlock("application/json", &http.Cookie{Name: "pdh_token", Value: locked(person).Value}))
	session := &http.Cookie{Name: "pdh_token", Value: testSessionToken(t, saverTestSecret, person, "unlock-session", nil)}
	discard("gültige Sitzung", unlock("application/json", locked(person), session))
	discard("unbekannte Person", unlock("application/json", locked("01a18200-0000-7000-8000-0000000000a9")))
	discard("deaktivierte Person", unlock("application/json", locked("01a18200-0000-7000-8000-0000000000a2")))
	discard("Systembenutzer", unlock("application/json", locked("01a18200-0000-7000-8000-0000000000a3")))
	discard("keine Kennung", unlock("application/json", locked("u1")))
	// unlesbarer Inhalt → 400, ohne Prüfung
	r := httptest.NewRequest("POST", "/schoner/entsperren", strings.NewReader(`{"art":`))
	r.Header.Set("Content-Type", "application/json")
	r.AddCookie(locked(person))
	w := httptest.NewRecorder()
	h.SaverUnlock(w, r)
	if w.Code != http.StatusBadRequest || len(w.Result().Cookies()) != 0 {
		t.Errorf("unlesbar: %d", w.Code)
	}
	for _, body := range []string{`{"art":"pin","kennwort":"x"}`, `{"art":"karte","karte":"  "}`} {
		r := httptest.NewRequest("POST", "/schoner/entsperren", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.AddCookie(locked(person))
		w := httptest.NewRecorder()
		h.SaverUnlock(w, r)
		if w.Code != http.StatusBadRequest || len(w.Result().Cookies()) != 0 {
			t.Errorf("%s: %d, want 400", body, w.Code)
		}
	}
}

// Der Aussteller hält die Firmeneinstellung ein und begrenzt sie zusätzlich auf 24 h bzw. 480 min.
func TestSaverStartPassLimits(t *testing.T) {
	h := saverRouteHandler()
	h.userByIDFn = func(_ context.Context, id string) (*users.User, error) {
		return &users.User{ID: id, Role: "viewer"}, nil
	}
	for i, c := range []struct {
		s          saverSettings
		pass, lock time.Duration
	}{
		{saverSettings{On: true, PassHours: 2, LockMin: 30}, 2 * time.Hour, 30 * time.Minute},
		{saverSettings{On: true, PassHours: 1, LockMin: 480}, time.Hour, time.Hour}, // Sperre höchstens bis zum Ablauf
		{saverSettings{On: true, PassHours: 99, LockMin: 9999}, 24 * time.Hour, 480 * time.Minute},
		{saverSettings{On: true, PassHours: 0, LockMin: 0}, time.Hour, 5 * time.Minute},
	} {
		h.saverCache.set(c.s)
		w := saverServe(http.HandlerFunc(h.SaverStart), "POST", "/schoner/start", "application/json",
			&http.Cookie{Name: "pdh_token", Value: testSessionToken(t, saverTestSecret, "u1", "limits-"+strconv.Itoa(i), nil)})
		var raw string
		for _, ck := range w.Result().Cookies() {
			if ck.Name == saverPassCookie {
				raw = ck.Value
			}
		}
		p, ok := h.parseSaverPass(raw)
		if w.Code != http.StatusOK || !ok {
			t.Fatalf("%+v: %d ok=%v", c.s, w.Code, ok)
		}
		if d := time.Until(p.Exp); d > c.pass || d < c.pass-time.Minute {
			t.Errorf("%+v: Laufzeit %v, want %v", c.s, d, c.pass)
		}
		if d := time.Until(p.LockUntil); d > c.lock || d < c.lock-time.Minute {
			t.Errorf("%+v: Sperrfrist %v, want %v", c.s, d, c.lock)
		}
	}
}
