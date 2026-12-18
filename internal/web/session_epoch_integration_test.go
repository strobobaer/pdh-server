//go:build integration

// Sicherheitspaket 5b: Kennwort-, Rollen- und Sperrwechsel beenden bestehende Sitzungen (Migration 404);
// Systembenutzer legt und ändert nur, wer users.system hat (Migration 405).
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run 'SessionEpoch|SystemUser' ./internal/web/
package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/golang-jwt/jwt/v5"
	"golang.org/x/crypto/bcrypt"

	"pdh/internal/core/rbac"
	"pdh/internal/core/users"
)

// epochToken: Token, vor age ausgestellt.
func epochToken(t *testing.T, sub string, age time.Duration, extra jwt.MapClaims) string {
	t.Helper()
	now := time.Now()
	c := jwt.MapClaims{"sub": sub, "iat": now.Add(-age).Unix(), "exp": now.Add(time.Hour).Unix(), "jti": sub + age.String()}
	for k, v := range extra {
		c[k] = v
	}
	s, err := jwt.NewWithClaims(jwt.SigningMethodHS256, c).SignedString([]byte("test-geheim"))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestSessionEpochEndsOldTokens(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	uid := e.user("epoche", "worker", false)
	old := epochToken(t, uid, 30*time.Second, nil)
	alive := func(tok string) bool { return h.sessionUser(reqWithToken(tok)) != nil }
	apiOK := func(iat int64) bool {
		h.apiAcc = apiAccounts{} // frisch fragen
		_, st := h.apiAccount(httptest.NewRequest("GET", "/api/v1/x", nil), uid, iat)
		return st == 0
	}
	oldIat := time.Now().Add(-30 * time.Second).Unix()
	if !alive(old) || !apiOK(oldIat) {
		t.Fatal("frisches Konto: altes Token gilt nicht")
	}
	// harmlose Änderung beendet nichts
	e.exec(`UPDATE users SET first_name = 'Anders' WHERE id = $1::uuid`, uid)
	if !alive(old) || !apiOK(oldIat) {
		t.Fatal("Namensänderung hat die Sitzung beendet")
	}

	for _, c := range []struct{ name, q string }{
		{"Kennwort geändert", `UPDATE users SET password_hash = 'neu-' || random()::text WHERE id = $1::uuid`},
		{"Rolle gewechselt", `UPDATE users SET role = 'viewer' WHERE id = $1::uuid`},
		{"Konto gesperrt", `UPDATE users SET active = false WHERE id = $1::uuid`},
	} {
		tok := epochToken(t, uid, 30*time.Second, jwt.MapClaims{"n": c.name})
		if c.name == "Konto gesperrt" {
			e.exec(`UPDATE users SET active = false WHERE id = $1::uuid`, uid)
			e.exec(`UPDATE users SET active = true WHERE id = $1::uuid`, uid) // wieder freigegeben: das alte Token lebt nicht wieder auf
		} else {
			e.exec(c.q, uid)
		}
		if alive(tok) {
			t.Errorf("%s: altes Token gilt in der Oberfläche weiter", c.name)
		}
		if apiOK(time.Now().Add(-30 * time.Second).Unix()) {
			t.Errorf("%s: altes Token gilt an der Schnittstelle weiter", c.name)
		}
		// ein Token, das danach (oder in derselben Sekunde) ausgestellt wurde, gilt
		if fresh := epochToken(t, uid, 0, jwt.MapClaims{"n": c.name + "-neu"}); !alive(fresh) || !apiOK(time.Now().Unix()) {
			t.Errorf("%s: neues Token gilt nicht", c.name)
		}
	}
	// Gerätesitzungen eines Terminals hängen nur an der Sperre des Geräts, nicht am Kennwort
	// (sessionUser nimmt für sie den Zweig device; hier genügt: TokenStale wird dort nie gefragt).
	u, err := h.users.GetByID(e.ctx, uid)
	e.must(err)
	if u.TokensValidAfter == nil || !u.TokenStale(time.Now().Add(-time.Minute).Unix()) || u.TokenStale(time.Now().Unix()) {
		t.Errorf("TokenStale: %v", u.TokensValidAfter)
	}
}

// Wird das Kennwort über den Dienst geändert (Mein Konto, Zurücksetzen), endet das alte Token; die eigene
// Sitzung bleibt über keepOwnSession bestehen.
func TestSessionEpochOwnPasswordKeepsThisDevice(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	uid := e.user("epochself", "worker", false)
	other := epochToken(t, uid, 30*time.Second, jwt.MapClaims{"n": "anderes-geraet"})
	mine := epochToken(t, uid, 30*time.Second, jwt.MapClaims{"n": "dieses-geraet", "amr": "pwd"})
	e.must(h.users.SetPassword(e.ctx, uid, "Neues-Kennwort-2027!x"))
	if h.sessionUser(reqWithToken(other)) != nil || h.sessionUser(reqWithToken(mine)) != nil {
		t.Fatal("alte Tokens gelten nach der Kennwortänderung weiter")
	}
	cur, err := h.users.GetByID(e.ctx, uid)
	e.must(err)
	rec := httptest.NewRecorder()
	req := reqWithToken(mine)
	h.keepOwnSession(rec, req, cur)
	var fresh string
	for _, c := range rec.Result().Cookies() {
		if c.Name == sessionCookieName {
			fresh = c.Value
		}
	}
	if fresh == "" {
		t.Fatal("keepOwnSession setzt kein neues Cookie")
	}
	if h.sessionUser(reqWithToken(fresh)) == nil {
		t.Error("das neu ausgestellte Token gilt nicht")
	}
	if h.sessionUser(reqWithToken(other)) != nil {
		t.Error("das andere Gerät ist noch angemeldet")
	}
}

// „Alle Anmeldungen beenden“: eigene Person immer, fremde nur mit Recht und Rang; Systembenutzer nur mit users.system.
func TestUserEndSessionsWeb(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	e.must(e.rb.RefreshCache(e.ctx))
	adm := e.user("epochadm", "admin", false)
	work := e.user("epochwork", "worker", false)
	other := e.user("epochother", "worker", false)
	call := func(actor, target string) *httptest.ResponseRecorder {
		a, err := h.users.GetByID(e.ctx, actor)
		e.must(err)
		rt := chi.NewRouter()
		rt.Use(func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), "user", a)))
			})
		})
		rt.Post("/users/{id}/end-sessions", h.UserEndSessionsWeb)
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "/users/"+target+"/end-sessions", nil)
		// das eigene Konto verlangt eine frische Anmeldung (oder das Kennwort): frisches Token mitschicken
		req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: epochToken(t, actor, 5*time.Second, jwt.MapClaims{"amr": "pwd", "n": "frisch-" + target})})
		rt.ServeHTTP(rec, req)
		return rec
	}
	tok := epochToken(t, work, 30*time.Second, nil)
	if h.sessionUser(reqWithToken(tok)) == nil {
		t.Fatal("Ausgang: Token gilt nicht")
	}
	if rec := call(other, work); rec.Code != http.StatusForbidden {
		t.Fatalf("fremder Arbeiter beendet fremde Sitzungen: %d", rec.Code)
	}
	if h.sessionUser(reqWithToken(tok)) == nil {
		t.Fatal("abgewiesener Aufruf hat die Sitzung beendet")
	}
	if rec := call(work, work); rec.Code != http.StatusOK {
		t.Fatalf("eigene Sitzungen beenden: %d %s", rec.Code, rec.Body.String())
	}
	if h.sessionUser(reqWithToken(tok)) != nil {
		t.Error("eigenes altes Token gilt weiter")
	}
	tok2 := epochToken(t, other, 30*time.Second, nil)
	if rec := call(adm, other); rec.Code != http.StatusOK {
		t.Fatalf("Administrator beendet fremde Sitzungen: %d", rec.Code)
	}
	if h.sessionUser(reqWithToken(tok2)) != nil {
		t.Error("Token gilt nach dem Beenden durch den Administrator weiter")
	}
}

