//go:build integration

package web

import (
	"bytes"
	"context"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"pdh/internal/modules/inventory"
	"pdh/pkg/testdb"
)

// newSTDocs: die Seiten der Inventur samt Unterlagen.
func newSTDocs(t *testing.T) *stWeb {
	x := newSTWeb(t)
	h := x.h
	h.stocktakeProtocol = h.storeStocktakeDocument
	x.rt.Get("/inventory/stocktake/{id}/countlist", h.StocktakeCountListPDF)
	x.rt.Get("/inventory/stocktake/{id}/protocol", h.StocktakeProtocolPDF)
	x.rt.Get("/inventory/stocktake/{id}/documents/{att}", h.StocktakeDocumentFile)
	x.rt.Post("/inventory/stocktake/{id}/protocol", h.StocktakeProtocolCreate)
	x.rt.Post("/inventory/stocktake/{id}/scan", h.StocktakeScanUpload)
	return x
}

// createDocs: wie create; räumt die Dateien der Unterlagen (uploads, relativ zum Programm) wieder weg.
func (x *stWeb) createDocs(uid, loc string) string {
	x.t.Helper()
	path := x.create(uid, loc)
	dir, err := filepath.Abs(filepath.Join("uploads", refStocktake, strings.TrimPrefix(path, "/inventory/stocktake/")))
	x.must(err)
	x.t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return path
}

func (x *stWeb) pdf(uid, path string) []byte {
	x.t.Helper()
	w := x.do(uid, "GET", path, nil, nil)
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "application/pdf" || !bytes.HasPrefix(w.Body.Bytes(), []byte("%PDF-")) {
		x.t.Fatalf("GET %s: HTTP %d %s %.200s", path, w.Code, w.Header().Get("Content-Type"), w.Body.String())
	}
	return w.Body.Bytes()
}

func (x *stWeb) upload(uid, path, name string, data []byte) *httptest.ResponseRecorder {
	x.t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	part, err := mw.CreateFormFile("file", name)
	x.must(err)
	_, _ = part.Write(data)
	x.must(mw.Close())
	r := httptest.NewRequest("POST", path, &buf)
	r.Header.Set("Content-Type", mw.FormDataContentType())
	w := httptest.NewRecorder()
	x.rt.ServeHTTP(w, r.WithContext(x.req("POST", path, uid, nil).Context()))
	return w
}

func (x *stWeb) docs(sid string) string {
	return x.id(`SELECT COALESCE(string_agg(doc_kind, ',' ORDER BY doc_kind), '') FROM attachments
		WHERE ref_type = 'stocktake' AND ref_id = $1::uuid`, sid)
}

