//go:build integration

package database

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Migration 282 (Inventur Paket A – Nachweis): Festschreibung, Nummern, Bereichssperre,
// Siegel, Sicht und Funktionen auf SQL-Ebene. Alle Tests laufen in einer Transaktion, die nie
// festgeschrieben wird (die Auslöser lassen Testdaten sonst nie wieder löschen).

func invPool(t *testing.T) *pgxpool.Pool {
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
	if err := RunMigrations(ctx, pool, migrationsDir); err != nil {
		t.Fatal(err)
	}
	return pool
}

type invEnv struct {
	t    *testing.T
	ctx  context.Context
	tx   pgx.Tx
	user string
}

func newInvEnv(t *testing.T) *invEnv {
	t.Helper()
	pool := invPool(t)
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback(context.Background()) })
	e := &invEnv{t: t, ctx: ctx, tx: tx}
	e.user = e.str(`INSERT INTO users (username, email, password_hash, first_name, last_name)
		VALUES ($1::text, $1::text || '@x', 'x', 'T', 'T') RETURNING id::text`, "inv_"+strconv.FormatInt(time.Now().UnixNano(), 36))
	return e
}

// dropBaseSeal entfernt das Ur-Siegel in dieser (nie festgeschriebenen) Transaktion, damit die
// Testdaten in die Zeit davor fallen dürfen. Braucht ein Konto, das Auslöser abschalten kann.
func (e *invEnv) dropBaseSeal() {
	e.t.Helper()
	if _, err := e.tx.Exec(e.ctx, `SET LOCAL session_replication_role = replica`); err != nil {
		e.t.Skip("braucht ein Konto, das Auslöser abschalten kann")
	}
	e.exec(`DELETE FROM ledger_seals WHERE kind = 'base'`)
	e.exec(`SET LOCAL session_replication_role = origin`)
}

func (e *invEnv) exec(q string, args ...any) {
	e.t.Helper()
	if _, err := e.tx.Exec(e.ctx, q, args...); err != nil {
		e.t.Fatalf("%s: %v", q, err)
	}
}

func (e *invEnv) str(q string, args ...any) string {
	e.t.Helper()
	var s string
	if err := e.tx.QueryRow(e.ctx, q, args...).Scan(&s); err != nil {
		e.t.Fatalf("%s: %v", q, err)
	}
	return s
}

func (e *invEnv) num(q string, args ...any) float64 {
	e.t.Helper()
	var f float64
	if err := e.tx.QueryRow(e.ctx, q, args...).Scan(&f); err != nil {
		e.t.Fatalf("%s: %v", q, err)
	}
	return f
}

// refused: die Anweisung muss scheitern, die Meldung enthält want; die Transaktion bleibt benutzbar.
func (e *invEnv) refused(want, q string, args ...any) {
	e.t.Helper()
	sp, err := e.tx.Begin(e.ctx)
	if err != nil {
		e.t.Fatal(err)
	}
	_, err = sp.Exec(e.ctx, q, args...)
	_ = sp.Rollback(e.ctx)
	if err == nil {
		e.t.Fatalf("nicht abgelehnt (erwartet %q): %s", want, q)
	}
	if !strings.Contains(err.Error(), want) {
		e.t.Fatalf("Meldung %q enthält nicht %q (%s)", err.Error(), want, q)
	}
}

func (e *invEnv) refusedCode(code, q string, args ...any) {
	e.t.Helper()
	sp, err := e.tx.Begin(e.ctx)
	if err != nil {
		e.t.Fatal(err)
	}
	_, err = sp.Exec(e.ctx, q, args...)
	_ = sp.Rollback(e.ctx)
	var pe *pgconn.PgError
	if !errors.As(err, &pe) || pe.Code != code && (code != "23503" || pe.Code != "23001") { // 23001: PostgreSQL 18
		e.t.Fatalf("erwartet SQLSTATE %s, bekommen %v (%s)", code, err, q)
	}
}

func (e *invEnv) node(name string, parent any) string {
	e.t.Helper()
	return e.str(`INSERT INTO storage_nodes (name, type, created_by, parent_id) VALUES ($1, 'regal', $2::uuid, $3::uuid) RETURNING id::text`,
		name+"-"+strconv.FormatInt(time.Now().UnixNano(), 36), e.user, parent)
}

func (e *invEnv) part(price float64) string {
	e.t.Helper()
	return e.str(`INSERT INTO spare_parts (part_number, name, created_by, price) VALUES ($1, 'Testteil', $2::uuid, $3) RETURNING id::text`,
		"T-"+strconv.FormatInt(time.Now().UnixNano(), 36), e.user, price)
}

// move fügt eine Bewegung ein; extra: weitere Spalten (Name -> Wert).
func (e *invEnv) move(part, node, typ string, before, after float64, extra map[string]any) string {
	e.t.Helper()
	cols := []string{"part_id", "type", "qty", "qty_before", "qty_after", "created_by", "storage_node_id"}
	args := []any{part, typ, after - before, before, after, e.user, node}
	if q, ok := extra["qty"]; ok {
		args[2] = q
		delete(extra, "qty")
	}
	for k, v := range extra {
		cols = append(cols, k)
		args = append(args, v)
	}
	ph := make([]string, len(cols))
	for i := range cols {
		ph[i] = fmt.Sprintf("$%d", i+1)
		switch cols[i] {
		case "type":
			ph[i] = fmt.Sprintf("$%d::stock_movement_type", i+1)
		case "part_id", "created_by", "storage_node_id", "fault_id", "ticket_id", "stocktake_id", "cancels_id", "reservation_id":
			ph[i] = fmt.Sprintf("$%d::uuid", i+1)
		}
	}
	return e.str(`INSERT INTO stock_movements (`+strings.Join(cols, ",")+`) VALUES (`+strings.Join(ph, ",")+`) RETURNING id::text`, args...)
}

func (e *invEnv) session(node string) string {
	e.t.Helper()
	return e.str(`INSERT INTO inventory_sessions (from_node_id, to_node_id, status, created_by) VALUES ($1::uuid, $1::uuid, 'open', $2::uuid) RETURNING id::text`, node, e.user)
}

