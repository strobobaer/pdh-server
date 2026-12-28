package document

// Etikettenvorlagen als Dokumente (D5): sofort freigegebene Revisionen ohne Prüfschritt (Entwurf 7:
// Freigabe für Etiketten optional), Größe und Vorgabe je Größe am Dokument, Ausblenden statt Löschen,
// wenn das Etikett schon gedruckt wurde. Rechte prüft der Aufrufer in internal/web/label_docs.go.

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// LabelNote: Änderungsvermerk der Revisionen, die der Etiketten-Designer anlegt.
const (
	LabelImportNote = "Aus dem Etiketten-Designer übernommen"
	LabelSaveNote   = "Im Etiketten-Designer geändert"
	LabelNewNote    = "Im Etiketten-Designer angelegt"
)

// ErrLabelStale: die Vorlage wurde seit dem Öffnen geändert.
var ErrLabelStale = errors.New("die Vorlage wurde inzwischen geändert")

// CreateReleased legt ein Dokument mit Revision 1 sofort als freigegeben an (Nummer aus dem Nummernkreis).
// Das Dokument gehört keiner Person (owner leer), damit der Name je Art eindeutig bleibt.
func (s Store) CreateReleased(ctx context.Context, tx pgx.Tx, d *Document, def Definition, note string, a Actor, validFrom time.Time) error {
	if _, ok := Info(Kind(d.Kind)); !ok {
		return fmt.Errorf("unbekannte Dokumentart %q", d.Kind)
	}
	fp, err := Fingerprint(def)
	if err != nil {
		return err
	}
	if err := LockFonts(ctx, tx, def.Fonts()); err != nil {
		return err
	}
	raw, err := marshalDef(def)
	if err != nil {
		return err
	}
	num, err := nextNumber(ctx, tx, NumberPattern(ctx, tx))
	if err != nil {
		return err
	}
	d.Number = num
	if err := tx.QueryRow(ctx, `INSERT INTO documents (kind, name, doc_number, scope, department_id, owner_id, binding, is_default)
		VALUES ($1, $2, $3, $4, $5::uuid, $6::uuid, $7, $8) RETURNING id::text, created_at, updated_at`,
		d.Kind, d.Name, d.Number, d.Scope, nul(d.DepartmentID), nul(d.OwnerID), d.Binding, d.IsDefault).
		Scan(&d.ID, &d.CreatedAt, &d.UpdatedAt); err != nil {
		return err
	}
	var revID string
	if err := tx.QueryRow(ctx, `INSERT INTO document_revisions (document_id, rev, state, definition, fingerprint, change_note,
			created_by, created_name, released_by, released_name, released_at, valid_from, editors)
		VALUES ($1::uuid, 1, 'released', $2::jsonb, $3, $4, $5::uuid, $6, $5::uuid, $6, now(), $7::date, ARRAY[]::uuid[]) RETURNING id::text`,
		d.ID, raw, fp, note, a.id(), a.name(), validFrom.Format("2006-01-02")).Scan(&revID); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE documents SET current_revision_id = $2::uuid WHERE id = $1::uuid`, d.ID, revID)
	return err
}

// ReviseReleased ersetzt die freigegebene Revision durch eine neue mit dem Inhalt def: neuer Entwurf,
// speichern, einreichen, sofort freigeben (eine Transaktion). Das Dokument ist gesperrt; wer es nach
// dem Öffnen (updatedAt) geändert hat, bekommt ErrLabelStale.
func (s Store) ReviseReleased(ctx context.Context, tx pgx.Tx, docID string, def Definition, updatedAt time.Time, note string, a Actor) (time.Time, error) {
	var zero time.Time
	if _, err := lockDoc(ctx, tx, docID); err != nil {
		return zero, err
	}
	var cur time.Time
	if err := tx.QueryRow(ctx, `SELECT updated_at FROM documents WHERE id = $1::uuid`, docID).Scan(&cur); err != nil {
		return zero, err
	}
	if !cur.Equal(updatedAt) {
		return zero, ErrLabelStale
	}
	rev, err := s.NewRevision(ctx, tx, docID, note, a)
	if err != nil {
		return zero, err
	}
	if err := s.SaveDraft(ctx, tx, rev.ID, def, note, nil, a); err != nil {
		return zero, err
	}
	problems, err := s.Submit(ctx, tx, rev.ID, a)
	if err != nil {
		return zero, err
	}
	if len(problems) > 0 {
		return zero, problems[0]
	}
	if err := s.Release(ctx, tx, rev.ID, a, false, time.Now()); err != nil {
		return zero, err
	}
	var saved time.Time
	err = tx.QueryRow(ctx, `UPDATE documents SET updated_at = clock_timestamp() WHERE id = $1::uuid RETURNING updated_at`, docID).Scan(&saved)
	return saved, err
}
// LabelDelete löscht eine Etikettenvorlage, die nie gedruckt wurde; wurde sie gedruckt, wird sie
// ausgeblendet (Verwendungsvermerke bleiben, der Name wird frei). archived meldet, was geschah.
func (s Store) LabelDelete(ctx context.Context, tx pgx.Tx, docID string) (archived bool, err error) {
	kind, err := lockDoc(ctx, tx, docID)
	if err != nil {
		return false, err
	}
	if !IsLabel(Kind(kind)) {
		return false, errors.New("keine Etikettenvorlage")
	}
	var uses int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM document_uses WHERE document_id = $1::uuid`, docID).Scan(&uses); err != nil {
		return false, err
	}
	// Eine Vorlage mit Freigabe-Historie (mehr als die erste Revision) wird nie endgültig gelöscht.
	var revs int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM document_revisions WHERE document_id = $1::uuid`, docID).Scan(&revs); err != nil {
		return false, err
	}
	if uses == 0 && revs <= 1 {
		_, err = tx.Exec(ctx, `DELETE FROM documents WHERE id = $1::uuid`, docID)
		return false, err
	}
	// Der Name wird mit dem zufälligen Ende der Kennung eindeutig (der Anfang einer UUIDv7 ist die Uhrzeit und
	// bei zwei Ausblendungen kurz nacheinander gleich), damit sie nicht aneinander anstoßen.
	_, err = tx.Exec(ctx, `UPDATE documents SET archived_at = now(), is_default = false, size_default = false,
		name = left(name, 60) || ' (ausgeblendet ' || right(id::text, 12) || ')', updated_at = now() WHERE id = $1::uuid`, docID)
	return true, err
}
