// Package ledger führt die Tagessiegel des Lagerbuchs (Inventur Paket A, B2 Nr. 6): eine
// verkettete Prüfsumme je Ortstag über alle festgeschriebenen Zeilen. Die Schreibweise der
// Zeilen und die Prüfsumme liefert die Datenbank (pdh_ledger_hash, Migration 282) – hier
// steht nur, welcher Tag wann versiegelt und nachgerechnet wird.
package ledger

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// DB ist ein Verbindungspool oder eine Verbindung.
type DB interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}

// LockName: Sperre, unter der versiegelt und wiederhergestellt wird.
const LockName = "ledger_seal"

const algoVersion = 1

var errNoBase = errors.New("lagerbuch: das Ur-Siegel fehlt – es wird nicht versiegelt")

// Seal versiegelt alle Ortstage seit dem letzten Siegel bis gestern, in Reihenfolge und in einer
// Transaktion (FE-15). Verpasste Tage werden so nachgeholt. Liefert die Zahl der neuen Siegel.
func Seal(ctx context.Context, db DB) (int, error) { return sealBefore(ctx, db, "") }

// sealBefore versiegelt bis einschließlich des Tags vor today (leer: heutiger Ortstag).
func sealBefore(ctx context.Context, db DB, today string) (int, error) {
	tx, err := db.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, LockName); err != nil {
		return 0, err
	}
	var last, end time.Time
	var prev []byte
	err = tx.QueryRow(ctx, `SELECT day, hash, COALESCE(NULLIF($1, '')::date, pdh_local_day(now())) - 1
		FROM ledger_seals ORDER BY day DESC LIMIT 1`, today).Scan(&last, &prev, &end)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, errNoBase
	}
	if err != nil {
		return 0, err
	}
	n := 0
	for day := last.AddDate(0, 0, 1); !day.After(end); day = day.AddDate(0, 0, 1) {
		var hash []byte
		err := tx.QueryRow(ctx, `INSERT INTO ledger_seals (day, algo_version, rows, hash, prev_hash)
			SELECT $1::date, $2, h.row_count, h.hash, $3::bytea
			  FROM pdh_ledger_hash(pdh_local_day_start($1::date), pdh_local_day_start($1::date + 1), $3::bytea) h
			RETURNING hash`, day, algoVersion, prev).Scan(&hash)
		if err != nil {
			return 0, fmt.Errorf("siegel %s: %w", day.Format(time.DateOnly), err)
		}
		prev = hash
		n++
	}
	return n, tx.Commit(ctx)
}

// Restore ist eine im Siegelverlauf vermerkte Wiederherstellung: Buchungen zwischen Sicherung
// und Wiederherstellung fehlen („Lücke nach Wiederherstellung“), ohne dass ein Siegel abweicht.
type Restore struct {
	At                    time.Time
	Message               string
	BackupDay, RestoreDay string // JJJJ-MM-TT, leer wenn unbekannt
	SealedUntil           string // letztes Siegel der Sicherung; bis hier erklärt sie keine Lücke
}

// Report ist das Ergebnis des Nachrechnens. Tage als JJJJ-MM-TT; das Ur-Siegel trägt den Tag
// vor Einführung der Festschreibung.
type Report struct {
	Since, Until string   // erstes (Ur-Siegel) und letztes Siegel
	NoBase       bool     // Ur-Siegel fehlt
	Deviating    []string // Tage, deren Zeilen oder Verkettung nicht zum Siegel passen
	Missing      []string // Tage ohne Siegel zwischen dem ersten und dem letzten
	Restores     []Restore
}

// OK: alle Siegel vorhanden und unverändert.
func (r Report) OK() bool { return !r.NoBase && len(r.Deviating) == 0 && len(r.Missing) == 0 }

// Verify rechnet alle Siegel nach (in einem gleichbleibenden Stand, ohne etwas zu ändern).
func Verify(ctx context.Context, db DB) (Report, error) {
	var r Report
	tx, err := db.Begin(ctx)
	if err != nil {
		return r, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if _, err := tx.Exec(ctx, `SET TRANSACTION ISOLATION LEVEL REPEATABLE READ, READ ONLY`); err != nil {
		return r, err
	}

	type seal struct {
		day        time.Time
		kind       string
		algo, rows int
		hash, prev []byte
	}
	rows, err := tx.Query(ctx, `SELECT day, kind, algo_version, rows, hash, prev_hash FROM ledger_seals ORDER BY day`)
	if err != nil {
		return r, err
	}
	seals, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (seal, error) {
		var s seal
		err := row.Scan(&s.day, &s.kind, &s.algo, &s.rows, &s.hash, &s.prev)
		return s, err
	})
	if err != nil {
		return r, err
	}
	r.NoBase = len(seals) == 0 || seals[0].kind != "base"
	for i, s := range seals {
		day := s.day.Format(time.DateOnly)
		if i == 0 {
			r.Since = day
		}
		r.Until = day
		linked := true // nach einer Lücke lässt sich die Verkettung nicht prüfen – die Lücke ist gemeldet
		if i > 0 {
			next := seals[i-1].day.AddDate(0, 0, 1)
			for d := next; d.Before(s.day); d = d.AddDate(0, 0, 1) {
				r.Missing = append(r.Missing, d.Format(time.DateOnly))
			}
			linked = !next.Equal(s.day) || bytes.Equal(s.prev, seals[i-1].hash)
		}
		from := `pdh_local_day_start($1::date)`
		if s.kind == "base" { // alles bis zum Ende des Tags
			from = `'-infinity'::timestamptz`
		}
		var count int
		var hash []byte
		if err := tx.QueryRow(ctx, `SELECT row_count, hash FROM pdh_ledger_hash(`+from+`, pdh_local_day_start($1::date + 1), $2::bytea)`,
			s.day, s.prev).Scan(&count, &hash); err != nil {
			return r, err
		}
		if s.algo != algoVersion || !linked || count != s.rows || !bytes.Equal(hash, s.hash) {
			r.Deviating = append(r.Deviating, day)
		}
	}

	rows, err = tx.Query(ctx, `SELECT created_at, message, COALESCE(details->>'backup_day', ''), COALESCE(details->>'restore_day', ''),
		COALESCE(details->>'sealed_until', '')
		FROM ledger_seal_events WHERE kind = 'restore' ORDER BY created_at, id`)
	if err != nil {
		return r, err
	}
	r.Restores, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (Restore, error) {
		var x Restore
		err := row.Scan(&x.At, &x.Message, &x.BackupDay, &x.RestoreDay, &x.SealedUntil)
		return x, err
	})
	return r, err
}