func TestInventurFestschreibungBewegungen(t *testing.T) {
	e := newInvEnv(t)
	node := e.node("Regal", nil)
	part := e.part(2.5)
	m1 := e.move(part, node, "in", 0, 10, nil)

	e.refused("Lagerbuchungen sind festgeschrieben", `UPDATE stock_movements SET qty = 99 WHERE id = $1::uuid`, m1)
	e.refused("Lagerbuchungen sind festgeschrieben", `UPDATE stock_movements SET notes = 'x' WHERE id = $1::uuid`, m1)
	e.refused("Lagerbuchungen sind festgeschrieben", `DELETE FROM stock_movements WHERE id = $1::uuid`, m1)
	for _, tbl := range []string{"stock_movements", "inventory_sessions", "inventory_session_items", "inventory_count_entries",
		"inventory_confirmations", "inventory_session_nodes", "inventory_session_events", "stock_movement_relinks",
		"ledger_seals", "ledger_seal_events"} {
		e.refused("kann nicht geleert werden", `TRUNCATE `+tbl+` CASCADE`)
	}

	// Umhängen Störung -> Ticket: nur mit Freigabe, nur fault_id/ticket_id, mit Protokoll
	infra := e.str(`INSERT INTO infrastructure (name, type) VALUES ('Presse', 'plant') RETURNING id::text`)
	fault := e.str(`INSERT INTO faults (title, description, severity, status, infrastructure_id, created_by)
		VALUES ('F', 'x', 'medium', 'detected', $1::uuid, $2::uuid) RETURNING id::text`, infra, e.user)
	ticket := e.str(`INSERT INTO tickets (title, status, infrastructure_id, created_by) VALUES ('T', 'open', $1::uuid, $2::uuid) RETURNING id::text`, infra, e.user)
	m2 := e.move(part, node, "out", 10, 8, map[string]any{"fault_id": fault})
	e.refused("festgeschrieben", `UPDATE stock_movements SET fault_id = NULL, ticket_id = $2::uuid WHERE id = $1::uuid`, m2, ticket)
	e.exec(`SELECT set_config('pdh.movement_relink', 'on', true), set_config('pdh.actor', $1, true)`, e.user)
	e.refused("festgeschrieben", `UPDATE stock_movements SET fault_id = NULL, ticket_id = $2::uuid, qty = 77 WHERE id = $1::uuid`, m2, ticket)
	e.refused("festgeschrieben", `UPDATE stock_movements SET notes = 'x' WHERE id = $1::uuid`, m2)
	e.exec(`UPDATE stock_movements SET fault_id = NULL, ticket_id = $2::uuid WHERE id = $1::uuid`, m2, ticket)
	if got := e.str(`SELECT old_fault_id::text || '>' || new_ticket_id::text || '>' || user_id::text FROM stock_movement_relinks WHERE movement_id = $1::uuid`, m2); got != fault+">"+ticket+">"+e.user {
		t.Fatalf("Umhängung nicht protokolliert: %s", got)
	}
	e.exec(`SELECT set_config('pdh.movement_relink', 'off', true)`)
	e.refused("festgeschrieben", `UPDATE stock_movements SET ticket_id = NULL, fault_id = $2::uuid WHERE id = $1::uuid`, m2, fault)

	// Löschen von Vorgang und Anlage mit Buchungen: RESTRICT statt SET NULL
	m3 := e.move(part, node, "out", 8, 7, map[string]any{"ticket_id": ticket})
	_ = m3
	e.refusedCode("23503", `DELETE FROM tickets WHERE id = $1::uuid`, ticket)
	e.refusedCode("23503", `DELETE FROM infrastructure WHERE id = $1::uuid`, infra)
	e.exec(`UPDATE infrastructure SET name = 'Presse 2' WHERE id = $1::uuid`, infra)
	for _, c := range []struct{ tbl, col string }{{"stock_movements", "fault_id"}, {"stock_movements", "ticket_id"},
		{"stock_movements", "task_id"}, {"stock_movements", "maintenance_task_id"}, {"stock_movements", "infrastructure_id"},
		{"bm_issues", "movement_id"}, {"inventory_session_items", "session_id"}} {
		if n := e.num(`SELECT count(*)::float8 FROM pg_constraint c JOIN pg_attribute a ON a.attrelid = c.conrelid AND a.attnum = ANY (c.conkey)
			WHERE c.contype = 'f' AND c.conrelid = $1::regclass AND a.attname = $2 AND c.confdeltype <> 'r'`, c.tbl, c.col); n != 0 {
			t.Errorf("%s.%s: Fremdschlüssel nicht auf RESTRICT", c.tbl, c.col)
		}
	}
}

func TestInventurBuchungsregeln(t *testing.T) {
	e := newInvEnv(t)
	node := e.node("Regal", nil)
	part := e.part(3)
	sess := e.session(node)

	// Art „Inventur“ und „Zählung“ nur aus einer Zählung (Z8)
	e.refused("Inventurbuchungen entstehen nur beim Buchen", `INSERT INTO stock_movements (part_id, type, qty, qty_before, qty_after, created_by, storage_node_id, stocktake_id)
		VALUES ($1::uuid, 'inventory', 2, 0, 2, $2::uuid, $3::uuid, $4::uuid)`, part, e.user, node, sess)
	e.refused("Inventurbuchungen entstehen nur beim Buchen", `INSERT INTO stock_movements (part_id, type, qty, qty_before, qty_after, created_by, storage_node_id)
		VALUES ($1::uuid, 'inventory', 2, 0, 2, $2::uuid, $3::uuid)`, part, e.user, node)
	e.exec(`SELECT set_config('pdh.stocktake_booking', $1, true)`, sess)
	other := e.session(e.node("Anderes", nil))
	e.refused("Inventurbuchungen entstehen nur beim Buchen", `INSERT INTO stock_movements (part_id, type, qty, qty_before, qty_after, created_by, storage_node_id, stocktake_id)
		VALUES ($1::uuid, 'inventory', 2, 0, 2, $2::uuid, $3::uuid, $4::uuid)`, part, e.user, node, other)
	inv := e.move(part, node, "inventory", 0, 2, map[string]any{"stocktake_id": sess, "unit_price": 3.0, "price_source": "master"})
	if v := e.num(`SELECT value_delta::float8 FROM stock_movements WHERE id = $1::uuid`, inv); v != 6 {
		t.Fatalf("value_delta = %v, erwartet 6", v)
	}
	// Zählung ohne Abweichung ist bestandsneutral
	e.refused("ändert den Bestand nicht", `INSERT INTO stock_movements (part_id, type, qty, qty_before, qty_after, created_by, storage_node_id, stocktake_id)
		VALUES ($1::uuid, 'count', 0, 2, 3, $2::uuid, $3::uuid, $4::uuid)`, part, e.user, node, sess)
	e.move(part, node, "count", 2, 2, map[string]any{"stocktake_id": sess})
	// nach dem Buchen der Sitzung nichts mehr
	e.exec(`UPDATE inventory_sessions SET status = 'booked', booked_by = $2::uuid, booked_at = now() WHERE id = $1::uuid`, sess, e.user)
	e.refused("nicht mehr offen", `INSERT INTO stock_movements (part_id, type, qty, qty_before, qty_after, created_by, storage_node_id, stocktake_id)
		VALUES ($1::uuid, 'count', 0, 2, 2, $2::uuid, $3::uuid, $4::uuid)`, part, e.user, node, sess)

	// Korrektur und Storno brauchen einen Grund (FE-31)
	e.refused("Grund Pflicht", `INSERT INTO stock_movements (part_id, type, qty, qty_before, qty_after, created_by, storage_node_id)
		VALUES ($1::uuid, 'correction', 1, 2, 3, $2::uuid, $3::uuid)`, part, e.user, node)
	e.refused("Grund Pflicht", `INSERT INTO stock_movements (part_id, type, qty, qty_before, qty_after, created_by, storage_node_id, reason)
		VALUES ($1::uuid, 'correction', 1, 2, 3, $2::uuid, $3::uuid, '  ')`, part, e.user, node)
	e.move(part, node, "correction", 2, 3, map[string]any{"reason": "Zählfehler"})

	// Storno: Pflichtverweis, einmal, nur stornierbare Arten
	orig := e.move(part, node, "out", 3, 1, nil)
	e.refused("Verweis", `INSERT INTO stock_movements (part_id, type, qty, qty_before, qty_after, created_by, storage_node_id, reason)
		VALUES ($1::uuid, 'storno', 2, 1, 3, $2::uuid, $3::uuid, 'falsch')`, part, e.user, node)
	e.refused("Nur ein Storno", `INSERT INTO stock_movements (part_id, type, qty, qty_before, qty_after, created_by, storage_node_id, cancels_id)
		VALUES ($1::uuid, 'in', 2, 1, 3, $2::uuid, $3::uuid, $4::uuid)`, part, e.user, node, orig)
	st := e.move(part, node, "storno", 1, 3, map[string]any{"cancels_id": orig, "reason": "falsch gebucht", "unit_price": 3.0, "price_source": "origin"})
	e.refused("bereits storniert", `INSERT INTO stock_movements (part_id, type, qty, qty_before, qty_after, created_by, storage_node_id, cancels_id, reason)
		VALUES ($1::uuid, 'storno', 2, 3, 5, $2::uuid, $3::uuid, $4::uuid, 'nochmal')`, part, e.user, node, orig)
	e.refused("lässt sich nicht stornieren", `INSERT INTO stock_movements (part_id, type, qty, qty_before, qty_after, created_by, storage_node_id, cancels_id, reason)
		VALUES ($1::uuid, 'storno', 2, 3, 5, $2::uuid, $3::uuid, $4::uuid, 'Storno vom Storno')`, part, e.user, node, st)
	res := e.move(part, node, "reserve", 3, 2, nil)
	e.refused("lässt sich nicht stornieren", `INSERT INTO stock_movements (part_id, type, qty, qty_before, qty_after, created_by, storage_node_id, cancels_id, reason)
		VALUES ($1::uuid, 'storno', 1, 2, 3, $2::uuid, $3::uuid, $4::uuid, 'x')`, part, e.user, node, res)
	e.refused("lässt sich nicht stornieren", `INSERT INTO stock_movements (part_id, type, qty, qty_before, qty_after, created_by, storage_node_id, cancels_id, reason)
		VALUES ($1::uuid, 'storno', 1, 2, 3, $2::uuid, $3::uuid, $4::uuid, 'x')`, part, e.user, node, inv)
	// anderes Teil/anderer Ort
	e.refused("dasselbe Teil", `INSERT INTO stock_movements (part_id, type, qty, qty_before, qty_after, created_by, storage_node_id, cancels_id, reason)
		VALUES ($1::uuid, 'storno', 1, 2, 3, $2::uuid, $3::uuid, $4::uuid, 'x')`, e.part(1), e.user, node, e.move(part, node, "in", 3, 4, nil))
}

