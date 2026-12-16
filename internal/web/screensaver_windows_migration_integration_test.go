//go:build integration

package web

import "testing"

// Migration 356: Recht, PCs als eigene Geräteart, Verteilcodes, signierte Programme.
func TestScreensaverWindowsMigration(t *testing.T) {
	e := newATEnv(t)
	if n := mustInt(e, `SELECT count(*) FROM permissions WHERE key = 'screensaver.windows' AND category = 'System & Sicherheit'`); n != 1 {
		t.Fatalf("Recht: %d, want 1", n)
	}
	if n := mustInt(e, `SELECT count(*) FROM role_permissions rp JOIN permissions o ON o.id = rp.permission_id AND o.key = 'system.manage_users'
		WHERE NOT EXISTS (SELECT 1 FROM role_permissions x JOIN permissions p ON p.id = x.permission_id AND p.key = 'screensaver.windows'
		WHERE x.role_id = rp.role_id AND (x.department_id IS NULL OR x.department_id = rp.department_id))`); n != 0 {
		t.Fatalf("%d Rollen mit system.manage_users ohne screensaver.windows", n)
	}
	if n := mustInt(e, `SELECT count(*) FROM role_permissions rp JOIN roles r ON r.id = rp.role_id AND r.key = 'admin'
		JOIN permissions p ON p.id = rp.permission_id AND p.key = 'screensaver.windows' WHERE rp.department_id IS NULL`); n != 1 {
		t.Fatalf("admin ohne screensaver.windows überall: %d", n)
	}
	if n := mustInt(e, `SELECT count(*) FROM terminal_devices WHERE client_kind NOT IN ('terminal', 'schoner-pc')`); n != 0 {
		t.Fatalf("%d Geräte mit unbekannter Art", n)
	}
	bad := []struct{ name, q string }{
		{"unbekannte Geräteart", `INSERT INTO terminal_devices (user_id, name, secret_sha256, client_kind)
			SELECT system_user_id, 'x', 'mig-'||gen_random_uuid(), 'anderes' FROM screensaver_profiles WHERE is_default`},
		{"unbekannter Sperrgrund", `INSERT INTO terminal_devices (user_id, name, secret_sha256, revoked_reason)
			SELECT system_user_id, 'x', 'mig-'||gen_random_uuid(), 'irgendwas' FROM screensaver_profiles WHERE is_default`},
		{"Verteilcode für 51 PCs", `INSERT INTO screensaver_pc_codes (code_sha256, profile_id, max_uses, expires_at)
			SELECT 'mig-'||gen_random_uuid(), id, 51, NOW() + interval '1 hour' FROM screensaver_profiles WHERE is_default`},
		{"Verteilcode über 24 Stunden", `INSERT INTO screensaver_pc_codes (code_sha256, profile_id, max_uses, expires_at)
			SELECT 'mig-'||gen_random_uuid(), id, 10, NOW() + interval '25 hours' FROM screensaver_profiles WHERE is_default`},
		{"Programmversion ohne Form", `INSERT INTO screensaver_pc_programs (version, sha256, size, data) VALUES ('1.0', 'x', 1, '\x00')`},
	}
	for _, b := range bad {
		if _, err := e.pool.Exec(e.ctx, b.q); err == nil {
			t.Fatalf("%s angenommen", b.name)
		}
	}
}
