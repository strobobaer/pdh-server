package web

import (
	"strings"
	"testing"

	"pdh/internal/core/users"
)

// Die Widgets der Benutzerverwaltung zählen nur, was die Liste zeigt, und brauchen ihr Recht.
func TestUserOverviewRowsAndRights(t *testing.T) {
	list := []*users.User{
		{ID: "a", FirstName: "Anna", Role: "worker", Active: true},
		{ID: "b", FirstName: "Ben", Active: true},
		{ID: pdhSystemUserID, FirstName: "PDH"},
		{ID: pdhGuestUserID, FirstName: "Gast"},
	}
	depts := map[string]string{"a": "d1"}
	if got := userRowsFrom(list, depts, nil, true, nil); len(got) != 2 {
		t.Fatalf("alle: %+v", got)
	}
	team := userRowsFrom(list, depts, nil, false, map[string]bool{"b": true})
	if len(team) != 1 || team[0].ID != "b" {
		t.Fatalf("nur Unterstellte: %+v", team)
	}
	why := strings.Join(userOpenReasons(team[0], map[string]string{"worker": "Werker"}, "de"), ",")
	if why != "Ohne Abteilung,Ohne Rolle,Nie angemeldet" {
		t.Errorf("offene Punkte: %q", why)
	}
	for _, typ := range []string{"stat_users", "stat_users_never", "list_users_open", "list_users_dept", "list_users_role", "list_users_recent"} {
		d, ok := widgetDef(typ)
		if !ok || d.Perm != permUsersManage || d.load == nil {
			t.Errorf("%s: fehlt oder ohne Recht (%q)", typ, d.Perm)
		}
	}
	if n := len(overviewDefault(overviewUsersKey)); n != 6 {
		t.Errorf("Vorgabe der Übersicht: %d Widgets", n)
	}
	if kind, sel, ok := peoplePageFor(overviewUsersURL, nil); !ok || kind != "people" || sel != "overview" {
		t.Errorf("Baum der Übersicht: %s %s %v", kind, sel, ok)
	}
}