func TestInventurSitzungen(t *testing.T) {
	e := newInvEnv(t)
	node := e.node("Regal", nil)
	part := e.part(1)

	s1 := e.session(node)
	var num1, fy1 string
	var seq1 int
	if err := e.tx.QueryRow(e.ctx, `SELECT number, fiscal_year, seq FROM inventory_sessions WHERE id = $1::uuid`, s1).Scan(&num1, &fy1, &seq1); err != nil {
		t.Fatal(err)
	}
	if want := fmt.Sprintf("INV-%s-%04d", fy1, seq1); num1 != want {
		t.Fatalf("Nummer %q, erwartet %q", num1, want)
	}
	if fy := e.str(`SELECT pdh_fiscal_year(now())`); fy1 != fy {
		t.Fatalf("Geschäftsjahr %q, erwartet %q", fy1, fy)
	}
	s2 := e.session(e.node("R2", nil))
	if seq2 := int(e.num(`SELECT seq::float8 FROM inventory_sessions WHERE id = $1::uuid`, s2)); seq2 != seq1+1 {
		t.Fatalf("laufende Nummer %d, erwartet %d", seq2, seq1+1)
	}
	if root := e.str(`SELECT root_node_id::text FROM inventory_sessions WHERE id = $1::uuid`, s1); root != node {
		t.Fatalf("root_node_id %s, erwartet %s", root, node)
	}
	e.refusedCode("23505", `INSERT INTO inventory_sessions (from_node_id, to_node_id, status, created_by, fiscal_year, seq)
		VALUES ($1::uuid, $1::uuid, 'open', $2::uuid, $3, $4)`, node, e.user, fy1, seq1)

	// Zeilen, Zähleinträge und Bestätigung bei offener Inventur
	item := e.str(`INSERT INTO inventory_session_items (session_id, storage_node_id, part_id, expected_qty) VALUES ($1::uuid, $2::uuid, $3::uuid, 1) RETURNING id::text`, s1, node, part)
	e.exec(`UPDATE inventory_session_items SET counted_qty = 2, counted_by = $2::uuid, counted_at = now() WHERE id = $1::uuid`, item, e.user)
	entry := e.str(`INSERT INTO inventory_count_entries (session_id, item_id, part_id, counted_qty, counted_by, source) VALUES ($1::uuid, $2::uuid, $3::uuid, 2, $4::uuid, 'page') RETURNING id::text`, s1, item, part, e.user)
	e.exec(`INSERT INTO inventory_confirmations (session_id, user_id) VALUES ($1::uuid, $2::uuid)`, s1, e.user)
	e.exec(`INSERT INTO inventory_session_nodes (session_id, node_id) VALUES ($1::uuid, $2::uuid)`, s1, node)
	e.refused("festgeschrieben", `UPDATE inventory_count_entries SET counted_qty = 9 WHERE id = $1::uuid`, entry)
	e.refused("festgeschrieben", `DELETE FROM inventory_count_entries WHERE id = $1::uuid`, entry)
	e.refused("festgeschrieben", `DELETE FROM inventory_session_items WHERE id = $1::uuid`, item)
	e.refused("festgeschrieben", `DELETE FROM inventory_sessions WHERE id = $1::uuid`, s1)
	e.refused("Angaben bleiben unverändert", `UPDATE inventory_sessions SET created_at = created_at - interval '1 day' WHERE id = $1::uuid`, s1)
	e.refused("Angaben bleiben unverändert", `UPDATE inventory_sessions SET from_node_id = $2::uuid WHERE id = $1::uuid`, s1, e.node("Anderer", nil))

	// Abbrechen: Person, Zeit und Grund (mindestens 10 Zeichen) – sonst abgelehnt
	e.refused("Grund (mindestens 10", `UPDATE inventory_sessions SET status = 'cancelled', cancelled_by = $2::uuid, cancelled_at = now() WHERE id = $1::uuid`, s1, e.user)
	e.refused("Grund (mindestens 10", `UPDATE inventory_sessions SET status = 'cancelled', cancelled_by = $2::uuid, cancelled_at = now(), cancel_reason = 'zu kurz' WHERE id = $1::uuid`, s1, e.user)
	e.refused("festgeschrieben", `UPDATE inventory_sessions SET status = 'reversed', reversed_by = $2::uuid, reversed_at = now(), reversed_reason = 'nicht erlaubt hier' WHERE id = $1::uuid`, s1, e.user)
	e.exec(`UPDATE inventory_sessions SET status = 'cancelled', cancelled_by = $2::uuid, cancelled_at = now(), cancel_reason = 'Fehlgriff beim Anlegen' WHERE id = $1::uuid`, s1, e.user)
	// danach unveränderbar
	e.refused("abgeschlossen", `UPDATE inventory_session_items SET counted_qty = 3 WHERE id = $1::uuid`, item)
	e.refused("abgeschlossen", `INSERT INTO inventory_count_entries (session_id, item_id, part_id, counted_qty, counted_by, source) VALUES ($1::uuid, $2::uuid, $3::uuid, 2, $4::uuid, 'page')`, s1, item, part, e.user)
	e.refused("abgeschlossen", `INSERT INTO inventory_confirmations (session_id, user_id) VALUES ($1::uuid, $2::uuid)`, s1, e.user)
	e.refused("abgeschlossen", `INSERT INTO inventory_session_items (session_id, storage_node_id, part_id) VALUES ($1::uuid, $2::uuid, $3::uuid)`, s1, node, part)
	e.refused("abgeschlossen", `UPDATE inventory_sessions SET cancel_reason = 'anders formuliert genug' WHERE id = $1::uuid`, s1)
	e.refused("festgeschrieben", `UPDATE inventory_sessions SET status = 'open' WHERE id = $1::uuid`, s1)

	// Buchen und danach nur noch Storno der ganzen Inventur
	e.refused("Person und Zeit", `UPDATE inventory_sessions SET status = 'booked' WHERE id = $1::uuid`, s2)
	e.exec(`UPDATE inventory_sessions SET status = 'booked', booked_by = $2::uuid, booked_at = now() WHERE id = $1::uuid`, s2, e.user)
	e.refused("Grund (mindestens 10", `UPDATE inventory_sessions SET status = 'reversed', reversed_by = $2::uuid, reversed_at = now() WHERE id = $1::uuid`, s2, e.user)
	e.exec(`UPDATE inventory_sessions SET status = 'reversed', reversed_by = $2::uuid, reversed_at = now(), reversed_reason = 'falsche Halle gezählt' WHERE id = $1::uuid`, s2, e.user)
	e.refused("festgeschrieben", `UPDATE inventory_sessions SET status = 'booked', booked_by = $2::uuid, booked_at = now() WHERE id = $1::uuid`, s2, e.user)

	// Verlauf: das Anlegen und jeder Statuswechsel steht in den Ereignissen
	got := e.str(`SELECT string_agg(kind, ',' ORDER BY created_at, kind) FROM inventory_session_events WHERE session_id = $1::uuid`, s1)
	if !strings.Contains(got, "created") || !strings.Contains(got, "cancelled") {
		t.Fatalf("Ereignisse s1 = %q", got)
	}
	got = e.str(`SELECT string_agg(kind, ',' ORDER BY kind) FROM inventory_session_events WHERE session_id = $1::uuid`, s2)
	if got != "booked,created,reversed" {
		t.Fatalf("Ereignisse s2 = %q", got)
	}
	e.refused("festgeschrieben", `UPDATE inventory_session_events SET reason = 'x' WHERE session_id = $1::uuid`, s1)
	e.refused("festgeschrieben", `DELETE FROM inventory_session_events WHERE session_id = $1::uuid`, s1)
}

