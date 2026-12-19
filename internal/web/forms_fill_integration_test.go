//go:build integration

// Ausfüllformulare D9b: Ablauf (anlegen, speichern, Bedingung, Foto, Unterschrift, abgeben, PDF, Ablage am Bezug),
// Unveränderlichkeit, Sicht je Abteilung und Stornieren.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run FormFill ./internal/web/
package web

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"html/template"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"runtime/debug"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
	"pdh/internal/modules/document"
	"pdh/internal/modules/protocol"
)

type ffEnv struct {
	*atEnv
	h                              *Handler
	rt                             chi.Router
	dept, deptB, asset             string
	user, other, outsider, adm, viewonly string
	docID                          string
}

func ffInput(t string, y float64, in protocol.Input) protocol.Element {
	return protocol.Element{Type: t, X: 0, Y: y, W: 180, H: 8, Input: &in}
}

func newFFEnv(t *testing.T) *ffEnv {
	t.Helper()
	e := &ffEnv{atEnv: newATEnv(t)}
	e.dept, e.deptB = e.atEnv.dept("FF-A"), e.atEnv.dept("FF-B")
	e.user, e.other, e.outsider = e.atEnv.user("ffu", "viewer", false), e.atEnv.user("ffo", "viewer", false), e.atEnv.user("ffx", "viewer", false)
	e.adm = e.atEnv.user("ffa", "viewer", false)
	e.viewonly = e.atEnv.user("ffv", "viewer", false)
	e.grant(e.viewonly, "forms.view", e.dept, true)
	for _, u := range []string{e.user, e.other, e.adm} {
		e.exec(`UPDATE users SET department_id = $2::uuid WHERE id = $1::uuid`, u, e.dept)
	}
	e.asset = e.infra("FF-Anlage ", e.dept, "")
	e.grant(e.user, "forms.view", e.dept, true)
	e.grant(e.user, "forms.print", e.dept, true)
	e.grant(e.user, "infrastructure.view", e.dept, true)
	e.grant(e.other, "forms.view", e.dept, true)
	e.grant(e.other, "forms.print", e.dept, true)
	e.grant(e.outsider, "forms.view", e.deptB, true)
	e.grant(e.adm, "forms.view", e.dept, true)
	e.grant(e.adm, "forms.admin", e.dept, true)
	e.warm()

	def := document.DefaultFillDefinition()
	def.Fill = &document.FillSpec{Refs: map[string]string{document.RefAsset: document.RefAllowed}}
	min, max := 0.0, 100.0
	def.Pages[0].Body = []protocol.Element{
		{Type: protocol.ElText, Text: "{doc_name}", X: 0, Y: 0, W: 180, H: 8},
		ffInput(protocol.ElInText, 10, protocol.Input{Key: "name", Label: "Name", Required: true}),
		ffInput(protocol.ElInNumber, 20, protocol.Input{Key: "menge", Label: "Menge", Unit: "kg", Min: &min, Max: &max}),
		ffInput(protocol.ElInChoice, 30, protocol.Input{Key: "ok", Label: "In Ordnung", Required: true, Options: []string{"Ja", "Nein"}}),
		ffInput(protocol.ElInText, 40, protocol.Input{Key: "grund", Label: "Grund", Required: true, ShowIf: &protocol.ShowIf{Key: "ok", Op: "eq", Value: "Nein"}}),
		ffInput(protocol.ElInPhoto, 50, protocol.Input{Key: "foto", Label: "Foto", MaxPhotos: 2}),
		ffInput(protocol.ElInSign, 60, protocol.Input{Key: "unterschrift", Label: "Unterschrift", Required: true}),
	}
	doc := &document.Document{Kind: string(document.KindFormFill), Name: "FF-Test " + e.sfx, Scope: document.ScopeDepartment, DepartmentID: e.dept}
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	e.must(e.h0().docStore().CreateReleased(e.ctx, tx, doc, def, "Test", document.Actor{ID: e.adm, Name: "Admin"}, time.Now().AddDate(0, 0, -1)))
	e.must(tx.Commit(e.ctx))
	e.docID = doc.ID
	t.Cleanup(func() {
		bg := context.Background()
		tx, err := e.pool.Begin(bg)
		if err != nil {
			return
		}
		defer tx.Rollback(bg)
		_, _ = tx.Exec(bg, `SET LOCAL session_replication_role = replica`)
		_, _ = tx.Exec(bg, `DELETE FROM report_deliveries WHERE report_kind = 'form' AND report_id IN (SELECT id FROM form_instances WHERE document_id = $1::uuid)`, doc.ID)
		_, _ = tx.Exec(bg, `DELETE FROM doc_events WHERE form_instance_id IN (SELECT id FROM form_instances WHERE document_id = $1::uuid)`, doc.ID)
		_, _ = tx.Exec(bg, `DELETE FROM form_instances WHERE document_id = $1::uuid`, doc.ID)
		_, _ = tx.Exec(bg, `DELETE FROM attachments WHERE ref_id = $1::uuid`, e.asset)
		_, _ = tx.Exec(bg, `UPDATE documents SET current_revision_id = NULL WHERE id = $1::uuid`, doc.ID)
		_, _ = tx.Exec(bg, `DELETE FROM document_uses WHERE document_id = $1::uuid`, doc.ID)
		_, _ = tx.Exec(bg, `DELETE FROM document_revisions WHERE document_id = $1::uuid`, doc.ID)
		_, _ = tx.Exec(bg, `DELETE FROM documents WHERE id = $1::uuid`, doc.ID)
		_ = tx.Commit(bg)
	})
	e.h = e.h0()
	rt := chi.NewRouter()
	rt.Get("/forms/instances", e.h.FormInstList)
	rt.Get("/forms/instances/{id}", e.h.FormInstPage)
	rt.Post("/forms/{id}/start", e.h.FormFillStart)
	rt.Post("/forms/instances/{id}/save", e.h.FormInstSave)
	rt.Post("/forms/instances/{id}/sign", e.h.FormInstSign)
	rt.Post("/forms/instances/{id}/discard", e.h.FormInstDiscard)
	rt.Post("/forms/instances/{id}/void", e.h.FormInstVoid)
	rt.Get("/forms/instances/{id}/pdf", e.h.FormInstPDFFile)
	rt.Get("/forms/instances/{id}/att/{att}", e.h.FormInstAttFile)
	e.rt = rt
	return e
}