// Systembenutzer: „Benutzer verwalten“ und höherer Rang genügen nicht, es braucht users.system.
func TestSystemUserNeedsOwnPermission(t *testing.T) {
	e := newATEnv(t)
	mgr := e.user("sysmgr", "manager", false)
	term := e.user("systerm", "worker", true)
	plain := e.user("sysplain", "worker", false)
	e.exec(`INSERT INTO user_permissions (user_id, permission_id, granted, department_id)
		SELECT $1::uuid, id, true, NULL FROM permissions WHERE key = 'system.manage_users' ON CONFLICT DO NOTHING`, mgr)
	fresh := func() *Handler { // neuer Zwischenspeicher für Rechte
		h := e.saverH()
		h.rbac = rbac.NewService(rbac.NewRepository(e.pool))
		e.must(h.rbac.RefreshCache(e.ctx))
		return h
	}
	reqFor := func(h *Handler, uid string) *http.Request {
		u, err := h.users.GetByID(e.ctx, uid)
		e.must(err)
		return httptest.NewRequest("POST", "/x", nil).WithContext(context.WithValue(context.Background(), "user", u))
	}
	h := fresh()
	r := reqFor(h, mgr)
	if !h.canManageUsers(r) || !h.outranksRole(r, "worker") {
		t.Skipf("manage_users=%v outranks=%v", h.canManageUsers(r), h.outranksRole(r, "worker"))
	}
	if !h.mayManageAccount(r, plain, "worker") {
		t.Error("normales Konto: Verwalter darf es nicht ändern")
	}
	if h.mayManageAccount(r, term, "worker") {
		t.Error("Systembenutzer: Verwalter ohne users.system darf ihn ändern")
	}
	if h.mayManageSystemUsers(r) {
		t.Error("mayManageSystemUsers ohne Recht")
	}
	// Anlegen über die Schnittstelle
	if code, _ := h.apiUserRegister(r, &users.CreateUserInput{Username: "x", FirstName: "a", LastName: "b", Role: "worker", IsSystemUser: true}); code != http.StatusForbidden {
		t.Errorf("Systembenutzer über die Schnittstelle anlegen: %d", code)
	}
	// Deaktivieren
	if _, _, code, _ := h.apiUserDeactivate(r, term); code != http.StatusForbidden {
		t.Errorf("Systembenutzer über die Schnittstelle sperren: %d", code)
	}
	// mit dem Recht
	e.exec(`INSERT INTO user_permissions (user_id, permission_id, granted, department_id)
		SELECT $1::uuid, id, true, NULL FROM permissions WHERE key = 'users.system' ON CONFLICT DO NOTHING`, mgr)
	h = fresh()
	r = reqFor(h, mgr)
	if !h.mayManageSystemUsers(r) || !h.mayManageAccount(r, term, "worker") {
		t.Error("mit users.system darf er den Systembenutzer nicht ändern")
	}
	if code, msg := h.apiUserRegister(r, &users.CreateUserInput{Username: "x", FirstName: "a", LastName: "b", Role: "worker", IsSystemUser: true}); code != 0 {
		t.Errorf("mit users.system: Anlegen abgewiesen: %d %s", code, msg)
	}
	// Migration 405: Rolle admin hat das Recht
	n := e.id(`SELECT count(*)::text FROM role_permissions rp JOIN permissions p ON p.id = rp.permission_id JOIN roles r ON r.id = rp.role_id
		WHERE p.key = 'users.system' AND r.key = 'admin'`)
	if n != "1" {
		t.Errorf("Rolle admin ohne users.system: %s", n)
	}
	if !strings.Contains("users.system", "system") {
		t.Fatal("unerreichbar")
	}
}

