//go:build integration

// Messwerte aus Datei (0.82.219): Zuordnung der Anlage, Vorschau, Übernehmen mit den Regeln der
// Handeingabe, Doppelte, Rechte je Zeile und Grenzen.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run ReadingFile ./internal/web/
package web

import (
	"bytes"
	"context"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"pdh/pkg/middleware"
	"pdh/internal/core/users"
)

func (e *readEnv) multi(path, uid string, fields map[string]string, content string) *http.Request {
	var b bytes.Buffer
	mw := multipart.NewWriter(&b)
	for k, v := range fields {
		_ = mw.WriteField(k, v)
	}
	fw, _ := mw.CreateFormFile("file", "werte.csv")
	_, _ = fw.Write([]byte(content))
	_ = mw.Close()
	r := httptest.NewRequest("POST", path, &b)
	r.Header.Set("Content-Type", mw.FormDataContentType())
	ctx := context.WithValue(r.Context(), "user", &users.User{ID: uid, Role: users.Role(e.role)})
	return r.WithContext(context.WithValue(ctx, middleware.UserIDKey, uid))
}

var reTableID = regexp.MustCompile(`name="table_id" value="([0-9a-f]+)"`)
var reHash = regexp.MustCompile(`name="hash" value="([0-9a-f]+)"`)

// filePreview lädt die Datei hoch und liefert den Seitentext samt Kennung und Prüfsumme.
func (e *readEnv) filePreview(uid, infra, csv string) (code int, body, tableID, hash string) {
	e.t.Helper()
	f := map[string]string{}
	if infra != "" {
		f["infra"] = infra
	}
	w := e.serve("/readings/import/preview", e.h.ReadingsFilePreviewWeb, e.multi("/readings/import/preview", uid, f, csv))
	body = w.Body.String()
	if m := reTableID.FindStringSubmatch(body); m != nil {
		tableID = m[1]
	}
	if m := reHash.FindStringSubmatch(body); m != nil {
		hash = m[1]
	}
	return w.Code, body, tableID, hash
}

func (e *readEnv) fileApply(uid, infra, tableID, hash string) (int, string) {
	e.t.Helper()
	v := url.Values{"table_id": {tableID}, "hash": {hash}}
	if infra != "" {
		v.Set("infra", infra)
	}
	w := e.serve("/readings/import/apply", e.h.ReadingsFileApplyWeb, e.req("POST", "/readings/import/apply", uid, v))
	return w.Code, w.Body.String()
}

func (e *readEnv) readingCount(infra, field string) int {
	return e.count(`SELECT COUNT(*) FROM asset_readings WHERE infrastructure_id = $1::uuid AND field_id = $2::uuid AND voided_at IS NULL`, infra, field)
}

func rfDay(n int) string { return time.Now().AddDate(0, 0, n).Format("02.01.2006") + " 08:00" }

