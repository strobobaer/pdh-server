//go:build integration

// Dateien unter /uploads mit Anmeldung und Sicht (uploads_guard.go, uploads_sight.go, Sicherheitspaket 7)
// gegen die Labor-Datenbank: Klassen öffentlich, Anhang mit/ohne Sicht, Abteilung, verwaist, Betriebsarten
// aus/melden/erzwingen und Notbremse.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run TestUploadsGuard ./internal/web/
package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/golang-jwt/jwt/v5"

	"pdh/internal/core/users"
)

// ugServe: eine Anfrage ohne Anmeldung durch den echten Handler (Betriebsart wie gesetzt).
func ugServe(e *wfEnv, dir, path, mode string, doc bool) *httptest.ResponseRecorder {
	c := defaultSecConfig()
	c.Uploads = mode
	e.h.sec.mu.Lock()
	e.h.sec.cfg, e.h.sec.at = c, time.Now()
	e.h.sec.mu.Unlock()
	req := httptest.NewRequest("GET", path, nil)
	if doc {
		req.Header.Set("Sec-Fetch-Dest", "document")
	} else {
		req.Header.Set("Sec-Fetch-Dest", "image")
	}
	rec := httptest.NewRecorder()
	e.h.UploadsHandler(dir).ServeHTTP(rec, req)
	return rec
}

func ugAttach(e *wfEnv, refType, refID, rel, kind string) {
	e.t.Helper()
	e.exec(`INSERT INTO attachments (ref_type, ref_id, filename, filepath, doc_kind, created_by) VALUES ($1, $2::uuid, 'Original Name.pdf', $3, NULLIF($4,''), $5::uuid)`,
		refType, refID, rel, kind, e.other)
	e.t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM attachments WHERE filepath = $1`, rel) })
}

func TestUploadsGuardSight(t *testing.T) {
	e := newWFEnv(t)
	insA := e.roleUser("ugina", e.deptA)
	e.grant(insA.ID, "tickets.view", e.deptA, true)
	none := e.roleUser("ugnone", e.deptA)
	e.exec(`DELETE FROM role_permissions WHERE role_id = (SELECT id FROM roles WHERE key = $1)`, string(none.Role)) // wirklich ohne Recht
	e.warm()
	inA := e.ticket("Datei A", "open", e.other)
	inB := e.ticket("Datei B", "open", e.other)
	e.exec(`UPDATE tickets SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, inA, e.infraA)
	e.exec(`UPDATE tickets SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, inB, e.infraB)
	relA, relB := "ticket/"+inA+"/1.pdf", "ticket/"+inB+"/2.pdf"
	ugAttach(e, "ticket", inA, relA, "")
	ugAttach(e, "ticket", inB, relB, "")
	ugAttach(e, "ticket", "00000000-0000-4000-8000-000000000001", "ticket/gone/3.pdf", "") // Datensatz gelöscht
	admin := &users.User{ID: e.other, Role: users.RoleAdmin}

	judge := func(u *users.User, rel string) uploadVerdict {
		req := httptest.NewRequest("GET", "/uploads/"+rel, nil)
		if u != nil {
			req = withUser(req, u)
		}
		return e.h.uploadJudge(req, u, rel)
	}
	if v := judge(insA, relA); v.reason != upReasonOK || v.class != upClassRecord || v.filename != "Original Name.pdf" {
		t.Errorf("mit Sicht: %+v", v)
	}
	if v := judge(insA, relB); v.reason != upReasonNoSight {
		t.Errorf("fremde Abteilung: %+v, will nosight", v)
	}
	// dieselbe Regel wie die Anhangsliste (apiAttachmentView): Ansichtsrecht der Art oder Beteiligung nötig
	if v := judge(none, relA); v.reason != upReasonNoSight {
		t.Errorf("gleiche Abteilung ohne Recht und Beteiligung: %+v, will nosight", v)
	}
	if v := judge(none, relB); v.reason != upReasonNoSight {
		t.Errorf("fremde Abteilung ohne Recht: %+v, will nosight", v)
	}
	if v := judge(nil, relA); v.reason != upReasonAnon {
		t.Errorf("ohne Anmeldung: %+v, will anon", v)
	}
	if v := judge(insA, "ticket/gone/3.pdf"); v.reason != upReasonOrphan {
		t.Errorf("gelöschter Datensatz: %+v, will orphan", v)
	}
	if v := judge(insA, "ticket/ohne-zeile.pdf"); v.reason != upReasonOrphan {
		t.Errorf("ohne Zeile: %+v, will orphan", v)
	}
	if v := judge(admin, "ticket/ohne-zeile.pdf"); v.reason != upReasonOK {
		t.Errorf("Administrator darf Verwaiste: %+v", v)
	}
	// dieselbe Sichtfunktion für die Schnittstelle
	req := withUser(httptest.NewRequest("GET", "/", nil), insA)
	if ok, gone, err := e.h.AttachmentRefVisible(req, "ticket", inA, "", ""); err != nil || !ok || gone {
		t.Errorf("AttachmentRefVisible eigene: %v %v %v", ok, gone, err)
	}
	if ok, _, _ := e.h.AttachmentRefVisible(req, "ticket", inB, "", ""); ok {
		t.Error("AttachmentRefVisible fremde Abteilung sichtbar")
	}
	if ok, gone, _ := e.h.AttachmentRefVisible(req, "gibtsnicht", inA, "", ""); ok || !gone {
		t.Error("unbekannte Art muss „gone“ sein")
	}

	// Teilebilder und Datenblätter: jede angemeldete Person
	part := e.id(`INSERT INTO spare_parts (part_number, name, unit, created_by) VALUES ('UG-'||$1::text, 'Lager', 'Stk', $2::uuid) RETURNING id::text`, e.sfx, e.other)
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM spare_parts WHERE id = $1::uuid`, part) })
	ugAttach(e, "inventory", part, "inventory/"+part+"/bild-ab12.jpg", "")
	ugAttach(e, "inventory", part, "inventory/"+part+"/blatt.pdf", "datasheet")
	ugAttach(e, "inventory", part, "inventory/"+part+"/intern.pdf", "")
	for _, rel := range []string{"inventory/" + part + "/bild-ab12.jpg", "inventory/" + part + "/blatt.pdf"} {
		if v := judge(none, rel); v.reason != upReasonOK {
			t.Errorf("%s: %+v, will ok für jede Person", rel, v)
		}
	}
	if v := judge(none, "inventory/"+part+"/intern.pdf"); v.reason != upReasonNoSight {
		t.Errorf("sonstige Teile-Datei ohne Lagerrecht: %+v", v)
	}
}

