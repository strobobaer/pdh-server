//go:build integration

package database

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Migration 440: Das Recht system.pgadmin_sso bekommen genau die Rollen, die system.server_config überall haben (nicht
// die nur in einer Abteilung); die Migration lässt sich wiederholen.
func TestMigrationPgadminSSO(t *testing.T) {
	dsn := os.Getenv("PDH_TEST_DSN")
	if dsn == "" {
		t.Skip("PDH_TEST_DSN nicht gesetzt")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := RunMigrations(ctx, pool, migrationsDir); err != nil {
		t.Fatal(err)
	}
	sqlText, err := os.ReadFile(filepath.Join(migrationsDir, "440_pgadmin_sso.up.sql"))
	if err != nil {
		t.Fatal(err)
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // Testdaten nie festschreiben
	must := func(q string, args ...any) {
		t.Helper()
		if _, err := tx.Exec(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	must(`DELETE FROM role_permissions WHERE permission_id = (SELECT id FROM permissions WHERE key = 'system.pgadmin_sso')`)
	must(`INSERT INTO roles (key, label) VALUES ('t_pga_a', 'A überall'), ('t_pga_b', 'B nur Abteilung'), ('t_pga_c', 'C ohne')`)
	var dept string
	if err := tx.QueryRow(ctx, `INSERT INTO departments (name) VALUES ('t_pga_abt') RETURNING id`).Scan(&dept); err != nil {
		t.Fatal(err)
	}
	must(`INSERT INTO role_permissions (role_id, permission_id) SELECT r.id, p.id FROM roles r, permissions p WHERE r.key='t_pga_a' AND p.key='system.server_config'`)
	must(`INSERT INTO role_permissions (role_id, permission_id, department_id) SELECT r.id, p.id, $1 FROM roles r, permissions p WHERE r.key='t_pga_b' AND p.key='system.server_config'`, dept)
	for run := 1; run <= 2; run++ {
		must(string(sqlText))
		var label, cat string
		if err := tx.QueryRow(ctx, `SELECT label, category FROM permissions WHERE key='system.pgadmin_sso'`).Scan(&label, &cat); err != nil {
			t.Fatalf("Lauf %d: Recht fehlt: %v", run, err)
		}
		if cat != "System & Sicherheit" || label == "" {
			t.Fatalf("Lauf %d: Bezeichnung %q, Kategorie %q", run, label, cat)
		}
		got := map[string]int{}
		rows, err := tx.Query(ctx, `SELECT r.key, COUNT(*) FROM role_permissions rp JOIN roles r ON r.id=rp.role_id
			JOIN permissions p ON p.id=rp.permission_id WHERE p.key='system.pgadmin_sso' AND r.key LIKE 't\_pga\_%' GROUP BY r.key`)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var k string
			var n int
			if err := rows.Scan(&k, &n); err != nil {
				t.Fatal(err)
			}
			got[k] = n
		}
		rows.Close()
		if got["t_pga_a"] != 1 || len(got) != 1 {
			t.Fatalf("Lauf %d: Vergabe %v, erwartet nur t_pga_a", run, got)
		}
	}
}
