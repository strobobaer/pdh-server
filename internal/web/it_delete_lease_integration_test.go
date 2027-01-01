//go:build integration

package web

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/itdelete"
	"pdh/internal/modules/it/netsync"
)

// Im Verbund: Ein laufender Auftrag gehört einem Server. Der andere bricht ihn erst ab, wenn sein Lebenszeichen fehlt; dann hört der erste auf.
func TestITDeletionLease(t *testing.T) {
	f := newITDWeb(t)
	f.rec("ticket", "eins", f.infraA)
	f.rec("ticket", "zwei", f.infraA)
	page := f.preview(nil, f.asset)
	did := page[strings.LastIndex(page, "/")+1:]
	state := func() string { return f.id(`SELECT state FROM it_deletions WHERE id = $1::uuid`, did) }
	second := f.device("-zwei", f.infraA)
	var once sync.Once
	restore := itdelete.SetBeforeWrite(func(itdelete.Record) {
		once.Do(func() {
			b := &Handler{db: f.pool} // der andere Server
			if err := b.itDelStale(context.Background()); err != nil || state() != "laeuft" {
				t.Errorf("lebenden Auftrag abgebrochen: %v, %s", err, state())
			}
			other := f.preview(nil, second)
			if err := b.itDelClaim(context.Background(), other[strings.LastIndex(other, "/")+1:], f.boss.ID, "x"); !errors.Is(err, errITDelBusy) {
				t.Errorf("zweiter Auftrag neben dem ersten: %v", err)
			}
			// Lebenszeichen fehlt: abgebrochen, sobald die laufende Transaktion fertig ist
			f.beside(`UPDATE it_deletions SET state = 'abgebrochen', message = 'vom anderen Server' WHERE id = $1::uuid`, did)
		})
	})
	defer restore()
	f.confirm(page, "start", nil)
	f.wait(page)
	if n := itCount(t, f.pool, `SELECT count(*) FROM tickets WHERE it_asset_id = $1::uuid`, f.asset); n != 1 || f.assets(f.asset) != 1 {
		t.Errorf("nach der Übernahme weitergelöscht: %d Vorgänge", n)
	}
	if state() != "abgebrochen" || f.id(`SELECT message FROM it_deletions WHERE id = $1::uuid`, did) != "vom anderen Server" {
		t.Error("Abschluss des anderen Servers überschrieben")
	}
}

// Bescheid und Lauf gelten nur für die Fassung der Vormerkung, die sie gelesen haben.
func TestITDeletionMarkVersion(t *testing.T) {
	f := newITDWeb(t)
	now := time.Now()
	f.confirm(f.preview(nil, f.asset), "mark", nil)
	old, err := f.h.itDelDueMarks(t.Context(), `m.due_on >= $1::date`, itDelDay(now))
	f.must(err)
	old = slices.DeleteFunc(old, func(m *itDelDueMark) bool { return m.asset != f.asset })
	f.confirm(f.preview(nil, f.asset), "mark", nil)
	f.must(f.h.itDelTell(t.Context(), old, "told1_on", now))
	f.must(f.h.itDelHold(t.Context(), old[0], itDelDay(now), "x", true))
	f.must(f.h.itDelAskAgain(t.Context(), old[0], "x"))
	if s := f.id(`SELECT concat_ws('|', told1_on, needs_confirm, hold) FROM it_deletion_marks WHERE asset_id = $1::uuid`, f.asset); s != "f|" {
		t.Errorf("neue Vormerkung erbt den Merker der alten: %q", s)
	}
}

// Ein dauerhafter Grund verspricht keinen neuen Versuch am nächsten Tag.
func TestITDeletionHoldText(t *testing.T) {
	f := newITDWeb(t)
	f.confirm(f.preview(nil, f.asset), "mark", nil)
	list, err := f.h.itDelDueMarks(t.Context(), `m.due_on >= $1::date`, itDelDay(time.Now()))
	f.must(err)
	m := list[slices.IndexFunc(list, func(m *itDelDueMark) bool { return m.asset == f.asset })]
	told := func(part string) int {
		return itCount(t, f.pool, `SELECT count(*) FROM chat_messages m JOIN chat_members c ON c.conversation_id = m.conversation_id AND c.user_id = $2::uuid WHERE m.user_id = $1::uuid AND m.body LIKE '%' || $3 || '%' AND m.body LIKE '%' || $4 || '%'`, pdhSystemUserID, f.boss.ID, f.name, part)
	}
	f.must(f.h.itDelHold(t.Context(), m, itDelDay(time.Now()), "Am Gerät hängt noch: Materialverbrauch", false))
	if told("nächste Versuch") != 0 || told("wenn das behoben ist") != 1 {
		t.Error("dauerhafter Grund mit falschem Hinweis")
	}
}

