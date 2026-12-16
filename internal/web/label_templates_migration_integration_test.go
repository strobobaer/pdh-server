//go:build integration

// Migration 320: gespeicherte Etiketten-Layouts werden Vorlagen, labels.design bekommt genau,
// wer bisher gestalten durfte. Die Migration wird in einer zurückgerollten Transaktion erneut
// ausgeführt (Tabelle und Recht vorher entfernt).
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run LabelTemplate ./internal/web/
package web

import (
	"os"
	"testing"
)

func TestLabelTemplateMigration(t *testing.T) {
	e := newATEnv(t)
	sql, err := os.ReadFile("../../migrations/320_label_templates.up.sql")
	e.must(err)
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer func() { _ = tx.Rollback(e.ctx) }()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := tx.Exec(e.ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	one := func(q string, args ...any) string {
		t.Helper()
		var s string
		if err := tx.QueryRow(e.ctx, q, args...).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	exec(`DROP TABLE label_templates`)
	exec(`DELETE FROM permissions WHERE key = 'labels.design'`)
	exec(`DELETE FROM app_settings WHERE key LIKE 'label_layout:%'`)
	exec(`INSERT INTO app_settings (key, value) VALUES ('label_layout:62x29', '{"size":"62x29","elements":[{"key":"pn","x":1,"y":2,"w":30,"h":5,"size":9,"visible":true}]}')`)
	exec(`INSERT INTO app_settings (key, value) VALUES ('label_layout:a4-105x42', '{"size":"a4-105x42","elements":[]}')`)
	exec(`INSERT INTO app_settings (key, value) VALUES ('label_layout:100x50', 'kein json')`)

	role := func(key string, perms ...string) {
		t.Helper()
		exec(`INSERT INTO roles (key, label) VALUES ($1, $1)`, key)
		for _, p := range perms {
			exec(`INSERT INTO role_permissions (role_id, permission_id) SELECT r.id, p.id FROM roles r, permissions p WHERE r.key = $1 AND p.key = $2`, key, p)
		}
	}
	rEdit, rAdm, rPrn, rNone := "lte"+e.sfx, "lta"+e.sfx, "ltp"+e.sfx, "ltn"+e.sfx
	role(rEdit, "inventory.edit")
	role(rAdm, "inventory.admin")
	role(rPrn, "printers.manage")
	role(rNone, "inventory.view")
	user := func(name, role string, overrides map[string]bool) string {
		t.Helper()
		id := one(`INSERT INTO users (username, email, password_hash, first_name, last_name, role, department, phone, is_system_user)
			VALUES ($1::text || $2::text, $1::text || $2::text || '@t.example', 'x', $1::text, 'T', $3, '', '', false) RETURNING id::text`, name, e.sfx, role)
		for k, g := range overrides {
			exec(`INSERT INTO user_permissions (user_id, permission_id, granted) SELECT $1::uuid, id, $3 FROM permissions WHERE key = $2`, id, k, g)
		}
		return id
	}
	uGrant := user("ltgrant", rNone, map[string]bool{"inventory.edit": true})
	uDeny := user("ltdeny", rEdit, map[string]bool{"inventory.edit": false})
	uDenyPrn := user("ltdenyprn", rEdit, map[string]bool{"inventory.edit": false, "printers.manage": true})
	uAdmGrant := user("ltadm", rNone, map[string]bool{"inventory.admin": true})
	uPlain := user("ltplain", rEdit, nil)

	exec(string(sql))

	got := one(`SELECT string_agg(name || '|' || size_key || '|' || width_mm || 'x' || height_mm || '|' || size_default || '|' || jsonb_array_length(elements), ';' ORDER BY size_key) FROM label_templates`)
	want := "Eigene Brother QL 62 × 29 mm|62x29|62.0x29.0|true|1;Eigene A4-Bogen 2 × 7 (105 × 42,3 mm)|a4-105x42|105.0x42.3|true|0"
	if got != want {
		t.Errorf("Vorlagen:\n%s\nerwartet\n%s", got, want)
	}
	for key, want := range map[string]string{rEdit: "1", rAdm: "1", rPrn: "1", rNone: "0", "admin": "1"} {
		if n := one(`SELECT COUNT(*)::text FROM role_permissions rp JOIN roles r ON r.id = rp.role_id JOIN permissions p ON p.id = rp.permission_id
			WHERE r.key = $1 AND p.key = 'labels.design' AND rp.department_id IS NULL`, key); n != want {
			t.Errorf("Rolle %s: %s, erwartet %s", key, n, want)
		}
	}
	for id, want := range map[string]string{uGrant: "true", uDeny: "false", uDenyPrn: "-", uAdmGrant: "true", uPlain: "-"} {
		if g := one(`SELECT COALESCE((SELECT up.granted::text FROM user_permissions up JOIN permissions p ON p.id = up.permission_id
			WHERE up.user_id = $1::uuid AND p.key = 'labels.design'), '-')`, id); g != want {
			t.Errorf("Person %s: %s, erwartet %s", one(`SELECT first_name FROM users WHERE id = $1::uuid`, id), g, want)
		}
	}
	// zweiter Lauf ändert nichts (auch keine gelöschten Vorlagen kommen wieder)
	exec(`DELETE FROM label_templates WHERE size_key = '62x29'`)
	exec(string(sql))
	if n := one(`SELECT COUNT(*)::text FROM label_templates`); n != "1" {
		t.Errorf("nach Wiederholung %s Vorlagen", n)
	}
}
