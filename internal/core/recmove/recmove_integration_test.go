package recmove

import (
	"context"
	"fmt"
	"os"
	"pdh/pkg/testdb"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"pdh/pkg/database"
)

// Der Systembenutzer aus Migration 072 dient als Ersteller der Testdaten.
const systemUser = "00000000-0000-4000-8000-00000000d0d1"

func testPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("PDH_TEST_DSN")
	if dsn == "" {
		t.Skip("PDH_TEST_DSN nicht gesetzt")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if err := database.RunMigrations(ctx, pool, "../../../migrations"); err != nil {
		t.Fatal(err)
	}
	return pool
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func count(t *testing.T, pool *pgxpool.Pool, sql string, args ...any) int {
	t.Helper()
	var n int
	must(t, pool.QueryRow(context.Background(), sql, args...).Scan(&n))
	return n
}

// suffix macht Namen je Testlauf eindeutig.
func suffix() string { return fmt.Sprintf("%d", time.Now().UnixNano()) }

// convert führt Convert in einer eigenen Transaktion aus und bestätigt sie.
func convert(t *testing.T, pool *pgxpool.Pool, req Request) Result {
	t.Helper()
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	must(t, err)
	defer tx.Rollback(ctx) //nolint:errcheck
	res, err := Convert(ctx, tx, req)
	must(t, err)
	must(t, tx.Commit(ctx))
	return res
}

func newInfra(t *testing.T, pool *pgxpool.Pool) string {
	t.Helper()
	var id string
	must(t, pool.QueryRow(context.Background(), `INSERT INTO infrastructure (name, type) VALUES ($1, 'plant') RETURNING id::text`,
		"recmove-"+suffix()).Scan(&id))
	t.Cleanup(func() {
		ctx := context.Background()
		_, _ = pool.Exec(ctx, `DELETE FROM setup_times WHERE infrastructure_id = $1::uuid`, id)
		_, _ = pool.Exec(ctx, `DELETE FROM downtimes WHERE infrastructure_id = $1::uuid`, id)
		_, _ = pool.Exec(ctx, `DELETE FROM tickets WHERE infrastructure_id = $1::uuid`, id)
		_, _ = pool.Exec(ctx, `DELETE FROM faults WHERE infrastructure_id = $1::uuid`, id)
		_, _ = pool.Exec(ctx, `DELETE FROM infrastructure WHERE id = $1::uuid`, id)
	})
	return id
}

func newTicket(t *testing.T, pool *pgxpool.Pool, infra, title, status string) string {
	t.Helper()
	var id string
	must(t, pool.QueryRow(context.Background(), `INSERT INTO tickets (title, description, priority, status, infrastructure_id, assigned_to,
			responsible_to, due_date, created_by, created_at)
		VALUES ($1, $5, 'high', $2::ticket_status, $3::uuid, $4::uuid, $4::uuid, '2026-12-24 10:00+01', $4::uuid, '2026-11-01 08:00+01')
		RETURNING id::text`, title, status, infra, systemUser, "Beschreibung "+title).Scan(&id))
	return id
}

func newFault(t *testing.T, pool *pgxpool.Pool, infra, title, status string) string {
	t.Helper()
	var id string
	must(t, pool.QueryRow(context.Background(), `INSERT INTO faults (title, description, severity, status, infrastructure_id, created_by, created_at, detected_at)
		VALUES ($1, $5, 'medium', $2::fault_status, $3::uuid, $4::uuid, '2026-11-01 08:00+01', '2026-11-01 08:00+01')
		RETURNING id::text`, title, status, infra, systemUser, "Beschreibung "+title).Scan(&id))
	return id
}

// newSyncLink legt Verbindung, Profil und Verknüpfung an.
func newSyncLink(t *testing.T, pool *pgxpool.Pool, refType, refID string) (profileID, linkID string) {
	t.Helper()
	ctx := context.Background()
	var connID string
	must(t, pool.QueryRow(ctx, `INSERT INTO import_export_connections (direction, kind, name)
		VALUES ('import', 'mssql', 'recmove-test') RETURNING id::text`).Scan(&connID))
	must(t, pool.QueryRow(ctx, `INSERT INTO sync_profiles (name, connection_id, target_type, source_schema, source_table, key_columns)
		VALUES ($1, $2::uuid, 'ticket', 'dbo', 'Meldungen', ARRAY['Id']) RETURNING id::text`, "recmove-"+suffix(), connID).Scan(&profileID))
	must(t, pool.QueryRow(ctx, `INSERT INTO sync_links (profile_id, foreign_key, ref_type, ref_id)
		VALUES ($1::uuid, $2, $3, $4::uuid) RETURNING id::text`, profileID, "K-"+suffix(), refType, refID).Scan(&linkID))
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM sync_profiles WHERE id = $1::uuid`, profileID)
		_, _ = pool.Exec(context.Background(), `DELETE FROM import_export_connections WHERE id = $1::uuid`, connID)
	})
	return profileID, linkID
}

// fieldSet legt einen Feldsatz mit einem Feld an und liefert die Feld-ID.
func fieldSet(t *testing.T, pool *pgxpool.Pool, module, set, field string) string {
	t.Helper()
	ctx := context.Background()
	var setID, fieldID string
	must(t, pool.QueryRow(ctx, `INSERT INTO field_sets (module, name) VALUES ($1, $2) RETURNING id::text`, module, set).Scan(&setID))
	must(t, pool.QueryRow(ctx, `INSERT INTO field_defs (field_set_id, name) VALUES ($1::uuid, $2) RETURNING id::text`, setID, field).Scan(&fieldID))
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM field_sets WHERE id = $1::uuid`, setID) })
	return fieldID
}

func setFieldValue(t *testing.T, pool *pgxpool.Pool, module, recordID, fieldID, value string) {
	t.Helper()
	ctx := context.Background()
	_, err := pool.Exec(ctx, `INSERT INTO record_field_sets (module, record_id, field_set_id)
		SELECT $1, $2::uuid, field_set_id FROM field_defs WHERE id = $3::uuid`, module, recordID, fieldID)
	must(t, err)
	_, err = pool.Exec(ctx, `INSERT INTO record_field_values (module, record_id, field_id, value) VALUES ($1, $2::uuid, $3::uuid, $4)`,
		module, recordID, fieldID, value)
	must(t, err)
}

func newCategory(t *testing.T, pool *pgxpool.Pool) string {
	t.Helper()
	var id string
	must(t, pool.QueryRow(context.Background(), `INSERT INTO categories (name) VALUES ($1) RETURNING id::text`, "recmove-"+suffix()).Scan(&id))
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM categories WHERE id = $1::uuid`, id) })
	return id
}

// stockPart legt Teil, Lagerort und Bestand an.
func stockPart(t *testing.T, pool *pgxpool.Pool, qty int) (partID, nodeID string) {
	t.Helper()
	ctx := context.Background()
	s := suffix()
	must(t, pool.QueryRow(ctx, `INSERT INTO spare_parts (part_number, name, created_by, stock_qty) VALUES ($1, $1, $2::uuid, $3) RETURNING id::text`,
		"RM-"+s, systemUser, qty).Scan(&partID))
	must(t, pool.QueryRow(ctx, `INSERT INTO storage_nodes (name, type, created_by) VALUES ($1, 'lagerort', $2::uuid) RETURNING id::text`,
		"RM-"+s, systemUser).Scan(&nodeID))
	_, err := pool.Exec(ctx, `INSERT INTO spare_part_stock (part_id, storage_node_id, qty) VALUES ($1::uuid, $2::uuid, $3)`, partID, nodeID, qty)
	must(t, err)
	t.Cleanup(func() {
		ctx := context.Background()
		_ = testdb.PurgeStock(ctx, pool, testdb.Scope{Parts: []string{partID}})
		_, _ = pool.Exec(ctx, `DELETE FROM ticket_pending_parts WHERE part_id = $1::uuid`, partID)
		_, _ = pool.Exec(ctx, `UPDATE fault_pending_parts SET reserved = false WHERE part_id = $1::uuid`, partID)
		_, _ = pool.Exec(ctx, `DELETE FROM fault_pending_parts WHERE part_id = $1::uuid`, partID)
		_, _ = pool.Exec(ctx, `DELETE FROM spare_part_stock WHERE part_id = $1::uuid`, partID)
		_, _ = pool.Exec(ctx, `DELETE FROM spare_parts WHERE id = $1::uuid`, partID)
		_, _ = pool.Exec(ctx, `DELETE FROM storage_nodes WHERE id = $1::uuid`, nodeID)
	})
	return partID, nodeID
}

// mailRefs: eine Eingangsmail und eine Messenger-Nachricht zu einem Vorgang.
func mailRefs(t *testing.T, pool *pgxpool.Pool, refType, refID string) (mailID, outID string) {
	t.Helper()
	ctx := context.Background()
	var box, link string
	must(t, pool.QueryRow(ctx, `INSERT INTO mailin_mailboxes (address, name) VALUES ('rm-' || $1::text || '@firma.de', 'RM') RETURNING id::text`, suffix()).Scan(&box))
	must(t, pool.QueryRow(ctx, `INSERT INTO mailin_messages (mailbox_id, internet_id, received_at, status, kind, ref_type, ref_id)
		VALUES ($1::uuid, '<rm@x>', now(), 'created', 'ticket', $2, $3::uuid) RETURNING id::text`, box, refType, refID).Scan(&mailID))
	_, err := pool.Exec(ctx, `INSERT INTO messenger_channels (kind) VALUES ('telegram') ON CONFLICT DO NOTHING`)
	must(t, err)
	must(t, pool.QueryRow(ctx, `INSERT INTO messenger_links (user_id, channel, address_hash) VALUES ($1::uuid, 'telegram', $2)
		ON CONFLICT (user_id, channel) DO UPDATE SET last_seen_at = now() RETURNING id::text`, systemUser, suffix()).Scan(&link))
	must(t, pool.QueryRow(ctx, `INSERT INTO messenger_outbox (link_id, event_kind, ref_type, ref_id, state, dedupe_key)
		VALUES ($1::uuid, 'alarm', $2, $3::uuid, 'sent', $4) RETURNING id::text`, link, refType, refID, "rm:"+suffix()).Scan(&outID))
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM mailin_mailboxes WHERE id = $1::uuid`, box)
		_, _ = pool.Exec(context.Background(), `DELETE FROM messenger_links WHERE id = $1::uuid`, link)
	})
	return mailID, outID
}

