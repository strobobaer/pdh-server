//go:build integration

package document

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/modules/protocol"
)

// companyDoc legt eine freigegebene Firmenvorlage an (Art Wartungsprotokoll, damit die Zeitprotokolle unberührt bleiben).
func companyDoc(t *testing.T, s Store, ctx context.Context, locked []string) *Document {
	t.Helper()
	// Mitgelieferte Dokumente zuerst, damit sie die ersten Nummern bekommen (wie im Betrieb).
	if err := EnsureProtocolDocuments(ctx, s, time.Now()); err != nil {
		t.Fatal(err)
	}
	d := &Document{Kind: string(KindProtocolMaintenance), Name: fmt.Sprintf("Firma %d %d", time.Now().UnixNano(), seq.Add(1)), Scope: ScopeCompany, OwnerID: systemUser}
	df := clone(FromProtocolTemplate(protocol.Builtin(protocol.KindMaintenance)))
	df.Locked = locked
	if len(df.Pages) > 0 {
		df.Pages[0].Body = append(df.Pages[0].Body, protocol.Element{Type: "text", Text: "Pflicht", X: 5, Y: 5, W: 40, H: 5, Lock: true})
	}
	if err := tx(t, s, ctx, func(x pgx.Tx) error { return s.Create(ctx, x, d, df, alice) }); err != nil {
		t.Fatal(err)
	}
	release(t, s, ctx, rev(t, s, ctx, d.ID, 1))
	return d
}

func derive(t *testing.T, s Store, ctx context.Context, base *Document) *Document {
	t.Helper()
	d := &Document{Name: fmt.Sprintf("Ableitung %s %d", base.Number, seq.Add(1)), Scope: ScopePersonal, OwnerID: systemUser}
	if err := tx(t, s, ctx, func(x pgx.Tx) error { return s.Derive(ctx, x, base.ID, d, alice) }); err != nil {
		t.Fatal(err)
	}
	return d
}

func saveDef(t *testing.T, s Store, ctx context.Context, docID string, f func(*Definition)) error {
	t.Helper()
	r := rev(t, s, ctx, docID, 1)
	def := clone(r.Def)
	f(&def)
	return tx(t, s, ctx, func(x pgx.Tx) error { return s.SaveDraft(ctx, x, r.ID, def, "Test", nil, alice) })
}

func TestDeriveLockedSaveRefused(t *testing.T) {
	s, ctx := testStore(t)
	base := companyDoc(t, s, ctx, []string{LockMasters, LockFormat})
	dv := derive(t, s, ctx, base)
	// gesperrter Master: abgelehnt, auch über den Speicherweg der Schnittstelle (SaveDraft ist der einzige Weg)
	err := saveDef(t, s, ctx, dv.ID, func(d *Definition) { d.Masters[0].Margin += 4 })
	var le LockedError
	if !errors.As(err, &le) {
		t.Fatalf("gesperrter Master wurde nicht abgelehnt: %v", err)
	}
	// eigenes Objekt: erlaubt
	if err := saveDef(t, s, ctx, dv.ID, func(d *Definition) {
		d.Pages[0].Body = append(d.Pages[0].Body, protocol.Element{Type: "text", Text: "mein", X: 1, Y: 1, W: 20, H: 5})
	}); err != nil {
		t.Fatalf("eigenes Objekt wurde abgelehnt: %v", err)
	}
	// gesperrtes Objekt entfernen: abgelehnt
	err = saveDef(t, s, ctx, dv.ID, func(d *Definition) {
		var keep []protocol.Element
		for _, e := range d.Pages[0].Body {
			if !e.Lock {
				keep = append(keep, e)
			}
		}
		d.Pages[0].Body = keep
	})
	if !errors.As(err, &le) {
		t.Fatalf("entferntes gesperrtes Objekt wurde nicht abgelehnt: %v", err)
	}
}

