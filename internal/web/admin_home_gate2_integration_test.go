//go:build integration

// Abteilungsgrenze des Administrators, Nachbesserung (0.82.284): Abteilungsbaum, Lager/Zeiten, App, voller Router.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run 'AdminGate2' ./internal/web/
package web

import (
	"bytes"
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

func (e *atEnv) deptParent(id string) string {
	e.t.Helper()
	return e.id(`SELECT COALESCE(parent_id::text, '') FROM departments WHERE id = $1::uuid`, id)
}

func (e *atEnv) deptExists(id string) bool {
	e.t.Helper()
	return e.id(`SELECT count(*)::text FROM departments WHERE id = $1::uuid`, id) == "1"
}

// W1: Abteilungsbaum im Bereich einer Stammabteilung nur mit Kennwort umhängen/löschen.
func TestAdminGate2DepartmentTree(t *testing.T) {
	e := newATEnv(t)
	h, u, dA, dB, _, _ := e.adminHome(t)
	e.grant(u.ID, "system.manage_users", "", true)
	e.warm()
	dC := e.dept("AHC") // unbeteiligt
	router := chi.NewRouter()
	router.Post("/admin/departments", h.DepartmentSaveWeb)
	router.Post("/admin/departments/{id}/delete", h.DepartmentDeleteWeb)
	post := func(path string, form url.Values) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, sessionReq("POST", path, u, form))
		return w
	}
	move := func(id, parent, pw string) {
		f := url.Values{"id": {id}, "name": {"AH-" + id[:8]}, "parent_id": {parent}}
		if pw != "" {
			f.Set("reauth_password", pw)
		}
		post("/admin/departments", f)
	}
	// B unter A hängen: ohne Kennwort nichts, mit Kennwort geht es
	move(dB, dA, "")
	if e.deptParent(dB) != "" {
		t.Fatal("B unter A ohne Kennwort darf nicht gehen")
	}
	move(dB, dA, "falsch")
	if e.deptParent(dB) != "" {
		t.Fatal("falsches Kennwort darf nicht gehen")
	}
	move(dB, dA, adminHomePw)
	if e.deptParent(dB) != dA {
		t.Fatal("B unter A mit Kennwort muss gehen")
	}
	// unbeteiligte Abteilung: ohne Kennwort
	move(dC, "", "")
	e.id(`SELECT 'x'`) // Verbindung weiter benutzbar
	// Umbenennen ohne Umhängen verlangt nichts
	post("/admin/departments", url.Values{"id": {dA}, "name": {"AH-A neu"}, "parent_id": {""}})
	if e.id(`SELECT name FROM departments WHERE id = $1::uuid`, dA) != "AH-A neu" {
		t.Fatal("Umbenennen ohne Umhängen braucht kein Kennwort")
	}
	// A (Stammabteilung) löschen: ohne Kennwort bleibt sie, Mitarbeiter behalten die Stammabteilung
	post("/admin/departments/"+dA+"/delete", url.Values{})
	if !e.deptExists(dA) {
		t.Fatal("Löschen der Stammabteilung ohne Kennwort darf nicht gehen")
	}
	if e.id(`SELECT COALESCE(department_id::text, '') FROM users WHERE id = $1::uuid`, u.ID) != dA {
		t.Fatal("Stammabteilung darf nicht verschwinden")
	}
	// B (Nachfahre der Stammabteilung) löschen: ebenfalls Kennwort
	post("/admin/departments/"+dB+"/delete", url.Values{})
	if !e.deptExists(dB) {
		t.Fatal("Löschen im Bereich der Stammabteilung ohne Kennwort darf nicht gehen")
	}
	// unbeteiligte Abteilung löschen: ohne Kennwort
	post("/admin/departments/"+dC+"/delete", url.Values{})
	if e.deptExists(dC) {
		t.Fatal("unbeteiligte Abteilung braucht kein Kennwort")
	}
	// die eigene Stammabteilung löst die Person nie selbst auf – auch nicht mit Kennwort (Befund 5)
	post("/admin/departments/"+dA+"/delete", url.Values{"reauth_password": {adminHomePw}})
	if !e.deptExists(dA) {
		t.Fatal("die eigene Stammabteilung darf auch mit Kennwort nicht gelöscht werden")
	}
	f := url.Values{"id": {dA}, "name": {"AH-A neu"}, "parent_id": {dC}, "reauth_password": {adminHomePw}}
	post("/admin/departments", f)
	if e.deptParent(dA) != "" {
		t.Fatal("die eigene Stammabteilung darf auch mit Kennwort nicht umgehängt werden")
	}
	// Ein anderer Administrator (ohne Stammabteilung) löscht sie erst, wenn niemand sie als Stammabteilung hat
	rootID := e.user("ahroot", "admin", false)
	hash, herr := bcrypt.GenerateFromPassword([]byte(adminHomePw), bcrypt.MinCost)
	e.must(herr)
	e.exec(`UPDATE users SET password_hash = $2 WHERE id = $1::uuid`, rootID, string(hash))
	e.grant(rootID, "system.manage_users", "", true)
	e.warm()
	rootU := &users.User{ID: rootID, Role: users.Role("admin"), PasswordHash: string(hash), Active: true, FirstName: "R", LastName: "T"}
	postAs := func(actor *users.User, path string, form url.Values) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, sessionReq("POST", path, actor, form))
		return w
	}
	w := postAs(rootU, "/admin/departments/"+dA+"/delete", url.Values{"reauth_password": {adminHomePw}})
	if !e.deptExists(dA) || !strings.Contains(w.Header().Get("Location"), "Stammabteilung") {
		t.Fatalf("Stammabteilung eines Administrators: erst umsetzen: %s", w.Header().Get("Location"))
	}
	dD := e.dept("AHD")
	e.exec(`UPDATE users SET department_id = $2::uuid WHERE id = $1::uuid`, u.ID, dD)
	adminHomeCacheClear()
	postAs(rootU, "/admin/departments/"+dA+"/delete", url.Values{"reauth_password": {adminHomePw}})
	if e.deptExists(dA) {
		t.Fatal("nach dem Umsetzen muss das Löschen gehen")
	}
	e.exec(`UPDATE users SET department_id = NULL WHERE id = $1::uuid`, u.ID)
	adminHomeCacheClear()
	// report: unverändert (kein Kennwort nötig)
	e.adminMode("report")
	if !e.deptExists(dB) {
		t.Fatal("B muss noch da sein")
	}
	post("/admin/departments/"+dB+"/delete", url.Values{})
	if e.deptExists(dB) {
		t.Fatal("im Modus report ändert sich nichts")
	}
}

