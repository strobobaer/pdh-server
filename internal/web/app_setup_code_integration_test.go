//go:build integration

// PDH-App per QR-Code einrichten (app_setup_code.go).
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run TestAppSetupCode ./internal/web/
package web

import (
	"bytes"
	"crypto/ecdsa"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
)

type appSetupEnv struct {
	*appAdmEnv
	web, api http.Handler
	n        int
}

func newAppSetupEnv(t *testing.T) *appSetupEnv {
	e := newAppAdmEnv(t)
	if _, menu := e.h.appInstallState(e.ctx); menu || e.h.appSelfSetupOn(e.ctx) {
		t.Error("Einrichten per QR-Code muss ab Werk aus sein")
	}
	e.setting(keyAppSelfSetup, "1")
	w := chi.NewRouter()
	w.Post("/app/install/code", e.h.AppSetupCodeWeb)
	w.Get("/app/install/code/{id}", e.h.AppSetupCodeStatusWeb)
	a := chi.NewRouter()
	a.Post("/api/app/v1/setup", e.h.AppSetupAPI)
	return &appSetupEnv{appAdmEnv: e, web: w, api: a}
}

// code stellt einen Code aus; den Klartext kennt nur der QR-Code, deshalb setzt der Test einen bekannten Hash.
func (e *appSetupEnv) code(u *users.User, plain string) string {
	e.t.Helper()
	rec := httptest.NewRecorder()
	e.web.ServeHTTP(rec, withUser(httptest.NewRequest("POST", "/app/install/code", nil), u))
	var m struct{ ID, QR string }
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &m) != nil || !strings.HasPrefix(m.QR, "<svg") || m.ID == "" {
		e.t.Fatalf("code ausstellen: %d %.200s", rec.Code, rec.Body.String())
	}
	e.exec(`UPDATE app_setup_codes SET code_sha256 = $2 WHERE id = $1::uuid`, m.ID, hashAppToken(plain))
	return m.ID
}

func (e *appSetupEnv) plain(s string) string {
	return (s + e.sfx + strings.Repeat("x", 32))[:32]
}

func (e *appSetupEnv) state(u *users.User, id string) string {
	rec := httptest.NewRecorder()
	e.web.ServeHTTP(rec, withUser(httptest.NewRequest("GET", "/app/install/code/"+id, nil), u))
	var m struct{ Status string }
	_ = json.Unmarshal(rec.Body.Bytes(), &m)
	return m.Status
}

func (e *appSetupEnv) redeem(ip, code, pub string, k *ecdsa.PrivateKey) *httptest.ResponseRecorder {
	e.n++
	return e.redeemN(ip, code, pub, k, e.n)
}

func (e *appSetupEnv) redeemN(ip, code, pub string, k *ecdsa.PrivateKey, n int) *httptest.ResponseRecorder {
	b, _ := json.Marshal(map[string]string{"code": code, "device_label": "iPhone " + e.sfx, "platform": "ios", "app_version": "1.7.0", "public_key": pub})
	req := appSignedRequest(e.t, k, "POST", "/api/app/v1/setup", b, time.Now(), e.nonce("setup"+strconv.Itoa(n)))
	req.Body = io.NopCloser(bytes.NewReader(b))
	req.RemoteAddr = ip
	rec := httptest.NewRecorder()
	e.api.ServeHTTP(rec, req)
	return rec
}

func errCode(rec *httptest.ResponseRecorder) string {
	var m struct{ Code string }
	_ = json.Unmarshal(rec.Body.Bytes(), &m)
	return m.Code
}

