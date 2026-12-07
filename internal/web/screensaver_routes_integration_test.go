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
)

// saverLogin: Sitzung wie nach dem Anmelden (Token aus 0.82.112).
func (e *atEnv) saverLogin(h *Handler, uid string) string {
	u, err := h.users.GetByID(e.ctx, uid)
	e.must(err)
	tok, err := h.issueSession(u, "pwd", requestOrigin{})
	e.must(err)
	return tok
}

// saverHTTP: Anfrage aus dem Firmennetz (saverReq gibt es schon in screensaver_settings_test.go).
func saverHTTP(method, path, body string, cookies ...*http.Cookie) *http.Request {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.RemoteAddr = "10.20.30.5:5000" // innen
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	for _, c := range cookies {
		r.AddCookie(c)
	}
	return r
}

func cookieOf(w *httptest.ResponseRecorder, name string) *http.Cookie {
	for _, c := range w.Result().Cookies() {
		if c.Name == name {
			return c
		}
	}
	return nil
}

func TestSaverStartRevokesAndIssuesPass(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	e.setting("screensaver.on", "true")
	uid := e.user("ssStart", "viewer", false)
	tok := e.saverLogin(h, uid)
	w := httptest.NewRecorder()
	h.SaverStart(w, saverHTTP("POST", "/schoner/start", `{"gesperrt":true}`, &http.Cookie{Name: "pdh_token", Value: tok}))
	if w.Code != http.StatusOK {
		t.Fatalf("start: %d %s", w.Code, w.Body)
	}
	if c := cookieOf(w, "pdh_token"); c == nil || c.MaxAge >= 0 {
		t.Fatal("pdh_token nicht gelöscht")
	}
	pc := cookieOf(w, "pdh_saver")
	if pc == nil {
		t.Fatal("kein Ausweis")
	}
	p, ok, _ := h.saverPassFrom(saverHTTP("GET", "/schoner", "", pc))
	if !ok || p.LockUser != uid || p.LockFP != tokenFingerprint(tok) || !p.Locked(time.Now()) {
		t.Fatalf("Ausweis: %+v", p)
	}
	// Laufzeit und Sperrfrist aus der Firmeneinstellung (Vorgaben 12 h und 60 min)
	if d := time.Until(p.Exp); d < 11*time.Hour+50*time.Minute || d > 12*time.Hour {
		t.Errorf("Laufzeit des Ausweises: %v", d)
	}
	if d := time.Until(p.LockUntil); d < 55*time.Minute || d > time.Hour {
		t.Errorf("Sperrfrist: %v", d)
	}
	// Das alte Token gilt nicht mehr
	r := saverHTTP("GET", "/tickets", "", &http.Cookie{Name: "pdh_token", Value: tok})
	if h.sessionUser(r) != nil {
		t.Fatal("Token nach dem Start noch gültig")
	}
	// Ohne JSON (Formular einer fremden Seite) → 415
	w = httptest.NewRecorder()
	r = saverHTTP("POST", "/schoner/start", "", &http.Cookie{Name: "pdh_token", Value: e.saverLogin(h, uid)})
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	h.SaverStart(w, r)
	if w.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("Formular-Start: %d, want 415", w.Code)
	}
	// Systembenutzer → 403; ausgeschaltet → 409
	sys := e.user("ssSys", "terminal", true)
	w = httptest.NewRecorder()
	h.SaverStart(w, saverHTTP("POST", "/schoner/start", `{}`, &http.Cookie{Name: "pdh_token", Value: e.saverLogin(h, sys)}))
	if w.Code != http.StatusForbidden {
		t.Fatalf("Systembenutzer: %d, want 403", w.Code)
	}
	e.setting("screensaver.on", "false")
	h.saverCache.clear()
	w = httptest.NewRecorder()
	h.SaverStart(w, saverHTTP("POST", "/schoner/start", `{}`, &http.Cookie{Name: "pdh_token", Value: e.saverLogin(h, uid)}))
	if w.Code != http.StatusConflict {
		t.Fatalf("ausgeschaltet: %d, want 409", w.Code)
	}
}