func TestExceptionAllowsThenExpires(t *testing.T) {
	s, ctx := testStore(t)
	base := companyDoc(t, s, ctx, []string{LockMasters})
	dv := derive(t, s, ctx, base)
	change := func(d *Definition) { d.Masters[0].Margin += 4 }
	if err := saveDef(t, s, ctx, dv.ID, change); err == nil {
		t.Fatal("ohne Ausnahme muss der Master gesperrt sein")
	}
	var eid string
	if err := tx(t, s, ctx, func(x pgx.Tx) (err error) {
		eid, err = s.RequestException(ctx, x, dv.ID, []string{LockMasters}, "Sonderformat", 10, alice)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := saveDef(t, s, ctx, dv.ID, change); err == nil {
		t.Fatal("ein bloßer Antrag darf nichts freigeben")
	}
	if err := tx(t, s, ctx, func(x pgx.Tx) error { _, err := s.DecideException(ctx, x, eid, true, 10, "ok", bob); return err }); err != nil {
		t.Fatal(err)
	}
	if err := saveDef(t, s, ctx, dv.ID, change); err != nil {
		t.Fatalf("mit genehmigter Ausnahme muss es gehen: %v", err)
	}
	// Ablauf: der Teil ist wieder gesperrt, die Wirkung kommt wieder aus der Basis
	if _, err := s.DB.Exec(ctx, `UPDATE document_exceptions SET valid_until = current_date - 1 WHERE id = $1::uuid`, eid); err != nil {
		t.Fatal(err)
	}
	li, err := s.LockInfo(ctx, s.DB, dv.ID)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, k := range li.Locked {
		found = found || k == LockMasters
	}
	if !found {
		t.Fatalf("abgelaufene Ausnahme: Master muss wieder gesperrt sein, Sperren: %v", li.Locked)
	}
	r := rev(t, s, ctx, dv.ID, 1)
	doc, err := s.Get(ctx, s.DB, dv.ID)
	if err != nil {
		t.Fatal(err)
	}
	eff, err := s.EffectiveDef(ctx, s.DB, doc, r)
	if err != nil {
		t.Fatal(err)
	}
	br := rev(t, s, ctx, base.ID, 1)
	if eff.Masters[0].Margin != br.Def.Masters[0].Margin {
		t.Fatal("nach Ablauf muss der Master wieder aus der Firmenvorlage kommen")
	}
}

func TestStandaloneNeedsException(t *testing.T) {
	s, ctx := testStore(t)
	d := newDoc(t, s, ctx) // persönliches Dokument ohne Basis
	err := tx(t, s, ctx, func(x pgx.Tx) error {
		_, err := s.RequestException(ctx, x, d.ID, []string{LockMasters}, "x", 5, alice)
		return err
	})
	if !errors.Is(err, ErrBadException) {
		t.Fatalf("Sperre für ein eigenständiges Dokument muss abgelehnt werden: %v", err)
	}
	if err := tx(t, s, ctx, func(x pgx.Tx) error {
		_, err := s.RequestException(ctx, x, d.ID, []string{ExceptionStandalone}, "Sonderfall", 5, alice)
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func TestBaseChangeFlagsIncompatibleDerived(t *testing.T) {
	s, ctx := testStore(t)
	base := companyDoc(t, s, ctx, nil) // nichts gesperrt: alles kommt aus dem Overlay der Ableitung
	dv := derive(t, s, ctx, base)
	// Ableitung bekommt eine zweite Seitenart mit dem Master der Basis
	if err := saveDef(t, s, ctx, dv.ID, func(d *Definition) {
		d.Pages = append(d.Pages, Page{Master: d.Pages[0].Master})
	}); err != nil {
		t.Fatal(err)
	}
	release(t, s, ctx, rev(t, s, ctx, dv.ID, 1))
	// neue Basis-Revision: der Master heißt anders, die Seiten der Basis zeigen darauf
	var nr *Revision
	if err := tx(t, s, ctx, func(x pgx.Tx) (err error) {
		nr, err = s.NewRevision(ctx, x, base.ID, "Master umbenannt", alice)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	def := clone(nr.Def)
	old := def.Masters[0].Key
	def.Masters[0].Key = "neu"
	for i := range def.Pages {
		if def.Pages[i].Master == old {
			def.Pages[i].Master = "neu"
		}
	}
	if err := tx(t, s, ctx, func(x pgx.Tx) error { return s.SaveDraft(ctx, x, nr.ID, def, "Master umbenannt", nil, alice) }); err != nil {
		t.Fatal(err)
	}
	release(t, s, ctx, rev(t, s, ctx, base.ID, 2))
	got, err := s.Get(ctx, s.DB, dv.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !got.BaseReview || got.BaseReviewNote == "" {
		t.Fatalf("Ableitung muss auf „Basis geändert“ stehen: %+v", got.BaseReview)
	}
}

func TestDeriveRules(t *testing.T) {
	s, ctx := testStore(t)
	base := companyDoc(t, s, ctx, nil)
	dv := derive(t, s, ctx, base)
	// Ableiten von einer Ableitung: nicht möglich
	err := tx(t, s, ctx, func(x pgx.Tx) error {
		d := &Document{Name: "zweite Stufe", Scope: ScopePersonal, OwnerID: systemUser}
		return s.Derive(ctx, x, dv.ID, d, alice)
	})
	if err == nil {
		t.Fatal("eine Ableitung darf nicht weiter abgeleitet werden")
	}
	// Die Basis eines Dokuments ändert man nicht
	if _, err := s.DB.Exec(ctx, `UPDATE documents SET base_document_id = NULL WHERE id = $1::uuid`, dv.ID); err == nil {
		t.Fatal("die Basis einer Ableitung muss fest sein")
	}
}

func TestEffectiveForPrefersPersonalDefault(t *testing.T) {
	s, ctx := testStore(t)
	// Firmenstandard der Art wird für diesen Test ersetzt und danach wiederhergestellt
	prev, _, perr := s.Effective(ctx, s.DB, KindProtocolMaintenance)
	base := companyDoc(t, s, ctx, []string{LockMasters})
	t.Cleanup(func() {
		_, _ = s.DB.Exec(ctx, `UPDATE documents SET is_default = false, binding = false WHERE id = $1::uuid`, base.ID)
		if perr == nil && prev != nil {
			_, _ = s.DB.Exec(ctx, `UPDATE documents SET is_default = true, binding = $2 WHERE id = $1::uuid`, prev.ID, prev.Binding)
		}
	})
	if err := tx(t, s, ctx, func(x pgx.Tx) error { return s.Publish(ctx, x, base.ID, true, false, true) }); err != nil {
		t.Fatal(err)
	}
	// eine persönliche Ableitung ist Standard der Person und wird bevorzugt
	dv := derive(t, s, ctx, base)
	release(t, s, ctx, rev(t, s, ctx, dv.ID, 1))
	if err := tx(t, s, ctx, func(x pgx.Tx) error { return s.SetDefault(ctx, x, dv.ID, true) }); err != nil {
		t.Fatal(err)
	}
	got, _, err := s.EffectiveFor(ctx, s.DB, KindProtocolMaintenance, Scope{UserID: systemUser})
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != dv.ID {
		t.Fatalf("persönlicher Standard erwartet, bekommen: %s", got.Number)
	}
	// ohne Person gilt die Firmenvorlage
	got, _, err = s.EffectiveFor(ctx, s.DB, KindProtocolMaintenance, Scope{})
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != base.ID {
		t.Fatalf("Firmenvorlage erwartet, bekommen: %s", got.Number)
	}
	// ein verbindliches Firmendokument lässt ein eigenständiges persönliches Dokument nicht zu
	own := newDocKind(t, s, ctx, KindProtocolMaintenance)
	release(t, s, ctx, rev(t, s, ctx, own.ID, 1))
	if err := tx(t, s, ctx, func(x pgx.Tx) error { return s.SetDefault(ctx, x, own.ID, true) }); err != nil {
		t.Fatal(err)
	}
	got, _, err = s.EffectiveFor(ctx, s.DB, KindProtocolMaintenance, Scope{UserID: systemUser})
	if err != nil {
		t.Fatal(err)
	}
	if got.ID == own.ID {
		t.Fatal("ein eigenständiges Dokument gilt neben einer verbindlichen Firmenvorlage nur mit Ausnahme")
	}
}

func newDocKind(t *testing.T, s Store, ctx context.Context, k Kind) *Document {
	t.Helper()
	d := &Document{Kind: string(k), Name: fmt.Sprintf("Eigen %d %d", time.Now().UnixNano(), seq.Add(1)), Scope: ScopePersonal, OwnerID: systemUser}
	if err := tx(t, s, ctx, func(x pgx.Tx) error {
		return s.Create(ctx, x, d, clone(FromProtocolTemplate(protocol.Builtin(protocol.KindMaintenance))), alice)
	}); err != nil {
		t.Fatal(err)
	}
	return d
}