func TestAppSetupCode(t *testing.T) {
	e := newAppSetupEnv(t)
	u := e.au("qr", "manager", e.dept("QR"))
	other := e.au("qr2", "worker", "")
	e.warm()

	t.Run("einrichten und Zugang holen", func(t *testing.T) {
		ip, c := e.nextIP(), e.plain("a")
		id := e.code(u, c)
		if s := e.state(u, id); s != "open" {
			t.Errorf("stand vorher: %q", s)
		}
		if s := e.state(other, id); s != "expired" {
			t.Errorf("fremder Code sichtbar: %q", s)
		}
		k, pub := appTestKey(t)
		rec := e.redeem(ip, c, pub, k)
		m := decodeAppReq(t, rec)
		if rec.Code != 200 || m.Status != "approved" || m.RequestID == "" {
			t.Fatalf("einlösen: %d %s", rec.Code, rec.Body.String())
		}
		if s := e.state(u, id); s != "used" {
			t.Errorf("stand danach: %q", s)
		}
		// verlorene Antwort: dasselbe Telefon bekommt sie noch einmal, ein anderes nicht
		if r2 := decodeAppReq(t, e.redeem(ip, c, pub, k)); r2.RequestID != m.RequestID {
			t.Errorf("wiederholung: %+v", r2)
		}
		k2, pub2 := appTestKey(t)
		if rec := e.redeem(ip, c, pub2, k2); rec.Code != 422 || errCode(rec) != "app_setup_invalid" {
			t.Errorf("zweites Telefon: %d %s", rec.Code, rec.Body.String())
		}
		tok := decodeAppReq(t, e.get(ip, m.RequestID, k, e.nonce("hol")))
		if tok.Token == "" {
			t.Fatal("kein Token")
		}
		req := appSignedRequest(t, k, "GET", "/api/app/v1/me", nil, time.Now(), e.nonce("me"))
		req.Header.Set("Authorization", appAuthTokenScheme+tok.Token)
		req.Header.Set("X-PDH-App-Version", "1.7.0")
		me := httptest.NewRecorder()
		e.adm.ServeHTTP(me, req)
		if me.Code != 200 || !strings.Contains(me.Body.String(), u.ID) || !strings.Contains(me.Body.String(), `"may_create":true`) {
			t.Errorf("/me: %d %s", me.Code, me.Body.String())
		}
		if n := e.count(`SELECT count(*) FROM record_history WHERE ref_id = $1::uuid AND action = 'app_device_approved'`, u.ID); n != 1 {
			t.Errorf("Verlauf: %d", n)
		}
		// gesperrtes Gerät: keine Wiederholung, derselbe Schlüssel auch mit neuem Code nicht, der Code bleibt aber gültig
		e.exec(`UPDATE app_devices SET revoked_at = now() WHERE request_id = $1::uuid`, m.RequestID)
		if rec := e.redeem(ip, c, pub, k); rec.Code != 422 {
			t.Errorf("gesperrt: %d", rec.Code)
		}
		c2 := e.plain("b")
		e.code(u, c2)
		if rec := e.redeem(ip, c2, pub, k); rec.Code != 409 || errCode(rec) != "app_conflict" {
			t.Errorf("bekannter Schlüssel: %d %s", rec.Code, rec.Body.String())
		}
		if rec := e.redeem(ip, c2, pub2, k2); rec.Code != 200 {
			t.Errorf("neuer Schlüssel: %d %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("abgelaufen, ersetzt, beendet, ohne Recht, ausgeschaltet", func(t *testing.T) {
		ip := e.nextIP()
		k, pub := appTestKey(t)
		want := func(name, c string, status int, code string) {
			t.Helper()
			if rec := e.redeem(ip, c, pub, k); rec.Code != status || errCode(rec) != code {
				t.Errorf("%s: %d %s", name, rec.Code, rec.Body.String())
			}
		}
		c := e.plain("c")
		id := e.code(u, c)
		e.exec(`UPDATE app_setup_codes SET expires_at = now() - interval '1 second' WHERE id = $1::uuid`, id)
		want("abgelaufen", c, 422, "app_setup_invalid")
		c = e.plain("d")
		e.code(u, c)
		e.code(u, e.plain("e")) // ersetzt den offenen
		want("ersetzt", c, 422, "app_setup_invalid")
		c = e.plain("f")
		e.code(u, c)
		e.exec(endSessionsSQL, u.ID)
		want("Anmeldungen beendet", c, 422, "app_setup_invalid")
		e.exec(`UPDATE users SET tokens_valid_after = NULL WHERE id = $1::uuid`, u.ID)
		c = e.plain("g")
		e.code(u, c)
		tx, err := e.pool.Begin(e.ctx)
		e.must(err)
		_, err = endAppDevices(e.ctx, tx, u.ID, u.ID)
		e.must(err)
		e.must(tx.Commit(e.ctx))
		want("alle Apps abgemeldet", c, 422, "app_setup_invalid")

		c = e.plain("h")
		e.code(u, c)
		e.grant(u.ID, permAppUse, "", false)
		e.warm()
		want("ohne app.use", c, 403, "app_no_permission")
		rec := httptest.NewRecorder()
		e.web.ServeHTTP(rec, withUser(httptest.NewRequest("POST", "/app/install/code", nil), u))
		if rec.Code != 403 {
			t.Errorf("Code ohne app.use: %d", rec.Code)
		}
		e.exec(`DELETE FROM user_permissions WHERE user_id = $1::uuid`, u.ID)
		e.warm()

		e.setting(keyAppSelfSetup, "0")
		want("ausgeschaltet", c, 403, "app_setup_off")
		rec = httptest.NewRecorder()
		e.web.ServeHTTP(rec, withUser(httptest.NewRequest("POST", "/app/install/code", nil), u))
		if rec.Code != 403 {
			t.Errorf("Code trotz Schalter: %d", rec.Code)
		}
		if b := e.do("GET", "/app/install", u, nil).Body.String(); strings.Contains(b, `id="app-pair"`) {
			t.Error("Karte trotz Schalter")
		}
		e.setting(keyAppSelfSetup, "1")
		if b := e.do("GET", "/app/install", u, nil).Body.String(); !strings.Contains(b, `id="app-pair"`) || !strings.Contains(b, `href="/app/install" class="menu-item"`) {
			t.Error("Karte oder Menüpunkt fehlt")
		}
		e.exec(`UPDATE users SET active = false WHERE id = $1::uuid`, u.ID)
		want("deaktiviert", c, 422, "app_setup_invalid")
		e.exec(`UPDATE users SET active = true WHERE id = $1::uuid`, u.ID)
	})

	t.Run("falsche Signatur und Raten", func(t *testing.T) {
		ip, c := e.nextIP(), e.plain("i")
		e.code(u, c)
		k, pub := appTestKey(t)
		foreign, _ := appTestKey(t)
		if rec := e.redeem(ip, c, pub, foreign); rec.Code != 401 {
			t.Errorf("fremde Signatur: %d", rec.Code)
		}
		for range 10 {
			e.redeem(ip, e.plain("falsch"), pub, k)
		}
		if rec := e.redeem(ip, c, pub, k); rec.Code != 429 {
			t.Errorf("nach zehn Fehlversuchen: %d", rec.Code)
		}
	})

	t.Run("offene Anfrage desselben Telefons wird erledigt", func(t *testing.T) {
		rq := e.request("")
		c := e.plain("j")
		e.code(u, c)
		pub := e.id(`SELECT public_key FROM app_requests WHERE id = $1::uuid`, rq.ID)
		if m := decodeAppReq(t, e.redeem(rq.IP, c, pub, rq.Key)); m.RequestID != rq.ID {
			t.Errorf("andere Anfrage: %+v", m)
		}
		if s := e.id(`SELECT status::text FROM tickets WHERE id = $1::uuid`, rq.Ticket); s != "closed" {
			t.Errorf("Ticket: %s", s)
		}
	})

	t.Run("zwei Telefone gleichzeitig: nur eines gewinnt", func(t *testing.T) {
		c := e.plain("k")
		e.code(u, c)
		var wg sync.WaitGroup
		codes := make([]int, 4)
		for i := range codes {
			k, pub := appTestKey(t)
			ip := e.nextIP()
			wg.Add(1)
			go func() { defer wg.Done(); codes[i] = e.redeemN(ip, c, pub, k, 100+i).Code }()
		}
		wg.Wait()
		ok := 0
		for _, s := range codes {
			if s == 200 {
				ok++
			}
		}
		if ok != 1 {
			t.Errorf("erfolgreich: %d %v", ok, codes)
		}
	})

	t.Run("Einstellung speichern", func(t *testing.T) {
		admin := e.au("qradm", "admin", "")
		e.warm()
		f := url.Values{"addresses": {""}, "allow_previous": {"1"}, "latest_android": {""}, "latest_ios": {""}, "store_android": {""}, "store_ios": {""}, "self_setup": {"0"}}
		if rec := e.do("POST", "/app/settings", admin, f); rec.Code != 303 || e.h.appSelfSetupOn(e.ctx) {
			t.Errorf("ausschalten: %d", rec.Code)
		}
		f.Set("self_setup", "1")
		if rec := e.do("POST", "/app/settings", admin, f); rec.Code != 303 || !e.h.appSelfSetupOn(e.ctx) {
			t.Errorf("einschalten: %d", rec.Code)
		}
	})
}
