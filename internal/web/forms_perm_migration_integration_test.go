//go:build integration

// Rechte „Formulare“ aus den Protokoll-Rechten (Migration 394) und die Wirkung der Regeln im Web.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run Forms ./internal/web/
package web

import (
	"context"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"pdh/pkg/database"
)

func formsPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("PDH_TEST_DSN")
	if dsn == "" {
		t.Skip("PDH_TEST_DSN nicht gesetzt")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if err := database.RunMigrations(ctx, pool, "../../migrations"); err != nil {
		t.Fatal(err)
	}
	return pool
}

// Jede Rolle, die früher ein Protokoll-Recht hatte, hat das entsprechende Formulare-Recht
// mindestens in derselben Abteilung (Rechte-Migration 394); der Bildschirmschoner bleibt unberührt.
func TestFormsRolesMigrated(t *testing.T) {
	pool := formsPool(t)
	ctx := context.Background()
	pairs := [][2]string{{"protocols.view", "forms.view"}, {"protocols.create", "forms.create"},
		{"protocols.release", "forms.release"}, {"protocols.send", "forms.create"}, {"protocols.send", "forms.release"},
		{"protocols.admin", "forms.admin"}}
	for _, p := range pairs {
		var missing int
		err := pool.QueryRow(ctx, `SELECT count(*) FROM role_permissions o
			JOIN permissions po ON po.id = o.permission_id AND po.key = $1
			JOIN roles r ON r.id = o.role_id AND r.key <> 'bildschirmschoner'
			WHERE NOT EXISTS (SELECT 1 FROM role_permissions n JOIN permissions pn ON pn.id = n.permission_id AND pn.key = $2
				WHERE n.role_id = o.role_id AND (n.department_id IS NULL OR n.department_id IS NOT DISTINCT FROM o.department_id))`,
			p[0], p[1]).Scan(&missing)
		if err != nil {
			t.Fatal(err)
		}
		if missing != 0 {
			t.Errorf("%s -> %s: %d Rollen ohne das neue Recht", p[0], p[1], missing)
		}
	}
}

// Wer lesen darf, darf drucken.
func TestFormsPrintForEveryViewer(t *testing.T) {
	pool := formsPool(t)
	var missing int
	if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM role_permissions v
		JOIN permissions pv ON pv.id = v.permission_id AND pv.key = 'forms.view'
		WHERE NOT EXISTS (SELECT 1 FROM role_permissions n JOIN permissions pn ON pn.id = n.permission_id AND pn.key = 'forms.print'
			WHERE n.role_id = v.role_id AND (n.department_id IS NULL OR n.department_id IS NOT DISTINCT FROM v.department_id))`).Scan(&missing); err != nil {
		t.Fatal(err)
	}
	if missing != 0 {
		t.Errorf("%d Rollen dürfen lesen, aber nicht drucken", missing)
	}
}

func TestFormsBildschirmschonerUntouched(t *testing.T) {
	pool := formsPool(t)
	var n int
	if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM role_permissions rp
		JOIN roles r ON r.id = rp.role_id AND r.key = 'bildschirmschoner'
		JOIN permissions p ON p.id = rp.permission_id AND p.key LIKE 'forms.%'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Errorf("die Rolle bildschirmschoner hat %d Formulare-Rechte", n)
	}
}

func TestFormsAdminHasAllEverywhere(t *testing.T) {
	pool := formsPool(t)
	var n int
	if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM role_permissions rp
		JOIN roles r ON r.id = rp.role_id AND r.key = 'admin'
		JOIN permissions p ON p.id = rp.permission_id AND p.key LIKE 'forms.%' AND rp.department_id IS NULL`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 5 {
		t.Errorf("admin hat %d von 5 Formulare-Rechten überall", n)
	}
}
