package database

import (
	"context"
	"errors"
	"io"
	"net"
	"net/url"
	"regexp"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/rs/zerolog/log"
)

// GeneralText: was Anwender statt eines technischen Fehlers lesen.
const GeneralText = "Das hat nicht geklappt. Bitte noch einmal versuchen."

// technicalText: Texte der Datenbank und der Verbindung, deren Fehlertyp unterwegs verloren ging
// (z. B. errors.New(err.Error())).
var technicalText = regexp.MustCompile(`SQLSTATE|^\s*(ERROR|FEHLER):|\b(conn closed|conn busy|closed pool|failed to connect|mismatched param and argument count|expected \d+ arguments, got \d+)\b`)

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
	ev := log.Error()
	if errors.Is(err, context.Canceled) { // Anfrage abgebrochen, z. B. Seite verlassen
		ev = log.Debug()
	}
	ev.Err(err).Str("component", "datenbank").Msg("technischer fehler, dem anwender allgemein gemeldet")
	return &generalError{err}
}

type generalError struct{ err error }

func (e *generalError) Error() string { return GeneralText }
func (e *generalError) Unwrap() error { return e.err }

// Technical: zeigt UserError statt err den allgemeinen Satz? (Ablehnungen aus Auslösern nicht.)
func Technical(err error) bool { return err != nil && !IsRefusal(err) && technical(err) }

// technical: Fehler der Datenbank oder der Verbindung zu ihr. Andere Rechner (Bild aus dem Netz, Mail) und
// Dateien zählen nicht, dort hat der Aufrufer einen eigenen Satz: *url.Error kommt nur von HTTP, und beim
// Verbinden meldet pgx einen *pgconn.ConnectError – ein net.OpError der Datenbank ist Lesen oder Schreiben.
// Beendet der Server die Verbindung mitten in einer Antwort, kommt io.ErrUnexpectedEOF.
func technical(err error) bool {
	var pe *pgconn.PgError
	var ce *pgconn.ConnectError
	var op *net.OpError
	var web *url.Error
	if errors.As(err, &web) {
		return technicalText.MatchString(err.Error())
	}
	return errors.As(err, &pe) || errors.As(err, &ce) || (errors.As(err, &op) && op.Op != "dial") ||
		errors.Is(err, pgx.ErrNoRows) || errors.Is(err, pgx.ErrTxClosed) || errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) ||
		technicalText.MatchString(err.Error())
}