// W1b: eine stillgelegte Stammabteilung ist nie „keine Stammabteilung“.
func TestAdminGate2InactiveHomeFailsClosed(t *testing.T) {
	e := newATEnv(t)
	h, u, dA, _, _, _ := e.adminHome(t)
	e.exec(`UPDATE departments SET active = false WHERE id = $1::uuid`, dA)
	got := h.adminHomeDepts(sessionReq("GET", "/", u, nil).Context(), u.ID, "admin")
	if len(got) != 1 || got[0] != adminHomeNoDept {
		t.Fatalf("stillgelegte Stammabteilung muss sperren: %v", got)
	}
}

// W2/W3: Lagerbewegungen und Zeitbuchungen folgen der Stammabteilung.
func TestAdminGate2StockMovesAndTime(t *testing.T) {
	e := newATEnv(t)
	h, u, dA, dB, _, _ := e.adminHome(t)
	req := sessionReq("GET", "/inventory/movements", u, nil)
	var mf movesFilter
	e.must(h.movesScope(req, &mf))
	if mf.scopeAll || len(mf.deps) == 0 || !contains(mf.deps, dA) || contains(mf.deps, dB) {
		t.Fatalf("Lagerbewegungen: %+v", mf)
	}
	var tf timeFilter
	e.must(h.timeScope(sessionReq("GET", "/time", u, nil), &tf))
	if tf.viewAll || !contains(tf.deps, dA) || contains(tf.deps, dB) {
		t.Fatalf("Zeitbuchungen: viewAll=%v deps=%v", tf.viewAll, tf.deps)
	}
	e.adminMode("report")
	mf = movesFilter{}
	e.must(h.movesScope(req, &mf))
	if !mf.scopeAll {
		t.Fatal("report: Lagerbewegungen unverändert")
	}
	tf = timeFilter{}
	e.must(h.timeScope(sessionReq("GET", "/time", u, nil), &tf))
	if !tf.viewAll {
		t.Fatal("report: Zeitbuchungen unverändert")
	}
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

// W4: die App handelt mit der Person, aber nie mit einer Freigabe.
func TestAdminGate2App(t *testing.T) {
	e := newAppAuthEnv(t)
	dA := e.dept("APPA")
	e.exec(`UPDATE users SET role = 'admin', department_id = $2::uuid WHERE id = $1::uuid`, e.uid, dA)
	e.setting(adminHomeSetting, "on")
	adminHomeModeCache.Lock()
	adminHomeModeCache.val = ""
	adminHomeModeCache.Unlock()
	e.warm()
	r := chi.NewRouter()
	r.With(e.h.AppAuth).Get("/api/app/v1/zz", func(w http.ResponseWriter, r *http.Request) {
		act, ok := adminActorOf(r.Context())
		lim := e.h.adminHomeLimit(r)
		if !ok || act.fp != "" || len(lim) == 0 {
			http.Error(w, "kein Akteur", http.StatusTeapot)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	e.router = r
	if rec := e.call("GET", "/api/app/v1/zz", nil, e.key, e.token, "1.0.0"); rec.Code != http.StatusNoContent {
		t.Fatalf("App ohne Freigabe-Akteur: %d %s", rec.Code, rec.Body.String())
	}
}

// W5: der VOLLE Router (Rechte-Tor, Bau-Tor, Abteilungs-Tor) – Bearer eines Administrators mit Stammabteilung.
func TestAdminGate2FullRouter(t *testing.T) {
	e := newATEnv(t)
	_, u, _, _, infA, infB := e.adminHome(t)
	h, root, _ := newAPIV1(e.pool, e.rb)
	t.Cleanup(func() { middleware.SetAccountCheck(nil) }) // gilt für den ganzen Prozess, der Pool ist danach zu
	tok, terr := h.users.IssueToken(&users.User{ID: u.ID, Role: users.Role("admin")}, time.Hour, nil)
	e.must(terr)
	do := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, bytes.NewReader([]byte(body)))
		req.Header.Set("Authorization", "Bearer "+tok)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		w := httptest.NewRecorder()
		root.ServeHTTP(w, req)
		return w
	}
	// Datensatz in der fremden Abteilung ändern: Rechte-Tor weist ab
	if w := do("DELETE", "/api/v1/infrastructure/"+infB, ""); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "Stammabteilung") {
		t.Fatalf("DELETE fremde Anlage: %d %s", w.Code, w.Body.String())
	}
	// Anlegen mit Ziel im Inhalt (Abteilung B): abgewiesen
	for _, p := range []string{"/api/v1/faults", "/api/v1/tickets", "/api/v1/tasks"} {
		w := do("POST", p, `{"title":"zz","description":"x","infrastructure_id":"`+infB+`"}`)
		if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "Stammabteilung") {
			t.Fatalf("POST %s mit fremder Anlage: %d %s", p, w.Code, w.Body.String())
		}
		// Ziel in der Stammabteilung: nicht vom Abteilungs-Tor abgewiesen
		if w := do("POST", p, `{"title":"zz","description":"x","infrastructure_id":"`+infA+`"}`); w.Code == http.StatusForbidden && strings.Contains(w.Body.String(), "Stammabteilung") {
			t.Fatalf("POST %s mit eigener Anlage vom Abteilungs-Tor abgewiesen: %s", p, w.Body.String())
		}
	}
	// report: unverändert
	e.adminMode("report")
	if w := do("DELETE", "/api/v1/infrastructure/"+infB, ""); w.Code == http.StatusForbidden && strings.Contains(w.Body.String(), "Stammabteilung") {
		t.Fatalf("report: %d %s", w.Code, w.Body.String())
	}
}
