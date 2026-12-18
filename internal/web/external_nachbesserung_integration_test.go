//go:build integration

package web

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// Zeitarbeitskraft: Einsatzende und Anmeldeart gelten auch an der Schnittstelle, am gemerkten Gerät
// und beim Pflichtwechsel des Kennworts.
func TestExternalEnforcedOnAllPaths(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	uid := e.user("zext", "worker", false)
	e.exec(`UPDATE users SET is_external = true, login_mode = 'both', valid_until = current_date + 30 WHERE id = $1::uuid`, uid)

	api := func() (string, int) {
		h.apiAcc = apiAccounts{} // frisch fragen
		return h.apiAccount(httptest.NewRequest("GET", "/api/v1/x", nil), uid, time.Now().Unix())
	}
	if _, st := api(); st != 0 {
		t.Fatalf("gültige Zeitarbeitskraft abgewiesen: %d", st)
	}

	// gemerktes Gerät
	page := func(c *http.Cookie) *http.Request {
		r := saverHTTP("GET", "/tickets", "", c)
		r.Header.Set("Accept", "text/html")
		return r
	}
	w := httptest.NewRecorder()
	h.rememberDevice(w, saverHTTP("POST", "/login", ""), uid)
	rc := cookieOf(w, rememberCookie)
	if rc == nil {
		t.Fatal("kein Cookie")
	}
	c := &http.Cookie{Name: rememberCookie, Value: rc.Value}
	restore := func() bool {
		return h.restoreRemembered(httptest.NewRecorder(), page(c), func(string) string { return "/" })
	}
	if !restore() {
		t.Fatal("gemerktes Gerät: gültige Kraft nicht angemeldet")
	}
	e.exec(`UPDATE users SET login_mode = 'card' WHERE id = $1::uuid`, uid)
	if restore() {
		t.Fatal("gemerktes Gerät trotz Anmeldeart nur Karte angemeldet")
	}

	// Pflichtwechsel: Token mit Wechsel-Scope
	e.exec(`UPDATE users SET login_mode = 'both' WHERE id = $1::uuid`, uid)
	u, err := h.users.GetByID(e.ctx, uid)
	e.must(err)
	pw, err := h.users.IssueToken(u, pwChangeTTL, map[string]interface{}{"scope": pwChangeScope})
	e.must(err)
	pwReq := func() *http.Request {
		return saverHTTP("GET", "/login/change", "", &http.Cookie{Name: pwChangeCookie, Value: pw})
	}
	if h.pwChangeUser(pwReq()) == nil {
		t.Fatal("Pflichtwechsel: gültige Kraft abgewiesen")
	}
	e.exec(`UPDATE users SET login_mode = 'card' WHERE id = $1::uuid`, uid)
	if h.pwChangeUser(pwReq()) != nil {
		t.Fatal("Pflichtwechsel trotz Anmeldeart nur Karte")
	}
	e.exec(`UPDATE users SET login_mode = 'both' WHERE id = $1::uuid`, uid)

	// Einsatzende gestern: Schnittstelle weist ab
	e.exec(`UPDATE users SET valid_until = current_date - 1 WHERE id = $1::uuid`, uid)
	if _, st := api(); st == 0 {
		t.Fatal("Schnittstelle lässt abgelaufene Zeitarbeitskraft durch")
	}
}
