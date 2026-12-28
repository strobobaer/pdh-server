package document

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"time"

	"github.com/jackc/pgx/v5"
)

// DraftStamp ist der Stand eines Entwurfs, den eine Person gesehen hat: Bearbeitungszeit und Fingerabdruck der wirksamen
// Fassung. Die Bearbeitungszeit allein genügt nicht – bei einer Ableitung ändert auch die Freigabe der Firmenvorlage den
// Inhalt. r ist die Revision, wie sie in der Datenbank steht (nicht schon mit der Basis zusammengesetzt). Zum Anzeigen vor
// der wirksamen Fassung rufen: ändert sich dazwischen die Basis, passt der Stand dann nicht und es wird nichts freigegeben.
func (s Store) DraftStamp(ctx context.Context, q Q, r *Revision) (string, error) {
	def, ov := r.Def, r.Overlay
	b, err := s.baseFor(ctx, q, r.DocumentID)
	if err != nil {
		return "", err
	}
	if b != nil {
		open, err := s.openFor(ctx, q, r.DocumentID, b.Override)
		if err != nil {
			return "", err
		}
		def = Resolve(b.Def, r.Overlay, open)
		ov = Diff(b.Def, def, open)
	}
	fp, err := revFingerprint(def, ov)
	if err != nil {
		return "", err
	}
	edited := ""
	if r.EditedAt != nil {
		edited = r.EditedAt.UTC().Format(time.RFC3339Nano)
	}
	sum := sha256.Sum256([]byte(edited + "|" + r.ChangeNote + "|" + fp))
	return hex.EncodeToString(sum[:]), nil
}

// SubmitRelease reicht einen Entwurf ein und gibt ihn in derselben Transaktion frei. stamp (Pflicht) ist der Stand aus
// DraftStamp, den die Person gesehen hat; weicht er unter der Zeilensperre ab, gilt ErrStale. Es gelten die Prüfungen von
// Submit und ReleaseChecked; decide entscheidet wie dort über Recht und Vier-Augen-Prinzip. Bei Mängeln oder einem Fehler
// muss der Aufrufer die Transaktion verwerfen – dann bleibt der Entwurf ein Entwurf.
func (s Store) SubmitRelease(ctx context.Context, tx pgx.Tx, revID string, a Actor, stamp string, validFrom time.Time, decide func(*Revision) (bool, error)) ([]Problem, error) {
	var docID string
	if err := tx.QueryRow(ctx, `SELECT COALESCE((SELECT document_id::text FROM document_revisions WHERE id = $1::uuid), '')`, revID).Scan(&docID); err != nil {
		return nil, err
	}
	if docID == "" {
		return nil, ErrNotFound
	}
	// erst die Basis, dann die Ableitung (Reihenfolge wie beim Speichern und Freigeben)
	if err := s.LockBase(ctx, tx, docID); err != nil {
		return nil, err
	}
	r, _, err := s.lockRev(ctx, tx, revID)
	if err != nil {
		return nil, err
	}
	if r.State != StateDraft {
		return nil, ErrNotDraft
	}
	cur, err := s.DraftStamp(ctx, tx, r)
	if err != nil {
		return nil, err
	}
	if stamp == "" || stamp != cur {
		return nil, ErrStale
	}
	if p, err := s.Submit(ctx, tx, revID, a); err != nil || len(p) > 0 {
		return p, err
	}
	return nil, s.release(ctx, tx, revID, a, "", false, validFrom, decide)
}
