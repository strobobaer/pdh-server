package database

import (
	"errors"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestRefused(t *testing.T) {
	pe := &pgconn.PgError{Severity: "ERROR", Code: "P0001", Message: "Am Lagerort „Fach 1“ läuft eine Inventur"}
	err := Refused(fmt.Errorf("löschen: %w", pe))
	if err.Error() != pe.Message || !IsRefusal(err) || !errors.Is(err, pe) {
		t.Errorf("Ablehnung: %v", err)
	}
	if again := Refused(fmt.Errorf("abgleich: %w", err)); again.Error() != "abgleich: "+pe.Message || !IsRefusal(again) {
		t.Errorf("schon übersetzt: %v", again)
	}
	for _, other := range []error{nil, errors.New("weg"), &pgconn.PgError{Code: "23503", Message: "verletzt"}} {
		if got := Refused(other); got != other || IsRefusal(other) {
			t.Errorf("%v wurde zu %v", other, got)
		}
	}
}
