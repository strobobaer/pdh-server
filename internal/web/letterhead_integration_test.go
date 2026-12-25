//go:build integration

// Firmenweiter Kopf und Fuß (0.82.422). Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run Letterhead ./internal/web/
package web

import (
	"bytes"
	"context"
	"net/http"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/go-pdf/fpdf"

	"pdh/internal/core/users"
	"pdh/internal/modules/document"
	"pdh/internal/modules/protocol"
)

// releaseLetterhead gibt eine neue Revision des Firmenkopfs (Hochformat) mit einer Zeile mehr frei.
func releaseLetterhead(e *fdEnv, text string) *document.Document {
	e.t.Helper()
	s := e.h.docStore()
	doc, _, err := s.Effective(e.ctx, e.pool, document.KindLetterheadPortrait)
	e.must(err)
	a := document.Actor{ID: e.adm, Name: "Admin"}
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer tx.Rollback(e.ctx) //nolint:errcheck // nach Commit wirkungslos
	rev, err := s.NewRevision(e.ctx, tx, doc.ID, text, a)
	e.must(err)
	def := rev.Def
	def.Masters[0].Header = append(def.Masters[0].Header, protocol.Element{ID: "neu" + strconv.Itoa(len(def.Masters[0].Header)), Type: protocol.ElText, Text: text, Y: 20, W: 55, H: 4})
	e.must(s.SaveDraft(e.ctx, tx, rev.ID, def, text, nil, a))
	problems, err := s.Submit(e.ctx, tx, rev.ID, a)
	e.must(err)
	if len(problems) > 0 {
		e.t.Fatalf("Prüfung: %v", problems)
	}
	e.must(s.Release(e.ctx, tx, rev.ID, a, true, time.Now().AddDate(0, 0, -1)))
	e.must(tx.Commit(e.ctx))
	return doc
}

