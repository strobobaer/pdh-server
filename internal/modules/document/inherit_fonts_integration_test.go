//go:build integration

package document

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Beim Speichern einer Ableitung sind auch Schriften festgehalten, die nur noch in ihrem Overlay stehen: Gleichzeitiges
// Löschen (FOR UPDATE wie DesignImportFontDelete) wartet, bis gespeichert ist.
func TestDerivedDraftLocksOverlayFonts(t *testing.T) {
	s, ctx := testStore(t)
	const baseFont, ownFont = "f0000000000d1", "f0000000000d2"
	for _, k := range []string{baseFont, ownFont} {
		if _, err := s.DB.Exec(ctx, `INSERT INTO design_fonts (key, name, regular, active) VALUES ($1, 'ZZ Ableitung', '', true) ON CONFLICT (key) DO NOTHING`, k); err != nil {
			t.Fatal(err)
		}
	}
	base := companyDoc(t, s, ctx, nil)
	if err := tx(t, s, ctx, func(x pgx.Tx) error {
		r, err := s.NewRevision(ctx, x, base.ID, "Schrift", alice)
		if err != nil {
			return err
		}
		def := clone(r.Def)
		b := def.Pages[0].Body
		b[len(b)-1].Style.Font = baseFont // das gesperrte Objekt „Pflicht“
		return s.SaveDraft(ctx, x, r.ID, def, "Schrift", nil, alice)
	}); err != nil {
		t.Fatal(err)
	}
	release(t, s, ctx, rev(t, s, ctx, base.ID, 2))
	if err := tx(t, s, ctx, func(x pgx.Tx) error { return s.Publish(ctx, x, base.ID, false, true, false) }); err != nil {
		t.Fatal(err)
	}
	dv := derive(t, s, ctx, base)

	deletable := func(key string) bool {
		x, err := s.DB.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer x.Rollback(context.Background())
		_, err = x.Exec(ctx, `SELECT 1 FROM design_fonts WHERE key = $1 FOR UPDATE NOWAIT`, key)
		var pg *pgconn.PgError
		if err != nil && (!errors.As(err, &pg) || pg.Code != "55P03") {
			t.Fatal(err)
		}
		return err == nil
	}
	r := rev(t, s, ctx, dv.ID, 1)
	def := clone(r.Def)
	for i := range def.Pages[0].Body {
		if def.Pages[0].Body[i].Style.Font == baseFont {
			def.Pages[0].Body[i].Style.Font = ownFont
		}
	}
	if slices.Contains(def.Fonts(), baseFont) {
		t.Fatal("die Schrift der Basis soll nur im Overlay stehen")
	}
	if err := tx(t, s, ctx, func(x pgx.Tx) error {
		if err := s.SaveDraft(ctx, x, r.ID, def, "", nil, alice); err != nil {
			return err
		}
		for _, k := range []string{baseFont, ownFont} {
			if deletable(k) {
				t.Errorf("%s lässt sich während des Speicherns löschen", k)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if ov := rev(t, s, ctx, dv.ID, 1).Overlay.Fonts(); !slices.Contains(ov, baseFont) {
		t.Fatalf("Overlay ohne die Schrift der Basis: %v", ov)
	}
	if !deletable(baseFont) {
		t.Error("nach dem Speichern noch gesperrt")
	}

	// Schrift gibt es nicht mehr: Speichern meldet es
	def = clone(rev(t, s, ctx, dv.ID, 1).Def)
	def.Pages[0].Body[0].Style.Font = "f0000000000d3"
	r = rev(t, s, ctx, dv.ID, 1)
	if err := tx(t, s, ctx, func(x pgx.Tx) error { return s.SaveDraft(ctx, x, r.ID, def, "", r.EditedAt, alice) }); !errors.Is(err, ErrFontGone) {
		t.Errorf("gelöschte Schrift: %v", err)
	}
}