// Mail-Eingang und Messenger: Der Verweis folgt dem Vorgang, auch zur Rüstzeit. Die Art beim Anlegen bleibt (Bezugscode).
func TestConvertMovesMailAndMessengerRefs(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	infra := newInfra(t, pool)
	check := func(mailID, outID, wantType, wantID string) {
		t.Helper()
		if n := count(t, pool, `SELECT count(*) FROM mailin_messages WHERE id = $1::uuid AND ref_type = $2 AND ref_id = $3::uuid AND kind = 'ticket'`, mailID, wantType, wantID); n != 1 {
			t.Errorf("Mail zeigt nicht auf %s", wantType)
		}
		if n := count(t, pool, `SELECT count(*) FROM messenger_outbox WHERE id = $1::uuid AND ref_type = $2 AND ref_id = $3::uuid`, outID, wantType, wantID); n != 1 {
			t.Errorf("Messenger-Nachricht zeigt nicht auf %s", wantType)
		}
	}
	tid := newTicket(t, pool, infra, "Per Mail", "open")
	mailID, outID := mailRefs(t, pool, "ticket", tid)
	fid := convert(t, pool, Request{FromKind: KindTicket, FromID: tid, ToKind: KindFault, ActorID: systemUser}).NewID
	check(mailID, outID, "fault", fid)
	res := convert(t, pool, Request{FromKind: KindFault, FromID: fid, ToKind: KindSetup, ActorID: systemUser, Need: map[string]string{
		"infrastructure_id": infra, "started_at": "2026-11-03T06:00:00Z", "closed_at": "2026-11-03T06:45:00Z", "setup_reason_id": setupReason(t, pool)}})
	check(mailID, outID, "setup", res.NewID)

	// Migration 760: Verweise auf schon umgewandelte Vorgänge nachziehen, beliebig oft
	for _, table := range []string{"mailin_messages", "messenger_outbox"} {
		_, err := pool.Exec(ctx, `UPDATE `+table+` SET ref_type = 'ticket', ref_id = $2::uuid WHERE id = ANY($1::uuid[])`, []string{mailID, outID}, tid)
		must(t, err)
	}
	sql, err := os.ReadFile("../../../migrations/760_moved_mail_refs.up.sql")
	must(t, err)
	for i := 0; i < 2; i++ {
		_, err = pool.Exec(ctx, string(sql))
		must(t, err)
		check(mailID, outID, "setup", res.NewID)
	}
}

