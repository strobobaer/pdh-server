package document

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// lockDoc sperrt die Dokumentzeile; alle Änderungen an den Revisionen laufen unter dieser Sperre.
func lockDoc(ctx context.Context, tx pgx.Tx, docID string) (kind string, err error) {
	err = tx.QueryRow(ctx, `SELECT kind FROM documents WHERE id = $1::uuid FOR UPDATE`, docID).Scan(&kind)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	return kind, err
}

// lockRev sperrt Dokument und Revision (in dieser Reihenfolge) und liest die Revision.
func (s Store) lockRev(ctx context.Context, tx pgx.Tx, revID string) (*Revision, string, error) {
	var docID string
	if err := tx.QueryRow(ctx, `SELECT document_id::text FROM document_revisions WHERE id = $1::uuid`, revID).Scan(&docID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, "", ErrNotFound
		}
		return nil, "", err
	}
	kind, err := lockDoc(ctx, tx, docID)
	if err != nil {
		return nil, "", err
	}
	r, err := scanRev(tx.QueryRow(ctx, `SELECT `+revCols+` FROM document_revisions r WHERE r.id = $1::uuid FOR UPDATE`, revID))
	return r, kind, err
}

// NewRevision legt aus der freigegebenen Revision einen neuen Entwurf an (Pflichtvermerk).
func (s Store) NewRevision(ctx context.Context, tx pgx.Tx, docID, note string, a Actor) (*Revision, error) {
	note = strings.TrimSpace(note)
	if note == "" {
		return nil, ErrNoteNeeded
	}
	if _, err := lockDoc(ctx, tx, docID); err != nil {
		return nil, err
	}
	var open int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM document_revisions WHERE document_id = $1::uuid AND state IN ('draft', 'review')`, docID).Scan(&open); err != nil {
		return nil, err
	}
	if open > 0 {
		return nil, ErrOpenRevision
	}
	var def []byte
	if err := tx.QueryRow(ctx, `SELECT r.definition FROM documents d JOIN document_revisions r ON r.id = d.current_revision_id
		WHERE d.id = $1::uuid`, docID).Scan(&def); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNoRelease
		}
		return nil, err
	}
	d, err := Decode(def)
	if err != nil {
		return nil, err
	}
	// Eine Ableitung beginnt mit der wirksamen Fassung (aktuelle Basis plus ihr Overlay) und behält ihr Overlay.
	var ovArg *string
	if b, err := s.baseFor(ctx, tx, docID); err != nil {
		return nil, err
	} else if b != nil {
		var ovRaw []byte
		if err := tx.QueryRow(ctx, `SELECT COALESCE(r.overlay, 'null'::jsonb) FROM documents d JOIN document_revisions r ON r.id = d.current_revision_id
			WHERE d.id = $1::uuid`, docID).Scan(&ovRaw); err != nil {
			return nil, err
		}
		ov, err := DecodeOverlay(ovRaw)
		if err != nil {
			return nil, err
		}
		open, err := s.openFor(ctx, tx, docID, b.Override)
		if err != nil {
			return nil, err
		}
		d = Resolve(b.Def, ov, open)
		j, err := json.Marshal(Diff(b.Def, d, open))
		if err != nil {
			return nil, err
		}
		str := string(j)
		ovArg = &str
	}
	if err := lockSaved(ctx, tx, d, ovArg); err != nil {
		return nil, err
	}
	raw, err := marshalDef(d)
	if err != nil {
		return nil, err
	}
	var id string
	if err := tx.QueryRow(ctx, `INSERT INTO document_revisions (document_id, rev, state, definition, overlay, change_note, created_by, created_name, editors)
		VALUES ($1::uuid, (SELECT max(rev) + 1 FROM document_revisions WHERE document_id = $1::uuid), 'draft', $2::jsonb, $6::jsonb, $3, $4::uuid, $5, ARRAY(SELECT x FROM unnest(ARRAY[$4::uuid]) x WHERE x IS NOT NULL))
		RETURNING id::text`, docID, raw, note, a.id(), a.name(), ovArg).Scan(&id); err != nil {
		return nil, err
	}
	return s.RevisionByID(ctx, tx, id)
}

// SaveDraft speichert Definition und Vermerk eines Entwurfs, aber nur den, der mit editedAt
// gelesen wurde (leer = noch nie bearbeitet) – sonst ErrStale.
func (s Store) SaveDraft(ctx context.Context, tx pgx.Tx, revID string, def Definition, note string, editedAt *time.Time, a Actor) error {
	if err := CheckLimits(def); err != nil {
		return err
	}
	r, _, err := s.lockRev(ctx, tx, revID)
	if err != nil {
		return err
	}
	// Eine Ableitung wird gegen die Sperrliste ihrer Basis geprüft – hier, serverseitig, für jeden Weg.
	overlay, err := s.checkDraft(ctx, tx, r.DocumentID, &def)
	if err != nil {
		return err
	}
	raw, err := marshalDef(def)
	if err != nil {
		return err
	}
	if r.State != StateDraft {
		return ErrNotDraft
	}
	if (r.EditedAt == nil) != (editedAt == nil) || (editedAt != nil && !r.EditedAt.Equal(*editedAt)) {
		return ErrStale
	}
	if r.Rev > 1 && strings.TrimSpace(note) == "" {
		return ErrNoteNeeded
	}
	if err := lockSaved(ctx, tx, def, overlay); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE document_revisions SET definition = $2::jsonb, change_note = $3, edited_by = $4::uuid, edited_name = $5,
		editors = ARRAY(SELECT DISTINCT x FROM unnest(editors || $4::uuid) AS x WHERE x IS NOT NULL), overlay = COALESCE($6::jsonb, overlay),
		edited_at = clock_timestamp() WHERE id = $1::uuid`, revID, raw, strings.TrimSpace(note), a.id(), a.name(), overlay)
	return err
}

