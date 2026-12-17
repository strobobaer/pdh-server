//go:build integration

// Seiten und Freigabe der Dokumente (documents.go, forms_rights.go) gegen die Datenbank.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run Document ./internal/web/
package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"pdh/internal/modules/document"
)

func docRouter(e *protoEnv) http.Handler {
	r := chi.NewRouter()
	r.Get("/documents", e.h.DocumentList)
	r.Post("/documents", e.h.DocumentCreate)
	r.Get("/documents/settings", e.h.DocumentSettings)
	r.Post("/documents/settings", e.h.DocumentSettings)
	r.Get("/documents/{id}", e.h.DocumentDetail)
	r.Post("/documents/{id}/delete", e.h.DocumentDelete)
	r.Post("/documents/{id}/revisions", e.h.DocumentNewRevision)
	r.Post("/documents/{id}/revisions/{rev}/submit", e.h.DocumentSubmit)
	r.Post("/documents/{id}/revisions/{rev}/return", e.h.DocumentReturn)
	r.Post("/documents/{id}/revisions/{rev}/release", e.h.DocumentRelease)
	r.Post("/documents/{id}/revisions/{rev}/delete", e.h.DocumentDeleteRevision)
	r.Get("/documents/{id}/revisions/{rev}/preview.pdf", e.h.DocumentPreview)
	r.Get("/documents/{id}/revisions/{rev}/edit", e.h.DocumentEdit)
	r.Post("/documents/{id}/revisions/{rev}/edit", e.h.DocumentEdit)
	return r
}

func TestDocumentPagesAndFourEyesIntegration(t *testing.T) {
	e := newProtoEnv(t)
	editor := e.person("dedit", "", permFormsView, permFormsCreate, permFormsRelease)
	other := e.person("dother", "", permFormsView, permFormsRelease)
	reader := e.person("dread", "", permFormsView)
	none := e.person("dnone", "")
	e.warm()
	e.h.StartDocuments(e.ctx)
	e.must(os.Chdir(e.cwd + "/../..")) // render liest web/templates relativ zum Arbeitsordner
	router := docRouter(e)
	do := func(uid, method, path string, form url.Values) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, e.req(uid, method, path, form))
		return rec
	}
	store := e.h.docStore()
	list, err := store.List(e.ctx, e.h.db, document.Filter{Kind: "protocol.maintenance", Scope: document.ScopeCompany})
	e.must(err)
	if len(list) == 0 {
		t.Fatal("kein mitgeliefertes Wartungsprotokoll-Dokument")
	}
	base, err := store.Revision(e.ctx, e.h.db, list[0].ID, list[0].CurrentRev)
	e.must(err)
	// eigenes Abteilungsdokument, damit die Firmendokumente der Datenbank unverändert bleiben
	dep := e.dept("DokT ")
	doc := &document.Document{Kind: "protocol.maintenance", Name: "Test " + e.sfx, Scope: document.ScopeDepartment, DepartmentID: dep, OwnerID: editor}
	tx, err := e.h.db.Begin(e.ctx)
	e.must(err)
	e.must(store.Create(e.ctx, tx, doc, base.Def, document.Actor{ID: editor, Name: "Editor"}))
	e.must(tx.Commit(e.ctx))

	for _, frame := range []string{"classic", "new"} {
		e.exec(`UPDATE users SET ui_frame = $2 WHERE id = $1::uuid`, editor, frame)
		for _, path := range []string{"/documents?bereich=department", "/documents/" + doc.ID} { // Filter: die Liste ist auf 500 Einträge begrenzt
			rec := do(editor, "GET", path, nil)
			if rec.Code != 200 || !strings.Contains(rec.Body.String(), doc.Number) || !strings.Contains(rec.Body.String(), "</html>") {
				t.Errorf("%s %s: %d, %q fehlt", frame, path, rec.Code, doc.Number)
			}
		}
		if rec := do(editor, "GET", "/documents/settings", nil); rec.Code != http.StatusForbidden {
			t.Errorf("%s: Einstellungen ohne Administratorrecht %d", frame, rec.Code)
		}
	}
	if rec := do(none, "GET", "/documents", nil); rec.Code != http.StatusForbidden {
		t.Errorf("ohne Recht: Liste %d", rec.Code)
	}
	if rec := do(none, "GET", "/documents/"+doc.ID, nil); rec.Code != http.StatusNotFound {
		t.Errorf("ohne Recht: Dokument %d", rec.Code)
	}
	if rec := do(reader, "GET", "/documents/"+doc.ID, nil); rec.Code != 200 {
		t.Errorf("Leser: Dokument %d", rec.Code)
	}
	// Leser darf nichts einreichen oder freigeben
	if rec := do(reader, "POST", "/documents/"+doc.ID+"/revisions/1/submit", url.Values{}); rec.Code == http.StatusSeeOther {
		t.Error("Leser reichte einen Entwurf ein")
	}
	// Bearbeiter reicht Revision 1 ein
	if rec := do(editor, "POST", "/documents/"+doc.ID+"/revisions/1/submit", url.Values{}); rec.Code != http.StatusSeeOther {
		t.Fatalf("einreichen: %d %.300s", rec.Code, rec.Body.String())
	}
	// Vier-Augen: wer angelegt und eingereicht hat, gibt nicht selbst frei, solange es eine zweite Person gibt
	if rec := do(editor, "POST", "/documents/"+doc.ID+"/revisions/1/release", url.Values{}); rec.Code == http.StatusSeeOther {
		t.Fatal("der Einreichende gab selbst frei")
	}
	if rec := do(other, "POST", "/documents/"+doc.ID+"/revisions/1/return", url.Values{}); rec.Code == http.StatusSeeOther {
		t.Error("zurückgegeben ohne Grund")
	}
	// ohne Prüfsumme wird nicht freigegeben
	if rec := do(other, "POST", "/documents/"+doc.ID+"/revisions/1/release", url.Values{}); rec.Code == http.StatusSeeOther {
		t.Fatal("Freigabe ohne Prüfsumme (fp)")
	}
	r1, err := store.Revision(e.ctx, e.h.db, doc.ID, 1)
	e.must(err)
	if rec := do(other, "POST", "/documents/"+doc.ID+"/revisions/1/release", url.Values{"fp": {r1.Fingerprint}}); rec.Code != http.StatusSeeOther {
		t.Fatalf("Freigabe durch die zweite Person: %d %.300s", rec.Code, rec.Body.String())
	}
	cur, err := store.Get(e.ctx, e.h.db, doc.ID)
	e.must(err)
	if cur.CurrentRev != 1 {
		t.Errorf("aktuelle Revision %d, erwartet 1", cur.CurrentRev)
	}
	// Neue Revision braucht „erstellen“
	if rec := do(reader, "POST", "/documents/"+doc.ID+"/revisions", url.Values{"vermerk": {"x"}}); rec.Code == http.StatusSeeOther {
		t.Error("Leser legte eine Revision an")
	}
	if rec := do(editor, "POST", "/documents/"+doc.ID+"/revisions", url.Values{"vermerk": {"Test"}}); rec.Code != http.StatusSeeOther {
		t.Fatalf("neue Revision: %d %.200s", rec.Code, rec.Body.String())
	}
}
