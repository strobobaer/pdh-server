// Endgültiges Löschen eines Wartungsauftrags: Zeiten und Terminal-Arbeit hängen ohne Fremdschlüssel an ihm und
// zeigten danach ins Leere (wie bei Aufgaben, tasks/delete.go). Sperrreihenfolge: Plan → Auftrag → Zeilen.
package maintenance

import (
	"context"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/timecheck"
	"pdh/internal/modules/attachments"
	"pdh/pkg/database"
)

var (
	ErrTimeBooked = &database.Refusal{Msg: "Auf den Wartungsauftrag ist Zeit gebucht – er wird nicht gelöscht. Erst die Zeitbuchungen entfernen und bei Bedarf neu buchen."}
	ErrWorkOpen   = &database.Refusal{Msg: "Zu dem Wartungsauftrag läuft noch Arbeit (am Terminal oder ein nicht unterbrochener Rundgang) oder eine vergessene Buchung ist offen. Erst beenden oder nachtragen."}
	ErrDeleteBusy = &database.Refusal{Msg: "Gerade wird gebucht – bitte erneut versuchen"}
)

// timesOf, workOf: was das Löschen des Auftrags <id> sperrt – Zeitbuchungen sowie Arbeit vom Terminal ohne
// Zeitbuchung (läuft noch oder vergessen) und offene Abschnitte (sessions.go): Ihre Zeit ist noch nicht gebucht.
func timesOf(id string) string {
	return `EXISTS (SELECT 1 FROM time_entries te WHERE te.ref_type::text = 'maintenance' AND te.ref_id = ` + id + `)`
}

func workOf(id string) string {
	return `(EXISTS (SELECT 1 FROM work_sessions ws WHERE ws.ref_type = 'maintenance' AND ws.ref_id = ` + id + ` AND ws.time_entry_id IS NULL)
		OR EXISTS (SELECT 1 FROM maintenance_task_sessions ms WHERE ms.task_id = ` + id + ` AND ms.ended_at IS NULL))`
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
	if err := LockRow(ctx, tx, id); err != nil {
		return err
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

// LockRow sperrt Plan und Auftrag (in dieser Reihenfolge) bis zum Ende von tx.
func LockRow(ctx context.Context, tx pgx.Tx, id string) error {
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
	return nil
}

// RemoveKeepTimes löscht den Auftrag samt Anhängen (auch Fotos an Prüfpunkten) und Protokollentwürfen, obwohl Zeit darauf
// gebucht ist – nur für „IT-Assets samt Vorgängen löschen“ (core/itdelete): Dort sind die Zeiten vorher vermerkt
// (timecheck.MarkGone), alles gesperrt und Lagerbuchungen, Pläne und freigegebene Protokolle ausgeschlossen. Offene Arbeit
// hält den Auftrag weiter fest. Alle anderen Wege nehmen DeleteTask.
func RemoveKeepTimes(ctx context.Context, tx pgx.Tx, id string) (attachments.Removed, error) {
	var times, work bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM time_entries WHERE ref_type::text = 'maintenance' AND ref_id = $1::uuid AND gone_label IS NULL), `+
		workOf("$1::uuid"), id).Scan(&times, &work); err != nil {
		return nil, err
	}
	switch {
	case times:
		return nil, ErrTimeBooked
	case work:
		return nil, ErrWorkOpen
	}
	rows, err := tx.Query(ctx, `SELECT id::text FROM maintenance_task_steps WHERE task_id = $1::uuid`, id)
	if err != nil {
		return nil, err
	}
	steps, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	removed, err := attachments.DeleteRecordRows(ctx, tx, "maintenance_task", id)
	if err != nil {
		return nil, err
	}
	for _, s := range steps {
		more, err := attachments.DeleteRecordRows(ctx, tx, RefChecklistResultImage, s)
		if err != nil {
			return nil, err
		}
		removed = append(removed, more...)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM protocols WHERE task_id = $1::uuid AND state = 'draft'`, id); err != nil {
		return nil, err
	}
	_, err = tx.Exec(ctx, `DELETE FROM maintenance_tasks WHERE id = $1::uuid`, id)
	return removed, err
}
