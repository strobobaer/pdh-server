package extsync

import (
	"context"
	"reflect"
	"testing"
)

func allowAll(context.Context, PurgeItem) bool { return true }

// purgeSnapshot zählt die Zeilen, die ein Löschlauf berühren könnte.
func (f *inFix) purgeSnapshot() [6]int {
	return [6]int{
		f.count(`SELECT count(*) FROM tickets WHERE origin = 'sync'`),
		f.count(`SELECT count(*) FROM faults WHERE origin = 'sync'`),
		f.count(`SELECT count(*) FROM sync_links WHERE profile_id = $1::uuid`, f.p.ID),
		f.count(`SELECT count(*) FROM record_history`),
		f.count(`SELECT count(*) FROM downtimes`),
		f.count(`SELECT count(*) FROM sync_outbox WHERE done_at IS NULL`),
	}
}

func (f *inFix) selectAll() []PurgeItem {
	f.t.Helper()
	items, err := SelectImports(context.Background(), f.sf.pool, PurgeFilter{ProfileID: f.p.ID})
	must(f.t, err)
	return items
}

func TestPurgeDryEqualsRunAndChangesNothing(t *testing.T) {
	ctx := context.Background()
	f := newInFix(t, fixOpt{target: RefTicket})
	for i := int64(1); i <= 5; i++ {
		f.row(i, "M", "hoch", "offen")
	}
	f.run(RunOptions{})
	id2, _, _, _, _ := f.rec(k(2))
	f.note("ticket", id2, "status", "status", "in_progress", "", f.person())
	items := f.selectAll()
	before := f.purgeSnapshot()
	dry, err := f.sf.s.PurgeImports(ctx, f.p.ID, items, PurgeOptions{Dry: true, Refetch: true, Allowed: allowAll})
	must(t, err)
	if f.purgeSnapshot() != before {
		t.Fatal("Vorschau hat etwas geändert")
	}
	run, err := f.sf.s.PurgeImports(ctx, f.p.ID, items, PurgeOptions{Refetch: true, Allowed: allowAll})
	must(t, err)
	if !reflect.DeepEqual(dry.Deleted, run.Deleted) || !reflect.DeepEqual(dry.Kept, run.Kept) {
		t.Fatalf("Vorschau %v/%v ≠ Ausführung %v/%v", dry.Deleted, dry.Kept, run.Deleted, run.Kept)
	}
	if run.Deleted["ticket"] != 4 || run.Kept["ticket"] != 1 {
		t.Fatalf("Zahlen: %v %v", run.Deleted, run.Kept)
	}
	if n := f.count(`SELECT count(*) FROM tickets WHERE id = $1::uuid`, id2); n != 1 {
		t.Fatal("bearbeiteter Vorgang wurde gelöscht")
	}
	// Angekreuzt wird auch der bearbeitete gelöscht.
	run2, err := f.sf.s.PurgeImports(ctx, f.p.ID, f.selectAll(), PurgeOptions{Refetch: true, Allowed: allowAll, Ticked: map[string]bool{id2: true}})
	must(t, err)
	if run2.Deleted["ticket"] != 1 {
		t.Fatalf("angekreuzt: %v", run2.Deleted)
	}
}

func TestPurgeTickedKeepsBookings(t *testing.T) {
	ctx := context.Background()
	f := newInFix(t, fixOpt{target: RefTicket})
	a := f.importedOne(1)
	b := f.importedOne(2)
	c := f.importedOne(3)
	_, err := f.sf.pool.Exec(ctx, `INSERT INTO ticket_comments (ticket_id, user_id, text, origin) VALUES ($1::uuid, $2::uuid, 'Rückruf', '')`, a, f.person())
	must(t, err)
	_, err = f.sf.pool.Exec(ctx, `INSERT INTO time_entries (user_id, ref_type, ref_id, started_at, ended_at)
		VALUES ($1::uuid, 'ticket', $2::uuid, now() - interval '3 hours', now() - interval '2 hours')`, f.person(), b)
	must(t, err)
	t.Cleanup(func() { _, _ = f.sf.pool.Exec(ctx, `DELETE FROM time_entries WHERE ref_id = $1::uuid`, b) })
	part, node := f.stockPart(5)
	_ = part
	_ = node
	moves := f.count(`SELECT count(*) FROM stock_movements WHERE ticket_id = $1::uuid`, c)
	res, err := f.sf.s.PurgeImports(ctx, f.p.ID, f.selectAll(), PurgeOptions{Refetch: false, Allowed: allowAll,
		Ticked: map[string]bool{a: true, b: true, c: true}})
	must(t, err)
	if n := f.count(`SELECT count(*) FROM tickets WHERE id = $1::uuid`, a); n != 0 {
		t.Fatal("A (bearbeitet, angekreuzt) sollte gelöscht sein")
	}
	if n := f.count(`SELECT count(*) FROM tickets WHERE id = $1::uuid`, b); n != 1 {
		t.Fatal("B (Zeitbuchung) darf nie gelöscht werden")
	}
	if f.count(`SELECT count(*) FROM time_entries WHERE ref_id = $1::uuid`, b) != 1 {
		t.Fatal("Zeitbuchung wurde angetastet")
	}
	var reason string
	for _, o := range res.Outcomes {
		if o.Item.ID == b {
			reason = o.Reason
		}
	}
	if reason != KeepBooked {
		t.Fatalf("Grund für B: %q", reason)
	}
	_ = moves
	// A hat die Sperre als Verknüpfung behalten (Refetch false).
	if l := f.link(k(1)); l.LastError != LinkErrPurged {
		t.Fatalf("Verknüpfung: %q", l.LastError)
	}
}

