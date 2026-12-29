//go:build integration

package document

import (
	"testing"
	"time"
)

// EnsureFormDocuments legt je Dokumentart genau ein Firmendokument an, auch beim zweiten Lauf.
func TestEnsureFormDocumentsTwice(t *testing.T) {
	s, ctx := testStore(t)
	for i := 0; i < 2; i++ {
		if err := EnsureFormDocuments(ctx, s, time.Now()); err != nil {
			t.Fatalf("Lauf %d: %v", i+1, err)
		}
	}
	for _, k := range formKindOrder {
		var n int
		if err := s.DB.QueryRow(ctx, `SELECT count(*) FROM documents WHERE kind = $1 AND scope = 'company' AND is_default`, k).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 1 {
			t.Errorf("%s: %d Firmendokumente statt 1", k, n)
		}
	}
}