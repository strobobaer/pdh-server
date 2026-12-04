package database

import (
	"context"
	"errors"
	"net"
	"regexp"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/rs/zerolog/log"
)

// GeneralText: was Anwender statt eines technischen Fehlers lesen.
const GeneralText = "Das hat nicht geklappt. Bitte noch einmal versuchen."

// technicalText: Texte der Datenbank und der Verbindung, deren Fehlertyp unterwegs verloren ging
// (z. B. errors.New(err.Error())).
var technicalText = regexp.MustCompile(`SQLSTATE|^\s*(ERROR|FEHLER):|\b(conn closed|conn busy|closed pool|failed to connect)\b`)

// UserError: der Fehler für die Anzeige. Fachliche Fehler bleiben, Ablehnungen aus Auslösern (Refusal)
// behalten ihren Text. Fehler der Datenbank und der Verbindung werden zum allgemeinen Satz (GeneralText)
// und stehen im Protokoll; errors.Is und errors.As finden die Ursache weiter.
func UserError(err error) error {
	if err == nil {
		return nil
	}
	var rf *Refusal
	if r := Refused(err); errors.As(r, &rf) {
		return r
	}
	if !technical(err) {
		return err
	}
	log.Error().Err(err).Str("component", "datenbank").Msg("technischer fehler, dem anwender allgemein gemeldet")
	return &generalError{err}
}

type generalError struct{ err error }

func (e *generalError) Error() string { return GeneralText }
func (e *generalError) Unwrap() error { return e.err }

func technical(err error) bool {
	var pe *pgconn.PgError
	var ce *pgconn.ConnectError
	var ne net.Error
	return errors.As(err, &pe) || errors.As(err, &ce) || errors.As(err, &ne) ||
		errors.Is(err, pgx.ErrNoRows) || errors.Is(err, pgx.ErrTxClosed) ||
		errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) ||
		technicalText.MatchString(err.Error())
}
