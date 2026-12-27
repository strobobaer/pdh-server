//go:build integration

// „Bearbeiten“ im Design-Arbeitsplatz für freigegebene Vorlagen ohne Entwurf.
package web

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"pdh/internal/modules/document"
)

func TestDesignEditReleasedLetterhead(t *testing.T) {
	e := newFDEnv(t)
	t.Chdir(e.root) // die Seiten lesen ihre Vorlagen relativ zum Programmordner
	e.must(document.EnsureLetterheadDocuments(e.ctx, e.h.docStore(), time.Now().AddDate(0, 0, -2)))
	doc, _, err := e.h.docStore().Effective(e.ctx, e.pool, document.KindLetterheadPortrait)
	e.must(err)
	_, err = e.pool.Exec(e.ctx, `DELETE FROM document_revisions WHERE document_id = $1::uuid AND state = 'draft'`, doc.ID)
	e.must(err)
	boss := e.atEnv.user("dle", "viewer", false)
	e.grant(boss, "forms.letterhead", "", true)
	e.grant(boss, "design.view", "", true)
	reader := e.atEnv.user("dlr", "viewer", false)
	e.grant(reader, "design.view", "", true)
	e.grant(reader, "forms.view", "", true)
	e.warm()
	t.Cleanup(func() {
		_, _ = e.pool.Exec(e.ctx, `DELETE FROM document_revisions WHERE document_id = $1::uuid AND state = 'draft'`, doc.ID)
	})
	e.rt.Get("/design", e.h.DesignWorkplace)
	e.rt.Get("/design/d/{id}/edit", e.h.DesignEdit)
	e.rt.Post("/design/d/{id}/draft", e.h.DesignDraftNew)

	page := func(uid string) string {
		rec := e.do(uid, http.MethodGet, "/design?art="+string(document.KindLetterheadPortrait)+"&doc="+doc.ID, nil, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("Arbeitsplatz: HTTP %d %s", rec.Code, rec.Body.String())
		}
		return rec.Body.String()
	}
	action := `action="/design/d/` + doc.ID + `/draft"`
	if !strings.Contains(page(boss), action) {
		t.Fatal("kein „Bearbeiten“ für den freigegebenen Firmenkopf")
	}
	if !strings.Contains(page(boss), `href="/documents/`+doc.ID+`"`) {
		t.Fatal("kein Weg zu Revisionen und Freigabe")
	}
	if strings.Contains(page(reader), action) {
		t.Fatal("„Bearbeiten“ ohne Recht")
	}
	if rec := e.do(reader, http.MethodPost, "/design/d/"+doc.ID+"/draft", nil, ""); rec.Code != http.StatusForbidden {
		t.Fatalf("Entwurf ohne Recht: HTTP %d", rec.Code)
	}
	for range 2 { // zweimal (Doppelklick, Zurück-Taste): derselbe Entwurf, kein Fehler
		rec := e.do(boss, http.MethodPost, "/design/d/"+doc.ID+"/draft", nil, "")
		if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/design/d/"+doc.ID+"/edit" {
			t.Fatalf("Entwurf anlegen: HTTP %d %s %s", rec.Code, rec.Header().Get("Location"), rec.Body.String())
		}
	}
	var drafts int
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM document_revisions WHERE document_id = $1::uuid AND state = 'draft'`, doc.ID).Scan(&drafts))
	if drafts != 1 {
		t.Fatalf("Entwürfe: %d", drafts)
	}
	if rec := e.do(boss, http.MethodGet, "/design/d/"+doc.ID+"/edit", nil, ""); rec.Code != http.StatusOK {
		t.Fatalf("Zeichenfläche: HTTP %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(page(boss), `href="/design/d/`+doc.ID+`/edit"`) {
		t.Fatal("mit Entwurf führt „Bearbeiten“ nicht auf die Zeichenfläche")
	}
}
