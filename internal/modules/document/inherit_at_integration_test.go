//go:build integration

package document

import (
	"testing"

	"github.com/jackc/pgx/v5"
)

// EffectiveDefAt: ein offline begonnener Entwurf (App, D9d) bleibt auf dem geladenen Stand der Basis.
func TestEffectiveDefAtKeepsLoadedBase(t *testing.T) {
	s, ctx := testStore(t)
	base := companyDoc(t, s, ctx, []string{LockMasters})
	dv := derive(t, s, ctx, base)
	release(t, s, ctx, rev(t, s, ctx, dv.ID, 1))
	old := rev(t, s, ctx, base.ID, 1).Def.Masters[0].Margin
	if err := tx(t, s, ctx, func(x pgx.Tx) error {
		r, err := s.NewRevision(ctx, x, base.ID, "neu", alice)
		if err != nil {
			return err
		}
		def := clone(r.Def)
		def.Masters[0].Margin = old - 4
		return s.SaveDraft(ctx, x, r.ID, def, "neu", nil, alice)
	}); err != nil {
		t.Fatal(err)
	}
	doc, err := s.Get(ctx, s.DB, dv.ID)
	if err != nil {
		t.Fatal(err)
	}
	r := rev(t, s, ctx, dv.ID, 1)
	if _, err := s.EffectiveDefAt(ctx, s.DB, doc, r, 2); err == nil {
		t.Error("eine nicht freigegebene Fassung der Basis darf nicht gelten")
	}
	release(t, s, ctx, rev(t, s, ctx, base.ID, 2))
	now, err := s.EffectiveDef(ctx, s.DB, doc, r)
	if err != nil || now.Masters[0].Margin != old-4 {
		t.Fatalf("aktuell: %v %v", now.Masters[0].Margin, err)
	}
	loaded, err := s.EffectiveDefAt(ctx, s.DB, doc, r, 1)
	if err != nil || loaded.Masters[0].Margin != old {
		t.Fatalf("geladener Stand: %v %v", loaded.Masters[0].Margin, err)
	}
}