// Jeder Bezug auf einen Vorgang ist eingeordnet: Das Löschen fragt die Tabelle ab, oder hier steht, warum nicht.
func TestITDeleteCoversRecordReferences(t *testing.T) {
	f := newITDFx(t)
	free := map[string]string{
		"it_net_alarm_state.ticket_id": "Alarmstand des Geräts, geht mit ihm",
		"attachments.protocol_task_id": "Protokoll-PDF an anderer Stelle: bleibt dort",
		"doc_events.task_id":           "Auslöser für das Protokoll des Auftrags",
		"tickets.linked_task_id":       "Verknüpfung: links()",
		"tickets.linked_fault_id":      "Verknüpfung: links()",
		"faults.linked_task_id":        "Verknüpfung: links()",
		"faults.linked_ticket_id":      "Verknüpfung: links()",
		"tasks.linked_fault_id":        "Verknüpfung: links()",
		"tasks.linked_ticket_id":       "Verknüpfung: links()",
	}
	rows, err := f.pool.Query(t.Context(), `SELECT conrelid::regclass::text, a.attname::text, confrelid::regclass::text FROM pg_constraint c JOIN pg_attribute a ON a.attrelid = c.conrelid AND a.attnum = c.conkey[1]
		WHERE contype = 'f' AND confrelid IN ('tickets'::regclass, 'faults'::regclass, 'tasks'::regclass, 'maintenance_tasks'::regclass)
		UNION SELECT table_name::text, column_name::text, CASE v WHEN 'task' THEN 'tasks' ELSE 'maintenance_tasks' END FROM information_schema.columns, unnest(ARRAY['task', 'maintenance']) v
		WHERE table_schema = 'public' AND column_name = 'planned_id'`)
	f.must(err)
	defer rows.Close()
	kinds := map[string]string{}
	for k, table := range itdTable {
		kinds[table] = k
	}
	n := 0
	for rows.Next() {
		var table, col, to string
		f.must(rows.Scan(&table, &col, &to))
		n++
		if free[table+"."+col] == "" && !regexp.MustCompile(`FROM `+table+` z WHERE [^)]*z\.`+col+` = r\.id`).MatchString(itdelete.Query(kinds[to])) {
			t.Errorf("%s.%s verweist auf %s: im Löschkern einordnen (elsewhere, proof, children) oder hier begründen", table, col, to)
		}
	}
	f.must(rows.Err())
	if n < 40 {
		t.Errorf("nur %d Bezüge gefunden", n)
	}
}