func TestLetterheadReachesReleasedTemplatesButNotFixedPrintouts(t *testing.T) {
	e := newFDEnv(t)
	fpdf.SetDefaultCatalogSort(true)
	fpdf.SetDefaultModificationDate(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	t.Cleanup(func() { fpdf.SetDefaultCatalogSort(false); fpdf.SetDefaultModificationDate(time.Time{}) })
	e.must(document.EnsureLetterheadDocuments(e.ctx, e.h.docStore(), time.Now().AddDate(0, 0, -2)))

	// Vorlage, die vor dem neuen Firmenkopf freigegeben wurde
	form, err := e.h.docStore().Get(e.ctx, e.pool, e.docID)
	e.must(err)
	rev, err := e.h.docStore().Revision(e.ctx, e.pool, e.docID, form.CurrentRev)
	e.must(err)
	tpl, err := rev.Def.ProtocolTemplate("", "", "FF")
	e.must(err)
	render := func() []byte {
		out, err := e.h.renderPrint(e.ctx, e.pool, tpl, protocol.Data{Fields: map[string]string{"date": "01.01.2026"}}, protocol.Stamp{Number: "FB-1"},
			protocol.RenderOptions{CreationDate: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}, "")
		e.must(err)
		return out
	}
	e.rt.Get("/forms/instances/{id}/pdf", e.h.FormInstPDFFile)
	iid := e.submit(e.user) // festgeschriebenes Formular
	stored := func() []byte {
		rec := e.do(e.user, http.MethodGet, "/forms/instances/"+iid+"/pdf", nil, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("PDF: HTTP %d", rec.Code)
		}
		return rec.Body.Bytes()
	}
	before, fixed := render(), stored()
	if !bytes.Equal(before, render()) {
		t.Fatal("Vergleich nicht möglich: zweimal dasselbe ergibt verschiedene Blätter")
	}
	releaseLetterhead(e, "Neuer Firmenkopf")
	if bytes.Equal(before, render()) {
		t.Fatal("die früher freigegebene Vorlage druckt nicht den neuen Firmenkopf")
	}
	if !bytes.Equal(fixed, stored()) {
		t.Fatal("der festgeschriebene Ausdruck hat sich geändert")
	}
	tpl.HeadMode, tpl.FootMode = protocol.FrameOwn, protocol.FrameOwn
	own := render()
	releaseLetterhead(e, "Noch ein Kopf")
	if !bytes.Equal(own, render()) {
		t.Fatal("eigener Kopf folgt dem Firmenkopf")
	}
}

func TestLetterheadRightIsCompanyWide(t *testing.T) {
	e := newFDEnv(t)
	e.must(document.EnsureLetterheadDocuments(e.ctx, e.h.docStore(), time.Now().AddDate(0, 0, -2)))
	doc, _, err := e.h.docStore().Effective(e.ctx, e.pool, document.KindLetterheadPortrait)
	e.must(err)
	boss := e.atEnv.user("lhb", "viewer", false)
	e.grant(boss, "forms.letterhead", "", true)
	e.warm()
	may := func(uid, a string) bool {
		req := withUser(&http.Request{Header: http.Header{}}, &users.User{ID: uid, Role: users.Role("viewer")})
		ok, _ := e.h.docCan(req, doc, a)
		return ok
	}
	// Formularverwalter einer Abteilung: nicht; das firmenweite Recht: ja, aber weder freigeben noch löschen.
	if may(e.adm, dactEdit) || !may(boss, dactEdit) || may(boss, dactRelease) || may(boss, dactDelete) {
		t.Fatalf("Rechte: Abteilung %v, firmenweit bearbeiten %v, freigeben %v, löschen %v",
			may(e.adm, dactEdit), may(boss, dactEdit), may(boss, dactRelease), may(boss, dactDelete))
	}
	// Widget: eine Vorlage mit eigenem Kopf steht beim Recht „Firmenkopf gestalten“, sonst gar nicht.
	e.grant(boss, "forms.view", "", true)
	e.warm()
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer tx.Rollback(e.ctx) //nolint:errcheck // nach Commit wirkungslos
	a := document.Actor{ID: e.adm, Name: "Admin"}
	rev, err := e.h.docStore().NewRevision(e.ctx, tx, e.docID, "eigener Kopf", a)
	e.must(err)
	def := rev.Def
	def.HeadMode = protocol.FrameOwn
	e.must(e.h.docStore().SaveDraft(e.ctx, tx, rev.ID, def, "eigener Kopf", nil, a))
	e.must(tx.Commit(e.ctx))
	// noch nicht freigegeben: es zählt der freigegebene Stand (Firmenkopf)
	widget := func(uid string) []listItem {
		ctx := context.WithValue(e.ctx, "user", &users.User{ID: uid, Role: users.Role("viewer")}) //nolint:staticcheck // Schlüssel wie getUser
		out, err := loadListLetterheadOwn(e.h, ctx, uid, WidgetInstance{}, nil)
		e.must(err)
		items, _ := out.([]listItem)
		return items
	}
	listed := func(uid string) bool {
		return slices.ContainsFunc(widget(uid), func(it listItem) bool { return it.URL == "/documents/"+e.docID })
	}
	if listed(boss) {
		t.Error("Widget zeigt einen Entwurf statt des freigegebenen Stands")
	}
	tx2, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer tx2.Rollback(e.ctx) //nolint:errcheck // nach Commit wirkungslos
	_, err = e.h.docStore().Submit(e.ctx, tx2, rev.ID, a)
	e.must(err)
	e.must(e.h.docStore().Release(e.ctx, tx2, rev.ID, a, true, time.Now().AddDate(0, 0, -1)))
	e.must(tx2.Commit(e.ctx))
	if !listed(boss) {
		t.Errorf("Widget ohne die abweichende Vorlage: %+v", widget(boss))
	}
	if len(widget(e.adm)) != 0 {
		t.Errorf("Widget ohne Recht: %+v", widget(e.adm))
	}
}
