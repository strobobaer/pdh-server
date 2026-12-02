// Package archive: Archiv der Vorgänge (seit 0.82.102).
//
// Drei Zustände: offen – erledigt (abgeschlossen, noch nachzubearbeiten) –
// archiviert (archived_at gesetzt, schreibgeschützt). Der Tageslauf archiviert
// erledigte Einträge, deren Abschluss (bzw. letztes Zurückholen, unarchived_at)
// länger als die eingestellten Tage zurückliegt (app_settings archive_days_<art>,
// siehe pkg/appsettings). Das Paket kennt nur die Tabellen, keine Rechte.
package archive

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// Kind beschreibt eine Art, die archiviert wird.
//   - Key: Schlüssel der Art (wie ref_type in den Rechte- und Abteilungsprüfungen)
//   - Table: Tabelle
//   - HistoryRef: ref_type der Art in record_history
//   - DoneCond: SQL-Bedingung „erledigt“ (ohne Tabellen-Alias)
//   - ClosedExpr: SQL-Ausdruck für den Zeitpunkt des Abschlusses (ohne Alias)
type Kind struct {
	Key, Table, HistoryRef, DoneCond, ClosedExpr string
}

// Kinds: alle Arten, die archiviert werden, nach Schlüssel.
var Kinds = map[string]Kind{
	// Erledigt ohne resolved_at (z. B. „geschlossen“ ohne Abschlusszeit, Aufgabe verworfen über
	// tasks.Service.Discard): dann zählt die letzte Änderung – der Lauf selbst ändert updated_at nicht.
	"ticket": {Key: "ticket", Table: "tickets", HistoryRef: "ticket",
		DoneCond: `status::text IN ('resolved','closed')`, ClosedExpr: `COALESCE(resolved_at, updated_at)`},
	"fault": {Key: "fault", Table: "faults", HistoryRef: "fault",
		DoneCond: `status::text IN ('resolved','closed')`, ClosedExpr: `COALESCE(resolved_at, updated_at)`},
	"task": {Key: "task", Table: "tasks", HistoryRef: "task",
		DoneCond: `status::text IN ('resolved','closed')`, ClosedExpr: `COALESCE(resolved_at, updated_at)`},
	// wie das Wartungsarchiv (maintenance/archive.go, archiveClosedAt)
	"maintenance_task": {Key: "maintenance_task", Table: "maintenance_tasks", HistoryRef: "maintenance_task",
		DoneCond:   `status::text IN ('done','skipped')`,
		ClosedExpr: `COALESCE(completed_at, CASE WHEN status::text='skipped' THEN updated_at END, due_date)`},
	// Rüstzeiten samt Ordnung & Sauberkeit (kind = 'clean'): Ende gesetzt = erledigt (done/fault)
	"setup": {Key: "setup", Table: "setup_times", HistoryRef: "setup",
		DoneCond: `ended_at IS NOT NULL`, ClosedExpr: `ended_at`},
	"downtime": {Key: "downtime", Table: "downtimes", HistoryRef: "downtime",
		DoneCond: `ended_at IS NOT NULL`, ClosedExpr: `ended_at`},
}

// HistoryMessage: Verlaufstext des Tageslaufs.
const HistoryMessage = "Automatisch archiviert"

// BlockText: Sperrtext für jeden Schreibweg an einem archivierten Eintrag.
const BlockText = "Archiviert – zuerst aus dem Archiv zurückholen."

// ErrArchived: der Eintrag ist archiviert und damit schreibgeschützt (Text = BlockText).
var ErrArchived = errors.New(BlockText)

// KindOf: Art im Archiv zu einem Datensatz-Typ aus Pfaden, Zeitbuchungen,
// Anhängen oder dem Abgleich ("maintenance" → maintenance_task, "clean" → setup);
// ok = false, wenn die Art nicht archiviert wird.
func KindOf(refType string) (string, bool) {
	switch refType {
	case "maintenance", "maintenance_tasks":
		refType = "maintenance_task"
	case "clean":
		refType = "setup"
	case "tickets":
		refType = "ticket"
	case "faults":
		refType = "fault"
	case "tasks":
		refType = "task"
	}
	_, ok := Kinds[refType]
	return refType, ok
}

