package extsync

import (
	"context"
	"testing"
	"time"

	"pdh/internal/modules/inventory"
	"pdh/pkg/testdb"
)

// importedTicket legt eine Zeile an, importiert sie und liefert Kennung und Zeile.
func (f *inFix) importedOne(nr int64) string {
	f.t.Helper()
	f.row(nr, "Pumpe", "hoch", "offen")
	f.run(RunOptions{})
	id, _, _, _, _ := f.rec(k(int(nr)))
	return id
}

// stockPart legt Teil und Lagerort mit Bestand an.
func (f *inFix) stockPart(qty float64) (part, node string) {
	f.t.Helper()
	ctx := context.Background()
	pool := f.sf.pool
	must(f.t, pool.QueryRow(ctx, `INSERT INTO storage_nodes (name, type, created_by) VALUES ($1, 'regal', $2::uuid) RETURNING id::text`,
		"Regal "+f.tag+time.Now().Format("150405.000000"), systemUser).Scan(&node))
	must(f.t, pool.QueryRow(ctx, `INSERT INTO spare_parts (part_number, name, unit, created_by) VALUES ($1, 'Lager 6204', 'Stk', $2::uuid) RETURNING id::text`,
		"PG-"+f.tag+time.Now().Format("150405.000000"), systemUser).Scan(&part))
	f.t.Cleanup(func() {
		c := context.Background()
		_, _ = pool.Exec(c, `DELETE FROM ticket_pending_parts WHERE part_id = $1::uuid`, part)
		_, _ = pool.Exec(c, `DELETE FROM fault_pending_parts WHERE part_id = $1::uuid`, part)
		_ = testdb.PurgeStock(c, pool, testdb.Scope{Parts: []string{part}})
		_, _ = pool.Exec(c, `DELETE FROM spare_part_stock WHERE part_id = $1::uuid`, part)
		_, _ = pool.Exec(c, `DELETE FROM spare_parts WHERE id = $1::uuid`, part)
		_, _ = pool.Exec(c, `DELETE FROM storage_nodes WHERE id = $1::uuid`, node)
	})
	inv := inventory.NewService(inventory.NewRepository(pool))
	_, err := inv.Book(ctx, &inventory.BookMovementInput{PartID: part, Type: inventory.MovementIn, Qty: qty, StorageNodeID: node}, systemUser)
	must(f.t, err)
	return part, node
}

