//go:build integration

// Menüband und Kurzansicht der Personenseiten gegen die Labor-Datenbank (Baum und Detail – Paket 3b,
// Aufgabe 17): wer die Kurzansicht sieht, was das Band erlaubt und dass die Schreibwege dasselbe
// prüfen. Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run 'TestUserBrief|TestPeopleActs|TestUserWriteRoutes' ./internal/web/
package web

import (
	"net/http"
	"net/url"
	"testing"

	"pdh/internal/core/users"
)

func (e *srEnv) peopleHandler() {
	e.t.Helper()
	if e.h.users == nil {
		e.h.users = users.NewService(users.NewRepository(e.pool), "test-secret", 1)
	}
}

func TestUserBriefSight(t *testing.T) {
	e := newSREnv(t)
	e.inRepoRoot()
	e.peopleHandler()
	mgr := e.person("brmgr")
	sub := e.person("brsub")
	boss := e.person("brboss", "system.manage_users")
	lone := e.person("brlone")
	e.exec(`UPDATE users SET manager_id = $1::uuid WHERE id = $2::uuid`, mgr, sub)
	e.warm()
	get := func(uid, target string) int {
		w := e.serve("/users/{id}/brief", e.h.UserBriefWeb, e.req("GET", "/users/"+target+"/brief", uid, nil))
		return w.Code
	}
	if c := get(boss, sub); c != http.StatusOK {
		t.Errorf("Verwalter: %d", c)
	}
	if c := get(mgr, sub); c != http.StatusOK {
		t.Errorf("Vorgesetzte: %d", c)
	}
	if c := get(sub, sub); c != http.StatusOK {
		t.Errorf("selbst: %d", c)
	}
	if c := get(lone, sub); c != http.StatusNotFound {
		t.Errorf("Fremde ohne Recht: %d, erwartet 404", c)
	}
	if c := get(boss, "gibtsnicht"); c != http.StatusNotFound {
		t.Errorf("unbekannte Kennung: %d", c)
	}
}

// Das Band zeigt nie mehr, als der Server erlaubt: gleicher Rang oder höher = grau.
func TestPeopleActsRank(t *testing.T) {
	e := newSREnv(t)
	e.peopleHandler()
	boss := e.person("acboss", "system.manage_users", "system.manage_roles")
	adm := e.user("acadm", "admin", false)
	peer := e.person("acpeer")
	e.warm()
	r := e.req("GET", "/users", boss, nil)
	if a := e.h.peopleActsFor(r, ""); !a.NewUser.OK || a.Edit.OK {
		t.Errorf("ohne Auswahl: %+v", a)
	}
	a := e.h.peopleActsFor(r, adm)
	if a.Role.OK || a.Deactivate.OK || a.Password.OK || a.Perms.OK {
		t.Errorf("Admin als Ziel darf nicht frei sein: %+v", a)
	}
	if a.Role.Why == "" || a.Deactivate.Why == "" {
		t.Errorf("graue Tasten ohne Grund: %+v", a)
	}
	if a := e.h.peopleActsFor(r, boss); a.Deactivate.OK || a.Deactivate.Why == "" {
		t.Errorf("sich selbst deaktivieren: %+v", a.Deactivate)
	}
	_ = peer
}

// Finding R5: die Schreibwege prüfen Recht und Rang wie das Band – ohne Rang über dem Ziel 403.
func TestUserWriteRoutesGuarded(t *testing.T) {
	e := newSREnv(t)
	e.inRepoRoot()
	e.peopleHandler()
	boss := e.person("wrboss", "system.manage_users", "system.manage_roles") // Recht ja, Rang nein
	plain := e.person("wrplain")                                             // weder Recht noch Rang
	adm := e.user("wradm", "admin", false)
	e.warm()
	form := url.Values{"role": {"viewer"}, "on": {"1"}, "permission_id": {"x"}, "mode": {"allow"}}
	for _, c := range []struct{ name, method, pattern, path string; fn http.HandlerFunc }{
		{"deaktivieren", "DELETE", "/users/{id}/deactivate-web", "/users/" + adm + "/deactivate-web", e.h.UserDeactivateWeb},
		{"Rolle", "POST", "/users/{id}/role-web", "/users/" + adm + "/role-web", e.h.UserRoleWeb},
		{"Kennwortwechsel", "POST", "/users/{id}/password-change", "/users/" + adm + "/password-change", e.h.UserRequirePasswordChangeWeb},
		{"Einzelrecht", "POST", "/users/{id}/permissions", "/users/" + adm + "/permissions", e.h.UserPermissionSetWeb},
	} {
		for who, uid := range map[string]string{"Verwalter ohne Rang": boss, "ohne Recht": plain} {
			w := e.serve(c.pattern, c.fn, e.req(c.method, c.path, uid, form))
			if w.Code != http.StatusForbidden {
				t.Errorf("%s (%s): HTTP %d, erwartet 403", c.name, who, w.Code)
			}
		}
	}
}

// Rollenbaum (Aufgabe 19): nur mit „Rollen verwalten“; die Auswahl kommt aus ?rolle=, die Rangregel aus Outranks.
func TestRolesTreeIntegration(t *testing.T) {
	e := newSREnv(t)
	e.peopleHandler()
	boss := e.person("rtboss", "system.manage_roles")
	lone := e.person("rtlone")
	e.warm()
	if b := e.peopleBase(lone, "/admin/roles", true); b.People != nil {
		t.Error("Rollenbaum ohne Recht")
	}
	if b := e.peopleBase(boss, "/admin/roles", false); b.People != nil {
		t.Error("klassischer Rahmen bekommt den Rollenbaum")
	}
	b := e.peopleBase(boss, "/admin/roles?rolle=admin", true)
	if b.People == nil || b.People.Kind != "roles" || b.People.Tree == nil || b.People.Tree.Total < 2 {
		t.Fatalf("Rollenbaum fehlt: %+v", b.People)
	}
	if b.People.Role == nil || b.People.Role.Key != "admin" || b.People.Role.CanManage {
		t.Errorf("Rolle admin: %+v", b.People.Role)
	}
	if gs := rolesBandGroups(b); true {
		if lv, _ := peopleItem(gs, "role-level"); lv.Why == "" {
			t.Error("Rang ändern bei höherem Rang nicht grau")
		}
	}
	if b = e.peopleBase(boss, "/admin/roles?rolle=gibtsnicht", true); b.People == nil || b.People.Role != nil {
		t.Errorf("unbekannte Rolle gewählt: %+v", b.People)
	}
}
