//go:build integration

// Personenbaum gegen die Labor-Datenbank (Baum und Detail – Paket 3b, Aufgabe 16): wer sieht
// welche Personen im Baum, Filter nach Abteilung, klassischer Rahmen ohne Baum.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run 'TestPeopleTree|TestUsersFilterAbteilung' ./internal/web/
package web

import (
	"net/http"
	"strings"
	"testing"

	"pdh/internal/core/users"
)

func peopleLeafIDs(n []treeNode, out map[string]bool) {
	for _, x := range n {
		for _, l := range x.Leaves {
			out[l.ID] = true
		}
		peopleLeafIDs(x.Children, out)
	}
}

func (e *srEnv) peopleBase(uid, path string, frame bool) *BaseData {
	e.t.Helper()
	if e.h.users == nil {
		e.h.users = users.NewService(users.NewRepository(e.pool), "test-secret", 1)
	}
	b := &BaseData{NewFrame: frame, Lang: "de"}
	e.h.attachPeopleTree(e.req("GET", path, uid, nil), b)
	return b
}

func TestPeopleTreeSightIntegration(t *testing.T) {
	e := newSREnv(t)
	mgr := e.person("pplmgr")
	sub := e.person("pplsub")
	other := e.person("pplother")
	boss := e.person("pplboss", "system.manage_users")
	lone := e.person("pplone")
	e.exec(`UPDATE users SET manager_id = $1::uuid, department_id = $2::uuid WHERE id = $3::uuid`, mgr, e.dA, sub)
	e.exec(`UPDATE users SET department_id = $1::uuid WHERE id = $2::uuid`, e.dB, other)
	e.warm()

	leaves := func(b *BaseData) map[string]bool {
		out := map[string]bool{}
		if b.People != nil && b.People.Tree != nil {
			peopleLeafIDs(b.People.Tree.Nodes, out)
			if b.People.Tree.NoInfra != nil {
				for _, l := range b.People.Tree.NoInfra.Leaves {
					out[l.ID] = true
				}
			}
		}
		return out
	}

	// Benutzer verwalten: alle Personen, auch die ohne Beziehung
	b := e.peopleBase(boss, "/users", true)
	if got := leaves(b); !got[sub] || !got[other] || !got[mgr] {
		t.Errorf("Verwalter sieht nicht alle: %v", got)
	}
	if st := findPeopleNode(b.People.Tree.Nodes, peopleNodeStr); st == nil || len(st.Leaves) != 2 {
		t.Errorf("ohne „Rollen verwalten“ nur „Übersicht“ und „Abteilungen & Gruppen“ erwartet: %+v", st)
	}

	// Vorgesetzte ohne Recht: nur Unterstellte, keine fremde Abteilung, keine feste Struktur
	b = e.peopleBase(mgr, "/users", true)
	got := leaves(b)
	if !got[sub] || got[other] || got[mgr] || got[boss] {
		t.Errorf("Vorgesetzte sieht: %v", got)
	}
	if findPeopleNode(b.People.Tree.Nodes, peopleNodeStr) != nil {
		t.Error("Struktur ohne Recht sichtbar")
	}
	if findPeopleNode(b.People.Tree.Nodes, e.dB) != nil {
		t.Error("fremde Abteilung ohne sichtbare Person im Baum (G5)")
	}

	// weder Recht noch Unterstellte: kein Baum
	if b = e.peopleBase(lone, "/users", true); b.People != nil {
		t.Error("Baum ohne Sicht")
	}
	// klassischer Rahmen: nie
	if b = e.peopleBase(boss, "/users", false); b.People != nil || b.SideTree() != nil {
		t.Error("klassischer Rahmen bekommt den Baum")
	}
	// eingebettet: kein Baum
	if b = e.peopleBase(boss, "/users?embed=1", true); b.People != nil {
		t.Error("eingebettet mit Baum")
	}
	// Abteilung aus der Adresse wird nur bei bekannter Kennung markiert
	b = e.peopleBase(boss, "/users?abteilung="+e.dA, true)
	if b.People.Dept != e.dA || b.People.Tree.Infra != e.dA {
		t.Errorf("Abteilung nicht gewählt: %q", b.People.Dept)
	}
	b = e.peopleBase(boss, "/users?abteilung=gibtsnicht", true)
	if b.People.Dept != "" {
		t.Errorf("unbekannte Abteilung gewählt: %q", b.People.Dept)
	}
}

func TestUsersFilterAbteilung(t *testing.T) {
	e := newSREnv(t)
	e.inRepoRoot()
	e.h.users = users.NewService(users.NewRepository(e.pool), "test-secret", 1)
	boss := e.person("flboss", "system.manage_users")
	pa := e.person("flpa")
	pc := e.person("flpc")
	pb := e.person("flpb")
	pn := e.person("flpn")
	dChild := e.dept("FLSUB")
	e.exec(`UPDATE departments SET parent_id = $1::uuid WHERE id = $2::uuid`, e.dA, dChild)
	e.exec(`UPDATE users SET department_id = $1::uuid WHERE id = $2::uuid`, e.dA, pa)
	e.exec(`UPDATE users SET department_id = $1::uuid WHERE id = $2::uuid`, dChild, pc)
	e.exec(`UPDATE users SET department_id = $1::uuid WHERE id = $2::uuid`, e.dB, pb)
	e.warm()

	rows := func(q string) string {
		t.Helper()
		w := e.serve("/users", e.h.Users, e.req("GET", "/users"+q, boss, nil))
		if w.Code != http.StatusOK {
			t.Fatalf("%s: HTTP %d %s", q, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	has := func(body, id string) bool { return strings.Contains(body, `id="user-row-`+id+`"`) }
	body := rows("?abteilung=" + e.dA)
	if !has(body, pa) || !has(body, pc) || has(body, pb) || has(body, pn) {
		t.Errorf("Abteilung A samt Unterabteilung: pa=%v pc=%v pb=%v pn=%v", has(body, pa), has(body, pc), has(body, pb), has(body, pn))
	}
	body = rows("?abteilung=" + e.dB)
	if has(body, pa) || has(body, pc) || !has(body, pb) {
		t.Error("Abteilung B zeigt Fremde oder nicht ihre Person")
	}
	body = rows("?abteilung=none")
	if !has(body, pn) || has(body, pa) || has(body, pb) {
		t.Error("ohne Abteilung falsch")
	}
	body = rows("?abteilung=00000000-0000-0000-0000-000000000000")
	if has(body, pa) || has(body, pb) || has(body, pn) {
		t.Error("unbekannte Abteilung zeigt Personen")
	}
	if !strings.Contains(body, "Keine Benutzer gefunden") {
		t.Error("leere Liste ohne Hinweis")
	}
}
