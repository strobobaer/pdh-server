//go:build integration

// Zusatz-Administrator, Prüfbefunde (0.82.306): Abteilungsbaum (K1), Systemfunktionen (K2), Personen im eigenen Baum (K3),
// Zwischenspeicher der Zusatzrollen (W1), Vorgesetzte (W2). Aufruf: PDH_TEST_DSN=... go test -tags integration -run ExtraRoleGuard ./internal/web/
package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"pdh/internal/core/users"
)

func (x *xrEnv) deptPost(actor *users.User, form url.Values) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	x.router.ServeHTTP(w, sessionReq("POST", "/admin/departments", actor, form))
	return w
}

func (x *xrEnv) deptDelete(actor *users.User, id string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	x.router.ServeHTTP(w, sessionReq("POST", "/admin/departments/"+id+"/delete", actor, url.Values{}))
	return w
}

func (x *xrEnv) deptExists(id string) bool {
	return x.e.id(`SELECT EXISTS (SELECT 1 FROM departments WHERE id = $1::uuid)::text`, id) == "true"
}

func (x *xrEnv) deptByName(name string) string {
	var id string
	_ = x.e.pool.QueryRow(x.e.ctx, `SELECT id::text FROM departments WHERE name = $1`, name).Scan(&id)
	return id
}

