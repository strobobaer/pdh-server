//go:build integration

// Ausfüllformulare D9b, Härtung (0.82.287): Rechte des Erstellers, Ablage am Bezug, Unterschrift und Versionsprüfung,
// Abgabe nur ohne Eingabefehler, Zwischenspeichern, Fotos, Auslöser der Migration 424.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run FormFillHarden ./internal/web/
package web

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/users"
)

func (e *ffEnv) revoke(uid, perm string) {
	e.t.Helper()
	e.exec(`DELETE FROM user_permissions WHERE user_id = $1::uuid AND permission_id = (SELECT id FROM permissions WHERE key = $2)`, uid, perm)
	e.warm()
}

// ffPNGAt: eine andere Zeichnung (anderer Strich), damit sie nicht als wiederverwendetes Bild gilt.
func ffPNGAt(t *testing.T, y int) string {
	img := image.NewRGBA(image.Rect(0, 0, 200, 80))
	for x := 10; x < 190; x++ {
		img.Set(x, y, color.Black)
		img.Set(x, y+1, color.Black)
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
}

func (e *ffEnv) signPNG(uid, iid, png string) *httptest.ResponseRecorder {
	return e.form(uid, "/forms/instances/"+iid+"/sign", url.Values{"key": {"unterschrift"}, "png": {png}, "version": {e.version(iid)}})
}

func (e *ffEnv) auto(uid, iid, body string) *httptest.ResponseRecorder {
	return e.do(uid, http.MethodPost, "/forms/instances/"+iid+"/save", strings.NewReader("version="+e.version(iid)+"&"+body), "application/x-www-form-urlencoded", "X-PDH-Auto", "1")
}

// B1: Wer das Ausfüllrecht an der Abteilung verliert, ändert, verwirft und liest auch eigene Entwürfe nicht mehr;
// eigene abgegebene Formulare bleiben einsehbar (PDF).
func TestFormFillHardenRights(t *testing.T) {
	e := newFFEnv(t)
	iid, code := e.start(e.user, url.Values{"ref_asset": {e.asset}})
	if code != http.StatusSeeOther {
		t.Fatalf("anlegen: %d", code)
	}
	e.auto(e.user, iid, "f_name=A&f_ok=Ja")
	if rec := e.signPNG(e.user, iid, ffPNG(t)); rec.Code != http.StatusOK {
		t.Fatalf("Unterschrift: %d %s", rec.Code, rec.Body.String())
	}
	rec := e.saveMultipart(e.user, iid, map[string]string{"version": e.version(iid), "act": "submit", "f_name": "A", "f_ok": "Ja"}, nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("Abgabe: %d %s", rec.Code, rec.Body.String())
	}
	// eigenes abgegebenes Formular bleibt lesbar, auch ohne Ausfüllrecht
	iid2, _ := e.start(e.user, url.Values{})
	e.revoke(e.user, "forms.view")
	e.grant(e.user, "forms.view", e.deptB, true)
	e.warm()
	if rec := e.do(e.user, http.MethodGet, "/forms/instances/"+iid+"/pdf", nil, ""); rec.Code != http.StatusOK {
		t.Errorf("eigenes PDF ohne Ausfüllrecht: %d", rec.Code)
	}
	// aber der Entwurf: nichts mehr
	if rec := e.saveMultipart(e.user, iid2, map[string]string{"version": e.version(iid2), "act": "save", "f_name": "X"}, nil); rec.Code != http.StatusNotFound {
		t.Errorf("Entwurf speichern ohne Recht: %d", rec.Code)
	}
	if rec := e.form(e.user, "/forms/instances/"+iid2+"/discard", url.Values{}); rec.Code != http.StatusNotFound {
		t.Errorf("Entwurf verwerfen ohne Recht: %d", rec.Code)
	}
	if rec := e.signPNG(e.user, iid2, ffPNG(t)); rec.Code != http.StatusNotFound {
		t.Errorf("Unterschrift ohne Recht: %d", rec.Code)
	}
}

// B3: Ohne Recht an der Abteilung des Bezugs entsteht gar kein Entwurf.
func TestFormFillHardenStartNoRow(t *testing.T) {
	e := newFFEnv(t)
	other := e.infra("FF-B-Anlage ", e.deptB, "")
	e.exec(`DELETE FROM user_permissions WHERE user_id = $1::uuid AND permission_id = (SELECT id FROM permissions WHERE key = $2)`, e.user, "infrastructure.view")
	e.grant(e.user, "infrastructure.view", "", true)
	e.warm()
	// Bezug in Abteilung B: die Person hat das Formularrecht nur in A
	rec := e.form(e.user, "/forms/"+e.docID+"/start", url.Values{"ref_asset": {other}})
	if rec.Code != http.StatusForbidden {
		t.Errorf("Anlegen ohne Recht an der Abteilung des Bezugs: %d", rec.Code)
	}
	if n := e.id(`SELECT count(*)::text FROM form_instances WHERE created_by = $1::uuid`, e.user); n != "0" {
		t.Errorf("Entwürfe nach verweigertem Anlegen = %s", n)
	}
}

// B2: Fehlt das Recht am Bezug, wird die Kopie nicht abgelegt, die Abgabe gilt trotzdem.
func TestFormFillHardenNoCopy(t *testing.T) {
	e := newFFEnv(t)
	iid, _ := e.start(e.user, url.Values{"ref_asset": {e.asset}})
	e.auto(e.user, iid, "f_name=A&f_ok=Ja")
	if rec := e.signPNG(e.user, iid, ffPNG(t)); rec.Code != http.StatusOK {
		t.Fatalf("Unterschrift: %d", rec.Code)
	}
	e.revoke(e.user, "infrastructure.view")
	e.grant(e.user, "infrastructure.view", "", false)
	e.warm()
	rec := e.saveMultipart(e.user, iid, map[string]string{"version": e.version(iid), "act": "submit", "f_name": "A", "f_ok": "Ja"}, nil)
	if rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "submittednocopy") {
		t.Fatalf("Abgabe: %d %s", rec.Code, rec.Header().Get("Location"))
	}
	if n := e.id(`SELECT count(*)::text FROM attachments WHERE ref_id = $1::uuid AND mimetype = 'application/pdf'`, e.asset); n != "0" {
		t.Errorf("Kopie ohne Recht abgelegt: %s", n)
	}
	if st := e.id(`SELECT state FROM form_instances WHERE id = $1::uuid`, iid); st != "submitted" {
		t.Errorf("Zustand = %s", st)
	}
}

