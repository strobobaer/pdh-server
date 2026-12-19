//go:build integration

// Migration 417: forms.slides gilt nur noch überall; Verbote bleiben Verbote; zweimal ausführbar.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run SlideRightsEverywhere ./internal/web/
package web

import (
	"os"
	"testing"
)

func TestSlideRightsEverywhere(t *testing.T) {
	e := newProtoEnv(t)
	dept := e.id(`INSERT INTO departments (name) VALUES ($1) RETURNING id::text`, "SR417 "+e.sfx)
	role := e.id(`INSERT INTO roles (key, label) VALUES ($1, 'Test') RETURNING id::text`, "sr417"+e.sfx[:8])
	t.Cleanup(func() {
		_, _ = e.pool.Exec(e.ctx, `DELETE FROM roles WHERE id = $1::uuid`, role)
		_, _ = e.pool.Exec(e.ctx, `DELETE FROM departments WHERE id = $1::uuid`, dept)
	})
	e.exec(`INSERT INTO role_permissions (role_id, permission_id, department_id) SELECT $1::uuid, id, $2::uuid FROM permissions WHERE key = 'forms.slides'`, role, dept)
	e.exec(`INSERT INTO role_permissions (role_id, permission_id, department_id) SELECT $1::uuid, id, $2::uuid FROM permissions WHERE key = 'forms.create'`, role, dept)
	allow := e.person("sr_allow", "")
	deny := e.person("sr_deny", "")
	other := e.person("sr_other", "")
	set := func(uid, key string, granted bool, d string) {
		e.exec(`INSERT INTO user_permissions (user_id, permission_id, granted, department_id) SELECT $1::uuid, id, $3, NULLIF($4,'')::uuid FROM permissions WHERE key = $2
			ON CONFLICT (user_id, permission_id) DO UPDATE SET granted = EXCLUDED.granted, department_id = EXCLUDED.department_id`, uid, key, granted, d)
	}
	set(allow, "forms.slides", true, dept)
	set(deny, "forms.slides", false, dept)
	set(other, "forms.create", true, dept)

	raw, err := os.ReadFile(e.cwd + "/../../migrations/417_slide_rights_everywhere.up.sql")
	e.must(err)
	for i := 0; i < 2; i++ { // zweimal: wiederholbar
		_, err = e.h.db.Exec(e.ctx, string(raw))
		e.must(err)
	}
	var withDept int
	if err := e.h.db.QueryRow(e.ctx, `SELECT (SELECT count(*) FROM role_permissions rp JOIN permissions p ON p.id = rp.permission_id AND p.key = 'forms.slides' WHERE rp.department_id IS NOT NULL)
		+ (SELECT count(*) FROM user_permissions up JOIN permissions p ON p.id = up.permission_id AND p.key = 'forms.slides' WHERE up.department_id IS NOT NULL)`).Scan(&withDept); err != nil {
		t.Fatal(err)
	}
	if withDept != 0 {
		t.Errorf("%d Zeilen von forms.slides haben noch eine Abteilung", withDept)
	}
	var roleNull int
	e.must(e.h.db.QueryRow(e.ctx, `SELECT count(*) FROM role_permissions rp JOIN permissions p ON p.id = rp.permission_id AND p.key = 'forms.slides'
		WHERE rp.role_id = $1::uuid AND rp.department_id IS NULL`, role).Scan(&roleNull))
	if roleNull != 1 {
		t.Errorf("Rolle: %d Zeilen überall, erwartet 1", roleNull)
	}
	var createDept int
	e.must(e.h.db.QueryRow(e.ctx, `SELECT count(*) FROM role_permissions rp JOIN permissions p ON p.id = rp.permission_id AND p.key = 'forms.create'
		WHERE rp.role_id = $1::uuid AND rp.department_id = $2::uuid`, role, dept).Scan(&createDept))
	if createDept != 1 {
		t.Error("andere Rechte (forms.create) dürfen nicht angefasst werden")
	}
	state := func(uid, key string) string {
		var g bool
		var d *string
		if err := e.h.db.QueryRow(e.ctx, `SELECT granted, department_id::text FROM user_permissions up JOIN permissions p ON p.id = up.permission_id
			WHERE up.user_id = $1::uuid AND p.key = $2`, uid, key).Scan(&g, &d); err != nil {
			return "-"
		}
		s := "nein"
		if g {
			s = "ja"
		}
		if d != nil {
			s += "+Abteilung"
		}
		return s
	}
	for _, c := range []struct{ uid, key, want string }{
		{allow, "forms.slides", "ja"}, {deny, "forms.slides", "nein"}, {other, "forms.create", "ja+Abteilung"},
	} {
		if got := state(c.uid, c.key); got != c.want {
			t.Errorf("%s: %s, erwartet %s", c.key, got, c.want)
		}
	}
}
