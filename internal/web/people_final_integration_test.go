//go:build integration

// Schlusskorrektur Paket 3b (final-fixes.md): Sicht des Personenbaums gegen die Labor-Datenbank.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run 'TestPeopleFinal' ./internal/web/
package web

import (
	"context"
	"testing"
)

// B1 + K5: ?abteilung= gilt nur für Abteilungen, die der Baum der Person zeigt; die Namen
// übergeordneter Abteilungen bleiben ohne „Benutzer verwalten“ verborgen.
func TestPeopleFinalDeptSight(t *testing.T) {
	e := newSREnv(t)
	mgr := e.person("pfmgr")
	sub := e.person("pfsub")
	boss := e.person("pfboss", "system.manage_users")
	par := e.dept("PFPAR")
	e.exec(`UPDATE departments SET parent_id = $1::uuid WHERE id = $2::uuid`, par, e.dA)
	e.exec(`UPDATE users SET manager_id = $1::uuid, department_id = $2::uuid WHERE id = $3::uuid`, mgr, e.dA, sub)
	e.warm()

	b := e.peopleBase(mgr, "/users", true)
	if findPeopleNode(b.People.Tree.Nodes, par) != nil {
		t.Error("Name der übergeordneten Abteilung ohne Recht sichtbar (K5)")
	}
	if findPeopleNode(b.People.Tree.Nodes, e.dA) == nil {
		t.Error("Abteilung der Unterstellten fehlt")
	}
	for _, d := range []string{e.dB, par, "00000000-0000-0000-0000-000000000001"} {
		if b = e.peopleBase(mgr, "/users?abteilung="+d, true); b.People.Dept != "" {
			t.Errorf("?abteilung=%s ohne Sicht übernommen: %q", d, b.People.Dept)
		}
		if g := peopleViewGroup(b); g.Items[0].Href != "/users" {
			t.Errorf("fremde Abteilung im Link: %s", g.Items[0].Href)
		}
	}
	if b = e.peopleBase(mgr, "/users?abteilung="+e.dA, true); b.People.Dept != e.dA {
		t.Errorf("eigene Abteilung nicht gewählt: %q", b.People.Dept)
	}
	// mit „Benutzer verwalten“ bleiben alle Abteilungen gültig
	for _, d := range []string{e.dA, e.dB, par} {
		if b = e.peopleBase(boss, "/users?abteilung="+d, true); b.People.Dept != d {
			t.Errorf("Verwalter: ?abteilung=%s nicht gewählt: %q", d, b.People.Dept)
		}
	}
}

// B2: eine nicht sichtbare Kennung in ?open= ist von einer unbekannten nicht zu unterscheiden.
func TestPeopleFinalOpenNoOracle(t *testing.T) {
	e := newSREnv(t)
	mgr := e.person("pomgr")
	sub := e.person("posub")
	hidden := e.person("pohid")
	e.exec(`UPDATE users SET manager_id = $1::uuid WHERE id = $2::uuid`, mgr, sub)
	e.warm()

	known := e.peopleBase(mgr, "/users?open="+hidden, true).People
	unknown := e.peopleBase(mgr, "/users?open=00000000-0000-0000-0000-000000000002", true).People
	if known.Person != "" || unknown.Person != "" {
		t.Errorf("Auswahl übernommen: bekannt=%q unbekannt=%q", known.Person, unknown.Person)
	}
	if known.Acts.Edit.Why != unknown.Acts.Edit.Why || known.Acts.Edit.OK != unknown.Acts.Edit.OK {
		t.Errorf("Grund verrät das Konto: %q <> %q", known.Acts.Edit.Why, unknown.Acts.Edit.Why)
	}
	for _, g := range peopleBandGroups(&BaseData{Lang: "de", NewFrame: true, People: known})[0].Items {
		if g.Key == "person-open" && g.Href != "" {
			t.Errorf("Öffnen offen: %+v", g)
		}
	}
	if p := e.peopleBase(mgr, "/users?open="+sub, true).People.Person; p != sub {
		t.Errorf("sichtbare Person nicht gewählt: %q", p)
	}
}

// K1: Fehler beim Lesen der Abteilungszuordnung werden weitergegeben.
func TestPeopleFinalDeptIDsError(t *testing.T) {
	e := newSREnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if m, err := e.h.userDepartmentIDs(ctx); err == nil || m != nil {
		t.Errorf("Fehler verschluckt: %v %v", m, err)
	}
	if m, err := e.h.userDepartmentIDs(context.Background()); err != nil || m == nil {
		t.Errorf("normaler Lauf: %v %v", m, err)
	}
}