func TestReadingFileNewDuplicateAndErrors(t *testing.T) {
	e := newReadEnv(t)
	e.inRepoRoot()
	name := "Presse " + e.sfx
	// zweite Anlage mit gleicher Seriennummer wie die erste (mehrdeutig), dritte in fremder Abteilung
	e.exec(`UPDATE infrastructure SET serial_no = $2 WHERE id = $1::uuid`, e.asset, "SN-"+e.sfx)
	twin := e.infra("Zwilling ", e.dA, "")
	e.exec(`UPDATE infrastructure SET serial_no = $2 WHERE id = $1::uuid`, twin, "SN-"+e.sfx)
	foreign := e.infra("Fremd ", e.dB, "")
	e.exec(`INSERT INTO record_field_sets (module, record_id, field_set_id) VALUES ('infrastructure', $1::uuid, $2::uuid)`, foreign, e.set)
	writer := e.person("rfw", "infrastructure.view@"+e.dA, "infrastructure.readings@"+e.dA)
	e.must(e.write(e.press, "4", time.Now().AddDate(0, 0, -3))) // gibt es schon

	csv := strings.Join([]string{
		"Anlage;Messgröße;Datum/Zeit;Wert;Vermerk",
		name + ";druck;" + rfDay(-3) + ";4;gleicher Wert",     // schon vorhanden? (08:00 ≠ jetzt-Zeit) -> neu
		name + ";Druck;" + rfDay(-2) + ";4,5;Probe",             // neu
		name + ";Druck;" + rfDay(-2) + ";4,5;Probe doppelt",     // doppelt in der Datei
		name + ";Druck;" + rfDay(-1) + ";abc;",                  // keine Zahl
		name + ";Temperatur;" + rfDay(-1) + ";3;",               // unbekannte Messgröße
		"SN-" + e.sfx + ";Druck;" + rfDay(-1) + ";3;",           // mehrdeutig
		name + ";Druck;" + time.Now().AddDate(0, 0, 3).Format("02.01.2006") + " 08:00;3;", // Zukunft
		name + ";Druck;gestern;3;",                            // kein Datum
		"Fremd " + e.sfx + ";Druck;" + rfDay(-1) + ";3;",        // fremde Abteilung: nicht sichtbar
		"Gibtsnicht;Druck;" + rfDay(-1) + ";3;",                 // unbekannt
		name + ";Druck;" + rfDay(-1) + ";2,5;",                  // neu, innerhalb der Grenzen (2..6)
		"",
	}, "\n")
	code, body, id, hash := e.filePreview(writer, "", csv)
	if code != 200 || id == "" || hash == "" {
		t.Fatalf("Vorschau: %d id=%q %s", code, id, body)
	}
	for _, want := range []string{"3 neu", "1 schon vorhanden", "7 fehlerhaft"} {
		if !strings.Contains(body, want) {
			// Vorschau zählt: neu = Zeile 1, 2, 11 = 3; doppelt in Datei = 1; fehlerhaft = 7
			t.Errorf("Vorschau ohne %q", want)
		}
	}
	for _, want := range []string{"ist nicht eindeutig", "keine Zahl", "gibt es an dieser Anlage nicht", "in der Zukunft", "kein Datum", "Gibtsnicht"} {
		if !strings.Contains(body, want) {
			t.Errorf("Vorschau ohne Grund %q", want)
		}
	}
	if strings.Contains(body, "Keine Berechtigung, an dieser Anlage") {
		t.Error("fremde Anlage verrät sich")
	}
	if n := e.readingCount(e.asset, e.press); n != 1 {
		t.Fatalf("Vorschau hat geschrieben: %d", n)
	}
	// falsche Prüfsumme wird abgelehnt, die Tabelle bleibt
	if _, b := e.fileApply(writer, "", id, strings.Repeat("0", 64)); !strings.Contains(b, "stimmt nicht mit der Vorschau") {
		t.Errorf("Prüfsumme: %s", b)
	}
	code, body = e.fileApply(writer, "", id, hash)
	if code != 200 || !strings.Contains(body, "3 Werte übernommen") {
		t.Fatalf("Übernehmen: %d %s", code, body)
	}
	if n := e.readingCount(e.asset, e.press); n != 4 {
		t.Errorf("gespeichert: %d (erwartet 1 + 3)", n)
	}
	var src string
	e.must(e.pool.QueryRow(e.ctx, `SELECT source FROM asset_readings WHERE infrastructure_id = $1::uuid AND note = 'Probe'`, e.asset).Scan(&src))
	if src != "import" {
		t.Errorf("Herkunft %q", src)
	}
	if n := e.readingCount(foreign, e.press); n != 0 {
		t.Errorf("fremde Anlage beschrieben: %d", n)
	}
	// zweites Übernehmen mit derselben Kennung: schon übernommen
	if _, b := e.fileApply(writer, "", id, hash); !strings.Contains(b, "schon übernommen") {
		t.Errorf("zweites Übernehmen: %s", b)
	}
	// dieselbe Datei noch einmal hochladen: alles vorhanden
	_, body, id2, hash2 := e.filePreview(writer, "", csv)
	if !strings.Contains(body, "0 neu") || !strings.Contains(body, "4 schon vorhanden") {
		t.Errorf("zweite Vorschau: %s", body)
	}
	if _, b := e.fileApply(writer, "", id2, hash2); !strings.Contains(b, "0 Werte übernommen") {
		t.Errorf("zweite Übernahme: %s", b)
	}
	if n := e.readingCount(e.asset, e.press); n != 4 {
		t.Errorf("doppelt geschrieben: %d", n)
	}
}

