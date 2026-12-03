package inventory

import (
	"context"
	"errors"
	"net/http"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"pdh/internal/core/archive"
	"pdh/pkg/database"
)

// Material am Vorgang (0.82.104): Was Störung, Ticket, Aufgabe und Wartung beim Reservieren und
// Entfernen gemeinsam haben – Prüffunktion der Schnittstelle, Zustand des Vorgangs, Löschen eines
// Eintrags der Merkliste. Wer was darf, entscheidet internal/web (record_material.go).

// PendingPartCheck: darf die Person am Vorgang id das Teil partID vom Lagerort nodeID reservieren
// bzw. – beides leer – eine Reservierung entfernen? Code 0 = erlaubt, sonst HTTP-Code und Text.
// Nicht verdrahtet (main.go): niemand darf etwas (503).
type PendingPartCheck func(r *http.Request, id, partID, nodeID string) (int, string)

const pendingNotWired = "prüfung für material am vorgang nicht eingerichtet"

// Reserve: Prüfung vor dem Reservieren. Ohne Teil oder Ort gibt es nichts zu prüfen (400) – die
// Prüffunktion hielte die Anfrage sonst für ein Entfernen.
func (f PendingPartCheck) Reserve(r *http.Request, id, partID, nodeID string) (int, string) {
	switch {
	case f == nil:
		return http.StatusServiceUnavailable, pendingNotWired
	case normID(partID) == "" || normID(nodeID) == "":
		return http.StatusBadRequest, "ersatzteil und lagerort sind pflicht"
	}
	return f(r, id, partID, nodeID)
}

// Remove: Prüfung vor dem Entfernen einer Reservierung.
func (f PendingPartCheck) Remove(r *http.Request, id string) (int, string) {
	if f == nil {
		return http.StatusServiceUnavailable, pendingNotWired
	}
	return f(r, id, "", "")
}

// RecordError: Material am Vorgang abgelehnt, mit dem HTTP-Code der Antwort (response.Fail).
type RecordError struct {
	Status int
	Msg    string
}

func (e *RecordError) Error() string   { return e.Msg }
func (e *RecordError) HTTPStatus() int { return e.Status }

var (
	// ErrRecordUnknown: den Vorgang gibt es nicht – derselbe Text gilt, wenn ihn die Person nicht sieht.
	ErrRecordUnknown = &RecordError{http.StatusNotFound, "Vorgang nicht gefunden"}
	// ErrRecordClosed: Nur der Abschluss verbraucht Reservierungen – danach bliebe eine neue liegen.
	ErrRecordClosed = &RecordError{http.StatusConflict, "Der Vorgang ist schon erledigt. Zum Nachtragen von Material bitte wieder öffnen."}
	// ErrRecordArchived: archivierte Vorgänge sind schreibgeschützt.
	ErrRecordArchived = &RecordError{http.StatusLocked, archive.BlockText}
	// ErrPendingUnknown: Den Eintrag gibt es nicht oder er gehört zu einem anderen Vorgang.
	ErrPendingUnknown = &RecordError{http.StatusNotFound, "reservierung nicht gefunden"}
)

// RecordState prüft, ob der Vorgang für Material offen ist: nil, ErrRecordUnknown, ErrRecordArchived
// oder ErrRecordClosed; jeder andere Fehler ist technisch. kind wie bei Reserve.
func RecordState(ctx context.Context, q archive.Querier, kind, id string) error {
	return recordState(ctx, q, kind, id, "")
}

func recordState(ctx context.Context, q archive.Querier, kind, id, lock string) error {
	k, ok := archive.Kinds[kind]
	if !ok {
		return errors.New("unbekannte vorgangsart " + kind)
	}
	if uuid.Validate(id) != nil {
		return ErrRecordUnknown
	}
	var archived, done bool
	switch err := q.QueryRow(ctx, `SELECT archived_at IS NOT NULL, COALESCE(`+k.DoneCond+`, false) FROM `+k.Table+` WHERE id = $1::uuid`+lock, id).Scan(&archived, &done); {
	case errors.Is(err, pgx.ErrNoRows):
		return ErrRecordUnknown
	case err != nil:
		return err
	case archived:
		return ErrRecordArchived
	case done:
		return ErrRecordClosed
	}
	return nil
}

// lockOpenRecord sperrt den Vorgang gegen einen gleichzeitigen Abschluss (FOR SHARE) und verlangt,
// dass er offen ist. Immer als Erstes in der Transaktion: Der Vorgang steht in der Sperrreihenfolge
// vor Inventursperre, Teil und Lagerplatz – so sperren auch Abschluss (LockRecord), Verwerfen und
// Löschen, deren Auslöser danach ins Lager zurückbuchen. Anlagen (kind infrastructure) haben keinen
// Abschluss.
func lockOpenRecord(ctx context.Context, tx pgx.Tx, kind, id string) error {
	if kind == "infrastructure" {
		return nil
	}
	return recordState(ctx, tx, kind, id, " FOR SHARE")
}

// LockRecord sperrt den Vorgang als Erstes in der Abschluss-Transaktion (vor den Buchungen): Eine
// Reservierung hält den Vorgang und wartet auf das Teil – nähme der Abschluss zuerst das Teil,
// warteten beide aufeinander. FOR NO KEY UPDATE wie das folgende UPDATE. Den Vorgang gibt es
// nicht: kein Fehler, das UPDATE trifft dann keine Zeile.
func LockRecord(ctx context.Context, tx pgx.Tx, kind, id string) error {
	k, ok := archive.Kinds[kind]
	if !ok {
		return errors.New("unbekannte vorgangsart " + kind)
	}
	_, err := tx.Exec(ctx, `SELECT 1 FROM `+k.Table+` WHERE id = $1::uuid FOR NO KEY UPDATE`, id)
	return err
}

// DeletePending entfernt einen Eintrag der Merkliste des Vorgangs refID (eine Reservierung bucht der
// Auslöser an den Lagerort zurück). Gehört er nicht zu diesem Vorgang: ErrPendingUnknown. Läuft am
// Lagerort eine Inventur, lehnt der Auslöser ab (database.Refusal).
func DeletePending(ctx context.Context, db interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}, kind, refID, itemID string) error {
	k, err := kindOf(kind)
	if err != nil {
		return err
	}
	if uuid.Validate(refID) != nil || uuid.Validate(itemID) != nil {
		return ErrPendingUnknown
	}
	tag, err := db.Exec(ctx, `DELETE FROM `+k.table+` WHERE id = $1::uuid AND `+k.refCol+` = $2::uuid`, itemID, refID)
	if err != nil {
		return database.Refused(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrPendingUnknown
	}
	return nil
}
