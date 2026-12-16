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
// (table: faults, tickets, tasks oder maintenance_tasks – nie aus einer Eingabe).
func Set(ctx context.Context, db Execer, table, id string, until time.Time, reason string) error {
	if until.IsZero() && reason == "" {
		return nil
	}
	var d any
	if !until.IsZero() {
		d = until
	}
	_, err := db.Exec(ctx, `UPDATE `+table+` SET wait_until = $2::date, wait_reason = NULLIF($3, ''), updated_at = NOW()
		WHERE id = $1::uuid AND status::text = 'pending'`, id, d, reason)
	return err
}
