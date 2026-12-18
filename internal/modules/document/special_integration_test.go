//go:build integration

package document

import (
	"sync"
	"testing"
	"time"
)

// Die mitgelieferten Dokumente von Schichtplan und Mail entstehen genau einmal, auch gleichzeitig und wiederholt,
// und die freigegebene Revision lässt sich lesen, prüfen und als wirksame Fassung auflösen.
func TestEnsureSpecialDocuments(t *testing.T) {
	s, ctx := testStore(t)
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := EnsureSpecialDocuments(ctx, s, time.Now()); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if err := EnsureSpecialDocuments(ctx, s, time.Now()); err != nil {
		t.Fatal(err)
	}
	for _, k := range []Kind{KindScheduleShift, KindMailProtocol, KindMailGeneral} {
		var n int
		if err := s.DB.QueryRow(ctx, `SELECT count(*) FROM documents WHERE kind = $1 AND scope = 'company' AND is_default`, string(k)).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 1 {
			t.Errorf("%s: %d Standarddokumente", k, n)
		}
		doc, rev, err := s.Effective(ctx, s.DB, k)
		if err != nil {
			t.Fatalf("%s: %v", k, err)
		}
		def, err := s.EffectiveDef(ctx, s.DB, doc, rev)
		if err != nil {
			t.Fatalf("%s: %v", k, err)
		}
		if probs := Validate(k, def); len(probs) > 0 {
			t.Errorf("%s: %v", k, probs)
		}
		want, _ := DefaultDefinition(k)
		a, _ := Canonical(def)
		b, _ := Canonical(want)
		if string(a) != string(b) {
			t.Errorf("%s: gespeicherte Fassung weicht von der mitgelieferten ab", k)
		}
	}
}
