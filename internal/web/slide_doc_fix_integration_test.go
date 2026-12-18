//go:build integration

package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"pdh/internal/modules/document"
)

// Beide Ausnahmen von der Löschsperre (Etikettenvorlagen label.% aus D5 und Folien aus D6) stehen in den
// Funktionen der Datenbank, die Sperre selbst bleibt (Wächter der Vereinigung beider Migrationen 410 und 415).
func TestSlideFreezeFunctionsKeepExceptions(t *testing.T) {
	e := newATEnv(t)
	var docFn, revFn string
	e.must(e.pool.QueryRow(e.ctx, `SELECT pg_get_functiondef('pdh_document_frozen()'::regprocedure)`).Scan(&docFn))
	e.must(e.pool.QueryRow(e.ctx, `SELECT pg_get_functiondef('pdh_document_revision_frozen()'::regprocedure)`).Scan(&revFn))
	for _, want := range []string{"label.%", "'slide'", "geprüften oder freigegebenen Revisionen"} {
		if !strings.Contains(docFn, want) {
			t.Errorf("pdh_document_frozen ohne %q", want)
		}
	}
	for _, want := range []string{"documents d WHERE d.id = OLD.document_id", "Eine freigegebene Revision ist unveränderlich", "overlay"} {
		if !strings.Contains(revFn, want) {
			t.Errorf("pdh_document_revision_frozen ohne %q", want)
		}
	}
	if strings.Contains(docFn+revFn, "slide_purge") {
		t.Error("der Schalter pdh.slide_purge ist entfallen und darf nicht mehr vorkommen")
	}
}

// Folien-Dokumente lassen sich nicht ableiten.
func TestSlideDocNoDerive(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	s := terminalSlide{Kind: slideKindText, Title: "D6 Derive " + e.sfx, Body: "x", DurationSeconds: 10, Active: true}
	e.must(h.saveTerminalSlide(e.ctx, &s))
	t.Cleanup(func() { e.must(h.deleteTerminalSlide(e.ctx, s.ID)) })
	tx, err := h.db.Begin(e.ctx)
	e.must(err)
	defer tx.Rollback(e.ctx) //nolint:errcheck // der Versuch wird zurückgerollt
	nd := &document.Document{Name: "Abgeleitet " + e.sfx, Scope: document.ScopeDepartment, DepartmentID: e.dept("D6Der")}
	if err := h.docStore().Derive(e.ctx, tx, s.DocumentID, nd, document.Actor{Name: "Test"}); err != document.ErrSlideNoDerive {
		t.Fatalf("Ableiten einer Folie: %v, want ErrSlideNoDerive", err)
	}
}

// Rechte an Folien-Dokumenten: nur forms.slides gestaltet und gibt frei; forms.create, forms.release und
// forms.admin genügen nicht (und schließen es nicht ein), die Einstellungen sehen nur Personen mit forms.slides.
func TestSlideDocRights(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	forms := e.user("d6RForms", "viewer", false)
	for _, p := range []string{permFormsView, permFormsCreate, permFormsRelease, permFormsAdmin} {
		e.grant(forms, p, "", true)
	}
	slides := e.user("d6RSlides", "viewer", false)
	e.grant(slides, permFormsSlides, "", true)
	e.warm()
	doc := &document.Document{Kind: string(document.KindSlide), Scope: document.ScopeCompany}
	other := &document.Document{Kind: string(document.KindProtocolMaintenance), Scope: document.ScopeCompany}
	req := func(uid string) *http.Request {
		u, _ := h.users.GetByID(e.ctx, uid)
		return withUser(httptest.NewRequest("GET", "/documents", nil), u)
	}
	for _, act := range []string{dactView, dactUse, dactEdit, dactSubmit, dactReview, dactRelease} {
		if ok, _ := h.docCan(req(forms), doc, act); ok {
			t.Errorf("Formular-Administrator ohne forms.slides darf %q an einer Folie", act)
		}
		if ok, why := h.docCan(req(slides), doc, act); !ok {
			t.Errorf("forms.slides überall darf %q an einer Folie nicht: %s", act, why)
		}
	}
	if ok, _ := h.docCan(req(slides), other, dactEdit); ok {
		t.Error("forms.slides darf ein Protokoll-Dokument ändern")
	}
	if ok, _ := h.docCan(req(forms), other, dactEdit); !ok {
		t.Error("forms.create überall darf ein Protokoll-Dokument nicht mehr ändern")
	}
}