func TestStocktakeDocuments(t *testing.T) {
	x := newSTDocs(t)
	root := x.node("ID-Halle ", "lagerort", "", x.dA)
	n1 := x.node("ID-Fach ", "fach", root, "")
	p1 := x.part("ID-Șurub-Лежиште ", "")
	x.exec(`UPDATE spare_parts SET price = 2.5 WHERE id = $1::uuid`, p1)
	x.stock(p1, n1, 5)
	boss := x.person("idbo", "inventory.book", "inventory.correct", "inventory.admin", "inventory.view")
	counter := x.person("idco", "inventory.book")
	audit := x.person("idau", "inventory.audit@"+x.dA)
	foreign := x.person("idfo", "inventory.book@"+x.dB, "inventory.audit@"+x.dB)
	viewer := x.person("idvi", "inventory.view")
	x.warm()

	path := x.createDocs(boss, root)
	sid := strings.TrimPrefix(path, "/inventory/stocktake/")
	html := x.page(counter, path, 200)
	for _, want := range []string{path + "/countlist", path + "/protocol", path + "/scan"} {
		if !strings.Contains(html, want) {
			t.Errorf("Seite ohne %s", want)
		}
	}

	// Zählliste und Entwurf: Recht mit Abteilungsebene, nichts wird gespeichert
	for _, u := range []string{counter, audit} {
		x.pdf(u, path+"/countlist")
		x.pdf(u, path+"/countlist?ohne_soll=1")
		x.pdf(u, path+"/protocol")
	}
	for _, u := range []string{foreign, viewer} {
		for _, p := range []string{"/countlist", "/protocol"} {
			x.page(u, path+p, http.StatusForbidden)
		}
	}
	if got := x.docs(sid); got != "" {
		t.Fatalf("Entwurf gespeichert: %q", got)
	}

	item := x.rowOf(html, p1)
	x.json("zählen", counter, path+"/counts", stItems(stocktakeCount{ID: item, Seen: p1, Qty: "3"}), 200)
	x.json("buchen", boss, path+"/book", map[string]any{"reason": "Zähler ist schon gegangen"}, 200)
	if got := x.docs(sid); got != "stocktake_protocol" {
		t.Fatalf("nach dem Buchen: %q", got)
	}
	if n := x.id(`SELECT count(*)::text FROM attachments WHERE ref_type = 'stocktake' AND ref_id = $1::uuid
		AND length(sha256) = 64 AND mimetype = 'application/pdf' AND size_bytes > 5000`, sid); n != "1" {
		t.Errorf("Anhang ohne Prüfsumme oder Größe: %s", n)
	}
	stored := x.pdf(audit, path+"/protocol")
	att := x.id(`SELECT id::text FROM attachments WHERE ref_type = 'stocktake' AND ref_id = $1::uuid`, sid)
	if !bytes.Equal(stored, x.pdf(counter, path+"/documents/"+att)) {
		t.Error("Protokoll und Unterlage unterscheiden sich")
	}
	x.page(foreign, path+"/documents/"+att, http.StatusForbidden)

	// gespeichert = nicht löschbar, und eine veränderte Datei wird nicht angezeigt
	if _, err := x.pool.Exec(context.Background(), `DELETE FROM attachments WHERE id = $1::uuid`, att); err == nil {
		t.Error("Protokoll ließ sich löschen")
	}
	file := x.id(`SELECT filepath FROM attachments WHERE id = $1::uuid`, att)
	x.must(os.WriteFile(file, append(append([]byte(nil), stored...), 'x'), 0o644))
	x.page(counter, path+"/protocol", http.StatusConflict)
	x.must(os.WriteFile(file, stored, 0o644))

	// Storno: eigener Nachtrag, das Protokoll bleibt
	w := x.do(boss, "POST", path+"/reverse", url.Values{"reason": {"Zum Prüfen wieder zurück"}}, nil)
	if w.Code != http.StatusSeeOther || strings.Contains(w.Header().Get("Location"), "err=") {
		t.Fatalf("stornieren: HTTP %d %s", w.Code, w.Header().Get("Location"))
	}
	if got := x.docs(sid); got != "stocktake_protocol,stocktake_reversal" {
		t.Errorf("nach dem Storno: %q", got)
	}
	if !bytes.Equal(stored, x.pdf(counter, path+"/protocol")) {
		t.Error("Protokoll durch das Storno verändert")
	}

	// Scan: nur mit Zählrecht, nur PDF/JPG/PNG, am Inhalt erkannt
	png := append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{0}, 32)...)
	for _, u := range []string{audit, foreign, viewer} {
		if w := x.upload(u, path+"/scan", "s.png", png); w.Code != http.StatusForbidden {
			t.Errorf("Scan ohne Recht: HTTP %d", w.Code)
		}
	}
	if w := x.upload(counter, path+"/scan", "s.pdf", []byte("<html><script>alert(1)</script>")); !strings.Contains(w.Header().Get("Location"), "err=") {
		t.Errorf("HTML als Scan: HTTP %d %s", w.Code, w.Header().Get("Location"))
	}
	if w := x.upload(counter, path+"/scan", "s.png", png); w.Code != http.StatusSeeOther || !strings.Contains(w.Header().Get("Location"), "msg=") {
		t.Fatalf("Scan: HTTP %d %s", w.Code, w.Header().Get("Location"))
	}
	if got := x.docs(sid); got != "stocktake_protocol,stocktake_reversal,stocktake_signed" {
		t.Errorf("nach dem Scan: %q", got)
	}
	html = x.page(counter, path, 200)
	for _, want := range []string{"Inventurprotokoll", "Storno-Nachtrag", "Unterschriebener Scan", "/documents/"} {
		if !strings.Contains(html, want) {
			t.Errorf("Seite nennt %q nicht", want)
		}
	}
}

