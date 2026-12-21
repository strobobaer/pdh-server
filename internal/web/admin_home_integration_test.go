//go:build integration

// Administrator mit Stammabteilung und Rechte-Hierarchie in den Empfängerlisten (0.82.280).
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run 'AdminHome|RecipientHierarchy' ./internal/web/
package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"

	"pdh/internal/core/rbac"
	"pdh/internal/core/users"
)

const adminHomePw = "Geheim-12345"

func (e *atEnv) adminHome(t *testing.T) (*Handler, *users.User, string, string, string, string) {
	t.Helper()
	dA, dB := e.dept("AHA"), e.dept("AHB")
	infA, infB := e.infra("AH-A ", dA, ""), e.infra("AH-B ", dB, "")
	uid := e.user("ahadmin", "admin", false)
	hash, err := bcrypt.GenerateFromPassword([]byte(adminHomePw), bcrypt.MinCost)
	e.must(err)
	e.exec(`UPDATE users SET password_hash = $2, department_id = $3::uuid WHERE id = $1::uuid`, uid, string(hash), dA)
	e.setting(adminHomeSetting, "on")
	// Die Netz-Erkennung eines früheren Tests darf nicht nachwirken: Zeile fehlt = Vorgabe (0.82.303).
	e.exec(`DELETE FROM app_settings WHERE key = $1`, keyAuthAutoNets)
	adminHomeModeCache.Lock()
	adminHomeModeCache.val = "" // Zwischenspeicher des Schalters leeren
	adminHomeModeCache.Unlock()
	e.warm()
	h := &Handler{db: e.pool, rbac: e.rb, tmpl: loadTestTemplates(t)}
	u := &users.User{ID: uid, Role: users.Role("admin"), PasswordHash: string(hash), Active: true, FirstName: "T", LastName: "U"}
	return h, u, dA, dB, infA, infB
}

// sessionReq: Anfrage mit Benutzer und Sitzungs-Cookie (Fingerabdruck wie in authMiddleware).
func sessionReq(method, path string, u *users.User, form url.Values) *http.Request {
	var r *http.Request
	if form != nil {
		r = httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	} else {
		r = httptest.NewRequest(method, path, nil)
	}
	r.AddCookie(&http.Cookie{Name: "pdh_token", Value: "kopf.inhalt.signatur"})
	r = r.WithContext(context.WithValue(r.Context(), "user", u))
	return withSessionFingerprint(r)
}