func TestInventurBereichssperre(t *testing.T) {
	e := newInvEnv(t)
	root := e.node("Bereich", nil)
	child := e.node("Unter", root)
	outside := e.node("Draussen", nil)
	part := e.part(4)
	sess := e.session(root)
	e.exec(`INSERT INTO inventory_session_nodes (session_id, node_id) VALUES ($1::uuid, $2::uuid), ($1::uuid, $3::uuid)`, sess, root, child)

	if got := e.str(`SELECT COALESCE(pdh_open_stocktake_for($1::uuid)::text, '')`, child); got != sess {
		t.Fatalf("pdh_open_stocktake_for(Unterort) = %q", got)
	}
	if got := e.str(`SELECT COALESCE(pdh_open_stocktake_for($1::uuid)::text, '')`, outside); got != "" {
		t.Fatalf("pdh_open_stocktake_for(außerhalb) = %q", got)
	}
	// ein Ort, der nicht in der Liste steht, dessen Vorfahr aber im Bereich liegt, ist auch gesperrt
	if got := e.str(`SELECT COALESCE(pdh_open_stocktake_for((SELECT id FROM storage_nodes WHERE id = $1::uuid)), '00000000-0000-0000-0000-000000000000'::uuid)::text`, root); got != sess {
		t.Fatalf("Wurzel: %q", got)
	}

	// Buchungen im Bereich: nur von dieser Inventur; außerhalb frei; Verbrauch und Zählung ausgenommen
	e.refused("läuft die Inventur", `INSERT INTO stock_movements (part_id, type, qty, qty_before, qty_after, created_by, storage_node_id)
		VALUES ($1::uuid, 'in', 1, 0, 1, $2::uuid, $3::uuid)`, part, e.user, child)
	e.refused("läuft die Inventur", `INSERT INTO stock_movements (part_id, type, qty, qty_before, qty_after, created_by, storage_node_id)
		VALUES ($1::uuid, 'in', 1, 0, 1, $2::uuid, $3::uuid)`, part, e.user, root)
	e.move(part, outside, "in", 0, 1, nil)
	e.move(part, child, "consume", 1, 1, nil)

	// Anlegen, Kopieren, Verschieben in den Bereich hinein und aus ihm heraus
	e.refused("läuft die Inventur", `INSERT INTO storage_nodes (name, type, created_by, parent_id) VALUES ('Neu', 'fach', $1::uuid, $2::uuid)`, e.user, child)
	e.refused("läuft die Inventur", `INSERT INTO storage_nodes (name, type, created_by, parent_id) VALUES ('Neu', 'fach', $1::uuid, $2::uuid)`, e.user, root)
	e.refused("läuft die Inventur", `UPDATE storage_nodes SET parent_id = $2::uuid WHERE id = $1::uuid`, outside, root)
	e.refused("läuft die Inventur", `UPDATE storage_nodes SET parent_id = NULL WHERE id = $1::uuid`, child)
	e.exec(`INSERT INTO storage_nodes (name, type, created_by, parent_id) VALUES ('Frei', 'fach', $1::uuid, $2::uuid)`, e.user, outside)
	e.exec(`UPDATE storage_nodes SET name = 'umbenannt' WHERE id = $1::uuid`, child)

	// Teil-/Platzsperre: Verbrauch geht trotzdem, Buchung nicht
	e.exec(`UPDATE spare_parts SET locked_at = now() WHERE id = $1::uuid`, part)
	e.refused("gesperrt", `INSERT INTO stock_movements (part_id, type, qty, qty_before, qty_after, created_by, storage_node_id)
		VALUES ($1::uuid, 'in', 1, 1, 2, $2::uuid, $3::uuid)`, part, e.user, outside)
	e.move(part, outside, "consume", 1, 1, nil)
	e.exec(`UPDATE spare_parts SET locked_at = NULL WHERE id = $1::uuid`, part)

	// Rückbuchung einer Reservierung: im Bereich abgelehnt, außerhalb mit Preis und UUIDv7
	infra := e.str(`INSERT INTO infrastructure (name, type) VALUES ('Presse', 'plant') RETURNING id::text`)
	fault := e.str(`INSERT INTO faults (title, description, severity, status, infrastructure_id, created_by)
		VALUES ('F', 'x', 'medium', 'detected', $1::uuid, $2::uuid) RETURNING id::text`, infra, e.user)
	inRes := e.str(`INSERT INTO fault_pending_parts (fault_id, part_id, storage_node_id, qty, created_by, reserved)
		VALUES ($1::uuid, $2::uuid, $3::uuid, 1, $4::uuid, true) RETURNING id::text`, fault, part, child, e.user)
	e.refused("die Rückbuchung geht erst danach", `DELETE FROM fault_pending_parts WHERE id = $1::uuid`, inRes)
	outRes := e.str(`INSERT INTO fault_pending_parts (fault_id, part_id, storage_node_id, qty, created_by, reserved)
		VALUES ($1::uuid, $2::uuid, $3::uuid, 1, $4::uuid, true) RETURNING id::text`, fault, part, outside, e.user)
	e.exec(`DELETE FROM fault_pending_parts WHERE id = $1::uuid`, outRes)
	var price float64
	var src, id string
	if err := e.tx.QueryRow(e.ctx, `SELECT unit_price::float8, price_source, id::text FROM stock_movements WHERE reservation_id = $1::uuid`, outRes).Scan(&price, &src, &id); err != nil {
		t.Fatalf("Rückbuchung: %v", err)
	}
	if price != 4 || src != "master" || id[14] != '7' {
		t.Fatalf("Rückbuchung: Preis %v, Quelle %q, id %s", price, src, id)
	}

	// nach dem Abbrechen ist der Bereich wieder frei
	e.exec(`UPDATE inventory_sessions SET status = 'cancelled', cancelled_by = $2::uuid, cancelled_at = now(), cancel_reason = 'nur ein Test des Bereichs' WHERE id = $1::uuid`, sess, e.user)
	e.move(part, child, "in", 0, 1, nil)
	e.exec(`INSERT INTO storage_nodes (name, type, created_by, parent_id) VALUES ('Neu', 'fach', $1::uuid, $2::uuid)`, e.user, child)
}

