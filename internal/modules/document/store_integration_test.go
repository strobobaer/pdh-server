//go:build integration

// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration ./internal/modules/document/
package document

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"pdh/internal/modules/protocol"
	"pdh/pkg/database"
)

// Der Systembenutzer aus Migration 072 dient als Eigentümer der Testdokumente.
const systemUser = "00000000-0000-4000-8000-00000000d0d1"

var seq atomic.Int64

func testStore(t *testing.T) (Store, context.Context) {
	t.Helper()
	dsn := os.Getenv("PDH_TEST_DSN")
	if dsn == "" {
		t.Skip("PDH_TEST_DSN nicht gesetzt")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if err := database.RunMigrations(ctx, pool, "../../../migrations"); err != nil {
		t.Fatal(err)
	}
	return Store{DB: pool}, ctx
}

func tx(t *testing.T, s Store, ctx context.Context, f func(pgx.Tx) error) error {
	t.Helper()
	x, err := s.DB.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer x.Rollback(ctx)
	if err := f(x); err != nil {
		return err
	}
	return x.Commit(ctx)
}

func def() Definition { return FromProtocolTemplate(protocol.Builtin(protocol.KindTime)) }

var (
	alice = Actor{ID: systemUser, Name: "Alice"}
	bob   = Actor{ID: systemUser, Name: "Bob"}
)

// newDoc legt ein persönliches Testdokument mit Entwurf Revision 1 an.
func newDoc(t *testing.T, s Store, ctx context.Context) *Document {
	t.Helper()
	d := &Document{Kind: string(KindProtocolTime), Name: fmt.Sprintf("Test %d %d", time.Now().UnixNano(), seq.Add(1)),
		Scope: ScopePersonal, OwnerID: systemUser}
	if err := tx(t, s, ctx, func(x pgx.Tx) error { return s.Create(ctx, x, d, def(), alice) }); err != nil {
		t.Fatal(err)
	}
	return d
}

func rev(t *testing.T, s Store, ctx context.Context, docID string, n int) *Revision {
	t.Helper()
	r, err := s.Revision(ctx, s.DB, docID, n)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func release(t *testing.T, s Store, ctx context.Context, r *Revision) {
	t.Helper()
	err := tx(t, s, ctx, func(x pgx.Tx) error {
		if p, err := s.Submit(ctx, x, r.ID, alice); err != nil || len(p) > 0 {
			return fmt.Errorf("einreichen: %v %v", err, p)
		}
		return s.Release(ctx, x, r.ID, bob, false, time.Now())
	})
	if err != nil {
		t.Fatal(err)
	}
}

func isRefusal(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == "P0001"
}

func TestRevisionLifecycle(t *testing.T) {
	s, ctx := testStore(t)
	d := newDoc(t, s, ctx)
	if !strings.HasPrefix(d.Number, "FB-") {
		t.Fatal(d.Number)
	}
	r1 := rev(t, s, ctx, d.ID, 1)
	if r1.State != StateDraft {
		t.Fatal(r1.State)
	}
	// einreichen, zurückgeben (Grund Pflicht), wieder einreichen, freigeben
	if err := tx(t, s, ctx, func(x pgx.Tx) error { _, err := s.Submit(ctx, x, r1.ID, alice); return err }); err != nil {
		t.Fatal(err)
	}
	if err := tx(t, s, ctx, func(x pgx.Tx) error { return s.Return(ctx, x, r1.ID, " ", bob) }); !errors.Is(err, ErrNoteNeeded) {
		t.Fatalf("Zurückgeben ohne Grund: %v", err)
	}
	if err := tx(t, s, ctx, func(x pgx.Tx) error { return s.Return(ctx, x, r1.ID, "Logo fehlt", bob) }); err != nil {
		t.Fatal(err)
	}
	if got := rev(t, s, ctx, d.ID, 1); got.State != StateDraft || !strings.Contains(got.ReturnNote, "Logo fehlt") || got.Fingerprint != "" {
		t.Fatalf("zurückgegeben: %+v", got)
	}
	release(t, s, ctx, r1)
	got := rev(t, s, ctx, d.ID, 1)
	if got.State != StateReleased || got.Fingerprint == "" || got.ReleasedName != "Bob" || got.ValidFrom == nil {
		t.Fatalf("freigegeben: %+v", got)
	}
	// neue Revision: Pflichtvermerk, nur eine offene
	if err := tx(t, s, ctx, func(x pgx.Tx) error { _, err := s.NewRevision(ctx, x, d.ID, "", alice); return err }); !errors.Is(err, ErrNoteNeeded) {
		t.Fatalf("Revision ohne Vermerk: %v", err)
	}
	var r2 *Revision
	if err := tx(t, s, ctx, func(x pgx.Tx) (err error) { r2, err = s.NewRevision(ctx, x, d.ID, "Rand verbreitert", alice); return }); err != nil {
		t.Fatal(err)
	}
	if r2.Rev != 2 || r2.State != StateDraft || r2.ChangeNote != "Rand verbreitert" {
		t.Fatalf("Revision 2: %+v", r2)
	}
	if err := tx(t, s, ctx, func(x pgx.Tx) error { _, err := s.NewRevision(ctx, x, d.ID, "noch eine", alice); return err }); !errors.Is(err, ErrOpenRevision) {
		t.Fatalf("zweite offene Revision: %v", err)
	}
	release(t, s, ctx, r2)
	if a := rev(t, s, ctx, d.ID, 1); a.State != StateSuperseded || a.SupersededByRev != 2 {
		t.Fatalf("Revision 1 nicht ersetzt: %+v", a)
	}
	doc, _ := s.Get(ctx, s.DB, d.ID)
	if doc.CurrentRev != 2 || doc.OpenRev != 0 {
		t.Fatalf("Dokument: %+v", doc)
	}
	h, err := s.History(ctx, s.DB, d.ID, 1)
	if err != nil || len(h) != 1 || h[0].Rev != 1 {
		t.Fatalf("Historie bis Rev. 1: %v %v", h, err)
	}
	if h, _ = s.History(ctx, s.DB, d.ID, 0); len(h) != 2 {
		t.Fatalf("Historie: %v", h)
	}
}

func TestDocumentRevisionFrozen(t *testing.T) {
	s, ctx := testStore(t)
	d := newDoc(t, s, ctx)
	r1 := rev(t, s, ctx, d.ID, 1)
	release(t, s, ctx, r1)
	exec := func(sql string, a ...any) error { _, err := s.DB.Exec(ctx, sql, a...); return err }
	for name, sql := range map[string]string{
		"Definition ändern":  `UPDATE document_revisions SET definition = '{}'::jsonb WHERE document_id = $1::uuid`,
		"Vermerk ändern":     `UPDATE document_revisions SET change_note = 'x' WHERE document_id = $1::uuid`,
		"zurück zum Entwurf": `UPDATE document_revisions SET state = 'draft' WHERE document_id = $1::uuid`,
		"löschen":            `DELETE FROM document_revisions WHERE document_id = $1::uuid`,
		"Ersetzen + Zusatz":  `UPDATE document_revisions SET state = 'superseded', superseded_at = now(), superseded_by_rev = 2, edited_name = 'x' WHERE document_id = $1::uuid`,
		"Dokument löschen":   `DELETE FROM documents WHERE id = $1::uuid`,
		"Nummer ändern":      `UPDATE documents SET doc_number = 'XX-1' WHERE id = $1::uuid`,
		"Art ändern":         `UPDATE documents SET kind = 'protocol.maintenance' WHERE id = $1::uuid`,
	} {
		if err := exec(sql, d.ID); !isRefusal(err) {
			t.Errorf("%s: nicht abgelehnt (%v)", name, err)
		}
	}
	// Ersetzen allein geht
	if err := exec(`UPDATE document_revisions SET state = 'superseded', superseded_at = now(), superseded_by_rev = 2 WHERE document_id = $1::uuid`, d.ID); err != nil {
		t.Fatalf("Ersetzen: %v", err)
	}
	// ersetzte Revision gar nicht mehr
	if err := exec(`UPDATE document_revisions SET change_note = 'x' WHERE document_id = $1::uuid`, d.ID); !isRefusal(err) {
		t.Errorf("ersetzte änderbar: %v", err)
	}
}

func TestFingerprintMismatchRefused(t *testing.T) {
	s, ctx := testStore(t)
	d := newDoc(t, s, ctx)
	r1 := rev(t, s, ctx, d.ID, 1)
	if err := tx(t, s, ctx, func(x pgx.Tx) error { _, err := s.Submit(ctx, x, r1.ID, alice); return err }); err != nil {
		t.Fatal(err)
	}
	// in Prüfung lässt sich die Definition per SQL nicht ändern
	if _, err := s.DB.Exec(ctx, `UPDATE document_revisions SET definition = '{"schema":1}'::jsonb WHERE id = $1::uuid`, r1.ID); !isRefusal(err) {
		t.Fatalf("Definition in Prüfung änderbar: %v", err)
	}
	// ein Entwurf mit Fehlern wird nicht eingereicht
	d2 := newDoc(t, s, ctx)
	r := rev(t, s, ctx, d2.ID, 1)
	bad := def()
	bad.Pages[0].Body[0].Text = "{gibtsnicht}"
	if err := tx(t, s, ctx, func(x pgx.Tx) error { return s.SaveDraft(ctx, x, r.ID, bad, "", r.EditedAt, alice) }); err != nil {
		t.Fatal(err)
	}
	var probs []Problem
	if err := tx(t, s, ctx, func(x pgx.Tx) (err error) { probs, err = s.Submit(ctx, x, r.ID, alice); return }); err != nil || len(probs) == 0 {
		t.Fatalf("Einreichen mit Fehler: %v %v", probs, err)
	}
	if got := rev(t, s, ctx, d2.ID, 1); got.State != StateDraft {
		t.Fatal(got.State)
	}
}

func TestReleaseRace(t *testing.T) {
	s, ctx := testStore(t)
	d := newDoc(t, s, ctx)
	r1 := rev(t, s, ctx, d.ID, 1)
	if err := tx(t, s, ctx, func(x pgx.Tx) error { _, err := s.Submit(ctx, x, r1.ID, alice); return err }); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	var ok, notReview atomic.Int32
	var other atomic.Value
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			x, err := s.DB.Begin(ctx)
			if err != nil {
				other.Store(err)
				return
			}
			defer x.Rollback(ctx)
			err = s.Release(ctx, x, r1.ID, bob, false, time.Now())
			if err == nil {
				err = x.Commit(ctx)
			}
			switch {
			case err == nil:
				ok.Add(1)
			case errors.Is(err, ErrNotReview):
				notReview.Add(1)
			default:
				other.Store(err)
			}
		}()
	}
	wg.Wait()
	if v := other.Load(); v != nil {
		t.Fatal(v)
	}
	if ok.Load() != 1 || notReview.Load() != 19 {
		t.Fatalf("Freigaben: %d, abgewiesen: %d", ok.Load(), notReview.Load())
	}
	var n int
	_ = s.DB.QueryRow(ctx, `SELECT count(*) FROM document_revisions WHERE document_id = $1::uuid AND state = 'released'`, d.ID).Scan(&n)
	if n != 1 {
		t.Fatalf("freigegebene Revisionen: %d", n)
	}
}

