//go:build integration

// Rechte „Formulare“ aus den Protokoll-Rechten (Migration 397) und die Wirkung der Regeln im Web.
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
// mindestens in derselben Abteilung (Rechte-Migration 397); der Bildschirmschoner bleibt unberührt.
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
		JOIN permissions p ON p.id = rp.permission_id AND p.key IN ('forms.view', 'forms.create', 'forms.print', 'forms.release', 'forms.admin', 'forms.labels') AND rp.department_id IS NULL`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 6 { // forms.view/create/print/release/admin und forms.labels (Migration 410)
		t.Errorf("admin hat %d von 6 Formulare-Rechten überall", n)
	}
	var slides int
	if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM role_permissions rp
		JOIN roles r ON r.id = rp.role_id AND r.key = 'admin'
		JOIN permissions p ON p.id = rp.permission_id AND p.key = 'forms.slides' AND rp.department_id IS NULL`).Scan(&slides); err != nil {
		t.Fatal(err)
	}
	if slides != 1 {
		t.Errorf("admin hat forms.slides nicht überall (%d)", slides)
	}
}

// Einzelrechte und Verbote werden mit abgebildet (Migration 397, nochmals gegen frische Testbenutzer ausgeführt):
// Verbote bleiben Verbote, ein Verbot von protocols.send gilt für forms.release.
func TestFormsIndividualRightsMigrated(t *testing.T) {
	e := newProtoEnv(t)
	allow := e.person("mig_allow", "")
	deny := e.person("mig_deny", "")
	mixed := e.person("mig_mixed", "")
	both := e.person("mig_both", "")
	set := func(uid, key string, granted bool) {
		e.exec(`INSERT INTO user_permissions (user_id, permission_id, granted) SELECT $1::uuid, id, $3 FROM permissions WHERE key = $2
			ON CONFLICT (user_id, permission_id) DO UPDATE SET granted = EXCLUDED.granted`, uid, key, granted)
	}
	set(allow, "protocols.send", true)
	set(deny, "protocols.send", false)
	set(mixed, "protocols.create", false)
	set(mixed, "protocols.send", true)
	set(both, "protocols.release", true) // Erlauben und Verbot zugleich: das Verbot gewinnt
	set(both, "protocols.send", false)
	raw, err := os.ReadFile(e.cwd + "/../../migrations/397_forms_permissions.up.sql")
	e.must(err)
	_, err = e.h.db.Exec(e.ctx, string(raw))
	e.must(err)
	state := func(uid, key string) string {
		var g *bool
		_ = e.h.db.QueryRow(e.ctx, `SELECT granted FROM user_permissions up JOIN permissions p ON p.id = up.permission_id
			WHERE up.user_id = $1::uuid AND p.key = $2`, uid, key).Scan(&g)
		switch {
		case g == nil:
			return "-"
		case *g:
			return "ja"
		}
		return "nein"
	}
	for _, c := range []struct{ uid, key, want string }{
		{allow, "forms.create", "ja"}, {allow, "forms.release", "ja"},
		{deny, "forms.release", "nein"}, {deny, "forms.create", "-"},
		{mixed, "forms.create", "nein"}, // Verbot bleibt Verbot
		{mixed, "forms.release", "ja"},
		{both, "forms.release", "nein"},
	} {
		if got := state(c.uid, c.key); got != c.want {
			t.Errorf("%s: %s, erwartet %s", c.key, got, c.want)
		}
	}
}