func TestInventurSichtVerbrauch(t *testing.T) {
	e := newInvEnv(t)
	node := e.node("Regal", nil)
	infra := e.str(`INSERT INTO infrastructure (name, type) VALUES ('Presse', 'plant') RETURNING id::text`)
	fault := e.str(`INSERT INTO faults (title, description, severity, status, infrastructure_id, created_by)
		VALUES ('F', 'x', 'medium', 'detected', $1::uuid, $2::uuid) RETURNING id::text`, infra, e.user)
	// Teil A: Reservierung 3 und Verbrauch daraus – abgebucht ist 3, verbraucht auch 3
	a := e.part(1)
	e.move(a, node, "reserve", 10, 7, map[string]any{"fault_id": fault})
	cn := e.move(a, node, "consume", 7, 7, map[string]any{"fault_id": fault, "qty": 3.0})
	_ = cn
	// Teil B: nur eine Reservierung – abgebucht 2, noch nichts verbraucht
	b := e.part(1)
	e.move(b, node, "reserve", 5, 3, map[string]any{"fault_id": fault})
	// Teil C: Abgang 4 und Storno – wirkt am Vorgang nicht mehr
	c := e.part(1)
	out := e.move(c, node, "out", 9, 5, map[string]any{"fault_id": fault})
	e.move(c, node, "storno", 5, 9, map[string]any{"fault_id": fault, "cancels_id": out, "reason": "Fehlbuchung"})
	// Teil D: Zählung am Vorgang ohne Wirkung (count nur aus einer Inventur – hier ein Abgang)
	d := e.part(1)
	e.move(d, node, "out", 4, 3, map[string]any{"fault_id": fault})

	type row struct{ effect, consumed float64 }
	get := func(part string) row {
		var r row
		if err := e.tx.QueryRow(e.ctx, `SELECT stock_effect::float8, consumed::float8 FROM stock_consumption WHERE ref_type = 'fault' AND ref_id = $1::uuid AND part_id = $2::uuid`, fault, part).Scan(&r.effect, &r.consumed); err != nil {
			t.Fatal(err)
		}
		return r
	}
	for name, c := range map[string]struct {
		part string
		want row
	}{"A": {a, row{3, 3}}, "B": {b, row{2, 0}}, "C": {c, row{0, 0}}, "D": {d, row{1, 1}}} {
		if got := get(c.part); got != c.want {
			t.Errorf("Teil %s: %+v, erwartet %+v", name, got, c.want)
		}
	}
}

func TestInventurBestandZumStichtag(t *testing.T) {
	e := newInvEnv(t)
	node := e.node("Regal", nil)
	part := e.part(0)
	e.dropBaseSeal() // Buchungen vom Jahresanfang
	d := func(s string) string { return s }
	e.move(part, node, "in", 0, 10, map[string]any{"created_at": d("2026-01-10 10:00+01"), "unit_price": 2.5, "price_source": "master"})
	e.move(part, node, "out", 10, 7, map[string]any{"created_at": d("2026-02-10 10:00+01")})
	lone := e.part(0)
	e.exec(`INSERT INTO spare_part_stock (part_id, storage_node_id, qty) VALUES ($1::uuid, $2::uuid, 3)`, lone, node)

	type r struct {
		qty, price float64
		hasPrice   bool
		noProof    bool
	}
	at := func(stichtag, part string) r {
		var qty float64
		var price *float64
		var np bool
		if err := e.tx.QueryRow(e.ctx, `SELECT qty::float8, unit_price::float8, no_proof FROM pdh_stock_at($1::timestamptz, ARRAY[$2::uuid]) WHERE part_id = $3::uuid`,
			stichtag, node, part).Scan(&qty, &price, &np); err != nil {
			t.Fatalf("pdh_stock_at(%s): %v", stichtag, err)
		}
		out := r{qty: qty, noProof: np}
		if price != nil {
			out.price, out.hasPrice = *price, true
		}
		return out
	}
	if got := at("2026-01-20 00:00+01", part); got != (r{10, 2.5, true, false}) {
		t.Errorf("nach dem Zugang: %+v", got)
	}
	if got := at("2026-02-20 00:00+01", part); got != (r{7, 2.5, true, false}) {
		t.Errorf("nach dem Abgang: %+v", got)
	}
	if got := at("2026-01-01 00:00+01", part); got != (r{0, 0, false, true}) {
		t.Errorf("vor der ersten Bewegung: %+v", got)
	}
	if got := at("2026-03-01 00:00+01", lone); got != (r{3, 0, false, true}) {
		t.Errorf("ohne Bewegung: %+v", got)
	}
}

func TestInventurGeschaeftsjahr(t *testing.T) {
	e := newInvEnv(t)
	e.exec(`DELETE FROM company_fiscal_calendar WHERE valid_from <> DATE '0001-01-01'`)
	type p struct{ label, start, end string }
	get := func(ts string) p {
		var out p
		if err := e.tx.QueryRow(e.ctx, `SELECT label, start_date::text, end_date::text FROM pdh_fiscal_period($1::timestamptz)`, ts).Scan(&out.label, &out.start, &out.end); err != nil {
			t.Fatal(err)
		}
		return out
	}
	if got := get("2026-12-09 12:00+01"); got != (p{"2026", "2026-01-01", "2026-12-31"}) {
		t.Errorf("Kalenderjahr: %+v", got)
	}
	// Silvester 23:30 UTC ist in Berlin schon Neujahr
	if got := get("2026-12-31 23:30+00"); got.label != "2027" {
		t.Errorf("Ortstag: %+v", got)
	}
	e.exec(`INSERT INTO company_fiscal_calendar (valid_from, start_month, start_day) VALUES ('2020-10-01', 10, 1)`)
	if got := get("2020-09-15 12:00+02"); got != (p{"2020R", "2020-01-01", "2020-09-30"}) {
		t.Errorf("Rumpfjahr: %+v", got)
	}
	if got := get("2020-10-15 12:00+02"); got != (p{"2020-21", "2020-10-01", "2021-09-30"}) {
		t.Errorf("abweichendes Jahr: %+v", got)
	}
	if got := get("2026-12-09 12:00+01"); got != (p{"2026-27", "2026-10-01", "2027-09-30"}) {
		t.Errorf("abweichendes Jahr heute: %+v", got)
	}
	e.exec(`INSERT INTO company_fiscal_calendar (valid_from, start_month, start_day) VALUES ('2027-07-01', 7, 1)`)
	if got := get("2027-03-01 12:00+01"); got != (p{"2026R", "2026-10-01", "2027-06-30"}) {
		t.Errorf("Rumpfjahr vor Umstellung: %+v", got)
	}
	if got := get("2027-08-01 12:00+02"); got != (p{"2027-28", "2027-07-01", "2028-06-30"}) {
		t.Errorf("nach Umstellung: %+v", got)
	}
	e.refused("violates check constraint", `INSERT INTO company_fiscal_calendar (valid_from, start_month, start_day) VALUES ('2030-01-01', 1, 29)`)
}

