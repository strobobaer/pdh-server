package rbac

import (
	"slices"
	"testing"
)

func TestCrewScope(t *testing.T) {
	s := twofaSvc()
	s.permCache["leiter"] = map[string]string{"tickets.edit": "werk", "faults.edit": "tech"}
	crew := func(own string, roles ...string) string {
		var o []CrewMember
		for i, r := range roles {
			o = append(o, CrewMember{UserID: "m" + string(rune('0'+i)), Role: r})
		}
		return WithCrew(own, o)
	}
	if _, d := s.Scope("u", crew("admin", "tech"), "tickets.edit"); !slices.Equal(d, []string{"lager"}) {
		t.Errorf("überall mit Abteilung: %v", d)
	}
	if _, d := s.Scope("u", crew("leiter", "admin", "tech"), "tickets.edit"); !slices.Equal(d, []string{"lager"}) {
		t.Errorf("Oberabteilung mit Unterabteilung: %v", d)
	}
	if s.HasPermissionForUser("u", crew("admin", "tech"), "system.manage_users") || s.HasPermissionForUser("u", crew("tech", "admin"), "system.manage_users") {
		t.Error("Recht einer einzelnen Person wirkt")
	}
	if !s.HasPermissionForUser("u", crew("admin", "admin"), "system.manage_users") {
		t.Error("gemeinsames Recht fehlt")
	}
	if s.HasPermissionForUser("u", crew("admin", "unbekannt"), "tickets.edit") || s.HasPermissionForUser("u", "admin"+crewMark, "tickets.edit") {
		t.Error("unbekannte Rolle oder kaputte Marke: kein Recht")
	}
	// beschränkt ohne zweiten Faktor, vor und in der Mannschaft
	if s.HasPermissionForUser("u", crew("admin", Limit("admin", "tech")), "system.manage_users") ||
		s.HasPermissionForUser("u", crew(Limit("admin", "tech"), "admin"), "system.manage_users") {
		t.Error("Beschränkung geht verloren")
	}
	if BaseRole(crew(Limit("admin", "tech"), "tech")) != "admin" || crew("admin") != "admin" {
		t.Error("BaseRole")
	}
	if s.Outranks(crew("admin", "admin"), "tech") {
		t.Error("am Team-Gerät verwaltet niemand Personen")
	}
}
