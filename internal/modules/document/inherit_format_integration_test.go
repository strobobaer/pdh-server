//go:build integration

package document

import (
	"testing"

	"github.com/jackc/pgx/v5"

	"pdh/internal/modules/protocol"
)

// Stellt die Firmenvorlage das Format um, druckt eine freigegebene Ableitung mit eigenen Objekten erst wieder, wenn eine neue
// Revision geprüft und freigegeben ist. Bis dahin gilt die Firmenvorlage.
func TestBaseFormatChangeFallsBackUntilReviewed(t *testing.T) {
	s, ctx := testStore(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	base := companyDoc(t, s, ctx, nil)
	publishBinding(t, s, base, KindProtocolMaintenance)
	dv := derive(t, s, ctx, base)
	must(saveDef(t, s, ctx, dv.ID, func(d *Definition) {
		d.Pages[0].Body = append(d.Pages[0].Body, protocol.Element{Type: protocol.ElText, Text: "mein", Y: 150, W: 180, H: 5})
	}))
	release(t, s, ctx, rev(t, s, ctx, dv.ID, 1))
	must(tx(t, s, ctx, func(x pgx.Tx) error { return s.SetDefault(ctx, x, dv.ID, true) }))
	valid := func(want *Document, step string) *Revision {
		t.Helper()
		got, r, err := s.EffectiveFor(ctx, s.DB, KindProtocolMaintenance, Scope{UserID: systemUser})
		must(err)
		if got.ID != want.ID {
			t.Fatalf("%s: gilt %s statt %s", step, got.Number, want.Number)
		}
		return r
	}
	valid(dv, "vor dem Umstellen")

	next := func(id string, n int, f func(*Definition)) {
		t.Helper()
		must(tx(t, s, ctx, func(x pgx.Tx) error {
			r, err := s.NewRevision(ctx, x, id, "Format", alice)
			if err != nil {
				return err
			}
			d := clone(r.Def)
			f(&d)
			return s.SaveDraft(ctx, x, r.ID, d, "Format", nil, alice)
		}))
		release(t, s, ctx, rev(t, s, ctx, id, n))
	}
	for i, f := range []Format{FormatA4Landscape, A4Portrait} { // hin und zurück
		n := i + 2
		next(base.ID, n, func(d *Definition) { *d = Reformat(*d, f) })
		d, err := s.Get(ctx, s.DB, dv.ID)
		must(err)
		if !d.BaseReview || d.BaseReviewNote == "" {
			t.Fatalf("Format %s: Ableitung nicht zum Prüfen markiert", f.Orientation)
		}
		if r := valid(base, "bis zur Prüfung"); r.Def.Format != f {
			t.Fatalf("Firmenvorlage: %+v", r.Def.Format)
		}
		next(dv.ID, n, func(*Definition) {})
		r := valid(dv, "nach der Freigabe")
		e := findOwn(r.Def)
		if r.Def.Format != f || e == nil || e.W < f.W-30.05 || e.W > f.W-30 {
			t.Fatalf("Ableitung nach der Prüfung: %+v, eigenes Objekt %+v", r.Def.Format, e)
		}
		if d, err = s.Get(ctx, s.DB, dv.ID); err != nil || d.BaseReview {
			t.Fatalf("Hinweis bleibt nach der Freigabe: %v", err)
		}
	}
}

// Ein Entwurf, der beim Umstellen schon offen war, wird beim Einreichen auf das neue Format gebracht – auch ohne erneutes Speichern.
func TestBaseFormatChangeOpenDraft(t *testing.T) {
	s, ctx := testStore(t)
	base := companyDoc(t, s, ctx, nil)
	dv := derive(t, s, ctx, base)
	if err := saveDef(t, s, ctx, dv.ID, func(d *Definition) {
		d.Pages[0].Body = append(d.Pages[0].Body, protocol.Element{Type: protocol.ElText, Text: "mein", Y: 150, W: 180, H: 5})
	}); err != nil {
		t.Fatal(err)
	}
	if err := tx(t, s, ctx, func(x pgx.Tx) error {
		r, err := s.NewRevision(ctx, x, base.ID, "quer", alice)
		if err != nil {
			return err
		}
		return s.SaveDraft(ctx, x, r.ID, Reformat(r.Def, FormatA4Landscape), "quer", nil, alice)
	}); err != nil {
		t.Fatal(err)
	}
	release(t, s, ctx, rev(t, s, ctx, base.ID, 2))
	release(t, s, ctx, rev(t, s, ctx, dv.ID, 1))
	r := rev(t, s, ctx, dv.ID, 1)
	if e := findOwn(r.Def); e == nil || e.W != 267 || r.Overlay.BaseFormat == nil || *r.Overlay.BaseFormat != FormatA4Landscape {
		t.Fatalf("eigenes Objekt %+v, Format der Basis %+v", e, r.Overlay.BaseFormat)
	}
}
