package recmove

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Jede Referenz hat ein Verhalten beim Löschen; Zeit und Material sind DelNever.
func TestReferenceListHasDeleteBehaviour(t *testing.T) {
	valid := map[string]bool{DelCascade: true, DelSetNull: true, DelRows: true, DelNever: true, DelBlock: true, DelCaller: true, DelKeep: true}
	for _, r := range fkRefs {
		if !valid[r.OnDelete] {
			t.Errorf("%s.%s: OnDelete fehlt oder ist unbekannt (%q)", r.Table, r.Column, r.OnDelete)
		}
	}
	for _, r := range polyRefs {
		if !valid[r.OnDelete] {
			t.Errorf("%s: OnDelete fehlt oder ist unbekannt (%q)", r.Table, r.OnDelete)
		}
	}
	never := strings.Join(NeverRefs(), " ")
	for _, want := range []string{"time_entries.ref_id", "work_sessions.ref_id", "stock_movements.ticket_id", "stock_movements.fault_id"} {
		if !strings.Contains(never, want) {
			t.Errorf("%s muss DelNever sein (Anti-Ziel: Buchungen bleiben)", want)
		}
	}
}

// newRecord legt einen Vorgang der Art mit Verlauf, Kategorie, Weiterleitung und Anhang an.
func newRecord(t *testing.T, pool *pgxpool.Pool, kind string) string {
	t.Helper()
	ctx := context.Background()
	infra := newInfra(t, pool)
	var id string
	switch kind {
	case KindTicket:
		id = newTicket(t, pool, infra, "Löschen "+suffix(), "open")
		_, err := pool.Exec(ctx, `INSERT INTO ticket_comments (ticket_id, user_id, text) VALUES ($1::uuid, $2::uuid, 'Kommentar')`, id, systemUser)
		must(t, err)
	case KindFault:
		id = newFault(t, pool, infra, "Löschen "+suffix(), "detected")
	case KindSetup, KindClean:
		must(t, pool.QueryRow(ctx, `INSERT INTO setup_times (infrastructure_id, started_at, ended_at, reason_id, origin, status, max_minutes, grace_minutes, note, created_by, kind)
			VALUES ($1::uuid, '2026-11-03 06:00+00', '2026-11-03 07:00+00', $2::uuid, 'sync', 'done', 120, 15, 'Rüsten', $3::uuid, $4) RETURNING id::text`,
			infra, setupReason(t, pool), systemUser, kind).Scan(&id))
	case KindDowntime:
		var reason string
		must(t, pool.QueryRow(ctx, `SELECT id::text FROM downtime_reasons ORDER BY sort LIMIT 1`).Scan(&reason))
		must(t, pool.QueryRow(ctx, `INSERT INTO downtimes (infrastructure_id, reason_id, reason_name, started_at, ended_at, origin, note, created_by)
			VALUES ($1::uuid, $2::uuid, 'Grund', '2026-11-04 06:00+00', '2026-11-04 07:00+00', 'sync', 'Band steht', $3::uuid) RETURNING id::text`,
			infra, reason, systemUser).Scan(&id))
	}
	ht := histRef(kind)
	_, err := pool.Exec(ctx, `INSERT INTO record_history (ref_type, ref_id, action, message, created_by) VALUES ($1, $2::uuid, 'created', 'x', $3::uuid)`, ht, id, systemUser)
	must(t, err)
	_, err = pool.Exec(ctx, `INSERT INTO record_categories (module, record_id, category_id) VALUES ($1, $2::uuid, $3::uuid)`, ht, id, newCategory(t, pool))
	must(t, err)
	_, err = pool.Exec(ctx, `INSERT INTO attachments (ref_type, ref_id, filename, filepath, created_by) VALUES ($1, $2::uuid, 'a.txt', $3, $4::uuid)`,
		ht, id, "uploads/test/"+suffix()+".txt", systemUser)
	must(t, err)
	var other string
	must(t, pool.QueryRow(ctx, `SELECT pdh_uuid_v7()::text`).Scan(&other))
	_, err = pool.Exec(ctx, `INSERT INTO record_moved (old_type, old_id, new_type, new_id) VALUES ('ticket', $1::uuid, $2, $3::uuid)`, other, kind, id)
	must(t, err)
	t.Cleanup(func() {
		c := context.Background()
		_, _ = pool.Exec(c, `DELETE FROM record_moved WHERE old_id = $1::uuid OR new_id = $1::uuid`, id)
		_, _ = pool.Exec(c, `DELETE FROM record_history WHERE ref_id = $1::uuid`, id)
		_, _ = pool.Exec(c, `DELETE FROM record_categories WHERE record_id = $1::uuid`, id)
		_, _ = pool.Exec(c, `DELETE FROM attachments WHERE ref_id = $1::uuid`, id)
	})
	return id
}

