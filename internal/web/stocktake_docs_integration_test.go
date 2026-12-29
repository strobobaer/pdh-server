//go:build integration

package web

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"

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

// stand: Kennung der gezeigten Datei, wie der Browser sie mitschickt.
func (x *stWeb) stand(uid, path string) string {
	x.t.Helper()
	req, w := x.req("GET", path, uid, nil), httptest.NewRecorder()
	req.Header.Set("Accept", "text/html")
	x.rt.ServeHTTP(w, req)
	m := standRe.FindStringSubmatch(w.Body.String())
	if m == nil {
		x.t.Fatalf("GET %s: keine Vorschau", path)
	}
	return m[1]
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

// printed: wessen Originale im Verlauf stehen (Dokumentart:Benutzer).
func (x *stWeb) printed(sid string) string {
	return x.id(`SELECT COALESCE(string_agg(details ->> 'doc' || ':' || user_id::text, ',' ORDER BY details ->> 'doc'), '')
		FROM inventory_session_events WHERE session_id = $1::uuid AND kind = 'printed'`, sid)
}

// copied: jede Seite trägt „Kopie“.
func (x *stWeb) copied(what string, pdf []byte) {
	x.t.Helper()
	if pages, marked := stCopyPages(x.t, pdf); pages == 0 || marked != pages {
		x.t.Errorf("%s: %d von %d Seiten mit „Kopie“", what, marked, pages)
	}
}

// scanCopy: der abgelegte Scan kommt als gekennzeichnetes PDF, die Datei und ihre Prüfsumme bleiben.
func (x *stWeb) scanCopy(uid, path, sid, like string, data []byte) {
	x.t.Helper()
	var id, file, sum string
	x.must(x.pool.QueryRow(context.Background(), `SELECT id::text, filepath, sha256 FROM attachments
		WHERE ref_type = 'stocktake' AND ref_id = $1::uuid AND filename LIKE $2`, sid, like).Scan(&id, &file, &sum))
	out := x.pdf(uid, path+"/documents/"+id)
	x.copied("Scan "+like, out)
	stored, err := os.ReadFile(file)
	x.must(err)
	if h := sha256.Sum256(stored); !bytes.Equal(stored, data) || hex.EncodeToString(h[:]) != sum || bytes.Equal(out, stored) {
		x.t.Errorf("Scan %s: Datei verändert oder ungekennzeichnet ausgegeben", like)
	}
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
	att := x.id(`SELECT id::text FROM attachments WHERE ref_type = 'stocktake' AND ref_id = $1::uuid`, sid)
	file := x.id(`SELECT filepath FROM attachments WHERE id = $1::uuid`, att)
	stored, err := os.ReadFile(file)
	x.must(err)
	// das automatische Erzeugen, Vorabladen und abgelehnte Zugriffe zählen nicht als Ausdruck
	x.page(foreign, path+"/documents/"+att, http.StatusForbidden)
	x.page(viewer, path+"/protocol", http.StatusForbidden)
	pre := x.req("GET", path+"/protocol", counter, nil)
	pre.Header.Set("Sec-Purpose", "prefetch")
	w := httptest.NewRecorder()
	x.rt.ServeHTTP(w, pre)
	x.copied("Vorabladen", w.Body.Bytes())
	if got := x.printed(sid); got != "" {
		t.Fatalf("Original schon verbraucht: %q", got)
	}
	if html := x.page(counter, path, 200); !strings.Contains(html, "Der erste Ausdruck ist das Original") {
		t.Error("Seite ohne Hinweis auf das noch freie Original")
	}
	// erster Ausdruck: das Original, unverändert; jeder weitere auf beiden Wegen mit „Kopie“
	if !bytes.Equal(stored, x.pdf(audit, path+"/protocol")) {
		t.Error("der erste Ausdruck ist nicht das Original")
	}
	if got := x.printed(sid); got != "stocktake_protocol:"+audit {
		t.Fatalf("Ausdruck des Originals: %q", got)
	}
	for _, u := range []string{counter, audit} {
		x.copied("zweiter Ausdruck", x.pdf(u, path+"/documents/"+att))
		x.copied("zweiter Ausdruck", x.pdf(u, path+"/protocol"))
	}
	if got := x.printed(sid); got != "stocktake_protocol:"+audit {
		t.Errorf("zweites Original: %q", got)
	}
	if html := x.page(counter, path, 200); !strings.Contains(html, "Original gedruckt von ") {
		t.Error("Seite nennt nicht, wer das Original gezogen hat")
	}

	// gespeichert = nicht löschbar, und eine veränderte Datei wird nicht angezeigt
	if _, err := x.pool.Exec(context.Background(), `DELETE FROM attachments WHERE id = $1::uuid`, att); err == nil {
		t.Error("Protokoll ließ sich löschen")
	}
	x.must(os.WriteFile(file, append(append([]byte(nil), stored...), 'x'), 0o644))
	x.page(counter, path+"/protocol", http.StatusConflict)
	x.must(os.WriteFile(file, stored, 0o644))

	// Storno: eigener Nachtrag, das Protokoll bleibt
	w = x.do(boss, "POST", path+"/reverse", url.Values{"reason": {"Zum Prüfen wieder zurück"}}, nil)
	if w.Code != http.StatusSeeOther || strings.Contains(w.Header().Get("Location"), "err=") {
		t.Fatalf("stornieren: HTTP %d %s", w.Code, w.Header().Get("Location"))
	}
	if got := x.docs(sid); got != "stocktake_protocol,stocktake_reversal" {
		t.Errorf("nach dem Storno: %q", got)
	}
	if now, err := os.ReadFile(file); err != nil || !bytes.Equal(stored, now) {
		t.Errorf("Protokoll durch Ausdrucke oder Storno verändert: %v", err)
	}
	// Storno-Nachtrag: eigenes Original. Am Spiegel nur Kopie, ohne es zu verbrauchen.
	rev := path + "/documents/" + x.id(`SELECT id::text FROM attachments WHERE ref_type = 'stocktake' AND ref_id = $1::uuid AND doc_kind = 'stocktake_reversal'`, sid)
	x.h.SetMirror(MirrorInfo{On: true})
	x.copied("Spiegel", x.pdf(counter, rev))
	x.h.SetMirror(MirrorInfo{})
	if got := x.printed(sid); got != "stocktake_protocol:"+audit {
		t.Errorf("Spiegel hat verbraucht: %q", got)
	}
	// gleichzeitige Ausdrucke: genau ein Original
	var wg sync.WaitGroup
	bodies := make([][]byte, 6)
	for i := range bodies {
		r := x.req("GET", rev, counter, nil)
		wg.Go(func() {
			w := httptest.NewRecorder()
			x.rt.ServeHTTP(w, r)
			bodies[i] = w.Body.Bytes()
		})
	}
	wg.Wait()
	originals := 0
	for _, b := range bodies {
		if _, marked := stCopyPages(t, b); marked == 0 {
			originals++
		}
	}
	if originals != 1 {
		t.Errorf("gleichzeitige Ausdrucke: %d Originale", originals)
	}

	// Scan: nur mit Zählrecht, nur PDF/JPG/PNG, am Inhalt erkannt
	png := stTestImage(t, 400, 600, true)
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
	// Scan: immer Kopie, die abgelegte Datei bleibt
	x.scanCopy(counter, path, sid, "Unterschrieben % (1).png", png)
	html = x.page(counter, path, 200)
	for _, want := range []string{"Inventurprotokoll", "Storno-Nachtrag", "Unterschriebener Scan", "/documents/", "das Original ist das Papier"} {
		if !strings.Contains(html, want) {
			t.Errorf("Seite nennt %q nicht", want)
		}
	}
}

// Abbrechen erzeugt das Protokoll; Altinventuren bekommen es nur auf Knopfdruck und nur als Kopie.
func TestStocktakeDocumentsCancelAndLegacy(t *testing.T) {
	x := newSTDocs(t)
	root := x.node("IL-Halle ", "lagerort", "", x.dA)
	p1 := x.part("IL-P1 ", "")
	x.stock(p1, root, 5)
	boss := x.person("ilbo", "inventory.book", "inventory.correct", "inventory.view")
	counter := x.person("ilco", "inventory.book")
	audit := x.person("ilau", "inventory.audit")
	foreign := x.person("ilfo", "inventory.book@"+x.dB, "inventory.audit@"+x.dB)
	viewer := x.person("ilvi", "inventory.view")
	x.warm()
	reason := map[string]any{"reason": "Falscher Lagerort gewählt"}

	path := x.createDocs(boss, root)
	sid := strings.TrimPrefix(path, "/inventory/stocktake/")
	x.json("abbrechen", boss, path+"/cancel", reason, 200)
	if got := x.docs(sid); got != "stocktake_protocol" {
		t.Fatalf("nach dem Abbrechen: %q", got)
	}
	// Die Vorschau verbraucht das Original nicht; „Drucken“ bekommt es genau einmal
	x.h.printRoute(x.rt, "/vorschau/{id}/protocol", x.h.StocktakeProtocolPDF)
	pre := "/vorschau/" + sid + "/protocol"
	x.copied("Vorschau", x.pdf(boss, pre))
	x.copied("Vorschau", x.pdf(boss, pre))
	if got := x.printed(sid); got != "" {
		t.Fatalf("Vorschau hat das Original verbraucht: %q", got)
	}
	for i := 0; i < 2; i++ {
		w := x.do(boss, "POST", pre+"/drucken", url.Values{"job": {newPrintJob()}, "ziel": {"pc"}, "stand": {x.stand(boss, pre)}}, nil)
		if w.Code != http.StatusOK || !bytes.HasPrefix(w.Body.Bytes(), []byte("%PDF-")) {
			t.Fatalf("Drucken: HTTP %d %.200s", w.Code, w.Body)
		}
		if _, marked := stCopyPages(t, w.Body.Bytes()); (marked == 0) != (i == 0) {
			t.Errorf("Ausdruck %d: %d Seiten mit „Kopie“", i+1, marked)
		}
	}
	if got := x.printed(sid); got != "stocktake_protocol:"+boss {
		t.Errorf("Original: %q", got)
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
	for _, u := range []string{counter, boss} {
		if html := x.page(u, old, 200); !strings.Contains(html, "Protokoll nachträglich erstellen") {
			t.Error("Knopf für die Altinventur fehlt")
		}
	}
	for _, u := range []string{foreign, viewer} {
		if w := x.do(u, "POST", old+"/protocol", url.Values{}, nil); w.Code != http.StatusForbidden {
			t.Errorf("nachträglich ohne Recht: HTTP %d", w.Code)
		}
	}
	if got := x.docs(oid); got != "" {
		t.Fatalf("Altinventur bekam von selbst: %q", got)
	}
	// wer nur prüft, darf erstellen und ansehen – immer als Kopie, ein Original gibt es nicht
	x.h.printRoute(x.rt, "/neu/{id}/protocol", x.h.StocktakeProtocolPDF)
	if pages, marked := stMarkPages(t, x.pdf(audit, "/neu/"+oid+"/protocol"), printDraftMark); pages == 0 || marked != pages {
		t.Errorf("Vorschau der Altinventur: %d von %d Seiten mit „Entwurf“", marked, pages)
	}
	draft := x.do(audit, "POST", "/neu/"+oid+"/protocol/drucken", url.Values{"job": {newPrintJob()}, "ziel": {"datei"}, "stand": {x.stand(audit, "/neu/"+oid+"/protocol")}}, nil)
	if draft.Code != http.StatusOK {
		t.Fatalf("Entwurf speichern: HTTP %d %.200s", draft.Code, draft.Body)
	}
	if pages, marked := stMarkPages(t, draft.Body.Bytes(), printDraftMark); pages == 0 || marked != pages {
		t.Errorf("gespeicherter Entwurf: %d von %d Seiten gekennzeichnet", marked, pages)
	}
	if got := x.docs(oid); got != "" {
		t.Fatalf("Entwurf wurde abgelegt: %q", got)
	}
	if w := x.do(audit, "POST", old+"/protocol", url.Values{}, nil); w.Header().Get("Location") != old+"/protocol" || x.docs(oid) != "" {
		t.Fatalf("ohne Kennung: HTTP %d %s, abgelegt %q", w.Code, w.Header().Get("Location"), x.docs(oid))
	}
	job := url.Values{"job": {newPrintJob()}}
	for i := 0; i < 2; i++ {
		if w := x.do(audit, "POST", old+"/protocol", job, nil); w.Code != http.StatusSeeOther {
			t.Fatalf("nachträglich: HTTP %d %s", w.Code, w.Body.String())
		}
	}
	if got := x.docs(oid); got != "stocktake_protocol" {
		t.Fatalf("nachträglich abgelegt: %q", got)
	}
	att := x.id(`SELECT id::text FROM attachments WHERE ref_type = 'stocktake' AND ref_id = $1::uuid`, oid)
	for _, p := range []string{"/protocol", "/documents/" + att, "/protocol"} {
		x.copied("Altinventur", x.pdf(audit, old+p))
	}
	if got := x.printed(oid); got != "" {
		t.Errorf("Altinventur hat ein Original: %q", got)
	}

	// Scans der Altinventur: PDF und JPG nur gekennzeichnet; beschädigt = gar nicht
	for i, data := range [][]byte{stTestPDF(t, 2), stTestImage(t, 900, 600, false)} {
		name := []string{"Unterschrieben % (1).pdf", "Unterschrieben % (2).jpg"}[i]
		if w := x.upload(counter, old+"/scan", "s", data); !strings.Contains(w.Header().Get("Location"), "msg=") {
			t.Fatalf("Scan: HTTP %d %s", w.Code, w.Header().Get("Location"))
		}
		x.scanCopy(audit, old, oid, name, data)
	}
	// nicht kennzeichenbar: schon beim Hochladen abgelehnt, nichts gespeichert
	broken := []byte("%PDF-1.7\nGEHEIM, aber kaputt")
	before := x.docs(oid)
	for name, data := range map[string][]byte{
		"s.pdf": broken,
		"e.pdf": stTestEncrypted(t, stTestPDF(t, 1), ""),
		"s.png": []byte("\x89PNG\r\n\x1a\n\x00\x00\x00"),
	} {
		w := x.upload(counter, old+"/scan", name, data)
		loc, err := url.QueryUnescape(w.Header().Get("Location"))
		x.must(err)
		if !strings.Contains(loc, "err=") || !strings.Contains(loc, "nicht gespeichert") {
			t.Errorf("%s hochgeladen: HTTP %d %s", name, w.Code, loc)
		}
	}
	if got := x.docs(oid); got != before {
		t.Fatalf("abgelehnte Datei gespeichert: %q", got)
	}
	// liegt doch eine solche Datei ab, wird sie nie ungekennzeichnet ausgegeben
	uid := x.id(`SELECT $1::uuid::text`, counter)
	x.must(pgx.BeginFunc(context.Background(), x.pool, func(tx pgx.Tx) error {
		return insertStocktakeFile(context.Background(), tx, oid, stocktakeDocSigned, "scan", ".pdf", "Unterschrieben (3).pdf", "application/pdf", "Unterschriebener Scan", uid, broken)
	}))
	bad := x.id(`SELECT id::text FROM attachments WHERE ref_type = 'stocktake' AND ref_id = $1::uuid AND filename LIKE '%(3).pdf'`, oid)
	w := x.do(counter, "GET", old+"/documents/"+bad, nil, nil)
	if w.Code != http.StatusConflict || strings.Contains(w.Body.String(), "GEHEIM") || !strings.Contains(w.Body.String(), "Kopie") {
		t.Errorf("beschädigter Scan: HTTP %d %s", w.Code, w.Body.String())
	}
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

// Ein später erzeugtes Protokoll druckt Lagerorte, Teile und Namen mit dem Stand des Abschlusses.
func TestStocktakeDocumentKeepsNamesOfClose(t *testing.T) {
	x := newSTDocs(t)
	root := x.node("IS-Halle ", "lagerort", "", x.dA)
	n1 := x.node("IS-Fach ", "fach", root, "")
	p1 := x.part("IS-Teil ", "")
	x.stock(p1, n1, 5)
	boss := x.person("isbo", "inventory.book", "inventory.correct", "inventory.storno", "inventory.admin", "inventory.view")
	counter := x.person("isco", "inventory.book")
	x.warm()
	path := x.createDocs(boss, root)
	sid := strings.TrimPrefix(path, "/inventory/stocktake/")
	item := x.rowOf(x.page(counter, path, 200), p1)
	x.json("zählen", counter, path+"/counts", stItems(stocktakeCount{ID: item, Seen: p1, Qty: "3"}), 200)
	x.h.stocktakeProtocol = nil // wie ein gescheiterter erster Versuch
	x.json("buchen", boss, path+"/book", map[string]any{"reason": "Zähler ist schon gegangen"}, 200)

	load := func(reversal bool) *stDocument {
		t.Helper()
		tx, err := x.pool.Begin(context.Background())
		x.must(err)
		defer tx.Rollback(context.Background()) //nolint:errcheck
		load := x.h.loadStocktakeDocument
		if reversal {
			load = x.h.loadStocktakeReversal
		}
		d, _, err := load(context.Background(), tx, sid)
		x.must(err)
		return d
	}
	text := func(d *stDocument) string {
		s := []string{d.Place, d.CreatedBy, d.ClosedBy, d.ExceptionBy}
		for _, r := range d.Rows {
			s = append(s, r.Path, r.Number, r.Name, r.Unit)
			for _, e := range r.Entries {
				s = append(s, e.By)
			}
		}
		for _, c := range d.Counters {
			s = append(s, c.Name)
		}
		return strings.Join(s, "|")
	}
	rename := func(mark string) {
		x.exec(`UPDATE storage_nodes SET name = name || $2 WHERE id = ANY($1::uuid[])`, []string{root, n1}, mark)
		x.exec(`UPDATE spare_parts SET name = name || $2, part_number = part_number || $2, unit = $2 WHERE id = $1::uuid`, p1, mark)
		x.exec(`UPDATE users SET last_name = last_name || $2 WHERE id = ANY($1::uuid[])`, []string{boss, counter}, mark)
	}
	before := text(load(false))
	rename(" NEU")
	if got := text(load(false)); got != before {
		t.Errorf("Protokoll nach dem Umbenennen:\n%s\nerwartet\n%s", got, before)
	}

	// Storno-Nachtrag: Stand des Stornos
	if w := x.do(boss, "POST", path+"/reverse", url.Values{"reason": {"Zum Prüfen wieder zurück"}}, nil); w.Code != http.StatusSeeOther {
		t.Fatalf("stornieren: HTTP %d %s", w.Code, w.Body.String())
	}
	lines := func(d *stDocument) string {
		s := []string{d.Place, d.ReversedBy}
		for _, l := range d.Storno {
			s = append(s, l.Path, l.Number, l.Name, l.Unit)
		}
		return strings.Join(s, "|")
	}
	atReversal := load(true)
	if len(atReversal.Storno) == 0 {
		t.Fatal("keine Gegenbuchung im Nachtrag")
	}
	rename(" SPÄTER")
	if got := lines(load(true)); got != lines(atReversal) {
		t.Errorf("Nachtrag nach dem Umbenennen:\n%s\nerwartet\n%s", got, lines(atReversal))
	}
}

// Ohne Protokoll entsteht kein Storno-Nachtrag (er stünde dauerhaft mit „kein Protokoll“ da);
// der Nachlauf legt beide an.
func TestStocktakeReversalWaitsForProtocol(t *testing.T) {
	x := newSTDocs(t)
	root := x.node("IW-Halle ", "lagerort", "", x.dA)
	p1 := x.part("IW-P1 ", "")
	x.stock(p1, root, 5)
	boss := x.person("iwbo", "inventory.book", "inventory.correct", "inventory.storno", "inventory.admin", "inventory.view")
	x.warm()
	path := x.createDocs(boss, root)
	sid := strings.TrimPrefix(path, "/inventory/stocktake/")
	item := x.rowOf(x.page(boss, path, 200), p1)
	x.json("zählen", boss, path+"/counts", stItems(stocktakeCount{ID: item, Seen: p1, Qty: "3"}), 200)
	x.h.stocktakeProtocol = func(ctx context.Context, tx pgx.Tx, id, kind string) error {
		if kind == stocktakeDocProtocol {
			return errors.New("kein Platz")
		}
		return x.h.storeStocktakeDocument(ctx, tx, id, kind)
	}
	x.json("buchen", boss, path+"/book", map[string]any{"reason": "Zähler ist schon gegangen"}, 200)
	if w := x.do(boss, "POST", path+"/reverse", url.Values{"reason": {"Zum Prüfen wieder zurück"}}, nil); w.Code != http.StatusSeeOther {
		t.Fatalf("stornieren: HTTP %d %s", w.Code, w.Body.String())
	}
	if got := x.docs(sid); got != "" {
		t.Fatalf("ohne Protokoll angelegt: %q", got)
	}
	x.h.stocktakeProtocol = x.h.storeStocktakeDocument
	x.h.ensureStocktakeProtocol(context.Background(), sid, stocktakeDocReversal) //nolint:errcheck
	if got := x.docs(sid); got != "stocktake_protocol,stocktake_reversal" {
		t.Errorf("nach dem Nachholen: %q", got)
	}
}

// stBrokenWriter: die Verbindung bricht beim Ausliefern ab.
type stBrokenWriter struct{ *httptest.ResponseRecorder }

func (stBrokenWriter) Write([]byte) (int, error) { return 0, errors.New("verbindung weg") }

// Das Original gilt erst als gezogen, wenn die Datei ohne Fehler hinausging.
func TestStocktakeOriginalOnlyWhenDelivered(t *testing.T) {
	x := newSTDocs(t)
	root := x.node("IO-Halle ", "lagerort", "", x.dA)
	p1 := x.part("IO-P1 ", "")
	x.stock(p1, root, 5)
	boss := x.person("iobo", "inventory.book", "inventory.correct", "inventory.view")
	x.warm()
	path := x.createDocs(boss, root)
	sid := strings.TrimPrefix(path, "/inventory/stocktake/")
	x.json("abbrechen", boss, path+"/cancel", map[string]any{"reason": "Falscher Lagerort gewählt"}, 200)

	x.rt.ServeHTTP(stBrokenWriter{httptest.NewRecorder()}, x.req("GET", path+"/protocol", boss, nil))
	if got := x.printed(sid); got != "" {
		t.Fatalf("Original verbraucht, obwohl nichts ankam: %q", got)
	}
	x.pdf(boss, path+"/protocol")
	if got := x.printed(sid); got != "stocktake_protocol:"+boss {
		t.Errorf("Ausdruck des Originals: %q", got)
	}
	x.copied("zweiter Ausdruck", x.pdf(boss, path+"/protocol"))
}
