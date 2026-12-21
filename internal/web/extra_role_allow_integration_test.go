//go:build integration

// Zusatz-Administrator, dritte Prüfung (0.82.306): Erlaubnisliste statt Sperrliste, Abteilungsumfang statt „überall“,
// keine Kurzschlüsse „überall“ (N1/N2), Schnittstelle (N3), Abteilungsname (W-a), Gruppen (W-b).
// Aufruf: PDH_TEST_DSN=... go test -tags integration -run ExtraRoleAllow ./internal/web/
package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"pdh/internal/core/users"
)

// xrExtraAdminRole: Zusatz-Administrator mit einer schwachen Grundrolle (die Rolle „manager“ hat selbst viele Rechte überall).
func xrExtraAdminRole(t *testing.T, x *xrEnv, name, role string) *users.User {
	t.Helper()
	p := x.person(name, role, x.dA)
	if w := x.post(x.free, p.ID, url.Values{"kind": {"admin"}}); w.Code != http.StatusSeeOther {
		t.Fatalf("Zusatz-Administrator anlegen: %d", w.Code)
	}
	return p
}

// N1/N2: Jeder Kurzschluss „überall“ greift beim Zusatz-Administrator nicht – er legt keine firmenweiten Regeln,
// Einstellungen oder Freigaben an.
func TestExtraRoleAllowNoEverywhereShortcuts(t *testing.T) {
	x := newXR(t)
	p := xrExtraAdminRole(t, x, "xrall", "viewer")
	rb := x.e.rb
	r := func() *http.Request { return withUser(httptest.NewRequest("GET", "/x", nil), p) }

	// Erlaubnisliste: nur Abteilungsumfang, nie „überall“
	for _, k := range []string{"inventory.view", "tickets.edit", "forms.create", "system.manage_users"} {
		if roleAll, _ := rb.Scope("", "viewer", k); roleAll {
			continue // die Grundrolle hat das Recht selbst überall
		}
		if all, deps := rb.Scope(p.ID, "viewer", k); all || len(deps) == 0 || deps[0] != x.dA || deps[len(deps)-1] != x.dA {
			t.Errorf("%s: erwartet nur die Stammabteilung, bekam all=%v deps=%v", k, all, deps)
		}
	}
	// Systemfunktionen: nichts, auch nicht in der Stammabteilung
	for _, k := range []string{"import.write", "esppdh.ota", "hmi.manage", "printers.manage", "directory.credentials", "company.edit",
		"fieldsets.manage", "categories.manage", "costcenters.manage", "forms.slides", "forms.admin", "timetracking.admin",
		"terminal.slides.release", "sync.edit"} {
		if roleAll, _ := rb.Scope("", "viewer", k); roleAll {
			continue
		}
		if rb.HasPermissionForUser(p.ID, "viewer", k) {
			if all, deps := rb.Scope(p.ID, "viewer", k); all || len(deps) > 0 {
				t.Errorf("%s darf der Zusatz-Administrator nicht haben: %v %v", k, all, deps)
			}
		}
	}

	if x.h.stockPermAll(r(), "inventory.view") || x.h.stockPermAll(r(), "inventory.book") {
		t.Error("stockPermAll: kein „überall“ im Lager")
	}
	if all, deps, ok, err := x.h.permScopeOf(context.Background(), p, "inventory.view"); err != nil || all || !ok || len(deps) == 0 {
		t.Errorf("permScopeOf: nur die Abteilungen des Baums, nie alle: all=%v deps=%v ok=%v err=%v", all, deps, ok, err)
	}
	if x.h.formsAll(r(), "forms.view") || x.h.formsAll(r(), "forms.create") || x.h.formsAll(r(), "forms.admin") {
		t.Error("formsAll: keine Firmendokumente")
	}
	if x.h.hasPermEverywhere(r(), permSaverRelease) {
		t.Error("hasPermEverywhere: keine Freigabe von Folien für alle")
	}
	if x.h.timeAdminEverywhere(r()) {
		t.Error("timeAdminEverywhere: keine firmenweiten Zeiteinstellungen")
	}
	if x.h.mayRuleDepts(r(), nil) || x.h.mayRuleDepts(r(), []string{x.dA}) {
		t.Error("mayRuleDepts: keine firmenweiten und keine Protokoll-Regeln")
	}
}

