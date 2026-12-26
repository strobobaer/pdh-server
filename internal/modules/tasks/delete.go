// Endgültiges Löschen einer Aufgabe: ein Kern für beide Wege (Schnittstelle, KI-Zugang).
package tasks

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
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

// lockWait: so lange wartet das Löschen auf laufende Buchungen.
const lockWait = 3 * time.Second

// LockForDelete sperrt bis zum Ende von tx die Aufgabe und die Tabellen ohne Fremdschlüssel: Was gerade
// schreibt, wird abgewartet (höchstens lockWait, sonst DeleteBusy) und von der Prüfung danach gesehen; wer auf
// das Löschen wartet, prüft nach dem Schreiben, ob es die Aufgabe noch gibt (timecheck.TargetGone).
// Die Tabellen werden nie in der Warteschlange gesperrt (NOWAIT, alle oder keine, neuer Versuch): Buchungen
// schreiben sie in beiderlei Reihenfolge, ein wartendes Löschen verklemmte sich mit ihnen und Postgres bräche
// womöglich die Buchung ab. So verliert immer das Löschen.
func LockForDelete(ctx context.Context, tx pgx.Tx, id string) error {
	if _, err := tx.Exec(ctx, `SET LOCAL lock_timeout = '3s'`); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `SELECT 1 FROM tasks WHERE id = $1::uuid FOR UPDATE`, id); err != nil {
		return err
	}
	for deadline := time.Now().Add(lockWait); ; {
		sp, err := tx.Begin(ctx)
		if err != nil {
			return err
		}
		_, err = sp.Exec(ctx, `LOCK TABLE time_entries, work_sessions, attachments IN SHARE ROW EXCLUSIVE MODE NOWAIT`)
		if err == nil {
			return sp.Commit(ctx) // die Sperren bleiben bis zum Ende von tx
		}
		if rb := sp.Rollback(ctx); rb != nil {
			return rb
		}
		if !DeleteBusy(err) || time.Now().After(deadline) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// DeleteBusy: eine Sperre war nicht zu bekommen (es wird gerade gebucht) – nichts gelöscht.
func DeleteBusy(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && (pg.Code == "55P03" || pg.Code == "40P01")
}