// Submit gibt einen Entwurf zur Prüfung: prüft die Definition und friert den Fingerabdruck ein.
func (s Store) Submit(ctx context.Context, tx pgx.Tx, revID string, a Actor) ([]Problem, error) {
	r, kind, err := s.lockRev(ctx, tx, revID)
	if err != nil {
		return nil, err
	}
	if r.State != StateDraft {
		return nil, ErrNotDraft
	}
	// Eine Ableitung wird mit der aktuellen Basis neu zusammengesetzt, bevor sie geprüft und eingefroren wird.
	var syncOv *string
	if b, err := s.baseFor(ctx, tx, r.DocumentID); err != nil {
		return nil, err
	} else if b != nil {
		open, err := s.openFor(ctx, tx, r.DocumentID, b.Override)
		if err != nil {
			return nil, err
		}
		r.Def = Resolve(b.Def, r.Overlay, open)
		r.Overlay = Diff(b.Def, r.Def, open)
		j, err := json.Marshal(r.Overlay)
		if err != nil {
			return nil, err
		}
		str := string(j)
		syncOv = &str
	}
	if p := Validate(Kind(kind), r.Def); len(p) > 0 {
		return p, nil
	}
	if syncOv == nil {
		if err := s.checkStandalone(ctx, tx, r.DocumentID, &r.Def); err != nil {
			var le LockedError
			if errors.As(err, &le) {
				return le.Problems, nil
			}
			return nil, err
		}
	}
	if err := s.checkCompatible(ctx, tx, Kind(kind), r); err != nil {
		var le LockedError
		if errors.As(err, &le) {
			return le.Problems, nil
		}
		return nil, err
	}
	fp, err := revFingerprint(r.Def, r.Overlay)
	if err != nil {
		return nil, err
	}
	var defArg *string
	if syncOv != nil {
		raw, err := marshalDef(r.Def)
		if err != nil {
			return nil, err
		}
		str := string(raw)
		defArg = &str
	}
	_, err = tx.Exec(ctx, `UPDATE document_revisions SET state = 'review', fingerprint = $2, submitted_by = $3::uuid, submitted_name = $4,
		submitted_at = now(), editors = ARRAY(SELECT DISTINCT x FROM unnest(editors || $3::uuid) AS x WHERE x IS NOT NULL), reviewed_by = NULL, reviewed_name = NULL, reviewed_at = NULL, return_note = NULL,
		definition = COALESCE($5::jsonb, definition), overlay = COALESCE($6::jsonb, overlay) WHERE id = $1::uuid`,
		revID, fp, a.id(), a.name(), defArg, syncOv)
	return nil, err
}

// Return gibt eine Revision in Prüfung mit Grund an den Bearbeiter zurück.
func (s Store) Return(ctx context.Context, tx pgx.Tx, revID, note string, a Actor) error {
	note = strings.TrimSpace(note)
	if note == "" {
		return ErrNoteNeeded
	}
	r, _, err := s.lockRev(ctx, tx, revID)
	if err != nil {
		return err
	}
	if r.State != StateReview {
		return ErrNotReview
	}
	_, err = tx.Exec(ctx, `UPDATE document_revisions SET state = 'draft', return_note = $2, fingerprint = NULL,
		submitted_by = NULL, submitted_name = NULL, submitted_at = NULL, reviewed_by = NULL, reviewed_name = NULL, reviewed_at = NULL
		WHERE id = $1::uuid`, revID, a.name()+": "+note)
	return err
}

// MarkReviewed vermerkt, wer die Revision in Prüfung geprüft hat (freiwillig vor der Freigabe).
func (s Store) MarkReviewed(ctx context.Context, tx pgx.Tx, revID string, a Actor) error {
	r, _, err := s.lockRev(ctx, tx, revID)
	if err != nil {
		return err
	}
	if r.State != StateReview {
		return ErrNotReview
	}
	_, err = tx.Exec(ctx, `UPDATE document_revisions SET reviewed_by = $2::uuid, reviewed_name = $3, reviewed_at = now() WHERE id = $1::uuid`,
		revID, a.id(), a.name())
	return err
}