func TestSaverStartTwiceKeepsLock(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	e.setting("screensaver.on", "true")
	uid := e.user("ssTwice", "viewer", false)
	tok := e.saverLogin(h, uid)
	w := httptest.NewRecorder()
	h.SaverStart(w, saverHTTP("POST", "/schoner/start", `{"gesperrt":true}`, &http.Cookie{Name: "pdh_token", Value: tok}))
	pass := cookieOf(w, "pdh_saver")
	// Zweites Fenster schickt das (schon zurückgezogene) Token und den Ausweis, will „abmelden“
	w2 := httptest.NewRecorder()
	h.SaverStart(w2, saverHTTP("POST", "/schoner/start", `{"gesperrt":false}`, &http.Cookie{Name: "pdh_token", Value: tok}, pass))
	if w2.Code != http.StatusOK || !strings.Contains(w2.Body.String(), `"gesperrt":true`) {
		t.Fatalf("zweiter Start: %d %s, want 200 gesperrt", w2.Code, w2.Body)
	}
	if c := cookieOf(w2, "pdh_saver"); c == nil || c.Value != pass.Value {
		t.Fatal("zweiter Start liefert einen anderen Ausweis")
	}
	if cookieOf(w2, "pdh_token") != nil {
		t.Fatal("zweiter Start hat das Sitzungs-Cookie berührt")
	}
}

// Kurzsitzungen (Rückkehr-Token, Leitstand-Besuch) und Gerätesitzungen starten keinen Schoner – 403, die Sitzung bleibt.
func TestSaverStartRefusesSpecialSessions(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	e.setting("screensaver.on", "true")
	uid := e.user("ssSpecial", "viewer", false)
	for name, extra := range map[string]*http.Cookie{
		"Kurzsitzung am Terminal":  {Name: "pdh_return_token", Value: "x"},
		"Besuch aus dem Leitstand": {Name: boardVisitCookie, Value: "1"},
	} {
		tok := e.saverLogin(h, uid)
		w := httptest.NewRecorder()
		h.SaverStart(w, saverHTTP("POST", "/schoner/start", `{"gesperrt":true}`, &http.Cookie{Name: "pdh_token", Value: tok}, extra))
		if w.Code != http.StatusForbidden || len(w.Result().Cookies()) != 0 {
			t.Errorf("%s: %d, Cookies %d", name, w.Code, len(w.Result().Cookies()))
		}
		if h.sessionUser(saverHTTP("GET", "/tickets", "", &http.Cookie{Name: "pdh_token", Value: tok})) == nil {
			t.Errorf("%s: Sitzung zurückgezogen", name)
		}
	}
	// ungültiges JSON → 400, Sitzung bleibt
	tok := e.saverLogin(h, uid)
	w := httptest.NewRecorder()
	h.SaverStart(w, saverHTTP("POST", "/schoner/start", `{"gesperrt":`, &http.Cookie{Name: "pdh_token", Value: tok}))
	if w.Code != http.StatusBadRequest || len(w.Result().Cookies()) != 0 {
		t.Errorf("ungültiges JSON: %d", w.Code)
	}
	if h.sessionUser(saverHTTP("GET", "/tickets", "", &http.Cookie{Name: "pdh_token", Value: tok})) == nil {
		t.Error("ungültiges JSON: Sitzung zurückgezogen")
	}
}

