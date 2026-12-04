package database

import (
	"context"
	"errors"
	"fmt"
	"net"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Für die Anzeige: fachliche Fehler und Ablehnungen aus Auslösern behalten ihren Text, alles Technische
// wird zum allgemeinen Satz.
func TestUserError(t *testing.T) {
	if UserError(nil) != nil {
		t.Error("nil")
	}
	pe := &pgconn.PgError{Severity: "ERROR", Code: "42P01", Message: `relation "x" does not exist`}
	for _, err := range []error{pe, fmt.Errorf("position 2: %w", pe), errors.New("Buchen: " + pe.Error()), errors.New("FEHLER: Spalte fehlt"),
		&net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}, context.DeadlineExceeded, pgx.ErrNoRows, pgx.ErrTxClosed, errors.New("conn closed")} {
		got := UserError(err)
		if got.Error() != GeneralText {
			t.Errorf("%v: %q", err, got)
		}
		if !errors.Is(got, err) {
			t.Errorf("%v: Ursache verloren", err)
		}
	}
	for _, msg := range []string{"position 2 (6205): nicht genug bestand", "reservierung nicht gefunden", "Fehler im Formular"} {
		if err := errors.New(msg); UserError(err) != err {
			t.Errorf("%q wurde zu %q", msg, UserError(err))
		}
	}
	if got := UserError(fmt.Errorf("buchen: %w", &pgconn.PgError{Severity: "ERROR", Code: "P0001", Message: "Am Lagerort „Fach 1“ läuft eine Inventur"})); got.Error() != "Am Lagerort „Fach 1“ läuft eine Inventur" {
		t.Errorf("Ablehnung: %q", got)
	}
}
