//go:build integration

// Design-Arbeitsplatz gegen die Datenbank: Seiten, Rechte, Bild-Upload und -Ausgabe, Rechte-Übernahme der Migration 438.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run Design ./internal/web/
package web

import (
	"bytes"
	"context"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"pdh/internal/modules/document"
)

// designPNG: ein winziges, gültiges PNG (1x1).
var designPNG = []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a, 0, 0, 0, 0x0d, 'I', 'H', 'D', 'R', 0, 0, 0, 1, 0, 0, 0, 1, 8, 6, 0, 0, 0, 0x1f, 0x15, 0xc4, 0x89,
	0, 0, 0, 0x0d, 'I', 'D', 'A', 'T', 0x78, 0x9c, 0x63, 0xf8, 0xff, 0xff, 0x3f, 0, 5, 0xfe, 2, 0xfe, 0xa7, 0x35, 0x81, 0x84,
	0, 0, 0, 0, 'I', 'E', 'N', 'D', 0xae, 0x42, 0x60, 0x82}

func (e *protoEnv) designDoc(scope, dept, owner string) string {
	e.t.Helper()
	d := &document.Document{Kind: string(document.KindFormIssue), Name: "Design " + e.sfx, Scope: scope, OwnerID: owner, DepartmentID: dept}
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer tx.Rollback(e.ctx)
	e.must(e.h.docStore().Create(e.ctx, tx, d, document.Definition{Format: document.A4Portrait, Pages: []document.Page{{}}}, document.Actor{ID: owner, Name: "T"}))
	e.must(tx.Commit(e.ctx))
	e.t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM doc_assets WHERE document_id = $1::uuid`, d.ID)
		_, _ = e.pool.Exec(bg, `ALTER TABLE documents DISABLE TRIGGER USER`)
		_, _ = e.pool.Exec(bg, `DELETE FROM documents WHERE id = $1::uuid`, d.ID)
		_, _ = e.pool.Exec(bg, `ALTER TABLE documents ENABLE TRIGGER USER`)
	})
	return d.ID
}

func designUpload(r *http.Request, id string, name string, data []byte) *http.Request {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("file", name)
	_, _ = fw.Write(data)
	_ = mw.Close()
	nr := httptest.NewRequest(http.MethodPost, "/design/d/"+id+"/assets", &buf)
	nr.Header.Set("Content-Type", mw.FormDataContentType())
	nr = nr.WithContext(r.Context())
	rc := chi.NewRouteContext()
	rc.URLParams.Add("id", id)
	return nr.WithContext(context.WithValue(nr.Context(), chi.RouteCtxKey, rc))
}

func withURLID(r *http.Request, id string) *http.Request {
	rc := chi.NewRouteContext()
	rc.URLParams.Add("id", id)
	return r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rc))
}

func TestDesignPagesAndAssetsIntegration(t *testing.T) {
	e := newProtoEnv(t)
	e.must(os.Chdir(e.cwd + "/../..")) // render liest web/templates relativ zum Arbeitsordner
	viewer := e.person("dv", "", "design.view")
	editor := e.person("de", "", "design.view", "design.edit")
	nobody := e.person("dn", "")
	e.warm()
	owner := editor
	doc := e.designDoc(document.ScopeCompany, "", owner)

	// Seiten: ohne Recht 403, mit Recht 200
	for _, p := range []string{"/design", "/design/check"} {
		fn := e.h.DesignWorkplace
		if p == "/design/check" {
			fn = e.h.DesignCheck
		}
		w := httptest.NewRecorder()
		fn(w, e.req(nobody, "GET", p, nil))
		if w.Code != http.StatusForbidden {
			t.Errorf("%s ohne Recht: %d, erwartet 403", p, w.Code)
		}
		w = httptest.NewRecorder()
		fn(w, e.req(viewer, "GET", p, nil))
		if w.Code != http.StatusOK {
			t.Errorf("%s mit Anzeigerecht: %d, erwartet 200: %.200s", p, w.Code, w.Body.String())
		}
	}

	// Upload: nur Ansehen -> 403, ohne Recht -> 404, Bearbeiten -> 200
	up := func(uid, name string, data []byte) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		e.h.DesignAssetUpload(w, designUpload(e.req(uid, "POST", "/x", nil), doc, name, data))
		return w
	}
	if w := up(viewer, "a.png", designPNG); w.Code != http.StatusForbidden {
		t.Errorf("Upload mit nur Ansehen: %d, erwartet 403", w.Code)
	}
	if w := up(nobody, "a.png", designPNG); w.Code != http.StatusNotFound {
		t.Errorf("Upload ohne Recht: %d, erwartet 404", w.Code)
	}
	if w := up(editor, "a.svg", []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`)); w.Code != http.StatusUnsupportedMediaType {
		t.Errorf("SVG: %d, erwartet 415", w.Code)
	}
	if w := up(editor, "a.png", []byte("<html>kein Bild</html>")); w.Code != http.StatusUnsupportedMediaType {
		t.Errorf("HTML als .png: %d, erwartet 415", w.Code)
	}
	w := up(editor, "a.png", designPNG)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"mime":"image/png"`) {
		t.Fatalf("Upload mit Bearbeiten: %d %s", w.Code, w.Body.String())
	}
	// gleiches Bild nochmals: dieselbe Kennung (UNIQUE document_id, sha256)
	w2 := up(editor, "b.png", designPNG)
	if w2.Body.String() != w.Body.String() {
		t.Errorf("gleiches Bild liefert eine andere Antwort: %s / %s", w.Body.String(), w2.Body.String())
	}
	var assetID string
	e.must(e.pool.QueryRow(e.ctx, `SELECT id::text FROM doc_assets WHERE document_id = $1::uuid`, doc).Scan(&assetID))

	// Ausgabe: wer das Dokument sieht -> 200 mit Schutzheadern; sonst 404
	get := func(uid string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		e.h.DesignAssetFile(rec, withURLID(e.req(uid, "GET", "/design/assets/"+assetID, nil), assetID))
		return rec
	}
	if rec := get(viewer); rec.Code != http.StatusOK || rec.Header().Get("X-Content-Type-Options") != "nosniff" ||
		!strings.Contains(rec.Header().Get("Content-Security-Policy"), "sandbox") || !bytes.Equal(rec.Body.Bytes(), designPNG) {
		t.Errorf("Ausgabe mit Sicht: %d %v", rec.Code, rec.Header())
	}
	if rec := get(nobody); rec.Code != http.StatusNotFound {
		t.Errorf("Ausgabe ohne Sicht: %d, erwartet 404", rec.Code)
	}
}

// Die Migration 438 übernimmt Rechte aus Formulare/Folien/Etiketten; ein Verbot wird nie zum Anzeigerecht.
func TestDesignMigrationMapsRightsIntegration(t *testing.T) {
	e := newProtoEnv(t)
	sql, err := os.ReadFile(e.cwd + "/../../migrations/438_design_rights.up.sql")
	e.must(err)
	slide := e.person("dm1", "", "forms.slides")
	denied := e.person("dm2", "")
	e.grant(denied, "forms.create", "", false)
	e.warm()
	// Die Migration ist wiederholbar; sie gilt auch für Personen, die nach dem ersten Lauf entstanden sind.
	_, err = e.pool.Exec(e.ctx, string(sql))
	e.must(err)
	has := func(uid, perm string) (granted, ok bool) {
		err := e.pool.QueryRow(e.ctx, `SELECT up.granted FROM user_permissions up JOIN permissions p ON p.id = up.permission_id
			WHERE up.user_id = $1::uuid AND p.key = $2`, uid, perm).Scan(&granted)
		return granted, err == nil
	}
	if g, ok := has(slide, "design.edit"); !ok || !g {
		t.Errorf("forms.slides -> design.edit fehlt (ok=%v granted=%v)", ok, g)
	}
	if g, ok := has(slide, "design.view"); !ok || !g {
		t.Errorf("forms.slides -> design.view fehlt")
	}
	if g, ok := has(slide, "bereich.design"); !ok || !g {
		t.Errorf("Anzeigerecht bereich.design fehlt")
	}
	if g, ok := has(denied, "design.edit"); !ok || g {
		t.Errorf("Verbot forms.create -> design.edit muss ein Verbot bleiben (ok=%v granted=%v)", ok, g)
	}
	if _, ok := has(denied, "design.view"); ok {
		t.Errorf("ein Verbot darf nicht zu design.view werden")
	}
}
