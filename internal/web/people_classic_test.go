package web

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"pdh/internal/core/rbac"
)

// Wächter „klassisch unverändert“ (Baum und Detail, Paket 3b Benutzer und Rollen): Der
// Inhalt der Seiten Benutzer, Person, Abteilungen & Gruppen, Organigramm sowie Rollen &
// Rechte im klassischen Rahmen (NewFrame=false, People=nil) bleibt Byte für Byte gleich,
// auch wenn die Vorlagen für den neuen Rahmen eigene Zweige bekommen. Festgehalten in
// testdata/classic_people_<vorlage>_<fall>.golden, neu schreiben nur bewusst mit
// PDH_GOLDEN_UPDATE=1 (und den Unterschied im Commit nennen).

func classicPeopleCases(t *testing.T) map[string][]classicCase {
	t.Helper()
	cases := map[string][]classicCase{}
	roles := []*rbac.Role{{ID: "r1", Key: "manager", Label: "Manager", Level: 70}, {ID: "r2", Key: "worker", Label: "Mitarbeiter", Level: 30}}
	uv := []UserView{
		{ID: "u1", Username: "eva", Email: "eva@example.org", FirstName: "Eva", LastName: "Muster", FullName: "Eva Muster", Initials: "EM", AvatarBg: "#3457d5",
			RoleValue: "manager", RoleLabel: "Manager", RoleClass: "b-blue", Department: "Instandhaltung", Phone: "123", Active: true, CanManage: true, CanAccount: true,
			CanEditProfile: true, ManagerID: "u2", ManagerName: "Max Chef", Groups: "Bereitschaft", HasCard: true, CardCount: 2},
		{ID: "u2", Username: "max", Email: "max@example.org", FirstName: "Max", LastName: "Chef", FullName: "Max Chef", Initials: "MC", AvatarBg: "#aa3333",
			RoleValue: "worker", RoleLabel: "Mitarbeiter", RoleClass: "b-gray", Department: "Elektro", Active: true, CanEditProfile: true},
		{ID: "u3", Username: "ina", Email: "ina@example.org", FirstName: "Ina", LastName: "Alt", FullName: "Ina Alt", Initials: "IA", AvatarBg: "#228855",
			RoleValue: "worker", RoleLabel: "Mitarbeiter", RoleClass: "b-gray", Active: false},
	}
	full := UsersPageData{PasswordHint: "Mindestens 12 Zeichen.", Users: uv, TotalUsers: 3, ActiveUsers: 2, Filter: "worker",
		RoleStats:       []RoleStat{{Icon: "👑", Label: "Manager", Count: 1}},
		Roles:           roles,
		CanPromoteAdmin: true,
		ManagerOptions:  []UserOption{{ID: "u1", Name: "Eva Muster"}, {ID: "u2", Name: "Max Chef"}},
		Departments:     []string{"Instandhaltung", "Elektro"}, DeptFilter: "Elektro", GroupFilter: "g1",
		GroupOptions: []UserOption{{ID: "g1", Name: "Bereitschaft"}},
		RoleFilters:  []RoleFilter{{Key: "manager", Label: "Manager", Icon: "📋", Count: 1}, {Key: "worker", Label: "Mitarbeiter", Icon: "👷", Count: 1}},
		ShowInactive: true, InactiveUsers: 1, Note: "Gespeichert."}
	full.Title, full.Page = "Benutzerverwaltung", "users"
	team := UsersPageData{Users: uv[1:2], TotalUsers: 1, ActiveUsers: 1, ScopedToOwnTeam: true, Roles: roles[1:],
		ManagerOptions: []UserOption{{ID: "u1", Name: "Eva Muster"}}, Departments: []string{"Elektro"}}
	team.Title, team.Page = "Benutzerverwaltung", "users"
	cases["users"] = []classicCase{{"full", full}, {"team", team}}

	// user_detail: Verwaltung (alle Reiter), nur eigene Felder
	mk := func(tab string, manage bool) UserDetailData {
		d := UserDetailData{Tab: tab, User: uv[0], IsSelf: !manage, CanEditMaster: manage, CanAccount: manage, CanPrivate: manage,
			CanPermissions: manage, CanChangeRole: manage, CanDeactivate: manage, CanAvatar: true, Roles: roles,
			ManagerOptions: []UserOption{{ID: "u2", Name: "Max Chef"}}, CreatedAt: "01.01.2026", CanSetPIN: manage}
		d.Title, d.Page = "Eva Muster", "users"
		return d
	}
	cases["user_detail"] = []classicCase{{"manage", mk("master", true)}, {"manage_overview", mk("overview", true)}, {"self", mk("overview", false)}}

	// org_units: zwei Ebenen Abteilungen, eine Gruppe
	ou := OrgUnitsData{
		Departments: []deptView{{ID: "d1", Name: "Instandhaltung", ManagerID: "u1", ManagerName: "Eva Muster", MemberCount: 4, RoleCount: 1},
			{ID: "d2", Name: "Elektro", ParentID: "d1", ParentName: "Instandhaltung", Depth: 1, MemberCount: 2}},
		Groups: []groupView{{ID: "g1", Name: "Bereitschaft", DepartmentID: "d1", DepartmentName: "Instandhaltung", LeadID: "u1", LeadName: "Eva Muster",
			MemberIDs: map[string]bool{"u1": true}, MemberNames: []string{"Eva Muster"}}},
		Users: []UserOption{{ID: "u1", Name: "Eva Muster"}, {ID: "u2", Name: "Max Chef"}}, Message: "Gespeichert."}
	ou.Title, ou.Page = "Abteilungen & Gruppen", "org_units"
	cases["org_units"] = []classicCase{{"full", ou}}

	// orgchart: zwei Stufen, Abteilungsbaum
	oc := OrgChartPageData{
		Tiers: []OrgChartTier{
			{Level: 70, Roles: []OrgChartRole{{ID: "r1", Key: "manager", Label: "Manager", Level: 70, CanAssign: true, Dept: "Instandhaltung",
				Users: []OrgChartUser{{ID: "u1", FullName: "Eva Muster", Initials: "EM", AvatarBg: "#3457d5", CanManage: true}}}}},
			{Level: 30, Roles: []OrgChartRole{{ID: "r2", Key: "worker", Label: "Mitarbeiter", Level: 30}}},
		},
		Departments: []*orgDeptNode{{deptView: deptView{ID: "d1", Name: "Instandhaltung", MemberCount: 4},
			Roles: []string{"Manager"}, Children: []*orgDeptNode{{deptView: deptView{ID: "d2", Name: "Elektro", ParentID: "d1", Depth: 1}}}}}}
	oc.Title, oc.Page = "Organigramm", "orgchart"
	cases["orgchart"] = []classicCase{{"full", oc}}

	// roles: drei Rollen, Matrix mit gemischten Rechten
	rd := RolesPageData{
		Roles: []RoleColumn{{Role: &rbac.Role{ID: "r0", Key: "admin", Label: "Administrator", Level: 100, IsBuiltin: true}, UserCount: 1},
			{Role: roles[0], CanManage: true, UserCount: 2}, {Role: roles[1], CanManage: true, UserCount: 5}},
		PermissionGroups: []PermissionGroup{{Category: "Vorgänge", Permissions: []*rbac.Permission{
			{ID: "p1", Key: "faults.view", Label: "Störungen ansehen", Category: "Vorgänge"},
			{ID: "p2", Key: "faults.edit", Label: "Störungen bearbeiten", Category: "Vorgänge"}}}},
		PermissionCount: 2,
		Matrix:          map[string]map[string]bool{"r0": {"p1": true, "p2": true}, "r1": {"p1": true}, "r2": {}},
		MatrixDept:      map[string]map[string]string{"r1": {"p1": "d1"}},
		CanGrant:        map[string]bool{"faults.view": true, "faults.edit": false},
		NextRoleLevel:   80,
		Departments:     []deptView{{ID: "d1", Name: "Instandhaltung"}},
		DeptNames:       map[string]string{"d1": "Instandhaltung"},
		RoleDepartments: map[string]string{"r1": "d1"},
		RoleTrainings:   map[string][]string{"manager": {"Erste Hilfe"}},
		Notice:          "Gespeichert.",
	}
	rd.Title, rd.Page = "Rollen & Rechte", "roles"
	cases["roles"] = []classicCase{{"full", rd}}
	return cases
}

