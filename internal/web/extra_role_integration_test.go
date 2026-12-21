//go:build integration

// Zusatzrolle Keyuser/Administrator (0.82.306): Vergabe nur durch Berechtigte, Abteilungsgrenze des Zusatz-Administrators
// auch bei ausgeschaltetem Schalter, Popup-Freigabe, Abteilungswechsel entzieht.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run 'ExtraRole' ./internal/web/
package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/go-chi/chi/v5"
	"golang.org/x/crypto/bcrypt"

	"pdh/internal/core/users"
)

type xrEnv struct {
	e        *atEnv
	h        *Handler
	router   chi.Router
	dA, dB   string
	home     *users.User // Administrator MIT Stammabteilung A
	free     *users.User // Administrator ohne Stammabteilung
	mu       sync.Mutex
	notified map[string]string
}

func (x *xrEnv) person(name, role, dept string) *users.User {
	e := x.e
	uid := e.user(name, role, false)
	hash, err := bcrypt.GenerateFromPassword([]byte(adminHomePw), bcrypt.MinCost)
	e.must(err)
	e.exec(`UPDATE users SET password_hash = $2, department_id = NULLIF($3, '')::uuid WHERE id = $1::uuid`, uid, string(hash), dept)
	e.t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM record_history WHERE ref_id = $1::uuid OR created_by = $1::uuid`, uid)
	})
	return &users.User{ID: uid, Role: users.Role(role), PasswordHash: string(hash), Active: true, FirstName: name, LastName: "X", Username: name}
}

func newXR(t *testing.T) *xrEnv {
	e := newATEnv(t)
	e.exec(`DELETE FROM auth_throttle`) // Fehlversuche früherer Tests (gleiche Absenderadresse) bremsen sonst die Kennwortprüfung
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM auth_throttle`) })
	h, home, dA, dB, _, _ := e.adminHome(t)
	x := &xrEnv{e: e, h: h, dA: dA, dB: dB, home: home, notified: map[string]string{}}
	h.ssoPersonNoticeFn = func(uid, body string) { x.mu.Lock(); x.notified[uid] = body; x.mu.Unlock() }
	x.free = x.person("xrfree", "admin", "")
	r := chi.NewRouter()
	r.Post("/users/{id}/extra-role", h.UserExtraRoleSave)
	r.Post("/abteilung/freigeben", h.AdminHomeUnlock)
	r.Post("/admin/departments", h.DepartmentSaveWeb)
	r.Post("/admin/departments/{id}/delete", h.DepartmentDeleteWeb)
	r.Post("/admin/groups", h.GroupSaveWeb)
	r.Post("/admin/groups/{id}/delete", h.GroupDeleteWeb)
	r.Post("/users/{id}/groups", h.UserGroupsSaveWeb)
	x.router = r
	e.warm()
	return x
}

func (x *xrEnv) post(actor *users.User, target string, form url.Values) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	x.router.ServeHTTP(w, sessionReq("POST", "/users/"+target+"/extra-role", actor, form))
	return w
}

func (x *xrEnv) extra(uid string) (kind string, areas []string) {
	x.e.must(x.e.pool.QueryRow(x.e.ctx, `SELECT COALESCE(extra_role, ''), extra_role_areas FROM users WHERE id = $1::uuid`, uid).Scan(&kind, &areas))
	return
}