// Wer eine Folie freigibt, ohne die Freigabe für den Bildschirmschoner zu haben, nimmt diese zurück (mit Verlauf).
func TestSlideDocReleaseRevokesSaver(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	s := terminalSlide{Kind: slideKindText, Title: "D6 Frei3 " + e.sfx, Body: "eins", DurationSeconds: 10, Active: true}
	e.must(h.saveTerminalSlide(e.ctx, &s))
	t.Cleanup(func() {
		e.exec(`DELETE FROM record_history WHERE ref_type = 'terminal_slide' AND ref_id = $1::uuid`, s.ID)
		e.must(h.deleteTerminalSlide(e.ctx, s.ID))
	})
	cur, err := h.getTerminalSlide(e.ctx, s.ID)
	e.must(err)
	e.exec(`UPDATE terminal_slides SET screensaver_release = true WHERE id = $1::uuid`, s.ID)
	rel := e.user("d6Rel", "viewer", false)
	e.grant(rel, permFormsSlides, "", true)
	withSaver := e.user("d6RelS", "viewer", false)
	e.grant(withSaver, permFormsSlides, "", true)
	e.grant(withSaver, permSaverRelease, "", true)
	e.warm()

	// Revision 2 als Entwurf vorbereiten, einreichen; freigegeben wird über den Handler der Seite
	prepare := func(body string) (rev int, fp string) {
		cur.Body = body
		tx, err := h.db.Begin(e.ctx)
		e.must(err)
		defer tx.Rollback(e.ctx) //nolint:errcheck // nach Commit wirkungslos
		actor := document.Actor{Name: "Test"}
		r, err := h.docStore().NewRevision(e.ctx, tx, cur.DocumentID, "Test", actor)
		e.must(err)
		e.must(h.docStore().SaveDraft(e.ctx, tx, r.ID, document.SlideLiveDefinition(liveOf(cur)), "Test", r.EditedAt, actor))
		if p, err := h.docStore().Submit(e.ctx, tx, r.ID, actor); err != nil || len(p) > 0 {
			t.Fatalf("einreichen: %v %v", err, p)
		}
		e.must(tx.QueryRow(e.ctx, `SELECT fingerprint FROM document_revisions WHERE id = $1::uuid`, r.ID).Scan(&fp))
		e.must(tx.Commit(e.ctx))
		return r.Rev, fp
	}
	release := func(uid string, rev int, fp string) int {
		u, _ := h.users.GetByID(e.ctx, uid)
		r := httptest.NewRequest("POST", "/documents/"+cur.DocumentID+"/revisions/"+strconv.Itoa(rev)+"/release", strings.NewReader(url.Values{"fp": {fp}}.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("id", cur.DocumentID)
		rctx.URLParams.Add("rev", strconv.Itoa(rev))
		r = withUser(r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx)), u)
		w := httptest.NewRecorder()
		h.DocumentRelease(w, r)
		return w.Code
	}
	// Eine Person sieht den Stand T0, eine andere gibt eine neue Revision frei: „Freigeben“ mit T0 wird abgelehnt (409)
	e.exec(`UPDATE terminal_slides SET screensaver_release = false WHERE id = $1::uuid`, s.ID)
	t0 := srVersion(e, h, s.ID)
	rev0, fp0 := prepare("eins-b")
	if c := release(rel, rev0, fp0); c != http.StatusSeeOther {
		t.Fatalf("Freigabe ohne Schoner-Recht: %d", c)
	}
	if c, _ := srPost(e, h, withSaver, s.ID, "/terminal-slides/"+s.ID+"/schoner", url.Values{"on": {"1"}, "v": {t0}}); c != http.StatusConflict {
		t.Fatalf("Freigabe für den Schoner mit altem Stand: %d, want 409", c)
	}
	if srReleased(e, s.ID) {
		t.Fatal("mit altem Stand freigegeben")
	}
	e.exec(`UPDATE terminal_slides SET screensaver_release = true WHERE id = $1::uuid`, s.ID)
	rev, fp := prepare("zwei")
	if c := release(withSaver, rev, fp); c != http.StatusSeeOther {
		t.Fatalf("Freigabe mit Schoner-Recht: %d", c)
	}
	if !srReleased(e, s.ID) {
		t.Error("die Freigabe für den Schoner wurde trotz Recht zurückgenommen")
	}
	rev, fp = prepare("drei")
	if c := release(rel, rev, fp); c != http.StatusSeeOther {
		t.Fatalf("Freigabe ohne Schoner-Recht: %d", c)
	}
	if srReleased(e, s.ID) {
		t.Error("die Freigabe für den Schoner blieb nach der Freigabe ohne das Recht bestehen")
	}
	if mustInt(e, `SELECT count(*) FROM record_history WHERE ref_type = 'terminal_slide' AND ref_id = $1::uuid AND field_name = 'screensaver_release'`, s.ID) < 1 {
		t.Error("kein Verlaufseintrag zur zurückgenommenen Freigabe")
	}
}
