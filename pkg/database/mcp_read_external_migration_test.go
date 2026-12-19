//go:build integration

package database

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Migration 422: Rollen und Personen mit mcp.admin bekommen mcp.read_external ausdrücklich (gleiche
// Abteilung); ein vorhandenes Verbot bleibt; die Migration lässt sich wiederholen.
func TestMigrationMcpReadExternalExplicit(t *testing.T) {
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
	sqlText, err := os.ReadFile(filepath.Join(migrationsDir, "422_mcp_read_external_explicit.up.sql"))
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
	var dept, u1, u2, u3, u4 string
	if err := tx.QueryRow(ctx, `INSERT INTO departments (name) VALUES ('t_mcp_abt') RETURNING id`).Scan(&dept); err != nil {
		t.Fatal(err)
	}
	must(`DELETE FROM role_permissions WHERE permission_id IN (SELECT id FROM permissions WHERE key = 'mcp.read_external')`)
	must(`DELETE FROM user_permissions WHERE permission_id IN (SELECT id FROM permissions WHERE key = 'mcp.read_external')`)
	must(`INSERT INTO roles (key, label) VALUES ('t_mcp_a', 'A'), ('t_mcp_b', 'B'), ('t_mcp_c', 'C')`)
	must(`INSERT INTO role_permissions (role_id, permission_id) SELECT r.id, p.id FROM roles r, permissions p WHERE r.key='t_mcp_c' AND p.key IN ('mcp.admin','mcp.read_external')`)
	must(`INSERT INTO role_permissions (role_id, permission_id) SELECT r.id, p.id FROM roles r, permissions p WHERE r.key='t_mcp_a' AND p.key='mcp.admin'`)
	must(`INSERT INTO role_permissions (role_id, permission_id, department_id) SELECT r.id, p.id, $1 FROM roles r, permissions p WHERE r.key='t_mcp_b' AND p.key='mcp.admin'`, dept)
	for i, p := range []*string{&u1, &u2, &u3, &u4} {
		name := []string{"t_mcp_u1", "t_mcp_u2", "t_mcp_u3", "t_mcp_u4"}[i]
		if err := tx.QueryRow(ctx, `INSERT INTO users (username, email, password_hash, role, first_name, last_name) VALUES ($1::text, $1::text || '@x.test', 'x', 'viewer', 'T', 'T') RETURNING id`, name).Scan(p); err != nil {
			t.Skipf("Benutzer lässt sich in dieser Datenbank nicht anlegen: %v", err)
		}
	}
	must(`INSERT INTO user_permissions (user_id, permission_id, granted) SELECT $1::uuid, id, true FROM permissions WHERE key='mcp.admin'`, u1)
	must(`INSERT INTO user_permissions (user_id, permission_id, granted) SELECT $1::uuid, id, true FROM permissions WHERE key='mcp.admin'`, u2)
	must(`INSERT INTO user_permissions (user_id, permission_id, granted) SELECT $1::uuid, id, false FROM permissions WHERE key='mcp.read_external'`, u2)

	// Person 3: mcp.admin ausdrücklich verboten, kein Eintrag für mcp.read_external -> bekommt dort ein Verbot
	must(`UPDATE users SET role = 't_mcp_a' WHERE id = $1::uuid`, u3)
	must(`INSERT INTO user_permissions (user_id, permission_id, granted) SELECT $1::uuid, id, false FROM permissions WHERE key='mcp.admin'`, u3)
	// Person 4: Rolle hatte mcp.read_external schon ausdrücklich -> kein neues Verbot, die Rolle gilt weiter
	must(`UPDATE users SET role = 't_mcp_c' WHERE id = $1::uuid`, u4)
	must(`INSERT INTO user_permissions (user_id, permission_id, granted) SELECT $1::uuid, id, false FROM permissions WHERE key='mcp.admin'`, u4)

	for run := 1; run <= 2; run++ {
		must(string(sqlText))
		var a, b int
		if err := tx.QueryRow(ctx, `SELECT count(*) FILTER (WHERE r.key='t_mcp_a' AND rp.department_id IS NULL),
				count(*) FILTER (WHERE r.key='t_mcp_b' AND rp.department_id = $1::uuid)
			FROM role_permissions rp JOIN roles r ON r.id=rp.role_id JOIN permissions p ON p.id=rp.permission_id
			WHERE p.key='mcp.read_external' AND r.key LIKE 't\_mcp\_%'`, dept).Scan(&a, &b); err != nil {
			t.Fatal(err)
		}
		if a != 1 || b != 1 {
			t.Fatalf("Lauf %d: Rollen a=%d b=%d, erwartet je 1", run, a, b)
		}
		var g1, g2 bool
		if err := tx.QueryRow(ctx, `SELECT granted FROM user_permissions up JOIN permissions p ON p.id=up.permission_id WHERE p.key='mcp.read_external' AND up.user_id=$1::uuid`, u1).Scan(&g1); err != nil || !g1 {
			t.Fatalf("Lauf %d: Person 1 ohne Recht: %v %v", run, g1, err)
		}
		if err := tx.QueryRow(ctx, `SELECT granted FROM user_permissions up JOIN permissions p ON p.id=up.permission_id WHERE p.key='mcp.read_external' AND up.user_id=$1::uuid`, u2).Scan(&g2); err != nil || g2 {
			t.Fatalf("Lauf %d: das Verbot der Person 2 muss bleiben: %v %v", run, g2, err)
		}
		var n4 int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM user_permissions up JOIN permissions p ON p.id=up.permission_id WHERE p.key='mcp.read_external' AND up.user_id=$1::uuid`, u4).Scan(&n4); err != nil || n4 != 0 {
			t.Fatalf("Lauf %d: Person 4 darf kein Verbot bekommen: %d %v", run, n4, err)
		}
		var g3 bool
		if err := tx.QueryRow(ctx, `SELECT granted FROM user_permissions up JOIN permissions p ON p.id=up.permission_id WHERE p.key='mcp.read_external' AND up.user_id=$1::uuid`, u3).Scan(&g3); err != nil || g3 {
			t.Fatalf("Lauf %d: Person 3 braucht ein Verbot: %v %v", run, g3, err)
		}
	}
}