func TestClassicPeopleContentUnchanged(t *testing.T) {
	base := loadTestTemplates(t)
	cases := classicPeopleCases(t)
	pages := make([]string, 0, len(cases))
	for p := range cases {
		pages = append(pages, p)
	}
	sort.Strings(pages)
	for _, page := range pages {
		c, err := base.Clone()
		if err != nil {
			t.Fatal(err)
		}
		// Ein Rahmen-Ersatz setzt Kopf, Inhalt und Skripte der Seite zusammen. Der Rumpf der
		// Datei (Text nach den Vorlagen, z. B. das Skript von users.gohtml) gehört dazu,
		// deshalb läuft die ganze Seitendatei, nicht nur „content“ (Schlusskorrektur B6).
		if _, err := c.New("base").Parse(`{{block "head" .}}{{end}}|{{block "content" .}}{{end}}|{{block "scripts" .}}{{end}}|`); err != nil {
			t.Fatal(err)
		}
		if _, err := c.ParseFiles(filepath.Join("..", "..", "web", "templates", page+".gohtml")); err != nil {
			t.Fatalf("%s: %v", page, err)
		}
		for _, cc := range cases[page] {
			var buf bytes.Buffer
			if err := c.ExecuteTemplate(&buf, page+".gohtml", cc.data); err != nil {
				t.Fatalf("%s/%s: %v", page, cc.name, err)
			}
			got := classicVendorRe.ReplaceAllString(strings.ReplaceAll(fmt.Sprintf("===== %s =====\n%s\n", cc.name, buf.String()), "\r\n", "\n"), "/vendor/V/")
			golden := filepath.Join("testdata", "classic_people_"+page+"_"+cc.name+".golden")
			if os.Getenv("PDH_GOLDEN_UPDATE") == "1" {
				if err := os.WriteFile(golden, []byte(got), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(golden)
			if err != nil {
				t.Fatalf("%s fehlt – mit PDH_GOLDEN_UPDATE=1 erzeugen: %v", golden, err)
			}
			if w := strings.ReplaceAll(string(want), "\r\n", "\n"); w != got {
				t.Errorf("Inhalt von %s/%s im klassischen Rahmen hat sich verändert (%s): %s", page, cc.name, golden, firstDiff(w, got))
			}
		}
	}
}

// „Schichten der Abteilung“ gibt es nur im neuen Rahmen.
func TestOrgUnitsShiftModelNewFrameOnly(t *testing.T) {
	c, err := loadTestTemplates(t).Clone()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.ParseFiles(filepath.Join("..", "..", "web", "templates", "org_units.gohtml")); err != nil {
		t.Fatal(err)
	}
	for _, neu := range []bool{false, true} {
		d := classicPeopleCases(t)["org_units"][0].data.(OrgUnitsData)
		d.NewFrame = neu
		var buf bytes.Buffer
		if err := c.ExecuteTemplate(&buf, "content", d); err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(buf.String(), `name="shift_model_id"`); got != neu {
			t.Errorf("neuer Rahmen %v: Auswahl %v", neu, got)
		}
	}
}
