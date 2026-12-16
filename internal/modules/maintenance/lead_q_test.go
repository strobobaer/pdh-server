package maintenance

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"pdh/pkg/appsettings"
)

type leadRow struct {
	v   string
	err error
}

func (r leadRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	*(dest[0].(*string)) = r.v
	return nil
}

// leadQ: workdays.Querier ohne Datenbank – QueryRow liefert row, Query liefert queryErr.
type leadQ struct {
	row      leadRow
	queryErr error
}

func (q leadQ) QueryRow(context.Context, string, ...any) pgx.Row { return q.row }
func (q leadQ) Query(context.Context, string, ...any) (pgx.Rows, error) {
	return nil, q.queryErr
}

// Unter Sperren (Transaktion) melden defaultLeadQ und orderDayQ echte Lesefehler, statt still ein Datum aus
// der Vorgabe zu rechnen; fehlt die Einstellung nur, gilt die Vorgabe ohne Fehler.
func TestOrderDayQErrors(t *testing.T) {
	ctx := context.Background()
	boom := errors.New("boom")
	def := appsettings.DefaultMaintenanceLeadWorkdays

	if n, err := defaultLeadQ(ctx, leadQ{row: leadRow{err: pgx.ErrNoRows}}); err != nil || n != def {
		t.Fatalf("ohne Einstellung: %d %v", n, err)
	}
	if n, err := defaultLeadQ(ctx, leadQ{row: leadRow{v: "kaputt"}}); err != nil || n != def {
		t.Fatalf("unlesbarer Wert: %d %v", n, err)
	}
	if n, err := defaultLeadQ(ctx, leadQ{row: leadRow{v: "3"}}); err != nil || n != 3 {
		t.Fatalf("Einstellung 3: %d %v", n, err)
	}
	if n, err := defaultLeadQ(ctx, leadQ{row: leadRow{err: boom}}); !errors.Is(err, boom) || n != def {
		t.Fatalf("Lesefehler: %d %v", n, err)
	}

	day := time.Date(2026, 12, 18, 0, 0, 0, 0, time.Local)
	two := 2
	for name, c := range map[string]struct {
		q    leadQ
		lead *int
	}{
		// danach scheitert in der abgebrochenen Transaktion auch die Betriebsruhe – gemeldet wird die Ursache
		"Vorgabe nicht lesbar":      {leadQ{row: leadRow{err: boom}, queryErr: errors.New("25P02")}, nil},
		"Betriebsruhe nicht lesbar": {leadQ{row: leadRow{err: pgx.ErrNoRows}, queryErr: boom}, &two},
	} {
		if _, err := orderDayQ(ctx, c.q, day, c.lead); !errors.Is(err, boom) {
			t.Errorf("%s: %v, erwartet boom", name, err)
		}
	}
}
