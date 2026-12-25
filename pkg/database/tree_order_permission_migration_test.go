//go:build integration

package database

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Migration 465: system.tree_order bekommen nur Rollen mit system.ui_defaults überall, nie die
// Systemrolle bildschirmschoner; die Migration lässt sich wiederholen.
func TestMigrationTreeOrderPermission(t *testing.T) {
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
	sqlText, err := os.ReadFile(filepath.Join(migrationsDir, "465_tree_order_permission.up.sql"))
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
	must(`INSERT INTO roles (key, label) VALUES ('t_tree_a', 'A überall'), ('t_tree_b', 'B nur Abteilung'), ('t_tree_c', 'C ohne')`)
	var dept string
	if err := tx.QueryRow(ctx, `INSERT INTO departments (name) VALUES ('t_tree_abt') RETURNING id`).Scan(&dept); err != nil {
		t.Fatal(err)
	}
	must(`INSERT INTO role_permissions (role_id, permission_id) SELECT r.id, p.id FROM roles r, permissions p WHERE r.key IN ('t_tree_a','bildschirmschoner') AND p.key='system.ui_defaults' ON CONFLICT DO NOTHING`)
	must(`INSERT INTO role_permissions (role_id, permission_id, department_id) SELECT r.id, p.id, $1 FROM roles r, permissions p WHERE r.key='t_tree_b' AND p.key='system.ui_defaults'`, dept)
	for run := 1; run <= 2; run++ {
		must(string(sqlText))
		var bad, good int
		if err := tx.QueryRow(ctx, `SELECT COUNT(*) FILTER (WHERE r.key IN ('t_tree_b','t_tree_c','bildschirmschoner')),
			COUNT(*) FILTER (WHERE r.key = 't_tree_a')
			FROM role_permissions rp JOIN roles r ON r.id=rp.role_id JOIN permissions p ON p.id=rp.permission_id
			WHERE p.key='system.tree_order'`).Scan(&bad, &good); err != nil {
			t.Fatal(err)
		}
		if good != 1 || bad != 0 {
			t.Fatalf("Lauf %d: %d richtig, %d falsch", run, good, bad)
		}
	}
}
