package timecheck

import (
	"os"
	"strings"
	"testing"
	"time"
)

func migrationText(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("../../../migrations/257_time_hard_rules.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// Der Auslöser und das Programm müssen dieselbe Sperre und dieselbe Frist nehmen.
func TestTriggerLockName(t *testing.T) {
	m := migrationText(t)
	for _, want := range []string{
		"pg_advisory_xact_lock(hashtextextended('" + LockPrefix + "' ||",
		"interval '18 hours'",
	} {
		if !strings.Contains(m, want) {
			t.Errorf("Migration 257 enthält %q nicht", want)
		}
	}
	if StaleAfter != 18*time.Hour {
		t.Errorf("StaleAfter = %v", StaleAfter)
	}
}

func TestTimeAdminGrantSQL(t *testing.T) {
	m := migrationText(t)
	for _, want := range []string{"'timetracking.admin'", "'system.manage_roles'", "role_permissions", "user_permissions"} {
		if !strings.Contains(m, want) {
			t.Errorf("Migration 257 enthält %q nicht", want)
		}
	}
}
