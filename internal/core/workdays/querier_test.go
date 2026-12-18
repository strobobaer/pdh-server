package workdays

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

// stubRow: Ergebnis von QueryRow mit festem Fehler (nil = Wert v).
type stubRow struct {
	v   string
	err error
}

func (r stubRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	*(dest[0].(*string)) = r.v
	return nil
}

// stubRows: keine Zeilen; Err liefert err (Fehler erst beim Lesen, z. B. abgebrochene Verbindung).
type stubRows struct {
	err    error
	closed *bool
}

func (r stubRows) Close()                                       { *r.closed = true }
func (r stubRows) Err() error                                   { return r.err }
func (r stubRows) CommandTag() pgconn.CommandTag                { return pgconn.CommandTag{} }
func (r stubRows) FieldDescriptions() []pgconn.FieldDescription { return nil }
func (r stubRows) Next() bool                                   { return false }
func (r stubRows) Scan(...any) error                            { return nil }
func (r stubRows) Values() ([]any, error)                       { return nil, nil }
func (r stubRows) RawValues() [][]byte                          { return nil }
func (r stubRows) Conn() *pgx.Conn                              { return nil }
func (r stubRows) TypeMap() *pgtype.Map                         { return nil }

// stubQ: Querier ohne Datenbank.
type stubQ struct {
	row      stubRow
	queryErr error
	rowsErr  error
	closed   bool
}

func (q *stubQ) QueryRow(context.Context, string, ...any) pgx.Row { return q.row }
func (q *stubQ) Query(context.Context, string, ...any) (pgx.Rows, error) {
	if q.queryErr != nil {
		return nil, q.queryErr
	}
	return stubRows{err: q.rowsErr, closed: &q.closed}, nil
}

// Die Varianten über einen Querier melden echte Lesefehler; „keine Zeile“ (keine Einstellung) ist keiner.
// Neben dem Fehler liefern sie die Rückfall-Liste – genau das, was die Pool-Varianten (FreeDays, LeadDay)
// ihren Aufrufern weiter geben, die den Fehler bewusst verwerfen.
func TestFreeDaysQErrors(t *testing.T) {
	ctx := context.Background()
	from, to := day("2026-12-01"), day("2026-12-31")
	holidays := GermanHolidays(2026, "")
	boom := errors.New("boom")

	ok := &stubQ{row: stubRow{err: pgx.ErrNoRows}}
	free, err := FreeDaysQ(ctx, ok, from, to)
	if err != nil || len(free) != len(holidays) || !ok.closed {
		t.Fatalf("ohne Einstellung: %v, %d freie Tage, geschlossen %v", err, len(free), ok.closed)
	}

	for name, q := range map[string]*stubQ{
		"Einstellung":  {row: stubRow{err: boom}},
		"Betriebsruhe": {row: stubRow{err: pgx.ErrNoRows}, queryErr: boom},
		"rows.Err":     {row: stubRow{err: pgx.ErrNoRows}, rowsErr: boom},
	} {
		free, err := FreeDaysQ(ctx, q, from, to)
		if !errors.Is(err, boom) {
			t.Errorf("%s: Fehler %v, erwartet boom", name, err)
		}
		if len(free) != len(holidays) { // Rückfall wie bisher: die bundesweiten Feiertage
			t.Errorf("%s: %d freie Tage im Rückfall, erwartet %d", name, len(free), len(holidays))
		}
		if name == "rows.Err" && !q.closed {
			t.Errorf("%s: rows nicht geschlossen", name)
		}
		d, err := LeadDayQ(ctx, q, day("2026-12-18"), 5)
		if !errors.Is(err, boom) || d.IsZero() {
			t.Errorf("%s: LeadDayQ %s, %v", name, d.Format("2006-01-02"), err)
		}
	}

	// Bundesland aus der Einstellung
	by := &stubQ{row: stubRow{v: "BY"}}
	free, err = FreeDaysQ(ctx, by, day("2026-01-01"), day("2026-01-31"))
	if _, ok := free["2026-01-06"]; err != nil || !ok {
		t.Fatalf("Bundesland BY: %v, Heilige Drei Könige fehlt", err)
	}
}

func TestLeadDayQNil(t *testing.T) {
	d, err := LeadDayQ(context.Background(), nil, day("2026-12-18"), 5)
	if err != nil || d.Format("2006-01-02") != "2026-12-11" {
		t.Fatalf("ohne Datenbank: %s %v", d.Format("2006-01-02"), err)
	}
}