// Nur der Administrator ohne Stammabteilung ernennt den Zusatz-Administrator – nie andere.
func TestExtraRoleAdminAppointOnlyByFullAdmin(t *testing.T) {
	x := newXR(t)
	target := x.person("xrp1", "manager", x.dA)
	mgr := x.person("xrmgr", "manager", x.dA)
	x.e.exec(`UPDATE departments SET manager_id = $1::uuid WHERE id = $2::uuid`, mgr.ID, x.dA)
	x.e.warm()
	form := url.Values{"kind": {"admin"}}
	for name, actor := range map[string]*users.User{"Administrator mit Stammabteilung": x.home, "Vorgesetzte": mgr, "Mitarbeiter": target} {
		if w := x.post(actor, target.ID, form); w.Code != http.StatusForbidden && !strings.Contains(w.Header().Get("Location"), "err=") { // die Person selbst: Ablehnung mit Hinweis
			t.Fatalf("%s darf den Zusatz-Administrator nicht ernennen: %d", name, w.Code)
		}
	}
	if k, _ := x.extra(target.ID); k != "" {
		t.Fatalf("nichts darf gespeichert sein: %q", k)
	}
	if w := x.post(x.free, target.ID, form); w.Code != http.StatusSeeOther || strings.Contains(w.Header().Get("Location"), "err=") {
		t.Fatalf("Administrator ohne Stammabteilung muss ernennen dürfen: %d %s", w.Code, w.Header().Get("Location"))
	}
	if k, _ := x.extra(target.ID); k != "admin" || !x.e.rb.IsExtraAdmin(target.ID) {
		t.Fatalf("Zusatz-Administrator fehlt: %q", k)
	}
	x.mu.Lock()
	_, toAdmin := x.notified[x.home.ID]
	_, toTarget := x.notified[target.ID]
	x.mu.Unlock()
	if !toAdmin || !toTarget {
		t.Fatal("Administratoren und die Person müssen benachrichtigt werden")
	}
	if n := x.e.id(`SELECT count(*)::text FROM record_history WHERE ref_type='user' AND ref_id=$1::uuid AND field_name='Zusatzrolle'`, target.ID); n != "1" {
		t.Fatalf("Historie: %s", n)
	}
}

// Ein Zusatz-Administrator vergibt nie eine Zusatzrolle; niemand ändert die eigene; Ziel braucht Stammabteilung.
func TestExtraRoleNoSelfNoExtraAdminNoDept(t *testing.T) {
	x := newXR(t)
	xa := x.person("xrxa", "manager", x.dA)
	x.e.exec(`UPDATE users SET extra_role='admin', extra_role_dept_id=department_id WHERE id=$1::uuid`, xa.ID)
	other := x.person("xrother", "manager", x.dA)
	nodept := x.person("xrnodept", "manager", "")
	x.e.warm()
	if !x.e.rb.IsExtraAdmin(xa.ID) {
		t.Fatal("Voraussetzung: Zusatz-Administrator geladen")
	}
	if w := x.post(xa, other.ID, url.Values{"kind": {"keyuser"}}); w.Code != http.StatusForbidden {
		t.Fatalf("Zusatz-Administrator darf keine Zusatzrolle vergeben: %d", w.Code)
	}
	// Selbst-Entzug und Selbst-Ernennung (auch durch den Administrator ohne Stammabteilung: Rolle admin trägt keine Zusatzrolle)
	if w := x.post(xa, xa.ID, url.Values{"kind": {"none"}}); w.Code == http.StatusSeeOther && !strings.Contains(w.Header().Get("Location"), "err=") {
		t.Fatalf("Selbst-Entzug muss abgelehnt werden: %s", w.Header().Get("Location"))
	}
	if k, _ := x.extra(xa.ID); k != "admin" {
		t.Fatal("die eigene Zusatzrolle darf sich nicht ändern")
	}
	if w := x.post(x.free, x.free.ID, url.Values{"kind": {"admin"}}); !strings.Contains(w.Header().Get("Location"), "err=") {
		t.Fatalf("Selbst-Ernennung: %s", w.Header().Get("Location"))
	}
	// Person ohne Stammabteilung
	if w := x.post(x.free, nodept.ID, url.Values{"kind": {"admin"}}); !strings.Contains(w.Header().Get("Location"), "err=") {
		t.Fatalf("ohne Stammabteilung keine Zusatzrolle: %s", w.Header().Get("Location"))
	}
	if k, _ := x.extra(nodept.ID); k != "" {
		t.Fatal("nichts gespeichert")
	}
	// Ziel mit Rolle admin
	if w := x.post(x.free, x.home.ID, url.Values{"kind": {"keyuser"}}); !strings.Contains(w.Header().Get("Location"), "err=") {
		t.Fatalf("Administratoren brauchen keine Zusatzrolle: %s", w.Header().Get("Location"))
	}
	// unbekannte Art
	if w := x.post(x.free, other.ID, url.Values{"kind": {"root"}}); !strings.Contains(w.Header().Get("Location"), "err=") {
		t.Fatalf("unbekannte Art: %s", w.Header().Get("Location"))
	}
}