func TestInventurSiegel(t *testing.T) {
	e := newInvEnv(t)
	var super bool
	if err := e.tx.QueryRow(e.ctx, `SELECT rolsuper FROM pg_roles WHERE rolname = current_user`).Scan(&super); err != nil {
		t.Fatal(err)
	}
	node := e.node("Regal", nil)
	part := e.part(1)
	// Die Testdaten liegen in 2001, also vor dem Ur-Siegel der Datenbank: es ersetzt diese Transaktion
	e.dropBaseSeal()
	m := e.move(part, node, "in", 0, 5, map[string]any{"created_at": "2001-03-04 10:00+01", "unit_price": 1.5, "price_source": "master", "reference": "Test \\N\x1f\n"})
	hash := func() string {
		return e.str(`SELECT row_count || ':' || encode(hash, 'hex') FROM pdh_ledger_hash('2001-03-04 00:00+01', '2001-03-05 00:00+01', NULL)`)
	}
	h1 := hash()
	if !strings.HasPrefix(h1, "1:") {
		t.Fatalf("Zeilen: %s", h1)
	}
	for _, tz := range []string{"UTC", "America/New_York", "Europe/Berlin", "Asia/Tokyo"} {
		e.exec(`SET LOCAL TIME ZONE '` + tz + `'`)
		if h := hash(); h != h1 {
			t.Fatalf("Prüfsumme in %s anders: %s statt %s", tz, h, h1)
		}
	}
	e.exec(`SET LOCAL TIME ZONE 'UTC'`)
	if super { // Eingriff mit abgeschalteten Auslösern wird erkannt
		e.exec(`SET LOCAL session_replication_role = replica`)
		e.exec(`UPDATE stock_movements SET qty = qty + 1 WHERE id = $1::uuid`, m)
		e.exec(`SET LOCAL session_replication_role = origin`)
		if h := hash(); h == h1 {
			t.Fatal("Eingriff nicht erkannt")
		}
	}
	// Kette: anderer Vorgänger = anderer Wert
	if a, b := e.str(`SELECT encode(hash,'hex') FROM pdh_ledger_hash('2001-03-04 00:00+01', '2001-03-05 00:00+01', NULL)`),
		e.str(`SELECT encode(hash,'hex') FROM pdh_ledger_hash('2001-03-04 00:00+01', '2001-03-05 00:00+01', '\x00'::bytea)`); a == b {
		t.Fatal("prev_hash geht nicht in die Prüfsumme ein")
	}

	// versiegelter Tag: nichts mehr einfügen; das Ur-Siegel sperrt alles bis zu seinem Tag
	e.exec(`INSERT INTO ledger_seals (day, kind, rows, hash) VALUES ('2001-03-10', 'day', 0, '\x00')`)
	e.refused("bereits versiegelt", `INSERT INTO stock_movements (part_id, type, qty, qty_before, qty_after, created_by, storage_node_id, created_at)
		VALUES ($1::uuid, 'in', 1, 5, 6, $2::uuid, $3::uuid, '2001-03-10 12:00+01')`, part, e.user, node)
	e.move(part, node, "in", 5, 6, map[string]any{"created_at": "2001-03-11 12:00+01"})
	e.exec(`INSERT INTO ledger_seals (day, kind, rows, hash) VALUES ('2001-04-01', 'base', 0, '\x00')`)
	for _, ts := range []string{"2001-04-01 12:00+02", "2001-03-20 12:00+01"} {
		e.refused("bereits versiegelt", `INSERT INTO stock_movements (part_id, type, qty, qty_before, qty_after, created_by, storage_node_id, created_at)
			VALUES ($1::uuid, 'in', 1, 6, 7, $2::uuid, $3::uuid, $4::timestamptz)`, part, e.user, node, ts)
	}
	e.move(part, node, "in", 6, 7, map[string]any{"created_at": "2001-04-02 12:00+02"})
	e.refused("festgeschrieben", `UPDATE ledger_seals SET rows = 5 WHERE day = '2001-03-10'`)
	e.refused("festgeschrieben", `DELETE FROM ledger_seals WHERE day = '2001-03-10'`)
	e.exec(`INSERT INTO ledger_seal_events (kind, message) VALUES ('restore', 'Sicherung wiederhergestellt')`)
	e.refused("festgeschrieben", `UPDATE ledger_seal_events SET message = 'x'`)

	// Ur-Siegel aus der Migration vorhanden
	if n := e.num(`SELECT count(*)::float8 FROM ledger_seals WHERE kind = 'base' AND day < pdh_local_day(now())`); n < 1 {
		t.Fatal("Ur-Siegel fehlt")
	}
}

func TestInventurAnhaenge(t *testing.T) {
	e := newInvEnv(t)
	sess := e.session(e.node("Regal", nil))
	ins := func(kind string) string {
		return e.str(`INSERT INTO attachments (ref_type, ref_id, filename, filepath, mimetype, size_bytes, created_by, doc_kind)
			VALUES ('stocktake', $1::uuid, 'p.pdf', '/x/p.pdf', 'application/pdf', 10, $2::uuid, $3) RETURNING id::text`, sess, e.user, kind)
	}
	prot := ins("stocktake_protocol")
	e.refused("Protokolle und Scans", `DELETE FROM attachments WHERE id = $1::uuid`, prot)
	e.refused("Protokolle und Scans", `UPDATE attachments SET filepath = '/y' WHERE id = $1::uuid`, prot)
	e.refused("Protokolle und Scans", `UPDATE attachments SET doc_kind = 'protocol' WHERE id = $1::uuid`, prot)
	e.refused("Protokolle und Scans", `UPDATE attachments SET ref_id = $2::uuid WHERE id = $1::uuid`, prot, e.user)
	e.exec(`UPDATE attachments SET caption = 'Beschriftung', drive_copied_at = now() WHERE id = $1::uuid`, prot)
	e.exec(`UPDATE attachments SET sha256 = repeat('a', 64) WHERE id = $1::uuid`, prot)
	e.refused("Protokolle und Scans", `UPDATE attachments SET sha256 = repeat('b', 64) WHERE id = $1::uuid`, prot)
	e.exec(`UPDATE attachments SET size_bytes = size_bytes WHERE id = $1::uuid`, ins("other_kind"))
	other := ins("protocol")
	e.exec(`DELETE FROM attachments WHERE id = $1::uuid`, other)
	e.exec(`DELETE FROM attachments WHERE id = $1::uuid`, e.str(`INSERT INTO attachments (ref_type, ref_id, filename, filepath, created_by) VALUES ('ticket', $1::uuid, 'a.jpg', '/a', $2::uuid) RETURNING id::text`, sess, e.user))

	// Der Zeitpunkt geht in die Prüfsumme ein; ein gewöhnlicher Anhang wird nicht nachträglich Nachweis
	e.refused("Protokolle und Scans", `UPDATE attachments SET created_at = created_at - interval '1 day' WHERE id = $1::uuid`, prot)
	e.refused("Protokolle und Scans", `UPDATE attachments SET doc_kind = 'stocktake_scan' WHERE id = $1::uuid`, ins("protocol"))
	e.refused("kann nicht geleert werden", `TRUNCATE attachments CASCADE`)

	// versiegelter Tag: kein neuer Nachweis, keine nachgetragene Prüfsumme; andere Anhänge wie bisher
	open := ins("stocktake_scan")
	e.exec(`INSERT INTO ledger_seals (day, kind, rows, hash) VALUES (pdh_local_day(now()), 'day', 0, '\x00')`)
	e.refused("bereits versiegelt", `INSERT INTO attachments (ref_type, ref_id, filename, filepath, created_by, doc_kind)
		VALUES ('stocktake', $1::uuid, 's.pdf', '/x/s.pdf', $2::uuid, 'stocktake_scan')`, sess, e.user)
	e.refused("bereits versiegelt", `UPDATE attachments SET sha256 = repeat('c', 64) WHERE id = $1::uuid`, open)
	e.exec(`UPDATE attachments SET caption = 'x' WHERE id = $1::uuid`, open)
	ins("protocol")
}

