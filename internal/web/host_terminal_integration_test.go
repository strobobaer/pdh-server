//go:build integration

// Migration 393: Recht „Terminal zum Linux-Host öffnen“ nur für die Rolle Administrator (überall), nicht über den
// Bereichsadministrator „Dienste“; Protokolltabelle mit UUIDv7 und Abschluss hängengebliebener Zeilen.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run TestHostTermMigration ./internal/web/
package web

import (
	"testing"
)

func TestHostTermMigrationRightOnlyAdmin(t *testing.T) {
	e := newATEnv(t)
	rows, err := e.pool.Query(e.ctx, `SELECT r.key, rp.department_id IS NULL FROM role_permissions rp
		JOIN roles r ON r.id = rp.role_id JOIN permissions p ON p.id = rp.permission_id WHERE p.key = 'services.terminal'`)
	e.must(err)
	var roles []string
	for rows.Next() {
		var k string
		var everywhere bool
		e.must(rows.Scan(&k, &everywhere))
		if !everywhere {
			t.Errorf("Rolle %s hat das Recht nur in einer Abteilung", k)
		}
		roles = append(roles, k)
	}
	rows.Close()
	if len(roles) != 1 || roles[0] != "admin" {
		t.Fatalf("Rollen mit services.terminal: %v, erwartet nur admin", roles)
	}

	admin := e.user("ht-admin", "admin", false)
	e.warm()
	if !e.rb.HasPermissionForUser(admin, "admin", permHostTerminal) {
		t.Error("Administrator hat das Recht nicht")
	}
	// Bereichsadministrator „Dienste“ als Einzelrecht: schließt das Terminal NICHT ein
	worker := e.user("ht-dienste", "worker", false)
	sa := e.id(`SELECT id::text FROM permissions WHERE key = 'services.admin'`)
	e.exec(`INSERT INTO user_permissions (user_id, permission_id, granted, department_id) VALUES ($1::uuid, $2::uuid, TRUE, NULL)`, worker, sa)
	e.t.Cleanup(func() { _, _ = e.pool.Exec(e.ctx, `DELETE FROM user_permissions WHERE user_id = $1::uuid`, worker) })
	e.must(e.rb.RefreshCache(e.ctx))
	if !e.rb.HasPermissionForUser(worker, "worker", "services.view") {
		t.Fatal("Vorbedingung: services.admin schließt services.view ein")
	}
	if e.rb.HasPermissionForUser(worker, "worker", permHostTerminal) {
		t.Error("services.admin darf das Terminal nicht einschließen")
	}
}

func TestHostTermMigrationSessionsTable(t *testing.T) {
	e := newATEnv(t)
	u := e.user("ht-prot", "admin", false)
	server := "ht-test-" + e.sfx
	e.t.Cleanup(func() { _, _ = e.pool.Exec(e.ctx, `DELETE FROM host_terminal_sessions WHERE server = $1`, server) })
	old := e.id(`INSERT INTO host_terminal_sessions (user_id, user_name, server, shell_user, started_at, remote_addr)
		VALUES ($1::uuid, 'ht-prot', $2, 'pdh', now() - interval '2 hours', '192.0.2.9') RETURNING id::text`, u, server)
	running := e.id(`INSERT INTO host_terminal_sessions (user_id, user_name, server, shell_user, started_at, remote_addr)
		VALUES ($1::uuid, 'ht-prot', $2, 'pdh', now() - interval '2 hours', '192.0.2.9') RETURNING id::text`, u, server)
	if v := e.id(`SELECT substr($1::text, 15, 1)`, old); v != "7" {
		t.Errorf("Kennung %s ist keine UUIDv7", old)
	}
	h := &Handler{db: e.pool}
	hostTermMarkActive(running, true)
	defer hostTermMarkActive(running, false)
	h.hostTermCloseStale(e.ctx, server)
	reason := func(id string) string {
		return e.id(`SELECT COALESCE(end_reason, '') FROM host_terminal_sessions WHERE id = $1::uuid`, id)
	}
	if r := reason(old); r != "restart" {
		t.Errorf("hängengebliebene Zeile: Grund %q, erwartet restart", r)
	}
	if r := reason(running); r != "" {
		t.Errorf("laufende Sitzung wurde geschlossen: %q", r)
	}
	found := false
	for _, row := range h.hostTermRecent(e.ctx) {
		if row.Server == server {
			found = true
			if row.Who == "" || row.Addr != "192.0.2.9" {
				t.Errorf("Zeile unvollständig: %+v", row)
			}
		}
	}
	if !found {
		t.Error("Letzte Sitzungen zeigen die Testzeilen nicht")
	}
	// Löschen der Person lässt das Protokoll stehen (Name bleibt)
	e.exec(`DELETE FROM host_terminal_sessions WHERE id = $1::uuid`, running)
	e.exec(`UPDATE host_terminal_sessions SET user_id = NULL WHERE id = $1::uuid`, old)
	if n := e.id(`SELECT user_name FROM host_terminal_sessions WHERE id = $1::uuid`, old); n != "ht-prot" {
		t.Errorf("Name nach Lösen der Person: %q", n)
	}
}