// Gäste am Leitstand: Dokument-Baustein nur über den eigenen Weg, nur für gewählte Dateien.
func TestUploadsGuardGuestBoardDoc(t *testing.T) {
	e := newWFEnv(t)
	t.Chdir(t.TempDir())
	att := e.id(`INSERT INTO attachments (ref_type, ref_id, filename, filepath, created_by) VALUES ('display', pdh_uuid_v7(), 'Aushang.png', 'display/x/a.png', $1::uuid) RETURNING id::text`, e.other)
	other := e.id(`INSERT INTO attachments (ref_type, ref_id, filename, filepath, created_by) VALUES ('display', pdh_uuid_v7(), 'Anderes.png', 'display/x/b.png', $1::uuid) RETURNING id::text`, e.other)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM attachments WHERE id = ANY($1::uuid[])`, []string{att, other})
	})
	if err := os.MkdirAll(filepath.Join("uploads", "display", "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"a.png", "b.png"} {
		if err := os.WriteFile(filepath.Join("uploads", "display", "x", n), []byte("\x89PNG\r\n\x1a\nx"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	slug := "ugdoc" + strings.ToLower(e.sfx)
	if len(slug) > 50 {
		slug = slug[:50]
	}
	e.exec(`INSERT INTO leitstaende (slug, name, blocks) VALUES ($1, 'UG', $2::jsonb)`, slug,
		`[{"id":"d1","type":"dokumente","size":4,"config":{"docs":"`+att+`"}}]`)
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM leitstaende WHERE slug = $1`, slug) })

	r := chi.NewRouter()
	r.Get("/global/doc/{id}", e.h.GlobalDoc)
	get := func(id, b string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest("GET", "/global/doc/"+id+"?b="+b, nil))
		return rec
	}
	if rec := get(att, slug); rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/png" || rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("gewählte Datei: %d %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	if rec := get(other, slug); rec.Code != http.StatusNotFound {
		t.Errorf("nicht gewählte Datei: %d, will 404", rec.Code)
	}
	if rec := get(att, "gibtsnicht"); rec.Code != http.StatusNotFound {
		t.Errorf("unbekannter Leitstand: %d, will 404", rec.Code)
	}
	if rec := get("kein-uuid", slug); rec.Code != http.StatusNotFound {
		t.Errorf("ungültige Kennung: %d, will 404", rec.Code)
	}
	v := docView{Docs: []displayDoc{{ID: att, URL: "/uploads/display/x/a.png"}}}
	guestDocURLs(&v, slug)
	if v.Docs[0].URL != "/global/doc/"+att+"?b="+slug {
		t.Errorf("Gast-Adresse: %q", v.Docs[0].URL)
	}
}