func TestConvertTicketToFaultMovesEverything(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	s := suffix()
	infra := newInfra(t, pool)
	cat := newCategory(t, pool)
	tid := newTicket(t, pool, infra, "Umwandeln "+s, "in_progress")

	// Feldsatz gleichen Namens in beiden Modulen und einer nur bei Tickets
	ftField := fieldSet(t, pool, "ticket", "RM-Prüfung "+s, "Messwert")
	ffField := fieldSet(t, pool, "fault", "RM-Prüfung "+s, "Messwert")
	onlyField := fieldSet(t, pool, "ticket", "RM-Nur "+s, "Zusatz")
	setFieldValue(t, pool, "ticket", tid, ftField, "42")
	setFieldValue(t, pool, "ticket", tid, onlyField, "blau")

	var commentID, actionID string
	must(t, pool.QueryRow(ctx, `INSERT INTO ticket_comments (ticket_id, user_id, text, created_at) VALUES ($1::uuid, $2::uuid, 'Erster Kommentar', '2026-11-02 09:00+01') RETURNING id::text`,
		tid, systemUser).Scan(&commentID))
	must(t, pool.QueryRow(ctx, `INSERT INTO ticket_actions (ticket_id, description, created_by) VALUES ($1::uuid, 'Lager getauscht', $2::uuid) RETURNING id::text`,
		tid, systemUser).Scan(&actionID))
	_, err := pool.Exec(ctx, `INSERT INTO attachments (ref_type, ref_id, filename, filepath, created_by) VALUES ('ticket', $1::uuid, 'a.jpg', 'x/a.jpg', $2::uuid)`, tid, systemUser)
	must(t, err)
	_, err = pool.Exec(ctx, `INSERT INTO record_categories (module, record_id, category_id) VALUES ('ticket', $1::uuid, $2::uuid)`, tid, cat)
	must(t, err)
	_, err = pool.Exec(ctx, `INSERT INTO record_history (ref_type, ref_id, action, message, created_by) VALUES ('ticket', $1::uuid, 'created', 'angelegt', $2::uuid)`, tid, systemUser)
	must(t, err)
	// Zeitbuchung und Sitzung des Systembenutzers wieder entfernen – sonst überschneidet sich der nächste Lauf
	// innerhalb einer Stunde mit ihr (Auslöser pdh_time_hard_rules, Migration 257)
	t.Cleanup(func() {
		bg := context.Background()
		for _, table := range []string{"time_entries", "work_sessions"} {
			_, _ = pool.Exec(bg, `DELETE FROM `+table+` WHERE ref_id = $1::uuid OR ref_id IN (SELECT new_id FROM record_moved WHERE old_id = $1::uuid)`, tid)
		}
	})
	_, err = pool.Exec(ctx, `INSERT INTO time_entries (user_id, ref_type, ref_id, started_at, ended_at, duration_min) VALUES ($2::uuid, 'ticket', $1::uuid, now() - interval '1 hour', now(), 60)`, tid, systemUser)
	must(t, err)
	_, err = pool.Exec(ctx, `INSERT INTO work_sessions (user_id, ref_type, ref_id, started_at, ended_at) VALUES ($2::uuid, 'ticket', $1::uuid, now() - interval '1 hour', now())`, tid, systemUser)
	must(t, err)

	// Buchung in einem Zeitprotokoll: die Sicht darauf hängt am Bezug, er muss mitziehen
	var protoID string
	must(t, pool.QueryRow(ctx, `INSERT INTO protocols (kind, number, template, data) VALUES ('time', $1, '{}', '{}') RETURNING id::text`,
		"ZP-RM-"+s).Scan(&protoID))
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM protocols WHERE id = $1::uuid`, protoID)
	})
	_, err = pool.Exec(ctx, `INSERT INTO protocol_entries (protocol_id, entry_id, user_id, ref_type, ref_id) VALUES ($1::uuid, pdh_uuid_v7(), $2::uuid, 'ticket', $3::uuid)`,
		protoID, systemUser, tid)
	must(t, err)

	// reserviertes Teil: Bestand 10, 2 reserviert → 8
	part, node := stockPart(t, pool, 10)
	var resID string
	must(t, pool.QueryRow(ctx, `INSERT INTO ticket_pending_parts (ticket_id, part_id, storage_node_id, qty, created_by, reserved)
		VALUES ($1::uuid, $2::uuid, $3::uuid, 2, $4::uuid, true) RETURNING id::text`, tid, part, node, systemUser).Scan(&resID))
	_, err = pool.Exec(ctx, `INSERT INTO stock_movements (part_id, type, qty, qty_before, qty_after, storage_node_id, created_by, ticket_id, reservation_id)
		VALUES ($1::uuid, 'reserve', 2, 10, 8, $2::uuid, $3::uuid, $4::uuid, $5::uuid)`, part, node, systemUser, tid, resID)
	must(t, err)
	_, err = pool.Exec(ctx, `UPDATE spare_part_stock SET qty = 8 WHERE part_id = $1::uuid`, part)
	must(t, err)

	profileID, linkID := newSyncLink(t, pool, "ticket", tid)
	_, err = pool.Exec(ctx, `INSERT INTO sync_comment_imports (profile_id, link_id, comment_key, comment_id) VALUES ($1::uuid, $2::uuid, 'c1', $3::uuid)`,
		profileID, linkID, commentID)
	must(t, err)
	var convID, msgID string
	must(t, pool.QueryRow(ctx, `INSERT INTO chat_conversations (kind, name) VALUES ('group', 'recmove') RETURNING id::text`).Scan(&convID))
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM chat_conversations WHERE id = $1::uuid`, convID)
	})
	must(t, pool.QueryRow(ctx, `INSERT INTO chat_messages (conversation_id, body) VALUES ($1::uuid, 'siehe Ticket') RETURNING id::text`, convID).Scan(&msgID))
	_, err = pool.Exec(ctx, `INSERT INTO chat_message_links (message_id, ref_type, ref_id, title) VALUES ($1::uuid, 'ticket', $2::uuid, 'T')`, msgID, tid)
	must(t, err)

	res := convert(t, pool, Request{FromKind: "ticket", FromID: tid, ToKind: "fault", ActorID: systemUser})
	if res.Blocked != "" || res.NewID == "" || res.NewID == tid {
		t.Fatalf("Ergebnis: %+v", res)
	}
	fid := res.NewID

	var title, desc, status, severity, infraID, assigned, responsible, createdBy string
	var due, created time.Time
	must(t, pool.QueryRow(ctx, `SELECT title, description, status::text, severity::text, infrastructure_id::text, assigned_to::text, responsible_to::text,
			created_by::text, due_date, created_at FROM faults WHERE id = $1::uuid`, fid).
		Scan(&title, &desc, &status, &severity, &infraID, &assigned, &responsible, &createdBy, &due, &created))
	if title != "Umwandeln "+s || desc != "Beschreibung Umwandeln "+s || infraID != infra || assigned != systemUser || responsible != systemUser || createdBy != systemUser {
		t.Errorf("Störung: %q %q %s %s %s %s", title, desc, infraID, assigned, responsible, createdBy)
	}
	if status != "in_progress" || severity != "high" {
		t.Errorf("Status/Stufe: %s/%s", status, severity)
	}
	if !due.Equal(time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)) || !created.Equal(time.Date(2026, 11, 1, 7, 0, 0, 0, time.UTC)) {
		t.Errorf("Termin/Anlage: %v %v", due, created)
	}

	// Kommentar mit gleicher Zeit, Maßnahme, Reservierung ohne Rückbuchung
	var fcID string
	var fcAt time.Time
	must(t, pool.QueryRow(ctx, `SELECT id::text, created_at FROM fault_comments WHERE fault_id = $1::uuid AND text = 'Erster Kommentar'`, fid).Scan(&fcID, &fcAt))
	if !fcAt.Equal(time.Date(2026, 11, 2, 8, 0, 0, 0, time.UTC)) {
		t.Errorf("Kommentarzeit: %v", fcAt)
	}
	if n := count(t, pool, `SELECT count(*) FROM fault_actions WHERE fault_id = $1::uuid AND description = 'Lager getauscht'`, fid); n != 1 {
		t.Errorf("Maßnahmen: %d", n)
	}
	var newRes string
	must(t, pool.QueryRow(ctx, `SELECT id::text FROM fault_pending_parts WHERE fault_id = $1::uuid AND reserved AND qty = 2`, fid).Scan(&newRes))
	if n := count(t, pool, `SELECT qty::int FROM spare_part_stock WHERE part_id = $1::uuid`, part); n != 8 {
		t.Errorf("Bestand: %d, erwartet 8", n)
	}
	if n := count(t, pool, `SELECT count(*) FROM stock_movements WHERE part_id = $1::uuid`, part); n != 1 {
		t.Errorf("Bewegungen: %d, erwartet nur die Reservierung", n)
	}
	if n := count(t, pool, `SELECT count(*) FROM stock_movements WHERE part_id = $1::uuid AND fault_id = $2::uuid AND ticket_id IS NULL AND reservation_id = $3::uuid`, part, fid, newRes); n != 1 {
		t.Errorf("Reservierungsbewegung nicht umgehängt")
	}

	// polymorphe Zeilen
	for _, c := range []struct{ name, sql string }{
		{"Anhang", `SELECT count(*) FROM attachments WHERE ref_type = 'fault' AND ref_id = $1::uuid`},
		{"Kategorie", `SELECT count(*) FROM record_categories WHERE module = 'fault' AND record_id = $1::uuid`},
		{"Feldwert", `SELECT count(*) FROM record_field_values WHERE module = 'fault' AND record_id = $1::uuid AND value = '42'`},
		{"Verlauf", `SELECT count(*) FROM record_history WHERE ref_type = 'fault' AND ref_id = $1::uuid AND action = 'created'`},
		{"Zeitbuchung", `SELECT count(*) FROM time_entries WHERE ref_type = 'fault' AND ref_id = $1::uuid`},
		{"Arbeitssitzung", `SELECT count(*) FROM work_sessions WHERE ref_type = 'fault' AND ref_id = $1::uuid`},
		{"Verknüpfung", `SELECT count(*) FROM sync_links WHERE ref_type = 'fault' AND ref_id = $1::uuid`},
		{"Chat", `SELECT count(*) FROM chat_message_links WHERE ref_type = 'fault' AND ref_id = $1::uuid`},
		{"Zeitprotokoll", `SELECT count(*) FROM protocol_entries WHERE ref_type = 'fault' AND ref_id = $1::uuid`},
	} {
		if n := count(t, pool, c.sql, fid); n != 1 {
			t.Errorf("%s: %d Zeilen am neuen Datensatz", c.name, n)
		}
	}
	if n := count(t, pool, `SELECT count(*) FROM record_field_values WHERE module = 'fault' AND record_id = $1::uuid AND field_id = $2::uuid`, fid, ffField); n != 1 {
		t.Errorf("Feldwert nicht im Feld des Störungs-Feldsatzes")
	}
	if n := count(t, pool, `SELECT count(*) FROM fault_comments WHERE fault_id = $1::uuid AND text LIKE 'Feldwerte aus Ticket%' AND text LIKE '%Zusatz: blau%'`, fid); n != 1 {
		t.Errorf("Kommentar „Feldwerte aus Ticket …“ fehlt")
	}
	var moved string
	must(t, pool.QueryRow(ctx, `SELECT message FROM record_history WHERE ref_type = 'fault' AND ref_id = $1::uuid AND action = 'moved'`, fid).Scan(&moved))
	if moved != "Aus Ticket „Umwandeln "+s+"“ umgestellt" {
		t.Errorf("Verlaufseintrag: %q", moved)
	}
	var importedComment string
	must(t, pool.QueryRow(ctx, `SELECT comment_id::text FROM sync_comment_imports WHERE link_id = $1::uuid`, linkID).Scan(&importedComment))
	if importedComment != fcID {
		t.Errorf("sync_comment_imports.comment_id = %s, erwartet %s", importedComment, fcID)
	}
	if n := count(t, pool, `SELECT count(*) FROM record_moved WHERE old_type = 'ticket' AND old_id = $1::uuid AND new_type = 'fault' AND new_id = $2::uuid AND moved_by = $3::uuid`, tid, fid, systemUser); n != 1 {
		t.Errorf("record_moved fehlt")
	}
	if n := count(t, pool, `SELECT count(*) FROM tickets WHERE id = $1::uuid`, tid); n != 0 {
		t.Errorf("altes Ticket noch da")
	}
	if n := count(t, pool, `SELECT count(*) FROM record_change_queue WHERE record_id IN ($1::uuid, $2::uuid)`, tid, fid); n != 0 {
		t.Errorf("record_change_queue: %d Zeilen", n)
	}
	left, err := Leftovers(ctx, pool, tid)
	must(t, err)
	if len(left) != 0 {
		t.Errorf("Zeilen mit alter ID: %v", left)
	}
}