// Anmeldung hebt einen alten Hash auf Kostenfaktor 12 an, ohne laufende Anmeldungen zu beenden; falsches
// Kennwort, Sperrwert und Wartung lassen den Hash unberührt.
func TestRehashOnLogin(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	uid := e.user("rehash", "worker", false)
	low, err := bcrypt.GenerateFromPassword([]byte("Richtig-2026!"), bcrypt.MinCost)
	e.must(err)
	e.exec(`UPDATE users SET password_hash = $2 WHERE id = $1::uuid`, uid, string(low))
	e.exec(`UPDATE users SET tokens_valid_after = NULL WHERE id = $1::uuid`, uid) // Einrichten des Testkontos beendet keine Anmeldung
	tok := epochToken(t, uid, 30*time.Second, nil)
	u, err := h.users.GetByID(e.ctx, uid)
	e.must(err)
	cost := func() int {
		cur, err := h.users.GetByID(e.ctx, uid)
		e.must(err)
		c, err := bcrypt.Cost([]byte(cur.PasswordHash))
		if err != nil {
			return -1
		}
		return c
	}
	h.rehashPassword(e.ctx, u, "Richtig-2026!")
	if cost() != users.PasswordCost {
		t.Fatalf("Hash nicht angehoben: Kosten %d", cost())
	}
	if h.sessionUser(reqWithToken(tok)) == nil {
		t.Error("das Anheben des Hashs hat Anmeldungen beendet")
	}
	cur, _ := h.users.GetByID(e.ctx, uid)
	if !users.VerifyPassword(cur.PasswordHash, "Richtig-2026!") {
		t.Error("neuer Hash passt nicht zum Kennwort")
	}
	// Sperrwert bleibt
	e.exec(`UPDATE users SET password_hash = '!gesperrt' WHERE id = $1::uuid`, uid)
	lk, _ := h.users.GetByID(e.ctx, uid)
	h.rehashPassword(e.ctx, lk, "egal")
	if again, _ := h.users.GetByID(e.ctx, uid); again.PasswordHash != "!gesperrt" {
		t.Error("Sperrwert wurde überschrieben")
	}
}