// Auch nach der Kennwort-Freigabe einer fremden Abteilung bekommt er keine Systemfunktion; die Abteilungsarbeit gilt dort.
func TestExtraRoleAllowGrantKeepsAllowlist(t *testing.T) {
	x := newXR(t)
	p := xrExtraAdminRole(t, x, "xrgr", "viewer")
	fp := tokenFingerprint("kopf.inhalt.signatur")
	adminHomeGrant(p.ID, fp, x.dB)
	t.Cleanup(func() { adminHomeRevoke(p.ID, "") })
	rb := x.e.rb
	if !rb.HasPermissionInDepartment(p.ID, "viewer", "tickets.edit", []string{x.dB}) {
		t.Fatal("freigegebene Abteilung muss für Abteilungsarbeit gelten")
	}
	if rb.HasPermissionInDepartment(p.ID, "viewer", "hmi.manage", []string{x.dB}) || rb.HasPermissionForUser(p.ID, "viewer", "import.write") {
		t.Fatal("Systemfunktionen bleiben auch nach der Freigabe gesperrt")
	}
	adminHomeRevoke(p.ID, "")
	if rb.HasPermissionInDepartment(p.ID, "viewer", "tickets.edit", []string{x.dB}) {
		t.Fatal("nach dem Entzug gilt die Abteilung nicht mehr")
	}
}

// N3: Schnittstelle – Benutzer anlegen und deaktivieren nur in der Stammabteilung, nie mit Fenster (403).
func TestExtraRoleAllowAPIUsers(t *testing.T) {
	x := newXR(t)
	e := x.e
	p := xrExtraAdmin(t, x, "xrapi")
	x.h.users = users.NewService(users.NewRepository(e.pool), "test", 1) // userByID liest über den Benutzerdienst
	nameA := e.id(`SELECT name FROM departments WHERE id = $1::uuid`, x.dA)
	nameB := e.id(`SELECT name FROM departments WHERE id = $1::uuid`, x.dB)
	inA := x.person("xrapiA", "viewer", x.dA)
	inB := x.person("xrapiB", "viewer", x.dB)
	adm := x.person("xrapiAdm", "admin", x.dA)
	req := func() *http.Request { return withUser(httptest.NewRequest("POST", "/api/v1/users/register", nil), p) }
	reg := func(dept string) (int, string) {
		return x.h.apiUserRegister(req(), &users.CreateUserInput{Username: "xrapin" + e.sfx, FirstName: "A", LastName: "B", Role: "viewer", Department: dept})
	}
	if c, m := reg(nameA); c != 0 {
		t.Fatalf("Anlegen in der Stammabteilung muss gehen: %d %s", c, m)
	}
	if c, _ := reg(nameB); c != http.StatusForbidden {
		t.Fatalf("Anlegen in fremder Abteilung: 403 erwartet, bekam %d", c)
	}
	if c, _ := reg(""); c != http.StatusForbidden {
		t.Fatalf("Anlegen ohne Abteilung: 403 erwartet, bekam %d", c)
	}
	if c, _ := reg("XRAPI-gibt-es-nicht"); c != http.StatusForbidden {
		t.Fatalf("Anlegen mit unbekannter Abteilung: 403 erwartet, bekam %d", c)
	}
	if c, m := x.h.apiExtraUserGuard(withUser(httptest.NewRequest("DELETE", "/api/v1/users/"+inA.ID, nil), p), inA.ID, nil, ""); c != 0 {
		t.Fatalf("Deaktivieren in der Stammabteilung muss gehen: %d %s", c, m)
	}
	if c, m := x.h.apiExtraUserGuard(withUser(httptest.NewRequest("DELETE", "/api/v1/users/"+inB.ID, nil), p), inB.ID, nil, ""); c != http.StatusForbidden {
		t.Fatalf("Schutz: fremde Abteilung muss 403 geben, bekam %d %s", c, m)
	}
	if _, _, c, _ := x.h.apiUserDeactivate(withUser(httptest.NewRequest("DELETE", "/api/v1/users/"+inB.ID, nil), p), inB.ID); c != http.StatusForbidden {
		t.Fatalf("Deaktivieren in fremder Abteilung: 403 erwartet, bekam %d", c)
	}
	if _, _, c, _ := x.h.apiUserDeactivate(withUser(httptest.NewRequest("DELETE", "/api/v1/users/"+adm.ID, nil), p), adm.ID); c != http.StatusForbidden {
		t.Fatalf("Administrator deaktivieren: 403 erwartet, bekam %d", c)
	}
}

