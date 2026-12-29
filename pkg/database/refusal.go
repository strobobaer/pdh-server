package database

import (
	"errors"

	"github.com/jackc/pgx/v5/pgconn"
)

// Refusal: Ablehnung aus einem Datenbank-Auslöser (RAISE EXCEPTION … ERRCODE 'P0001'), z. B. „Am
// Lagerort „Fach 1“ läuft eine Inventur …“ (Migration 250) oder eine Buchung auf ein gesperrtes
// Teil (Migration 073). Die Meldung ist für Anwender geschrieben, Error liefert sie ohne den Rest
// der Datenbankmeldung („ERROR: … (SQLSTATE P0001)“).
type Refusal struct {
	Msg   string
	Field string // Name des beanstandeten Formularfelds, leer = keins
	err   error
}

func (e *Refusal) Error() string { return e.Msg }
func (e *Refusal) Unwrap() error { return e.err }

// FormField: Feld, zu dem die Seite springt (errField in internal/web/form_error.go).
func (e *Refusal) FormField() string { return e.Field }

// Refused macht aus der Ablehnung eines Auslösers ein *Refusal; jeder andere Fehler bleibt, wie er ist.
func Refused(err error) error {
	var rf *Refusal
	var pe *pgconn.PgError
	if errors.As(err, &rf) || !errors.As(err, &pe) || pe.Code != "P0001" {
		return err
	}
	return &Refusal{Msg: pe.Message, err: err}
}

// ArchivedInstead: ein Löschen ging nicht, weil der Vorgang Lagerbuchungen hat (sie sind
// festgeschrieben, Inventur Paket A F5) – er wurde stattdessen verworfen und archiviert. Das ist
// kein Fehler: Aufrufer melden den Text als Erfolg (errors.As).
type ArchivedInstead struct{ Noun string }

func (e *ArchivedInstead) Error() string {
	return e.Noun + " hat Lagerbuchungen – wurde verworfen und archiviert statt gelöscht."
}

// IsRefusal: kommt der Fehler aus einem Auslöser, der abgelehnt hat (fachlich, kein technischer Fehler)?
func IsRefusal(err error) bool {
	var rf *Refusal
	return errors.As(Refused(err), &rf)
}