func TestSaverSlidesJSONNeedsPassNoCookie(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	e.setting("screensaver.on", "true")
	txt := e.saverSlide(slideKindText, true, "")
	w := httptest.NewRecorder()
	h.SaverSlidesJSON(w, saverHTTP("GET", "/schoner/slides.json", ""))
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("ohne Ausweis: %d, want 401", w.Code)
	}
	raw, _ := h.issueSaverPass(saverPass{Exp: time.Now().Add(time.Hour)})
	w = httptest.NewRecorder()
	h.SaverSlidesJSON(w, saverHTTP("GET", "/schoner/slides.json", "", &http.Cookie{Name: "pdh_saver", Value: raw}))
	if w.Code != http.StatusOK || len(w.Result().Cookies()) != 0 || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("ETag") == "" {
		t.Fatalf("slides.json: %d Cookies=%d CC=%q", w.Code, len(w.Result().Cookies()), w.Header().Get("Cache-Control"))
	}
	if !strings.Contains(w.Body.String(), txt) {
		t.Fatal("freigegebene Textfolie fehlt")
	}
	// Gleicher Inhalt → 304
	r := saverHTTP("GET", "/schoner/slides.json", "", &http.Cookie{Name: "pdh_saver", Value: raw})
	r.Header.Set("If-None-Match", w.Header().Get("ETag"))
	w2 := httptest.NewRecorder()
	h.SaverSlidesJSON(w2, r)
	if w2.Code != http.StatusNotModified {
		t.Fatalf("ETag: %d, want 304", w2.Code)
	}
	// Bild einer nicht freigegebenen Folie → 404
	nf := e.saverSlide(slideKindImage, false, "")
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("id", nf)
	r = saverHTTP("GET", "/schoner/slides/"+nf+"/image", "", &http.Cookie{Name: "pdh_saver", Value: raw})
	w3 := httptest.NewRecorder()
	h.SaverSlideImage(w3, r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx)))
	if w3.Code != http.StatusNotFound {
		t.Fatalf("Bild nicht freigegeben: %d, want 404", w3.Code)
	}
}

// Eine Änderung an den Folien leert den Zwischenspeicher sofort (saverSlidesChanged), ohne sie gilt er 60 s.
func TestSaverSlidesJSONCacheCleared(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	e.setting("screensaver.on", "true")
	raw, _ := h.issueSaverPass(saverPass{Exp: time.Now().Add(time.Hour)})
	get := func() string {
		w := httptest.NewRecorder()
		h.SaverSlidesJSON(w, saverHTTP("GET", "/schoner/slides.json", "", &http.Cookie{Name: "pdh_saver", Value: raw}))
		if w.Code != http.StatusOK {
			t.Fatalf("slides.json: %d", w.Code)
		}
		return w.Body.String()
	}
	get() // Zwischenspeicher füllen
	neu := e.saverSlide(slideKindText, true, "")
	if strings.Contains(get(), neu) {
		t.Fatal("Zwischenspeicher nicht genutzt (Folie ohne Meldung sofort sichtbar)")
	}
	h.saverSlidesChanged()
	if !strings.Contains(get(), neu) {
		t.Fatal("nach saverSlidesChanged fehlt die neue Folie")
	}
	// Freigabe zurückgenommen und gemeldet → weg
	e.exec(`UPDATE terminal_slides SET screensaver_release = false WHERE id = $1::uuid`, neu)
	h.notifySlideTerminals()
	if strings.Contains(get(), neu) {
		t.Fatal("zurückgenommene Folie noch im Schoner")
	}
}

