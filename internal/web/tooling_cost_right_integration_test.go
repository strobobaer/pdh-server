//go:build integration

// Migration 690: Das Recht für die Arbeitszeit in Euro bekommt, wer das Projektbudget wirksam sieht.
package web

import (
	"context"
	"os"
	"testing"
)

func TestToolingCostRightMigration(t *testing.T) {
	e := newTLEnv(t)
	const key = permToolingLabor
	if e.count(`SELECT count(*) FROM permissions WHERE key = $1 AND category = 'Werkzeuge'`, key) != 1 {
		t.Fatal("Recht fehlt")
	}
	// mitgelieferte Rollen: genau die mit Projektbudget
	if n := e.count(`WITH have AS (SELECT p.key, r.key AS role, rp.department_id FROM role_permissions rp JOIN roles r ON r.id = rp.role_id JOIN permissions p ON p.id = rp.permission_id
			WHERE r.key IN ('admin', 'asset_manager', 'manager', 'technician', 'worker'))
		SELECT count(*) FROM (SELECT role, department_id FROM have WHERE key = 'projects.budget_view') a FULL JOIN (SELECT role, department_id FROM have WHERE key = $1) b
			ON a.role = b.role AND a.department_id IS NOT DISTINCT FROM b.department_id WHERE a.role IS NULL OR b.role IS NULL`, key); n != 0 {
		t.Errorf("%d Rollen weichen vom Projektbudget ab", n)
	}

	const view, admin = "projects.budget_view", "projects.admin"
	role := func(name string) string {
		e.id(`INSERT INTO roles (key, label) VALUES ($1, $1) RETURNING id::text`, name+e.sfx)
		t.Cleanup(func() {
			_, _ = e.pool.Exec(context.Background(), `DELETE FROM roles WHERE key = $1`, name+e.sfx)
		})
		return name + e.sfx
	}
	rNone, rView, rAdmin, rBoth := role("tcn"), role("tcv"), role("tca"), role("tcb")
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer func() { _ = tx.Rollback(context.Background()) }()
	exec := func(sql string, args ...any) {
		t.Helper()
		_, err := tx.Exec(e.ctx, sql, args...)
		e.must(err)
	}
	exec(`DELETE FROM permissions WHERE key = $1`, key)
	for _, x := range [][3]string{{rView, view, e.dA}, {rAdmin, admin, ""}, {rBoth, view, e.dA}, {rBoth, admin, ""}} {
		exec(`INSERT INTO role_permissions (role_id, permission_id, department_id) SELECT r.id, p.id, NULLIF($3, '')::uuid FROM roles r, permissions p WHERE r.key = $1 AND p.key = $2`, x[0], x[1], x[2])
	}
	type own struct {
		perm, dept string
		granted    bool
	}
	cases := []struct {
		name, role string
		own        []own
		want       string // "" = keine Zeile, „ja alle“, „ja <Abteilung>“, „nein“
	}{
		{"nur Rolle", rView, nil, ""},
		{"eigenes Recht in B", rNone, []own{{view, e.dB, true}}, "ja " + e.dB},
		{"eigenes in B, Rolle verwaltet überall", rBoth, []own{{view, e.dB, true}}, "ja alle"},
		{"verboten", rView, []own{{view, "", false}}, "nein"},
		{"verboten trotz Verwaltung", rAdmin, []own{{view, "", false}, {admin, "", true}}, "nein"},
		{"Verwaltung verboten", rAdmin, []own{{admin, "", false}}, "nein"},
		{"eigene Verwaltung in B", rNone, []own{{admin, e.dB, true}}, "ja " + e.dB},
		{"eigene Verwaltung in B, Rolle sieht A", rView, []own{{admin, e.dB, true}}, ""}, // die Rolle bleibt
		{"eigene Verwaltung überall", rView, []own{{admin, "", true}}, "ja alle"},
	}
	ids := make([]string, len(cases))
	for i, c := range cases {
		e.must(tx.QueryRow(e.ctx, `INSERT INTO users (username, email, password_hash, first_name, last_name, role) VALUES ($1::text, $1::text || '@example.org', 'x', 'T', 'C', $2) RETURNING id::text`, "tc"+string(rune('a'+i))+e.sfx, c.role).Scan(&ids[i]))
		for _, o := range c.own {
			exec(`INSERT INTO user_permissions (user_id, permission_id, granted, department_id) SELECT $1::uuid, id, $3, NULLIF($4, '')::uuid FROM permissions WHERE key = $2`, ids[i], o.perm, o.granted, o.dept)
		}
	}
	sql, err := os.ReadFile("migrations/690_tooling_cost_view.up.sql") // newTLEnv arbeitet im Hauptordner
	e.must(err)
	exec(string(sql))
	for r, want := range map[string]string{rNone: "", rView: e.dA, rAdmin: "alle", rBoth: "alle"} {
		var got string
		e.must(tx.QueryRow(e.ctx, `SELECT COALESCE((SELECT COALESCE(rp.department_id::text, 'alle') FROM role_permissions rp JOIN roles r ON r.id = rp.role_id JOIN permissions p ON p.id = rp.permission_id
			WHERE r.key = $1 AND p.key = $2), '')`, r, key).Scan(&got))
		if got != want {
			t.Errorf("Rolle %s: %q, erwartet %q", r, got, want)
		}
	}
	for i, c := range cases {
		var got string
		e.must(tx.QueryRow(e.ctx, `SELECT COALESCE((SELECT CASE WHEN up.granted THEN 'ja ' || COALESCE(up.department_id::text, 'alle') ELSE 'nein' END FROM user_permissions up JOIN permissions p ON p.id = up.permission_id
			WHERE up.user_id = $1::uuid AND p.key = $2), '')`, ids[i], key).Scan(&got))
		if got != c.want {
			t.Errorf("%s: %q, erwartet %q", c.name, got, c.want)
		}
	}
	exec(`DELETE FROM role_permissions WHERE permission_id = (SELECT id FROM permissions WHERE key = $1)`, key)
	exec(string(sql))
	var n int
	e.must(tx.QueryRow(e.ctx, `SELECT count(*) FROM role_permissions WHERE permission_id = (SELECT id FROM permissions WHERE key = $1)`, key).Scan(&n))
	if n != 0 {
		t.Error("ein erneuter Lauf vergibt Entzogenes")
	}
}
