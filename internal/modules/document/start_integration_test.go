//go:build integration

package document

import (
	"testing"

	"github.com/jackc/pgx/v5"
)

// Nur Entwürfe ohne Seitengestaltung werden ergänzt, und nur einmal.
func TestRepairEmptyDraftsOnce(t *testing.T) {
	s, ctx := testStore(t)
	if _, err := RepairEmptyDrafts(ctx, s); err != nil { // Altbestand der Testdatenbank zuerst
		t.Fatal(err)
	}
	add := func(d Definition) string {
		doc := newDoc(t, s, ctx)
		if err := tx(t, s, ctx, func(x pgx.Tx) error {
			raw, err := marshalDef(d)
			if err != nil {
				return err
			}
			_, err = x.Exec(ctx, `UPDATE document_revisions SET definition = $2::jsonb WHERE document_id = $1::uuid`, doc.ID, raw)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return doc.ID
	}
	read := func(docID string) Definition {
		var raw []byte
		if err := s.DB.QueryRow(ctx, `SELECT definition FROM document_revisions WHERE document_id = $1::uuid`, docID).Scan(&raw); err != nil {
			t.Fatal(err)
		}
		d, err := Decode(raw)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	empty := add(Definition{Format: A4Portrait, Pages: []Page{{}}})
	own := def()
	own.Pages[0].Body = nz(nil) // eigene, absichtlich leere Seite mit Seitengestaltung
	kept := add(own)

	n, err := RepairEmptyDrafts(ctx, s)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("erster Lauf: %d ergänzt, erwartet 1", n)
	}
	same := func(a, b Definition) bool {
		x, _ := Canonical(a)
		y, _ := Canonical(b)
		return string(x) == string(y)
	}
	want, _ := StartDefinition(KindProtocolTime)
	if !same(read(empty), want) {
		t.Error("leerer Entwurf nicht mit der mitgelieferten Gestaltung ergänzt")
	}
	if !same(read(kept), own) {
		t.Error("eigener Entwurf wurde verändert")
	}
	if n, err = RepairEmptyDrafts(ctx, s); err != nil || n != 0 {
		t.Errorf("zweiter Lauf: %d, %v", n, err)
	}
}