// Querier: was Archived zum Lesen braucht (*pgxpool.Pool, pgx.Tx, *pgx.Conn).
type Querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func kindOf(kind string) (Kind, error) {
	k, ok := Kinds[kind]
	if !ok {
		return Kind{}, fmt.Errorf("archiv: unbekannte art %q", kind)
	}
	return k, nil
}

// Archived meldet, ob der Eintrag archiviert ist. Gibt es ihn nicht, ist er nicht
// archiviert (false, nil) – der Schreibweg findet ihn dann ohnehin nicht. Unbekannte
// Art oder Datenbankfehler: Fehler.
func Archived(ctx context.Context, q Querier, kind, id string) (bool, error) {
	k, err := kindOf(kind)
	if err != nil {
		return false, err
	}
	var archived bool
	err = q.QueryRow(ctx, `SELECT archived_at IS NOT NULL FROM `+k.Table+` WHERE id = $1::uuid`, id).Scan(&archived)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return archived, nil
}

// ArchivedForUpdate wie Archived, sperrt die Zeile aber (FOR UPDATE, bis zum Ende der
// Transaktion): ein Schreibweg, der danach in derselben Transaktion ändert, kann nicht
// mehr vom Tageslauf überholt werden – Due wartet auf die Sperre.
func ArchivedForUpdate(ctx context.Context, q Querier, kind, id string) (bool, error) {
	k, err := kindOf(kind)
	if err != nil {
		return false, err
	}
	var archived bool
	err = q.QueryRow(ctx, `SELECT archived_at IS NOT NULL FROM `+k.Table+` WHERE id = $1::uuid FOR UPDATE`, id).Scan(&archived)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return archived, nil
}

// Due archiviert in tx alle erledigten, noch nicht archivierten Einträge der Art,
// deren Abschluss bzw. letztes Zurückholen (der spätere der beiden Zeitpunkte) mehr
// als days Tage vor now liegt: archived_at = now, archived_by = systemUser, je Eintrag
// ein Verlaufseintrag „Automatisch archiviert“. updated_at bleibt unverändert.
//
// Der Lauf ist still: für seine Dauer gilt in tx pdh.sync_silent = '1' (keine
// Änderungshinweise in record_change_queue); danach gilt wieder der vorige Wert.
// days <= 0 heißt „nie“ (0, nil). Ergebnis: Zahl der archivierten Einträge.
func Due(ctx context.Context, tx pgx.Tx, kind string, days int, now time.Time, systemUser string) (int, error) {
	k, err := kindOf(kind)
	if err != nil {
		return 0, err
	}
	if days <= 0 {
		return 0, nil
	}
	var prev string
	if err := tx.QueryRow(ctx, `SELECT COALESCE(current_setting('pdh.sync_silent', true), '')`).Scan(&prev); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(ctx, `SELECT set_config('pdh.sync_silent', '1', true)`); err != nil {
		return 0, err
	}
	tag, err := tx.Exec(ctx, `
		WITH upd AS (
			UPDATE `+k.Table+` SET archived_at = $1, archived_by = NULLIF($2, '')::uuid
			 WHERE `+k.DoneCond+`
			   AND archived_at IS NULL
			   AND GREATEST(`+k.ClosedExpr+`, unarchived_at) < $1::timestamptz - make_interval(days => $3)
			RETURNING id)
		INSERT INTO record_history (ref_type, ref_id, action, field_name, old_value, new_value, message, created_by, created_at)
		SELECT $4, id, 'archive', 'archived_at', '', $5, $6, NULLIF($2, '')::uuid, $1 FROM upd`,
		now, systemUser, days, k.HistoryRef, now.Format(time.RFC3339), HistoryMessage)
	if err != nil {
		return 0, err
	}
	if _, err := tx.Exec(ctx, `SELECT set_config('pdh.sync_silent', $1, true)`, prev); err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}
