//go:build integration

package document

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"pdh/internal/modules/protocol"
)

// publishBinding macht base zur verbindlichen Firmenvorlage der Art und stellt den alten Stand danach wieder her.
func publishBinding(t *testing.T, s Store, base *Document, k Kind) {
	t.Helper()
	ctx := context.Background()
	prev, _, perr := s.Effective(ctx, s.DB, k)
	t.Cleanup(func() {
		_, _ = s.DB.Exec(ctx, `UPDATE documents SET is_default = false, binding = false WHERE id = $1::uuid`, base.ID)
		if perr == nil && prev != nil {
			_, _ = s.DB.Exec(ctx, `UPDATE documents SET is_default = true, binding = $2 WHERE id = $1::uuid`, prev.ID, prev.Binding)
		}
	})
	if err := tx(t, s, ctx, func(x pgx.Tx) error { return s.Publish(ctx, x, base.ID, true, false, true) }); err != nil {
		t.Fatal(err)
	}
}

// K1: eine neue Revision einer Ableitung behält ihr Overlay; das Overlay einer Revision in Prüfung ist unveränderlich.
func TestNewRevisionKeepsOverlay(t *testing.T) {
	s, ctx := testStore(t)
	base := companyDoc(t, s, ctx, nil)
	dv := derive(t, s, ctx, base)
	if err := saveDef(t, s, ctx, dv.ID, func(d *Definition) {
		d.Pages[0].Body = append(d.Pages[0].Body, protocol.Element{Type: "text", Text: "mein", X: 1, Y: 1, W: 20, H: 5})
	}); err != nil {
		t.Fatal(err)
	}
	release(t, s, ctx, rev(t, s, ctx, dv.ID, 1))
	var nr *Revision
	if err := tx(t, s, ctx, func(x pgx.Tx) (err error) { nr, err = s.NewRevision(ctx, x, dv.ID, "weiter", alice); return err }); err != nil {
		t.Fatal(err)
	}
	var ov string
	if err := s.DB.QueryRow(ctx, `SELECT COALESCE(overlay::text, '') FROM document_revisions WHERE id = $1::uuid`, nr.ID).Scan(&ov); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ov, "mein") {
		t.Fatalf("das Overlay muss in die neue Revision übernommen werden: %q", ov)
	}
	found := false
	for _, e := range nr.Def.Pages[0].Body {
		found = found || e.Text == "mein"
	}
	if !found {
		t.Fatal("die Definition der neuen Revision muss die eigenen Objekte enthalten")
	}
	// einreichen, dann das Overlay direkt ändern: der Auslöser lehnt ab
	if err := tx(t, s, ctx, func(x pgx.Tx) error { _, err := s.Submit(ctx, x, nr.ID, alice); return err }); err != nil {
		t.Fatal(err)
	}
	_, err := s.DB.Exec(ctx, `UPDATE document_revisions SET overlay = '{"format":null}'::jsonb WHERE id = $1::uuid`, nr.ID)
	if err == nil || !isRefusal(err) {
		t.Fatalf("Overlay in Prüfung muss unveränderlich sein: %v", err)
	}
}