func TestPurgeSilentAndNoForeignWrites(t *testing.T) {
	ctx := context.Background()
	f := newInFix(t, fixOpt{target: RefTicket})
	id := f.importedOne(1)
	var linkID string
	must(t, f.sf.pool.QueryRow(ctx, `SELECT id::text FROM sync_links WHERE ref_id = $1::uuid`, id).Scan(&linkID))
	_, err := f.sf.pool.Exec(ctx, `INSERT INTO sync_outbox (link_id, kind, payload) VALUES ($1::uuid, 'comment', '{"text":"x"}'::jsonb)`, linkID)
	must(t, err)
	queue := f.count(`SELECT count(*) FROM record_change_queue`)
	alerts := f.count(`SELECT count(*) FROM push_alerts`)
	execs := len(f.ff.execStmts())
	res, err := f.sf.s.PurgeImports(ctx, f.p.ID, f.selectAll(), PurgeOptions{Refetch: false, Allowed: allowAll})
	must(t, err)
	if res.Deleted["ticket"] != 1 || res.OutboxDone != 1 {
		t.Fatalf("Ergebnis: %v, Warteliste %d", res.Deleted, res.OutboxDone)
	}
	if f.count(`SELECT count(*) FROM sync_outbox WHERE link_id = $1::uuid AND done_at IS NULL`, linkID) != 0 {
		t.Fatal("offener Wartelisteneintrag")
	}
	var note string
	must(t, f.sf.pool.QueryRow(ctx, `SELECT last_error FROM sync_outbox WHERE link_id = $1::uuid ORDER BY id DESC LIMIT 1`, linkID).Scan(&note))
	if note != OutboxDoneNote {
		t.Fatalf("Vermerk: %q", note)
	}
	if q, a := f.count(`SELECT count(*) FROM record_change_queue`), f.count(`SELECT count(*) FROM push_alerts`); q > queue || a != alerts {
		t.Fatalf("Warteschlange %d->%d, Meldungen %d->%d: beim Löschen entstanden Meldungen oder Änderungen zum Hinausschreiben", queue, q, alerts, a)
	}
	if len(f.ff.execStmts()) != execs {
		t.Fatal("das Fremdsystem wurde beschrieben")
	}
}

func TestPurgeReservationKept(t *testing.T) {
	ctx := context.Background()
	f := newInFix(t, fixOpt{target: RefTicket})
	id := f.importedOne(1)
	part, node := f.stockPart(5)
	_, err := f.sf.pool.Exec(ctx, `INSERT INTO ticket_pending_parts (ticket_id, part_id, storage_node_id, qty, created_by) VALUES ($1::uuid, $2::uuid, $3::uuid, 1, $4::uuid)`,
		id, part, node, systemUser)
	must(t, err)
	res, err := f.sf.s.PurgeImports(ctx, f.p.ID, f.selectAll(), PurgeOptions{Allowed: allowAll, Ticked: map[string]bool{id: true}})
	must(t, err)
	// Vorgemerktes Material ist ankreuzbar: Vormerkung geht mit, der Bestand bleibt.
	if res.Deleted["ticket"] != 1 {
		t.Fatalf("erwartet gelöscht: %v %v", res.Deleted, res.Kept)
	}
}

func TestPurgeDerivedDowntimeGoesWithFault(t *testing.T) {
	ctx := context.Background()
	f := newInFix(t, fixOpt{target: RefFault})
	id := f.importedOne(1)
	var infra string
	must(t, f.sf.pool.QueryRow(ctx, `INSERT INTO infrastructure (name, type) VALUES ($1, 'plant') RETURNING id::text`, "Purge A "+f.tag).Scan(&infra))
	_, err := f.sf.pool.Exec(ctx, `INSERT INTO downtimes (infrastructure_id, started_at, ended_at, origin, fault_id)
		VALUES ($1::uuid, now() - interval '3 hours', now() - interval '2 hours', 'sync', $2::uuid)`, infra, id)
	must(t, err)
	t.Cleanup(func() {
		_, _ = f.sf.pool.Exec(ctx, `DELETE FROM downtimes WHERE infrastructure_id = $1::uuid`, infra)
		_, _ = f.sf.pool.Exec(ctx, `DELETE FROM infrastructure WHERE id = $1::uuid`, infra)
	})
	items := []PurgeItem{{Kind: RefFault, ID: id}}
	res, err := f.sf.s.PurgeImports(ctx, f.p.ID, items, PurgeOptions{Allowed: allowAll})
	must(t, err)
	if res.Deleted["fault"] != 1 || res.Deleted["downtime"] != 1 {
		t.Fatalf("Ergebnis: %v %v", res.Deleted, res.Kept)
	}
	if f.count(`SELECT count(*) FROM downtimes WHERE infrastructure_id = $1::uuid`, infra) != 0 {
		t.Fatal("abgeleiteter Stillstand blieb")
	}
}

func TestPurgeRowErrorDoesNotAbort(t *testing.T) {
	ctx := context.Background()
	f := newInFix(t, fixOpt{target: RefTicket})
	a := f.importedOne(1)
	b := f.importedOne(2)
	items := f.selectAll()
	// Zwischen Auswahl und Löschen bearbeitet jemand Vorgang A von Hand.
	f.note("ticket", a, "status", "status", "in_progress", "", f.person())
	res, err := f.sf.s.PurgeImports(ctx, f.p.ID, items, PurgeOptions{Allowed: allowAll})
	must(t, err)
	if f.count(`SELECT count(*) FROM tickets WHERE id = $1::uuid`, a) != 1 || f.count(`SELECT count(*) FROM tickets WHERE id = $1::uuid`, b) != 0 {
		t.Fatalf("Ergebnis: %v %v", res.Deleted, res.Kept)
	}
}
