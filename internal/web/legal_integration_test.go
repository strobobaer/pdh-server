//go:build integration

// Wissen › Rechtsquellen (Migration 283): Startbestand, Rechte, Muster-Inventurrichtlinie, Seiten.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run Legal ./internal/web/
package web

import (
	"html"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"pdh/internal/core/users"
)

func TestLegalMigrationSeed(t *testing.T) {
	e := newSREnv(t)
	count := func(sql string, args ...any) (n int) {
		e.t.Helper()
		e.must(e.pool.QueryRow(e.ctx, sql, args...).Scan(&n))
		return n
	}
	if n := count(`SELECT count(*) FROM legal_sources WHERE key IS NOT NULL`); n != 12 {
		t.Errorf("Startbestand: %d Quellen statt 12", n)
	}
	if n := count(`SELECT count(*) FROM legal_sources WHERE key IS NOT NULL AND (url NOT LIKE 'https://%' OR retrieved_on <> DATE '2026-12-09')`); n != 0 {
		t.Errorf("%d Quellen ohne Link oder Abrufdatum", n)
	}
	if n := count(`SELECT count(*) FROM permissions WHERE key IN ('legal.view','legal.edit','legal.admin') AND category = 'Managementsysteme'`); n != 3 {
		t.Errorf("Rechte: %d statt 3", n)
	}
	// niemand ausgesperrt: wer Dokumente liest, sieht die Rechtsquellen; wer sie bearbeitet, bearbeitet sie
	for from, to := range map[string]string{"ms.view": "legal.view", "ms.edit": "legal.edit", "ms.admin": "legal.admin"} {
		if n := count(`SELECT count(*) FROM role_permissions rp JOIN permissions p ON p.id = rp.permission_id AND p.key = $1
			JOIN roles r ON r.id = rp.role_id AND r.key IN ('admin','manager')
			WHERE NOT EXISTS (SELECT 1 FROM role_permissions x JOIN permissions q ON q.id = x.permission_id AND q.key = $2 WHERE x.role_id = rp.role_id)`, from, to); n != 0 {
			t.Errorf("Rolle mit %s ohne %s", from, to)
		}
	}
	// Muster-Inventurrichtlinie: Entwurf, nicht freigegeben
	if n := count(`SELECT count(*) FROM ms_documents d JOIN ms_document_versions v ON v.document_id = d.id
		WHERE d.title = 'Inventurrichtlinie (Muster)' AND d.doc_type = 'instruction' AND v.status = 'draft' AND d.released_version_id IS NULL
		  AND v.content LIKE '%HGB §257%'`); n != 1 {
		t.Errorf("Muster-Inventurrichtlinie: %d Entwürfe", n)
	}
}

func TestLegalPagesAndRights(t *testing.T) {
	e := newSREnv(t)
	e.inRepoRoot()
	e.h.users = users.NewService(users.NewRepository(e.pool), "test-secret", 1)
	reader := e.person("lgre", "legal.view")
	editor := e.person("lged", "legal.edit")
	local := e.person("lglo", "legal.edit@"+e.dA)
	boss := e.person("lgbo", "legal.admin")
	nobody := e.person("lgno")
	e.warm()

	page := func(uid, path string, code int) string {
		w := e.serve("/rechtsquellen", e.h.LegalPage, e.req("GET", path, uid, nil))
		if w.Code != code {
			t.Fatalf("GET %s: HTTP %d %.300s", path, w.Code, w.Body.String())
		}
		return html.UnescapeString(w.Body.String())
	}
	page(nobody, "/rechtsquellen", http.StatusForbidden)
	out := page(reader, "/rechtsquellen", http.StatusOK)
	if !strings.Contains(out, "HGB §239 – Führung der Handelsbücher") || strings.Contains(out, `action="/rechtsquellen`) {
		t.Error("Leser: Startbestand fehlt oder Formular sichtbar")
	}

	title := "LG-Quelle " + e.sfx
	t.Cleanup(func() { _, _ = e.pool.Exec(e.ctx, `DELETE FROM legal_sources WHERE title LIKE 'LG-%' || $1`, e.sfx) })
	form := url.Values{"title": {title}, "citation": {"Abs. 1"}, "url": {"https://example.org/x"}, "retrieved_on": {"2026-12-01"}, "mark": {"S"}, "kind": {"praxis"}}
	save := func(uid, path string, f url.Values) (int, string) {
		pattern := "/rechtsquellen"
		if path != pattern {
			pattern = "/rechtsquellen/{id}"
		}
		w := e.serve(pattern, e.h.LegalSaveWeb, e.req("POST", path, uid, f))
		return w.Code, html.UnescapeString(w.Body.String())
	}
	for _, uid := range []string{reader, local} { // nur Ansehen bzw. nur in einer Abteilung
		if code, _ := save(uid, "/rechtsquellen", form); code != http.StatusForbidden {
			t.Errorf("speichern ohne Recht überall: HTTP %d", code)
		}
	}
	bad := url.Values{}
	for k, v := range form {
		bad[k] = v
	}
	bad.Set("url", "javascript:alert(1)")
	if code, body := save(editor, "/rechtsquellen", bad); code != http.StatusBadRequest || !strings.Contains(body, title) {
		t.Errorf("ungültiger Link: HTTP %d, Eingaben behalten: %v", code, strings.Contains(body, title))
	}
	if code, _ := save(editor, "/rechtsquellen", form); code != http.StatusSeeOther {
		t.Fatalf("anlegen: HTTP %d", code)
	}
	var id string
	e.must(e.pool.QueryRow(e.ctx, `SELECT id::text FROM legal_sources WHERE title = $1`, title).Scan(&id))
	form.Set("citation", "Abs. 2")
	if code, _ := save(editor, "/rechtsquellen/"+id, form); code != http.StatusSeeOther {
		t.Fatalf("ändern: HTTP %d", code)
	}
	var cit, by string
	e.must(e.pool.QueryRow(e.ctx, `SELECT citation, COALESCE(updated_by::text,'') FROM legal_sources WHERE id = $1::uuid`, id).Scan(&cit, &by))
	if cit != "Abs. 2" || by != editor {
		t.Errorf("geändert: %q von %q", cit, by)
	}

	del := func(uid string) int {
		return e.serve("/rechtsquellen/{id}/delete", e.h.LegalDeleteWeb, e.req("POST", "/rechtsquellen/"+id+"/delete", uid, url.Values{})).Code
	}
	if code := del(editor); code != http.StatusForbidden {
		t.Errorf("löschen ohne legal.admin: HTTP %d", code)
	}
	if code := del(boss); code != http.StatusSeeOther {
		t.Errorf("Bereichsadministrator löscht: HTTP %d", code)
	}
}