func TestConvertFaultToTicketStatusMap(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	infra := newInfra(t, pool)
	for from, want := range map[string]string{"detected": "open", "analyzing": "in_progress", "pending": "pending", "resolved": "resolved"} {
		fid := newFault(t, pool, infra, "Status "+from, from)
		_, err := pool.Exec(ctx, `INSERT INTO fault_analyses (fault_id, summary, possible_causes, steps) VALUES ($1::uuid, 'Lager trocken', '["Fett fehlt"]', '["Nachschmieren"]')`, fid)
		must(t, err)
		res := convert(t, pool, Request{FromKind: "fault", FromID: fid, ToKind: "ticket", ActorID: systemUser})
		if res.Blocked != "" {
			t.Fatalf("%s: gesperrt: %s", from, res.Blocked)
		}
		var status string
		must(t, pool.QueryRow(ctx, `SELECT status::text FROM tickets WHERE id = $1::uuid`, res.NewID).Scan(&status))
		if status != want {
			t.Errorf("%s → %s, erwartet %s", from, status, want)
		}
		if n := count(t, pool, `SELECT count(*) FROM ticket_comments WHERE ticket_id = $1::uuid AND text LIKE 'Analyse aus der Störmeldung%' AND text LIKE '%Lager trocken%' AND text LIKE '%Fett fehlt%'`, res.NewID); n != 1 {
			t.Errorf("%s: Analyse nicht als Kommentar", from)
		}
		if n := count(t, pool, `SELECT count(*) FROM record_change_queue WHERE record_id = $1::uuid`, res.NewID); n != 0 {
			t.Errorf("%s: record_change_queue: %d", from, n)
		}
		if n := count(t, pool, `SELECT count(*) FROM faults WHERE id = $1::uuid`, fid); n != 0 {
			t.Errorf("%s: alte Störung noch da", from)
		}
	}
}

func setupReason(t *testing.T, pool *pgxpool.Pool) string {
	t.Helper()
	var id string
	must(t, pool.QueryRow(context.Background(), `SELECT id::text FROM setup_reasons WHERE grp = 'setup' AND active ORDER BY sort LIMIT 1`).Scan(&id))
	return id
}

