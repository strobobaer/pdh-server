//go:build integration

// Benutzer-Schnittstelle /api/v1/users: Angriffe mit einer gewöhnlichen Anmeldung.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run APIV1 ./internal/web/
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
	"golang.org/x/crypto/bcrypt"

	"pdh/internal/core/users"
	"pdh/pkg/middleware"
)

// apiEnv: ganze Schnittstelle mit echten Rollen: hoch (Rang 50, system.manage_users), tief (Rang 10)
// und techniker (Rang 10, ohne Rechte). admin steht im Bestand darüber.
type apiEnv struct {
	*atEnv
	h                 *Handler
	root              chi.Router
	roleMgr, roleTech string
}

func newAPIEnv(t *testing.T) *apiEnv {
	a := newATEnv(t)
	e := &apiEnv{atEnv: a, roleMgr: "apimgr" + a.sfx, roleTech: "apitech" + a.sfx}
	for key, level := range map[string]int{e.roleMgr: 50, e.roleTech: 10} {
		a.exec(`INSERT INTO roles (key, label, level) VALUES ($1, $1, $2)`, key, level)
		k := key
		t.Cleanup(func() { _, _ = a.pool.Exec(context.Background(), `DELETE FROM roles WHERE key = $1`, k) })
	}
	a.exec(`INSERT INTO role_permissions (role_id, permission_id) SELECT r.id, p.id FROM roles r, permissions p WHERE r.key = $1 AND p.key = 'system.manage_users'`, e.roleMgr)
	a.warm()
	e.h, e.root, _ = newAPIV1(a.pool, a.rb)
	t.Cleanup(func() { middleware.SetAccountCheck(nil) }) // gilt für den ganzen Prozess, der Pool ist danach zu
	return e
}

func (e *apiEnv) token(uid, role string) string {
	e.t.Helper()
	tok, err := e.h.users.IssueToken(&users.User{ID: uid, Role: users.Role(role)}, time.Hour, nil)
	e.must(err)
	return tok
}