func TestReadingFileCounterRules(t *testing.T) {
	e := newReadEnv(t)
	e.inRepoRoot()
	name := "Presse " + e.sfx
	e.must(e.write(e.hours, "1350", time.Now().AddDate(0, 0, -1))) // später erfasster Stand
	who := e.person("rfc", "infrastructure.view", "infrastructure.readings")
	// Zeilen in „falscher“ Reihenfolge: die ältesten werden zuerst geschrieben
	csv := strings.Join([]string{
		"Anlage;Messgröße;Datum/Zeit;Wert;Vermerk",
		name + ";Betriebsstunden;" + rfDay(-8) + ";1100;",
		name + ";Betriebsstunden;" + rfDay(-10) + ";1000;",
		name + ";Betriebsstunden;" + rfDay(-6) + ";900;kleiner",
		name + ";Betriebsstunden;" + rfDay(-5) + ";1200;",
		name + ";Betriebsstunden;" + rfDay(-4) + ";99999;Anstieg",
		name + ";Betriebsstunden;" + rfDay(-3) + ";1300;",
		name + ";Betriebsstunden;" + rfDay(-2) + ";1400;größer als später erfasster Stand",
	}, "\n")
	code, _, id, hash := e.filePreview(who, "", csv)
	if code != 200 || id == "" {
		t.Fatalf("Vorschau: %d", code)
	}
	code, body := e.fileApply(who, "", id, hash)
	if code != 200 {
		t.Fatalf("Übernehmen: %d %s", code, body)
	}
	if !strings.Contains(body, "4 Werte übernommen") || !strings.Contains(body, "3 fehlerhaft") {
		t.Errorf("Ergebnis: %s", body)
	}
	for _, want := range []string{"kleiner als der letzte Stand", "Anstieg", "größer als ein später erfasster Stand", "Fehlerliste als CSV"} {
		if !strings.Contains(body, want) {
			t.Errorf("Ergebnis ohne %q", want)
		}
	}
	if n := e.readingCount(e.asset, e.hours); n != 5 { // 1350 + 1000 + 1100 + 1200 + 1300
		t.Errorf("Zähler gespeichert: %d", n)
	}
	// Fehlerliste herunterladen
	m := regexp.MustCompile(`/readings/import/errors\?id=([0-9a-f]+)`).FindStringSubmatch(body)
	if m == nil {
		t.Fatal("kein Link zur Fehlerliste")
	}
	w := e.serve("/readings/import/errors", e.h.ReadingsFileErrors, e.req("GET", "/readings/import/errors?id="+m[1], who, nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Grund") || !strings.Contains(w.Body.String(), "kleiner") {
		t.Errorf("Fehlerliste: %d %s", w.Code, w.Body.String())
	}
	other := e.person("rfo", "infrastructure.view", "infrastructure.readings")
	w = e.serve("/readings/import/errors", e.h.ReadingsFileErrors, e.req("GET", "/readings/import/errors?id="+m[1], other, nil))
	if w.Code != http.StatusNotFound {
		t.Errorf("fremde Fehlerliste: %d", w.Code)
	}
}

func TestReadingFileRightsAndScope(t *testing.T) {
	e := newReadEnv(t)
	e.inRepoRoot()
	child := e.infra("Kind ", e.dA, e.asset)
	e.exec(`INSERT INTO record_field_sets (module, record_id, field_set_id) VALUES ('infrastructure', $1::uuid, $2::uuid)`, child, e.set)
	sibling := e.infra("Nachbar ", e.dA, "")
	e.exec(`INSERT INTO record_field_sets (module, record_id, field_set_id) VALUES ('infrastructure', $1::uuid, $2::uuid)`, sibling, e.set)
	viewer := e.person("rfv", "infrastructure.view@"+e.dA)
	foreign := e.person("rff", "infrastructure.view@"+e.dB, "infrastructure.readings@"+e.dB)
	writer := e.person("rfw2", "infrastructure.view@"+e.dA, "infrastructure.readings@"+e.dA)
	for _, uid := range []string{viewer, foreign} {
		w := e.serve("/readings/import", e.h.ReadingsFilePage, e.req("GET", "/readings/import?infra="+e.asset, uid, nil))
		if w.Code != http.StatusForbidden {
			t.Errorf("Seite ohne Recht: %d", w.Code)
		}
		if code, _, _, _ := e.filePreview(uid, e.asset, "Anlage;Messgröße;Datum/Zeit;Wert\n;Druck;"+rfDay(-1)+";4"); code != http.StatusForbidden {
			t.Errorf("Vorschau ohne Recht: %d", code)
		}
	}
	if w := e.serve("/readings/import", e.h.ReadingsFilePage, e.req("GET", "/readings/import", viewer, nil)); w.Code != http.StatusForbidden {
		t.Errorf("Sammelseite ohne Recht: %d", w.Code)
	}
	if w := e.serve("/readings/import", e.h.ReadingsFilePage, e.req("GET", "/readings/import?infra=nicht-gueltig", writer, nil)); w.Code != http.StatusForbidden {
		t.Errorf("ungültige Kennung: %d", w.Code)
	}
	w := e.serve("/readings/import", e.h.ReadingsFilePage, e.req("GET", "/readings/import?infra="+e.asset, writer, nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Vorlage laden") {
		t.Fatalf("Seite: %d", w.Code)
	}
	w = e.serve("/readings/import/template", e.h.ReadingsFileTemplate, e.req("GET", "/readings/import/template?infra="+e.asset, writer, nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Anlage;Messgröße;Datum/Zeit;Wert;Vermerk") || !strings.Contains(w.Body.String(), "Presse "+e.sfx) {
		t.Errorf("Vorlage: %d %s", w.Code, w.Body.String())
	}
	// An der Anlage: leere Anlagenspalte = diese Anlage, Unteranlage über den Pfad, Nachbar nicht
	csv := strings.Join([]string{
		"Anlage;Messgröße;Datum/Zeit;Wert;Vermerk",
		";Druck;" + rfDay(-2) + ";4;",
		"Presse " + e.sfx + " › Kind " + e.sfx + ";Druck;" + rfDay(-2) + ";3;",
		"Nachbar " + e.sfx + ";Druck;" + rfDay(-2) + ";3;",
	}, "\n")
	_, body, id, hash := e.filePreview(writer, e.asset, csv)
	if !strings.Contains(body, "2 neu") || !strings.Contains(body, "1 fehlerhaft") {
		t.Fatalf("Vorschau: %s", body)
	}
	if _, b := e.fileApply(writer, e.asset, id, hash); !strings.Contains(b, "2 Werte übernommen") {
		t.Errorf("Übernehmen: %s", b)
	}
	if e.readingCount(e.asset, e.press) != 1 || e.readingCount(child, e.press) != 1 || e.readingCount(sibling, e.press) != 0 {
		t.Error("Werte an falschen Anlagen")
	}
	// Eine Tabelle gehört der Person: eine andere nimmt sie nicht
	_, _, id3, hash3 := e.filePreview(writer, e.asset, csv)
	other := e.person("rfx", "infrastructure.view@"+e.dA, "infrastructure.readings@"+e.dA)
	if _, b := e.fileApply(other, e.asset, id3, hash3); !strings.Contains(b, "nicht mehr da") {
		t.Errorf("fremde Kennung: %s", b)
	}
}

func TestReadingFileRowLimit(t *testing.T) {
	e := newReadEnv(t)
	e.inRepoRoot()
	writer := e.person("rfl", "infrastructure.view@"+e.dA, "infrastructure.readings@"+e.dA)
	name := "Presse " + e.sfx
	build := func(n int) string {
		var b strings.Builder
		b.WriteString("Anlage;Messgröße;Datum/Zeit;Wert;Vermerk\n")
		for i := 0; i < n; i++ {
			fmt.Fprintf(&b, "%s;Druck;%s;%d;\n", name, time.Now().Add(-time.Duration(i+1)*time.Hour).Format("02.01.2006 15:04"), 3+i%2)
		}
		return b.String()
	}
	if code, body, _, _ := e.filePreview(writer, "", build(5001)); code != 200 || !strings.Contains(body, "Mehr als 5000 Zeilen") {
		t.Errorf("5001 Zeilen: %d", code)
	}
	code, body, id, _ := e.filePreview(writer, "", build(5000))
	if code != 200 || id == "" || !strings.Contains(body, "5000 Zeilen gelesen") {
		t.Fatalf("5000 Zeilen: %d %.200s", code, body)
	}
}