func TestSaveDraftStale(t *testing.T) {
	s, ctx := testStore(t)
	d := newDoc(t, s, ctx)
	r := rev(t, s, ctx, d.ID, 1)
	if err := tx(t, s, ctx, func(x pgx.Tx) error { return s.SaveDraft(ctx, x, r.ID, def(), "", r.EditedAt, alice) }); err != nil {
		t.Fatal(err)
	}
	// zweiter Speichern mit dem alten Stand: veraltet
	if err := tx(t, s, ctx, func(x pgx.Tx) error { return s.SaveDraft(ctx, x, r.ID, def(), "", r.EditedAt, bob) }); !errors.Is(err, ErrStale) {
		t.Fatalf("veralteter Stand: %v", err)
	}
	r = rev(t, s, ctx, d.ID, 1)
	if err := tx(t, s, ctx, func(x pgx.Tx) error { return s.SaveDraft(ctx, x, r.ID, def(), "", r.EditedAt, bob) }); err != nil {
		t.Fatal(err)
	}
	// NUL im Text: abgelehnt, bevor die Datenbank es sieht
	bad := def()
	bad.Pages[0].Body[0].Text = "a\x00b"
	r = rev(t, s, ctx, d.ID, 1)
	if err := tx(t, s, ctx, func(x pgx.Tx) error { return s.SaveDraft(ctx, x, r.ID, bad, "", r.EditedAt, bob) }); err == nil {
		t.Fatal("Nullzeichen gespeichert")
	}
}

