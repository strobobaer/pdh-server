package timecheck

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/pkg/appsettings"
)

// Querier: Pool, Verbindung oder Transaktion von pgx.
type Querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// RegularDayMinutes: Regelarbeitszeit je Tag in Minuten für die Person am Tag day.
// Zeit 1: immer der Firmenwert (userID und day ohne Wirkung). Zeit 2 ergänzt hier
// Werte je Person („wie Firma“, eigener Wert, „aus“) und den Stichtag – die Signatur
// bleibt. Ohne Zeile oder unlesbar: DefaultTimeRegularDayMinutes; außerhalb der Grenzen:
// auf Min/Max gesetzt. Nur ein Datenbankfehler ist ein Fehler (in einer Transaktion
// bricht er sie ohnehin ab).
func RegularDayMinutes(ctx context.Context, q Querier, userID string, day time.Time) (int, error) {
	var raw string
	err := q.QueryRow(ctx, `SELECT value FROM app_settings WHERE key = $1`, appsettings.KeyTimeRegularDayMinutes).Scan(&raw)
	switch {
	case err == nil:
	case errors.Is(err, pgx.ErrNoRows):
		return appsettings.DefaultTimeRegularDayMinutes, nil
	default:
		return 0, err
	}
	n, convErr := strconv.Atoi(strings.TrimSpace(raw))
	if convErr != nil {
		return appsettings.DefaultTimeRegularDayMinutes, nil
	}
	if n < appsettings.MinTimeRegularDayMinutes {
		return appsettings.MinTimeRegularDayMinutes, nil
	}
	if n > appsettings.MaxTimeRegularDayMinutes {
		return appsettings.MaxTimeRegularDayMinutes, nil
	}
	return n, nil
}
