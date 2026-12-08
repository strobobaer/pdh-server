package web

import (
	"strings"
	"testing"
)

func peopleItem(gs []ribbonGroup, key string) (ribbonItem, bool) {
	for _, g := range gs {
		for _, it := range g.Items {
			if it.Key == key {
				return it, true
			}
		}
	}
	return ribbonItem{}, false
}

// Band „Person“ und „Abteilung“: jede Taste ist immer da, was die Person nicht darf, ist grau mit Grund.
func TestPeopleBandGroups(t *testing.T) {
	b := &BaseData{Lang: "de", NewFrame: true, People: &peopleFrame{Kind: "people", Person: "u1", Page: "user"}}
	b.People.Acts = peopleActs{NewUser: workAct{OK: true}, Edit: workAct{OK: true},
		Perms: workAct{Why: "Dafür fehlt das Recht."}, Role: workAct{Why: "Rang zu niedrig."}}
	gs := peopleBandGroups(b)
	if len(gs) < 2 || gs[0].Label != "Person" || gs[1].Label != "Abteilung" {
		t.Fatalf("Gruppen: %+v", gs)
	}
	edit, ok := peopleItem(gs, "person-edit")
	if !ok || edit.Why != "" || edit.Action != "rec-tab" || edit.Arg != "master" {
		t.Errorf("Bearbeiten auf der Detailseite: %+v", edit)
	}
	perms, _ := peopleItem(gs, "person-perms")
	if perms.Why == "" || perms.Href != "" || perms.Action != "" {
		t.Errorf("Rechte grau erwartet: %+v", perms)
	}
	role, _ := peopleItem(gs, "person-role")
	if role.Why != "Rang zu niedrig." {
		t.Errorf("Rolle: %+v", role)
	}
	nu, _ := peopleItem(gs, "person-new")
	if nu.Href != "/users?neu=1" {
		t.Errorf("Neu: %+v", nu)
	}
	// ohne Auswahl sind die Tasten der Person grau
	b.People.Person = ""
	gs = peopleBandGroups(b)
	if e, _ := peopleItem(gs, "person-edit"); e.Why == "" {
		t.Errorf("ohne Person nicht grau: %+v", e)
	}
	// aus der Liste führt „Bearbeiten“ zur Detailseite
	b.People.Person, b.People.Page = "u1", "users"
	gs = peopleBandGroups(b)
	if e, _ := peopleItem(gs, "person-edit"); e.Href != "/users/u1?tab=master" {
		t.Errorf("Bearbeiten aus der Liste: %+v", e)
	}
}

// Jede Aktion des Personenbands gibt es im Skript (ribbonActions).
func TestRibbonActionsPeople(t *testing.T) {
	b := &BaseData{Lang: "de", NewFrame: true, People: &peopleFrame{Kind: "people", Person: "u1", Page: "user"}}
	b.People.Acts = peopleActs{NewUser: workAct{OK: true}, Edit: workAct{OK: true}, Perms: workAct{OK: true},
		Role: workAct{OK: true}, Deactivate: workAct{OK: true}, Password: workAct{OK: true}}
	known := map[string]bool{}
	for _, a := range ribbonActions {
		known[a] = true
	}
	for _, g := range pageActionsByPage(b).Band {
		for _, it := range g.Items {
			if it.Action != "" && !known[it.Action] {
				t.Errorf("%s: Aktion %q nicht in ribbonActions", it.Key, it.Action)
			}
		}
	}
}

// Reiter der Person im Menüband entsprechen der Vorlage user_detail.gohtml.
func TestUserDetailTabsMatchTemplate(t *testing.T) {
	src := readTemplate(t, "user_detail.gohtml")
	for _, tab := range userDetailTabs(true, true, true, true, true) {
		if !strings.Contains(src, `data-tab="`+tab.Key+`"`) {
			t.Errorf("Reiter %q fehlt in user_detail.gohtml", tab.Key)
		}
	}
}