// W-a: Ein unbekannter oder stillgelegter Abteilungsname legt nichts an und wird abgelehnt; ohne Abteilung nie.
func TestExtraRoleAllowUserDepartmentName(t *testing.T) {
	x := newXR(t)
	e := x.e
	p := xrExtraAdmin(t, x, "xrdn")
	nameA := e.id(`SELECT name FROM departments WHERE id = $1::uuid`, x.dA)
	inactive := e.id(`INSERT INTO departments (name, parent_id, active) VALUES ($1, $2::uuid, false) RETURNING id::text`, "XRDN-still"+e.sfx, x.dA)
	_ = inactive
	e.t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM departments WHERE name LIKE 'XRDN%'`) })
	target := x.person("xrdntarget", "viewer", x.dA)
	count := func() string { return e.id(`SELECT count(*)::text FROM departments`) }
	before := count()
	guard := func(id, dept string) (bool, int) {
		w := httptest.NewRecorder()
		blocked := x.h.extraUserGuard(w, sessionReq("POST", "/users/save-web", p, url.Values{"x": {"1"}}), id, dept)
		return blocked, w.Code
	}
	if b, c := guard(target.ID, nameA); b {
		t.Fatalf("bestehende aktive Abteilung im Baum muss gehen: %d", c)
	}
	for _, dept := range []string{"XRDN-neu-" + e.sfx, "XRDN-still" + e.sfx, ""} {
		if b, c := guard(target.ID, dept); !b || c != http.StatusForbidden {
			t.Fatalf("Abteilung %q muss abgelehnt werden (403), bekam blocked=%v code=%d", dept, b, c)
		}
		if b, c := guard("", dept); !b || c != http.StatusForbidden {
			t.Fatalf("Neuanlage mit Abteilung %q muss abgelehnt werden (403), bekam blocked=%v code=%d", dept, b, c)
		}
	}
	if count() != before {
		t.Fatal("es darf keine Abteilung entstehen")
	}
}

// W-b: Gruppen und Mitglieder nur aus dem eigenen Baum; die Mitgliedschaften in fremden Gruppen bleiben beim Speichern.
func TestExtraRoleAllowGroups(t *testing.T) {
	x := newXR(t)
	e := x.e
	p := xrExtraAdmin(t, x, "xrgrp")
	x.h.users = users.NewService(users.NewRepository(e.pool), "test", 1) // UserGroupsSaveWeb liest die Person
	gA := e.id(`INSERT INTO user_groups (name, department_id) VALUES ($1, $2::uuid) RETURNING id::text`, "XRG-A"+e.sfx, x.dA)
	gB := e.id(`INSERT INTO user_groups (name, department_id) VALUES ($1, $2::uuid) RETURNING id::text`, "XRG-B"+e.sfx, x.dB)
	gN := e.id(`INSERT INTO user_groups (name) VALUES ($1) RETURNING id::text`, "XRG-N"+e.sfx)
	e.t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM user_group_members WHERE group_id IN (SELECT id FROM user_groups WHERE name LIKE 'XRG-%')`)
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM user_groups WHERE name LIKE 'XRG-%'`)
	})
	inA := x.person("xrgA", "viewer", x.dA)
	inB := x.person("xrgB", "viewer", x.dB)
	post := func(path string, form url.Values) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		x.router.ServeHTTP(w, sessionReq("POST", path, p, form))
		return w
	}
	members := func(g string) string {
		return e.id(`SELECT count(*)::text FROM user_group_members WHERE group_id = $1::uuid`, g)
	}
	// anlegen/ändern: Gruppe im eigenen Baum mit Person im eigenen Baum geht
	post("/admin/groups", url.Values{"id": {gA}, "name": {"XRG-A" + e.sfx}, "department_id": {x.dA}, "member_ids": {inA.ID}})
	if members(gA) != "1" {
		t.Fatal("Gruppe im eigenen Baum mit eigener Person muss gehen")
	}
	// fremde Gruppe, fremde Abteilung, fremde Person, Gruppe ohne Abteilung: nichts
	if w := post("/admin/groups", url.Values{"id": {gB}, "name": {"XRG-B" + e.sfx}, "department_id": {x.dB}, "member_ids": {inA.ID}}); w.Code != http.StatusForbidden || members(gB) != "0" {
		t.Fatalf("fremde Gruppe: %d", w.Code)
	}
	if w := post("/admin/groups", url.Values{"id": {gA}, "name": {"XRG-A" + e.sfx}, "department_id": {x.dB}}); w.Code != http.StatusForbidden {
		t.Fatalf("Gruppe in fremde Abteilung verschieben: %d", w.Code)
	}
	if w := post("/admin/groups", url.Values{"id": {gA}, "name": {"XRG-A" + e.sfx}, "department_id": {x.dA}, "member_ids": {inB.ID}}); w.Code != http.StatusForbidden || members(gA) != "1" {
		t.Fatalf("fremde Person als Mitglied: %d", w.Code)
	}
	if w := post("/admin/groups", url.Values{"id": {gA}, "name": {"XRG-A" + e.sfx}, "department_id": {x.dA}, "lead_id": {inB.ID}}); w.Code != http.StatusForbidden {
		t.Fatalf("fremde Person als Leitung: %d", w.Code)
	}
	if w := post("/admin/groups", url.Values{"id": {gN}, "name": {"XRG-N" + e.sfx}, "department_id": {x.dA}}); w.Code != http.StatusForbidden {
		t.Fatalf("Gruppe ohne Abteilung ändern: %d", w.Code)
	}
	// löschen
	for _, g := range []string{gB, gN} {
		if post("/admin/groups/"+g+"/delete", url.Values{}); e.id(`SELECT count(*)::text FROM user_groups WHERE id = $1::uuid`, g) != "1" {
			t.Fatalf("fremde Gruppe %s darf nicht gelöscht werden", g)
		}
	}
	// Gruppen einer Person: nur Gruppen des Baums; Mitgliedschaft in der fremden Gruppe bleibt
	e.exec(`INSERT INTO user_group_members (group_id, user_id) VALUES ($1::uuid, $2::uuid)`, gB, inA.ID)
	if w := post("/users/"+inA.ID+"/groups", url.Values{"group_ids": {gB}}); w.Code != http.StatusForbidden {
		t.Fatalf("fremde Gruppe wählen: %d", w.Code)
	}
	post("/users/"+inA.ID+"/groups", url.Values{"group_ids": {gA}})
	if e.id(`SELECT count(*)::text FROM user_group_members WHERE user_id = $1::uuid AND group_id = $2::uuid`, inA.ID, gB) != "1" {
		t.Fatal("die Mitgliedschaft in der fremden Gruppe darf nicht entfernt werden")
	}
	if e.id(`SELECT count(*)::text FROM user_group_members WHERE user_id = $1::uuid AND group_id = $2::uuid`, inA.ID, gA) != "1" {
		t.Fatal("die gewählte Gruppe im eigenen Baum muss gesetzt sein")
	}
}

// Kontoübernahme: Kennwort, E-Mail, Rolle einer Person mit mehr Rechten, als der Zusatz-Administrator hat, und die Vergabe
// einer stärkeren Rolle sind gesperrt; Chat-Moderation bleibt ihm verwehrt.
func TestExtraRoleAllowAccountTakeoverAndChat(t *testing.T) {
	x := newXR(t)
	e := x.e
	p := xrExtraAdmin(t, x, "xrtake")
	weak := x.person("xrtweak", "viewer", x.dA)
	strong := x.person("xrtstrong", "viewer", x.dA)
	e.exec(`INSERT INTO user_permissions (user_id, permission_id, granted, department_id)
		SELECT $1::uuid, id, true, NULL FROM permissions WHERE key = 'system.backup'`, strong.ID)
	e.warm()
	guard := func(target string, role string) (bool, int) {
		w := httptest.NewRecorder()
		r := sessionReq("POST", "/users/"+target+"/password-change", p, url.Values{"role": {role}})
		return x.h.extraUserGuardRole(w, r, target, nil, role), w.Code
	}
	if b, c := guard(weak.ID, ""); b {
		t.Fatalf("Person mit geringeren Rechten muss änderbar sein: %d", c)
	}
	if b, c := guard(weak.ID, "viewer"); b {
		t.Fatalf("Rolle mit geringeren Rechten muss vergebbar sein: %d", c)
	}
	if b, c := guard(strong.ID, ""); !b || c != http.StatusForbidden {
		t.Fatalf("Person mit Einzelrecht außerhalb der eigenen Rechte: 403 erwartet, bekam blocked=%v %d", b, c)
	}
	if b, c := guard(weak.ID, "admin"); !b || c != http.StatusForbidden {
		t.Fatalf("Rolle admin vergeben: 403 erwartet, bekam blocked=%v %d", b, c)
	}
	// Neuanlage mit der Rolle admin über die Schnittstelle
	x.h.users = users.NewService(users.NewRepository(e.pool), "test", 1)
	nameA := e.id(`SELECT name FROM departments WHERE id = $1::uuid`, x.dA)
	if c, _ := x.h.apiUserRegister(withUser(httptest.NewRequest("POST", "/api/v1/users/register", nil), p),
		&users.CreateUserInput{Username: "xrtake" + e.sfx, FirstName: "A", LastName: "B", Role: "admin", Department: nameA}); c != http.StatusForbidden {
		t.Fatalf("Neuanlage mit Rolle admin: 403 erwartet, bekam %d", c)
	}
	// Chat-Moderation: nur Administratoren, nicht der Zusatz-Administrator
	if x.h.isChatAdmin(withUser(httptest.NewRequest("GET", "/chat", nil), p)) {
		t.Fatal("Zusatz-Administrator darf den Chat nicht firmenweit moderieren")
	}
	if !x.h.isChatAdmin(withUser(httptest.NewRequest("GET", "/chat", nil), x.free)) {
		t.Fatal("Administrator moderiert weiter")
	}
}