// K1: Der Zusatz-Administrator ändert den Abteilungsbaum nur unterhalb seiner Stammabteilung – bei jedem Schalterstand,
// nie mit Kennwort; die eigene Stammabteilung nie; Vorgesetzte und „global“ nie.
func TestExtraRoleGuardTreeBoundary(t *testing.T) {
	x := newXR(t)
	e := x.e
	p := xrExtraAdmin(t, x, "xrtree")
	child := e.id(`INSERT INTO departments (name, parent_id) VALUES ($1, $2::uuid) RETURNING id::text`, "XRK1c"+e.sfx, x.dA)
	e.t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM departments WHERE name LIKE 'XRK1%'`) })
	mgrPerson := x.person("xrk1mgr", "manager", x.dA)
	for _, mode := range []string{"off", "report", "on"} {
		e.adminMode(mode)
		n := func(s string) string { return "XRK1" + mode + s + e.sfx }
		// anlegen: unter der Stammabteilung ja
		if w := x.deptPost(p, url.Values{"name": {n("a")}, "parent_id": {x.dA}}); strings.Contains(w.Header().Get("Location"), "err=") || x.deptByName(n("a")) == "" {
			t.Fatalf("%s: unter der Stammabteilung anlegen: %s", mode, w.Header().Get("Location"))
		}
		// anlegen: ohne Elternabteilung (Wurzel) und unter fremder Abteilung nein
		x.deptPost(p, url.Values{"name": {n("root")}})
		x.deptPost(p, url.Values{"name": {n("fremd")}, "parent_id": {x.dB}})
		if x.deptByName(n("root")) != "" || x.deptByName(n("fremd")) != "" {
			t.Fatalf("%s: außerhalb der Stammabteilung darf nichts entstehen", mode)
		}
		// die eigene Stammabteilung ändern: nein
		x.deptPost(p, url.Values{"id": {x.dA}, "name": {n("umbenannt")}})
		if x.e.id(`SELECT name FROM departments WHERE id = $1::uuid`, x.dA) == n("umbenannt") {
			t.Fatalf("%s: die eigene Stammabteilung darf er nicht ändern", mode)
		}
		// Umhängen nach draußen: nein; innerhalb: ja
		x.deptPost(p, url.Values{"id": {child}, "name": {"XRK1c" + e.sfx}, "parent_id": {x.dB}})
		if e.id(`SELECT parent_id::text FROM departments WHERE id = $1::uuid`, child) != x.dA {
			t.Fatalf("%s: Umhängen nach draußen muss scheitern", mode)
		}
		x.deptPost(p, url.Values{"id": {child}, "name": {"XRK1c" + e.sfx}, "description": {mode}, "parent_id": {x.dA}})
		if e.id(`SELECT description FROM departments WHERE id = $1::uuid`, child) != mode {
			t.Fatalf("%s: Ändern innerhalb des Baums muss gehen", mode)
		}
		// Vorgesetzte und „global“ bleiben, wie sie sind
		x.deptPost(p, url.Values{"id": {child}, "name": {"XRK1c" + e.sfx}, "parent_id": {x.dA}, "manager_id": {mgrPerson.ID}})
		x.deptPost(p, url.Values{"id": {child}, "name": {"XRK1c" + e.sfx}, "parent_id": {x.dA}, "is_global": {"on"}})
		if e.id(`SELECT COALESCE(manager_id::text, '') || is_global::text FROM departments WHERE id = $1::uuid`, child) != "false" {
			t.Fatalf("%s: Vorgesetzte und global dürfen sich nicht ändern", mode)
		}
		// Vorgesetzte setzt nur der Administrator ohne Stammabteilung
		x.deptPost(x.home, url.Values{"id": {child}, "name": {"XRK1c" + e.sfx}, "parent_id": {x.dA}, "manager_id": {mgrPerson.ID}})
		if e.id(`SELECT COALESCE(manager_id::text, '') FROM departments WHERE id = $1::uuid`, child) != "" {
			t.Fatalf("%s: Administrator mit Stammabteilung setzt keinen Vorgesetzten", mode)
		}
		x.deptPost(x.free, url.Values{"id": {child}, "name": {"XRK1c" + e.sfx}, "parent_id": {x.dA}, "manager_id": {mgrPerson.ID}})
		if e.id(`SELECT COALESCE(manager_id::text, '') FROM departments WHERE id = $1::uuid`, child) != mgrPerson.ID {
			t.Fatalf("%s: Administrator ohne Stammabteilung muss den Vorgesetzten setzen dürfen", mode)
		}
		e.exec(`UPDATE departments SET manager_id = NULL WHERE id = $1::uuid`, child)
	}
	// Löschen: Stammabteilung, übergeordnete und fremde nein; darunterliegende ja
	for _, id := range []string{x.dA, x.dB} {
		x.deptDelete(p, id)
		if !x.deptExists(id) {
			t.Fatalf("Abteilung %s darf er nicht löschen", id)
		}
	}
	// Im Bereich der Stammabteilung eines Administrators (hier dA) verlangt die bestehende Regel zusätzlich das frische Kennwort.
	w := x.deptDelete(p, child)
	if !x.deptExists(child) || !strings.Contains(w.Header().Get("Location"), "err=") {
		t.Fatalf("im Bereich eines Administrators nur mit frischem Kennwort: %s", w.Header().Get("Location"))
	}
	// Ohne Administrator-Stammabteilung im Baum: unterhalb löschen ja, die Stammabteilung nie
	home2 := e.id(`INSERT INTO departments (name) VALUES ($1) RETURNING id::text`, "XRK1h"+e.sfx)
	child2 := e.id(`INSERT INTO departments (name, parent_id) VALUES ($1, $2::uuid) RETURNING id::text`, "XRK1k"+e.sfx, home2)
	p2 := x.person("xrtree2", "manager", home2)
	if w := x.post(x.free, p2.ID, url.Values{"kind": {"admin"}}); w.Code != http.StatusSeeOther {
		t.Fatal(w.Code)
	}
	x.deptDelete(p2, home2)
	if !x.deptExists(home2) {
		t.Fatal("die eigene Stammabteilung löscht er nie")
	}
	if w := x.deptDelete(p2, child2); strings.Contains(w.Header().Get("Location"), "err=") || x.deptExists(child2) {
		t.Fatalf("unterhalb löschen muss gehen: %s", w.Header().Get("Location"))
	}
}

// K1/W1: Fällt die Stammabteilung weg, entfällt die Zusatzrolle sofort (Rechte neu geladen) und die Grenze wird nie
// zu „überall“ (fail-closed), auch wenn der Zwischenspeicher noch nicht neu gelesen ist.
func TestExtraRoleGuardHomeGoneFailClosed(t *testing.T) {
	x := newXR(t)
	e := x.e
	home := e.dept("XRHG")
	inner := e.id(`INSERT INTO departments (name, parent_id) VALUES ($1, $2::uuid) RETURNING id::text`, "XRHGi"+e.sfx, home)
	p := x.person("xrhg", "manager", inner)
	if w := x.post(x.free, p.ID, url.Values{"kind": {"admin"}}); w.Code != http.StatusSeeOther {
		t.Fatal(w.Code)
	}
	if !e.rb.IsExtraAdmin(p.ID) {
		t.Fatal("Voraussetzung")
	}
	// Löschen über die Oberfläche (vom Administrator ohne Stammabteilung): Rechte sofort neu
	if w := x.deptDelete(x.free, inner); strings.Contains(w.Header().Get("Location"), "err=") {
		t.Fatalf("Löschen: %s", w.Header().Get("Location"))
	}
	if e.rb.IsExtraAdmin(p.ID) {
		t.Fatal("nach dem Löschen der Stammabteilung darf es keine Zusatzrolle mehr geben (sofort)")
	}
	if k, _ := x.extra(p.ID); k != "" {
		t.Fatalf("Spalten müssen geleert sein: %q", k)
	}
	if all, _ := e.rb.Scope(p.ID, "manager", "system.manage_users"); all {
		t.Fatal("kein „überall“ ohne Zusatzrolle")
	}
	// Zwischenspeicher noch alt (Löschen auf anderem Weg): die Grenze sperrt alles statt nichts
	q := x.person("xrhg2", "manager", home)
	x.post(x.free, q.ID, url.Values{"kind": {"admin"}})
	e.exec(`UPDATE users SET department_id = NULL WHERE id = $1::uuid`, q.ID) // ohne RefreshCache
	ctx := withAdminActorWay(context.Background(), q.ID, tokenFingerprint("kopf.inhalt.signatur"), adminWayCookie, "/faults")
	if e.rb.IsExtraAdmin(q.ID) {
		// Zwischenspeicher noch alt: Grenze darf nicht „keine“ sein
		if deps := x.h.adminHomeDepts(ctx, q.ID, "manager"); len(deps) == 0 || deps[0] != adminHomeNoDept {
			t.Fatalf("ohne Stammabteilung muss die Sicht leer sein, nicht unbeschränkt: %v", deps)
		}
	}
	// spätestens nach dem Zeitraum des Nachladens ist die Zusatzrolle weg (Wege ohne RefreshCache)
	deadline := time.Now().Add(10 * time.Second)
	for e.rb.IsExtraAdmin(q.ID) && time.Now().Before(deadline) {
		time.Sleep(200 * time.Millisecond)
	}
	if e.rb.IsExtraAdmin(q.ID) {
		t.Fatal("der Zwischenspeicher der Zusatzrollen muss sich selbst erneuern")
	}
}

// K2: Keine Systemfunktionen für den Zusatz-Administrator (auch nicht Rollen und Rechte verwalten), Abteilungsarbeit schon.
func TestExtraRoleGuardNoSystemRights(t *testing.T) {
	x := newXR(t)
	p := xrExtraAdmin(t, x, "xrsys")
	rb := x.e.rb
	for _, k := range []string{"system.manage_roles", "system.backup", "system.admin_home_switch", "system.server_config", "system.security",
		"users.system", "devices.admin", "services.terminal", "mcp.admin", "users.extra_role_admin", "users.extra_role_keyuser"} {
		if rb.HasPermissionForUser(p.ID, "manager", k) {
			t.Errorf("%s darf der Zusatz-Administrator nicht haben", k)
		}
	}
	for _, k := range []string{"system.manage_users", "faults.admin", "tickets.admin"} {
		if !rb.HasPermissionForUser(p.ID, "manager", k) {
			t.Errorf("%s soll er haben", k)
		}
	}
	r := withUser(httptest.NewRequest("GET", "/admin/roles", nil), p)
	if x.h.canManageRoles(r) {
		t.Fatal("Rollenverwaltung ist für den Zusatz-Administrator gesperrt")
	}
	if !x.h.canManageUsers(r) {
		t.Fatal("Benutzerverwaltung bleibt")
	}
}

// K3: Personen ändert der Zusatz-Administrator nur im eigenen Baum – sonst Kennwort-Popup (403 + X-PDH-Unlock) oder 403;
// Administratoren und Personen ohne Abteilung nie; auch bei Schalter „aus“.
func TestExtraRoleGuardUserScope(t *testing.T) {
	x := newXR(t)
	e := x.e
	p := xrExtraAdmin(t, x, "xruser")
	inA := x.person("xruinA", "viewer", x.dA)
	inB := x.person("xruinB", "viewer", x.dB)
	noDept := x.person("xrunone", "viewer", "")
	adm := x.person("xruadm", "admin", x.dA)
	fp := tokenFingerprint("kopf.inhalt.signatur")
	t.Cleanup(func() { adminHomeRevoke(p.ID, "") })
	try := func(mode, target string) *httptest.ResponseRecorder {
		e.adminMode(mode)
		w := httptest.NewRecorder()
		r := sessionReq("POST", "/users/"+target+"/password-change", p, url.Values{"x": {"1"}})
		r.Header.Set("HX-Request", "true")
		if !x.h.adminHomeGate(w, r, p) {
			w.Code = 0 // durchgelassen
		}
		return w
	}
	for _, mode := range []string{"off", "report", "on"} {
		if w := try(mode, inA.ID); w.Code != 0 {
			t.Fatalf("%s: Person im eigenen Baum muss durchgehen: %d", mode, w.Code)
		}
		if w := try(mode, inB.ID); w.Code != http.StatusForbidden || w.Header().Get("X-PDH-Unlock") != x.dB {
			t.Fatalf("%s: fremde Abteilung braucht das Kennwort-Fenster: %d %v", mode, w.Code, w.Header())
		}
		if w := try(mode, noDept.ID); w.Code != http.StatusForbidden || w.Header().Get("X-PDH-Unlock") != "" {
			t.Fatalf("%s: Person ohne Abteilung nie: %d %v", mode, w.Code, w.Header())
		}
		if w := try(mode, adm.ID); w.Code != http.StatusForbidden || w.Header().Get("X-PDH-Unlock") != "" {
			t.Fatalf("%s: Administrator nie: %d %v", mode, w.Code, w.Header())
		}
	}
	// lesen bleibt frei
	e.adminMode("on")
	if x.h.adminHomeGate(httptest.NewRecorder(), sessionReq("GET", "/users/"+inB.ID, p, nil), p) {
		t.Fatal("Lesen darf nicht fragen")
	}
	// nach der Freigabe der Abteilung per Kennwort geht es
	adminHomeGrant(p.ID, fp, x.dB)
	if w := try("on", inB.ID); w.Code != 0 {
		t.Fatalf("nach der Freigabe muss es gehen: %d", w.Code)
	}
	adminHomeRevoke(p.ID, "")
	// neue Abteilung beim Speichern: nur im eigenen Baum
	nameA, nameB := e.id(`SELECT name FROM departments WHERE id = $1::uuid`, x.dA), e.id(`SELECT name FROM departments WHERE id = $1::uuid`, x.dB)
	w := httptest.NewRecorder()
	if x.h.extraUserGuard(w, sessionReq("POST", "/users/save-web", p, url.Values{"x": {"1"}}), inA.ID, nameA) {
		t.Fatalf("eigene Abteilung als Ziel muss gehen: %d", w.Code)
	}
	w = httptest.NewRecorder()
	if !x.h.extraUserGuard(w, sessionReq("POST", "/users/save-web", p, url.Values{"x": {"1"}}), inA.ID, nameB) || w.Code != http.StatusForbidden {
		t.Fatalf("fremde Abteilung als Ziel muss fragen: %d", w.Code)
	}
	w = httptest.NewRecorder()
	if !x.h.extraUserGuard(w, sessionReq("POST", "/users/save-web", p, url.Values{"x": {"1"}}), "", nameB) || w.Code != http.StatusForbidden {
		t.Fatalf("Neuanlage in fremder Abteilung muss fragen: %d", w.Code)
	}
	// Bearer/Karte: keine Freigabe möglich
	w = httptest.NewRecorder()
	br := withUser(httptest.NewRequest("POST", "/users/"+inB.ID+"/password-change", nil), p)
	if !x.h.extraUserGuard(w, br, inB.ID, "") || w.Code != http.StatusForbidden || w.Header().Get("X-PDH-Unlock") != "" {
		t.Fatalf("ohne Sitzung nie eine Freigabe: %d", w.Code)
	}
	// andere Personen sind vom Wächter nicht betroffen
	if x.h.extraUserGuard(httptest.NewRecorder(), sessionReq("POST", "/users/"+inB.ID+"/password-change", x.free, url.Values{"x": {"1"}}), inB.ID, nameB) {
		t.Fatal("Administrator ohne Stammabteilung wird nicht gebremst")
	}
}

// Die Auslösung leert die Zusatzrolle auch beim Stilllegen und bei der Rolle „admin“ – sie lebt bei der Rückkehr nicht wieder auf.
func TestExtraRoleGuardTriggerClearsAndStaysCleared(t *testing.T) {
	x := newXR(t)
	e := x.e
	a := xrExtraAdmin(t, x, "xrtr1")
	e.exec(`UPDATE users SET active = false WHERE id = $1::uuid`, a.ID)
	if k, _ := x.extra(a.ID); k != "" {
		t.Fatalf("stillgelegt: Spalte muss leer sein: %q", k)
	}
	e.exec(`UPDATE users SET active = true WHERE id = $1::uuid`, a.ID)
	e.warm()
	if e.rb.IsExtraAdmin(a.ID) {
		t.Fatal("beim Reaktivieren darf nichts wieder aufleben")
	}
	b := xrExtraAdmin(t, x, "xrtr2")
	e.exec(`UPDATE users SET role = 'admin' WHERE id = $1::uuid`, b.ID)
	e.exec(`UPDATE users SET role = 'manager' WHERE id = $1::uuid`, b.ID)
	e.warm()
	if k, _ := x.extra(b.ID); k != "" || e.rb.IsExtraAdmin(b.ID) {
		t.Fatalf("Rolle admin und zurück: keine Wiederkehr: %q", k)
	}
	c := xrExtraAdmin(t, x, "xrtr3")
	e.exec(`UPDATE users SET department_id = $2::uuid WHERE id = $1::uuid`, c.ID, x.dB)
	e.exec(`UPDATE users SET department_id = $2::uuid WHERE id = $1::uuid`, c.ID, x.dA)
	e.warm()
	if k, _ := x.extra(c.ID); k != "" || e.rb.IsExtraAdmin(c.ID) {
		t.Fatalf("Abteilungswechsel und zurück: keine Wiederkehr: %q", k)
	}
	if n := e.id(`SELECT count(*)::text FROM record_history WHERE ref_type='user' AND ref_id=$1::uuid AND message LIKE '%automatisch entzogen%'`, a.ID); n != "1" {
		t.Fatalf("Historie: %s", n)
	}
}
