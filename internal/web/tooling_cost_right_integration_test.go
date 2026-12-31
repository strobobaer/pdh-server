//go:build integration

// Migration 690: Das Recht für die Arbeitszeit in Euro bekommt, wer das Projektbudget wirksam sieht.
package web

import (
	"context"
	"fmt"
	"os"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"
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
		// Die Rolle verwaltet überall und sieht das Budget in A; die eigene Zeile engt die Verwaltung ein
		{"Verwaltung verboten, Rolle sieht A", rBoth, []own{{admin, "", false}}, "ja " + e.dA},
		{"eigene Verwaltung in B, Rolle beides", rBoth, []own{{admin, e.dB, true}}, "ja " + e.dA},
		{"eigenes in B, Verwaltung verboten", rBoth, []own{{view, e.dB, true}, {admin, "", false}}, "ja " + e.dB},
		{"eigenes in A, eigene Verwaltung in B", rAdmin, []own{{view, e.dA, true}, {admin, e.dB, true}}, "ja " + e.dA},
		{"eigene Verwaltung in B, Rolle verwaltet überall", rAdmin, []own{{admin, e.dB, true}}, "ja " + e.dB},
	}
	ids := make([]string, len(cases))
	for i, c := range cases {
		e.must(tx.QueryRow(e.ctx, `INSERT INTO users (username, email, password_hash, first_name, last_name, role) VALUES ($1::text, $1::text || '@example.org', 'x', 'T', 'C', $2) RETURNING id::text`, "tc"+string(rune('a'+i))+e.sfx, c.role).Scan(&ids[i]))
		for _, o := range c.own {
			exec(`INSERT INTO user_permissions (user_id, permission_id, granted, department_id) SELECT $1::uuid, id, $3, NULLIF($4, '')::uuid FROM permissions WHERE key = $2`, ids[i], o.perm, o.granted, o.dept)
		}
	}
	// Alle Zusammenstellungen: „-“ = keine Zeile, „x“ = Verbot, „“ = überall
	type combo struct{ rv, ra, ov, oa string }
	var combos []combo
	comboIDs := map[string]combo{}
	for _, rv := range []string{"-", e.dA, e.dB, ""} {
		for _, ra := range []string{"-", e.dA, e.dB, ""} {
			for _, ov := range []string{"-", "x", e.dA, e.dB, ""} {
				for _, oa := range []string{"-", "x", e.dA, e.dB, ""} {
					combos = append(combos, combo{rv, ra, ov, oa})
				}
			}
		}
	}
	for i, c := range combos {
		name := fmt.Sprintf("tcc%d%s", i, e.sfx)
		exec(`INSERT INTO roles (key, label) VALUES ($1, $1)`, name)
		var id string
		e.must(tx.QueryRow(e.ctx, `INSERT INTO users (username, email, password_hash, first_name, last_name, role) VALUES ($1::text, $1::text || '@example.org', 'x', 'T', 'C', $1) RETURNING id::text`, name).Scan(&id))
		comboIDs[id] = c
		for _, x := range [][2]string{{view, c.rv}, {admin, c.ra}} {
			if x[1] != "-" {
				exec(`INSERT INTO role_permissions (role_id, permission_id, department_id) SELECT r.id, p.id, NULLIF($3, '')::uuid FROM roles r, permissions p WHERE r.key = $1 AND p.key = $2`, name, x[0], x[1])
			}
		}
		for _, x := range [][2]string{{view, c.ov}, {admin, c.oa}} {
			if x[1] != "-" {
				exec(`INSERT INTO user_permissions (user_id, permission_id, granted, department_id) SELECT $1::uuid, id, $3 <> 'x', NULLIF(NULLIF($3, 'x'), '')::uuid FROM permissions WHERE key = $2`, id, x[0], x[1])
			}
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
	// Niemand sieht mehr als sein Projektbudget (rbac.Scope), und niemand geht leer aus
	rows, err := tx.Query(e.ctx, `SELECT u.id::text, COALESCE((SELECT COALESCE(rp.department_id::text, '') FROM role_permissions rp WHERE rp.role_id = r.id AND rp.permission_id = n.id), '-'),
			COALESCE((SELECT CASE WHEN up.granted THEN COALESCE(up.department_id::text, '') ELSE 'x' END FROM user_permissions up WHERE up.user_id = u.id AND up.permission_id = n.id), '-')
		FROM users u JOIN roles r ON r.key = u.role::text JOIN permissions n ON n.key = $1 WHERE u.username LIKE 'tcc%'`, key)
	e.must(err)
	own1 := func(role, own string) string { // die eigene Zeile gilt vor der Rolle
		if own != "-" {
			return own
		}
		return role
	}
	var id, roleGot, ownGot string
	seen := 0
	_, err = pgx.ForEachRow(rows, []any{&id, &roleGot, &ownGot}, func() error {
		c, ok := comboIDs[id]
		if !ok {
			return nil
		}
		seen++
		var budget []string
		if v := own1(c.rv, c.ov); v != "x" {
			for _, d := range []string{v, own1(c.ra, c.oa)} {
				if d != "-" && d != "x" {
					budget = append(budget, d)
				}
			}
		}
		got := own1(roleGot, ownGot)
		has := got != "-" && got != "x"
		if has != (len(budget) > 0) || has && !slices.Contains(budget, got) || slices.Contains(budget, "") && got != "" {
			t.Errorf("%+v: Budget %q, neues Recht %q", c, budget, got)
		}
		return nil
	})
	e.must(err)
	if seen != len(combos) {
		t.Errorf("%d von %d Zusammenstellungen geprüft", seen, len(combos))
	}
	exec(`DELETE FROM role_permissions WHERE permission_id = (SELECT id FROM permissions WHERE key = $1)`, key)
	exec(string(sql))
	var n int
	e.must(tx.QueryRow(e.ctx, `SELECT count(*) FROM role_permissions WHERE permission_id = (SELECT id FROM permissions WHERE key = $1)`, key).Scan(&n))
	if n != 0 {
		t.Error("ein erneuter Lauf vergibt Entzogenes")
	}
}