// Release gibt eine Revision in Prüfung frei und ersetzt die bisherige freigegebene. Genau eine
// Freigabe gewinnt: Die Dokumentzeile ist gesperrt, die zweite sieht „nicht in Prüfung“.
func (s Store) Release(ctx context.Context, tx pgx.Tx, revID string, a Actor, self bool, validFrom time.Time) error {
	return s.release(ctx, tx, revID, a, "", false, validFrom, func(*Revision) (bool, error) { return self, nil })
}

// ReleaseChecked gibt unter der Zeilensperre frei. expectFP (Pflicht; leer gilt als veraltet) ist die Prüfsumme, die die
// freigebende Person gesehen hat; weicht sie ab, gilt ErrStale. decide wertet Recht und Vier-Augen-Prinzip
// mit der gesperrt gelesenen Revision aus und liefert, ob es eine Selbstfreigabe ist.
func (s Store) ReleaseChecked(ctx context.Context, tx pgx.Tx, revID string, a Actor, expectFP string, validFrom time.Time, decide func(*Revision) (bool, error)) error {
	return s.release(ctx, tx, revID, a, expectFP, true, validFrom, decide)
}

func (s Store) release(ctx context.Context, tx pgx.Tx, revID string, a Actor, expectFP string, needFP bool, validFrom time.Time, decide func(*Revision) (bool, error)) error {
	r, kind, err := s.lockRev(ctx, tx, revID)
	if err != nil {
		return err
	}
	if r.State != StateReview {
		return ErrNotReview
	}
	if (needFP || expectFP != "") && expectFP != r.Fingerprint {
		return ErrStale
	}
	self, err := decide(r)
	if err != nil {
		return err
	}
	fp, err := revFingerprint(r.Def, r.Overlay)
	if err != nil {
		return err
	}
	if fp != r.Fingerprint {
		return ErrFingerprint
	}
	// Eine Ableitung muss auf der jetzigen Basis noch gültig sein (die Basis kann sich seit dem Einreichen geändert haben).
	if err := s.checkCompatible(ctx, tx, Kind(kind), r); err != nil {
		return err
	}
	{
		d := r.Def
		if err := s.checkStandalone(ctx, tx, r.DocumentID, &d); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE document_revisions SET state = 'superseded', superseded_at = now(), superseded_by_rev = $2
		WHERE document_id = $1::uuid AND state = 'released'`, r.DocumentID, r.Rev); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE document_revisions SET state = 'released', released_by = $2::uuid, released_name = $3, released_at = now(),
		self_released = $4, valid_from = $5::date,
		reviewed_by = COALESCE(reviewed_by, $2::uuid), reviewed_name = COALESCE(reviewed_name, $3), reviewed_at = COALESCE(reviewed_at, now())
		WHERE id = $1::uuid`, revID, a.id(), a.name(), self, validFrom.Format("2006-01-02")); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `UPDATE documents SET current_revision_id = $2::uuid, updated_at = now(), base_review = false, base_review_note = ''
		WHERE id = $1::uuid`, r.DocumentID, revID); err != nil {
		return err
	}
	// Eine neue Revision einer Firmenvorlage wirkt auf ihre Ableitungen: unpassende werden zu „bitte prüfen“.
	return s.flagDerived(ctx, tx, r.DocumentID)
}

// DeleteDraft löscht einen Entwurf (nicht Revision 1 eines Dokuments mit freigegebener Revision).
func (s Store) DeleteDraft(ctx context.Context, tx pgx.Tx, revID string) error {
	r, _, err := s.lockRev(ctx, tx, revID)
	if err != nil {
		return err
	}
	if r.State != StateDraft {
		return ErrNotDraft
	}
	if r.Rev == 1 {
		return ErrFirstRevision
	}
	_, err = tx.Exec(ctx, `DELETE FROM document_revisions WHERE id = $1::uuid`, revID)
	return err
}

// HistoryEntry: eine Zeile der Änderungshistorie.
type HistoryEntry struct {
	Rev    int
	At     time.Time
	Author string
	Note   string
}

// History: freigegebene und ersetzte Revisionen bis einschließlich uptoRev (0 = alle), älteste zuerst.
func (s Store) History(ctx context.Context, q Q, docID string, uptoRev int) ([]HistoryEntry, error) {
	rows, err := q.Query(ctx, `SELECT rev, released_at, released_name, change_note FROM document_revisions
		WHERE document_id = $1::uuid AND state IN ('released', 'superseded') AND ($2 = 0 OR rev <= $2) ORDER BY rev`, docID, uptoRev)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []HistoryEntry
	for rows.Next() {
		var h HistoryEntry
		if err := rows.Scan(&h.Rev, &h.At, &h.Author, &h.Note); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}