// W2: mit der Ausnahme „Objekte“ bearbeitete gesperrte Objekte behalten ihre Sperre; nach Ablauf gibt es keine Doppelten.
func TestObjectsExceptionNoDuplicatesAfterExpiry(t *testing.T) {
	s, ctx := testStore(t)
	base := companyDoc(t, s, ctx, nil)
	dv := derive(t, s, ctx, base)
	var eid string
	if err := tx(t, s, ctx, func(x pgx.Tx) (err error) {
		eid, err = s.RequestException(ctx, x, dv.ID, []string{ExceptionObjects}, "Text anpassen", 10, alice)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := tx(t, s, ctx, func(x pgx.Tx) error { _, err := s.DecideException(ctx, x, eid, true, 10, "ok", bob); return err }); err != nil {
		t.Fatal(err)
	}
	if err := saveDef(t, s, ctx, dv.ID, func(d *Definition) {
		for i := range d.Pages[0].Body {
			if d.Pages[0].Body[i].Lock {
				d.Pages[0].Body[i].Text = "Pflicht geändert"
			}
		}
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(ctx, `UPDATE document_exceptions SET valid_until = current_date - 1 WHERE id = $1::uuid`, eid); err != nil {
		t.Fatal(err)
	}
	doc, err := s.Get(ctx, s.DB, dv.ID)
	if err != nil {
		t.Fatal(err)
	}
	eff, err := s.EffectiveDef(ctx, s.DB, doc, rev(t, s, ctx, dv.ID, 1))
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range eff.Pages[0].Body {
		if e.Lock {
			n++
		}
		if strings.Contains(e.Text, "geändert") {
			t.Fatal("nach Ablauf muss das gesperrte Objekt wieder aus der Firmenvorlage kommen")
		}
	}
	want := 0
	for _, e := range rev(t, s, ctx, base.ID, 1).Def.Pages[0].Body {
		if e.Lock {
			want++
		}
	}
	if n != want {
		t.Fatalf("gesperrte Objekte: %d, erwartet %d (keine Doppelten)", n, want)
	}
}

// W5/W7: eine abgelaufene Ausnahme lässt die Ableitung auf die Firmenvorlage zurückfallen und markiert sie;
// gilt die Ableitung, nennt die Revision die Basisrevision.
func TestEffectiveForFallsBackAfterExceptionExpiry(t *testing.T) {
	s, ctx := testStore(t)
	base := companyDoc(t, s, ctx, []string{LockMasters})
	publishBinding(t, s, base, KindProtocolMaintenance)
	dv := derive(t, s, ctx, base)
	var eid string
	if err := tx(t, s, ctx, func(x pgx.Tx) (err error) {
		eid, err = s.RequestException(ctx, x, dv.ID, []string{LockMasters}, "Sonderformat", 10, alice)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := tx(t, s, ctx, func(x pgx.Tx) error { _, err := s.DecideException(ctx, x, eid, true, 10, "ok", bob); return err }); err != nil {
		t.Fatal(err)
	}
	if err := saveDef(t, s, ctx, dv.ID, func(d *Definition) { d.Masters[0].Margin -= 1 }); err != nil {
		t.Fatal(err)
	}
	release(t, s, ctx, rev(t, s, ctx, dv.ID, 1))
	if err := tx(t, s, ctx, func(x pgx.Tx) error { return s.SetDefault(ctx, x, dv.ID, true) }); err != nil {
		t.Fatal(err)
	}
	got, r, err := s.EffectiveFor(ctx, s.DB, KindProtocolMaintenance, Scope{UserID: systemUser})
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != dv.ID || r.BaseRev != 1 {
		t.Fatalf("die Ableitung gilt, mit Basisrevision 1: %s, Basisrevision %d", got.Number, r.BaseRev)
	}
	if _, err := s.DB.Exec(ctx, `UPDATE document_exceptions SET valid_until = current_date - 1 WHERE id = $1::uuid`, eid); err != nil {
		t.Fatal(err)
	}
	got, r, err = s.EffectiveFor(ctx, s.DB, KindProtocolMaintenance, Scope{UserID: systemUser})
	if err != nil {
		t.Fatal(err)
	}
	// Der abgelaufene Teil kommt wieder aus der Firmenvorlage; die Ableitung bleibt nutzbar, solange sie zur Basis passt.
	if got.ID != dv.ID || r.Def.Masters[0].Margin != rev(t, s, ctx, base.ID, 1).Def.Masters[0].Margin {
		t.Fatalf("nach Ablauf muss der Master wieder aus der Firmenvorlage kommen (%s)", got.Number)
	}
}

// W6: der Pflicht-Dokumentenkopf gilt auch für ein eigenständiges Dokument.
func TestStandaloneKeepsMandatoryHeader(t *testing.T) {
	s, ctx := testStore(t)
	base := companyDoc(t, s, ctx, nil)
	if rev(t, s, ctx, base.ID, 1).Def.Header.Style == HeaderOff {
		t.Skip("die Vorlage hat keinen Kopf")
	}
	publishBinding(t, s, base, KindProtocolMaintenance)
	own := newDocKind(t, s, ctx, KindProtocolMaintenance)
	err := saveDef(t, s, ctx, own.ID, func(d *Definition) { d.Header.Style = HeaderOff })
	if err == nil {
		t.Fatal("ein eigenständiges Dokument darf den Pflichtkopf nicht abschalten")
	}
}

// Kleinigkeit 1: wer die eigene Ausnahme selbst genehmigt, bekommt den Vermerk dazu.
func TestSelfApprovedExceptionNote(t *testing.T) {
	s, ctx := testStore(t)
	base := companyDoc(t, s, ctx, []string{LockMasters})
	dv := derive(t, s, ctx, base)
	var eid string
	if err := tx(t, s, ctx, func(x pgx.Tx) (err error) {
		eid, err = s.RequestException(ctx, x, dv.ID, []string{LockMasters}, "Sonderformat", 10, alice)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := tx(t, s, ctx, func(x pgx.Tx) error { _, err := s.DecideException(ctx, x, eid, true, 10, "ok", alice); return err }); err != nil {
		t.Fatal(err)
	}
	var note string
	if err := s.DB.QueryRow(ctx, `SELECT decision_note FROM document_exceptions WHERE id = $1::uuid`, eid).Scan(&note); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(note, SelfApprovedNote) {
		t.Fatalf("Vermerk fehlt: %q", note)
	}
}

// Kleinigkeit 3: verliert ein Firmendokument den Standard, endet auch die Verbindlichkeit.
func TestPublishResetsBindingOfReplacedDefault(t *testing.T) {
	s, ctx := testStore(t)
	a := companyDoc(t, s, ctx, nil)
	publishBinding(t, s, a, KindProtocolMaintenance)
	b := companyDoc(t, s, ctx, nil)
	if err := tx(t, s, ctx, func(x pgx.Tx) error { return s.Publish(ctx, x, b.ID, false, false, true) }); err != nil {
		t.Fatal(err)
	}
	var binding bool
	if err := s.DB.QueryRow(ctx, `SELECT binding FROM documents WHERE id = $1::uuid`, a.ID).Scan(&binding); err != nil {
		t.Fatal(err)
	}
	if binding {
		t.Fatal("das ersetzte Standarddokument darf nicht verbindlich bleiben")
	}
	t.Cleanup(func() { _, _ = s.DB.Exec(ctx, `UPDATE documents SET is_default = false WHERE id = $1::uuid`, b.ID) })
}

// Migration 399 ist wiederholbar.
func TestMigration399Twice(t *testing.T) {
	s, ctx := testStore(t)
	raw, err := os.ReadFile("../../../migrations/399_documents_inherit.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(ctx, string(raw)); err != nil {
		t.Fatalf("zweiter Lauf: %v", err)
	}
}