// Bilder nur für aktive, freigegebene Bildfolien, nur mit Ausweis, ohne Cookie; die Freigabe wird bei jedem Abruf geprüft.
func TestSaverSlideImageReleasedOnly(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	e.setting("screensaver.on", "true")
	png := []byte("\x89PNG\r\n\x1a\nschoner-" + e.sfx)
	frei := e.saverSlide(slideKindImage, true, "")
	nicht := e.saverSlide(slideKindImage, false, "")
	text := e.saverSlide(slideKindText, true, "")
	aus := e.saverSlide(slideKindImage, true, "")
	for _, id := range []string{frei, nicht, text, aus} {
		e.exec(`UPDATE terminal_slides SET image = $2, image_type = 'image/png' WHERE id = $1::uuid`, id, png)
	}
	e.exec(`UPDATE terminal_slides SET active = false WHERE id = $1::uuid`, aus)
	raw, _ := h.issueSaverPass(saverPass{Exp: time.Now().Add(time.Hour)})
	pass := &http.Cookie{Name: "pdh_saver", Value: raw}
	get := func(id string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("id", id)
		r := saverHTTP("GET", "/schoner/slides/"+url.PathEscape(id)+"/image", "", cookies...)
		w := httptest.NewRecorder()
		h.SaverSlideImage(w, r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx)))
		return w
	}
	if w := get(frei); w.Code != http.StatusUnauthorized {
		t.Fatalf("ohne Ausweis: %d, want 401", w.Code)
	}
	if w := get(frei, &http.Cookie{Name: "pdh_token", Value: raw}); w.Code != http.StatusUnauthorized {
		t.Fatalf("Ausweis als pdh_token: %d, want 401", w.Code)
	}
	w := get(frei, pass)
	if w.Code != http.StatusOK || w.Body.String() != string(png) || len(w.Result().Cookies()) != 0 ||
		w.Header().Get("Content-Type") != "image/png" || !strings.Contains(w.Header().Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("freigegebenes Bild: %d %q Cookies=%d", w.Code, w.Header().Get("Content-Type"), len(w.Result().Cookies()))
	}
	for name, id := range map[string]string{"nicht freigegeben": nicht, "Textfolie": text, "inaktiv": aus,
		"unbekannt": "01a18200-0000-7000-8000-0000000000ff", "keine Kennung": "x' OR '1'='1"} {
		if w := get(id, pass); w.Code != http.StatusNotFound {
			t.Errorf("%s: %d, want 404", name, w.Code)
		}
	}
	// Freigabe zurückgenommen → sofort 404 (kein Zwischenspeicher für Bilder)
	e.exec(`UPDATE terminal_slides SET screensaver_release = false WHERE id = $1::uuid`, frei)
	if w := get(frei, pass); w.Code != http.StatusNotFound {
		t.Fatalf("nach Rücknahme: %d, want 404", w.Code)
	}
	// ausgeschaltet → 404
	e.exec(`UPDATE terminal_slides SET screensaver_release = true WHERE id = $1::uuid`, frei)
	e.setting("screensaver.on", "false")
	h.saverCache.clear()
	if w := get(frei, pass); w.Code != http.StatusNotFound {
		t.Fatalf("ausgeschaltet: %d, want 404", w.Code)
	}
}

