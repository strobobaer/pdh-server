//go:build integration

package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/golang-jwt/jwt/v5"

	"pdh/internal/core/users"
)

// Karten und Namensauswahl nur an erlaubten Stellen: Anmeldeseite, Öffnen aus dem Leitstand,
// Namensauswahl, Terminal (gekoppelt, nur Tailnet, gesperrt) und die Sperre je Absender.
func TestCardPaths(t *testing.T) {
	e := newATEnv(t)
	h := authDBHandler(e)
	h.users = users.NewService(users.NewRepository(e.pool), h.jwtSecret, 1) // Token mit demselben Geheimnis wie die Sitzungsprüfung
	h.tmpl = loadTestTemplates(t)
	t.Chdir("../..") // render liest web/templates relativ zum Arbeitsordner

	// Absenderadressen nur dieses Laufs (runAddrs): im Haus privat (ULA), von außen öffentlich, das
	// Kartennetz ein Teilnetz des eigenen /64. Fest bleibt nur die Tailnet-Adresse (dort wird nie gezählt).
	a := runAddrs(e)
	tailnetAddr := "100.101.1.2"
	keys := append(a.keys(), senderKeys(classifyOrigin(mustAddr(tailnetAddr), viaDirect, authNetConfig{}))...)
	keys = append(keys, senderKeys(classifyOrigin(mustAddr(strings.Trim(a.subR(1, 5), "[]")), viaDirect, authNetConfig{}))...)
	clean := func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM net_segments WHERE name LIKE 'ZZ-%'`)
		_, _ = e.pool.Exec(bg, `DELETE FROM app_settings WHERE key = $1`, keyAuthCardsTailnetOnly)
		_, _ = e.pool.Exec(bg, `DELETE FROM auth_throttle WHERE key = ANY($1)`, keys)
		h.forgetAuthNets()
	}
	clean()
	t.Cleanup(clean)

	pid := e.user("zz-kperson", "user", false)
	card := "ZZ-K1" + e.sfx
	e.exec(`UPDATE users SET department = 'Instandhaltung', first_name = 'Karl', last_name = 'Karte' WHERE id = $1::uuid`, pid)
	e.exec(`INSERT INTO user_cards (user_id, uid_hash) VALUES ($1::uuid, pdh_card_hash($2))`, pid, card)

	outside := func(path string, body string) *http.Request {
		r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		r.RemoteAddr = "127.0.0.1:5000"
		r.Header.Set("X-Forwarded-For", a.out(7))
		return r
	}
	from := func(addr, path, body string) *http.Request {
		r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		r.RemoteAddr = addr + ":5000"
		return r
	}
	form := func(r *http.Request) *http.Request {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		return r
	}
	asJSON := func(r *http.Request) *http.Request {
		r.Header.Set("Content-Type", "application/json")
		return r
	}
	hasToken := func(rec *httptest.ResponseRecorder) bool {
		for _, c := range rec.Result().Cookies() {
			if c.Name == "pdh_token" && c.Value != "" {
				return true
			}
		}
		return false
	}
	uidForm := url.Values{"uid": {card}}.Encode()
	openBody := `{"rfid_uid":"` + card + `","next":"/"}`

	// ── von außen: Anmeldeseite, Öffnen und Namensauswahl abgelehnt ──
	t.Run("aussen", func(t *testing.T) {
		rec := httptest.NewRecorder()
		h.LoginRFIDWeb(rec, form(outside("/login/rfid", uidForm)))
		if hasToken(rec) || !strings.Contains(rec.Body.String(), msgCardPlace) {
			t.Fatalf("/login/rfid: Token=%v %q", hasToken(rec), rec.Body.String())
		}
		rec = httptest.NewRecorder()
		h.GlobalDashboardOpen(rec, asJSON(outside("/global/open", openBody)))
		if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), msgCardPlace) || hasToken(rec) {
			t.Fatalf("/global/open: %d %s", rec.Code, rec.Body.String())
		}
		// Namensauswahl und Karte am Leitstand: ohne Anmeldung abgelehnt
		r := outside("/global/actions", "")
		if _, _, err := h.boardActor(r, pid, ""); err == nil || err.Error() != msgBoardPlace {
			t.Errorf("Namensauswahl von außen: %v", err)
		}
		if _, _, err := h.boardActor(r, "", card); err == nil || err.Error() != msgBoardPlace {
			t.Errorf("Karte von außen: %v", err)
		}
		// mit Anmeldung handelt die Person selbst (Instandhaltung), ganz ohne Karte oder Auswahl
		pu, err := h.userByID(e.ctx, pid)
		e.must(err)
		tok, err := h.issueSession(pu, "pwd", h.requestOrigin(r))
		e.must(err)
		r.AddCookie(&http.Cookie{Name: "pdh_token", Value: tok})
		if u, how, err := h.boardActor(r, "", ""); err != nil || u == nil || u.ID != pid || how != "Anmeldung" {
			t.Errorf("angemeldet: %v %v %v", u, how, err)
		}
		if u, how, err := h.boardActor(r, "fremd", "ZZ-NIE"); err != nil || u.ID != pid || how != "Anmeldung" {
			t.Errorf("angemeldet, Auswahl wird ignoriert: %v %v %v", u, how, err)
		}
		// Die Anmeldeseite zeigt statt des Kartenfeldes den Hinweis.
		rec = httptest.NewRecorder()
		hr := httptest.NewRequest(http.MethodGet, "/login", nil)
		hr.RemoteAddr = a.inR(5) + ":5000"
		h.LoginPage(rec, hr)
		if !strings.Contains(rec.Body.String(), `action="/login/rfid"`) {
			t.Error("im Haus fehlt das Kartenfeld")
		}
		lr := outside("/login", "")
		lr.Method = http.MethodGet
		rec = httptest.NewRecorder()
		h.LoginPage(rec, lr)
		if strings.Contains(rec.Body.String(), `action="/login/rfid"`) || !strings.Contains(rec.Body.String(), msgCardPlace) {
			t.Error("von außen: Kartenfeld da oder Hinweis fehlt")
		}
	})

	// ── im Haus (private Adresse, ohne Haken) ──
	t.Run("haus", func(t *testing.T) {
		rec := httptest.NewRecorder()
		h.LoginRFIDWeb(rec, form(from(a.inR(5), "/login/rfid", uidForm)))
		if !hasToken(rec) || rec.Code != http.StatusFound {
			t.Fatalf("/login/rfid: %d Token=%v", rec.Code, hasToken(rec))
		}
		// ohne Rückfall und ohne ausdrückliches Kartennetz: auch das Öffnen per Karte abgelehnt
		rec = httptest.NewRecorder()
		h.GlobalDashboardOpen(rec, asJSON(from(a.inR(5), "/global/open", openBody)))
		if rec.Code != http.StatusUnauthorized || hasToken(rec) || !strings.Contains(rec.Body.String(), "Kartennetzen") {
			t.Fatalf("/global/open im Haus ohne Kartennetz: %d %s", rec.Code, rec.Body.String())
		}
		h.boardPickFn = func(context.Context) bool { return true }
		defer func() { h.boardPickFn = nil }()
		rec = httptest.NewRecorder()
		h.GlobalDashboardOpen(rec, asJSON(from(a.inR(5), "/global/open", openBody)))
		var res map[string]string
		_ = json.Unmarshal(rec.Body.Bytes(), &res)
		if rec.Code != http.StatusOK || !hasToken(rec) || res["name"] != "Karl Karte" {
			t.Fatalf("/global/open: %d %s", rec.Code, rec.Body.String())
		}
		r := from(a.inR(5), "/global/actions", "")
		// Sicherheitspaket 2: „privat = Kartennetz“ und die Namensauswahl gelten am Leitstand nicht mehr
		// von selbst – nur mit dem Rückfall (security.board_pick_without_card).
		legacy := h.boardPickFn
		h.boardPickFn = nil
		if _, _, err := h.boardActor(r, pid, ""); err == nil {
			t.Error("Namensauswahl im Haus ohne Rückfall")
		}
		if _, _, err := h.boardActor(r, "", card); err == nil {
			t.Error("Karte im Haus ohne ausdrückliches Kartennetz")
		}
		h.boardPickFn = legacy
		if u, how, err := h.boardActor(r, pid, ""); err != nil || u.ID != pid || how != "Auswahl" {
			t.Errorf("Namensauswahl im Haus: %v %v %v", u, how, err)
		}
		if u, how, err := h.boardActor(r, "", card); err != nil || u.ID != pid || how != "Karte" {
			t.Errorf("Karte im Haus: %v %v %v", u, how, err)
		}
	})

	// ── Netz mit Haken „Karten erlaubt“: nur dieses Netz ──
	t.Run("kartennetz", func(t *testing.T) {
		e.exec(`INSERT INTO net_segments (name, subnet, cards_allowed) VALUES ('ZZ-Halle', $1, true)`, a.sub(1))
		h.forgetAuthNets()
		rec := httptest.NewRecorder()
		h.LoginRFIDWeb(rec, form(from(a.inR(5), "/login/rfid", uidForm)))
		if hasToken(rec) || !strings.Contains(rec.Body.String(), msgCardPlace) {
			t.Fatalf("Adresse außerhalb des Kartennetzes: Token=%v", hasToken(rec))
		}
		rec = httptest.NewRecorder()
		h.GlobalDashboardOpen(rec, asJSON(from(a.inR(5), "/global/open", openBody)))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("/global/open außerhalb des Kartennetzes: %d", rec.Code)
		}
		if _, _, err := h.boardActor(from(a.inR(5), "/global/actions", ""), pid, ""); err == nil {
			t.Error("Namensauswahl außerhalb des Kartennetzes")
		}
		rec = httptest.NewRecorder()
		h.LoginRFIDWeb(rec, form(from(a.subR(1, 5), "/login/rfid", uidForm)))
		if !hasToken(rec) {
			t.Fatal("Adresse im Kartennetz: keine Anmeldung")
		}
		if _, _, err := h.boardActor(from(a.subR(1, 5), "/global/actions", ""), pid, ""); err == nil {
			t.Error("Namensauswahl im Kartennetz ohne Rückfall")
		}
		if _, how, err := h.boardActor(from(a.subR(1, 5), "/global/actions", ""), "", card); err != nil || how != "Karte" {
			t.Errorf("Karte im Kartennetz: %v %v", how, err)
		}
		_, _ = e.pool.Exec(e.ctx, `DELETE FROM net_segments WHERE name LIKE 'ZZ-%'`)
		h.forgetAuthNets()
	})

	// ── Terminal: Geräte-Token ──
	term := e.user("zz-kterm", "user", true)
	t.Cleanup(func() { e.exec(`DELETE FROM terminal_card_sessions WHERE terminal_user_id = $1::uuid`, term) })
	secret, err := newDeviceSecret()
	e.must(err)
	dev := e.id(`INSERT INTO terminal_devices (user_id, name, secret_sha256) VALUES ($1::uuid, 'Pi', $2) RETURNING id::text`, term, hashDeviceSecret(secret))
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM terminal_devices WHERE id = $1::uuid`, dev)
		terminalDevices.forget(dev)
	})
	terminalDevices.forget(dev)
	devCookie := func(device string) *http.Cookie {
		claims := jwt.MapClaims{"sub": term, "iat": time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix()}
		if device != "" {
			claims["device"] = device
		}
		s, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(h.jwtSecret))
		e.must(err)
		return &http.Cookie{Name: "pdh_token", Value: s}
	}
	cardPost := func(addr string, hdr map[string]string, c *http.Cookie) *httptest.ResponseRecorder {
		r := chi.NewRouter()
		h.terminalRoutes(r)
		req := httptest.NewRequest(http.MethodPost, "/terminal/card", strings.NewReader(`{"uid":"`+card+`"}`))
		req.Header.Set("Content-Type", "application/json")
		if strings.HasPrefix(addr, "x:") { // von außen über den eigenen Proxy
			req.RemoteAddr = "127.0.0.1:5000"
			req.Header.Set("X-Forwarded-For", strings.TrimPrefix(addr, "x:"))
		} else {
			req.RemoteAddr = addr + ":5000"
		}
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		u, err := h.userByID(e.ctx, term)
		e.must(err)
		req = req.WithContext(context.WithValue(req.Context(), "user", u))
		req.AddCookie(c)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec
	}
	cardOK := func(rec *httptest.ResponseRecorder) bool {
		var m map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &m)
		return rec.Code == http.StatusOK && m["ok"] == true
	}

	t.Run("terminal", func(t *testing.T) {
		oldCard := cardFailLimit
		cardFailLimit = newFailLimiter(10, time.Minute)
		t.Cleanup(func() { cardFailLimit = oldCard })
		// gekoppelt: auch von außen erlaubt
		if rec := cardPost("x:"+a.out(7), nil, devCookie(dev)); !cardOK(rec) {
			t.Fatalf("gekoppelt von außen: %d %s", rec.Code, rec.Body.String())
		}
		// nur Tailnet: ein Terminal im Firmennetz mit „tailnet“-Kopfzeile zählt nicht, nur wirklich aus dem Tailnet
		e.must(h.setAppSetting(e.ctx, keyAuthCardsTailnetOnly, "1"))
		h.forgetAuthNets()
		rec := cardPost(a.subR(1, 5), map[string]string{"X-Terminal-Route": "tailnet"}, devCookie(dev))
		if cardOK(rec) || rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), msgCardPlace) {
			t.Fatalf("Nur Tailnet, Kopfzeile aus dem Firmennetz: %d %s", rec.Code, rec.Body.String())
		}
		if rec := cardPost(tailnetAddr, nil, devCookie(dev)); !cardOK(rec) {
			t.Fatalf("Nur Tailnet, wirklich aus dem Tailnet: %d %s", rec.Code, rec.Body.String())
		}
		// hinter „tailscale serve“ (Loopback mit X-Forwarded-For): der rechteste Eintrag zählt
		if rec := cardPost("x:"+tailnetAddr, nil, devCookie(dev)); !cardOK(rec) {
			t.Fatalf("Nur Tailnet, über serve vom Tailnet: %d %s", rec.Code, rec.Body.String())
		}
		spoof := "x:" + tailnetAddr + ", " + strings.Trim(a.subR(1, 5), "[]")
		if rec := cardPost(spoof, nil, devCookie(dev)); cardOK(rec) || rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), msgCardPlace) {
			t.Fatalf("Nur Tailnet, eingeschleuste Tailnet-Adresse vorn: %d %s", rec.Code, rec.Body.String())
		}
		_, _ = e.pool.Exec(e.ctx, `DELETE FROM app_settings WHERE key = $1`, keyAuthCardsTailnetOnly)
		h.forgetAuthNets()
		// gesperrtes Gerät zählt nicht als gekoppelt
		e.exec(`UPDATE terminal_devices SET revoked_at = now() WHERE id = $1::uuid`, dev)
		terminalDevices.forget(dev)
		if rec := cardPost("x:"+a.out(7), nil, devCookie(dev)); cardOK(rec) || rec.Code != http.StatusForbidden {
			t.Fatalf("gesperrtes Gerät von außen: %d %s", rec.Code, rec.Body.String())
		}
		e.exec(`UPDATE terminal_devices SET revoked_at = NULL WHERE id = $1::uuid`, dev)
		terminalDevices.forget(dev)
	})

	// ── 20 unbekannte Karten sperren den Absender, auch für die bekannte Karte ──
	t.Run("absender", func(t *testing.T) {
		for i := 0; i < 20; i++ {
			out := h.checkCard(from(a.inR(9), "/login/rfid", ""), "ZZ-NIE"+e.sfx+strings.Repeat("x", i), "rfid")
			if out.OK || out.Kind != authBad {
				t.Fatalf("Versuch %d: %+v", i+1, out)
			}
		}
		out := h.checkCard(from(a.inR(9), "/login/rfid", ""), card, "rfid")
		if out.OK || !out.Blocked() {
			t.Fatalf("21. Versuch mit bekannter Karte: %+v", out)
		}
		rec := httptest.NewRecorder()
		h.LoginRFIDWeb(rec, form(from(a.inR(9), "/login/rfid", uidForm)))
		if hasToken(rec) || !strings.Contains(rec.Body.String(), "Zu viele Fehlversuche") {
			t.Fatalf("Seite bei gesperrtem Absender: Token=%v", hasToken(rec))
		}
		// ein anderer Absender ist nicht betroffen
		if out := h.checkCard(from(a.inR(10), "/login/rfid", ""), card, "rfid"); !out.OK {
			t.Fatalf("anderer Absender: %+v", out)
		}
	})
}