func TestPurgeGuardCases(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name   string
		setup  func(f *inFix, id string)
		hard   string
		edited bool
	}{
		{"unbearbeitet", func(*inFix, string) {}, "", false},
		{"Status durch Person", func(f *inFix, id string) {
			f.note("ticket", id, "status", "status", "in_progress", "", f.person())
		}, "", true},
		{"Kommentar einer Person", func(f *inFix, id string) {
			_, err := f.sf.pool.Exec(ctx, `INSERT INTO ticket_comments (ticket_id, user_id, text, origin) VALUES ($1::uuid, $2::uuid, 'Rückruf', '')`, id, f.person())
			must(f.t, err)
		}, "", true},
		{"übernommener Kommentar (Systembenutzer)", func(f *inFix, id string) {
			_, err := f.sf.pool.Exec(ctx, `INSERT INTO ticket_comments (ticket_id, user_id, text, origin) VALUES ($1::uuid, $2::uuid, 'Fremd', 'sync')`, id, systemUser)
			must(f.t, err)
		}, "", false},
		{"übernommene Maßnahme mit zugeordnetem Benutzer", func(f *inFix, id string) {
			_, err := f.sf.pool.Exec(ctx, `INSERT INTO ticket_actions (ticket_id, description, created_by, origin) VALUES ($1::uuid, 'Lager getauscht', $2::uuid, 'sync')`, id, f.person())
			must(f.t, err)
		}, "", false},
		{"übernommene Maßnahme nach Löschen des Profils", func(f *inFix, id string) {
			_, err := f.sf.pool.Exec(ctx, `INSERT INTO ticket_actions (ticket_id, description, created_by, origin) VALUES ($1::uuid, 'Lager getauscht', $2::uuid, 'sync')`, id, f.person())
			must(f.t, err)
			must(f.t, f.sf.s.DeleteProfile(ctx, f.p.ID))
		}, "", false},
		{"Maßnahme einer Person", func(f *inFix, id string) {
			_, err := f.sf.pool.Exec(ctx, `INSERT INTO ticket_actions (ticket_id, description, created_by, origin) VALUES ($1::uuid, 'Lager getauscht', $2::uuid, '')`, id, f.person())
			must(f.t, err)
		}, "", true},
		{"Anhang", func(f *inFix, id string) {
			_, err := f.sf.pool.Exec(ctx, `INSERT INTO attachments (ref_type, ref_id, filename, filepath, created_by) VALUES ('ticket', $1::uuid, 'a.txt', 'uploads/x/a.txt', $2::uuid)`, id, systemUser)
			must(f.t, err)
			f.t.Cleanup(func() { _, _ = f.sf.pool.Exec(ctx, `DELETE FROM attachments WHERE ref_id = $1::uuid`, id) })
		}, "", true},
		{"Material vorgemerkt", func(f *inFix, id string) {
			part, node := f.stockPart(5)
			_, err := f.sf.pool.Exec(ctx, `INSERT INTO ticket_pending_parts (ticket_id, part_id, storage_node_id, qty, created_by) VALUES ($1::uuid, $2::uuid, $3::uuid, 1, $4::uuid)`,
				id, part, node, systemUser)
			must(f.t, err)
		}, "", true},
		{"verknüpfte Aufgabe", func(f *inFix, id string) {
			var tid string
			must(f.t, f.sf.pool.QueryRow(ctx, `INSERT INTO tasks (title, created_by, linked_ticket_id) VALUES ('Nacharbeit', $2::uuid, $1::uuid) RETURNING id::text`, id, systemUser).Scan(&tid))
			f.t.Cleanup(func() { _, _ = f.sf.pool.Exec(ctx, `DELETE FROM tasks WHERE id = $1::uuid`, tid) })
		}, "", true},
		{"Leitstand-Aktion", func(f *inFix, id string) {
			_, err := f.sf.pool.Exec(ctx, `INSERT INTO global_dashboard_actions (ref_type, ref_id, action, comment, action_user_id) VALUES ('ticket', $1::uuid, 'done', 'Erledigt am Leitstand', $2::uuid)`, id, systemUser)
			must(f.t, err)
			f.t.Cleanup(func() { _, _ = f.sf.pool.Exec(ctx, `DELETE FROM global_dashboard_actions WHERE ref_id = $1::uuid`, id) })
		}, "", true},
		{"automatisch archiviert", func(f *inFix, id string) {
			f.note("ticket", id, "archived", "", "", "Automatisch archiviert", systemUser)
		}, "", false},
		{"Zeitbuchung", func(f *inFix, id string) {
			_, err := f.sf.pool.Exec(ctx, `INSERT INTO time_entries (user_id, ref_type, ref_id, started_at, ended_at)
				VALUES ($1::uuid, 'ticket', $2::uuid, now() - interval '3 hours', now() - interval '2 hours')`, f.person(), id)
			must(f.t, err)
			f.t.Cleanup(func() { _, _ = f.sf.pool.Exec(ctx, `DELETE FROM time_entries WHERE ref_id = $1::uuid`, id) })
		}, KeepBooked, false},
		{"Materialverbrauch", func(f *inFix, id string) {
			part, node := f.stockPart(5)
			inv := inventory.NewService(inventory.NewRepository(f.sf.pool))
			_, err := inv.Book(ctx, &inventory.BookMovementInput{PartID: part, Type: inventory.MovementOut, Qty: 1, StorageNodeID: node, TicketID: id}, systemUser)
			must(f.t, err)
		}, KeepBooked, false},
		{"Reservierung", func(f *inFix, id string) {
			part, node := f.stockPart(5)
			inv := inventory.NewService(inventory.NewRepository(f.sf.pool))
			_, err := inv.Reserve(ctx, "ticket", id, part, node, 1, systemUser)
			must(f.t, err)
		}, KeepBooked, false},
		{"zweites Profil", func(f *inFix, id string) {
			g := newInFix(t, fixOpt{target: RefTicket})
			_, err := f.sf.pool.Exec(ctx, `INSERT INTO sync_links (profile_id, foreign_key, ref_type, ref_id) VALUES ($1::uuid, '["99"]', 'ticket', $2::uuid)`, g.p.ID, id)
			must(f.t, err)
		}, KeepOther, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newInFix(t, fixOpt{target: RefTicket})
			id := f.importedOne(1)
			c.setup(f, id)
			tx, err := f.sf.pool.Begin(ctx)
			must(t, err)
			defer tx.Rollback(ctx) //nolint:errcheck
			g, err := purgeGuard(ctx, tx, f.p.ID, PurgeItem{Kind: RefTicket, ID: id}, map[string]bool{id: true})
			must(t, err)
			if g.Hard != c.hard || g.Bearbeitet() != c.edited {
				t.Fatalf("Hard %q (erwartet %q), Gründe %v (bearbeitet erwartet %v)", g.Hard, c.hard, g.Edited, c.edited)
			}
		})
	}
}
