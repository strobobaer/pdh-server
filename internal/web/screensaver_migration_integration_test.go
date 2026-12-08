//go:build integration

package web

import (
	"os"
	"testing"
)

func TestScreensaverMigration(t *testing.T) {
	e := newATEnv(t)
	if n := mustInt(e, `SELECT count(*) FROM permissions WHERE key IN ('screensaver.release','screensaver.assign') AND category = 'Leitstand & Dashboards'`); n != 2 {
		t.Fatalf("Rechte: %d, want 2", n)
	}
	// Jede Rolle mit terminal.slides.edit überall hat screensaver.release überall (das Recht gilt nur überall, F9)
	if n := mustInt(e, `SELECT count(*) FROM role_permissions rp JOIN permissions o ON o.id = rp.permission_id AND o.key = 'terminal.slides.edit'
		WHERE rp.department_id IS NULL AND NOT EXISTS (SELECT 1 FROM role_permissions x JOIN permissions p ON p.id = x.permission_id AND p.key = 'screensaver.release'
		WHERE x.role_id = rp.role_id AND x.department_id IS NULL)`); n != 0 {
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

// F9 (N4, C-A4): Die Migration gibt screensaver.release nur Rollen, die „Infobildschirm bearbeiten“ überall haben –
// Folien freigeben geht nur mit dem Recht überall; eine Abteilungsebene würde ein totes Recht anlegen. Die Datei läuft
// in einer Transaktion noch einmal (sie ist wiederholbar) und wird zurückgerollt.
func TestScreensaverMigrationReleaseOnlyEverywhere(t *testing.T) {
	e := newATEnv(t)
	sqlText, err := os.ReadFile("../../migrations/261_screensaver.up.sql")
	e.must(err)
	d := e.dept("ssMigDept")
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer func() { _ = tx.Rollback(e.ctx) }()
	role := func(key string, dept any) string {
		var id string
		e.must(tx.QueryRow(e.ctx, `INSERT INTO roles (key, label, is_builtin, level) VALUES ($1, $1, false, 1) RETURNING id::text`, key+e.sfx).Scan(&id))
		_, err := tx.Exec(e.ctx, `INSERT INTO role_permissions (role_id, permission_id, department_id)
			SELECT $1::uuid, id, $2::uuid FROM permissions WHERE key = 'terminal.slides.edit'`, id, dept)
		e.must(err)
		return id
	}
	inDept, everywhere := role("ss-mig-abt-", d), role("ss-mig-alle-", nil)
	_, err = tx.Exec(e.ctx, string(sqlText))
	e.must(err)
	release := func(rid string) (n int, global int) {
		e.must(tx.QueryRow(e.ctx, `SELECT count(*), count(*) FILTER (WHERE rp.department_id IS NULL) FROM role_permissions rp
			JOIN permissions p ON p.id = rp.permission_id AND p.key = 'screensaver.release' WHERE rp.role_id = $1::uuid`, rid).Scan(&n, &global))
		return
	}
	if n, _ := release(inDept); n != 0 {
		t.Errorf("Rolle mit terminal.slides.edit nur in einer Abteilung: %d× screensaver.release, want 0", n)
	}
	if n, g := release(everywhere); n != 1 || g != 1 {
		t.Errorf("Rolle mit terminal.slides.edit überall: %d (überall %d), want 1/1", n, g)
	}
}