// Keyuser: Vorgesetzte der Abteilung (auch einer übergeordneten) ernennen und entziehen; Bereiche wählbar, Vorgabe alle.
func TestExtraRoleKeyuserBySupervisorAndAreas(t *testing.T) {
	x := newXR(t)
	sup := x.person("xrsup", "manager", "")
	foreignSup := x.person("xrfsup", "manager", "")
	target := x.person("xrkey", "manager", x.dA)
	plain := x.person("xrplain", "manager", x.dA)
	x.e.exec(`UPDATE departments SET manager_id = $1::uuid WHERE id = $2::uuid`, sup.ID, x.dA)
	x.e.exec(`UPDATE departments SET manager_id = $1::uuid WHERE id = $2::uuid`, foreignSup.ID, x.dB)
	// W2: der Vorgesetzte vergibt nur Bereiche, in denen er selbst Bereichsadministrator der Abteilung ist (hier nur faults)
	x.e.exec(`INSERT INTO user_permissions (user_id, permission_id, granted, department_id)
		SELECT $1::uuid, id, true, $2::uuid FROM permissions WHERE key = 'faults.admin'`, sup.ID, x.dA)
	x.e.warm()
	// ein Bereich, den er nicht hat: abgelehnt, nichts gespeichert
	if w := x.post(sup, target.ID, url.Values{"kind": {"keyuser"}, "areas_sent": {"1"}, "areas": {"faults", "tickets"}}); !strings.Contains(w.Header().Get("Location"), "err=") {
		t.Fatalf("Bereich ohne eigenes Recht muss abgelehnt werden: %d %s", w.Code, w.Header().Get("Location"))
	}
	if k, _ := x.extra(target.ID); k != "" {
		t.Fatal("nichts darf gespeichert sein")
	}

	if w := x.post(foreignSup, target.ID, url.Values{"kind": {"keyuser"}}); w.Code != http.StatusForbidden {
		t.Fatalf("Vorgesetzte einer fremden Abteilung: %d", w.Code)
	}
	if w := x.post(plain, target.ID, url.Values{"kind": {"keyuser"}}); w.Code != http.StatusForbidden {
		t.Fatalf("ohne Vorgesetzten-Rolle: %d", w.Code)
	}
	// ausgewählte Bereiche; ein unbekannter und ein gesperrter Bereich werden verworfen
	form := url.Values{"kind": {"keyuser"}, "areas_sent": {"1"}, "areas": {"faults", "mcp", "gibtesnicht"}}
	if w := x.post(sup, target.ID, form); w.Code != http.StatusSeeOther || strings.Contains(w.Header().Get("Location"), "err=") {
		t.Fatalf("Vorgesetzte muss den Keyuser ernennen: %d %s", w.Code, w.Header().Get("Location"))
	}
	k, areas := x.extra(target.ID)
	if k != "keyuser" || len(areas) != 1 || areas[0] != "faults" {
		t.Fatalf("Bereichswahl: %q %v", k, areas)
	}
	// Rechte: faults.admin in A, nichts in B, nichts in anderen Bereichen
	if !x.e.rb.HasPermissionInDepartment(target.ID, "manager", "faults.admin", []string{x.dA}) {
		t.Fatal("Keyuser muss faults.admin in seiner Abteilung haben")
	}
	if x.e.rb.HasPermissionInDepartment(target.ID, "manager", "faults.admin", []string{x.dB}) {
		t.Fatal("nicht in einer fremden Abteilung")
	}
	if x.e.rb.HasPermissionForUser(target.ID, "manager", "tickets.admin") && !x.e.rb.HasPermissionForUser(plain.ID, "manager", "tickets.admin") {
		t.Fatal("nicht gewählter Bereich")
	}
	if x.e.rb.HasPermissionForUser(target.ID, "manager", "system.manage_roles") && !x.e.rb.HasPermissionForUser(plain.ID, "manager", "system.manage_roles") {
		t.Fatal("keine Systemrechte")
	}
	// nur gesendeter Marker ohne Auswahl: Fehler, nichts geändert
	if w := x.post(sup, target.ID, url.Values{"kind": {"keyuser"}, "areas_sent": {"1"}}); !strings.Contains(w.Header().Get("Location"), "err=") {
		t.Fatalf("ohne Bereich: %s", w.Header().Get("Location"))
	}
	if _, areas := x.extra(target.ID); len(areas) != 1 {
		t.Fatal("Bereiche dürfen sich nicht ändern")
	}
	// Vorgabe: alle Bereiche (ohne areas_sent) – für den Vorgesetzten die, die er selbst hat; der Administrator ohne
	// Stammabteilung vergibt alle wählbaren
	if w := x.post(sup, target.ID, url.Values{"kind": {"keyuser"}}); w.Code != http.StatusSeeOther {
		t.Fatalf("Vorgabe: %d", w.Code)
	}
	if _, areas := x.extra(target.ID); len(areas) != 1 || areas[0] != "faults" {
		t.Fatalf("Vorgabe des Vorgesetzten: nur eigene Bereiche: %v", areas)
	}
	if w := x.post(x.free, target.ID, url.Values{"kind": {"keyuser"}}); w.Code != http.StatusSeeOther || strings.Contains(w.Header().Get("Location"), "err=") {
		t.Fatalf("Vorgabe Administrator: %d", w.Code)
	}
	if _, areas := x.extra(target.ID); len(areas) < 5 {
		t.Fatalf("Vorgabe: alle Bereiche: %v", areas)
	}
	for _, a := range []string{"sync", "datanet", "devices", "esppdh", "app", "directory", "leitstand", "mcp", "services"} {
		if _, areas := x.extra(target.ID); slices.Contains(areas, a) {
			t.Fatalf("Bereich %s darf nie vergeben werden: %v", a, areas)
		}
	}
	// Vorgesetzte darf den Zusatz-Administrator weder vergeben noch entziehen
	x.e.exec(`UPDATE users SET extra_role='admin', extra_role_dept_id=department_id WHERE id=$1::uuid`, plain.ID)
	if w := x.post(sup, plain.ID, url.Values{"kind": {"none"}}); w.Code != http.StatusForbidden {
		t.Fatalf("Vorgesetzte entzieht keinen Zusatz-Administrator: %d", w.Code)
	}
	// aber den Keyuser; Fremde nicht
	if w := x.post(foreignSup, target.ID, url.Values{"kind": {"none"}}); w.Code != http.StatusForbidden {
		t.Fatalf("fremde Vorgesetzte: %d", w.Code)
	}
	if w := x.post(sup, target.ID, url.Values{"kind": {"none"}}); w.Code != http.StatusSeeOther || strings.Contains(w.Header().Get("Location"), "err=") {
		t.Fatalf("Entzug durch Vorgesetzte: %d %s", w.Code, w.Header().Get("Location"))
	}
	if k, _ := x.extra(target.ID); k != "" || x.e.rb.HasPermissionInDepartment(target.ID, "manager", "faults.admin", []string{x.dA}) {
		t.Fatal("Entzug muss sofort wirken")
	}
	// Administrator ohne Stammabteilung entzieht den Zusatz-Administrator
	if w := x.post(x.free, plain.ID, url.Values{"kind": {"none"}}); w.Code != http.StatusSeeOther || strings.Contains(w.Header().Get("Location"), "err=") {
		t.Fatalf("Entzug durch Administrator: %d %s", w.Code, w.Header().Get("Location"))
	}
	if k, _ := x.extra(plain.ID); k != "" {
		t.Fatal("Zusatz-Administrator muss entzogen sein")
	}
}

