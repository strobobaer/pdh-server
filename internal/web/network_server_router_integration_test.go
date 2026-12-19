//go:build integration

// „Adresse bearbeiten“ über den echten Router: Sitzungs-Cookie, Sicherheitsstufe (Herkunftsprüfung), Rechte-Sperre
// und Handler wie im Programm. Der Update-Agent ist eine Attrappe (netSrvAgent); am Netz ändert nichts etwas.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run NetEditRealRouter ./internal/web/
package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

)

func TestNetEditRealRouter(t *testing.T) {
	i18nDir = filepath.Join("..", "..", "web", "i18n")
	e := newSREnv(t)
	f := netSrvEnv(t) // Attrappe des Update-Agenten samt Verbund-/DNS-Haken
	e.h.updateAgentURL, e.h.updateAgentToken = f.h.updateAgentURL, f.h.updateAgentToken
	e.h.netHAHook, e.h.netProbeHook = f.h.netHAHook, f.h.netProbeHook

	admin := e.user("netadmin", "admin", false)
	e.grant(admin, "system.server_config", "", true)
	e.grant(admin, permNetwork, "", true)
	plain := e.person("netplain", permNetwork) // sieht die Karte, darf aber nichts ändern
	e.warm()
	srv := e.h.SecurityMiddleware(coreServer(e))

	const path = "/admin/network/server/edit"
	send := func(uid, login string, form url.Values, hdr map[string]string) (int, string) {
		t.Helper()
		now := time.Now().Unix()
		claims := jwt.MapClaims{"sub": uid, "amr": "pwd", "iat": now, "auth_at": now, "jti": login}
		r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
		r.Host = f.host
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("HX-Request", "true")
		r.AddCookie(&http.Cookie{Name: "pdh_token", Value: matSign(t, matSecret, claims)})
		for k, v := range hdr {
			r.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, r)
		return w.Code, w.Body.String()
	}
	applies := func() int { return f.ag.count("POST /v1/net/apply") }
	preview := func(login string) string {
		t.Helper()
		code, b := send(admin, login, netEditForm("step", "check"), nil)
		m := regexp.MustCompile(`name="preview" value="([0-9a-f]+)"`).FindStringSubmatch(b)
		if code != http.StatusOK || m == nil {
			t.Fatalf("Vorschau: Status %d, keine Marke:\n%s", code, b)
		}
		return m[1]
	}
	apply := func(uid, login, tok string, hdr map[string]string) (int, string) {
		t.Helper()
		return send(uid, login, netEditForm("step", "apply", "preview", tok), hdr)
	}

	// 1. Vorschau über den echten Weg, ohne dass etwas an den Agenten geht (außer dem Lesen des Stands).
	tok := preview("a")
	if applies() != 0 {
		t.Fatal("Vorschau hat angewendet")
	}

	// 2. Fremde Herkunft: abgewiesen, auch mit frischer Anmeldung und gültiger Marke.
	for name, hdr := range map[string]map[string]string{
		"Sec-Fetch-Site cross-site": {"Sec-Fetch-Site": "cross-site"},
		"fremde Origin":             {"Origin": "https://boese.example.net"},
		"fremder Referer":           {"Referer": "https://boese.example.net/form"},
	} {
		if code, _ := apply(admin, "a", tok, hdr); code != http.StatusForbidden {
			t.Errorf("%s: Status %d, erwartet 403", name, code)
		}
	}
	if applies() != 0 {
		t.Fatal("fremde Anfrage hat angewendet")
	}

	// 3. Ohne Recht „Server-Einstellungen“: von der Rechte-Sperre abgewiesen, nichts beim Agenten.
	if code, _ := send(plain, "a", netEditForm("step", "check"), nil); code != http.StatusForbidden {
		t.Errorf("Vorschau ohne Recht: Status %d, erwartet 403", code)
	}
	if code, _ := apply(plain, "a", tok, nil); code != http.StatusForbidden || applies() != 0 {
		t.Errorf("Anwenden ohne Recht: Status %d, %d Aufträge", code, applies())
	}

	// 4. Neue Anmeldung (anderes Sitzungs-Cookie): die Marke der alten Sitzung gilt nicht.
	if _, b := apply(admin, "b", tok, nil); !strings.Contains(b, "Die Vorschau gilt nicht mehr") || applies() != 0 {
		t.Errorf("Marke aus alter Sitzung (%d Aufträge):\n%s", applies(), b)
	}

	// 5. Zustand zwischen Vorschau und Anwenden geändert: nichts angewendet.
	f.ag.set(strings.Replace(netSrvStatus("dhcp", "", false), "192.0.2.17/24", "192.0.2.99/24", 1))
	if _, b := apply(admin, "a", tok, nil); !strings.Contains(b, "Die Vorschau gilt nicht mehr") || applies() != 0 {
		t.Errorf("veralteter Zustand (%d Aufträge):\n%s", applies(), b)
	}
	f.ag.set(netSrvStatus("dhcp", "", false))

	// 6. Gültig, dann gleichzeitig mehrfach mit derselben Marke: genau ein Auftrag.
	f.ag.with(func(a *netSrvAgent) { a.delay = map[string]time.Duration{"POST /v1/net/apply": 400 * time.Millisecond} })
	tok = preview("a")
	var wg sync.WaitGroup
	bodies := make([]string, 4)
	for i := range bodies {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, bodies[i] = apply(admin, "a", tok, map[string]string{"Sec-Fetch-Site": "same-origin"})
		}(i)
	}
	wg.Wait()
	if n := applies(); n != 1 {
		t.Fatalf("%d Aufträge beim Agenten, erwartet 1", n)
	}
	dup := 0
	for _, b := range bodies {
		if strings.Contains(b, "schon gestartet") {
			dup++
		}
	}
	if dup != len(bodies)-1 {
		t.Errorf("%d von %d Antworten „schon gestartet“, erwartet %d", dup, len(bodies), len(bodies)-1)
	}
	// Der Auftrag trägt Marke und erwarteten Zustand.
	for _, c := range f.ag.log() {
		if strings.HasPrefix(c, "POST /v1/net/apply ") && (!strings.Contains(c, `"token":"`+tok+`"`) || !strings.Contains(c, `"expect":"`)) {
			t.Errorf("Auftrag ohne Marke oder erwarteten Zustand: %s", c)
		}
	}
}
