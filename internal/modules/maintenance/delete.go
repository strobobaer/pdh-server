// Endgültiges Löschen eines Wartungsauftrags: Zeiten und Terminal-Arbeit hängen ohne Fremdschlüssel an ihm und
// zeigten danach ins Leere (wie bei Aufgaben, tasks/delete.go). Sperrreihenfolge: Plan → Auftrag → Zeilen.
package maintenance

import (
	"context"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/timecheck"
	"pdh/pkg/database"
)

var (
	ErrTimeBooked = &database.Refusal{Msg: "Auf den Wartungsauftrag ist Zeit gebucht – er wird nicht gelöscht. Erst die Zeitbuchungen umbuchen oder entfernen."}
	ErrWorkOpen   = &database.Refusal{Msg: "Zu dem Wartungsauftrag läuft noch Arbeit am Terminal oder eine vergessene Buchung ist offen. Erst beenden oder nachtragen."}
	ErrDeleteBusy = &database.Refusal{Msg: "Am Wartungsauftrag wird gerade gearbeitet oder gebucht – nichts gelöscht. Bitte noch einmal versuchen."}
)

// timesOf, workOf: was das Löschen des Auftrags <id> sperrt – Zeitbuchungen sowie Arbeit vom Terminal ohne
// Zeitbuchung (läuft noch oder vergessen).
func timesOf(id string) string {
	return `EXISTS (SELECT 1 FROM time_entries te WHERE te.ref_type::text = 'maintenance' AND te.ref_id = ` + id + `)`
}

func workOf(id string) string {
	return `EXISTS (SELECT 1 FROM work_sessions ws WHERE ws.ref_type = 'maintenance' AND ws.ref_id = ` + id + ` AND ws.time_entry_id IS NULL)`
}

// unbooked: Bedingung „auf den Auftrag mt ist nichts gebucht und nichts offen“.
var unbooked = `NOT ` + timesOf("mt.id") + ` AND NOT ` + workOf("mt.id")

func busyErr(err error) error {
	if timecheck.DeleteBusy(err) {
		return ErrDeleteBusy
	}
	return database.Refused(err)
}

// lockBookings sperrt bis zum Ende von tx die Tabellen ohne Fremdschlüssel (timecheck.LockForDelete).
func lockBookings(ctx context.Context, tx pgx.Tx) error {
	if _, err := tx.Exec(ctx, `SET LOCAL lock_timeout = '3s'`); err != nil {
		return err
	}
	if err := timecheck.LockForDelete(ctx, tx, "time_entries, work_sessions"); err != nil {
		return busyErr(err)
	}
	return nil
}

// lockTaskForDelete sperrt Plan, Auftrag und Buchungstabellen und lehnt ab, wenn etwas gebucht oder offen ist.
func lockTaskForDelete(ctx context.Context, tx pgx.Tx, id string) error {
	if !uuidRe.MatchString(id) {
		return ErrTaskNotFound
	}
	if _, err := tx.Exec(ctx, `SET LOCAL lock_timeout = '3s'`); err != nil {
		return err
	}
	var planID string
	if err := tx.QueryRow(ctx, `SELECT COALESCE(plan_id::text, '') FROM maintenance_tasks WHERE id = $1::uuid`, id).Scan(&planID); ignoreNoRows(err) != nil {
		return database.Refused(err)
	}
	if planID != "" {
		if err := lockPlan(ctx, tx, planID); err != nil {
			return busyErr(err)
		}
	}
	if err := LockTask(ctx, tx, id); err != nil {
		return busyErr(err)
	}
	if _, err := tx.Exec(ctx, `SELECT 1 FROM maintenance_tasks WHERE id = $1::uuid FOR UPDATE`, id); err != nil {
		return busyErr(err)
	}
	if err := lockBookings(ctx, tx); err != nil {
		return err
	}
	var times, work bool
	if err := tx.QueryRow(ctx, `SELECT `+timesOf("$1::uuid")+`, `+workOf("$1::uuid"), id).Scan(&times, &work); err != nil {
		return database.Refused(err)
	}
	switch {
	case times:
		return ErrTimeBooked
	case work:
		return ErrWorkOpen
	}
	return nil
}