func TestConvertTicketToSetup(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	infra := newInfra(t, pool)
	cat := newCategory(t, pool)
	tid := newTicket(t, pool, infra, "Werkzeugwechsel", "resolved")
	_, err := pool.Exec(ctx, `INSERT INTO ticket_comments (ticket_id, user_id, text) VALUES ($1::uuid, $2::uuid, 'Kommentar am Ticket')`, tid, systemUser)
	must(t, err)
	_, err = pool.Exec(ctx, `INSERT INTO ticket_actions (ticket_id, description, created_by) VALUES ($1::uuid, 'Werkzeug geholt', $2::uuid)`, tid, systemUser)
	must(t, err)
	_, err = pool.Exec(ctx, `INSERT INTO record_categories (module, record_id, category_id) VALUES ('ticket', $1::uuid, $2::uuid)`, tid, cat)
	must(t, err)
	profileID, linkID := newSyncLink(t, pool, "ticket", tid)
	reason := setupReason(t, pool)
	// Zeile eines Zeitprotokolls, deren Buchung es nicht mehr gibt: an Rüstzeiten bucht niemand Zeit,
	// die Bau-Sperre muss deshalb an der Anlage des alten Vorgangs hängen bleiben
	var protoID string
	must(t, pool.QueryRow(ctx, `INSERT INTO protocols (kind, number, template, data) VALUES ('time', 'ZP-RM-' || $1, '{}', '{}') RETURNING id::text`,
		suffix()).Scan(&protoID))
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM protocols WHERE id = $1::uuid`, protoID)
	})
	_, err = pool.Exec(ctx, `INSERT INTO protocol_entries (protocol_id, entry_id, user_id, ref_type, ref_id) VALUES ($1::uuid, pdh_uuid_v7(), $2::uuid, 'ticket', $3::uuid)`,
		protoID, systemUser, tid)
	must(t, err)
	// Übernommene Maßnahme und Ursache aus dem Abgleich (Migration 246).
	_, err = pool.Exec(ctx, `INSERT INTO sync_comment_imports (profile_id, link_id, comment_key, target) VALUES
		($1::uuid, $2::uuid, 'm1', 'action'), ($1::uuid, $2::uuid, 'u1', 'cause')`, profileID, linkID)
	must(t, err)

	res := convert(t, pool, Request{FromKind: "ticket", FromID: tid, ToKind: "setup", ActorID: systemUser, Need: map[string]string{
		"infrastructure_id": infra, "started_at": "2026-11-03T06:00:00Z", "closed_at": "2026-11-03T06:45:00Z", "setup_reason_id": reason}})
	if res.Blocked != "" || res.NewID == "" {
		t.Fatalf("Ergebnis: %+v", res)
	}
	var origin, kind, gotReason, note, status string
	var start time.Time
	must(t, pool.QueryRow(ctx, `SELECT origin, kind, reason_id::text, note, status, started_at FROM setup_times WHERE id = $1::uuid`, res.NewID).
		Scan(&origin, &kind, &gotReason, &note, &status, &start))
	if origin != "sync" || kind != "setup" || gotReason != reason || status != "done" || !start.Equal(time.Date(2026, 11, 3, 6, 0, 0, 0, time.UTC)) {
		t.Errorf("Rüstzeit: %s %s %s %s %v", origin, kind, gotReason, status, start)
	}
	if !strings.HasPrefix(note, "Werkzeugwechsel") {
		t.Errorf("Vermerk: %q", note)
	}
	if n := count(t, pool, `SELECT count(*) FROM protocol_entries WHERE protocol_id = $1::uuid AND ref_type = 'plant' AND ref_id = $2::uuid`, protoID, infra); n != 1 {
		t.Errorf("Zeitprotokoll: Zeile hängt nicht an der Anlage des alten Vorgangs")
	}
	for _, c := range []struct{ name, sql string }{
		{"Kommentar", `SELECT count(*) FROM record_history WHERE ref_type = 'setup' AND ref_id = $1::uuid AND message LIKE '%Kommentar am Ticket%'`},
		{"Maßnahme", `SELECT count(*) FROM record_history WHERE ref_type = 'setup' AND ref_id = $1::uuid AND message LIKE '%Werkzeug geholt%'`},
		{"Kategorie", `SELECT count(*) FROM record_categories WHERE module = 'setup' AND record_id = $1::uuid`},
		{"Umgestellt", `SELECT count(*) FROM record_history WHERE ref_type = 'setup' AND ref_id = $1::uuid AND action = 'moved'`},
		{"Verknüpfung", `SELECT count(*) FROM sync_links WHERE ref_type = 'setup' AND ref_id = $1::uuid`},
	} {
		if n := count(t, pool, c.sql, res.NewID); n != 1 {
			t.Errorf("%s: %d", c.name, n)
		}
	}
	if n := count(t, pool, `SELECT count(*) FROM sync_links WHERE id = $1::uuid AND ref_type = 'setup'`, linkID); n != 1 {
		t.Errorf("Verknüpfung nicht umgestellt")
	}
	if n := count(t, pool, `SELECT count(*) FROM sync_comment_imports WHERE link_id = $1::uuid AND target <> 'comment'`, linkID); n != 0 {
		t.Errorf("%d übernommene Kommentare nicht als Kommentar vermerkt (Rüstzeit hat keine Maßnahmen)", n)
	}
	if n := count(t, pool, `SELECT count(*) FROM tickets WHERE id = $1::uuid`, tid); n != 0 {
		t.Errorf("altes Ticket noch da")
	}
	left, err := Leftovers(ctx, pool, tid)
	must(t, err)
	if len(left) != 0 {
		t.Errorf("Zeilen mit alter ID: %v", left)
	}

	// fehlender Grund: gesperrt, nichts geändert
	tid2 := newTicket(t, pool, infra, "Ohne Grund", "open")
	res = convert(t, pool, Request{FromKind: "ticket", FromID: tid2, ToKind: "setup", ActorID: systemUser, Need: map[string]string{"infrastructure_id": infra}})
	if res.Blocked == "" || res.NewID != "" {
		t.Errorf("ohne Rüstgrund nicht gesperrt: %+v", res)
	}
	if n := count(t, pool, `SELECT count(*) FROM tickets WHERE id = $1::uuid`, tid2); n != 1 {
		t.Errorf("Ticket ohne Grund entfernt")
	}
}

func TestConvertBlockedWithBookedParts(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	infra := newInfra(t, pool)
	tid := newTicket(t, pool, infra, "Mit Material", "in_progress")
	part, node := stockPart(t, pool, 5)
	_, err := pool.Exec(ctx, `INSERT INTO stock_movements (part_id, type, qty, qty_before, qty_after, storage_node_id, created_by, ticket_id)
		VALUES ($1::uuid, 'out', 1, 5, 4, $2::uuid, $3::uuid, $4::uuid)`, part, node, systemUser, tid)
	must(t, err)
	res := convert(t, pool, Request{FromKind: "ticket", FromID: tid, ToKind: "setup", ActorID: systemUser, Need: map[string]string{
		"infrastructure_id": infra, "started_at": "2026-11-03T06:00:00Z", "setup_reason_id": setupReason(t, pool)}})
	if res.Blocked == "" || res.NewID != "" {
		t.Fatalf("nicht gesperrt: %+v", res)
	}
	if !strings.Contains(res.Blocked, "Material") {
		t.Errorf("Grund: %q", res.Blocked)
	}
	if n := count(t, pool, `SELECT count(*) FROM tickets WHERE id = $1::uuid`, tid); n != 1 {
		t.Errorf("Ticket entfernt")
	}
	if n := count(t, pool, `SELECT count(*) FROM setup_times WHERE infrastructure_id = $1::uuid`, infra); n != 0 {
		t.Errorf("Rüstzeit angelegt")
	}
	if n := count(t, pool, `SELECT count(*) FROM stock_movements WHERE ticket_id = $1::uuid`, tid); n != 1 {
		t.Errorf("Bewegung verändert")
	}
	if n := count(t, pool, `SELECT count(*) FROM record_moved WHERE old_id = $1::uuid`, tid); n != 0 {
		t.Errorf("record_moved geschrieben")
	}
}

func TestConvertSetupToClean(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	infra := newInfra(t, pool)
	var sid string
	must(t, pool.QueryRow(ctx, `INSERT INTO setup_times (infrastructure_id, started_at, ended_at, reason_id, origin, status, max_minutes, grace_minutes, note, created_by)
		VALUES ($1::uuid, '2026-11-03 06:00+00', '2026-11-03 07:00+00', $2::uuid, 'sync', 'done', 120, 15, 'Aufräumen', $3::uuid) RETURNING id::text`,
		infra, setupReason(t, pool), systemUser).Scan(&sid))
	_, linkID := newSyncLink(t, pool, "setup", sid)
	res := convert(t, pool, Request{FromKind: "setup", FromID: sid, ToKind: "clean", ActorID: systemUser})
	if res.Blocked != "" || res.NewID != sid {
		t.Fatalf("Ergebnis: %+v", res)
	}
	var kind, reasonKey string
	must(t, pool.QueryRow(ctx, `SELECT s.kind, r.key FROM setup_times s JOIN setup_reasons r ON r.id = s.reason_id WHERE s.id = $1::uuid`, sid).Scan(&kind, &reasonKey))
	if kind != "clean" || reasonKey != "clean_default" {
		t.Errorf("Art/Grund: %s/%s", kind, reasonKey)
	}
	if n := count(t, pool, `SELECT count(*) FROM sync_links WHERE id = $1::uuid AND ref_type = 'clean' AND ref_id = $2::uuid`, linkID, sid); n != 1 {
		t.Errorf("Verknüpfung nicht auf clean")
	}
	if n := count(t, pool, `SELECT count(*) FROM record_moved WHERE old_id = $1::uuid`, sid); n != 0 {
		t.Errorf("record_moved bei gleicher ID")
	}
}

func TestResolveFollowsChain(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	infra := newInfra(t, pool)
	a := newTicket(t, pool, infra, "Kette", "open")
	b := convert(t, pool, Request{FromKind: "ticket", FromID: a, ToKind: "fault", ActorID: systemUser}).NewID
	c := convert(t, pool, Request{FromKind: "fault", FromID: b, ToKind: "ticket", ActorID: systemUser}).NewID
	if b == "" || c == "" {
		t.Fatal("Umwandeln fehlgeschlagen")
	}
	kind, id, ok, err := Resolve(ctx, pool, "ticket", a)
	must(t, err)
	if !ok || kind != "ticket" || id != c {
		t.Errorf("Resolve(ticket, A) = %s %s %v, erwartet ticket %s", kind, id, ok, c)
	}
	kind, id, ok, err = Resolve(ctx, pool, "fault", b)
	must(t, err)
	if !ok || kind != "ticket" || id != c {
		t.Errorf("Resolve(fault, B) = %s %s %v", kind, id, ok)
	}
	if _, _, ok, err := Resolve(ctx, pool, "ticket", c); err != nil || ok {
		t.Errorf("Resolve(C) = %v %v, erwartet nicht umgezogen", ok, err)
	}
	if _, _, ok, err := Resolve(ctx, pool, "ticket", "kein-uuid"); err != nil || ok {
		t.Errorf("ungültige ID: %v %v", ok, err)
	}
}

// Jede Spalte fault_id/ticket_id (auch linked_*) und jede Tabelle mit Typ- und
// ID-Spalte steht in tables.go – behandelt oder ausdrücklich ausgenommen.
func TestReferenceListComplete(t *testing.T) {
	pool := testPool(t)
	rows, err := pool.Query(context.Background(), `SELECT c.table_name, c.column_name FROM information_schema.columns c
		JOIN information_schema.tables t ON t.table_schema = c.table_schema AND t.table_name = c.table_name AND t.table_type = 'BASE TABLE'
		WHERE c.table_schema = 'public' AND c.column_name = ANY($1)
		ORDER BY 1, 2`, GuardColumns)
	must(t, err)
	defer rows.Close()
	seen := 0
	for rows.Next() {
		var table, col string
		must(t, rows.Scan(&table, &col))
		seen++
		if !Covered(table, col) {
			t.Errorf("%s.%s fehlt in tables.go (behandeln oder in Excluded mit Grund eintragen)", table, col)
		}
	}
	must(t, rows.Err())
	if seen < 30 {
		t.Errorf("nur %d Spalten gefunden – Abfrage prüfen", seen)
	}
}

// Stillstand → Störmeldung → Ticket: Grund und „Anlage steht“ an der
// Störmeldung, ein Stillstand der Störmeldung bleibt beim Wechsel zum Ticket
// an der Anlage (Verknüpfung gelöst, Verlauf).
func TestConvertDowntimeAndBack(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	infra := newInfra(t, pool)
	cat := newCategory(t, pool)
	var reason, did string
	must(t, pool.QueryRow(ctx, `SELECT id::text FROM downtime_reasons ORDER BY sort LIMIT 1`).Scan(&reason))
	must(t, pool.QueryRow(ctx, `INSERT INTO downtimes (infrastructure_id, reason_id, reason_name, started_at, ended_at, origin, note, created_by)
		VALUES ($1::uuid, $2::uuid, 'Grund', '2026-11-04 06:00+00', '2026-11-04 07:00+00', 'sync', 'Band steht', $3::uuid) RETURNING id::text`,
		infra, reason, systemUser).Scan(&did))
	_, err := pool.Exec(ctx, `INSERT INTO record_categories (module, record_id, category_id) VALUES ('downtime', $1::uuid, $2::uuid)`, did, cat)
	must(t, err)
	_, linkID := newSyncLink(t, pool, "downtime", did)

	res := convert(t, pool, Request{FromKind: "downtime", FromID: did, ToKind: "fault", ActorID: systemUser})
	if res.Blocked != "" {
		t.Fatalf("gesperrt: %s", res.Blocked)
	}
	fid := res.NewID
	var title, status, gotReason string
	var stopped bool
	must(t, pool.QueryRow(ctx, `SELECT title, status::text, COALESCE(downtime_reason_id::text, ''), plant_stopped FROM faults WHERE id = $1::uuid`, fid).
		Scan(&title, &status, &gotReason, &stopped))
	if title != "Band steht" || status != "resolved" || gotReason != reason || !stopped {
		t.Errorf("Störmeldung: %q %s %s %v", title, status, gotReason, stopped)
	}
	if n := count(t, pool, `SELECT count(*) FROM record_categories WHERE module = 'fault' AND record_id = $1::uuid`, fid); n != 1 {
		t.Errorf("Kategorie nicht mitgezogen")
	}
	if n := count(t, pool, `SELECT count(*) FROM sync_links WHERE id = $1::uuid AND ref_type = 'fault' AND ref_id = $2::uuid`, linkID, fid); n != 1 {
		t.Errorf("Verknüpfung nicht umgestellt")
	}
	left, err := Leftovers(ctx, pool, did)
	must(t, err)
	if len(left) != 0 {
		t.Errorf("Zeilen mit alter ID: %v", left)
	}

	// Stillstand an der Störmeldung, dann Störmeldung → Ticket
	var d2 string
	must(t, pool.QueryRow(ctx, `INSERT INTO downtimes (infrastructure_id, started_at, ended_at, origin, created_by, fault_id)
		VALUES ($1::uuid, '2026-11-05 06:00+00', '2026-11-05 07:00+00', 'sync', $2::uuid, $3::uuid) RETURNING id::text`, infra, systemUser, fid).Scan(&d2))
	res = convert(t, pool, Request{FromKind: "fault", FromID: fid, ToKind: "ticket", ActorID: systemUser})
	if res.Blocked != "" {
		t.Fatalf("gesperrt: %s", res.Blocked)
	}
	if n := count(t, pool, `SELECT count(*) FROM downtimes WHERE id = $1::uuid AND fault_id IS NULL`, d2); n != 1 {
		t.Errorf("Stillstand nicht gelöst oder entfernt")
	}
	if n := count(t, pool, `SELECT count(*) FROM record_history WHERE ref_type = 'downtime' AND ref_id = $1::uuid AND message LIKE '%bleibt an der Anlage%'`, d2); n != 1 {
		t.Errorf("Vermerk am Stillstand fehlt")
	}
	kind, id, ok, err := Resolve(ctx, pool, "downtime", did)
	must(t, err)
	if !ok || kind != "ticket" || id != res.NewID {
		t.Errorf("Resolve(Stillstand) = %s %s %v", kind, id, ok)
	}

	// Rüstzeit → Stillstand
	var sid string
	must(t, pool.QueryRow(ctx, `INSERT INTO setup_times (infrastructure_id, started_at, ended_at, reason_id, origin, status, max_minutes, grace_minutes, note, created_by)
		VALUES ($1::uuid, '2026-11-06 06:00+00', '2026-11-06 07:00+00', $2::uuid, 'sync', 'done', 120, 15, 'War kein Rüsten', $3::uuid) RETURNING id::text`,
		infra, setupReason(t, pool), systemUser).Scan(&sid))
	res = convert(t, pool, Request{FromKind: "setup", FromID: sid, ToKind: "downtime", ActorID: systemUser})
	if res.Blocked != "" {
		t.Fatalf("Rüstzeit → Stillstand gesperrt: %s", res.Blocked)
	}
	var note string
	must(t, pool.QueryRow(ctx, `SELECT note FROM downtimes WHERE id = $1::uuid AND origin = 'sync'`, res.NewID).Scan(&note))
	if note != "War kein Rüsten" {
		t.Errorf("Vermerk: %q", note)
	}
	if n := count(t, pool, `SELECT count(*) FROM setup_times WHERE id = $1::uuid`, sid); n != 0 {
		t.Errorf("Rüstzeit noch da")
	}
}

// ── Schlusskorrektur B ───────────────────────────────────────────────────

// histHas: Anzahl der Verlaufseinträge des Datensatzes, deren Text like enthält.
func histHas(t *testing.T, pool *pgxpool.Pool, ref, id, like string) int {
	t.Helper()
	return count(t, pool, `SELECT count(*) FROM record_history WHERE ref_type = $1 AND ref_id = $2::uuid AND message LIKE '%' || $3 || '%'`, ref, id, like)
}

// commentHas: Anzahl der Kommentare des Tickets bzw. der Störmeldung mit like.
func commentHas(t *testing.T, pool *pgxpool.Pool, kind, id, like string) int {
	t.Helper()
	return count(t, pool, `SELECT count(*) FROM `+kind+`_comments WHERE `+kind+`_id = $1::uuid AND text LIKE '%' || $2 || '%'`, id, like)
}

// B1: eine beendete Rüstzeit (auch im Status „Störung“) wird ein erledigter
// Vorgang mit dem Ende als Lösungszeit. Archiviert wird er nicht sofort, sondern
// im Tageslauf nach der Frist (0.82.102).
func TestConvertFinalNotArchived(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	infra := newInfra(t, pool)
	end := time.Date(2026, 11, 3, 7, 0, 0, 0, time.UTC)
	for _, status := range []string{"done", "fault"} {
		var sid string
		must(t, pool.QueryRow(ctx, `INSERT INTO setup_times (infrastructure_id, started_at, ended_at, reason_id, origin, status, max_minutes, grace_minutes, note, created_by)
			VALUES ($1::uuid, '2026-11-03 06:00+00', $4, $2::uuid, 'sync', $5, 120, 15, 'Rüsten '||$5, $3::uuid) RETURNING id::text`,
			infra, setupReason(t, pool), systemUser, end, status).Scan(&sid))
		res := convert(t, pool, Request{FromKind: "setup", FromID: sid, ToKind: "ticket", ActorID: systemUser})
		if res.Blocked != "" {
			t.Fatalf("%s: gesperrt: %s", status, res.Blocked)
		}
		var st string
		var resolved, archived *time.Time
		must(t, pool.QueryRow(ctx, `SELECT status::text, resolved_at, archived_at FROM tickets WHERE id = $1::uuid`, res.NewID).Scan(&st, &resolved, &archived))
		if st != "resolved" || resolved == nil || !resolved.Equal(end) || archived != nil {
			t.Errorf("%s: Ticket %s, erledigt %v, archiviert %v (erwartet resolved, %v, nicht archiviert)", status, st, resolved, archived, end)
		}
	}
}

// B2/B3: Angaben ohne Gegenstück stehen als Vermerk am neuen Vorgang;
// Zuständig und Verantwortlich ziehen mit, wo es die Spalten gibt.
func TestConvertKeepsUnmatchedFields(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	infra := newInfra(t, pool)
	s := suffix()
	s = s[len(s)-10:]
	var group, cc string
	must(t, pool.QueryRow(ctx, `INSERT INTO user_groups (name) VALUES ($1) RETURNING id::text`, "RM-Gruppe-"+s).Scan(&group))
	must(t, pool.QueryRow(ctx, `INSERT INTO cost_centers (number, name, created_by) VALUES ($1, 'Instandhaltung', $2::uuid) RETURNING id::text`, "RM"+s, systemUser).Scan(&cc))
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM user_groups WHERE id = $1::uuid`, group)
		_, _ = pool.Exec(context.Background(), `DELETE FROM cost_centers WHERE id = $1::uuid`, cc)
	})
	// Ticket → Rüstzeit
	tid := newTicket(t, pool, infra, "Mit Angaben", "open")
	_, err := pool.Exec(ctx, `UPDATE tickets SET assigned_group_id = $2::uuid, cost_center_id = $3::uuid, tags = '["Presse","Werkzeug"]' WHERE id = $1::uuid`, tid, group, cc)
	must(t, err)
	res := convert(t, pool, Request{FromKind: "ticket", FromID: tid, ToKind: "setup", ActorID: systemUser, Need: map[string]string{
		"infrastructure_id": infra, "started_at": "2026-11-03T06:00:00Z", "setup_reason_id": setupReason(t, pool)}})
	if res.Blocked != "" {
		t.Fatalf("gesperrt: %s", res.Blocked)
	}
	var assigned, responsible string
	must(t, pool.QueryRow(ctx, `SELECT COALESCE(assigned_to::text, ''), COALESCE(responsible_to::text, '') FROM setup_times WHERE id = $1::uuid`, res.NewID).
		Scan(&assigned, &responsible))
	if assigned != systemUser || responsible != systemUser {
		t.Errorf("Zuständig/Verantwortlich nicht übernommen: %q %q", assigned, responsible)
	}
	for _, want := range []string{"Priorität: hoch", "Termin: 24.12.2026", "Gruppe: RM-Gruppe-" + s, "Kostenstelle: RM" + s + " Instandhaltung",
		"Schlagwörter aus dem Ticket: Presse, Werkzeug"} {
		if n := histHas(t, pool, "setup", res.NewID, want); n != 1 {
			t.Errorf("Rüstzeit: Vermerk %q %d-mal", want, n)
		}
	}
	// Rüstzeit → Ticket: Taste als Vermerk, Zuständigkeit zieht mit.
	var sid string
	must(t, pool.QueryRow(ctx, `INSERT INTO setup_times (infrastructure_id, started_at, reason_id, origin, status, max_minutes, grace_minutes, note,
			created_by, button_name, assigned_to)
		VALUES ($1::uuid, '2026-11-04 06:00+00', $2::uuid, 'sync', 'running', 120, 15, 'Mit Taste', $3::uuid, 'Werkzeugwechsel', $3::uuid) RETURNING id::text`,
		newInfra(t, pool), setupReason(t, pool), systemUser).Scan(&sid))
	res = convert(t, pool, Request{FromKind: "setup", FromID: sid, ToKind: "ticket", ActorID: systemUser})
	if res.Blocked != "" {
		t.Fatalf("Rüstzeit → Ticket gesperrt: %s", res.Blocked)
	}
	if n := commentHas(t, pool, "ticket", res.NewID, "Taste: Werkzeugwechsel"); n != 1 {
		t.Errorf("Taste nicht vermerkt (%d)", n)
	}
	if n := count(t, pool, `SELECT count(*) FROM tickets WHERE id = $1::uuid AND assigned_to = $2::uuid`, res.NewID, systemUser); n != 1 {
		t.Error("Zuständig der Rüstzeit nicht übernommen")
	}
	// Störmeldung → Stillstand: Symptome, Schwere, Zuständig als Vermerk.
	fid := newFault(t, pool, infra, "Mit Symptomen", "detected")
	_, err = pool.Exec(ctx, `UPDATE faults SET symptoms = '["Geräusch","Hitze"]', assigned_to = $2::uuid WHERE id = $1::uuid`, fid, systemUser)
	must(t, err)
	res = convert(t, pool, Request{FromKind: "fault", FromID: fid, ToKind: "downtime", ActorID: systemUser, Need: map[string]string{"infrastructure_id": infra}})
	if res.Blocked != "" {
		t.Fatalf("Störmeldung → Stillstand gesperrt: %s", res.Blocked)
	}
	for _, want := range []string{"Symptome aus der Störmeldung: Geräusch, Hitze", "Schwere: mittel", "Zuständig: "} {
		if n := histHas(t, pool, "downtime", res.NewID, want); n != 1 {
			t.Errorf("Stillstand: Vermerk %q %d-mal", want, n)
		}
	}
}