// B6: Unterschrift an Version und Inhaltsstand gebunden; leere und wiederverwendete Bilder werden abgewiesen.
func TestFormFillHardenSignature(t *testing.T) {
	e := newFFEnv(t)
	iid, _ := e.start(e.user, url.Values{})
	if rec := e.form(e.user, "/forms/instances/"+iid+"/sign", url.Values{"key": {"unterschrift"}, "png": {ffPNG(t)}, "version": {"1"}}); rec.Code != http.StatusOK {
		t.Fatalf("Unterschrift (Version 1): %d", rec.Code)
	}
	// veraltete Seite: Version passt nicht
	if rec := e.form(e.user, "/forms/instances/"+iid+"/sign", url.Values{"key": {"unterschrift"}, "png": {ffPNG(t)}, "version": {"1"}}); rec.Code != http.StatusConflict {
		t.Errorf("Unterschrift mit veralteter Version: %d", rec.Code)
	}
	if n := e.id(`SELECT count(*)::text FROM form_signatures WHERE instance_id = $1::uuid`, iid); n != "1" {
		t.Fatalf("Unterschriften = %s", n)
	}
	// Antwort ändern: Unterschrift entfällt (Hinweis im Ergebnis)
	rec := e.auto(e.user, iid, "f_name=Neu&f_ok=Ja")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "signReset") {
		t.Errorf("Zwischenspeichern: %d %s", rec.Code, rec.Body.String())
	}
	if n := e.id(`SELECT count(*)::text FROM form_signatures WHERE instance_id = $1::uuid`, iid); n != "0" {
		t.Errorf("Unterschrift nach geänderter Antwort = %s", n)
	}
	if rec := e.signPNG(e.user, iid, ffPNG(t)); rec.Code != http.StatusOK {
		t.Fatalf("neu unterschreiben: %d", rec.Code)
	}
	// leeres Bild
	img := image.NewRGBA(image.Rect(0, 0, 200, 80))
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	if rec := e.signPNG(e.user, iid, "data:image/png;base64,"+base64.StdEncoding.EncodeToString(buf.Bytes())); rec.Code != http.StatusBadRequest {
		t.Errorf("leere Unterschrift: %d", rec.Code)
	}
	// dasselbe Bild an einer anderen Instanz
	iid2, _ := e.start(e.user, url.Values{})
	if rec := e.signPNG(e.user, iid2, ffPNG(t)); rec.Code != http.StatusBadRequest {
		t.Errorf("wiederverwendetes Bild: %d", rec.Code)
	}
}

// B7: Eingabefehler verhindern die Abgabe; der Entwurf bleibt.
func TestFormFillHardenSubmitWithProblems(t *testing.T) {
	e := newFFEnv(t)
	iid, _ := e.start(e.user, url.Values{})
	e.auto(e.user, iid, "f_name=A&f_ok=Ja")
	if rec := e.signPNG(e.user, iid, ffPNG(t)); rec.Code != http.StatusOK {
		t.Fatalf("Unterschrift: %d", rec.Code)
	}
	rec := e.saveMultipart(e.user, iid, map[string]string{"version": e.version(iid), "act": "submit", "f_name": "A", "f_ok": "Ja", "f_menge": "keine zahl"}, nil)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("Abgabe trotz Eingabefehler: %d %s", rec.Code, rec.Header().Get("Location"))
	}
	if st := e.id(`SELECT state FROM form_instances WHERE id = $1::uuid`, iid); st != "draft" {
		t.Errorf("Zustand = %s, erwartet draft", st)
	}
}

// B8: Zwischenspeichern liefert die in derselben Transaktion erzeugte Version und meldet Beanstandungen als solche.
func TestFormFillHardenAutosave(t *testing.T) {
	e := newFFEnv(t)
	iid, _ := e.start(e.user, url.Values{})
	rec := e.auto(e.user, iid, "f_name=A&f_ok=Ja")
	var out struct {
		OK      bool `json:"ok"`
		Version int  `json:"version"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || rec.Code != http.StatusOK || !out.OK || e.version(iid) != ffItoa(out.Version) {
		t.Fatalf("Auto: %d %s (DB-Version %s)", rec.Code, rec.Body.String(), e.version(iid))
	}
	rec = e.auto(e.user, iid, "f_name=A&f_menge=abc")
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "problems") {
		t.Errorf("Auto mit Eingabefehler: %d %s", rec.Code, rec.Body.String())
	}
	var o2 struct {
		Version int `json:"version"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &o2)
	if e.version(iid) != ffItoa(o2.Version) {
		t.Errorf("Version bei Beanstandung: %d, DB %s", o2.Version, e.version(iid))
	}
}