// Die Seitenvorlagen laden die Tests nicht (leerer Satz): Seiten enden dann mit einem Vorlagenfehler nach dem schon gesetzten
// Status – ein Absturz (Panic) ist dagegen immer ein Fehler (siehe do).
func (e *ffEnv) h0() *Handler {
	return &Handler{db: e.pool, rbac: e.rb, jwtSecret: "test-geheim", tmpl: template.New("ff-test")}
}

func (e *ffEnv) do(uid, method, path string, body io.Reader, ctype string, hdr ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, body)
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	req = withUser(req, &users.User{ID: uid, Role: users.Role("viewer"), FirstName: "T", LastName: "U"})
	rec := httptest.NewRecorder()
	func() {
		// Jeder Absturz lässt den Test scheitern (kein Schlucken, auch nicht nach gesetztem Status).
		defer func() {
			if p := recover(); p != nil {
				e.t.Errorf("Absturz bei %s %s (Status %d): %v\n%s", method, path, rec.Code, p, debug.Stack())
			}
		}()
		e.rt.ServeHTTP(rec, req)
	}()
	return rec
}

func (e *ffEnv) form(uid, path string, v url.Values) *httptest.ResponseRecorder {
	return e.do(uid, http.MethodPost, path, strings.NewReader(v.Encode()), "application/x-www-form-urlencoded")
}

