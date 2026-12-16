// Package waitdate prüft Datum und Grund der Wiedervorlage wartender Vorgänge – für die
// Oberfläche (web/wait.go) und die Schnittstelle der Module.
package waitdate

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgconn"
)

// ReasonMax: höchste Länge des Wartegrunds (Zeichen).
const ReasonMax = 200

var (
	ErrRequired   = errors.New("Bitte ein Datum für die Wiedervorlage wählen.")
	ErrInvalid    = errors.New("Das Datum der Wiedervorlage ist ungültig.")
	ErrPast       = errors.New("Die Wiedervorlage darf nicht in der Vergangenheit liegen.")
	ErrReasonLong = errors.New("Der Wartegrund ist zu lang (höchstens 200 Zeichen).")
)

// Today: der Ortstag als Mitternacht UTC (so liefert pgx eine DATE-Spalte).
func Today(now time.Time) time.Time {
	y, m, d := now.Local().Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

// Parse prüft Datum (JJJJ-MM-TT, heute oder später; leer = ohne Termin) und Grund (eine Zeile).
func Parse(until, reason string, required bool, now time.Time) (time.Time, string, error) {
	reason = strings.Join(strings.Fields(reason), " ")
	if utf8.RuneCountInString(reason) > ReasonMax {
		return time.Time{}, "", ErrReasonLong
	}
	until = strings.TrimSpace(until)
	if until == "" {
		if required {
			return time.Time{}, "", ErrRequired
		}
		return time.Time{}, reason, nil
	}
	d, err := time.Parse("2006-01-02", until)
	if err != nil || d.Year() > 9999 {
		return time.Time{}, "", ErrInvalid
	}
	if d.Before(Today(now)) {
		return time.Time{}, "", ErrPast
	}
	return d, reason, nil
}

// Execer: Pool oder Transaktion.
type Execer interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}

// Set schreibt die freiwillige Wiedervorlage der Schnittstelle an einen wartenden Vorgang
// (table: tickets oder tasks – nie aus einer Eingabe). Fehlt ein Feld, bleibt der vorhandene Wert;
// eine Änderung steht im Verlauf.
func Set(ctx context.Context, db Execer, table, id string, until time.Time, reason, userID string) error {
	if until.IsZero() && reason == "" {
		return nil
	}
	ref := map[string]string{"tickets": "ticket", "tasks": "task"}[table]
	if ref == "" {
		return errors.New("unbekannte tabelle")
	}
	var d any
	if !until.IsZero() {
		d = until
	}
	_, err := db.Exec(ctx, `WITH alt AS (
			SELECT id, wait_until, wait_reason FROM `+table+` WHERE id = $1::uuid AND status::text = 'pending' AND archived_at IS NULL FOR UPDATE
		), neu AS (
			UPDATE `+table+` x SET wait_until = COALESCE($2::date, x.wait_until), wait_reason = COALESCE(NULLIF($3::text, ''), x.wait_reason), updated_at = NOW()
			FROM alt WHERE x.id = alt.id
			  AND (COALESCE($2::date, x.wait_until) IS DISTINCT FROM x.wait_until OR COALESCE(NULLIF($3::text, ''), x.wait_reason) IS DISTINCT FROM x.wait_reason)
			RETURNING x.id, x.wait_until, x.wait_reason
		)
		INSERT INTO record_history (ref_type, ref_id, action, field_name, old_value, new_value, created_by, message)
		SELECT $4::text, neu.id, 'wait', 'wait_until', COALESCE(to_char(alt.wait_until, 'DD.MM.YYYY'), ''), COALESCE(to_char(neu.wait_until, 'DD.MM.YYYY'), ''),
		       NULLIF($5::text, '')::uuid,
		       COALESCE('Wiedervorlage ' || to_char(neu.wait_until, 'DD.MM.YYYY'), 'Wiedervorlage ohne Termin') || COALESCE(' – ' || neu.wait_reason, '')
		FROM neu JOIN alt ON alt.id = neu.id`, id, d, reason, ref, userID)
	return err
}
