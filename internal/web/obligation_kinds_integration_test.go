//go:build integration

// Migration 254: Arten Cybersecurity und Pflichtenheft, Recht infrastructure.cyber.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration ./internal/web -run TestObligationKindsMigration
package web

import (
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestObligationKindsMigration(t *testing.T) {
	e := newATEnv(t)
	infra := e.infra("OK-Anlage", "", "")

	ins := func(kind, status, version, details string) error {
		_, err := e.pool.Exec(e.ctx, `INSERT INTO infra_obligations (infrastructure_id, kind, title, status, version, details)
			VALUES ($1::uuid, $2, 'T', $3, $4, $5::jsonb)`, infra, kind, status, version, details)
		return err
	}
	if err := ins("cybersecurity", "", "", "{}"); err != nil {
		t.Fatalf("cybersecurity: %v", err)
	}
	if err := ins("specification", "draft", "1.0", `{"doc_type":"pflichtenheft"}`); err != nil {
		t.Fatalf("specification: %v", err)
	}
	for name, err := range map[string]error{
		"acceptance":  ins("acceptance", "", "", "{}"),
		"status foo":  ins("inspection", "foo", "", "{}"),
	} {
		var pe *pgconn.PgError
		if !errors.As(err, &pe) || pe.Code != "23514" {
			t.Errorf("%s: erwartet 23514, bekam %v", name, err)
		}
	}
	// Kennungen neuer Zeilen sind UUIDv7.
	var v string
	e.must(e.pool.QueryRow(e.ctx, `SELECT substr(id::text, 15, 1) FROM infra_obligations WHERE infrastructure_id = $1::uuid AND kind = 'cybersecurity'`, infra).Scan(&v))
	if v != "7" {
		t.Errorf("id nicht UUIDv7: Version %s", v)
	}

	var cat string
	e.must(e.pool.QueryRow(e.ctx, `SELECT category FROM permissions WHERE key = 'infrastructure.cyber'`).Scan(&cat))
	if cat != "Infrastruktur & Anlagen" {
		t.Errorf("Kategorie %q", cat)
	}

	// Rechte-Vergabe der Migration (läuft nur einmal) auf Testrollen nachgestellt.
	deptD := e.dept("OK-D")
	roleD := "ok-d-" + e.sfx
	roleIT := "ok-it-" + e.sfx
	e.exec(`INSERT INTO roles (key, label, level) VALUES ($1, $1, 10), ($2, $2, 10)`, roleD, roleIT)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(e.ctx, `DELETE FROM roles WHERE key IN ($1, $2)`, roleD, roleIT)
	})
	e.exec(`INSERT INTO role_permissions (role_id, permission_id, department_id)
		SELECT r.id, p.id, $2::uuid FROM roles r, permissions p WHERE r.key = $1 AND p.key = 'infrastructure.edit'`, roleD, deptD)
	e.exec(`INSERT INTO role_permissions (role_id, permission_id, department_id)
		SELECT r.id, p.id, NULL FROM roles r, permissions p WHERE r.key = $1 AND p.key = 'it.edit'`, roleIT)
	for _, src := range []string{"infrastructure.edit", "it.edit"} {
		e.exec(`INSERT INTO role_permissions (role_id, permission_id, department_id)
			SELECT rp.role_id, p.id, rp.department_id
			  FROM role_permissions rp
			  JOIN permissions o ON o.id = rp.permission_id AND o.key = $1
			  JOIN roles r ON r.id = rp.role_id AND r.key IN ($2, $3)
			  CROSS JOIN permissions p
			 WHERE p.key = 'infrastructure.cyber'
			ON CONFLICT (role_id, permission_id) DO UPDATE SET department_id = NULL
			  WHERE EXCLUDED.department_id IS NULL`, src, roleD, roleIT)
	}
	dept := func(role string) (string, bool) {
		var d *string
		e.must(e.pool.QueryRow(e.ctx, `SELECT rp.department_id::text FROM role_permissions rp
			JOIN roles r ON r.id = rp.role_id JOIN permissions p ON p.id = rp.permission_id
			WHERE r.key = $1 AND p.key = 'infrastructure.cyber'`, role).Scan(&d))
		if d == nil {
			return "", true
		}
		return *d, false
	}
	if d, all := dept(roleD); all || d != deptD {
		t.Errorf("Rolle mit infrastructure.edit in Abteilung: erwartet %s, bekam %q (überall=%v)", deptD, d, all)
	}
	if _, all := dept(roleIT); !all {
		t.Errorf("Rolle mit it.edit überall: erwartet department_id NULL")
	}

	var n int
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM role_permissions rp JOIN roles r ON r.id = rp.role_id
		JOIN permissions p ON p.id = rp.permission_id WHERE r.key = 'admin' AND p.key = 'infrastructure.cyber'`).Scan(&n))
	if n != 1 {
		t.Errorf("Rolle admin ohne infrastructure.cyber")
	}
}