package rbac

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// Schnittstelle domainctl: Wer eines dieser Rechte hat, ist geschützt (nur im PDH selbst änderbar).
func TestDirectorySafeProtectsAdminRights(t *testing.T) {
	for _, k := range []string{
		"system.manage_users", "system.manage_roles", "system.sso", "system.server_config", "system.backup",
		"system.security", "system.directory_sync", "system.ssh", "system.certs", "system.defaults", "system.override",
		"users.private_data", "users.system", "users.extra_role_admin", "people.admin", "people.cards.add",
		"tickets.admin", "mcp.admin", "mcp.setup", "company.edit", "sync.edit", "sync.run", "services.terminal", "services.admin",
		"vpn.manage", "datanet.edit", "pki.manage",
		"", "gibtesnicht.view", "system.neu", "tickets.ganz_neu",
	} {
		if DirectorySafe(k) {
			t.Errorf("%q muss geschützt sein", k)
		}
	}
	for _, k := range []string{"tickets.view", "tickets.edit", "maintenance.complete", "inventory.book", "bereich.anlagen", "terminal.test", "app.use", "services.view"} {
		if !DirectorySafe(k) {
			t.Errorf("%q ist ein Recht der täglichen Arbeit und darf nicht schützen", k)
		}
	}
}

// Jedes Recht aus den Migrationen ist ausdrücklich eingeordnet. Ein neues Recht ist bis dahin geschützt
// (DirectorySafe = false) und lässt diesen Test scheitern.
func TestDirectoryClassifiesAllPermissions(t *testing.T) {
	files, err := filepath.Glob("../../../migrations/*.up.sql")
	if err != nil || len(files) == 0 {
		t.Skip("keine Migrationen gefunden")
	}
	stmt := regexp.MustCompile(`(?is)INSERT\s+INTO\s+permissions\b(.*?);`)
	lit := regexp.MustCompile(`'([a-z][a-z_0-9]*\.[a-z_0-9.]+)'`)
	keys := map[string]bool{}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range stmt.FindAllStringSubmatch(string(b), -1) {
			for _, k := range lit.FindAllStringSubmatch(m[1], -1) {
				keys[k[1]] = true
			}
		}
	}
	var missing []string
	for k := range keys {
		if directorySafeKeys[k] == directoryProtectedKeys[k] {
			missing = append(missing, k)
		}
		if strings.HasSuffix(k, ".admin") && directorySafeKeys[k] {
			t.Errorf("%s: Bereichsadministrator-Rechte sind immer geschützt", k)
		}
		if p := prefix(k); (p == "system" || p == "users" || p == "people") && directorySafeKeys[k] {
			t.Errorf("%s: Rechte der Verwaltung sind immer geschützt", k)
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Errorf("in internal/core/rbac/directory.go genau einmal einordnen (im Zweifel geschützt): %s", strings.Join(missing, ", "))
	}
	for k := range directorySafeKeys {
		if !keys[k] {
			t.Errorf("directory.go nennt %s, das es in keiner Migration gibt", k)
		}
	}
	for k := range directoryProtectedKeys {
		if !keys[k] {
			t.Errorf("directory.go nennt %s, das es in keiner Migration gibt", k)
		}
	}
}
