package web

import (
	"strings"
	"testing"
)

// Karte „Mitglieder“ auf der Projektseite (Projektmodus B1, Aufgabe 9): Quellen sichtbar, Entfernen
// nur bei „Mitglied“ und nur mit mayManageMembers, Formular „Aufnehmen“ nur mit mayManageMembers;
// Karte „Anlagen im Bau“ nur, wenn es welche gibt. In beiden Rahmen.
func TestProjectMembersRender(t *testing.T) {
	const pid = "0190a000-0000-7000-8000-000000000001"
	const lead = "0190a000-0000-7000-8000-0000000000b1"
	const member = "0190a000-0000-7000-8000-0000000000b2"
	const other = "0190a000-0000-7000-8000-0000000000b3"
	const root = "0190a000-0000-7000-8000-0000000000c1"
	people := []projectPerson{
		{UserID: lead, Name: "Lea Leitung", Source: "Projektleitung"},
		{UserID: "0190a000-0000-7000-8000-0000000000b4", Name: "Gerd Gruppe", Source: "Gruppe „Montage“"},
		{UserID: member, Name: "Max Mitglied", Source: "Mitglied", Removable: true},
	}
	removeLead := `/projects/` + pid + `/members/` + lead + `/delete`
	removeMember := `/projects/` + pid + `/members/` + member + `/delete`
	addForm := `hx-post="/projects/` + pid + `/members"`
	for _, frame := range []bool{false, true} {
		data := func(manage bool, construction []projectConstruction) ProjectDetailData {
			d := ProjectDetailData{
				Project:          ProjectView{ID: pid, Name: "Neue Linie"},
				Members:          people,
				MemberOptions:    []UserOption{{ID: other, Name: "Olga Andere"}},
				CanManageMembers: manage,
				Construction:     construction,
			}
			d.NewFrame = frame
			d.Look = d.Brand.DefaultLook()
			return d
		}
		name := map[bool]string{false: "klassisch", true: "neuer Rahmen"}[frame]

		with := renderFrameForTest(t, "project_detail", data(true, []projectConstruction{{ID: root, Path: "Halle 3 › Linie 4 (neu)"}}))
		for _, want := range []string{`id="project-members-card"`, "Mitglieder", "Lea Leitung", "Projektleitung", "Gerd Gruppe", "Gruppe „Montage“",
			"Max Mitglied", ">Mitglied<", removeMember, addForm, `name="user_id"`, "Olga Andere", "Aufnehmen",
			`id="project-construction-card"`, "Anlagen im Bau", "Halle 3 › Linie 4 (neu)", `href="/infrastructure/` + root + `"`} {
			if !strings.Contains(with, want) {
				t.Errorf("%s, mit Recht: %q fehlt", name, want)
			}
		}
		if strings.Contains(with, removeLead) {
			t.Errorf("%s: Projektleitung hat einen Entfernen-Knopf", name)
		}

		without := renderFrameForTest(t, "project_detail", data(false, nil))
		for _, want := range []string{`id="project-members-card"`, "Lea Leitung", "Max Mitglied", "Mitglied"} {
			if !strings.Contains(without, want) {
				t.Errorf("%s, ohne Recht: %q fehlt", name, want)
			}
		}
		for _, bad := range []string{removeMember, removeLead, addForm, `name="user_id"`, "Olga Andere", `id="project-construction-card"`} {
			if strings.Contains(without, bad) {
				t.Errorf("%s, ohne Recht bzw. ohne Anlage im Bau: %q sichtbar", name, bad)
			}
		}
	}
}

// Nur „Mitglied“ ist entfernbar; die Reihenfolge folgt der Quelle (Leitung zuerst).
func TestProjectPeopleOrder(t *testing.T) {
	in := []projectPerson{
		{UserID: "c", Name: "Carl", Source: "Mitglied"},
		{UserID: "a", Name: "Anna", Source: "Angelegt"},
		{UserID: "b", Name: "Bert", Source: "Projektleitung"},
		{UserID: "d", Name: "Dora", Source: "Gruppe „X“"},
		{UserID: "e", Name: "Emil", Source: "Zuständig"},
	}
	out := sortProjectPeople(in)
	var got []string
	for _, p := range out {
		got = append(got, p.Source)
		if p.Removable != (p.Source == projectSourceMember) {
			t.Errorf("%s: entfernbar = %v", p.Source, p.Removable)
		}
	}
	if strings.Join(got, ",") != "Projektleitung,Zuständig,Angelegt,Gruppe „X“,Mitglied" {
		t.Errorf("Reihenfolge %v", got)
	}
}