// B4: wird der Vermerk der Rüstzeit gekürzt, steht der volle Text im Verlauf
// (auch ohne Verknüpfung zum Abgleich).
func TestConvertLongTextKeptInHistory(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	infra := newInfra(t, pool)
	tid := newTicket(t, pool, infra, "Lang", "open")
	long := strings.Repeat("abcdefghij", 150) + "ENDE"
	_, err := pool.Exec(ctx, `UPDATE tickets SET description = $2 WHERE id = $1::uuid`, tid, long)
	must(t, err)
	res := convert(t, pool, Request{FromKind: "ticket", FromID: tid, ToKind: "setup", ActorID: systemUser, Need: map[string]string{
		"infrastructure_id": infra, "started_at": "2026-11-03T06:00:00Z", "setup_reason_id": setupReason(t, pool)}})
	if res.Blocked != "" {
		t.Fatalf("gesperrt: %s", res.Blocked)
	}
	var note string
	must(t, pool.QueryRow(ctx, `SELECT note FROM setup_times WHERE id = $1::uuid`, res.NewID).Scan(&note))
	if strings.Contains(note, "ENDE") {
		t.Fatalf("Vermerk nicht gekürzt (%d Zeichen)", len([]rune(note)))
	}
	if n := histHas(t, pool, "setup", res.NewID, "ENDE"); n != 1 {
		t.Errorf("voller Text nicht im Verlauf (%d)", n)
	}
}

