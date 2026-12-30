package database

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

// Eine abgebrochene Anfrage (Seite verlassen) ist kein Fehler im Protokoll, alles andere schon.
func TestUserErrorLog(t *testing.T) {
	old := log.Logger
	defer func() { log.Logger = old }()
	for err, want := range map[error]int{context.Canceled: 0, fmt.Errorf("lesen: %w", context.Canceled): 0, context.DeadlineExceeded: 1, errors.New("nicht genug Bestand"): 0} {
		var out strings.Builder
		log.Logger = zerolog.New(&out)
		UserError(err)
		if n := strings.Count(out.String(), `"level":"error"`); n != want {
			t.Errorf("%v: %d Fehler im Protokoll, erwartet %d: %s", err, n, want, out.String())
		}
	}
}

// Für die Anzeige: fachliche Fehler und Ablehnungen aus Auslösern behalten ihren Text, alles Technische
// wird zum allgemeinen Satz.
func TestUserError(t *testing.T) {
	if UserError(nil) != nil {
		t.Error("nil")
	}
	pe := &pgconn.PgError{Severity: "ERROR", Code: "42P01", Message: `relation "x" does not exist`}
	_, noServer := pgconn.Connect(context.Background(), "postgres://x@127.0.0.1:1/x?sslmode=disable&connect_timeout=5")
	if noServer == nil {
		t.Fatal("Verbindung zu Port 1")
	}
	for _, err := range []error{pe, fmt.Errorf("Position 2: %w", pe), errors.New("Buchen: " + pe.Error()), errors.New("FEHLER: Spalte fehlt"),
		noServer, &net.OpError{Op: "read", Net: "tcp", Err: errors.New("connection reset")}, context.DeadlineExceeded, pgx.ErrNoRows, pgx.ErrTxClosed, errors.New("conn closed"),
		errors.New("mismatched param and argument count"), errors.New("expected 2 arguments, got 4"),
		fmt.Errorf("lesen: %w", io.ErrUnexpectedEOF)} {
		got := UserError(err)
		if got.Error() != GeneralText {
			t.Errorf("%v: %q", err, got)
		}
		if !errors.Is(got, err) {
			t.Errorf("%v: Ursache verloren", err)
		}
	}
	for _, msg := range []string{"Position 2 (6205): nicht genug Bestand", "Reservierung nicht gefunden", "Fehler im Formular"} {
		if err := errors.New(msg); UserError(err) != err {
			t.Errorf("%q wurde zu %q", msg, UserError(err))
		}
	}
	// andere Rechner und Dateien sind nicht die Datenbank: der fachliche Satz des Aufrufers bleibt
	dial := &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("interne Adressen sind gesperrt")}
	_, noFile := os.Open(filepath.Join(t.TempDir(), "gibt", "es", "nicht"))
	for _, cause := range []error{&url.Error{Op: "Get", URL: "http://x", Err: dial}, &url.Error{Op: "Get", URL: "http://x", Err: context.DeadlineExceeded}, dial, noFile} {
		if err := fmt.Errorf("Bild konnte nicht geladen werden: %w", cause); UserError(err) != err {
			t.Errorf("%v wurde zu %q", err, UserError(err))
		}
	}
	if got := UserError(fmt.Errorf("buchen: %w", &pgconn.PgError{Severity: "ERROR", Code: "P0001", Message: "Am Lagerort „Fach 1“ läuft eine Inventur"})); got.Error() != "Am Lagerort „Fach 1“ läuft eine Inventur" {
		t.Errorf("Ablehnung: %q", got)
	}
}