func TestNumbersParallel(t *testing.T) {
	s, ctx := testStore(t)
	var mu sync.Mutex
	seen := map[string]bool{}
	var wg sync.WaitGroup
	var failed atomic.Value
	for range 50 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			d := &Document{Kind: string(KindProtocolTime), Name: fmt.Sprintf("Par %d %d", time.Now().UnixNano(), seq.Add(1)), Scope: ScopePersonal, OwnerID: systemUser}
			x, err := s.DB.Begin(ctx)
			if err != nil {
				failed.Store(err)
				return
			}
			defer x.Rollback(ctx)
			if err = s.Create(ctx, x, d, def(), alice); err == nil {
				err = x.Commit(ctx)
			}
			if err != nil {
				failed.Store(err)
				return
			}
			mu.Lock()
			defer mu.Unlock()
			if seen[d.Number] {
				failed.Store(fmt.Errorf("doppelte Nummer %s", d.Number))
			}
			seen[d.Number] = true
		}()
	}
	wg.Wait()
	if v := failed.Load(); v != nil {
		t.Fatal(v)
	}
}

func TestEnsureProtocolDocumentsTwice(t *testing.T) {
	s, ctx := testStore(t)
	var wg sync.WaitGroup
	var failed atomic.Value
	for range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := EnsureProtocolDocuments(ctx, s, time.Now()); err != nil {
				failed.Store(err)
			}
		}()
	}
	wg.Wait()
	if v := failed.Load(); v != nil {
		t.Fatal(v)
	}
	if err := EnsureProtocolDocuments(ctx, s, time.Now()); err != nil {
		t.Fatal(err)
	}
	list, err := s.List(ctx, s.DB, Filter{Scope: ScopeCompany})
	if err != nil {
		t.Fatal(err)
	}
	var mnum, tnum string
	counts := map[string]int{}
	for _, d := range list {
		if strings.HasPrefix(d.Name, "Firma ") {
			continue // Firmenvorlagen aus den Vererbungs-Tests (inherit_integration_test.go)
		}
		if d.Kind == string(KindSlide) {
			continue // Folien des Infobildschirms (Migration 415): Firmendokumente, aber keine Protokollvorlagen
		}
		counts[d.Kind]++
		if d.Kind == string(KindProtocolMaintenance) {
			mnum = d.Number
		} else {
			tnum = d.Number
		}
		if d.CurrentRev != 1 || !d.IsDefault {
			t.Fatalf("%s: %+v", d.Number, d)
		}
	}
	if counts[string(KindProtocolMaintenance)] != 1 || counts[string(KindProtocolTime)] != 1 || mnum >= tnum {
		t.Fatalf("Firmendokumente: %v %s %s", counts, mnum, tnum)
	}
	// Revision 1 trägt die Programmfassung, übernommen von „System“
	var docID string
	for _, d := range list {
		if d.Kind == string(KindProtocolMaintenance) && !strings.HasPrefix(d.Name, "Firma ") {
			docID = d.ID
		}
	}
	r := rev(t, s, ctx, docID, 1)
	if r.State != StateReleased || r.ReleasedName != "System" || r.ChangeNote != ProtocolImportNote {
		t.Fatalf("Revision 1: %+v", r)
	}
	tpl, _ := r.Def.ProtocolTemplate("k", protocol.KindMaintenance, "n")
	want := protocol.Builtin(protocol.KindMaintenance)
	if len(tpl.Body) != len(want.Body) || tpl.Margin != want.Margin {
		t.Fatal("Definition weicht von der Programmfassung ab")
	}
}