// Zweckgebundenes Token (scope) und ungültiges Token sind keine Anmeldung für Dateien.
func TestUploadsGuardScopedToken(t *testing.T) {
	e := newWFEnv(t)
	e.h.jwtSecret = "ugsecret"
	sign := func(secret string, claims jwt.MapClaims) string {
		s, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(secret))
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	base := func(extra string) jwt.MapClaims {
		c := jwt.MapClaims{"sub": e.other, "iat": time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix()}
		if extra != "" {
			c["scope"] = extra
		}
		return c
	}
	for name, tok := range map[string]string{
		"scope":              sign("ugsecret", base("complete")),
		"falsche Signatur":   sign("anderes", base("")),
		"abgelaufen":         sign("ugsecret", jwt.MapClaims{"sub": e.other, "iat": 1, "exp": 2}),
		"ohne Kennung (sub)": sign("ugsecret", jwt.MapClaims{"iat": time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix()}),
	} {
		req := httptest.NewRequest("GET", "/uploads/ticket/x/a.jpg", nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		if u := e.h.uploadsActor(req); u != nil {
			t.Errorf("%s: wurde als Person erkannt", name)
		}
	}
}

// Lieferschein-Fotos: nur mit dem Recht, Teile zu bearbeiten.
func TestUploadsGuardScanFileRoute(t *testing.T) {
	e := newWFEnv(t)
	t.Chdir(t.TempDir())
	if err := os.MkdirAll(filepath.Join("uploads", "inventory-scans", "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join("uploads", "inventory-scans", "x", "a.png"), []byte("\x89PNG\r\n\x1a\nx"), 0o644); err != nil {
		t.Fatal(err)
	}
	scan := e.id(`INSERT INTO inventory_scans (kind, status, files, created_by) VALUES ('delivery', 'done', $1::jsonb, $2::uuid) RETURNING id::text`,
		`[{"path":"inventory-scans/x/a.png","name":"a.png","type":"image/png"},{"path":"inventory-scans/..\\..\\x.png","name":"b","type":"image/png"}]`, e.other)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM inventory_scans WHERE id = $1::uuid`, scan)
	})
	with := e.roleUser("ugscan", "")
	e.grant(with.ID, "inventory.edit", "", true)
	without := e.roleUser("ugscan0", "")
	e.warm()
	r := chi.NewRouter()
	r.Get("/inventory/scan/{id}/file/{n}", e.h.InventoryScanFile)
	get := func(u *users.User, n string) int {
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, withUser(httptest.NewRequest("GET", "/inventory/scan/"+scan+"/file/"+n, nil), u))
		return rec.Code
	}
	if c := get(with, "0"); c != http.StatusOK {
		t.Errorf("mit Recht: %d, will 200", c)
	}
	if c := get(without, "0"); c != http.StatusNotFound {
		t.Errorf("ohne Recht: %d, will 404", c)
	}
	if c := get(with, "1"); c != http.StatusNotFound {
		t.Errorf("Pfadtrick im gespeicherten Pfad: %d, will 404", c)
	}
	if c := get(with, "9"); c != http.StatusNotFound {
		t.Errorf("unbekannte Datei: %d, will 404", c)
	}
}

// Rückmeldung „Wartung erledigt“: keine Dateiadresse mehr.
func TestUploadsGuardMaintenanceMessageNoFileLink(t *testing.T) {
	got := maintDoneMessage(&maintProtocol{Title: "X"}, "t1", "/uploads/maint/x.pdf", nil)
	if strings.Contains(got, "/uploads/") || !strings.Contains(got, "/maintenance/tasks/t1") {
		t.Errorf("Rückmeldung: %q", got)
	}
}

func TestUploadsGuardModes(t *testing.T) {
	e := newWFEnv(t)
	dir := t.TempDir()
	write := func(rel string) {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("%PDF-1.4 test"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	tk := e.ticket("Modus", "open", e.other)
	rel := "ticket/" + tk + "/m.pdf"
	write(rel)
	ugAttach(e, "ticket", tk, rel, "")
	write("branding/logo.png")
	write("signatures/s.png")
	write("avatars/a.png")
	write("office-templates/v.docx")
	write("inventory-scans/x/scan.jpg")

	for _, m := range []struct {
		mode, path string
		doc        bool
		want       int
	}{
		{"enforce", "/uploads/" + rel, true, http.StatusFound},
		{"enforce", "/uploads/" + rel, false, http.StatusUnauthorized},
		{"report", "/uploads/" + rel, true, http.StatusOK},
		{"off", "/uploads/" + rel, true, http.StatusOK}, // Notbremse: wie vor Paket 7
		{"enforce", "/uploads/branding/logo.png", false, http.StatusOK},
		{"enforce", "/uploads/signatures/s.png", false, http.StatusOK},
		{"enforce", "/uploads/avatars/a.png", false, http.StatusNotFound},
		{"enforce", "/uploads/office-templates/v.docx", false, http.StatusNotFound},
		{"enforce", "/uploads/inventory-scans/x/scan.jpg", false, http.StatusNotFound},
		{"report", "/uploads/avatars/a.png", false, http.StatusNotFound},
	} {
		rec := ugServe(e, dir, m.path, m.mode, m.doc)
		if rec.Code != m.want {
			t.Errorf("%s %s doc=%v: %d, will %d", m.mode, m.path, m.doc, rec.Code, m.want)
		}
		// Ablehnungen darf kein Zwischenspeicher behalten
		if cc := rec.Header().Get("Cache-Control"); (m.want == http.StatusFound || m.want == http.StatusUnauthorized) && cc != "private, no-store" {
			t.Errorf("%s %s doc=%v: Cache-Control %q", m.mode, m.path, m.doc, cc)
		}
	}
	// Umleitung zur Anmeldung mit Rückkehr
	if rec := ugServe(e, dir, "/uploads/"+rel, "enforce", true); !strings.HasPrefix(rec.Header().Get("Location"), "/login?next=") {
		t.Errorf("Umleitung: %q", rec.Header().Get("Location"))
	}
	// öffentliche Dateien dürfen zwischengespeichert werden, Anhänge nie öffentlich
	if rec := ugServe(e, dir, "/uploads/branding/logo.png", "enforce", false); !strings.Contains(rec.Header().Get("Cache-Control"), "public") {
		t.Errorf("Logo Cache-Control: %q", rec.Header().Get("Cache-Control"))
	}
	if rec := ugServe(e, dir, "/uploads/"+rel, "report", true); rec.Header().Get("Cache-Control") != "private, no-cache" ||
		!strings.Contains(rec.Header().Get("Content-Disposition"), "Original Name.pdf") {
		t.Errorf("Anhang: Cache-Control %q, Content-Disposition %q", rec.Header().Get("Cache-Control"), rec.Header().Get("Content-Disposition"))
	}
	// nur Lesen
	req := httptest.NewRequest("POST", "/uploads/"+rel, nil)
	rec := httptest.NewRecorder()
	e.h.UploadsHandler(dir).ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST: %d, will 405", rec.Code)
	}
	// Zähler: im Meldebetrieb wurden die Zugriffe ohne Anmeldung gezählt
	time.Sleep(300 * time.Millisecond) // laufendes Schreiben im Hintergrund abwarten
	e.h.uploadsFlush()
	if n := e.count(`SELECT COALESCE(sum(hits),0)::int FROM security_uploads_hits WHERE reason = 'anon'`); n < 1 {
		t.Errorf("Zähler anon: %d", n)
	}
}
