// Endgültiges Löschen einer Aufgabe: ein Kern für beide Wege (Schnittstelle, KI-Zugang).
package tasks

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/timecheck"
	"pdh/internal/modules/attachments"
)

// Zeiten und Terminal-Arbeit hängen ohne Fremdschlüssel an der Aufgabe: Nach dem Löschen zeigten sie ins Leere.
var (
	ErrTimeBooked = errors.New("Auf die Aufgabe ist Zeit gebucht – sie wird nicht gelöscht. Erst die Zeitbuchungen umbuchen oder entfernen.")
	ErrWorkOpen   = errors.New("Zu der Aufgabe läuft noch Arbeit am Terminal oder eine vergessene Buchung ist offen. Erst beenden oder nachtragen.")
)

// SQLTimes und SQLOpenWork zählen, was das Löschen sperrt ($1 = Aufgabe): Zeitbuchungen sowie Arbeit vom
// Terminal ohne Zeitbuchung (läuft noch oder vergessen).
const (
	SQLTimes    = `SELECT count(*) FROM time_entries WHERE ref_type::text = 'task' AND ref_id = $1::uuid`
	SQLOpenWork = `SELECT count(*) FROM work_sessions WHERE ref_type = 'task' AND ref_id = $1::uuid AND time_entry_id IS NULL`
)

// Blocker: warum eine Aufgabe mit so vielen Zeiten und offenen Arbeiten stehen bleibt (nil = nichts im Weg).
func Blocker(times, work int) error {
	switch {
	case times > 0:
		return ErrTimeBooked
	case work > 0:
		return ErrWorkOpen
	}
	return nil
}

// Blocked liest die Zählungen und wendet Blocker an.
func Blocked(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, id string) error {
	var times, work int
	if err := q.QueryRow(ctx, `SELECT (`+SQLTimes+`), (`+SQLOpenWork+`)`, id).Scan(&times, &work); err != nil {
		return err
	}
	return Blocker(times, work)
}

// LockForDelete sperrt bis zum Ende von tx die Aufgabe und die Tabellen ohne Fremdschlüssel
// (timecheck.LockForDelete).
func LockForDelete(ctx context.Context, tx pgx.Tx, id string) error {
	if _, err := tx.Exec(ctx, `SET LOCAL lock_timeout = '3s'`); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `SELECT 1 FROM tasks WHERE id = $1::uuid FOR UPDATE`, id); err != nil {
		return err
	}
	return timecheck.LockForDelete(ctx, tx, "time_entries, work_sessions, attachments")
}

// DeleteBusy: eine Sperre war nicht zu bekommen (es wird gerade gebucht) – nichts gelöscht.
func DeleteBusy(err error) bool { return timecheck.DeleteBusy(err) }

// RemoveKeepTimes löscht die Aufgabe samt Anhängen, obwohl Zeit darauf gebucht ist – nur für „IT-Assets samt Vorgängen
// löschen“ (core/itdelete): Dort sind die Zeiten vorher vermerkt (timecheck.MarkGone), Personen und Buchungstabellen gesperrt
// und Lagerbuchungen ausgeschlossen. Offene Arbeit hält die Aufgabe weiter fest. Alle anderen Wege nehmen DeleteIn.
func RemoveKeepTimes(ctx context.Context, tx pgx.Tx, id string) (attachments.Removed, error) {
	var unmarked, work int
	if err := tx.QueryRow(ctx, `SELECT (`+SQLTimes+` AND gone_label IS NULL), (`+SQLOpenWork+`)`, id).Scan(&unmarked, &work); err != nil {
		return nil, err
	}
	if err := Blocker(unmarked, work); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM tasks WHERE id = $1::uuid`, id); err != nil {
		return nil, err
	}
	return attachments.DeleteRecordRows(ctx, tx, "task", id)
}
