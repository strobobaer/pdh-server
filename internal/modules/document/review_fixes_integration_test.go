//go:build integration

package document

import (
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// Nachbesserungen nach der unabhängigen Prüfung: erwartete Prüfsumme, erste Revision, Auslöser, Größenregeln.
func TestReviewFixesStore(t *testing.T) {
	s, ctx := testStore(t)
	d := newDoc(t, s, ctx)
	rev, err := s.Revision(ctx, s.DB, d.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	// K5: Revision 1 lässt sich nicht einzeln löschen
	if err := tx(t, s, ctx, func(x pgx.Tx) error { return s.DeleteDraft(ctx, x, rev.ID) }); !errors.Is(err, ErrFirstRevision) {
		t.Errorf("Revision 1 gelöscht: %v", err)
	}
	// K4: current_revision_id nur auf eine freigegebene Revision; neue Revision nie schon freigegeben
	if _, err := s.DB.Exec(ctx, `UPDATE documents SET current_revision_id = $2::uuid WHERE id = $1::uuid`, d.ID, rev.ID); !isRefusal(err) {
		t.Errorf("Entwurf als aktuell gesetzt: %v", err)
	}
	if _, err := s.DB.Exec(ctx, `INSERT INTO document_revisions (document_id, rev, state, definition, change_note, created_name)
		VALUES ($1::uuid, 2, 'released', '{}'::jsonb, 'x', 'T')`, d.ID); !isRefusal(err) {
		t.Errorf("freigegebene Revision direkt angelegt: %v", err)
	}
	// W4: falsche erwartete Prüfsumme -> ErrStale; richtige -> freigegeben
	if err := tx(t, s, ctx, func(x pgx.Tx) error { _, e := s.Submit(ctx, x, rev.ID, alice); return e }); err != nil {
		t.Fatal(err)
	}
	err = tx(t, s, ctx, func(x pgx.Tx) error {
		return s.ReleaseChecked(ctx, x, rev.ID, alice, "abc", time.Now(), func(*Revision) (bool, error) { return true, nil })
	})
	if !errors.Is(err, ErrStale) {
		t.Errorf("veraltete Prüfsumme: %v", err)
	}
	cur, _ := s.Revision(ctx, s.DB, d.ID, 1)
	err = tx(t, s, ctx, func(x pgx.Tx) error {
		return s.ReleaseChecked(ctx, x, rev.ID, alice, cur.Fingerprint, time.Now(), func(*Revision) (bool, error) { return false, nil })
	})
	if err != nil {
		t.Errorf("Freigabe mit richtiger Prüfsumme: %v", err)
	}
	// K3: alle Bearbeiter stehen in der Revision
	if len(cur.Editors) == 0 {
		t.Error("Bearbeiter nicht festgehalten")
	}
}