// B5: zwei Feldwerte für dasselbe Zielfeld – der verworfene steht im Vermerk.
func TestConvertFieldConflictNoted(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	infra := newInfra(t, pool)
	set := "RM-Prüfung-" + suffix()
	src := fieldSet(t, pool, "ticket", set, "Wert")
	_ = fieldSet(t, pool, "fault", set, "Wert")
	var src2 string
	must(t, pool.QueryRow(ctx, `INSERT INTO field_defs (field_set_id, name, sort_order) SELECT field_set_id, 'wert', 1000 FROM field_defs WHERE id = $1::uuid RETURNING id::text`, src).Scan(&src2))
	tid := newTicket(t, pool, infra, "Felder", "open")
	setFieldValue(t, pool, "ticket", tid, src, "eins")
	_, err := pool.Exec(ctx, `INSERT INTO record_field_values (module, record_id, field_id, value) VALUES ('ticket', $1::uuid, $2::uuid, 'zwei')`, tid, src2)
	must(t, err)
	res := convert(t, pool, Request{FromKind: "ticket", FromID: tid, ToKind: "fault", ActorID: systemUser})
	if res.Blocked != "" {
		t.Fatalf("gesperrt: %s", res.Blocked)
	}
	if n := count(t, pool, `SELECT count(*) FROM record_field_values WHERE module = 'fault' AND record_id = $1::uuid AND value = 'eins'`, res.NewID); n != 1 {
		t.Errorf("erster Wert nicht übernommen (%d)", n)
	}
	if n := commentHas(t, pool, "fault", res.NewID, set+" › wert: zwei"); n != 1 {
		t.Errorf("verworfener Wert nicht vermerkt (%d)", n)
	}
}

// B6: ein angegebener, aber ungültiger Stillstandsgrund sperrt die Umwandlung.
func TestConvertInvalidDowntimeReasonBlocked(t *testing.T) {
	pool := testPool(t)
	for _, bad := range []string{"kaputt", "aaaaaaaa-1111-4111-8111-111111111111"} {
		infra := newInfra(t, pool)
		fid := newFault(t, pool, infra, "Grund "+bad, "detected")
		res := convert(t, pool, Request{FromKind: "fault", FromID: fid, ToKind: "downtime", ActorID: systemUser,
			Need: map[string]string{"infrastructure_id": infra, "downtime_reason_id": bad}})
		if res.Blocked == "" || !strings.Contains(res.Blocked, "Stillstandsgrund") {
			t.Errorf("Grund %q: %+v", bad, res)
		}
		if n := count(t, pool, `SELECT count(*) FROM faults WHERE id = $1::uuid`, fid); n != 1 {
			t.Errorf("Grund %q: Störmeldung entfernt", bad)
		}
	}
}

// Zusatzrunde (Codex): zwischen Rüstzeit und Stillstand gehen Zuständig,
// Verantwortlich, Taste und „beendet von“ nicht verloren – der Stillstand hat
// die Spalten nicht, die Rüstzeit kennt „beendet von“ nicht: Vermerk.
func TestConvertSetupDowntimeCarries(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	infra := newInfra(t, pool)
	var sid string
	must(t, pool.QueryRow(ctx, `INSERT INTO setup_times (infrastructure_id, started_at, ended_at, reason_id, origin, status, max_minutes, grace_minutes, note,
			created_by, button_name, assigned_to, responsible_to)
		VALUES ($1::uuid, '2026-11-07 06:00+00', '2026-11-07 07:00+00', $2::uuid, 'sync', 'done', 120, 15, 'Band', $3::uuid, 'Formatwechsel', $3::uuid, $3::uuid)
		RETURNING id::text`, infra, setupReason(t, pool), systemUser).Scan(&sid))
	res := convert(t, pool, Request{FromKind: "setup", FromID: sid, ToKind: "downtime", ActorID: systemUser})
	if res.Blocked != "" {
		t.Fatalf("Rüstzeit → Stillstand gesperrt: %s", res.Blocked)
	}
	for _, want := range []string{"Zuständig: ", "Verantwortlich: ", "Taste: Formatwechsel"} {
		if n := histHas(t, pool, "downtime", res.NewID, want); n != 1 {
			t.Errorf("Stillstand: Vermerk %q %d-mal", want, n)
		}
	}
	var did string
	must(t, pool.QueryRow(ctx, `INSERT INTO downtimes (infrastructure_id, started_at, ended_at, origin, note, created_by, ended_by)
		VALUES ($1::uuid, '2026-11-08 06:00+00', '2026-11-08 07:00+00', 'sync', 'Stand', $2::uuid, $2::uuid) RETURNING id::text`,
		newInfra(t, pool), systemUser).Scan(&did))
	res = convert(t, pool, Request{FromKind: "downtime", FromID: did, ToKind: "setup", ActorID: systemUser,
		Need: map[string]string{"setup_reason_id": setupReason(t, pool)}})
	if res.Blocked != "" {
		t.Fatalf("Stillstand → Rüstzeit gesperrt: %s", res.Blocked)
	}
	if n := histHas(t, pool, "setup", res.NewID, "Beendet von: "); n != 1 {
		t.Errorf("Rüstzeit: „Beendet von“ %d-mal", n)
	}
}