func ffItoa(n int) string { return jsonNum(n) }
func jsonNum(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

// B9: riesige oder beschädigte Fotos werden nicht gespeichert.
func TestFormFillHardenPhotos(t *testing.T) {
	e := newFFEnv(t)
	iid, _ := e.start(e.user, url.Values{})
	wide := image.NewGray(image.Rect(0, 0, 13000, 1))
	var buf bytes.Buffer
	_ = png.Encode(&buf, wide)
	jp := ffJPEG(t)
	files := []map[string][]byte{{"p_foto": buf.Bytes()}, {"p_foto": jp[:len(jp)/2]}}
	for i, f := range files {
		rec := e.saveMultipart(e.user, iid, map[string]string{"version": e.version(iid), "act": "save", "f_name": "A"}, f)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Errorf("unzulässiges Foto %d: HTTP %d, erwartet 422", i, rec.Code)
		}
	}
	if n := e.id(`SELECT count(*)::text FROM form_attachments WHERE instance_id = $1::uuid AND kind = 'photo'`, iid); n != "0" {
		t.Errorf("unzulässige Fotos gespeichert: %s", n)
	}
	// ein gutes Foto wird gespeichert
	if rec := e.saveMultipart(e.user, iid, map[string]string{"version": e.version(iid), "act": "save", "f_name": "A"}, map[string][]byte{"p_foto": jp}); rec.Code != http.StatusSeeOther {
		t.Fatalf("gutes Foto: %d", rec.Code)
	}
	if n := e.id(`SELECT count(*)::text FROM form_attachments WHERE instance_id = $1::uuid AND kind = 'photo'`, iid); n != "1" {
		t.Errorf("Fotos = %s", n)
	}
}

