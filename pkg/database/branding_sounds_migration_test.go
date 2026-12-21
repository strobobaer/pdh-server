//go:build integration

package database

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Migration 427: Das Recht branding.sounds bekommen genau die Rollen (und Einzelrechte), die system.ui_defaults
// überall haben; die Migration lässt sich wiederholen.
func TestMigrationBrandingSounds(t *testing.T) {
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
	sqlText, err := os.ReadFile(filepath.Join(migrationsDir, "427_branding_sounds.up.sql"))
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
	must(`DELETE FROM role_permissions WHERE permission_id = (SELECT id FROM permissions WHERE key = 'branding.sounds')`)
	must(`INSERT INTO roles (key, label) VALUES ('t_snd_a', 'A überall'), ('t_snd_b', 'B nur Abteilung'), ('t_snd_c', 'C ohne')`)
	var dept string
	if err := tx.QueryRow(ctx, `INSERT INTO departments (name) VALUES ('t_snd_abt') RETURNING id`).Scan(&dept); err != nil {
		t.Fatal(err)
	}
	must(`INSERT INTO role_permissions (role_id, permission_id) SELECT r.id, p.id FROM roles r, permissions p WHERE r.key='t_snd_a' AND p.key='system.ui_defaults'`)
	must(`INSERT INTO role_permissions (role_id, permission_id, department_id) SELECT r.id, p.id, $1 FROM roles r, permissions p WHERE r.key='t_snd_b' AND p.key='system.ui_defaults'`, dept)
	for run := 1; run <= 2; run++ {
		must(string(sqlText))
		var label, cat string
		if err := tx.QueryRow(ctx, `SELECT label, category FROM permissions WHERE key='branding.sounds'`).Scan(&label, &cat); err != nil {
			t.Fatalf("Lauf %d: Recht fehlt: %v", run, err)
		}
		if cat != "System & Sicherheit" || label == "" {
			t.Fatalf("Lauf %d: Bezeichnung %q, Kategorie %q", run, label, cat)
		}
		got := map[string]int{}
		rows, err := tx.Query(ctx, `SELECT r.key, COUNT(*) FROM role_permissions rp JOIN roles r ON r.id=rp.role_id
			JOIN permissions p ON p.id=rp.permission_id WHERE p.key='branding.sounds' AND r.key LIKE 't\_snd\_%' GROUP BY r.key`)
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
		if got["t_snd_a"] != 1 || len(got) != 1 {
			t.Fatalf("Lauf %d: Vergabe %v, erwartet nur t_snd_a", run, got)
		}
	}
}
