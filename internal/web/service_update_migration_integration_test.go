//go:build integration

// Migration 271: Rollen- und Einzelrechte von system.cloudflare (ohne Abteilung) gehen auf system.service_update
// über – auch ausdrückliche Verweigerungen der Personen (granted = false).
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run TestServiceUpdateMigration ./internal/web/
package web

import (
	"os"
	"testing"
)

func TestServiceUpdateMigrationCopiesGrantsAndDenials(t *testing.T) {
	e := newATEnv(t)
	sql, err := os.ReadFile("../../migrations/271_service_update.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	granted := e.user("svu-ja", "worker", false)
	denied := e.user("svu-nein", "worker", false)
	local := e.user("svu-abt", "worker", false)
	dept := e.dept("SVU-Abteilung")
	cf := e.id(`SELECT id::text FROM permissions WHERE key = 'system.cloudflare'`)
	su := e.id(`SELECT id::text FROM permissions WHERE key = 'system.service_update'`)
	e.t.Cleanup(func() {
		for _, u := range []string{granted, denied, local} {
			_, _ = e.pool.Exec(e.ctx, `DELETE FROM user_permissions WHERE user_id = $1::uuid`, u)
		}
	})
	e.exec(`INSERT INTO user_permissions (user_id, permission_id, granted, department_id) VALUES ($1::uuid, $2::uuid, TRUE, NULL)`, granted, cf)
	e.exec(`INSERT INTO user_permissions (user_id, permission_id, granted, department_id) VALUES ($1::uuid, $2::uuid, FALSE, NULL)`, denied, cf)
	e.exec(`INSERT INTO user_permissions (user_id, permission_id, granted, department_id) VALUES ($1::uuid, $2::uuid, TRUE, $3::uuid)`, local, cf, dept)

	// die Anweisungen der Migration noch einmal ausführen (sie sind wiederholbar)
	if _, err := e.pool.Exec(e.ctx, string(sql)); err != nil {
		t.Fatalf("Migration erneut: %v", err)
	}

	get := func(u string) (found, g bool) {
		rows, err := e.pool.Query(e.ctx, `SELECT granted FROM user_permissions WHERE user_id = $1::uuid AND permission_id = $2::uuid AND department_id IS NULL`, u, su)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for rows.Next() {
			found = true
			_ = rows.Scan(&g)
		}
		return
	}
	if f, g := get(granted); !f || !g {
		t.Errorf("erteiltes Recht nicht übernommen: %v %v", f, g)
	}
	if f, g := get(denied); !f || g {
		t.Errorf("Verweigerung nicht übernommen: %v %v", f, g)
	}
	if f, _ := get(local); f {
		t.Error("ein nur in einer Abteilung erteiltes Recht darf nicht überall gelten")
	}
}