// Abteilungswechsel entzieht die Zusatzrolle sofort (Auslösung), Rechte und Grenze folgen nach dem Neuladen.
func TestExtraRoleDepartmentChangeRevokes(t *testing.T) {
	x := newXR(t)
	p := x.person("xrmove", "manager", x.dA)
	if w := x.post(x.free, p.ID, url.Values{"kind": {"admin"}}); w.Code != http.StatusSeeOther {
		t.Fatal(w.Code)
	}
	if !x.e.rb.IsExtraAdmin(p.ID) {
		t.Fatal("Voraussetzung")
	}
	x.e.exec(`UPDATE users SET department_id = $2::uuid WHERE id = $1::uuid`, p.ID, x.dB)
	if k, _ := x.extra(p.ID); k != "" {
		t.Fatalf("Abteilungswechsel muss die Zusatzrolle entziehen: %q", k)
	}
	if n := x.e.id(`SELECT count(*)::text FROM record_history WHERE ref_type='user' AND ref_id=$1::uuid AND message LIKE '%automatisch entzogen%'`, p.ID); n != "1" {
		t.Fatalf("Historie des automatischen Entzugs: %s", n)
	}
	x.e.warm()
	if x.e.rb.IsExtraAdmin(p.ID) {
		t.Fatal("nach dem Neuladen keine Zusatzrolle mehr")
	}
	// auch der Wechsel über den Namen der Abteilung (Auslösung trg_pdh_users_department_sync) zählt
	q := x.person("xrmove2", "manager", x.dA)
	x.post(x.free, q.ID, url.Values{"kind": {"keyuser"}})
	x.e.exec(`UPDATE users SET department = (SELECT name FROM departments WHERE id = $2::uuid) WHERE id = $1::uuid`, q.ID, x.dB)
	if k, _ := x.extra(q.ID); k != "" {
		t.Fatalf("Wechsel über den Abteilungsnamen: %q", k)
	}
	// Konto stillgelegt oder Rolle admin: der Lader ignoriert die Zusatzrolle
	r2 := x.person("xroff", "manager", x.dA)
	x.post(x.free, r2.ID, url.Values{"kind": {"admin"}})
	x.e.exec(`UPDATE users SET active = false WHERE id = $1::uuid`, r2.ID)
	x.e.warm()
	if x.e.rb.IsExtraAdmin(r2.ID) {
		t.Fatal("stillgelegt: keine Zusatzrolle")
	}
}