func TestDocumentUsesAppendOnly(t *testing.T) {
	s, ctx := testStore(t)
	d := newDoc(t, s, ctx)
	if err := s.RecordUse(ctx, s.DB, Use{DocumentID: d.ID, Revision: 1, Output: "pdf", By: alice}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(ctx, `UPDATE document_uses SET count = 5 WHERE document_id = $1::uuid`, d.ID); !isRefusal(err) {
		t.Fatalf("Änderung: %v", err)
	}
	if _, err := s.DB.Exec(ctx, `DELETE FROM document_uses WHERE document_id = $1::uuid`, d.ID); !isRefusal(err) {
		t.Fatalf("Löschen: %v", err)
	}
	uses, _, err := s.Uses(ctx, s.DB, d.ID, 10)
	if err != nil || len(uses) != 1 {
		t.Fatalf("Verwendungen: %v %v", uses, err)
	}
}

func TestDraftOnlyDocumentDeletable(t *testing.T) {
	s, ctx := testStore(t)
	d := newDoc(t, s, ctx)
	if err := tx(t, s, ctx, func(x pgx.Tx) error { return s.DeleteDocument(ctx, x, d.ID) }); err != nil {
		t.Fatalf("reines Entwurfsdokument: %v", err)
	}
	if _, err := s.Get(ctx, s.DB, d.ID); !errors.Is(err, ErrNotFound) {
		t.Fatal("nicht gelöscht")
	}
}

func TestProtocolShaBackfillAndFrozen(t *testing.T) {
	s, ctx := testStore(t)
	pdf := []byte("%PDF-1.4 test " + fmt.Sprint(time.Now().UnixNano()))
	var id string
	err := s.DB.QueryRow(ctx, `INSERT INTO protocols (kind, number, version, state, title, template, data, pdf, pdf_name, released_at, released_name)
		VALUES ('time', $1, 1, 'released', 't', '{}'::jsonb, '{}'::jsonb, $2, 'x.pdf', now(), 'Test') RETURNING id::text`,
		fmt.Sprintf("ZP-SHA-%d", time.Now().UnixNano()), pdf).Scan(&id)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(pdf)
	good := hex.EncodeToString(sum[:])
	if _, err := s.DB.Exec(ctx, `UPDATE protocols SET pdf_sha256 = 'abc' WHERE id = $1::uuid`, id); !isRefusal(err) {
		t.Fatalf("falsche Prüfsumme: %v", err)
	}
	if _, err := s.DB.Exec(ctx, `UPDATE protocols SET pdf_sha256 = $2 WHERE id = $1::uuid`, id, good); err != nil {
		t.Fatalf("richtige Prüfsumme: %v", err)
	}
	if _, err := s.DB.Exec(ctx, `UPDATE protocols SET pdf_sha256 = $2 WHERE id = $1::uuid`, id, flipHex(good)); !isRefusal(err) {
		t.Fatalf("Prüfsumme überschrieben: %v", err)
	}
	if _, err := s.DB.Exec(ctx, `UPDATE protocols SET document_revision = 2 WHERE id = $1::uuid`, id); !isRefusal(err) {
		t.Fatalf("Revision geändert: %v", err)
	}
}

func TestMigrationsTwice(t *testing.T) {
	s, ctx := testStore(t)
	for _, f := range []string{"396_documents", "397_forms_permissions", "398_documents_hardening", "415_slide_documents", "416_slide_rights"} {
		b, err := os.ReadFile("../../../migrations/" + f + ".up.sql")
		if err != nil {
			t.Fatal(err)
		}
		for i := range 2 {
			if _, err := s.DB.Exec(ctx, string(b)); err != nil {
				t.Fatalf("%s, Lauf %d: %v", f, i+1, err)
			}
		}
	}
}

// flipHex ändert das letzte Zeichen sicher (sonst ist die Prüfsumme in 1 von 16 Fällen unverändert).
func flipHex(s string) string {
	if s[len(s)-1] == '0' {
		return s[:len(s)-1] + "1"
	}
	return s[:len(s)-1] + "0"
}