func TestInventurRecht(t *testing.T) {
	pool := invPool(t)
	ctx := context.Background()
	var label, cat string
	if err := pool.QueryRow(ctx, `SELECT label, category FROM permissions WHERE key = 'inventory.audit'`).Scan(&label, &cat); err != nil {
		t.Fatalf("Recht inventory.audit fehlt: %v", err)
	}
	if cat != "Lager" {
		t.Errorf("Kategorie %q", cat)
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM roles r WHERE r.key = 'admin'
		AND NOT EXISTS (SELECT 1 FROM role_permissions rp JOIN permissions p ON p.id = rp.permission_id WHERE rp.role_id = r.id AND p.key = 'inventory.audit')`).Scan(&n); err != nil || n != 0 {
		t.Errorf("Rolle admin ohne inventory.audit (%v, %d)", err, n)
	}
}

// Migration 282 lässt sich in einer Transaktion noch einmal ausführen, auch mit eingeschalteten
// Auslösern (Wiederherstellung älterer Sicherungen) – und ändert dabei nichts.
func TestInventurMigrationWiederholbar(t *testing.T) {
	pool := invPool(t)
	ctx := context.Background()
	sqlText, err := os.ReadFile(filepath.Join(migrationsDir, "282_inventur_nachweis.up.sql"))
	if err != nil {
		t.Fatal(err)
	}
	count := func(tx pgx.Tx) string {
		var s string
		if err := tx.QueryRow(ctx, `SELECT (SELECT count(*) FROM pg_trigger WHERE NOT tgisinternal AND tgname LIKE 'trg_pdh_%')
			|| '/' || (SELECT count(*) FROM inventory_session_events) || '/' || (SELECT count(*) FROM ledger_seals)
			|| '/' || (SELECT count(*) FROM role_permissions) || '/' || (SELECT count(*) FROM pg_proc WHERE proname = 'pdh_ensure_trigger')`).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // nie festschreiben
	before := count(tx)
	for run := 1; run <= 2; run++ {
		if _, err := tx.Exec(ctx, string(sqlText)); err != nil {
			t.Fatalf("Lauf %d: %v", run, err)
		}
		if after := count(tx); after != before {
			t.Fatalf("Lauf %d ändert den Bestand: %s statt %s", run, after, before)
		}
	}
	// Auslöser (Festschreibung) sind nach der Wiederholung noch an
	var off int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM pg_trigger WHERE tgname LIKE 'trg_pdh_frozen_%' AND tgenabled <> 'O'`).Scan(&off); err != nil || off != 0 {
		t.Fatalf("abgeschaltete Festschreibungs-Auslöser: %d (%v)", off, err)
	}
}

var uuidRe = regexp.MustCompile(`^[0-9a-f-]{36}$`)