func xrExtraAdmin(t *testing.T, x *xrEnv, name string) *users.User {
	t.Helper()
	p := x.person(name, "manager", x.dA)
	if w := x.post(x.free, p.ID, url.Values{"kind": {"admin"}}); w.Code != http.StatusSeeOther {
		t.Fatalf("Zusatz-Administrator anlegen: %d", w.Code)
	}
	return p
}

// Die Grenze gilt für den Zusatz-Administrator immer – bei „aus“, „nur melden“ und „an“; Freigabe per Popup, Bearer nie.
func TestExtraRoleBoundaryIgnoresSwitch(t *testing.T) {
	x := newXR(t)
	h, e := x.h, x.e
	infA, infB := e.infra("XR-A ", x.dA, ""), e.infra("XR-B ", x.dB, "")
	p := xrExtraAdmin(t, x, "xrgate")
	fp := tokenFingerprint("kopf.inhalt.signatur")
	t.Cleanup(func() { adminHomeRevoke(p.ID, "") })
	for _, mode := range []string{"off", "report", "on"} {
		e.adminMode(mode)
		w := httptest.NewRecorder()
		if h.adminHomeGate(w, sessionReq("GET", "/infrastructure/"+infA, p, nil), p) {
			t.Fatalf("%s: eigene Abteilung darf nicht fragen (%d)", mode, w.Code)
		}
		// Hintergrundaufruf (htmx): 403 mit Kopfzeile X-PDH-Unlock und JSON mit den Popup-Texten
		w = httptest.NewRecorder()
		r := sessionReq("POST", "/infrastructure/"+infB+"/edit", p, url.Values{"x": {"1"}})
		r.Header.Set("HX-Request", "true")
		if !h.adminHomeGate(w, r, p) || w.Code != http.StatusForbidden || w.Header().Get("X-PDH-Unlock") != x.dB {
			t.Fatalf("%s: fremde Abteilung muss fragen: %d %v", mode, w.Code, w.Header())
		}
		var out struct {
			NeedsUnlock bool       `json:"needs_unlock"`
			Popup       extraPopup `json:"popup"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || !out.NeedsUnlock || out.Popup.Dept != x.dB || out.Popup.Title == "" || out.Popup.Submit == "" {
			t.Fatalf("%s: Popup-Daten fehlen: %v %s", mode, err, w.Body.String())
		}
		// Seitenaufruf: 403 mit der Seite und den Popup-Daten (keine Weiterleitung)
		w = httptest.NewRecorder()
		pr := sessionReq("GET", "/infrastructure/"+infB, p, nil)
		pr.Header.Set("Accept", "text/html")
		if !h.adminHomeGate(w, pr, p) || w.Code != http.StatusForbidden || w.Header().Get("Location") != "" || w.Header().Get("X-PDH-Unlock") != x.dB { // die Seite selbst prüft TestExtraRolePopupPage
			t.Fatalf("%s: Seitenaufruf muss das Popup zeigen: %d %q hdr=%v", mode, w.Code, w.Header().Get("Location"), w.Header())
		}
		// Bearer: nur Stammabteilung, nie Freigabe
		w = httptest.NewRecorder()
		br := withUser(httptest.NewRequest("GET", "/infrastructure/"+infB, nil), p) // ohne Cookie-Sitzung
		br.Header.Set("Authorization", "Bearer x")
		br = br.WithContext(withAdminActorWay(br.Context(), p.ID, "", adminWayBearer, br.URL.Path))
		if !h.adminHomeGate(w, br, p) || w.Code != http.StatusForbidden || w.Header().Get("X-PDH-Unlock") != "" {
			t.Fatalf("%s: Bearer darf nie freigeben: %d", mode, w.Code)
		}
	}
	// Datensatz-Entscheidung und Sicht folgen derselben Grenze, auch bei „aus“
	e.adminMode("off")
	ctx := withAdminActorWay(context.Background(), p.ID, fp, adminWayCookie, "/faults")
	if !h.adminHomeBlocksDepts(ctx, p.ID, "manager", []string{x.dB}) {
		t.Fatal("fremde Abteilung muss für den Zusatz-Administrator sperren")
	}
	if h.adminHomeBlocksDepts(ctx, p.ID, "manager", []string{x.dA}) {
		t.Fatal("eigene Abteilung darf nicht sperren")
	}
	if deps := h.adminHomeDepts(ctx, p.ID, "manager"); len(deps) == 0 {
		t.Fatal("Sicht muss auf die Stammabteilung begrenzt sein")
	}
	// ohne handelnde Person (Hintergrundlauf): frei
	if h.adminHomeBlocksDepts(context.Background(), p.ID, "manager", []string{x.dB}) {
		t.Fatal("Hintergrundläufe bleiben frei")
	}
	// das Recht in der fremden Abteilung gilt nicht (hasPermIn), in der eigenen schon
	req := sessionReq("GET", "/x", p, nil)
	if h.hasPermIn(req, "tickets.edit", []string{x.dB}) {
		t.Fatal("Recht an fremder Abteilung darf nicht gelten")
	}
	if !h.hasPermIn(req, "tickets.edit", []string{x.dA}) {
		t.Fatal("Recht an der eigenen Abteilung muss gelten")
	}
	// Weitergabe von Rechten: nie „überall“, nur in der eigenen Abteilung
	if h.mayGrant(req, "tickets.edit") {
		t.Fatal("Zusatz-Administrator gibt nie überall weiter")
	}
	if h.mayGrantIn(req, "tickets.edit", x.dB) || !h.mayGrantIn(req, "tickets.edit", x.dA) {
		t.Fatal("Weitergabe nur in der eigenen Abteilung")
	}
	// Ein normaler Administrator ohne Stammabteilung bleibt unberührt
	if h.adminHomeBlocksDepts(withAdminActorWay(context.Background(), x.free.ID, fp, adminWayCookie, "/faults"), x.free.ID, "admin", []string{x.dB}) {
		t.Fatal("Administrator ohne Stammabteilung bleibt frei")
	}
}

// Popup-Freigabe: falsches Kennwort 403, richtiges gibt die Abteilung 15 Minuten frei; danach läuft die Aktion durch.
func TestExtraRolePopupUnlock(t *testing.T) {
	x := newXR(t)
	h, e := x.h, x.e
	infB := e.infra("XR-B2 ", x.dB, "")
	p := xrExtraAdmin(t, x, "xrpop")
	e.adminMode("off")
	t.Cleanup(func() { adminHomeRevoke(p.ID, "") })
	post := func(pw string) (*httptest.ResponseRecorder, map[string]any) {
		w := httptest.NewRecorder()
		x.router.ServeHTTP(w, sessionReq("POST", "/abteilung/freigeben", p, url.Values{"popup": {"1"}, "dept": {x.dB}, "password": {pw}}))
		var out map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w, out
	}
	if w, out := post("falsch"); w.Code != http.StatusForbidden || out["ok"] != false {
		t.Fatalf("falsches Kennwort: %d %v", w.Code, out)
	}
	if w, out := post(""); w.Code != http.StatusForbidden || out["ok"] != false {
		t.Fatalf("leeres Kennwort: %d %v", w.Code, out)
	}
	gate := func() bool {
		w := httptest.NewRecorder()
		r := sessionReq("POST", "/infrastructure/"+infB+"/edit", p, url.Values{"x": {"1"}})
		r.Header.Set("HX-Request", "true")
		return h.adminHomeGate(w, r, p)
	}
	if !gate() {
		t.Fatal("ohne Freigabe muss die Grenze greifen")
	}
	if w, out := post(adminHomePw); w.Code != http.StatusOK || out["ok"] != true {
		t.Fatalf("richtiges Kennwort: %d %v", w.Code, out)
	}
	if gate() {
		t.Fatal("nach der Freigabe läuft die Aktion durch")
	}
	// ungültige Abteilung
	w := httptest.NewRecorder()
	x.router.ServeHTTP(w, sessionReq("POST", "/abteilung/freigeben", p, url.Values{"popup": {"1"}, "dept": {"kaputt"}, "password": {adminHomePw}}))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("ungültige Abteilung: %d", w.Code)
	}
	// ein Mitarbeiter ohne Zusatzrolle bekommt die Seite bei „aus“ nicht
	m := x.person("xrnorm", "manager", x.dA)
	w = httptest.NewRecorder()
	x.router.ServeHTTP(w, sessionReq("POST", "/abteilung/freigeben", m, url.Values{"popup": {"1"}, "dept": {x.dB}, "password": {adminHomePw}}))
	if w.Code != http.StatusNotFound {
		t.Fatalf("ohne Zusatzrolle und bei „aus“ gibt es die Freigabe nicht: %d", w.Code)
	}
}

// Ein Administrator mit Stammabteilung und der Schalter bleiben wie bisher (Schalter „aus“: keine Grenze).
func TestExtraRoleHomeAdminUnchanged(t *testing.T) {
	x := newXR(t)
	x.e.adminMode("off")
	ctx := withAdminActorWay(context.Background(), x.home.ID, "fp", adminWayCookie, "/faults")
	if x.h.adminHomeBlocksDepts(ctx, x.home.ID, "admin", []string{x.dB}) {
		t.Fatal("bei „aus“ gilt für Administratoren mit Stammabteilung keine Grenze")
	}
	x.e.adminMode("on")
	if !x.h.adminHomeBlocksDepts(ctx, x.home.ID, "admin", []string{x.dB}) {
		t.Fatal("bei „an“ gilt sie")
	}
}
