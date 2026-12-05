//go:build integration

package web

import "testing"

func TestScreensaverMigration(t *testing.T) {
	e := newATEnv(t)
	if n := mustInt(e, `SELECT count(*) FROM permissions WHERE key IN ('screensaver.release','screensaver.assign') AND category = 'Leitstand & Dashboards'`); n != 2 {
		t.Fatalf("Rechte: %d, want 2", n)
	}
	// Jede Rolle mit terminal.slides.edit hat screensaver.release mit derselben Abteilungsebene
	if n := mustInt(e, `SELECT count(*) FROM role_permissions rp JOIN permissions o ON o.id = rp.permission_id AND o.key = 'terminal.slides.edit'
		WHERE NOT EXISTS (SELECT 1 FROM role_permissions x JOIN permissions p ON p.id = x.permission_id AND p.key = 'screensaver.release'
		WHERE x.role_id = rp.role_id AND (x.department_id IS NULL OR x.department_id = rp.department_id))`); n != 0 {
		t.Fatalf("%d Rollen mit terminal.slides.edit ohne screensaver.release", n)
	}
	if n := mustInt(e, `SELECT count(*) FROM role_permissions rp JOIN permissions o ON o.id = rp.permission_id AND o.key = 'system.ui_defaults'
		WHERE NOT EXISTS (SELECT 1 FROM role_permissions x JOIN permissions p ON p.id = x.permission_id AND p.key = 'screensaver.assign'
		WHERE x.role_id = rp.role_id AND (x.department_id IS NULL OR x.department_id = rp.department_id))`); n != 0 {
		t.Fatalf("%d Rollen mit system.ui_defaults ohne screensaver.assign", n)
	}
	if n := mustInt(e, `SELECT count(*) FROM screensaver_profiles WHERE is_default`); n != 1 {
		t.Fatalf("Vorgaben: %d, want 1", n)
	}
	// Vorgabe: „Allgemein“, ohne Abteilung, eigener Systembenutzer ohne Rechte, nicht anmeldbar
	if n := mustInt(e, `SELECT count(*) FROM screensaver_profiles p JOIN users u ON u.id = p.system_user_id
		WHERE p.is_default AND p.name = 'Allgemein' AND p.department_id IS NULL AND u.is_system_user
		  AND u.role = 'bildschirmschoner' AND u.password_hash = '!' AND u.active
		  AND NOT EXISTS (SELECT 1 FROM user_permissions up WHERE up.user_id = u.id)
		  AND NOT EXISTS (SELECT 1 FROM role_permissions rp JOIN roles r ON r.id = rp.role_id WHERE r.key = 'bildschirmschoner')`); n != 1 {
		t.Fatalf("Vorgabe-Profil falsch angelegt: %d", n)
	}
	if n := mustInt(e, `SELECT count(*) FROM terminal_slides WHERE screensaver_release`); n != 0 {
		t.Fatalf("%d Folien nach dem Update freigegeben, want 0", n)
	}
	// Zweite Vorgabe scheitert am Index
	if _, err := e.pool.Exec(e.ctx, `INSERT INTO screensaver_profiles (name, is_default) VALUES ('Zweite Vorgabe', true)`); err == nil {
		t.Fatal("zweite Vorgabe angenommen")
	}
}