func (e *ffEnv) start(uid string, v url.Values) (string, int) {
	rec := e.form(uid, "/forms/"+e.docID+"/start", v)
	loc := rec.Header().Get("Location")
	return strings.TrimPrefix(loc, "/forms/instances/"), rec.Code
}

func (e *ffEnv) version(iid string) string {
	return e.id(`SELECT version::text FROM form_instances WHERE id = $1::uuid`, iid)
}

func ffPNG(t *testing.T) string {
	img := image.NewRGBA(image.Rect(0, 0, 200, 80))
	for x := 10; x < 190; x++ {
		img.Set(x, 40, color.Black)
		img.Set(x, 41, color.Black)
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
}

func ffJPEG(t *testing.T) []byte {
	img := image.NewRGBA(image.Rect(0, 0, 40, 30))
	for x := 0; x < 40; x++ {
		for y := 0; y < 30; y++ {
			img.Set(x, y, color.RGBA{R: uint8(x * 6), G: uint8(y * 8), B: 120, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, nil); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func (e *ffEnv) saveMultipart(uid, iid string, fields map[string]string, files map[string][]byte) *httptest.ResponseRecorder {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for k, v := range fields {
		_ = mw.WriteField(k, v)
	}
	for k, data := range files {
		fw, _ := mw.CreateFormFile(k, "foto.jpg")
		_, _ = fw.Write(data)
	}
	_ = mw.Close()
	return e.do(uid, http.MethodPost, "/forms/instances/"+iid+"/save", &buf, mw.FormDataContentType())
}

func TestFormFillFlow(t *testing.T) {
	e := newFFEnv(t)

	// Abteilung fremd: das Formular gibt es nicht; Bezug ohne Recht: abgewiesen
	if _, code := e.start(e.outsider, url.Values{}); code != http.StatusNotFound {
		t.Errorf("fremde Abteilung: HTTP %d", code)
	}
	if rec := e.form(e.user, "/forms/"+e.docID+"/start", url.Values{"ref_asset": {e.id(`SELECT gen_random_uuid()::text`)}}); !strings.Contains(rec.Header().Get("Location"), "refbad") {
		t.Errorf("unbekannter Bezug: %d %q", rec.Code, rec.Header().Get("Location"))
	}

	iid, code := e.start(e.user, url.Values{"ref_asset": {e.asset}})
	if code != http.StatusSeeOther || iid == "" {
		t.Fatalf("anlegen: HTTP %d %q", code, iid)
	}
	if got := e.id(`SELECT department_id::text FROM form_instances WHERE id = $1::uuid`, iid); got != e.dept {
		t.Errorf("Abteilung der Instanz = %s, erwartet %s", got, e.dept)
	}
	// andere Personen sehen den Entwurf nicht
	if rec := e.do(e.other, http.MethodGet, "/forms/instances/"+iid+"/pdf", nil, ""); rec.Code != http.StatusNotFound {
		t.Errorf("fremder Entwurf: HTTP %d", rec.Code)
	}

	// Speichern mit Bedingung: Grund fehlt noch; Foto dazu; Zahl mit Komma
	rec := e.saveMultipart(e.user, iid, map[string]string{"version": e.version(iid), "act": "save", "f_name": "Anna", "f_menge": "12,5", "f_ok": "Nein"},
		map[string][]byte{"p_foto": ffJPEG(t)})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("speichern: HTTP %d %s", rec.Code, rec.Body.String())
	}
	if n := e.id(`SELECT count(*)::text FROM form_attachments WHERE instance_id = $1::uuid AND kind = 'photo'`, iid); n != "1" {
		t.Errorf("Fotos = %s", n)
	}
	if v := e.id(`SELECT value::text FROM form_answers WHERE instance_id = $1::uuid AND key = 'menge'`, iid); v != "12.5" {
		t.Errorf("Zahl = %s", v)
	}
	// Abgabe ohne Grund und Unterschrift: abgewiesen, bleibt Entwurf (Seite wird dann gezeichnet: nur Datenbank prüfen)
	func() {
		defer func() { _ = recover() }()
		e.saveMultipart(e.user, iid, map[string]string{"version": e.version(iid), "act": "submit", "f_name": "Anna", "f_menge": "12,5", "f_ok": "Nein"}, nil)
	}()
	if st := e.id(`SELECT state FROM form_instances WHERE id = $1::uuid`, iid); st != "draft" {
		t.Fatalf("Zustand nach unvollständiger Abgabe = %s", st)
	}
	// Veraltete Seite: Versionsstand passt nicht
	t.Logf("Version vor veraltet: %s", e.version(iid))
	if rec := e.do(e.user, http.MethodPost, "/forms/instances/"+iid+"/save", strings.NewReader("version=1&f_name=X"), "application/x-www-form-urlencoded", "X-PDH-Auto", "1"); rec.Code != http.StatusConflict {
		t.Errorf("veraltet: HTTP %d %s", rec.Code, rec.Body.String())
	}
	// Zwischenspeichern (Auto) mit richtigem Stand
	if rec := e.do(e.user, http.MethodPost, "/forms/instances/"+iid+"/save", strings.NewReader("version="+e.version(iid)+"&f_name=Anna&f_ok=Nein&f_grund=defekt&f_menge=12,5"), "application/x-www-form-urlencoded", "X-PDH-Auto", "1"); rec.Code != http.StatusOK {
		t.Fatalf("Auto: HTTP %d %s", rec.Code, rec.Body.String())
	}
	// Unterschrift frisch zeichnen
	if rec := e.form(e.user, "/forms/instances/"+iid+"/sign", url.Values{"key": {"unterschrift"}, "png": {ffPNG(t)}, "version": {e.version(iid)}}); rec.Code != http.StatusOK {
		t.Fatalf("Unterschrift: HTTP %d %s", rec.Code, rec.Body.String())
	}
	if rec := e.form(e.user, "/forms/instances/"+iid+"/sign", url.Values{"key": {"nichtda"}, "png": {ffPNG(t)}, "version": {e.version(iid)}}); rec.Code != http.StatusBadRequest {
		t.Errorf("Unterschrift fremdes Feld: HTTP %d", rec.Code)
	}
	if rec := e.form(e.user, "/forms/instances/"+iid+"/sign", url.Values{"key": {"unterschrift"}, "png": {"data:image/png;base64,AAAA"}, "version": {e.version(iid)}}); rec.Code != http.StatusBadRequest {
		t.Errorf("Unterschrift kein PNG: HTTP %d", rec.Code)
	}
	var signer string
	e.must(e.pool.QueryRow(e.ctx, `SELECT signer_user_id::text FROM form_signatures WHERE instance_id = $1::uuid AND key = 'unterschrift'`, iid).Scan(&signer))
	if signer != e.user {
		t.Errorf("Unterzeichner = %s", signer)
	}

	// Abgabe
	rec = e.saveMultipart(e.user, iid, map[string]string{"version": e.version(iid), "act": "submit", "f_name": "Anna", "f_menge": "12,5", "f_ok": "Nein", "f_grund": "defekt"}, nil)
	if rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "submitted") {
		t.Fatalf("Abgabe: HTTP %d %s %s", rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	var st, fp, pdfAtt, sha string
	var pdfLen int
	e.must(e.pool.QueryRow(e.ctx, `SELECT state, answers_fp, COALESCE(pdf_attachment_id::text, ''), pdf_sha256, length(pdf_data) FROM form_instances WHERE id = $1::uuid`, iid).Scan(&st, &fp, &pdfAtt, &sha, &pdfLen))
	if st != "submitted" || len(fp) != 64 || pdfAtt == "" || pdfLen < 1000 || sha == "" {
		t.Fatalf("nach Abgabe: %s fp=%q att=%q len=%d", st, fp, pdfAtt, pdfLen)
	}
	if n := e.id(`SELECT count(*)::text FROM attachments WHERE ref_type = 'infrastructure' AND ref_id = $1::uuid AND mimetype = 'application/pdf'`, e.asset); n != "1" {
		t.Errorf("Kopie an der Anlage = %s", n)
	}
	// zweite Abgabe: nicht mehr änderbar
	if rec := e.saveMultipart(e.user, iid, map[string]string{"version": e.version(iid), "act": "submit"}, nil); rec.Code != http.StatusConflict {
		t.Errorf("zweite Abgabe: HTTP %d", rec.Code)
	}
	// Unveränderlich: auch direkt in der Datenbank
	if _, err := e.pool.Exec(e.ctx, `UPDATE form_answers SET value = '"x"'::jsonb WHERE instance_id = $1::uuid AND key = 'name'`, iid); err == nil {
		t.Error("Antwort einer abgegebenen Instanz ließ sich ändern")
	}
	if _, err := e.pool.Exec(e.ctx, `UPDATE form_instances SET ref_id = gen_random_uuid() WHERE id = $1::uuid`, iid); err == nil {
		t.Error("Bezug einer abgegebenen Instanz ließ sich ändern")
	}
	if _, err := e.pool.Exec(e.ctx, `UPDATE form_instances SET revision = 9 WHERE id = $1::uuid`, iid); err == nil {
		t.Error("Bindung an die Revision ließ sich ändern")
	}
	if _, err := e.pool.Exec(e.ctx, `DELETE FROM form_instances WHERE id = $1::uuid`, iid); err == nil {
		t.Error("abgegebene Instanz ließ sich löschen")
	}
	if _, err := e.pool.Exec(e.ctx, `UPDATE form_instances SET state = 'draft' WHERE id = $1::uuid`, iid); err == nil {
		t.Error("abgegebene Instanz ließ sich zurück in den Entwurf setzen")
	}

	// PDF: Besitzer und Drucken-Recht ja, Fremde Abteilung nein
	if rec := e.do(e.user, http.MethodGet, "/forms/instances/"+iid+"/pdf", nil, ""); rec.Code != http.StatusOK || !bytes.HasPrefix(rec.Body.Bytes(), []byte("%PDF")) {
		t.Errorf("PDF Besitzer: HTTP %d", rec.Code)
	}
	if rec := e.do(e.other, http.MethodGet, "/forms/instances/"+iid+"/pdf", nil, ""); rec.Code != http.StatusOK {
		t.Errorf("PDF mit forms.print: HTTP %d", rec.Code)
	}
	if rec := e.do(e.outsider, http.MethodGet, "/forms/instances/"+iid+"/pdf", nil, ""); rec.Code != http.StatusNotFound {
		t.Errorf("PDF fremde Abteilung: HTTP %d", rec.Code)
	}
	if rec := e.do(e.viewonly, http.MethodGet, "/forms/instances/"+iid+"/pdf", nil, ""); rec.Code != http.StatusNotFound {
		t.Errorf("PDF ohne forms.print: HTTP %d", rec.Code)
	}
	// Foto: nur wer die Instanz sehen darf
	attID := e.id(`SELECT id::text FROM form_attachments WHERE instance_id = $1::uuid AND kind = 'photo'`, iid)
	if rec := e.do(e.other, http.MethodGet, "/forms/instances/"+iid+"/att/"+attID, nil, ""); rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/jpeg" {
		t.Errorf("Foto: HTTP %d %s", rec.Code, rec.Header().Get("Content-Type"))
	}
	if rec := e.do(e.outsider, http.MethodGet, "/forms/instances/"+iid+"/att/"+attID, nil, ""); rec.Code != http.StatusNotFound {
		t.Errorf("Foto fremde Abteilung: HTTP %d", rec.Code)
	}

	// Stornieren: nur forms.admin, mit Grund
	if rec := e.form(e.user, "/forms/instances/"+iid+"/void", url.Values{"reason": {"Irrtum"}}); rec.Code != http.StatusForbidden {
		t.Errorf("Storno ohne Recht: HTTP %d", rec.Code)
	}
	if rec := e.form(e.adm, "/forms/instances/"+iid+"/void", url.Values{"reason": {"  "}}); !strings.Contains(rec.Header().Get("Location"), "noreason") {
		t.Errorf("Storno ohne Grund: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	if rec := e.form(e.adm, "/forms/instances/"+iid+"/void", url.Values{"reason": {"Irrtum"}}); rec.Code != http.StatusSeeOther {
		t.Errorf("Storno: HTTP %d", rec.Code)
	}
	var reason string
	e.must(e.pool.QueryRow(e.ctx, `SELECT state || ':' || void_reason FROM form_instances WHERE id = $1::uuid`, iid).Scan(&reason))
	if reason != "void:Irrtum" {
		t.Errorf("nach Storno: %s", reason)
	}
	if rec := e.form(e.adm, "/forms/instances/"+iid+"/void", url.Values{"reason": {"nochmal"}}); rec.Code != http.StatusConflict {
		t.Errorf("zweites Storno: HTTP %d", rec.Code)
	}
	if _, err := e.pool.Exec(e.ctx, `UPDATE form_instances SET void_reason = 'anders' WHERE id = $1::uuid`, iid); err == nil {
		t.Error("stornierte Instanz ließ sich ändern")
	}

	// Entwurf verwerfen
	iid2, _ := e.start(e.user, url.Values{})
	if rec := e.form(e.other, "/forms/instances/"+iid2+"/discard", url.Values{}); rec.Code != http.StatusNotFound {
		t.Errorf("fremden Entwurf verwerfen: HTTP %d", rec.Code)
	}
	if rec := e.form(e.user, "/forms/instances/"+iid2+"/discard", url.Values{}); rec.Code != http.StatusSeeOther {
		t.Errorf("Entwurf verwerfen: HTTP %d", rec.Code)
	}
	if n := e.id(`SELECT count(*)::text FROM form_instances WHERE id = $1::uuid`, iid2); n != "0" {
		t.Errorf("verworfener Entwurf existiert noch")
	}
	_ = json.Marshal
}

// Zwei gleichzeitige Abgaben derselben Instanz: genau eine gelingt.
func TestFormFillSubmitOnce(t *testing.T) {
	e := newFFEnv(t)
	iid, _ := e.start(e.user, url.Values{})
	e.do(e.user, http.MethodPost, "/forms/instances/"+iid+"/save", strings.NewReader("version="+e.version(iid)+"&f_name=A&f_ok=Ja"), "application/x-www-form-urlencoded", "X-PDH-Auto", "1")
	if rec := e.form(e.user, "/forms/instances/"+iid+"/sign", url.Values{"key": {"unterschrift"}, "png": {ffPNG(t)}, "version": {e.version(iid)}}); rec.Code != http.StatusOK {
		t.Fatalf("Unterschrift: HTTP %d", rec.Code)
	}
	ver := e.version(iid)
	codes := make(chan int, 2)
	for i := 0; i < 2; i++ {
		go func() {
			rec := e.saveMultipart(e.user, iid, map[string]string{"version": ver, "act": "submit", "f_name": "A", "f_ok": "Ja"}, nil)
			if rec.Code != http.StatusSeeOther && rec.Code != http.StatusConflict {
				t.Logf("Abgabe: %d %s", rec.Code, rec.Body.String())
			}
			codes <- rec.Code
		}()
	}
	a, b := <-codes, <-codes
	if !(a == http.StatusSeeOther && b == http.StatusConflict) && !(b == http.StatusSeeOther && a == http.StatusConflict) {
		t.Errorf("zwei Abgaben: %d und %d", a, b)
	}
	if n := e.id(`SELECT count(*)::text FROM document_uses WHERE document_id = $1::uuid AND output = 'pdf'`, e.docID); n != "1" {
		t.Errorf("Verwendungen = %s", n)
	}
}
