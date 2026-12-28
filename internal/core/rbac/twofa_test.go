package rbac

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"testing"
)

func twofaSvc() *Service {
	s := NewService(nil)
	s.deptParent = map[string]string{"werk": "", "tech": "werk", "elektro": "tech", "lager": "werk"}
	s.permCache = map[string]map[string]string{
		"admin": {"tickets.edit": "", "system.manage_users": "", "system.override": "", "users.system": "", "mcp.admin": "", "chat.use": "", "bereich.material": ""},
		"tech":  {"tickets.edit": "lager", "faults.edit": "werk", "tasks.edit": "elektro"},
	}
	s.roleLevels = map[string]int{"admin": 100, "tech": 10}
	s.maxRoleLevel = 100
	return s
}

func TestLimitedScope(t *testing.T) {
	s := twofaSvc()
	l := Limit("admin", "tech")
	for _, p := range []string{"system.manage_users", "users.system", "mcp.admin", "irgendwas.neu"} {
		if s.HasPermissionForUser("u", l, p) {
			t.Errorf("%s wirkt ohne zweiten Faktor", p)
		}
	}
	all, d := s.Scope("u", l, "tickets.edit")
	if all || !slices.Equal(d, []string{"tech"}) {
		t.Errorf("überall wird zur Stammabteilung: %v %v", all, d)
	}
	if !s.HasPermissionInDepartment("u", l, "tickets.edit", []string{"elektro"}) {
		t.Error("Unterabteilung der Stammabteilung fehlt")
	}
	if s.HasPermissionInDepartment("u", l, "tickets.edit", []string{"lager"}) {
		t.Error("fremde Abteilung erlaubt")
	}
	if !s.HasPermissionForUser("u", l, "system.override") || !s.HasPermissionForUser("u", l, "chat.use") {
		t.Error("Schnellanmeldung/Chat sollen bleiben")
	}
	lt := Limit("tech", "tech")
	if s.HasPermissionForUser("u", lt, "tickets.edit") {
		t.Error("Recht einer anderen Abteilung wirkt")
	}
	if _, d := s.Scope("u", lt, "faults.edit"); !slices.Equal(d, []string{"tech"}) {
		t.Errorf("Recht der Oberabteilung nur in der Stammabteilung: %v", d)
	}
	if _, d := s.Scope("u", lt, "tasks.edit"); !slices.Equal(d, []string{"elektro"}) {
		t.Errorf("Recht einer Unterabteilung bleibt: %v", d)
	}
}

func TestLimitedWithoutHomeAndOutranks(t *testing.T) {
	s := twofaSvc()
	l := Limit("admin", "")
	if s.HasPermissionForUser("u", l, "tickets.edit") {
		t.Error("ohne Stammabteilung keine Abteilungsrechte")
	}
	if !s.HasPermissionForUser("u", l, "chat.use") || !s.HasPermissionForUser("u", l, "bereich.material") {
		t.Error("Eigenes bleibt")
	}
	if s.Outranks(l, "tech") || s.RoleLevel(l) != 0 {
		t.Error("beschränkte Rolle verwaltet niemanden")
	}
	if BaseRole(l) != "admin" || BaseRole("tech") != "tech" || !IsLimited(l) || IsLimited("admin") || Limit(l, "x") != l {
		t.Error("Marke")
	}
}

// Jedes Recht aus den Migrationen ist für Sitzungen ohne zweiten Faktor eingeordnet: erlaubt oder gesperrt.
func TestTwoFactorCoversAllPermissions(t *testing.T) {
	files, err := filepath.Glob("../../../migrations/*.up.sql")
	if err != nil || len(files) == 0 {
		t.Fatal("keine Migrationen gefunden")
	}
	stmt := regexp.MustCompile(`(?is)INSERT\s+INTO\s+permissions\b(.*?);`)
	lit := regexp.MustCompile(`'([a-z][a-z_0-9]*\.[a-z_0-9.]+)'`)
	keys := map[string]string{}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range stmt.FindAllStringSubmatch(string(b), -1) {
			for _, k := range lit.FindAllStringSubmatch(m[1], -1) {
				keys[k[1]] = filepath.Base(f)
			}
		}
	}
	if len(keys) < 150 {
		t.Fatalf("zu wenige Rechte gelesen: %d", len(keys))
	}
	for k, f := range keys {
		if limitedAllowed[k] == limitedDenied[k] {
			t.Errorf("%s (%s): in rbac/twofa.go genau einmal einordnen (limitedAllowed oder limitedDenied)", k, f)
		}
	}
	for _, list := range []map[string]bool{limitedAllowed, limitedDenied, limitedOwn} {
		for k := range list {
			if keys[k] == "" {
				t.Errorf("%s steht in rbac/twofa.go, aber in keiner Migration", k)
			}
		}
	}
	// ein neues Recht in einem erlaubten Bereich bleibt gesperrt, bis es eingeordnet ist
	if limitedMay("tickets.ganz_neu") || !limitedMay("tickets.edit") {
		t.Error("nicht eingeordnetes Recht wirkt ohne zweiten Faktor")
	}
}
