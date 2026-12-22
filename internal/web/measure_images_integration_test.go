//go:build integration

// Beschreibung/Info und Vergleichsbilder eines Messwerts an der Anlage (0.82.326).
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run MeasureInfoImages ./internal/web/
package web

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"pdh/internal/core/readings"
)

func (e *readEnv) multipartReq(path, uid string, fields map[string]string, files map[string][]byte) *http.Request {
	e.t.Helper()
	var b bytes.Buffer
	mw := multipart.NewWriter(&b)
	for k, v := range fields {
		e.must(mw.WriteField(k, v))
	}
	for name, data := range files {
		fw, err := mw.CreateFormFile("files", name)
		e.must(err)
		_, err = fw.Write(data)
		e.must(err)
	}
	e.must(mw.Close())
	r := e.req("POST", path, uid, nil)
	r.Body = httptest.NewRequest("POST", path, &b).Body
	r.Header.Set("Content-Type", mw.FormDataContentType())
	return r
}

func tinyPNG(t *testing.T) []byte {
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestMeasureInfoImages(t *testing.T) {
	e := newReadEnv(t)
	e.inRepoRoot()
	editor := e.person("mie", "infrastructure.view", "infrastructure.edit")
	viewer := e.person("miv", "infrastructure.view")
	nobody := e.person("min")
	base := "/infrastructure/" + e.asset + "/measures/" + e.press

	save := func(uid string, v url.Values) int {
		return e.serve("/infrastructure/{id}/measures/{field}", e.h.InfraMeasureSaveWeb, e.req("POST", base, uid, v)).Code
	}

	// Beschreibung: ohne Recht nichts, mit Recht gespeichert und gelesen
	info := "Druck am Manometer links ablesen.\nGrenzwert laut Datenblatt."
	if c := save(viewer, url.Values{"active": {"1"}, "description": {info}}); c != http.StatusForbidden {
		t.Fatalf("Beschreibung ohne Recht: %d", c)
	}
	if c := save(editor, url.Values{"active": {"1"}, "description": {"  " + info + "\r\n "}}); c != http.StatusOK {
		t.Fatalf("Beschreibung speichern: %d", c)
	}
	if got := e.cfg(e.press).Description; got != info {
		t.Errorf("Beschreibung %q, erwartet %q", got, info)
	}
	if c := e.serve("/infrastructure/{id}/measures/{field}", e.h.InfraMeasureSaveWeb, e.req("POST", base, editor,
		url.Values{"active": {"1"}, "description": {strings.Repeat("x", 2001)}})); !strings.Contains(c.Body.String(), "höchstens 2000") {
		t.Error("zu lange Beschreibung nicht abgewiesen")
	}
	if got := e.cfg(e.press).Description; got != info {
		t.Errorf("Beschreibung nach zu langer Eingabe geändert: %d Zeichen", len(got))
	}
	// Anlegen eines neuen Messwerts mit Beschreibung
	newW := e.serve("/infrastructure/{id}/measures-new", e.h.InfraMeasureNewWeb, e.req("POST", "/infrastructure/"+e.asset+"/measures-new", editor,
		url.Values{"name": {"Öltemperatur"}, "type": {"number"}, "unit": {"°C"}, "description": {"Am Tank messen"}}))
	if newW.Code != http.StatusOK {
		t.Fatalf("Anlegen: %d", newW.Code)
	}
	cs, err := readings.Configs(e.ctx, e.pool, e.asset, true)
	e.must(err)
	found := false
	for _, c := range cs {
		if c.Name == "Öltemperatur" {
			found = c.Description == "Am Tank messen"
		}
	}
	if !found {
		t.Error("Beschreibung beim Anlegen nicht gespeichert")
	}
	// Anzeige: Info für alle mit Sicht, Bearbeiten-Elemente nur mit Recht
	page := func(uid string) string {
		w := e.serve("/infrastructure/{id}/readings", e.h.InfraReadingsWeb, e.req("GET", "/infrastructure/"+e.asset+"/readings", uid, nil))
		if w.Code != http.StatusOK {
			t.Fatalf("Reiter: %d", w.Code)
		}
		return w.Body.String()
	}
	if p := page(viewer); !strings.Contains(p, "Druck am Manometer links ablesen.") || strings.Contains(p, "/images") {
		t.Errorf("Sicht: Info fehlt oder Bild-Formular ohne Recht sichtbar")
	}
	if p := page(editor); !strings.Contains(p, base+"/images") {
		t.Error("Bearbeiter sieht kein Bild-Formular")
	}

	// Bilder hochladen
	imgPath := base + "/images"
	up := func(uid string, files map[string][]byte, caption string) *httptest.ResponseRecorder {
		return e.serve("/infrastructure/{id}/measures/{field}/images", e.h.InfraMeasureImageUploadWeb,
			e.multipartReq(imgPath, uid, map[string]string{"caption": caption}, files))
	}
	png1 := tinyPNG(t)
	if c := up(viewer, map[string][]byte{"soll.png": png1}, "").Code; c != http.StatusForbidden {
		t.Fatalf("Hochladen ohne Recht: %d", c)
	}
	if w := up(editor, map[string][]byte{"dokument.pdf": []byte("%PDF-1.4")}, ""); !strings.Contains(w.Body.String(), "nur Bilder") {
		t.Error("PDF als Vergleichsbild nicht abgewiesen")
	}
	if n := e.count(`SELECT count(*) FROM attachments WHERE ref_type = 'infra_measure'`); n != 0 {
		t.Fatalf("nach Fehlversuchen %d Bilder", n)
	}
	if c := up(editor, map[string][]byte{"soll.png": png1}, "Sollzustand").Code; c != http.StatusOK {
		t.Fatalf("Hochladen: %d", c)
	}
	var mid, aid, fp, caption string
	e.must(e.pool.QueryRow(e.ctx, `SELECT m.id::text, a.id::text, a.filepath, COALESCE(a.caption,'') FROM attachments a JOIN infra_measures m ON m.id = a.ref_id
		WHERE a.ref_type = 'infra_measure' AND m.infrastructure_id = $1::uuid AND m.field_id = $2::uuid`, e.asset, e.press).Scan(&mid, &aid, &fp, &caption))
	t.Cleanup(func() {
		_ = os.RemoveAll(filepath.Join("uploads", "infra_measure", mid))
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM attachments WHERE ref_type = 'infra_measure' AND ref_id = $1::uuid`, mid)
	})
	if caption != "Sollzustand" || !strings.HasPrefix(filepath.ToSlash(fp), "infra_measure/"+mid+"/") {
		t.Errorf("Bild: Pfad %q, Unterschrift %q", fp, caption)
	}
	if _, err := os.Stat(filepath.Join("uploads", fp)); err != nil {
		t.Errorf("Datei fehlt: %v", err)
	}
	if p := page(viewer); !strings.Contains(p, "/uploads/"+filepath.ToSlash(fp)) || !strings.Contains(p, "Sollzustand") {
		t.Error("Karte zeigt das Bild nicht")
	}

	// Sicht unter /uploads: wer die Messwerte sehen darf, sonst niemand
	vis := func(uid string) bool {
		ok, gone, err := e.h.AttachmentRefVisible(e.req("GET", "/uploads/"+fp, uid, nil), refInfraMeasure, mid, "", fp)
		e.must(err)
		return ok && !gone
	}
	if !vis(viewer) || !vis(editor) || vis(nobody) {
		t.Errorf("Sicht: viewer %v editor %v nobody %v", vis(viewer), vis(editor), vis(nobody))
	}
	// die allgemeine Anhang-Schnittstelle kennt die Art nicht
	if code, _ := e.h.apiAttachmentList(httptest.NewRequest("GET", "/", nil), refInfraMeasure, mid); code != http.StatusNotFound {
		t.Errorf("API-Liste: %d, erwartet 404", code)
	}

	// Unterschrift ändern und Bild entfernen: nur mit Recht, nur im eigenen Messwert
	capPath := imgPath + "/" + aid
	capture := func(uid, text string) int {
		return e.serve("/infrastructure/{id}/measures/{field}/images/{aid}", e.h.InfraMeasureImageCaptionWeb, e.req("POST", capPath, uid, url.Values{"caption": {text}})).Code
	}
	del := func(uid, field string) int {
		p := "/infrastructure/" + e.asset + "/measures/" + field + "/images/" + aid + "/delete"
		return e.serve("/infrastructure/{id}/measures/{field}/images/{aid}/delete", e.h.InfraMeasureImageDeleteWeb, e.req("POST", p, uid, nil)).Code
	}
	if capture(viewer, "x") != http.StatusForbidden || capture(editor, "Zeiger bei 4 bar") != http.StatusOK {
		t.Error("Unterschrift: Rechte")
	}
	if e.count(`SELECT count(*) FROM attachments WHERE id = $1::uuid AND caption = 'Zeiger bei 4 bar'`, aid) != 1 {
		t.Error("Unterschrift nicht geändert")
	}
	if del(viewer, e.press) != http.StatusForbidden {
		t.Error("Entfernen ohne Recht")
	}
	if del(editor, e.hours) != http.StatusNotFound { // Bild gehört zu einem anderen Messwert
		t.Error("Entfernen über fremden Messwert")
	}
	if del(editor, e.press) != http.StatusOK {
		t.Fatal("Entfernen mit Recht")
	}
	if e.count(`SELECT count(*) FROM attachments WHERE id = $1::uuid`, aid) != 0 {
		t.Error("Zeile noch da")
	}
	if _, err := os.Stat(filepath.Join("uploads", fp)); !os.IsNotExist(err) {
		t.Errorf("Datei noch da: %v", err)
	}
}
