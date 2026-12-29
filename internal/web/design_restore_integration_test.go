//go:build integration

package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"pdh/internal/modules/document"
)

// „Mitgelieferte Vorlagen wiederherstellen“: nur mit „Design: gestalten“ überall; Etiketten nur mit deren Recht.
func TestDesignRestoreShippedIntegration(t *testing.T) {
	e := newProtoEnv(t)
	e.must(os.Chdir(e.cwd + "/../.."))
	h := e.h
	editor := e.person("drEdit", "", "design.view", "design.edit")
	viewer := e.person("drView", "", "design.view")
	deptA := e.dept("DRA")
	dept := e.person("drDept", deptA)
	for _, p := range []string{"design.view", "design.edit"} {
		e.grant(dept, p, deptA, true)
	}
	e.warm()
	e.must(document.EnsureShipped(e.ctx, h.docStore(), document.ShippedTemplates(), time.Now()))
	// auf einer schon benutzten Datenbank kann ein anderer Test die Vorlagen entfernt haben
	_, err := document.RestoreShipped(e.ctx, h.docStore(), document.ShippedTemplates(), time.Now())
	e.must(err)
	var id string
	e.must(e.pool.QueryRow(e.ctx, `SELECT d.id::text FROM documents d JOIN document_revisions r ON r.document_id = d.id AND r.rev = 1 WHERE d.kind = 'form.fill' AND d.archived_at IS NULL
		AND r.released_by IS NULL AND (r.definition->'format'->>'w')::numeric > (r.definition->'format'->>'h')::numeric`).Scan(&id))
	set := func(q string) {
		_, err := e.pool.Exec(e.ctx, q, id)
		e.must(err)
	}
	var name string
	e.must(e.pool.QueryRow(e.ctx, `SELECT name FROM documents WHERE id = $1::uuid`, id).Scan(&name))
	set(`UPDATE documents SET archived_at = now(), name = name || ' alt ' || right(id::text, 8) WHERE id = $1::uuid`)

	form := url.Values{"vorlage": {document.Shipped{Kind: "form.fill", Landscape: true}.Key()}}
	do := func(fn http.HandlerFunc, uid, method, path string, form url.Values) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		fn(w, e.req(uid, method, path, form))
		return w
	}
	for _, uid := range []string{viewer, dept} {
		if w := do(h.DesignRestoreShipped, uid, "POST", "/design/restore-shipped", form); w.Code != http.StatusForbidden {
			t.Errorf("ohne Recht: %d", w.Code)
		}
	}
	if w := do(h.DesignWorkplace, editor, "GET", "/design?wiederherstellen=1", nil); w.Code != 200 || !strings.Contains(w.Body.String(), `value="`+form.Get("vorlage")+`"`) {
		t.Errorf("Karte ohne die fehlende Vorlage: %d", w.Code)
	}
	w := do(h.DesignRestoreShipped, editor, "POST", "/design/restore-shipped", form)
	if w.Code != http.StatusSeeOther || !strings.Contains(w.Header().Get("Location"), "msg=") {
		t.Fatalf("wiederherstellen: %d %s", w.Code, w.Header().Get("Location"))
	}
	var n int
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM documents WHERE kind = 'form.fill' AND name = $1 AND archived_at IS NULL AND NOT is_default`, name).Scan(&n))
	if n != 1 {
		t.Errorf("%d Vorlagen %q nach dem Wiederherstellen", n, name)
	}
}