func TestAdminHomeGateAndUnlock(t *testing.T) {
	e := newATEnv(t)
	h, u, _, dB, infA, infB := e.adminHome(t)
	fp := tokenFingerprint("kopf.inhalt.signatur")
	t.Cleanup(func() {
		adminHomeGrants.Lock()
		delete(adminHomeGrants.m, adminHomeGrantKey(u.ID, fp, dB))
		adminHomeGrants.Unlock()
	})

	// eigene Abteilung: keine Nachfrage
	w := httptest.NewRecorder()
	if h.adminHomeGate(w, sessionReq("GET", "/infrastructure/"+infA, u, nil), u) {
		t.Fatalf("Stammabteilung darf nicht fragen (%d)", w.Code)
	}
	// fremde Abteilung: Weiterleitung auf die Kennwortabfrage
	w = httptest.NewRecorder()
	if !h.adminHomeGate(w, sessionReq("GET", "/infrastructure/"+infB, u, nil), u) || w.Code != http.StatusFound {
		t.Fatalf("fremde Abteilung muss fragen: %d", w.Code)
	}
	if loc := w.Header().Get("Location"); !strings.HasPrefix(loc, "/abteilung/freigeben?dept="+dB) {
		t.Fatalf("falsche Weiterleitung: %s", loc)
	}
	// falsches Kennwort: keine Freigabe
	w = httptest.NewRecorder()
	h.AdminHomeUnlock(w, sessionReq("POST", "/abteilung/freigeben", u, url.Values{"dept": {dB}, "next": {"/infrastructure/" + infB}, "password": {"falsch"}}))
	if w.Code != http.StatusForbidden {
		t.Fatalf("falsches Kennwort: %d", w.Code)
	}
	w = httptest.NewRecorder()
	if !h.adminHomeGate(w, sessionReq("GET", "/infrastructure/"+infB, u, nil), u) {
		t.Fatal("nach falschem Kennwort darf nichts freigegeben sein")
	}
	// richtiges Kennwort: Freigabe, danach keine Nachfrage mehr
	w = httptest.NewRecorder()
	h.AdminHomeUnlock(w, sessionReq("POST", "/abteilung/freigeben", u, url.Values{"dept": {dB}, "next": {"/infrastructure/" + infB}, "password": {adminHomePw}}))
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/infrastructure/"+infB {
		t.Fatalf("richtiges Kennwort: %d %s", w.Code, w.Header().Get("Location"))
	}
	w = httptest.NewRecorder()
	if h.adminHomeGate(w, sessionReq("GET", "/infrastructure/"+infB, u, nil), u) {
		t.Fatal("nach der Freigabe darf nicht mehr gefragt werden")
	}
	// andere Sitzung: nicht freigegeben
	r2 := httptest.NewRequest("GET", "/infrastructure/"+infB, nil)
	r2.AddCookie(&http.Cookie{Name: "pdh_token", Value: "anderes.token.xyz"})
	r2 = withSessionFingerprint(r2.WithContext(context.WithValue(r2.Context(), "user", u)))
	if !h.adminHomeGate(httptest.NewRecorder(), r2, u) {
		t.Fatal("eine andere Sitzung hat keine Freigabe")
	}
	// Seiten ohne Abteilung fragen nie
	if h.adminHomeGate(httptest.NewRecorder(), sessionReq("GET", "/core/settings", u, nil), u) {
		t.Fatal("Einstellungen fragen nie")
	}
	// außerhalb von „on“ gibt es die Seite nicht
	adminHomeModeCache.Lock()
	adminHomeModeCache.val = "report"
	adminHomeModeCache.at = adminHomeModeCache.at.Add(1e12)
	adminHomeModeCache.Unlock()
	w = httptest.NewRecorder()
	h.AdminHomeUnlock(w, sessionReq("GET", "/abteilung/freigeben?dept="+dB, u, nil))
	if w.Code != http.StatusNotFound {
		t.Fatalf("Seite außerhalb von „on“: %d", w.Code)
	}
}

// Lesefehler im Modus „on“: fail-closed (503), nie „keine Einschränkung“.
func TestAdminHomeReadErrorFailsClosed(t *testing.T) {
	e := newATEnv(t)
	h, u, _, _, _, infB := e.adminHome(t)
	dead, err := pgxpool.New(e.ctx, os.Getenv("PDH_TEST_DSN"))
	e.must(err)
	dead.Close() // jede Abfrage scheitert
	bad := &Handler{db: dead, rbac: h.rbac, tmpl: h.tmpl}
	adminHomeModeCache.Lock()
	adminHomeModeCache.val, adminHomeModeCache.at = "on", time.Now() // Schalter „on“ aus dem Zwischenspeicher
	adminHomeModeCache.Unlock()
	w := httptest.NewRecorder()
	if !bad.adminHomeGate(w, sessionReq("GET", "/infrastructure/"+infB, u, nil), u) || w.Code != http.StatusServiceUnavailable {
		t.Fatalf("Lesefehler muss 503 liefern: %d", w.Code)
	}
	if deps := bad.adminHomeDepts(sessionReq("GET", "/", u, nil).Context(), u.ID, "admin"); len(deps) != 1 || deps[0] != adminHomeNoDept {
		t.Fatalf("Lesefehler muss die Sicht sperren: %v", deps)
	}
}

// „Nur SSO“ sperrt das Kennwort der Abteilungsfreigabe nicht (Bestätigung der eigenen Sitzung, keine Anmeldung).
func TestAdminHomeMethodNotSSOSubject(t *testing.T) {
	if ssoMethodSubject("abteilung-freigeben") {
		t.Fatal("abteilung-freigeben muss bei „Nur SSO“ erlaubt sein")
	}
}

