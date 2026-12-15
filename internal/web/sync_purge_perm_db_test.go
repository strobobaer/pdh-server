package web

import (
	"context"
	"fmt"
	"testing"
	"time"

	"pdh/internal/core/rbac"
	"pdh/internal/modules/extsync"
)

// purgePermEnv: Rolle mit sync.admin überall und tickets.admin nur in Abteilung A.
type purgePermEnv struct {
	h                *Handler
	actor            purgeActor
	profile          string
	ticketA, ticketB string
}

func newPurgePermEnv(t *testing.T) *purgePermEnv {
	t.Helper()
	h, id := purgeTestHandler(t)
	ctx := context.Background()
	pool := h.db
	one := func(q string, args ...any) string {
		t.Helper()
		var v string
		if err := pool.QueryRow(ctx, q, args...).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	sfx := fmt.Sprint(time.Now().UnixNano() % 1_000_000_000)
	depA := one(`INSERT INTO departments (name) VALUES ($1) RETURNING id::text`, "PurgeA "+sfx)
	depB := one(`INSERT INTO departments (name) VALUES ($1) RETURNING id::text`, "PurgeB "+sfx)
	infraA := one(`INSERT INTO infrastructure (name, type, department_id) VALUES ($1, 'building', $2::uuid) RETURNING id::text`, "IA "+sfx, depA)
	infraB := one(`INSERT INTO infrastructure (name, type, department_id) VALUES ($1, 'building', $2::uuid) RETURNING id::text`, "IB "+sfx, depB)
	role := "purge" + sfx
	exec(`INSERT INTO roles (key, label) VALUES ($1, 'Purge-Test')`, role)
	exec(`INSERT INTO role_permissions (role_id, permission_id) SELECT r.id, p.id FROM roles r, permissions p WHERE r.key = $1 AND p.key = 'sync.admin'`, role)
	exec(`INSERT INTO role_permissions (role_id, permission_id, department_id) SELECT r.id, p.id, $2::uuid FROM roles r, permissions p WHERE r.key = $1 AND p.key = 'tickets.admin'`, role, depA)
	user := one(`INSERT INTO users (username, email, password_hash, first_name, last_name, role, department, phone)
		VALUES ($1::text, $1::text || '@x', 'x', 'Purge', 'Test', $2, '', '') RETURNING id::text`, "pp"+sfx, role)
	mk := func(infra string) string {
		return one(`INSERT INTO tickets (title, status, created_by, origin, infrastructure_id) VALUES ($1, 'open'::ticket_status, $2::uuid, 'sync', $3::uuid) RETURNING id::text`,
			"Perm "+sfx, pdhSystemUserID, infra)
	}
	ta, tb := mk(infraA), mk(infraB)
	for i, tid := range []string{ta, tb} {
		exec(`INSERT INTO sync_links (profile_id, foreign_key, ref_type, ref_id) VALUES ($1::uuid, $2, 'ticket', $3::uuid)`, id, extsync.EncodeKey([]string{fmt.Sprint(i + 1)}), tid)
	}
	t.Cleanup(func() {
		c := context.Background()
		_, _ = pool.Exec(c, `DELETE FROM sync_links WHERE ref_id = ANY($1::uuid[])`, []string{ta, tb})
		_, _ = pool.Exec(c, `DELETE FROM tickets WHERE id = ANY($1::uuid[])`, []string{ta, tb})
		_, _ = pool.Exec(c, `DELETE FROM sync_purges WHERE profile_id = $1::uuid`, id)
		_, _ = pool.Exec(c, `DELETE FROM users WHERE id = $1::uuid`, user)
		_, _ = pool.Exec(c, `DELETE FROM role_permissions WHERE role_id IN (SELECT id FROM roles WHERE key = $1)`, role)
		_, _ = pool.Exec(c, `DELETE FROM roles WHERE key = $1`, role)
		_, _ = pool.Exec(c, `DELETE FROM infrastructure WHERE id = ANY($1::uuid[])`, []string{infraA, infraB})
		_, _ = pool.Exec(c, `DELETE FROM departments WHERE id = ANY($1::uuid[])`, []string{depA, depB})
	})
	h.rbac = rbac.NewService(rbac.NewRepository(pool))
	if err := h.rbac.Warm(ctx); err != nil {
		t.Fatal(err)
	}
	h.purgeAllowedHook = nil // die echte Prüfung
	return &purgePermEnv{h: h, actor: purgeActor{UserID: user, Role: role, Name: "Purge"}, profile: id, ticketA: ta, ticketB: tb}
}

func TestPermRecForByDepartment(t *testing.T) {
	e := newPurgePermEnv(t)
	ctx := context.Background()
	if !e.h.permRecFor(ctx, e.actor, "tickets.admin", "ticket", e.ticketA) {
		t.Error("tickets.admin in Abteilung A: erwartet ja")
	}
	if e.h.permRecFor(ctx, e.actor, "tickets.admin", "ticket", e.ticketB) {
		t.Error("tickets.admin in Abteilung B: erwartet nein")
	}
	if e.h.permRecFor(ctx, e.actor, "faults.admin", "ticket", e.ticketA) {
		t.Error("Recht ohne Zuweisung: erwartet nein")
	}
	if !e.h.permEverywhere(e.actor, "sync.admin") || e.h.permEverywhere(e.actor, "tickets.admin") {
		t.Error("Recht überall: sync.admin ja, tickets.admin nein")
	}
	if e.h.permRecFor(ctx, purgeActor{}, "tickets.admin", "ticket", e.ticketA) {
		t.Error("ohne Person: erwartet nein")
	}
}

func TestPurgePermPerRecord(t *testing.T) {
	e := newPurgePermEnv(t)
	st := runPurge(t, e.h, e.profile, func(r *purgeRequest) { r.Actor = e.actor })
	if st.Err != "" {
		t.Fatalf("Ausführung: %s", st.Err)
	}
	if st.Result == nil || st.Result.Deleted["ticket"] != 1 || st.Result.Kept["ticket"] != 1 {
		t.Fatalf("Ergebnis: %+v", st.Result)
	}
	var a, b int
	_ = e.h.db.QueryRow(context.Background(), `SELECT count(*) FROM tickets WHERE id = $1::uuid`, e.ticketA).Scan(&a)
	_ = e.h.db.QueryRow(context.Background(), `SELECT count(*) FROM tickets WHERE id = $1::uuid`, e.ticketB).Scan(&b)
	if a != 0 || b != 1 {
		t.Fatalf("A gelöscht erwartet, B bleibt – A:%d B:%d", a, b)
	}
	var why string
	for _, o := range st.Result.Outcomes {
		if o.Item.ID == e.ticketB {
			why = o.Reason
		}
	}
	if why != extsync.KeepNoPerm {
		t.Fatalf("Grund für B: %q", why)
	}
}

func TestPurgeOrphanNeedsEverywhere(t *testing.T) {
	e := newPurgePermEnv(t)
	allow := e.h.purgeAllowed(e.actor, e.profile, true)
	ctx := context.Background()
	// gelöschtes Profil: sync.admin überall genügt, tickets.admin nur in A
	if !allow(ctx, extsync.PurgeItem{Kind: extsync.RefTicket, ID: e.ticketA}) {
		t.Error("gelöschtes Profil, Abteilung A: erwartet ja")
	}
	// Recht auf eine Abteilung begrenzen: sync.admin nur in Abteilung A
	if _, err := e.h.db.Exec(ctx, `UPDATE role_permissions SET department_id = (SELECT department_id FROM infrastructure WHERE id = (SELECT infrastructure_id FROM tickets WHERE id = $2::uuid))
		WHERE role_id IN (SELECT id FROM roles WHERE key = $1) AND permission_id = (SELECT id FROM permissions WHERE key = 'sync.admin')`, e.actor.Role, e.ticketA); err != nil {
		t.Fatal(err)
	}
	if err := e.h.rbac.RefreshCache(ctx); err != nil {
		t.Fatal(err)
	}
	if e.h.purgeAllowed(e.actor, e.profile, true)(ctx, extsync.PurgeItem{Kind: extsync.RefTicket, ID: e.ticketA}) {
		t.Error("gelöschtes Profil mit sync.admin nur in A: erwartet nein")
	}
}