// Neuer Rahmen: keine zweite Überschrift an der Person (die Reiterleiste bleibt im Dokument, worktree.css blendet sie aus).
func TestUserDetailNewFrame(t *testing.T) {
	n := peopleRender(t, "user_detail", "manage", true)
	if strings.Contains(n, "<h1") || !strings.Contains(n, `class="rec-tabs"`) {
		t.Error("neuer Rahmen: <h1 da oder rec-tabs fehlt")
	}
	c := peopleRender(t, "user_detail", "manage", false)
	if !strings.Contains(c, "<h1") || !strings.Contains(c, `class="rec-tabs"`) {
		t.Error("klassisch: <h1 oder rec-tabs fehlt")
	}
}

// Kurzansicht: Eckdaten und die Menüband-Gruppen für genau diese Person.
func TestUserBriefTemplate(t *testing.T) {
	base := loadTestTemplates(t)
	d := userBriefData{ID: "u1", Name: "Eva Muster", Username: "eva", Role: "Manager", Dept: "Instandhaltung", Email: "eva@example.org",
		Groups: []ribbonGroup{{Label: "Person", Items: []ribbonItem{{Key: "person-edit", Label: "Bearbeiten", Icon: "ti-edit"}}}}}
	var sb strings.Builder
	if err := base.ExecuteTemplate(&sb, "user-brief", d); err != nil {
		t.Fatal(err)
	}
	out := sb.String()
	for _, want := range []string{`data-wa-brief-for="u1"`, "Eva Muster", "Instandhaltung", "wa-brief-ribbon", "Bearbeiten"} {
		if !strings.Contains(out, want) {
			t.Errorf("Kurzansicht ohne %q", want)
		}
	}
}

// Aufgabe 18: „Ansichten“ Liste | Organigramm – die gewählte Abteilung bleibt, das Organigramm nur mit Recht.
func TestPeopleViewGroup(t *testing.T) {
	b := &BaseData{Lang: "de", NewFrame: true, People: &peopleFrame{Kind: "people", Page: "users", Dept: "d1",
		Acts: peopleActs{Org: workAct{OK: true}, Chart: workAct{OK: true}}}}
	gs := peopleBandGroups(b)
	g := gs[len(gs)-1]
	if g.Label != "Ansichten" || len(g.Items) != 2 {
		t.Fatalf("Gruppe: %+v", g)
	}
	if !g.Items[0].On || g.Items[0].Href != "/users?abteilung=d1" || g.Items[1].Href != "/admin/orgchart?abteilung=d1" || g.Items[1].On {
		t.Errorf("Liste/Organigramm: %+v", g.Items)
	}
	// ohne das Recht (B4: aus den Rechten gerechnet, nicht aus dem Baum): Taste grau mit Grund
	b.People.Acts.Chart = workAct{Why: "Dafür fehlt das Recht „Rollen verwalten“."}
	g = peopleBandGroups(b)[2]
	if g.Items[1].Why == "" || g.Items[1].Href != "" {
		t.Errorf("Organigramm ohne Recht nicht grau: %+v", g.Items[1])
	}
	b.People.Page = "chart"
	b.People.Tree = nil
	if g = peopleBandGroups(b)[2]; !g.Items[1].On || g.Items[0].On {
		t.Errorf("auf dem Organigramm: %+v", g.Items)
	}
}

// Organigramm und Abteilungen im neuen Rahmen ohne eigene Überschrift; ?abteilung= hebt den Kasten hervor.
func TestOrgChartNewFrame(t *testing.T) {
	for _, page := range []string{"orgchart", "org_units"} {
		if n := peopleRender(t, page, "full", true); strings.Contains(n, "<h1") {
			t.Errorf("%s: <h1 im neuen Rahmen", page)
		}
		if c := peopleRender(t, page, "full", false); !strings.Contains(c, "<h1") {
			t.Errorf("%s: klassisch ohne <h1", page)
		}
	}
	nodes := []*orgDeptNode{{deptView: deptView{ID: "d1"}, Children: []*orgDeptNode{{deptView: deptView{ID: "d2"}}}}}
	markOrgSel(nodes, "d2")
	if nodes[0].Sel || !nodes[0].Children[0].Sel {
		t.Errorf("Auswahl: %+v", nodes[0])
	}
}
