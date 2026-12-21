package rbac

import "testing"

func extraService() *Service {
	s := hierService(HierarchyOn)
	s.permCache["admin"] = map[string]string{"tickets.view": "", "tickets.edit": "", "system.manage_users": "", "mcp.admin": ""}
	s.permCache["staff"] = map[string]string{"tickets.view": ""}
	s.extras = map[string]ExtraRole{
		"key":   {Kind: ExtraKeyuser, Dept: "A", Areas: []string{"tickets", "faults"}},
		"keymc": {Kind: ExtraKeyuser, Dept: "A", Areas: []string{"mcp", "services"}},
		"adm":   {Kind: ExtraAdmin, Dept: "A"},
	}
	return s
}

// Keyuser: Bereichsadministrator der gewählten Bereiche, nur in der eigenen Abteilung samt Unterabteilungen.
func TestExtraKeyuserAreaAdminInDepartment(t *testing.T) {
	s := extraService()
	all, depts := s.Scope("key", "staff", "tickets.admin")
	if all || len(depts) != 1 || depts[0] != "A" {
		t.Fatalf("Keyuser muss tickets.admin nur in A haben: %v %v", all, depts)
	}
	if !s.HasPermissionInDepartment("key", "staff", "tickets.edit", []string{"A1"}) {
		t.Fatal("Unterabteilung gehört dazu")
	}
	if s.HasPermissionInDepartment("key", "staff", "tickets.edit", []string{"B"}) {
		t.Fatal("fremde Abteilung darf nicht gelten")
	}
	// ohne gewählten Bereich: nichts; kein Systemrecht
	if s.HasPermissionInDepartment("key", "staff", "tasks.edit", []string{"A"}) {
		t.Fatal("nicht gewählter Bereich")
	}
	if s.HasPermissionForUser("key", "staff", "system.manage_users") {
		t.Fatal("Keyuser hat keine Systemrechte")
	}
}

// Die gesperrten Bereiche (mcp, services) gehen nie an einen Keyuser, auch nicht, wenn sie in der Liste stehen.
func TestExtraKeyuserDeniedAreas(t *testing.T) {
	s := extraService()
	if s.HasPermissionForUser("keymc", "staff", "mcp.admin") || s.HasPermissionForUser("keymc", "staff", "mcp.use") {
		t.Fatal("mcp ist für den Keyuser gesperrt")
	}
	if s.HasPermissionForUser("key", "staff", "services.terminal") {
		t.Fatal("was der Bereichsadministrator nicht einschließt, bekommt auch der Keyuser nicht")
	}
}

// Ein ausdrückliches Verbot an der Person geht der Zusatzrolle vor.
func TestExtraDenyWins(t *testing.T) {
	s := extraService()
	s.userOverrides["key"] = map[string]Override{"tickets.edit": {Granted: false}}
	if s.HasPermissionInDepartment("key", "staff", "tickets.edit", []string{"A"}) {
		t.Fatal("Einzelverbot muss gelten")
	}
}

// Zusatz-Administrator: alle Rechte der Rolle „admin“; ohne Zusatzrolle nichts davon.
func TestExtraAdminHasAdminRights(t *testing.T) {
	s := extraService()
	if !s.IsExtraAdmin("adm") || s.IsExtraAdmin("key") || s.IsExtraAdmin("niemand") || s.IsExtraAdmin("") {
		t.Fatal("IsExtraAdmin")
	}
	all, _ := s.Scope("adm", "staff", "system.manage_users")
	if !all {
		t.Fatal("Zusatz-Administrator hat die Rechte der Rolle admin")
	}
	if s.HasPermissionForUser("niemand", "staff", "system.manage_users") {
		t.Fatal("ohne Zusatzrolle keine Adminrechte")
	}
	if s.HasPermission("staff", "system.manage_users") {
		t.Fatal("die Rolle selbst bleibt unverändert")
	}
}

// K2: Systemfunktionen ohne Abteilungsbezug kommen beim Zusatz-Administrator nie an (auch nicht „überall“),
// die Abteilungsarbeit samt Benutzerverwaltung schon.
func TestExtraAdminNoSystemRights(t *testing.T) {
	s := extraService()
	denied := []string{"system.backup", "system.admin_home_switch", "system.server_config", "system.manage_roles", "system.security",
		"services.terminal", "mcp.admin", "mcp.use", "security.audit", "backup.restore", "users.system", "devices.admin",
		"users.extra_role_admin", "users.extra_role_keyuser"}
	for _, k := range denied {
		s.permCache["admin"][k] = ""
		if s.HasPermissionForUser("adm", "staff", k) {
			t.Errorf("%s darf der Zusatz-Administrator nicht haben", k)
		}
		if !ExtraAdminDenied(k) {
			t.Errorf("%s fehlt in der Sperrliste", k)
		}
	}
	// aus der Datenbank gelesene Kategorie-Sperre
	s.permCache["admin"]["irgendwas.neu"] = ""
	s.extraDeny = map[string]bool{"irgendwas.neu": true}
	if s.HasPermissionForUser("adm", "staff", "irgendwas.neu") {
		t.Error("Recht der gesperrten Kategorie darf nicht ankommen")
	}
	for _, k := range []string{"tickets.edit", "system.manage_users"} {
		if all, _ := s.Scope("adm", "staff", k); !all {
			t.Errorf("%s soll der Zusatz-Administrator haben", k)
		}
	}
}

// W3: Keyuser-Bereiche ohne Datensatzbezug sind nicht wählbar und kommen nie an.
func TestExtraKeyuserSystemAreasDenied(t *testing.T) {
	for _, a := range []string{"sync", "datanet", "devices", "esppdh", "app", "directory", "leitstand", "mcp", "services", "it", "energy", "system"} {
		if ValidExtraArea(a) {
			t.Errorf("Bereich %s darf nicht wählbar sein", a)
		}
	}
	s := extraService()
	s.extras["keysync"] = ExtraRole{Kind: ExtraKeyuser, Dept: "A", Areas: []string{"sync", "directory", "leitstand"}}
	for _, k := range []string{"sync.admin", "directory.edit", "leitstand.view"} {
		if s.HasPermissionForUser("keysync", "staff", k) {
			t.Errorf("%s darf der Keyuser nicht bekommen", k)
		}
	}
}

func TestValidExtraArea(t *testing.T) {
	for a, want := range map[string]bool{"faults": true, "mcp": false, "": false, "a.b": false, "A": false, "x y": false, "ms": true} {
		if ValidExtraArea(a) != want {
			t.Errorf("%q: %v", a, !want)
		}
	}
}