// Altdaten: eine Datenbank auf dem Stand von Migration 270 mit offener, gebuchter und
// abgebrochener Inventur bekommt Nummern, Zähleinträge, Bereichsorte, Verlauf und Ur-Siegel.
func TestInventurMigrationAltdaten(t *testing.T) {
	dsn := os.Getenv("PDH_TEST_DSN")
	if dsn == "" {
		t.Skip("PDH_TEST_DSN nicht gesetzt")
	}
	ctx := context.Background()
	admin, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	dbName := "pdh_mig_inv_" + strings.ReplaceAll(time.Now().Format("150405.000000"), ".", "")
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+dbName); err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + dbName
	pool, err := pgxpool.New(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		pool.Close()
		_, _ = admin.Exec(context.Background(), "DROP DATABASE IF EXISTS "+dbName+" WITH (FORCE)")
	}()

	dir := t.TempDir()
	copyUpTo := func(max int) {
		entries, err := os.ReadDir(migrationsDir)
		if err != nil {
			t.Fatal(err)
		}
		for _, en := range entries {
			num, _, _ := strings.Cut(en.Name(), "_")
			v, err := strconv.Atoi(num)
			if !strings.HasSuffix(en.Name(), ".up.sql") || err != nil || v > max {
				continue
			}
			in, err := os.Open(filepath.Join(migrationsDir, en.Name()))
			if err != nil {
				t.Fatal(err)
			}
			out, err := os.Create(filepath.Join(dir, en.Name()))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := io.Copy(out, in); err != nil {
				t.Fatal(err)
			}
			in.Close()
			out.Close()
		}
	}
	copyUpTo(270)
	if err := RunMigrations(ctx, pool, dir); err != nil {
		t.Fatal(err)
	}

	str := func(q string, args ...any) string {
		t.Helper()
		var s string
		if err := pool.QueryRow(ctx, q, args...).Scan(&s); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		return s
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	user := str(`INSERT INTO users (username, email, password_hash, first_name, last_name) VALUES ('alt', 'alt@x', 'x', 'A', 'B') RETURNING id::text`)
	halle := str(`INSERT INTO storage_nodes (name, type, created_by) VALUES ('Halle', 'lagerort', $1::uuid) RETURNING id::text`, user)
	r1 := str(`INSERT INTO storage_nodes (name, type, created_by, parent_id) VALUES ('Regal 1', 'regal', $1::uuid, $2::uuid) RETURNING id::text`, user, halle)
	r2 := str(`INSERT INTO storage_nodes (name, type, created_by, parent_id) VALUES ('Regal 2', 'regal', $1::uuid, $2::uuid) RETURNING id::text`, user, halle)
	p1 := str(`INSERT INTO spare_parts (part_number, name, created_by, price) VALUES ('A-1', 'Teil 1', $1::uuid, 2) RETURNING id::text`, user)
	p2 := str(`INSERT INTO spare_parts (part_number, name, created_by, price) VALUES ('A-2', 'Teil 2', $1::uuid, 0) RETURNING id::text`, user)
	exec(`INSERT INTO spare_part_stock (part_id, storage_node_id, qty) VALUES ($1::uuid, $2::uuid, 4)`, p1, r1)

	// S1 gebucht (Frühjahr), S2 abgebrochen, S3 offen über die ganze Halle
	s1 := str(`INSERT INTO inventory_sessions (from_node_id, to_node_id, status, created_by, created_at, booked_by, booked_at)
		VALUES ($1::uuid, $1::uuid, 'booked', $2::uuid, '2026-03-01 08:00+01', $2::uuid, '2026-03-02 10:00+01') RETURNING id::text`, r1, user)
	i1 := str(`INSERT INTO inventory_session_items (session_id, storage_node_id, part_id, expected_qty, counted_qty, counted_by, counted_at)
		VALUES ($1::uuid, $2::uuid, $3::uuid, 5, 4, $4::uuid, '2026-03-01 09:00+01') RETURNING id::text`, s1, r1, p1, user)
	exec(`INSERT INTO stock_movements (part_id, type, qty, qty_before, qty_after, reference, created_by, created_at, storage_node_id)
		VALUES ($1::uuid, 'inventory', 4, 5, 4, 'Inventur ' || left($2::text, 8), $3::uuid, '2026-03-02 10:00+01', $4::uuid)`, p1, s1, user, r1)
	s2 := str(`INSERT INTO inventory_sessions (from_node_id, to_node_id, status, created_by, created_at, booked_by, booked_at)
		VALUES ($1::uuid, $1::uuid, 'cancelled', $2::uuid, '2026-04-01 08:00+02', $2::uuid, '2026-04-02 10:00+02') RETURNING id::text`, r2, user)
	exec(`INSERT INTO inventory_session_items (session_id, storage_node_id) VALUES ($1::uuid, $2::uuid)`, s2, r2)
	s3 := str(`INSERT INTO inventory_sessions (from_node_id, to_node_id, status, created_by, created_at)
		VALUES ($1::uuid, $1::uuid, 'open', $2::uuid, '2026-11-20 08:00+01') RETURNING id::text`, halle, user)
	exec(`INSERT INTO inventory_session_items (session_id, storage_node_id, part_id, expected_qty) VALUES ($1::uuid, $2::uuid, $3::uuid, 4)`, s3, r1, p1)
	// nach dem Anlegen von S3 wurde im Ort Regal 2 (ohne Zeile) gebucht
	exec(`INSERT INTO stock_movements (part_id, type, qty, qty_before, qty_after, created_by, created_at, storage_node_id)
		VALUES ($1::uuid, 'in', 2, 0, 2, $2::uuid, '2026-11-21 08:00+01', $3::uuid)`, p2, user, r2)

	copyUpTo(282)
	if err := RunMigrations(ctx, pool, dir); err != nil {
		t.Fatal(err)
	}

	for want, id := range map[string]string{"INV-2026-0001": s1, "INV-2026-0002": s2, "INV-2026-0003": s3} {
		if got := str(`SELECT number FROM inventory_sessions WHERE id = $1::uuid`, id); got != want {
			t.Errorf("Nummer %q, erwartet %q", got, want)
		}
	}
	if got := str(`SELECT last::text FROM inventory_number_counters WHERE fiscal_year = '2026'`); got != "3" {
		t.Errorf("Zähler %s", got)
	}
	if got := str(`SELECT fiscal_year_end::text FROM inventory_sessions WHERE id = $1::uuid`, s1); got != "2026-12-31" {
		t.Errorf("Ende Geschäftsjahr %s", got)
	}
	// Abbruch: Person und Zeit aus booked_*, Grund „ohne Grund“
	if got := str(`SELECT (cancelled_by = booked_by AND cancelled_at = booked_at)::text || ':' || cancel_reason FROM inventory_sessions WHERE id = $1::uuid`, s2); !strings.HasPrefix(got, "true:") || !strings.Contains(got, "ohne Grund") {
		t.Errorf("Abbruch: %s", got)
	}
	if got := str(`SELECT root_node_id::text FROM inventory_sessions WHERE id = $1::uuid`, s1); got != r1 {
		t.Errorf("root_node_id %s", got)
	}
	if got := str(`SELECT COALESCE(root_node_id::text, 'leer') FROM inventory_sessions WHERE id = $1::uuid`, s3); got != halle {
		t.Errorf("root_node_id offene Inventur %s", got)
	}
	// Zähleintrag aus der gezählten Zeile
	if got := str(`SELECT source || ':' || counted_qty::text || ':' || (counted_by = $2::uuid)::text FROM inventory_count_entries WHERE item_id = $1::uuid`, i1, user); got != "legacy:4.000:true" {
		t.Errorf("Zähleintrag %s", got)
	}
	if got := str(`SELECT count(*)::text FROM inventory_count_entries`); got != "1" {
		t.Errorf("Zähleinträge: %s", got)
	}
	// Bewegung der alten Inventur der Inventur zugeordnet
	if got := str(`SELECT stocktake_id::text FROM stock_movements WHERE reference LIKE 'Inventur %'`); got != s1 {
		t.Errorf("stocktake_id %s", got)
	}
	// zuletzt gezählt
	if got := str(`SELECT last_counted_session_id::text FROM spare_part_stock WHERE part_id = $1::uuid AND storage_node_id = $2::uuid`, p1, r1); got != s1 {
		t.Errorf("zuletzt gezählt %s", got)
	}
	// Bereich der offenen Inventur: Halle und beide Regale; die gebuchte: der Ort ihrer Zeile
	if got := str(`SELECT count(*)::text FROM inventory_session_nodes WHERE session_id = $1::uuid`, s3); got != "3" {
		t.Errorf("Bereichsorte offen: %s", got)
	}
	if got := str(`SELECT node_id::text FROM inventory_session_nodes WHERE session_id = $1::uuid`, s1); got != r1 {
		t.Errorf("Bereichsorte gebucht: %s", got)
	}
	// Verlauf
	if got := str(`SELECT string_agg(kind, ',' ORDER BY kind) FROM inventory_session_events WHERE session_id = $1::uuid`, s1); got != "booked,created,numbered_late" {
		t.Errorf("Ereignisse s1: %s", got)
	}
	if got := str(`SELECT string_agg(kind, ',' ORDER BY kind) FROM inventory_session_events WHERE session_id = $1::uuid`, s2); got != "cancelled,created,numbered_late" {
		t.Errorf("Ereignisse s2: %s", got)
	}
	if got := str(`SELECT string_agg(kind, ',' ORDER BY kind) FROM inventory_session_events WHERE session_id = $1::uuid`, s3); got != "created,numbered_late,range_recalculated" {
		t.Errorf("Ereignisse s3: %s", got)
	}
	if got := str(`SELECT details -> 'nodes_with_bookings' ->> 0 FROM inventory_session_events WHERE session_id = $1::uuid AND kind = 'range_recalculated'`, s3); got != r2 {
		t.Errorf("Ort mit Buchungen: %s", got)
	}
	// Ur-Siegel stimmt mit einer Neuberechnung überein
	got := str(`SELECT s.rows::text || ':' || (encode(s.hash, 'hex') = encode(h.hash, 'hex'))::text
		FROM ledger_seals s, LATERAL pdh_ledger_hash('-infinity', pdh_local_day_start(s.day + 1), NULL) h WHERE s.kind = 'base'`)
	if !strings.HasSuffix(got, ":true") || strings.HasPrefix(got, "0:") {
		t.Errorf("Ur-Siegel: %s", got)
	}
	// festgeschrieben: gebuchte Inventur und ihre Bewegung
	if _, err := pool.Exec(ctx, `UPDATE stock_movements SET qty = 1 WHERE reference LIKE 'Inventur %'`); err == nil || !strings.Contains(err.Error(), "festgeschrieben") {
		t.Errorf("Bewegung änderbar: %v", err)
	}
	// Recht inventory.audit: Rollen mit inventory.correct haben es auch
	if got := str(`SELECT count(*)::text FROM role_permissions rp JOIN permissions o ON o.id = rp.permission_id AND o.key = 'inventory.correct'
		WHERE NOT EXISTS (SELECT 1 FROM role_permissions x JOIN permissions p ON p.id = x.permission_id AND p.key = 'inventory.audit'
		                   WHERE x.role_id = rp.role_id AND x.department_id IS NOT DISTINCT FROM rp.department_id)`); got != "0" {
		t.Errorf("Rollen mit inventory.correct ohne inventory.audit: %s", got)
	}
	_ = uuidRe
}

// Ab der 10000. Inventur eines Jahres bleibt die Nummer vollständig (lpad kürzt längere Werte).
func TestInventurNummerUeber9999(t *testing.T) {
	e := newInvEnv(t)
	node := e.node("Regal", nil)
	got := e.str(`INSERT INTO inventory_sessions (from_node_id, to_node_id, status, created_by, fiscal_year, seq)
		VALUES ($1::uuid, $1::uuid, 'open', $2::uuid, '1999', 12345) RETURNING number`, node, e.user)
	if got != "INV-1999-12345" {
		t.Fatalf("Nummer %q, erwartet INV-1999-12345", got)
	}
}
