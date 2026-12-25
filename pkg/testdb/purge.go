// Package testdb enthält Hilfen für Tests gegen die Labor-Datenbank.
//
// Seit Migration 282 sind Lagerbuchungen und Inventuren festgeschrieben: Löschen und Ändern
// scheitert mit „festgeschrieben“. Tests, die ihre Testdaten wieder aufräumen müssen, tun das
// ausschließlich über PurgeStock (nie mit eigenem DELETE auf diese Tabellen – das prüft
// TestNoFrozenStockSQLOutsideHelper). Nie gegen eine Produktions-Datenbank verwenden.
package testdb

import (
	"context"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
)

// Beginner ist ein Verbindungspool oder eine einzelne Verbindung (pgxpool.Pool, pgx.Conn).
type Beginner interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}

// Scope beschreibt, was aufgeräumt wird. Alle Listen enthalten Kennungen (UUID als Text);
// leere Listen sind ohne Wirkung. Gelöscht werden Lagerbuchungen, die zu irgendeinem
// Kriterium passen, samt allem, was an ihnen hängt (Stornos, Umbuchungs-Gegenseite,
// Nachweise, Umhänge-Protokoll, Buchungen aus Inventuren), und die genannten Inventuren
// samt Zeilen, Zählungen, Bestätigungen, Ereignissen und Bereichen.
type Scope struct {
	Parts          []string // Buchungen dieser Teile
	PartsCreatedBy string   // Buchungen aller Teile, die diese Person angelegt hat
	Nodes          []string // Buchungen an diesen Lagerorten; Inventuren über diesen Orten
	Faults         []string // Buchungen an diesen Störungen
	Tickets        []string // ... Tickets
	Tasks          []string // ... Aufgaben
	MaintTasks     []string // ... Wartungsaufträgen
	Infra          []string // ... Anlagen
	Movements      []string // genau diese Buchungen
	Sessions       []string // genau diese Inventuren
	SessionNodes   []string // Buchungen an den Lagerorten der Zeilen dieser Inventuren (die Inventuren selbst nicht)
	SessionsBy     string   // alle Inventuren dieser Person (created_by)
	SealedDays     []string // Siegel dieser Tage (JJJJ-MM-TT; nur Tage in der Vergangenheit verwenden)
}

// PurgeStock räumt in EINER Transaktion mit abgeschalteten Auslösern (session_replication_role =
// replica, braucht ein Konto mit entsprechendem Recht) auf. Fehler werden zurückgegeben; der
// Aufruf in t.Cleanup darf sie bewusst ignorieren.
func PurgeStock(ctx context.Context, db Beginner, sc Scope) error {
	tx, err := db.Begin(ctx)
	if err != nil {
		return err
	}
	if err := PurgeStockTx(ctx, tx, sc); err != nil {
		_ = tx.Rollback(ctx)
		return err
	}
	return tx.Commit(ctx)
}

// PurgeStockTx wie PurgeStock, aber in einer vorhandenen Transaktion. Setzt
// session_replication_role bis zum Ende der Transaktion zurück auf „origin“ (SET LOCAL).
func PurgeStockTx(ctx context.Context, tx pgx.Tx, sc Scope) error {
	if _, err := tx.Exec(ctx, `SET LOCAL session_replication_role = replica`); err != nil {
		return fmt.Errorf("Auslöser nicht abschaltbar: %w", err)
	}
	defer func() { _, _ = tx.Exec(ctx, `SET LOCAL session_replication_role = origin`) }()

	// 1. Inventuren bestimmen
	sess, err := ids(ctx, tx, `
SELECT id::text FROM inventory_sessions
 WHERE id = ANY($1::uuid[])
    OR ($2 <> '' AND created_by = NULLIF($2,'')::uuid)
    OR from_node_id = ANY($3::uuid[]) OR to_node_id = ANY($3::uuid[]) OR root_node_id = ANY($3::uuid[])
    OR id IN (SELECT session_id FROM inventory_session_items WHERE storage_node_id = ANY($3::uuid[]))
    OR id IN (SELECT session_id FROM inventory_session_nodes WHERE node_id = ANY($3::uuid[]))`,
		u(sc.Sessions), sc.SessionsBy, u(sc.Nodes))
	if err != nil {
		return err
	}

	// 2. Buchungen bestimmen, dann abschließen (Stornos, Umbuchungs-Gegenseite)
	mv, err := ids(ctx, tx, `
SELECT id::text FROM stock_movements
 WHERE id = ANY($1::uuid[])
    OR part_id = ANY($2::uuid[])
    OR ($3 <> '' AND part_id IN (SELECT id FROM spare_parts WHERE created_by = NULLIF($3,'')::uuid))
    OR storage_node_id = ANY($4::uuid[])
    OR fault_id = ANY($5::uuid[]) OR ticket_id = ANY($6::uuid[]) OR task_id = ANY($7::uuid[])
    OR maintenance_task_id = ANY($8::uuid[]) OR infrastructure_id = ANY($9::uuid[])
    OR stocktake_id = ANY($10::uuid[])
    OR storage_node_id IN (SELECT storage_node_id FROM inventory_session_items WHERE session_id = ANY($11::uuid[]))`,
		u(sc.Movements), u(sc.Parts), sc.PartsCreatedBy, u(sc.Nodes), u(sc.Faults), u(sc.Tickets),
		u(sc.Tasks), u(sc.MaintTasks), u(sc.Infra), u(sess), u(sc.SessionNodes))
	if err != nil {
		return err
	}
	for i := 0; i < 20 && len(mv) > 0; i++ {
		more, err := ids(ctx, tx, `
SELECT id::text FROM stock_movements
 WHERE id <> ALL($1::uuid[])
   AND (cancels_id = ANY($1::uuid[])
        OR transfer_id IN (SELECT transfer_id FROM stock_movements WHERE id = ANY($1::uuid[]) AND transfer_id IS NOT NULL))`, mv)
		if err != nil {
			return err
		}
		if len(more) == 0 {
			break
		}
		mv = append(mv, more...)
	}

	// 3. Löschen in fester Reihenfolge
	steps := []struct {
		sql  string
		args []any
	}{
		{`DELETE FROM bm_issues WHERE movement_id = ANY($1::uuid[]) OR loss_of = ANY($1::uuid[]) OR storno_movement_id = ANY($1::uuid[])`, []any{u(mv)}},
		{`DELETE FROM stock_movement_relinks WHERE movement_id = ANY($1::uuid[])`, []any{u(mv)}},
		{`DELETE FROM stock_movements WHERE id = ANY($1::uuid[])`, []any{u(mv)}},
		{`UPDATE spare_part_stock SET last_counted_session_id = NULL WHERE last_counted_session_id = ANY($1::uuid[])`, []any{u(sess)}},
		{`DELETE FROM attachments WHERE ref_type = 'stocktake' AND ref_id = ANY($1::uuid[])`, []any{u(sess)}},
		{`DELETE FROM inventory_count_entries WHERE session_id = ANY($1::uuid[])`, []any{u(sess)}},
		{`DELETE FROM inventory_confirmations WHERE session_id = ANY($1::uuid[])`, []any{u(sess)}},
		{`DELETE FROM inventory_session_events WHERE session_id = ANY($1::uuid[])`, []any{u(sess)}},
		{`DELETE FROM inventory_session_nodes WHERE session_id = ANY($1::uuid[])`, []any{u(sess)}},
		{`DELETE FROM inventory_session_items WHERE session_id = ANY($1::uuid[])`, []any{u(sess)}},
		{`DELETE FROM inventory_sessions WHERE id = ANY($1::uuid[])`, []any{u(sess)}},
	}
	if len(sc.SealedDays) > 0 {
		steps = append(steps,
			struct {
				sql  string
				args []any
			}{`DELETE FROM ledger_seals WHERE kind = 'day' AND day = ANY($1::date[])`, []any{sc.SealedDays}})
	}
	for _, s := range steps {
		if _, err := tx.Exec(ctx, s.sql, s.args...); err != nil {
			return fmt.Errorf("%s: %w", firstWords(s.sql), err)
		}
	}
	return nil
}

