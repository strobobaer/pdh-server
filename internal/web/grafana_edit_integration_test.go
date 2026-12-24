//go:build integration

package web

import (
	"context"
	"os"
	"testing"
)

// Bearbeiten in Grafana nur mit statistics.edit (überall, samt statistics.view); alle anderen sehen nur an.
func TestGrafanaEditRightIntegration(t *testing.T) {
	e := newSREnv(t)
	_ = coreServer(e)
	view := e.user("gfev", coreRole(e, "gfeview", "statistics.view"), false)
	edit := e.user("gfee", coreRole(e, "gfeedit", "statistics.view", "statistics.edit"), false)
	inDept := e.user("gfed", coreRole(e, "gfedept", "statistics.view", "statistics.edit@"+e.dA), false)
	e.warm()
	if !e.h.grafanaAccessFor(coreReq(e, edit)).Edit || e.h.grafanaAccessFor(coreReq(e, view)).Edit {
		t.Error("Zugang: Bearbeiten nur mit dem Recht")
	}
	for name, c := range map[string]struct {
		got, want string
	}{
		"nur ansehen":             {e.h.grafanaRole(coreReq(e, view)), "Viewer"},
		"bearbeiten überall":      {e.h.grafanaRole(coreReq(e, edit)), "Editor"},
		"bearbeiten nur Abteilung": {e.h.grafanaRole(coreReq(e, inDept)), "Viewer"},
	} {
		if c.got != c.want {
			t.Errorf("%s: %s statt %s", name, c.got, c.want)
		}
	}
}

// Migration 456: Administrator, Bereichsadministratoren und Instandhaltungsleiter bekommen das Recht, andere nicht.
func TestGrafanaEditMigrationIntegration(t *testing.T) {
	e := newSREnv(t)
	ctx := context.Background()
	lead := coreRole(e, "gfmlead", "faults.view")
	area := coreRole(e, "gfmarea", "statistics.view", "energy.admin")
	other := coreRole(e, "gfmother", "statistics.view")
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := e.h.db.Exec(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`UPDATE roles SET label = 'Instandhaltungsleiter Probe' WHERE key = $1`, lead)
	sql, err := os.ReadFile("../../migrations/456_statistics_edit.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	exec(string(sql))
	exec(string(sql)) // zweimal
	for role, want := range map[string]bool{"admin": true, area: true, lead: true, other: false} {
		var n int
		if err := e.h.db.QueryRow(ctx, `SELECT count(DISTINCT p.key) FROM role_permissions rp
			JOIN roles r ON r.id = rp.role_id JOIN permissions p ON p.id = rp.permission_id
			WHERE r.key = $1 AND rp.department_id IS NULL AND p.key IN ('statistics.view', 'statistics.edit')`, role).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if got := n == 2; got != want {
			t.Errorf("Rolle %s: Recht zum Bearbeiten %v statt %v", role, got, want)
		}
	}
}
