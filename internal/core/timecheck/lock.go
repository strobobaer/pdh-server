// Package timecheck ist die eine Stelle, die Zeitbuchungen prüft und schreibt (Zeit 1). Die harten
// Regeln selbst stehen als Auslöser in der Datenbank (Migration 257); dieses Paket liefert die
// gemeinsame Sperre je Person.
package timecheck

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

// LockPrefix: Vorsatz der Sperre je Person – gleich der Sperre des Auslösers pdh_time_hard_rules
// und des Terminals (zeitLock).
const LockPrefix = "zeit:"

// StaleAfter: eine laufende Arbeit am Terminal, die länger offen ist, gilt als vergessen und
// belegt nichts (gleich attStaleAfter in internal/web/terminal_zeit.go).
const StaleAfter = 18 * time.Hour

// Lock sperrt die Person bis zum Ende der Transaktion. Regel: erst Lock, dann Zeilen von
// time_entries oder work_sessions lesen (FOR UPDATE) – nie umgekehrt.
func Lock(ctx context.Context, tx pgx.Tx, userID string) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1 || $2::uuid::text, 0))`, LockPrefix, userID)
	return err
}