// Abbrechen erzeugt das Protokoll; Altinventuren bekommen es nur auf Knopfdruck.
func TestStocktakeDocumentsCancelAndLegacy(t *testing.T) {
	x := newSTDocs(t)
	root := x.node("IL-Halle ", "lagerort", "", "")
	p1 := x.part("IL-P1 ", "")
	x.stock(p1, root, 5)
	boss := x.person("ilbo", "inventory.book", "inventory.correct", "inventory.view")
	counter := x.person("ilco", "inventory.book")
	x.warm()
	reason := map[string]any{"reason": "Falscher Lagerort gewählt"}

	path := x.createDocs(boss, root)
	sid := strings.TrimPrefix(path, "/inventory/stocktake/")
	x.json("abbrechen", boss, path+"/cancel", reason, 200)
	if got := x.docs(sid); got != "stocktake_protocol" {
		t.Fatalf("nach dem Abbrechen: %q", got)
	}

	// Altinventur: abgeschlossen ohne Protokoll, Verlauf als „legacy“ gekennzeichnet (wie die Migration)
	old := x.createDocs(boss, root)
	oid := strings.TrimPrefix(old, "/inventory/stocktake/")
	x.h.stocktakeProtocol = nil
	x.json("abbrechen", boss, old+"/cancel", reason, 200)
	x.h.stocktakeProtocol = x.h.storeStocktakeDocument
	ctx := context.Background()
	tx, err := x.pool.Begin(ctx)
	x.must(err)
	defer tx.Rollback(ctx) //nolint:errcheck
	_, err = tx.Exec(ctx, `SET LOCAL session_replication_role = replica`)
	x.must(err)
	_, err = tx.Exec(ctx, `UPDATE inventory_session_events SET details = details || '{"legacy": true}'::jsonb WHERE session_id = $1::uuid`, oid)
	x.must(err)
	x.must(tx.Commit(ctx))

	x.page(counter, old+"/protocol", http.StatusNotFound)
	if html := x.page(counter, old, 200); strings.Contains(html, "Protokoll nachträglich erstellen") {
		t.Error("Knopf ohne Korrektur-Recht")
	}
	if html := x.page(boss, old, 200); !strings.Contains(html, "Protokoll nachträglich erstellen") {
		t.Error("Knopf für die Altinventur fehlt")
	}
	if w := x.do(counter, "POST", old+"/protocol", url.Values{}, nil); w.Code != http.StatusForbidden {
		t.Errorf("nachträglich ohne Recht: HTTP %d", w.Code)
	}
	if got := x.docs(oid); got != "" {
		t.Fatalf("Altinventur bekam von selbst: %q", got)
	}
	if w := x.do(boss, "POST", old+"/protocol", url.Values{}, nil); w.Code != http.StatusSeeOther {
		t.Fatalf("nachträglich: HTTP %d %s", w.Code, w.Body.String())
	}
	x.pdf(counter, old+"/protocol")
}

// Auch Abbrechen über die Schnittstelle erzeugt gleich das Protokoll.
func TestStocktakeDocumentsAPI(t *testing.T) {
	a := newSTAPI(t)
	a.h.stocktakeProtocol = a.h.storeStocktakeDocument
	a.ih.StocktakeClosed = a.h.StocktakeClosed
	root := a.node("IA-Halle ", "lagerort", "", "")
	p1 := a.part("IA-P1 ", "")
	a.stock(p1, root, 5)
	boss := a.person("iabo", "inventory.book", "inventory.correct")
	a.warm()
	s, _, err := a.h.inv.CreateStocktake(context.Background(), &inventory.CreateStocktakeInput{FromNodeID: root, ToNodeID: root}, boss, func([]string) error { return nil })
	a.must(err)
	dir, err := filepath.Abs(filepath.Join("uploads", refStocktake, s.ID))
	a.must(err)
	t.Cleanup(func() {
		_ = os.RemoveAll(dir)
		_ = testdb.PurgeStock(context.Background(), a.pool, testdb.Scope{Sessions: []string{s.ID}, SessionNodes: []string{s.ID}})
	})
	if w := a.call(boss, "POST", "/"+s.ID+"/cancel", map[string]any{"reason": "Falscher Lagerort gewählt"}); w.Code != http.StatusOK {
		t.Fatalf("abbrechen: HTTP %d %s", w.Code, w.Body.String())
	}
	if got := a.id(`SELECT COALESCE(string_agg(doc_kind, ','), '') FROM attachments WHERE ref_type = 'stocktake' AND ref_id = $1::uuid`, s.ID); got != "stocktake_protocol" {
		t.Errorf("Unterlagen: %q", got)
	}
}