// 0.82.102: archivierte Vorgänge sind schreibgeschützt – das Umwandeln (auch rückwirkend im
// Abgleich) sperrt mit dem Sperrtext und ändert nichts.
func TestConvertArchivedBlocked(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	infra := newInfra(t, pool)
	tid := newTicket(t, pool, infra, "Archiviert "+suffix(), "resolved")
	_, err := pool.Exec(ctx, `UPDATE tickets SET resolved_at = now(), archived_at = now() WHERE id = $1::uuid`, tid)
	must(t, err)
	res := convert(t, pool, Request{FromKind: KindTicket, FromID: tid, ToKind: KindFault, ActorID: systemUser})
	if res.Blocked != "Archiviert – zuerst aus dem Archiv zurückholen." || res.NewID != "" {
		t.Fatalf("Umwandeln archiviert: %+v", res)
	}
	if n := count(t, pool, `SELECT count(*) FROM tickets WHERE id = $1::uuid AND archived_at IS NOT NULL`, tid); n != 1 {
		t.Fatalf("Ticket verändert")
	}
	// erledigt, nicht archiviert: geht weiter
	t2 := newTicket(t, pool, infra, "Erledigt "+suffix(), "resolved")
	if res := convert(t, pool, Request{FromKind: KindTicket, FromID: t2, ToKind: KindFault, ActorID: systemUser}); res.Blocked != "" || res.NewID == "" {
		t.Fatalf("Umwandeln erledigt: %+v", res)
	}
}

// 0.82.104: Bleibt der Vorgang erledigt, läuft die Frist bis zum Archivieren weiter; wird
// er erst durch das Umwandeln erledigt, zählt sie ab jetzt.
func TestConvertCarriesClosedSeen(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	infra := newInfra(t, pool)
	seen, back := time.Date(2026, 11, 20, 8, 0, 0, 0, time.UTC), time.Date(2026, 11, 25, 8, 0, 0, 0, time.UTC)
	tid := newTicket(t, pool, infra, "Frist "+suffix(), "resolved")
	_, err := pool.Exec(ctx, `UPDATE tickets SET resolved_at = '2026-01-01', closed_seen_at = $2, unarchived_at = $3 WHERE id = $1::uuid`, tid, seen, back)
	must(t, err)
	res := convert(t, pool, Request{FromKind: KindTicket, FromID: tid, ToKind: KindFault, ActorID: systemUser})
	if res.Blocked != "" {
		t.Fatalf("gesperrt: %s", res.Blocked)
	}
	var gotSeen, gotBack *time.Time
	must(t, pool.QueryRow(ctx, `SELECT closed_seen_at, unarchived_at FROM faults WHERE id = $1::uuid`, res.NewID).Scan(&gotSeen, &gotBack))
	if gotSeen == nil || !gotSeen.Equal(seen) || gotBack == nil || !gotBack.Equal(back) {
		t.Errorf("Ticket → Störmeldung: erledigt im PDH %v, zurückgeholt %v; erwartet %v, %v", gotSeen, gotBack, seen, back)
	}
	// erledigte Störmeldung → Stillstand
	res = convert(t, pool, Request{FromKind: KindFault, FromID: res.NewID, ToKind: KindDowntime, ActorID: systemUser,
		Need: map[string]string{NeedStart: "2026-01-01T06:00:00Z", NeedClosed: "2026-01-01T07:00:00Z"}})
	if res.Blocked != "" {
		t.Fatalf("gesperrt: %s", res.Blocked)
	}
	must(t, pool.QueryRow(ctx, `SELECT closed_seen_at FROM downtimes WHERE id = $1::uuid`, res.NewID).Scan(&gotSeen))
	if gotSeen == nil || !gotSeen.Equal(seen) {
		t.Errorf("Störmeldung → Stillstand: erledigt im PDH %v, erwartet %v", gotSeen, seen)
	}
	// offenes Ticket bekommt erst durch das Umwandeln sein Ende
	t2 := newTicket(t, pool, infra, "Offen "+suffix(), "open")
	res = convert(t, pool, Request{FromKind: KindTicket, FromID: t2, ToKind: KindSetup, ActorID: systemUser,
		Need: map[string]string{NeedStart: "2026-01-01T06:00:00Z", NeedClosed: "2026-01-01T07:00:00Z", NeedSetupReason: setupReason(t, pool)}})
	if res.Blocked != "" {
		t.Fatalf("gesperrt: %s", res.Blocked)
	}
	must(t, pool.QueryRow(ctx, `SELECT closed_seen_at FROM setup_times WHERE id = $1::uuid`, res.NewID).Scan(&gotSeen))
	if gotSeen == nil || time.Since(*gotSeen) > time.Hour {
		t.Errorf("offen → Rüstzeit mit Ende: erledigt im PDH %v, erwartet jetzt", gotSeen)
	}
}

// Das Kennzeichen „geplant in produktionsfreier Zeit“ geht beim Umwandeln mit (Migration 463).
func TestConvertCarriesPlanned(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	tid := newTicket(t, pool, newInfra(t, pool), "Geplant "+suffix(), "open")
	_, err := pool.Exec(ctx, `UPDATE tickets SET planned_offhours = true WHERE id = $1::uuid`, tid)
	must(t, err)
	res := convert(t, pool, Request{FromKind: KindTicket, FromID: tid, ToKind: KindFault, ActorID: systemUser})
	if res.Blocked != "" {
		t.Fatalf("gesperrt: %s", res.Blocked)
	}
	if count(t, pool, `SELECT count(*) FROM faults WHERE id = $1::uuid AND planned_offhours`, res.NewID) != 1 {
		t.Error("Ticket → Störmeldung: Kennzeichen fehlt")
	}
	res = convert(t, pool, Request{FromKind: KindFault, FromID: res.NewID, ToKind: KindTicket, ActorID: systemUser})
	if count(t, pool, `SELECT count(*) FROM tickets WHERE id = $1::uuid AND planned_offhours`, res.NewID) != 1 {
		t.Errorf("Störmeldung → Ticket: Kennzeichen fehlt (%s)", res.Blocked)
	}
}

// c2.3: Die Archivprüfung des Umwandelns sperrt den Quellvorgang – der Tageslauf kann ihn
// zwischen Prüfung und Umwandeln nicht archivieren (er wartet auf die Sperre).
func TestConvertArchiveCheckLocks(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	infra := newInfra(t, pool)
	tid := newTicket(t, pool, infra, "Sperre "+suffix(), "resolved")
	tx, err := pool.Begin(ctx)
	must(t, err)
	defer tx.Rollback(ctx) //nolint:errcheck
	blocked, err := sourceArchived(ctx, tx, KindTicket, tid)
	must(t, err)
	if blocked {
		t.Fatal("erledigtes Ticket als archiviert gemeldet")
	}
	other, err := pool.Begin(ctx)
	must(t, err)
	defer other.Rollback(ctx) //nolint:errcheck
	_, err = other.Exec(ctx, `SET LOCAL lock_timeout = '200ms'`)
	must(t, err)
	if _, err := other.Exec(ctx, `UPDATE tickets SET archived_at = now() WHERE id = $1::uuid`, tid); err == nil {
		t.Fatal("Quellvorgang während der Archivprüfung archivierbar (keine Sperre)")
	}
}

// Das Ticket zu einem laufenden Ausfall von domainctl bleibt ein Ticket, sonst verlöre die Kopplung ihren Bezug.
func TestConvertDirectoryOutageTicketBlocked(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	id := newTicket(t, pool, newInfra(t, pool), "domainctl meldet sich nicht", "open")
	_, err := pool.Exec(ctx, `UPDATE directory_coupling SET ticket_id = $1::uuid`, id)
	must(t, err)
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `UPDATE directory_coupling SET ticket_id = NULL`) })
	if res := convert(t, pool, Request{FromKind: "ticket", FromID: id, ToKind: "fault", ActorID: systemUser}); res.Blocked == "" {
		t.Error("Umwandeln des Ausfall-Tickets muss gesperrt sein")
	}
}