func TestAdminHomeScopeRestricted(t *testing.T) {
	e := newATEnv(t)
	h, u, dA, dB, _, _ := e.adminHome(t)
	with, err := h.deptScopeForErr(sessionReq("GET", "/", u, nil).Context(), u.ID, "admin")
	e.must(err)
	if with == nil || with.All || len(with.Departments) == 0 {
		t.Fatalf("Sitzung: Einschränkung erwartet, ist %+v", with)
	}
	in := map[string]bool{}
	for _, d := range with.Departments {
		in[d] = true
	}
	if !in[dA] || in[dB] {
		t.Fatalf("nur die Stammabteilung erwartet: %v", with.Departments)
	}
	// ohne Sitzung (Hintergrundlauf): keine Einschränkung
	if s, _ := h.deptScopeForErr(context.Background(), u.ID, "admin"); s != nil && !s.All {
		t.Fatalf("ohne Sitzung keine Einschränkung: %+v", s)
	}
	// ohne Stammabteilung: keine Einschränkung
	e.exec(`UPDATE users SET department_id = NULL WHERE id = $1::uuid`, u.ID)
	if s, _ := h.deptScopeForErr(sessionReq("GET", "/", u, nil).Context(), u.ID, "admin"); s != nil && !s.All {
		t.Fatalf("ohne Stammabteilung keine Einschränkung: %+v", s)
	}
}

func TestRecipientHierarchy(t *testing.T) {
	e := newATEnv(t)
	dA := e.dept("RCA")
	e.setting(rbac.HierarchySetting, "on")        // RefreshCache liest den Schalter aus der Datenbank
	all := e.user("rcall", "viewer", false)       // faults.edit überall
	scoped := e.user("rcdept", "viewer", false)   // faults.edit nur in einer Abteilung
	denied := e.user("rcdeny", "viewer", false)   // faults.edit und Verbot faults.view
	direct := e.user("rcdirect", "viewer", false) // faults.view ausdrücklich
	e.grant(all, "faults.edit", "", true)
	e.grant(scoped, "faults.edit", dA, true)
	e.grant(denied, "faults.edit", "", true)
	e.grant(denied, "faults.view", "", false)
	e.grant(direct, "faults.view", "", true)
	e.warm()
	h := &Handler{db: e.pool, rbac: e.rb}
	got := map[string]bool{}
	for _, id := range h.usersWithPerm(e.ctx, "faults.view", "") {
		got[id] = true
	}
	if !got[all] || !got[direct] {
		t.Errorf("abgeleitet und ausdrücklich müssen Empfänger sein: %v (all=%s direct=%s impl=%v)", got, all, direct, h.permImpliers("faults.view"))
	}
	if got[scoped] {
		t.Error("Einzelerlaubnis mit Abteilung darf nicht als „überall“ zählen")
	}
	if got[denied] {
		t.Error("Verbot am Zielrecht geht vor")
	}
	// Rolle mit faults.edit überall: Verbot am Ableitungsrecht nimmt es, Einzelrecht mit Abteilung engt ein
	roleKey := "rcrole" + e.sfx
	e.exec(`INSERT INTO roles (key, label) VALUES ($1, 'RC')`, roleKey)
	e.t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM users WHERE role = $1`, roleKey)
		_, _ = e.pool.Exec(bg, `DELETE FROM roles WHERE key = $1`, roleKey)
	})
	e.exec(`INSERT INTO role_permissions (role_id, permission_id) SELECT r.id, p.id FROM roles r, permissions p WHERE r.key = $1 AND p.key = 'faults.edit'`, roleKey)
	viaRole := e.user("rcrole1", roleKey, false)
	roleDeny := e.user("rcrole2", roleKey, false)
	roleNarrow := e.user("rcrole3", roleKey, false)
	e.grant(roleDeny, "faults.edit", "", false)
	e.grant(roleNarrow, "faults.edit", dA, true)
	e.warm()
	got = map[string]bool{}
	for _, id := range h.usersWithPerm(e.ctx, "faults.view", "") {
		got[id] = true
	}
	if !got[viaRole] {
		t.Error("Rolle mit faults.edit überall: Empfänger erwartet")
	}
	if got[roleDeny] {
		t.Error("Verbot am Ableitungsrecht (faults.edit) muss die Ableitung nehmen")
	}
	if got[roleNarrow] {
		t.Error("Rolle überall, Person nur in einer Abteilung: darf nicht als „überall“ zählen")
	}
	// Abwesenheiten genehmigen: ausdrückliche Freigabe zählt, Verbot nicht
	ap, dn := e.user("rcapp", "viewer", false), e.user("rcnoapp", "viewer", false)
	e.grant(ap, "absences.approve", "", true)
	e.grant(dn, "absences.approve", "", false)
	req := e.user("rcreq", "viewer", false)
	ids := map[string]bool{}
	for _, id := range h.absenceApprovers(e.ctx, req) {
		ids[id] = true
	}
	if !ids[ap] || ids[dn] {
		t.Errorf("Genehmiger: %v", ids)
	}
}