func TestDeleteRecordNeverWithBookings(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	infra := newInfra(t, pool)

	// Zeitbuchung
	tid := newTicket(t, pool, infra, "Zeit "+suffix(), "open")
	_, err := pool.Exec(ctx, `INSERT INTO time_entries (user_id, ref_type, ref_id, started_at, ended_at)
		VALUES ($1::uuid, 'ticket', $2::uuid, now() - interval '3 hours', now() - interval '2 hours')`, systemUser, tid)
	must(t, err)
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM time_entries WHERE ref_id = $1::uuid`, tid)
	})
	tx, err := pool.Begin(ctx)
	must(t, err)
	if _, err := DeleteRecord(ctx, tx, KindTicket, tid); !errors.Is(err, ErrNeverDelete) {
		t.Fatalf("Zeit: erwartet ErrNeverDelete, bekam %v", err)
	}
	_ = tx.Rollback(ctx)
	if n := count(t, pool, `SELECT count(*) FROM tickets WHERE id = $1::uuid`, tid); n != 1 {
		t.Fatal("Ticket mit Zeit entfernt")
	}

	// Material
	fid := newFault(t, pool, infra, "Material "+suffix(), "detected")
	part, node := stockPart(t, pool, 5)
	_, err = pool.Exec(ctx, `INSERT INTO stock_movements (part_id, type, qty, qty_before, qty_after, storage_node_id, created_by, fault_id)
		VALUES ($1::uuid, 'out', 1, 5, 4, $2::uuid, $3::uuid, $4::uuid)`, part, node, systemUser, fid)
	must(t, err)
	tx, err = pool.Begin(ctx)
	must(t, err)
	if _, err := DeleteRecord(ctx, tx, KindFault, fid); !errors.Is(err, ErrNeverDelete) {
		t.Fatalf("Material: erwartet ErrNeverDelete, bekam %v", err)
	}
	_ = tx.Rollback(ctx)
	if n := count(t, pool, `SELECT count(*) FROM stock_movements WHERE fault_id = $1::uuid`, fid); n != 1 {
		t.Fatal("Lagerbewegung verändert")
	}
}

func TestDeleteRecordLeavesNoOrphans(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	for _, kind := range []string{KindTicket, KindFault, KindSetup, KindClean, KindDowntime} {
		id := newRecord(t, pool, kind)
		tx, err := pool.Begin(ctx)
		must(t, err)
		res, err := DeleteRecord(ctx, tx, kind, id)
		if err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
		must(t, tx.Commit(ctx))
		if len(res.Attachments) != 1 {
			t.Errorf("%s: Anhangspfade %v", kind, res.Attachments)
		}
		left, err := Leftovers(ctx, pool, id)
		must(t, err)
		if len(left) != 0 {
			t.Errorf("%s: Waisen %v", kind, left)
		}
		if n := count(t, pool, `SELECT count(*) FROM record_moved WHERE old_id = $1::uuid OR new_id = $1::uuid`, id); n != 0 {
			t.Errorf("%s: record_moved bleibt", kind)
		}
	}
}

func TestDeleteRecordBlockedByOtherModule(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	infra := newInfra(t, pool)
	tid := newTicket(t, pool, infra, "Nok "+suffix(), "open")
	_, err := pool.Exec(ctx, `INSERT INTO infra_nok_tickets (ticket_id, infrastructure_id) VALUES ($1::uuid, $2::uuid)`, tid, infra)
	must(t, err)
	tx, err := pool.Begin(ctx)
	must(t, err)
	defer tx.Rollback(ctx) //nolint:errcheck
	if _, err := DeleteRecord(ctx, tx, KindTicket, tid); !errors.Is(err, ErrLinkedDelete) {
		t.Fatalf("erwartet ErrLinkedDelete: %v", err)
	}
}