// call: Anfrage an die Schnittstelle mit dem Token einer Person (uid "" = ohne Anmeldung).
func (e *apiEnv) call(method, path, uid, role, body string) *httptest.ResponseRecorder {
	e.t.Helper()
	r := httptest.NewRequest(method, "/api/v1"+path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	if uid != "" {
		r.Header.Set("Authorization", "Bearer "+e.token(uid, role))
	}
	w := httptest.NewRecorder()
	e.root.ServeHTTP(w, r)
	return w
}

func (e *apiEnv) roleOf(uid string) string {
	e.t.Helper()
	return e.id(`SELECT role FROM users WHERE id = $1::uuid`, uid)
}

func (e *apiEnv) dropUser(username string) {
	e.t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM users WHERE username = $1`, username) })
}

func (e *apiEnv) setPassword(uid, pw string) {
	e.t.Helper()
	hash, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.MinCost)
	e.must(err)
	e.exec(`UPDATE users SET password_hash = $2 WHERE id = $1::uuid`, uid, string(hash))
}

// Angriff 1: Techniker setzt die eigene Rolle auf admin.
func TestAPIV1UserCannotPromoteHimself(t *testing.T) {
	e := newAPIEnv(t)
	tech := e.user("apitech", e.roleTech, false)
	w := e.call("POST", "/users/"+tech, tech, e.roleTech, `{"email":"x`+e.sfx+`@x","first_name":"T","last_name":"U","role":"admin","rfid_uid":"KARTE`+e.sfx+`"}`)
	if got := e.roleOf(tech); got != e.roleTech {
		t.Fatalf("Techniker hat jetzt die Rolle %q (Antwort %d)", got, w.Code)
	}
	if w.Code != http.StatusNotFound && w.Code != http.StatusMethodNotAllowed {
		t.Errorf("entfernter Weg antwortet %d, erwartet 404/405: %s", w.Code, w.Body.String())
	}
}

// Angriff 2: Schichtschlosser umsetzen.
func TestAPIV1SetLocksmithRemoved(t *testing.T) {
	e := newAPIEnv(t)
	tech := e.user("apitech", e.roleTech, false)
	other := e.user("apiother", e.roleTech, false)
	e.exec(`UPDATE users SET shift_locksmith_1 = true WHERE id = $1::uuid`, other)
	w := e.call("POST", "/users/set-locksmith/1", tech, e.roleTech, `{"user_id":"`+tech+`"}`)
	if e.id(`SELECT shift_locksmith_1::text FROM users WHERE id = $1::uuid`, other) != "true" {
		t.Fatalf("Techniker hat den Schichtschlosser geändert (Antwort %d)", w.Code)
	}
	if w.Code != http.StatusNotFound && w.Code != http.StatusMethodNotAllowed {
		t.Errorf("entfernter Weg antwortet %d, erwartet 404/405", w.Code)
	}
}

// Angriff 3: fremde Kartennummer lesen – die Karte allein genügt zur Anmeldung.
func TestAPIV1UsersReadNeedsRight(t *testing.T) {
	e := newAPIEnv(t)
	tech := e.user("apitech", e.roleTech, false)
	victim := e.user("apivictim", e.roleTech, false)
	mgr := e.user("apimgr", e.roleMgr, false)
	card := "KARTEGEHEIM" + e.sfx
	e.exec(`INSERT INTO user_cards (user_id, uid_hash) VALUES ($1::uuid, pdh_card_hash($2)) ON CONFLICT (uid_hash) DO UPDATE SET user_id = EXCLUDED.user_id`, victim, card)

	if w := e.call("GET", "/users", tech, e.roleTech, ""); w.Code != http.StatusForbidden || strings.Contains(w.Body.String(), card) {
		t.Errorf("Liste ohne Recht: %d, Karte sichtbar: %v", w.Code, strings.Contains(w.Body.String(), card))
	}
	denied := e.call("GET", "/users/"+victim, tech, e.roleTech, "")
	if denied.Code != http.StatusForbidden || strings.Contains(denied.Body.String(), card) {
		t.Errorf("fremdes Konto ohne Recht: %d, Karte sichtbar: %v", denied.Code, strings.Contains(denied.Body.String(), card))
	}
	for _, id := range []string{"01900000-0000-7000-8000-00000000ffff", "keine-kennung"} {
		if w := e.call("GET", "/users/"+id, tech, e.roleTech, ""); w.Code != denied.Code || w.Body.String() != denied.Body.String() {
			t.Errorf("unbekanntes Konto %s unterscheidet sich vom fremden: %d %s", id, w.Code, w.Body.String())
		}
	}
	// eigenes Konto und Verwalter: ja – aber nie mit Kartennummer
	for name, w := range map[string]*httptest.ResponseRecorder{
		"eigenes Konto":    e.call("GET", "/users/"+victim, victim, e.roleTech, ""),
		"Verwalter":        e.call("GET", "/users/"+victim, mgr, e.roleMgr, ""),
		"Liste, Verwalter": e.call("GET", "/users", mgr, e.roleMgr, ""),
	} {
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), victim) {
			t.Errorf("%s: %d", name, w.Code)
		}
		if strings.Contains(w.Body.String(), card) || strings.Contains(w.Body.String(), "rfid") {
			t.Errorf("%s: Kartennummer in der Antwort", name)
		}
	}
	if w := e.call("GET", "/users/01900000-0000-7000-8000-00000000ffff", mgr, e.roleMgr, ""); w.Code != http.StatusNotFound {
		t.Errorf("Verwalter, unbekanntes Konto: %d", w.Code)
	}
}

// Das Rollen-Claim im Token zählt nicht: eine zurückgestufte Person hat die alten Rechte nicht mehr.
func TestAPIV1StaleRoleClaim(t *testing.T) {
	e := newAPIEnv(t)
	was := e.user("apiwas", e.roleTech, false)
	victim := e.user("apivictim", e.roleTech, false)
	if w := e.call("GET", "/users", was, "admin", ""); w.Code != http.StatusForbidden {
		t.Errorf("altes Token mit Rolle admin liest die Benutzerliste: %d", w.Code)
	}
	if w := e.call("DELETE", "/users/"+victim, was, "admin", ""); w.Code != http.StatusForbidden {
		t.Errorf("altes Token mit Rolle admin deaktiviert: %d", w.Code)
	}
	name := "apistale" + e.sfx
	e.dropUser(name)
	if w := e.call("POST", "/users/register", was, "admin", `{"username":"`+name+`","email":"`+name+`@x","first_name":"A","last_name":"B","role":"admin","password":"Geheim-Wort-2026!"}`); w.Code != http.StatusForbidden {
		t.Errorf("altes Token mit Rolle admin legt einen Administrator an: %d", w.Code)
	}
	if n := e.id(`SELECT count(*)::text FROM users WHERE username = $1`, name); n != "0" {
		t.Error("Konto wurde angelegt")
	}
	if e.id(`SELECT active::text FROM users WHERE id = $1::uuid`, victim) != "true" {
		t.Error("Konto wurde deaktiviert")
	}
}

// Angriff 4: Anlegen und Deaktivieren nur unterhalb des eigenen Rangs.
func TestAPIV1RegisterAndDeactivateRank(t *testing.T) {
	e := newAPIEnv(t)
	tech := e.user("apitech", e.roleTech, false)
	mgr := e.user("apimgr", e.roleMgr, false)
	mgr2 := e.user("apimgrb", e.roleMgr, false)
	admin := e.user("apiadmin", "admin", false)
	reg := func(uid, role, name, newRole string) *httptest.ResponseRecorder {
		e.dropUser(name + e.sfx)
		return e.call("POST", "/users/register", uid, role, `{"username":"`+name+e.sfx+`","email":"`+name+e.sfx+`@x","first_name":"A","last_name":"B","role":"`+newRole+`","password":"Geheim-Wort-2026!","rfid_uid":"K`+name+e.sfx+`"}`)
	}
	for _, c := range []struct {
		what, uid, role, name, newRole string
		want                           int
	}{
		{"Techniker legt an", tech, e.roleTech, "apin1", e.roleTech, 403},
		{"Verwalter vergibt admin", mgr, e.roleMgr, "apin2", "admin", 403},
		{"Verwalter vergibt den eigenen Rang", mgr, e.roleMgr, "apin3", e.roleMgr, 403},
		{"Verwalter ohne Rolle", mgr, e.roleMgr, "apin4", "", 400},
		{"Verwalter vergibt niedrigere Rolle", mgr, e.roleMgr, "apin5", e.roleTech, 201},
		{"Administrator vergibt admin", admin, "admin", "apin6", "admin", 201},
	} {
		w := reg(c.uid, c.role, c.name, c.newRole)
		if w.Code != c.want {
			t.Errorf("%s: %d, erwartet %d: %s", c.what, w.Code, c.want, w.Body.String())
		}
		if strings.Contains(w.Body.String(), "rfid") || strings.Contains(w.Body.String(), "K"+c.name) {
			t.Errorf("%s: Kartennummer in der Antwort", c.what)
		}
		n := e.id(`SELECT count(*)::text FROM users WHERE username = $1`, c.name+e.sfx)
		if (n == "1") != (c.want == 201) {
			t.Errorf("%s: %s Konten angelegt", c.what, n)
		}
	}
	// Das Anlegen kennt keine Karte mehr (das alte Feld entfiel): eine mitgeschickte Kartennummer wird nirgends gespeichert.
	if got := e.id(`SELECT count(*)::text FROM user_cards c JOIN users u ON u.id = c.user_id WHERE u.username = $1`, "apin5"+e.sfx); got != "0" {
		t.Errorf("beim Anlegen wurde eine Karte angelernt: %q", got)
	}
	for _, c := range []struct {
		what, uid, role, target string
		want                    int
	}{
		{"Techniker deaktiviert", tech, e.roleTech, mgr, 403},
		{"Verwalter deaktiviert Administrator", mgr, e.roleMgr, admin, 403},
		{"Verwalter deaktiviert Gleichrangigen", mgr, e.roleMgr, mgr2, 403},
		{"Verwalter deaktiviert Techniker", mgr, e.roleMgr, tech, 200},
	} {
		w := e.call("DELETE", "/users/"+c.target, c.uid, c.role, "")
		if w.Code != c.want {
			t.Errorf("%s: %d, erwartet %d: %s", c.what, w.Code, c.want, w.Body.String())
		}
		active := e.id(`SELECT active::text FROM users WHERE id = $1::uuid`, c.target) == "true"
		if active != (c.want != 200) {
			t.Errorf("%s: aktiv = %v", c.what, active)
		}
	}
}

// Angriff 5: Anmeldung mit leerem Kennwort.
func TestAPIV1EmptyPasswordNeverLogsIn(t *testing.T) {
	e := newAPIEnv(t)
	admin := e.user("apiadmin", "admin", false)
	name := "apileer" + e.sfx
	e.dropUser(name)
	if w := e.call("POST", "/users/register", admin, "admin", `{"username":"`+name+`","email":"`+name+`@x","first_name":"A","last_name":"B","role":"`+e.roleTech+`"}`); w.Code != http.StatusCreated {
		t.Fatalf("anlegen ohne Kennwort: %d %s", w.Code, w.Body.String())
	}
	if h := e.id(`SELECT password_hash FROM users WHERE username = $1`, name); h != "" {
		t.Errorf("ohne Kennwort gespeichert: %q", h)
	}
	// früher angelegtes Konto: Hash des leeren Kennworts
	old := e.user("apialt", e.roleTech, false)
	e.setPassword(old, "")
	for _, login := range []string{name, "apialt" + e.sfx} {
		if w := e.call("POST", "/users/login", "", "", `{"email":"`+login+`","password":""}`); w.Code != http.StatusUnauthorized {
			t.Errorf("%s: Anmeldung mit leerem Kennwort: %d", login, w.Code)
		}
		if _, err := e.h.users.Authenticate(e.ctx, login, ""); err == nil {
			t.Errorf("%s: Authenticate nimmt ein leeres Kennwort an", login)
		}
	}
	u, err := e.h.users.GetByID(e.ctx, old)
	e.must(err)
	if users.CheckPassword(u, "") {
		t.Error("CheckPassword nimmt ein leeres Kennwort an")
	}
	// erstes Kennwort für ein Konto ohne Kennwort bleibt möglich
	id := e.id(`SELECT id::text FROM users WHERE username = $1`, name)
	if err := e.h.users.ChangePassword(e.ctx, id, "", "Erstes-Wort-2026!"); err != nil {
		t.Errorf("erstes Kennwort setzen: %v", err)
	}
	if _, err := e.h.users.Authenticate(e.ctx, name, "Erstes-Wort-2026!"); err != nil {
		t.Errorf("Anmeldung mit dem ersten Kennwort: %v", err)
	}
}

// Die Anmeldung verrät nicht, ob es ein Konto gibt – weder im Text noch in der Dauer.
func TestAPIV1LoginAnswerUniform(t *testing.T) {
	e := newAPIEnv(t)
	u := e.user("apilogin", e.roleTech, false)
	hash, err := bcrypt.GenerateFromPassword([]byte("Richtig-2026!"), bcrypt.DefaultCost)
	e.must(err)
	e.exec(`UPDATE users SET password_hash = $2 WHERE id = $1::uuid`, u, string(hash))
	e.exec(`INSERT INTO user_cards (user_id, uid_hash) VALUES ($1::uuid, pdh_card_hash($2))`, u, "KLOGIN"+e.sfx)
	nopw := e.user("apinopw", e.roleTech, false)
	e.exec(`UPDATE users SET password_hash = '' WHERE id = $1::uuid`, nopw)
	login := func(name, pw string) (*httptest.ResponseRecorder, time.Duration) {
		t0 := time.Now()
		w := e.call("POST", "/users/login", "", "", `{"email":"`+name+`","password":"`+pw+`"}`)
		return w, time.Since(t0)
	}
	wrong, dWrong := login("apilogin"+e.sfx, "falsch")
	for _, name := range []string{"gibtsnicht" + e.sfx, "apinopw" + e.sfx} {
		w, d := login(name, "falsch")
		if w.Code != http.StatusUnauthorized || w.Code != wrong.Code || w.Body.String() != wrong.Body.String() {
			t.Errorf("%s: %d %s – bei falschem Kennwort %d %s", name, w.Code, w.Body.String(), wrong.Code, wrong.Body.String())
		}
		if d < dWrong/4 {
			t.Errorf("%s: Antwort nach %v, bei falschem Kennwort %v – ohne bcrypt-Vergleich", name, d, dWrong)
		}
	}
	ok, _ := login("apilogin"+e.sfx, "Richtig-2026!")
	if ok.Code != http.StatusOK {
		t.Fatalf("Anmeldung: %d %s", ok.Code, ok.Body.String())
	}
	if strings.Contains(ok.Body.String(), "rfid") || strings.Contains(ok.Body.String(), "KLOGIN") {
		t.Error("Anmeldung liefert die Kartennummer")
	}
	var out struct {
		Data struct{ Token string }
	}
	if json.Unmarshal(ok.Body.Bytes(), &out); out.Data.Token == "" {
		t.Error("Anmeldung ohne Token")
	}
}

// Ein deaktiviertes Konto hat an der Schnittstelle nichts mehr zu suchen, auch mit gültigem Token.
func TestAPIV1InactiveAccountRejected(t *testing.T) {
	e := newAPIEnv(t)
	u := e.user("apiweg", e.roleTech, true) // Systembenutzer: Token 10 Jahre
	if w := e.call("GET", "/time/running", u, e.roleTech, ""); w.Code != http.StatusOK {
		t.Fatalf("aktives Konto: %d %s", w.Code, w.Body.String())
	}
	other := e.user("apiinaktiv", e.roleTech, false)
	e.exec(`UPDATE users SET active = false WHERE id = $1::uuid`, other)
	if w := e.call("GET", "/time/running", other, e.roleTech, ""); w.Code != http.StatusUnauthorized {
		t.Errorf("deaktiviertes Konto liest: %d", w.Code)
	}
	if w := e.call("GET", "/time/running", "01900000-0000-7000-8000-00000000ffff", "admin", ""); w.Code != http.StatusUnauthorized {
		t.Errorf("unbekanntes Konto liest: %d", w.Code)
	}
}

// Bekommt das Konto zwischen Prüfung und Schreiben eine höhere Rolle, bleibt es aktiv – über die
// Schnittstelle und über die Benutzerverwaltung.
func TestDeactivateRace(t *testing.T) {
	e := newAPIEnv(t)
	mgr := e.user("apimgr", e.roleMgr, false)
	target := e.user("apiziel", e.roleTech, false)
	e.h.userByIDFn = func(ctx context.Context, id string) (*users.User, error) {
		u, err := e.h.users.GetByID(ctx, id)
		if id == target { // direkt nach dem Lesen befördert
			e.exec(`UPDATE users SET role = 'admin' WHERE id = $1::uuid`, target)
		}
		return u, err
	}
	web := chi.NewRouter()
	web.Delete("/users/{id}/deactivate-web", e.h.UserDeactivateWeb)
	for name, do := range map[string]func() *httptest.ResponseRecorder{
		"Schnittstelle": func() *httptest.ResponseRecorder { return e.call("DELETE", "/users/"+target, mgr, e.roleMgr, "") },
		"Oberfläche": func() *httptest.ResponseRecorder {
			r := httptest.NewRequest("DELETE", "/users/"+target+"/deactivate-web", nil)
			r = r.WithContext(context.WithValue(r.Context(), "user", &users.User{ID: mgr, Role: users.Role(e.roleMgr), Active: true}))
			w := httptest.NewRecorder()
			web.ServeHTTP(w, r)
			return w
		},
	} {
		e.exec(`UPDATE users SET role = $2, active = true WHERE id = $1::uuid`, target, e.roleTech)
		w := do()
		if w.Code != http.StatusConflict {
			t.Errorf("%s: %d, erwartet 409: %s", name, w.Code, w.Body.String())
		}
		if e.id(`SELECT active::text FROM users WHERE id = $1::uuid`, target) != "true" {
			t.Errorf("%s: inzwischen höherrangiges Konto wurde deaktiviert", name)
		}
	}
}

// Eine leere Kartennummer meldet niemanden an, auch wenn ein Konto eine leere Nummer gespeichert hat.
func TestEmptyCardNeverLogsIn(t *testing.T) {
	e := newAPIEnv(t)
	term := e.user("apiterm", e.roleTech, true)
	person := e.user("apileer", e.roleMgr, false)
	e.grant(person, "system.override", "", true)
	e.warm()
	for _, stored := range []string{"", "  "} {
		e.exec(`INSERT INTO user_cards (user_id, uid_hash) VALUES ($1::uuid, pdh_card_hash($2)) ON CONFLICT (uid_hash) DO UPDATE SET user_id = EXCLUDED.user_id`, person, stored)
		for _, uid := range []string{"", " ", "\t", "\u00a0"} {
			if u, err := e.h.users.GetByRFID(context.Background(), uid); err == nil {
				t.Errorf("Karte %q trifft das Konto %s (gespeichert %q)", uid, u.Username, stored)
			}
			if tok, _, err := e.h.users.LoginByRFID(context.Background(), uid); err == nil || tok != "" {
				t.Errorf("Karte %q: Anmeldung erteilt (gespeichert %q)", uid, stored)
			}
			r := httptest.NewRequest("POST", "/override/login-rfid", strings.NewReader(url.Values{"uid": {uid}}.Encode()))
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			r.AddCookie(&http.Cookie{Name: "pdh_token", Value: e.token(term, e.roleTech)})
			r = r.WithContext(context.WithValue(r.Context(), "user", &users.User{ID: term, Role: users.Role(e.roleTech), Active: true, IsSystemUser: true}))
			w := httptest.NewRecorder()
			e.h.OverrideLoginRFIDWeb(w, r)
			for _, c := range w.Result().Cookies() {
				if c.Name == "pdh_token" {
					t.Errorf("Karte %q meldet am Systemnutzer-Terminal an (gespeichert %q)", uid, stored)
				}
			}
			if loc := w.Header().Get("Location"); loc != "/?override_error=unbekannte_karte" {
				t.Errorf("Karte %q: Weiterleitung nach %q", uid, loc)
			}
		}
	}
	// Gegenprobe: eine echte Nummer findet das Konto weiterhin, auch klein geschrieben und mit Leerzeichen
	card := "KARTE" + e.sfx
	e.exec(`INSERT INTO user_cards (user_id, uid_hash) VALUES ($1::uuid, pdh_card_hash($2)) ON CONFLICT (uid_hash) DO UPDATE SET user_id = EXCLUDED.user_id`, person, card)
	if u, err := e.h.users.GetByRFID(context.Background(), " "+strings.ToLower(card)+" "); err != nil || u.ID != person {
		t.Errorf("echte Karte nicht gefunden: %v", err)
	}
}