func ids(ctx context.Context, tx pgx.Tx, q string, args ...any) ([]string, error) {
	rows, err := tx.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// u macht aus nil eine leere Liste (pgx schickt nil sonst als NULL – ANY(NULL) trifft nichts,
// aber ALL(NULL) wäre wahr).
func u(l []string) []string {
	if l == nil {
		return []string{}
	}
	return l
}

func firstWords(s string) string {
	f := strings.Fields(s)
	if len(f) > 4 {
		f = f[:4]
	}
	return strings.Join(f, " ")
}

// Replica führt fn in einer Transaktion mit abgeschalteten Auslösern aus. Nur für Testdaten,
// die es im Betrieb nicht geben kann: rückdatierte Bewegungen (auch vor dem Ur-Siegel) und
// Änderungen an festgeschriebenen Zeilen.
func Replica(ctx context.Context, db Beginner, fn func(pgx.Tx) error) error {
	tx, err := db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if _, err := tx.Exec(ctx, `SET LOCAL session_replication_role = replica`); err != nil {
		return fmt.Errorf("Auslöser nicht abschaltbar: %w", err)
	}
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// ExecFrozen ist Replica für eine einzelne Anweisung (z. B. Testdaten an festgeschriebenen
// Zeilen entfernen oder zurückdatieren).
func ExecFrozen(ctx context.Context, db Beginner, q string, args ...any) error {
	return Replica(ctx, db, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, q, args...)
		return err
	})
}

// recordTables: Vorgangstabelle -> Spalte an stock_movements, Tabelle der Reservierungen, Spalte dort.
var recordTables = map[string][3]string{
	"faults":            {"fault_id", "fault_pending_parts", "fault_id"},
	"tickets":           {"ticket_id", "ticket_pending_parts", "ticket_id"},
	"tasks":             {"task_id", "task_pending_parts", "task_id"},
	"maintenance_tasks": {"maintenance_task_id", "maintenance_task_pending_parts", "task_id"},
}

// DropRecord löscht einen Vorgang (faults, tickets, tasks, maintenance_tasks) samt seiner
// Reservierungen (die Rückbuchung läuft normal über den Auslöser, mit dem Vermerk „Vorgang gelöscht“) und löst die Lagerbuchungen
// von ihm ab. Produktiv gibt es das nicht mehr: Vorgänge mit Buchungen werden verworfen und
// archiviert (Inventur Paket A, F5). Nur für Tests, die „der Vorgang ist weg“ nachstellen.
func DropRecord(ctx context.Context, db Beginner, table, id string) error {
	t, ok := recordTables[table]
	if !ok {
		return fmt.Errorf("unbekannte Vorgangstabelle %q", table)
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SET LOCAL session_replication_role = replica`); err != nil {
		return fmt.Errorf("Auslöser nicht abschaltbar: %w", err)
	}
	if _, err := tx.Exec(ctx, fmt.Sprintf(`UPDATE stock_movements SET %s = NULL WHERE %s = $1::uuid`, t[0], t[0]), id); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `SET LOCAL session_replication_role = origin`); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, fmt.Sprintf(`DELETE FROM %s WHERE id = $1::uuid`, table), id); err != nil {
		return err
	}
	return tx.Commit(ctx)
}