// Das Geräte-Cookie wählt das Profil (nur mit richtigem Geheimnis); Daten der Abteilung nur von innen;
// „zuletzt gesehen“ höchstens alle 10 min und nie am Spiegel.
func TestSaverDeviceProfileAndZone(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	e.setting("screensaver.on", "true")
	admin := e.user("sdAdm", "admin", false)
	d := e.dept("SDDept")
	infra := e.infra("SDAnlage", d, "")
	title := "SD-Störung " + e.sfx
	e.id(`INSERT INTO faults (title, status, infrastructure_id, created_by) VALUES ($1, 'detected', $2::uuid, $3::uuid) RETURNING id::text`, title, infra, admin)
	p, err := h.createSaverProfile(e.ctx, "SD "+e.sfx, d, admin)
	e.must(err)
	e.saverCleanup(p)
	e.warm()
	e.saverSlide(slideKindVorgaenge, true, infra)
	secret := "geheim" + e.sfx + "0123456789abcdef"
	dev := e.id(`INSERT INTO screensaver_devices (profile_id, name, secret_hash) VALUES ($1::uuid, $2, $3) RETURNING id::text`,
		p.ID, "PC "+e.sfx, saverDeviceHash(secret))
	devCookie := &http.Cookie{Name: saverDeviceCookie, Value: dev + "." + secret}
	def, err := h.defaultSaverProfile(e.ctx)
	e.must(err)

	got, gotDev := h.saverProfileFor(saverHTTP("GET", "/schoner", "", devCookie))
	if got.ID != p.ID || gotDev != dev {
		t.Fatalf("Gerät: Profil %q Gerät %q, want %q %q", got.ID, gotDev, p.ID, dev)
	}
	seen := func() time.Time {
		var at time.Time
		e.must(e.pool.QueryRow(e.ctx, `SELECT COALESCE(last_seen_at, 'epoch') FROM screensaver_devices WHERE id = $1::uuid`, dev).Scan(&at))
		return at
	}
	if time.Since(seen()) > time.Minute {
		t.Fatal("zuletzt gesehen nicht geschrieben")
	}
	for name, v := range map[string]string{"falsches Geheimnis": dev + ".falsch0123456789abcdef", "ohne Geheimnis": dev,
		"fremde Kennung": "01a18200-0000-7000-8000-0000000000ee." + secret, "Unsinn": "a.b.c"} {
		got, gotDev := h.saverProfileFor(saverHTTP("GET", "/schoner", "", &http.Cookie{Name: saverDeviceCookie, Value: v}))
		if got.ID != def.ID || gotDev != "" {
			t.Errorf("%s: Profil %q Gerät %q, want Vorgabe", name, got.ID, gotDev)
		}
	}
	// höchstens alle 10 min
	e.exec(`UPDATE screensaver_devices SET last_seen_at = now() - interval '5 minutes' WHERE id = $1::uuid`, dev)
	before := seen()
	h.saverProfileFor(saverHTTP("GET", "/schoner", "", devCookie))
	if !seen().Equal(before) {
		t.Error("zuletzt gesehen nach 5 min erneut geschrieben")
	}
	// am Spiegel nie
	e.exec(`UPDATE screensaver_devices SET last_seen_at = now() - interval '1 hour' WHERE id = $1::uuid`, dev)
	before = seen()
	h.mirror = MirrorInfo{On: true}
	h.saverProfileFor(saverHTTP("GET", "/schoner", "", devCookie))
	h.mirror = MirrorInfo{}
	if !seen().Equal(before) {
		t.Error("zuletzt gesehen am Spiegel geschrieben")
	}

	// Start mit Geräte-Cookie: der Ausweis nennt das Gerät
	uid := e.user("sdUser", "viewer", false)
	w := httptest.NewRecorder()
	h.SaverStart(w, saverHTTP("POST", "/schoner/start", `{"gesperrt":false}`, &http.Cookie{Name: "pdh_token", Value: e.saverLogin(h, uid)}, devCookie))
	pc := cookieOf(w, "pdh_saver")
	if w.Code != http.StatusOK || pc == nil {
		t.Fatalf("start: %d %s", w.Code, w.Body)
	}
	pass, ok := h.parseSaverPass(pc.Value)
	if !ok || pass.Device != dev || pass.LockUser != "" || pass.Locked(time.Now()) {
		t.Fatalf("Ausweis: %+v", pass)
	}
	slides := func(remote string) string {
		r := saverHTTP("GET", "/schoner/slides.json", "", pc)
		r.RemoteAddr = remote
		w := httptest.NewRecorder()
		h.SaverSlidesJSON(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("slides.json %s: %d", remote, w.Code)
		}
		return w.Body.String()
	}
	if !strings.Contains(slides("10.20.30.5:5000"), title) {
		t.Fatal("von innen: Störung der Abteilung fehlt")
	}
	if strings.Contains(slides("203.0.113.7:5000"), title) {
		t.Fatal("von außen: Abteilungsdaten gezeigt")
	}
	// Vorgabe-Ausweis (ohne Gerät) zeigt keine Daten
	rawDef, _ := h.issueSaverPass(saverPass{Exp: time.Now().Add(time.Hour)})
	r := saverHTTP("GET", "/schoner/slides.json", "", &http.Cookie{Name: "pdh_saver", Value: rawDef})
	w = httptest.NewRecorder()
	h.SaverSlidesJSON(w, r)
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), title) {
		t.Fatalf("Vorgabe: %d, Daten gezeigt=%v", w.Code, strings.Contains(w.Body.String(), title))
	}
}