// Nachtrag der PDF-Kopie (Datenbank): von „leer“ aus genau einmal; ein normales Anlegen eines Entwurfs bleibt möglich.
func TestFormFillHardenNachtragAndInsert(t *testing.T) {
	e := newFFEnv(t)
	// A: abgegeben mit Kopie an der Anlage; B: abgegeben ohne Kopie (Recht am Bezug fehlt)
	a, _ := e.start(e.user, url.Values{"ref_asset": {e.asset}})
	e.auto(e.user, a, "f_name=A&f_ok=Ja")
	if rec := e.signPNG(e.user, a, ffPNG(t)); rec.Code != http.StatusOK {
		t.Fatalf("Unterschrift A: %d", rec.Code)
	}
	if rec := e.saveMultipart(e.user, a, map[string]string{"version": e.version(a), "act": "submit", "f_name": "A", "f_ok": "Ja"}, nil); rec.Code != http.StatusSeeOther {
		t.Fatalf("Abgabe A: %d", rec.Code)
	}
	attA := e.id(`SELECT COALESCE(pdf_attachment_id::text, '') FROM form_instances WHERE id = $1::uuid`, a)
	if attA == "" {
		t.Fatal("A ohne Kopie")
	}
	b, _ := e.start(e.user, url.Values{"ref_asset": {e.asset}})
	e.auto(e.user, b, "f_name=B&f_ok=Ja")
	if rec := e.signPNG(e.user, b, ffPNGAt(t, 50)); rec.Code != http.StatusOK {
		t.Fatalf("Unterschrift B: %d", rec.Code)
	}
	e.revoke(e.user, "infrastructure.view")
	e.grant(e.user, "infrastructure.view", "", false)
	e.warm()
	if rec := e.saveMultipart(e.user, b, map[string]string{"version": e.version(b), "act": "submit", "f_name": "B", "f_ok": "Ja"}, nil); rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "submittednocopy") {
		t.Fatalf("Abgabe B: %d %s", rec.Code, rec.Header().Get("Location"))
	}
	if x := e.id(`SELECT COALESCE(pdf_attachment_id::text, '') FROM form_instances WHERE id = $1::uuid`, b); x != "" {
		t.Fatalf("B hat schon eine Kopie: %s", x)
	}
	// Nachtrag: nur mit einer Kopie, die der Anwendungsweg in DERSELBEN Transaktion erzeugt (Herkunft), die zu dieser
	// Instanz und ihrem Bezug gehört und noch keinem Formular zugeordnet ist.
	mkAtt := func(refType, refID, mime, caption string, size int) string {
		return e.id(`INSERT INTO attachments (id, ref_type, ref_id, filename, filepath, mimetype, size_bytes, caption, created_by)
			VALUES (pdh_uuid_v7(), $1, $2::uuid, 'x.pdf', 'x/x.pdf', $3, $6, $5, $4::uuid) RETURNING id::text`, refType, refID, mime, e.user, caption, size)
	}
	var pdfHex string
	e.must(e.pool.QueryRow(e.ctx, `SELECT encode(pdf_data, 'hex') FROM form_instances WHERE id = $1::uuid`, b).Scan(&pdfHex))
	pdfB, _ := hex.DecodeString(pdfHex)

	docNo := e.id(`SELECT doc_number FROM documents WHERE id = $1::uuid`, e.docID)
	other := e.infra("FF-Fremd ", e.dept, "")
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM attachments WHERE ref_id = $1::uuid`, other)
	})
	for what, id := range map[string]string{
		"Kopie einer anderen Instanz (A)": attA,
		"Kopie an fremdem Bezug":          mkAtt("infrastructure", other, "application/pdf", "Ausgefülltes Formular X", 1),
		"falsche Art":                     mkAtt("storage", e.asset, "application/pdf", "Ausgefülltes Formular X", 1),
		"kein PDF":                        mkAtt("infrastructure", e.asset, "image/png", "Ausgefülltes Formular X", 1),
		"unverknüpfter fremder Anhang am gleichen Bezug":    mkAtt("infrastructure", e.asset, "application/pdf", "Ausgefülltes Formular X", 1),
		"gleiche Größe, andere Bezeichnung":                 mkAtt("infrastructure", e.asset, "application/pdf", "Sonstiges", len(pdfB)),
		"richtige Bezeichnung, andere Größe":                mkAtt("infrastructure", e.asset, "application/pdf", "Ausgefülltes Formular "+docNo, len(pdfB)+1),
		"Anhang ohne Formularherkunft (andere Bezeichnung)": mkAtt("infrastructure", e.asset, "application/pdf", "Sonstiges", 1),
	} {
		if _, err := e.pool.Exec(e.ctx, `UPDATE form_instances SET pdf_attachment_id = $2::uuid, version = version + 1 WHERE id = $1::uuid`, b, id); err == nil {
			t.Errorf("%s: wurde zugelassen", what)
		}
	}
	// die Kopie, die der Anwendungsweg selbst erzeugt: in einer Transaktion angelegt und eingetragen
	mkCopy := func(tx pgx.Tx, iid string) (attID, abs string) {
		fi, err := formInstLoad(e.ctx, tx, iid, false)
		e.must(err)
		attID, abs, _, err = e.h.formInstFile(e.ctx, tx, fi, pdfB, e.user, time.Now(), true)
		e.must(err)
		return attID, abs
	}
	setCopy := func(tx pgx.Tx, iid, att string) error {
		_, err := tx.Exec(e.ctx, `UPDATE form_instances SET pdf_attachment_id = $2::uuid, version = version + 1 WHERE id = $1::uuid`, iid, att)
		return err
	}
	tx1, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer tx1.Rollback(e.ctx)
	attB, abs1 := mkCopy(tx1, b)
	defer removeFileQuiet(abs1)
	// zweite Transaktion, gleichzeitig, für dieselbe Instanz: wartet auf die Zeilensperre und verliert danach
	tx2, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer tx2.Rollback(e.ctx)
	attB2, abs2 := mkCopy(tx2, b)
	defer removeFileQuiet(abs2)
	e.must(setCopy(tx1, b, attB))
	res2 := make(chan error, 1)
	go func() { res2 <- setCopy(tx2, b, attB2) }()
	select {
	case err := <-res2:
		t.Errorf("zweite Zuordnung wartete nicht auf die erste (%v)", err)
	case <-time.After(300 * time.Millisecond):
	}
	e.must(tx1.Commit(e.ctx))
	if err := <-res2; err == nil {
		t.Error("zweite gleichzeitige Zuordnung an dieselbe Instanz wurde zugelassen")
	}
	_ = tx2.Rollback(e.ctx)
	if x := e.id(`SELECT COALESCE(pdf_attachment_id::text, '') FROM form_instances WHERE id = $1::uuid`, b); x != attB {
		t.Errorf("Nachtrag nicht gespeichert: %s", x)
	}
	// dieselbe, nun fertige Kopie lässt sich keiner anderen Instanz zuordnen (A hat schon eine; neue dritte Instanz)
	c, _ := e.start(e.user, url.Values{})
	e.auto(e.user, c, "f_name=C&f_ok=Ja")
	if rec := e.signPNG(e.user, c, ffPNGAt(t, 60)); rec.Code != http.StatusOK {
		t.Fatalf("Unterschrift C: %d", rec.Code)
	}
	if rec := e.saveMultipart(e.user, c, map[string]string{"version": e.version(c), "act": "submit", "f_name": "C", "f_ok": "Ja"}, nil); rec.Code != http.StatusSeeOther {
		t.Fatalf("Abgabe C: %d", rec.Code)
	}
	if _, err := e.pool.Exec(e.ctx, `UPDATE form_instances SET pdf_attachment_id = $2::uuid WHERE id = $1::uuid`, c, attB); err == nil {
		t.Error("fertige Kopie von B wurde einer anderen Instanz zugeordnet")
	}
	// ... aber nicht ein zweites Mal, nicht auf leer und nicht der Inhalt
	for what, sql := range map[string]string{
		"zweiter Nachtrag":   `UPDATE form_instances SET pdf_attachment_id = gen_random_uuid() WHERE id = $1::uuid`,
		"Kopie entfernen":    `UPDATE form_instances SET pdf_attachment_id = NULL WHERE id = $1::uuid`,
		"Inhalt austauschen": `UPDATE form_instances SET pdf_data = '\x00'::bytea WHERE id = $1::uuid`,
	} {
		if _, err := e.pool.Exec(e.ctx, sql, b); err == nil {
			t.Errorf("%s: wurde zugelassen", what)
		}
	}
	// normales Anlegen eines Entwurfs ohne Angabe der Abgabespalten (nur die Pflichtspalten, Standardwerte der Tabelle)
	if _, err := e.pool.Exec(e.ctx, `INSERT INTO form_instances (document_id, revision, doc_fingerprint, definition, created_by)
		SELECT document_id, revision, doc_fingerprint, definition, created_by FROM form_instances WHERE id = $1::uuid`, a); err != nil {
		t.Errorf("Entwurf anlegen: %v", err)
	}
	e.exec(`DELETE FROM form_instances WHERE state = 'draft' AND created_by = $1::uuid`, e.user)
}

// Verwerfen eines Entwurfs mit Antwort, Foto und Unterschrift entfernt alles; dazu Storno einer abgegebenen Instanz.
func TestFormFillHardenDiscardAndVoid(t *testing.T) {
	e := newFFEnv(t)
	iid, _ := e.start(e.user, url.Values{})
	if rec := e.saveMultipart(e.user, iid, map[string]string{"version": e.version(iid), "act": "save", "f_name": "A", "f_ok": "Ja"}, map[string][]byte{"p_foto": ffJPEG(t)}); rec.Code != http.StatusSeeOther {
		t.Fatalf("Foto: %d", rec.Code)
	}
	if rec := e.signPNG(e.user, iid, ffPNG(t)); rec.Code != http.StatusOK {
		t.Fatalf("Unterschrift: %d", rec.Code)
	}
	for _, q := range []string{`form_answers`, `form_attachments`, `form_signatures`} {
		if n := e.id(`SELECT count(*)::text FROM `+q+` WHERE instance_id = $1::uuid`, iid); n == "0" {
			t.Fatalf("%s leer vor dem Verwerfen", q)
		}
	}
	if rec := e.form(e.user, "/forms/instances/"+iid+"/discard", url.Values{}); rec.Code != http.StatusSeeOther {
		t.Fatalf("Verwerfen: %d", rec.Code)
	}
	for _, q := range []string{`form_instances`, `form_answers`, `form_attachments`, `form_signatures`} {
		col := "instance_id"
		if q == "form_instances" {
			col = "id"
		}
		if n := e.id(`SELECT count(*)::text FROM `+q+` WHERE `+col+` = $1::uuid`, iid); n != "0" {
			t.Errorf("%s nach dem Verwerfen: %s", q, n)
		}
	}
	// zweites Verwerfen: gibt es nicht mehr
	if rec := e.form(e.user, "/forms/instances/"+iid+"/discard", url.Values{}); rec.Code != http.StatusNotFound {
		t.Errorf("zweites Verwerfen: %d", rec.Code)
	}
	// Storno einer abgegebenen Instanz
	s, _ := e.start(e.user, url.Values{})
	e.auto(e.user, s, "f_name=A&f_ok=Ja")
	if rec := e.signPNG(e.user, s, ffPNG(t)); rec.Code != http.StatusOK {
		t.Fatalf("Unterschrift: %d", rec.Code)
	}
	if rec := e.saveMultipart(e.user, s, map[string]string{"version": e.version(s), "act": "submit", "f_name": "A", "f_ok": "Ja"}, nil); rec.Code != http.StatusSeeOther {
		t.Fatalf("Abgabe: %d", rec.Code)
	}
	if rec := e.form(e.adm, "/forms/instances/"+s+"/void", url.Values{"reason": {"Irrtum"}}); rec.Code != http.StatusSeeOther {
		t.Fatalf("Storno: %d", rec.Code)
	}
	if st := e.id(`SELECT state FROM form_instances WHERE id = $1::uuid`, s); st != "void" {
		t.Errorf("Zustand nach Storno: %s", st)
	}
}

// Sperrreihenfolge: Anwendungswege sperren erst die Instanz, dann die Kindzeilen. Hält eine Transaktion die Instanz und
// ändert eine vorhandene Kindzeile, warten Speichern und Verwerfen und enden danach ohne Verklemmung und ohne 500.
func TestFormFillHardenLockOrder(t *testing.T) {
	e := newFFEnv(t)
	for _, op := range []string{"save", "discard"} {
		iid, _ := e.start(e.user, url.Values{})
		e.auto(e.user, iid, "f_name=A&f_ok=Ja") // vorhandene Kindzeile
		tx, err := e.pool.Begin(e.ctx)
		e.must(err)
		if _, err := tx.Exec(e.ctx, `SELECT 1 FROM form_instances WHERE id = $1::uuid FOR UPDATE`, iid); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(e.ctx, `UPDATE form_answers SET value = '"anders"'::jsonb WHERE instance_id = $1::uuid AND key = 'name'`, iid); err != nil {
			t.Fatal(err)
		}
		ver := e.version(iid)
		codes := make(chan int, 1)
		go func() {
			if op == "save" {
				rec := e.do(e.user, http.MethodPost, "/forms/instances/"+iid+"/save", strings.NewReader("version="+ver+"&f_name=B&f_ok=Ja"), "application/x-www-form-urlencoded", "X-PDH-Auto", "1")
				codes <- rec.Code
				return
			}
			codes <- e.form(e.user, "/forms/instances/"+iid+"/discard", url.Values{}).Code
		}()
		select {
		case c := <-codes:
			t.Errorf("%s wartete nicht auf die Sperre (HTTP %d)", op, c)
		case <-time.After(400 * time.Millisecond):
		}
		e.must(tx.Commit(e.ctx))
		select {
		case c := <-codes:
			want := http.StatusOK
			if op == "discard" {
				want = http.StatusSeeOther
			}
			if c != want {
				t.Errorf("%s nach der Sperre: HTTP %d, erwartet %d", op, c, want)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("%s blieb hängen (Verklemmung?)", op)
		}
	}
}

// B12: Die Abteilungssicht der Listen (SQL) meint dasselbe wie hasPermRec an der Instanz: Unterabteilung, Verbot,
// Instanz ohne Abteilung.
func TestFormFillHardenListSightMatchesPermRec(t *testing.T) {
	e := newFFEnv(t)
	sub := e.atEnv.dept("FF-A-sub")
	e.exec(`UPDATE departments SET parent_id = $2::uuid WHERE id = $1::uuid`, sub, e.dept)
	if _, code := e.start(e.user, url.Values{}); code != http.StatusSeeOther {
		t.Fatalf("Ausgangsentwurf: %d", code)
	}
	mk := func(dept string) string {
		return e.id(`INSERT INTO form_instances (document_id, revision, doc_fingerprint, definition, created_by, department_id)
			SELECT document_id, revision, doc_fingerprint, definition, created_by, NULLIF($1,'')::uuid FROM form_instances
			WHERE id = (SELECT id FROM form_instances WHERE created_by = $2::uuid LIMIT 1) RETURNING id::text`, dept, e.user)
	}
	insts := map[string]string{"A": mk(e.dept), "B": mk(e.deptB), "sub": mk(sub), "keine": mk("")}
	// ein Verbot an der Unterabteilung und ein Recht überall für eine zweite Person
	deny := e.atEnv.user("ffd", "viewer", false)
	e.grant(deny, "forms.view", sub, false) // Einzelverbot an der Unterabteilung (ein Eintrag je Recht und Person)
	subOnly := e.atEnv.user("ffs", "viewer", false)
	e.grant(subOnly, "forms.view", sub, true)
	every := e.atEnv.user("ffe", "viewer", false)
	e.grant(every, "forms.view", "", true)
	e.warm()
	for name, uid := range map[string]string{"nur A": e.user, "Verbot an sub": deny, "nur sub": subOnly, "überall": every, "nur B": e.outsider} {
		req := withUser(httptest.NewRequest(http.MethodGet, "/forms/instances", nil), &users.User{ID: uid, Role: users.Role("viewer")})
		viewable := e.h.formViewableDepts(req)
		for k, id := range insts {
			var inList bool
			e.must(e.pool.QueryRow(e.ctx, `SELECT COALESCE(department_id, '`+docNoDept+`'::uuid)::text = ANY($2::text[]) FROM form_instances WHERE id = $1::uuid`, id, viewable).Scan(&inList))
			if want := e.h.hasPermRec(req, permFormsView, formInstRef, id); inList != want {
				t.Errorf("%s / Instanz %s: Liste %v, hasPermRec %v", name, k, inList, want)
			}
		}
	}
	e.exec(`DELETE FROM form_instances WHERE id = ANY($1::uuid[])`, []string{insts["A"], insts["B"], insts["sub"], insts["keine"]})
}

// B4/B5/B6 (Datenbank): Auslöser der Migration 424.
func TestFormFillHardenTriggers(t *testing.T) {
	e := newFFEnv(t)
	a, _ := e.start(e.user, url.Values{})
	b, _ := e.start(e.user, url.Values{})
	expectErr := func(what, sql string, args ...any) {
		t.Helper()
		if _, err := e.pool.Exec(e.ctx, sql, args...); err == nil {
			t.Errorf("%s: wurde zugelassen", what)
		}
	}
	expectErr("INSERT direkt als abgegeben", `INSERT INTO form_instances (document_id, revision, doc_fingerprint, definition, state, created_by, answers_fp, submitted_at, submitted_by)
		SELECT document_id, revision, doc_fingerprint, definition, 'submitted', created_by, repeat('a',64), now(), created_by FROM form_instances WHERE id = $1::uuid`, a)
	// Kindzeile in eine andere Instanz verschieben
	e.exec(`INSERT INTO form_answers (instance_id, key, value) VALUES ($1::uuid, 'name', '"x"'::jsonb)`, a)
	expectErr("Antwort in andere Instanz verschieben", `UPDATE form_answers SET instance_id = $2::uuid WHERE instance_id = $1::uuid`, a, b)
	// Bindung im Entwurf
	expectErr("Bezug im Entwurf ändern", `UPDATE form_instances SET ref_label = 'x' WHERE id = $1::uuid`, a)
	// Unterschrift auf fremden oder falschen Anhang
	photo := e.id(`INSERT INTO form_attachments (instance_id, key, kind, filename, content_type, size_bytes, sha256, data) VALUES ($1::uuid, 'foto', 'photo', 'a.jpg', 'image/jpeg', 1, repeat('b',64), '\x00') RETURNING id::text`, a)
	expectErr("Unterschrift auf Foto", `INSERT INTO form_signatures (instance_id, key, signer_user_id, signer_name, image_sha256, attachment_id) VALUES ($1::uuid, 'foto', $2::uuid, 'x', repeat('b',64), $3::uuid)`, a, e.user, photo)
	expectErr("Unterschrift auf Anhang einer anderen Instanz", `INSERT INTO form_signatures (instance_id, key, signer_user_id, signer_name, image_sha256, attachment_id) VALUES ($1::uuid, 'foto', $2::uuid, 'x', repeat('b',64), $3::uuid)`, b, e.user, photo)

	// Abgabe mit falscher Prüfsumme: abgewiesen; mit richtiger: möglich
	submit := `UPDATE form_instances SET state='submitted', answers_fp=repeat('a',64), submitted_at=now(), submitted_by=created_by, submitted_name='x',
		pdf_data='\x255044462d'::bytea, pdf_sha256=$2 WHERE id=$1::uuid`
	expectErr("Abgabe mit falscher Prüfsumme", submit, a, strings.Repeat("c", 64))
	e.exec(`UPDATE form_instances SET state='submitted', answers_fp=repeat('a',64), submitted_at=now(), submitted_by=created_by, submitted_name='x',
		pdf_data='\x255044462d'::bytea, pdf_sha256=encode(sha256('\x255044462d'::bytea),'hex') WHERE id=$1::uuid`, a)
	expectErr("PDF-Inhalt nach Abgabe ändern", `UPDATE form_instances SET pdf_data = '\x00'::bytea WHERE id = $1::uuid`, a)
	expectErr("Prüfsumme nach Abgabe ändern", `UPDATE form_instances SET pdf_sha256 = repeat('d',64) WHERE id = $1::uuid`, a)
	expectErr("Name der Abgabe ändern", `UPDATE form_instances SET submitted_name = 'y' WHERE id = $1::uuid`, a)
	expectErr("Storno mit Änderung des Bezugs", `UPDATE form_instances SET state='void', void_reason='r', void_by=created_by, void_at=now(), ref_label='neu' WHERE id=$1::uuid`, a)
	e.exec(`UPDATE form_instances SET state='void', void_reason='r', void_by=created_by, void_name='n', void_at=now() WHERE id=$1::uuid`, a)

	// Serialisierung: eine ungeschlossene Abgabe hält die Elternzeile; eine Kindänderung wartet und scheitert danach
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer tx.Rollback(e.ctx)
	if _, err := tx.Exec(e.ctx, `SELECT 1 FROM form_instances WHERE id = $1::uuid FOR UPDATE`, b); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(e.ctx, `UPDATE form_instances SET state='submitted', answers_fp=repeat('a',64), submitted_at=now(), submitted_by=created_by, submitted_name='x',
		pdf_data='\x255044462d'::bytea, pdf_sha256=encode(sha256('\x255044462d'::bytea),'hex') WHERE id=$1::uuid`, b); err != nil {
		t.Fatal(err)
	}
	var done atomic.Bool
	errc := make(chan error, 1)
	go func() {
		_, err := e.pool.Exec(e.ctx, `INSERT INTO form_answers (instance_id, key, value) VALUES ($1::uuid, 'name', '"spaet"'::jsonb)`, b)
		done.Store(true)
		errc <- err
	}()
	time.Sleep(400 * time.Millisecond)
	if done.Load() {
		t.Error("Kindänderung wartete nicht auf die Abgabe")
	}
	e.must(tx.Commit(e.ctx))
	if err := <-errc; err == nil {
		t.Error("Kindänderung nach der Abgabe wurde zugelassen")
	}
}

// Unterschrift: Bezieht sich der Aufruf auf einen älteren Stand (Klick vor dem Speichern, Feld danach geändert), lehnt der
// Server ab; dasselbe Bild nehmen zwei Formulare auch gleichzeitig nicht an.
func TestFormFillHardenSignStaleAndRace(t *testing.T) {
	e := newFFEnv(t)
	iid, _ := e.start(e.user, url.Values{})
	e.auto(e.user, iid, "f_name=A&f_ok=Ja")
	clickVersion := e.version(iid)
	e.auto(e.user, iid, "f_name=Geaendert&f_ok=Ja") // Feld nach dem Klick geändert, Version steigt
	rec := e.form(e.user, "/forms/instances/"+iid+"/sign", url.Values{"key": {"unterschrift"}, "png": {ffPNG(t)}, "version": {clickVersion}})
	if rec.Code != http.StatusConflict {
		t.Errorf("Unterschrift mit Version vom Klick: HTTP %d, erwartet 409", rec.Code)
	}
	if n := e.id(`SELECT count(*)::text FROM form_signatures WHERE instance_id = $1::uuid`, iid); n != "0" {
		t.Errorf("Unterschrift trotz Ablehnung gespeichert: %s", n)
	}
	// gleichzeitig dasselbe Bild an zwei Formularen: genau eines gelingt
	a, _ := e.start(e.user, url.Values{})
	b, _ := e.start(e.user, url.Values{})
	img := ffPNGAt(t, 30)
	codes := make(chan int, 2)
	for _, id := range []string{a, b} {
		go func(id string) { codes <- e.signPNG(e.user, id, img).Code }(id)
	}
	c1, c2 := <-codes, <-codes
	if !(c1 == http.StatusOK && c2 == http.StatusBadRequest || c1 == http.StatusBadRequest && c2 == http.StatusOK) {
		t.Errorf("gleichzeitig dasselbe Bild: %d und %d, erwartet 200 und 400", c1, c2)
	}
}

// Fotos: Das Gesamtvolumen der aufbereiteten Bilder ist schon beim Sammeln begrenzt.
func TestFormFillHardenPhotoTotalCap(t *testing.T) {
	e := newFFEnv(t)
	iid, _ := e.start(e.user, url.Values{})
	old := formPhotoTotalCap
	formPhotoTotalCap = 10
	defer func() { formPhotoTotalCap = old }()
	rec := e.saveMultipart(e.user, iid, map[string]string{"version": e.version(iid), "act": "save", "f_name": "A"}, map[string][]byte{"p_foto": ffJPEG(t)})
	if rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("Foto über dem Gesamtvolumen: HTTP %d, erwartet 422", rec.Code)
	}
	if n := e.id(`SELECT count(*)::text FROM form_attachments WHERE instance_id = $1::uuid AND kind = 'photo'`, iid); n != "0" {
		t.Errorf("Foto trotz Grenze gespeichert: %s", n)
	}
}

// B1: Nach vollständigem Entzug von forms.view weisen alle Wege ab; mit einem Recht in anderer Abteilung bleiben eigene
// abgegebene Formulare sichtbar, Entwürfe nicht.
func TestFormFillHardenRevokedRoutes(t *testing.T) {
	e := newFFEnv(t)
	sub, _ := e.start(e.user, url.Values{})
	e.auto(e.user, sub, "f_name=A&f_ok=Ja")
	if rec := e.signPNG(e.user, sub, ffPNG(t)); rec.Code != http.StatusOK {
		t.Fatalf("Unterschrift: %d", rec.Code)
	}
	if rec := e.saveMultipart(e.user, sub, map[string]string{"version": e.version(sub), "act": "save", "f_name": "A", "f_ok": "Ja"}, map[string][]byte{"p_foto": ffJPEG(t)}); rec.Code != http.StatusSeeOther {
		t.Fatalf("Foto: %d", rec.Code)
	}
	e.auto(e.user, sub, "f_name=A&f_ok=Ja")
	if rec := e.signPNG(e.user, sub, ffPNGAt(t, 55)); rec.Code != http.StatusOK {
		t.Fatalf("Unterschrift nach Foto: %d", rec.Code)
	}
	if rec := e.saveMultipart(e.user, sub, map[string]string{"version": e.version(sub), "act": "submit", "f_name": "A", "f_ok": "Ja"}, nil); rec.Code != http.StatusSeeOther {
		t.Fatalf("Abgabe: %d", rec.Code)
	}
	drf, _ := e.start(e.user, url.Values{})
	att := e.id(`SELECT id::text FROM form_attachments WHERE instance_id = $1::uuid AND kind = 'photo' LIMIT 1`, sub)
	get := func(path string) *httptest.ResponseRecorder { return e.do(e.user, http.MethodGet, path, nil, "") }
	rendered := func(rec *httptest.ResponseRecorder) bool { // die Seite wurde bis zur (hier leeren) Vorlage gebracht
		// 500 gilt nur, wenn es die (hier leere) Seitenvorlage ist; jeder andere 500 ist ein Fehler
		if rec.Code == http.StatusInternalServerError && !strings.Contains(rec.Body.String(), "Parse:") {
			t.Errorf("HTTP 500 ohne Vorlagenfehler: %s", rec.Body.String())
		}
		return rec.Code != http.StatusForbidden && rec.Code != http.StatusNotFound
	}

	// 1. Recht in einer anderen Abteilung bleibt: eigene abgegebene sichtbar, Entwurf nicht
	e.revoke(e.user, "forms.view")
	e.grant(e.user, "forms.view", e.deptB, true)
	e.warm()
	if rec := get("/forms/instances/" + sub); !rendered(rec) {
		t.Errorf("eigenes abgegebenes Formular (Recht in anderer Abteilung): HTTP %d", rec.Code)
	}
	if rec := get("/forms/instances/" + sub + "/pdf"); rec.Code != http.StatusOK {
		t.Errorf("eigenes PDF: HTTP %d", rec.Code)
	}
	if rec := get("/forms/instances/" + sub + "/att/" + att); rec.Code != http.StatusOK {
		t.Errorf("eigenes Foto: HTTP %d", rec.Code)
	}
	if rec := get("/forms/instances/" + drf); rendered(rec) {
		t.Errorf("Entwurf ohne Ausfüllrecht an der Abteilung: HTTP %d", rec.Code)
	}

	// 2. Recht ganz entzogen: nichts mehr
	e.revoke(e.user, "forms.view")
	e.grant(e.user, "forms.view", "", false)
	e.warm()
	for _, p := range []string{"/forms/instances", "/forms/instances/" + sub, "/forms/instances/" + drf, "/forms/instances/" + sub + "/pdf", "/forms/instances/" + sub + "/att/" + att} {
		if rec := get(p); rendered(rec) {
			t.Errorf("%s nach vollständigem Entzug: HTTP %d", p, rec.Code)
		}
	}
}

// B12: Die Abteilungssicht der Liste greift vor dem Limit: auch mit mehr unsichtbaren neueren Treffern als dem Limit
// erscheint das Sichtbare.
func TestFormFillHardenListLimit(t *testing.T) {
	e := newFFEnv(t)
	vis, _ := e.start(e.user, url.Values{})
	e.exec(`UPDATE form_instances SET updated_at = now() - interval '2 days' WHERE id = $1::uuid`, vis)
	e.exec(`INSERT INTO form_instances (document_id, revision, doc_fingerprint, definition, created_by, department_id, updated_at)
		SELECT document_id, revision, doc_fingerprint, definition, created_by, $2::uuid, now() FROM form_instances, generate_series(1, $3::int)
		WHERE id = $1::uuid`, vis, e.deptB, formListLimit+5)
	req := withUser(httptest.NewRequest(http.MethodGet, "/forms/instances?v=mine", nil), &users.User{ID: e.user, Role: users.Role("viewer")})
	sql, args := e.h.formInstListQuery(req, "mine", "", "")
	rows, err := e.pool.Query(e.ctx, sql, args...)
	e.must(err)
	defer rows.Close()
	found, n := false, 0
	for rows.Next() {
		var id, a, b, c, d, f, g string
		var at time.Time
		var h string
		var app bool
		e.must(rows.Scan(&id, &a, &b, &c, &d, &f, &g, &at, &h, &app))
		n++
		found = found || id == vis
	}
	if !found || n != 1 {
		t.Errorf("Liste: %d Zeilen, eigener sichtbarer Entwurf gefunden: %v (erwartet 1 Zeile, gefunden)", n, found)
	}
}