// Bezüge ohne Fremdschlüssel (Art und Kennung): Jede solche Tabelle ist im Löschkern eingeordnet, oder hier steht, warum nicht.
func TestITDeleteCoversLooseReferences(t *testing.T) {
	f := newITDFx(t)
	const (
		view    = "Anzeige oder Hinweis zum Vorgang: geht mit ihm (recmove)"
		history = "Verlauf oder Protokoll: bleibt stehen"
		other   = "meint nie Ticket, Störung, Aufgabe oder Wartungsauftrag"
	)
	free := map[string]string{
		"record_history.ref_id": history, "document_uses.ref_id": history, "it_deletion_items.ref_id": history, "sync_purge_items.ref_id": history,
		"attachment_cleanup_files.ref_id": history, "mcp_delete_requests.record_id": history, "mcp_setup_changes.record_id": history,
		"part_bom_uses.ref_id": "Vermerk, welche Stückliste verwendet wurde; das Material selbst steht in stock_movements", "mailin_messages.ref_id": "Eingangsmail: bleibt im Mailprotokoll",
		"lab_trigger_runs.source_id":         "Vermerk, dass der Anlass schon einen Prüfauftrag ausgelöst hat: bleibt, wird nirgends angezeigt",
		"protocol_records.ref_id":            "Bericht (Woche, Projekt): Der Inhalt steht im Bericht, die Zeile bleibt für die Sicht darauf",
		"microsoft_calendar_links.source_id": "bleibt, bis der Kalenderlauf den Termin entfernt hat",
		"record_seen.ref_id":                 view, "record_assignees.ref_id": view, "due_dirty.ref_id": view, "due_shifts.ref_id": view, "push_alerts.ref_id": view, "global_dashboard_actions.ref_id": view,
		"chat_message_links.ref_id": view, "messenger_outbox.ref_id": view, "terminal_vorgang_people.ref_id": view, "deck_sync_markers.ref_id": view, "terminal_pick_sources.ref_id": view,
		"record_field_sets.record_id": view, "record_categories.record_id": view, "record_change_queue.record_id": view, "planned_stop_answers.record_id": view,
		"deletion_requests.record_id": "Vormerkung der Stammdaten: hält nichts fest", "protocols.subject_id": "über protocols.task_id bzw. protocol_entries",
		"attendance_history.ref_id": other, "device_identities.ref_id": other, "app_id_aliases.target_id": other, "sync_map_entries.target_id": other, "master_data_merges.source_id": other,
		"master_data_merges.target_id": other, "doc_schedules.subject_id": other, "infra_plan_areas.target_id": other, "legal_duties.source_id": other, "legal_proposals.source_id": other,
	}
	rows, err := f.pool.Query(t.Context(), `SELECT c.table_name::text, c.column_name::text FROM information_schema.columns c JOIN information_schema.tables t USING (table_schema, table_name)
		WHERE c.table_schema = 'public' AND t.table_type = 'BASE TABLE' AND c.data_type IN ('uuid', 'text', 'character varying')
		  AND c.column_name IN ('ref_id', 'record_id', 'entity_id', 'object_id', 'target_id', 'source_id', 'subject_id', 'planned_id') ORDER BY 1, 2`)
	f.must(err)
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (s string, err error) {
		var table, col string
		err = r.Scan(&table, &col)
		return table + "." + col, err
	})
	f.must(err)
	all := itdelete.Query("ticket") + itdelete.Query("fault") + itdelete.Query("task") + itdelete.Query("maintenance_task")
	for _, ref := range list {
		table, col, _ := strings.Cut(ref, ".")
		covered := regexp.MustCompile(`FROM ` + table + ` z WHERE [^)]*z\.` + col + ` = r\.id`).MatchString(all)
		if !covered && free[ref] == "" {
			t.Errorf("%s: im Löschkern einordnen (elsewhere, proof, children) oder hier begründen", ref)
		}
		if covered && free[ref] != "" {
			t.Errorf("%s: Ausnahme ist überflüssig", ref)
		}
		delete(free, ref)
	}
	for ref := range free {
		t.Errorf("%s: Ausnahme ohne Tabelle", ref)
	}
	if len(list) < 30 {
		t.Errorf("nur %d Bezüge gefunden", len(list))
	}
}

// Block und Allow ohne Quelle, mit gleicher MAC unter zwei Quellen.
func TestITNetAllowSameMAC(t *testing.T) {
	f := newITDWeb(t)
	const mac = "02:00:00:00:77:02"
	for _, src := range []string{"", "itdtest"} {
		tx, err := f.pool.Begin(t.Context())
		f.must(err)
		f.must(netsync.Block(t.Context(), tx, src, map[bool]string{true: "ext" + f.sfx}[src != ""], mac, f.name, f.boss.ID, "x"))
		f.must(tx.Commit(t.Context()))
	}
	store := &netsync.Store{DB: f.pool, SystemUserID: pdhSystemUserID}
	if _, err := store.Allow(t.Context(), f.id(`SELECT id::text FROM it_net_blocked WHERE name = $1 AND source = ''`, f.name)); err != nil {
		t.Fatal(err)
	}
	if n := itCount(t, f.pool, `SELECT count(*) FROM it_net_blocked WHERE name = $1`, f.name); n != 0 {
		t.Errorf("%d Sperren derselben MAC übrig", n)
	}
}

// Übersicht mit der Höchstzahl an Geräten: bleibt unter einer halben Minute.
func TestITDeletionPreviewLimitDuration(t *testing.T) {
	f := newITDWeb(t)
	f.exec(`INSERT INTO it_assets (name, type, status, infrastructure_id, created_by) SELECT $1 || '-' || g, 'server', 'active', $2::uuid, $3::uuid FROM generate_series(1, $4::int) g`, f.name, f.infraA, f.creator, itDelMaxAssets-1)
	for _, table := range []string{"tickets", "tasks"} {
		f.exec(`INSERT INTO `+table+` (title, infrastructure_id, created_by, it_asset_id) SELECT a.name || ' v', a.infrastructure_id, a.created_by, a.id FROM it_assets a, generate_series(1, 2) WHERE a.name LIKE $1`, f.name+"%")
	}
	ids := strings.Split(f.id(`SELECT string_agg(id::text, ',') FROM it_assets WHERE name LIKE $1`, f.name+"%"), ",")
	start := time.Now()
	page := f.preview(map[string][]string{"ids": ids}, "")
	took := time.Since(start)
	t.Logf("%d Geräte, 2000 Vorgänge: Übersicht %s", len(ids), took)
	start = time.Now()
	f.call(f.boss, "GET", page, nil)
	t.Logf("Seite öffnen: %s", time.Since(start))
	if took > 30*time.Second {
		t.Errorf("Übersicht braucht %s", took)
	}
}
