//go:build integration

package database

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Migration 472: Das Recht forms.letterhead bekommen genau die Rollen mit forms.admin überall (nicht die nur in einer
// Abteilung); die Migration lässt sich wiederholen.
func TestMigrationLetterheadRight(t *testing.T) {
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
	sqlText, err := os.ReadFile(filepath.Join(migrationsDir, "472_letterhead_right.up.sql"))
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
	must(`INSERT INTO roles (key, label) VALUES ('t_lh_a', 'A überall'), ('t_lh_b', 'B nur Abteilung'), ('t_lh_c', 'C ohne')`)
	var dept string
	if err := tx.QueryRow(ctx, `INSERT INTO departments (name) VALUES ('t_lh_abt') RETURNING id`).Scan(&dept); err != nil {
		t.Fatal(err)
	}
	must(`INSERT INTO role_permissions (role_id, permission_id) SELECT r.id, p.id FROM roles r, permissions p WHERE r.key='t_lh_a' AND p.key='forms.admin'`)
	must(`INSERT INTO role_permissions (role_id, permission_id, department_id) SELECT r.id, p.id, $1 FROM roles r, permissions p WHERE r.key='t_lh_b' AND p.key='forms.admin'`, dept)
	for run := 1; run <= 2; run++ {
		must(string(sqlText))
		var got string
		if err := tx.QueryRow(ctx, `SELECT COALESCE(string_agg(r.key, ',' ORDER BY r.key), '') FROM role_permissions rp JOIN roles r ON r.id=rp.role_id
			JOIN permissions p ON p.id=rp.permission_id WHERE p.key='forms.letterhead' AND r.key LIKE 't\_lh\_%'`).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != "t_lh_a" {
			t.Fatalf("Lauf %d: Vergabe %q, erwartet nur t_lh_a", run, got)
		}
	}
}
