//go:build integration

// Stücklisten-Import (0.82.317): Vorschau speichert nichts, Übernehmen hängt an (nie ersetzen) oder legt neu an, Fehlerzeilen
// werden übersprungen, Positionslimit, Rechte je Abteilung, Teilesuche mit Sichtprüfung, Eintrag im Verlauf.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run PartBomImport ./internal/web/
package web

import (
	"bytes"
	"context"
	"html"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

// importPost: multipart-Anfrage der Vorschau (Datei + Felder).
func (e *gaugeEnv) importPost(uid, filename, content string, fields url.Values) *http.Request {
	e.t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for k, vs := range fields {
		for _, v := range vs {
			e.must(mw.WriteField(k, v))
		}
	}
	fw, err := mw.CreateFormFile("file", filename)
	e.must(err)
	_, err = io.WriteString(fw, content)
	e.must(err)
	e.must(mw.Close())
	r := e.req("POST", "/inventory/boms/import", uid, nil)
	r.Body = io.NopCloser(&buf)
	r.ContentLength = int64(buf.Len())
	r.Header.Set("Content-Type", mw.FormDataContentType())
	return r
}

var importRowsRe = regexp.MustCompile(`name="rows" value="([^"]*)"`)

func importRowsOf(t *testing.T, body string) string {
	t.Helper()
	m := importRowsRe.FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("Vorschau ohne Zeilenfeld: %.300s", body)
	}
	return html.UnescapeString(m[1])
}

func TestPartBomImport(t *testing.T) {
	e := newBomEnv(t)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM record_history WHERE ref_type = 'part_bom' AND ref_id::text IN (SELECT id::text FROM part_boms WHERE name LIKE '%' || $1)`, e.sfx)
	})
	bomA := e.bom("Import A ", e.dA)
	bomB := e.bom("Import B ", e.dB)
	e.exec(`INSERT INTO part_bom_items (bom_id, pos, free_number, free_name, qty, unit) VALUES ($1::uuid, 1, 'ALT-1', 'Altbestand', 7, 'Stk')`, bomA)
	visID, visNum := e.bomPart("IV")
	hidID, hidNum := e.bomPart("IH")
	e.exec(`UPDATE spare_parts SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, hidID, e.infra("IMP-B", e.dB, "")) // Abteilung des Teils = B, nur B sieht es
	editA := e.person("ime", "inventory.view@"+e.dA, "inventory.bom@"+e.dA)
	viewA := e.person("imv", "inventory.view@"+e.dA)
	e.inRepoRoot()

	csv := "Nummer;Bezeichnung;Menge;Einheit;Bemerkung\r\n" +
		strings.ToLower(visNum) + ";;2,5;;Sichtbar\r\n" +
		hidNum + ";Verdecktes Teil;1;Satz;\r\n" +
		"NEU-" + e.sfx + ";Neues Teil;3;Stk;\r\n" +
		"FEHL-1;Ohne Menge;;;\r\n" +
		"FEHL-2;;2;;\r\n"
	items := func(bom string) int {
		return e.count(`SELECT count(*) FROM part_bom_items WHERE bom_id = $1::uuid`, bom)
	}
	preview := func(uid string, f url.Values) *http.Response {
		return e.serve("/inventory/boms/import", e.h.PartBomImportWeb, e.importPost(uid, "liste.csv", csv, f)).Result()
	}
	apply := func(uid string, f url.Values) *http.Response {
		return e.serve("/inventory/boms/import/apply", e.h.PartBomImportApplyWeb, e.req("POST", "/inventory/boms/import/apply", uid, f)).Result()
	}

	// ── Rechte: ohne inventory.bom und in fremder Abteilung abgelehnt ──
	if res := preview(viewA, url.Values{"bom": {bomA}}); res.StatusCode != 403 {
		t.Errorf("Vorschau ohne inventory.bom: %d", res.StatusCode)
	}
	if res := preview(editA, url.Values{"bom": {bomB}}); res.StatusCode != 403 {
		t.Errorf("Vorschau an fremder Stückliste: %d", res.StatusCode)
	}
	if res := apply(viewA, url.Values{"bom": {bomA}, "rows": {`[{"l":2,"n":"X","b":"Y","m":"1"}]`}}); res.StatusCode != 403 {
		t.Errorf("Übernehmen ohne inventory.bom: %d", res.StatusCode)
	}
	if res := apply(editA, url.Values{"bom": {bomB}, "rows": {`[{"l":2,"n":"X","b":"Y","m":"1"}]`}}); res.StatusCode != 403 {
		t.Errorf("Übernehmen an fremder Stückliste: %d", res.StatusCode)
	}
	if n := items(bomB); n != 0 {
		t.Errorf("fremde Stückliste angefasst: %d Positionen", n)
	}

	// ── Vorschau: speichert nichts, ordnet ein ──
	res := e.serve("/inventory/boms/import", e.h.PartBomImportWeb, e.importPost(editA, "liste.csv", csv, url.Values{"bom": {bomA}}))
	if res.Code != http.StatusOK {
		t.Fatalf("Vorschau: %d %.300s", res.Code, res.Body.String())
	}
	body := res.Body.String()
	for _, want := range []string{"data-bom-import-preview", "Teil gefunden", "Fehler: Menge fehlt", "Fehler: Bezeichnung fehlt", "Übernehmen (3 Positionen)", "Verdecktes Teil"} {
		if !strings.Contains(body, want) {
			t.Errorf("Vorschau ohne %q", want)
		}
	}
	if n := items(bomA); n != 1 {
		t.Fatalf("Vorschau hat gespeichert: %d Positionen", n)
	}
	rows := importRowsOf(t, body)
	if strings.Contains(rows, "FEHL-") {
		t.Errorf("Fehlerzeilen im Übernahmefeld: %s", rows)
	}

	// ── Übernehmen in bestehende Stückliste: anhängen, nie ersetzen ──
	r := apply(editA, url.Values{"bom": {bomA}, "rows": {rows}, "file": {"liste.csv"}})
	if loc := r.Header.Get("Location"); r.StatusCode != 303 || !strings.Contains(loc, "ok=imported") || !strings.Contains(loc, "imp=3") || !strings.Contains(loc, "frei=2") {
		t.Fatalf("Übernehmen: %d %s", r.StatusCode, r.Header.Get("Location"))
	}
	if n := items(bomA); n != 4 {
		t.Fatalf("nach Übernehmen %d Positionen, erwartet 4", n)
	}
	var first string
	e.must(e.pool.QueryRow(e.ctx, `SELECT free_name FROM part_bom_items WHERE bom_id = $1::uuid ORDER BY pos LIMIT 1`, bomA).Scan(&first))
	if first != "Altbestand" {
		t.Errorf("bestehende Position verdrängt: %q", first)
	}
	var pid, unit string
	var qty float64
	e.must(e.pool.QueryRow(e.ctx, `SELECT COALESCE(part_id::text,''), unit, qty::float8 FROM part_bom_items WHERE bom_id = $1::uuid AND part_id = $2::uuid`, bomA, visID).Scan(&pid, &unit, &qty))
	if pid != visID || unit != "Stk" || qty != 2.5 {
		t.Errorf("sichtbares Teil: %s %s %v", pid, unit, qty)
	}
	// nicht sichtbares Teil wird Freitext (kein part_id), Nummer und Name bleiben aus der Datei
	var hp, hn, hname string
	e.must(e.pool.QueryRow(e.ctx, `SELECT COALESCE(part_id::text,''), free_number, free_name FROM part_bom_items WHERE bom_id = $1::uuid AND free_number = $2`, bomA, hidNum).Scan(&hp, &hn, &hname))
	if hp != "" || hname != "Verdecktes Teil" {
		t.Errorf("nicht sichtbares Teil: part_id=%q name=%q", hp, hname)
	}
	if n := e.count(`SELECT count(*) FROM part_bom_items WHERE bom_id = $1::uuid AND part_id = $2::uuid`, bomA, hidID); n != 0 {
		t.Error("nicht sichtbares Teil wurde verknüpft")
	}
	// Verlauf
	if n := e.count(`SELECT count(*) FROM record_history WHERE ref_type = 'part_bom' AND ref_id::text = $1 AND field_name = 'Positionen' AND message LIKE '%liste.csv%3 Positionen%'`, bomA); n != 1 {
		t.Errorf("Verlaufseintrag: %d", n)
	}

	// ── Gefälschtes Übernahmefeld: wird neu eingeordnet (verdecktes Teil bleibt Freitext, Fehlerzeile bleibt draußen) ──
	forged := `[{"l":2,"n":"` + hidNum + `","b":"","m":"1"},{"l":3,"n":"X","b":"Y","m":"abc"}]`
	r = apply(editA, url.Values{"bom": {bomA}, "rows": {forged}})
	if !strings.Contains(r.Header.Get("Location"), "fehler=") {
		t.Errorf("gefälschte Zeilen: %s", r.Header.Get("Location"))
	}
	if n := items(bomA); n != 4 {
		t.Errorf("gefälschte Zeilen haben gespeichert: %d", n)
	}

	// ── Neue Stückliste ──
	nf := url.Values{"name": {"Import neu " + e.sfx}, "department_id": {e.dA}}
	pv := e.serve("/inventory/boms/import", e.h.PartBomImportWeb, e.importPost(editA, "liste.csv", csv, nf))
	if pv.Code != 200 || !strings.Contains(pv.Body.String(), "neue Stückliste") {
		t.Fatalf("Vorschau neu: %d", pv.Code)
	}
	if n := e.count(`SELECT count(*) FROM part_boms WHERE name = $1`, "Import neu "+e.sfx); n != 0 {
		t.Fatal("Vorschau hat die Stückliste angelegt")
	}
	nf.Set("rows", importRowsOf(t, pv.Body.String()))
	if r = apply(editA, nf); !strings.Contains(r.Header.Get("Location"), "ok=imported") {
		t.Fatalf("Übernehmen neu: %s", r.Header.Get("Location"))
	}
	newID := e.id(`SELECT id::text FROM part_boms WHERE name = $1`, "Import neu "+e.sfx)
	if n := items(newID); n != 3 {
		t.Errorf("neue Stückliste: %d Positionen", n)
	}
	if n := e.count(`SELECT count(*) FROM record_history WHERE ref_type = 'part_bom' AND ref_id::text = $1`, newID); n != 1 {
		t.Errorf("Verlauf der neuen Stückliste: %d", n)
	}
	// gleicher Name noch einmal: Fehler, nichts doppelt
	if r = apply(editA, nf); !strings.Contains(r.Header.Get("Location"), "fehler=") {
		t.Errorf("doppelter Name: %s", r.Header.Get("Location"))
	}
	// neue Stückliste in fremder Abteilung bzw. ohne Abteilung: abgelehnt, nichts angelegt
	for _, dept := range []string{e.dB, ""} {
		f := url.Values{"name": {"Fremd " + e.sfx}, "department_id": {dept}, "rows": {nf.Get("rows")}}
		if r = apply(editA, f); !strings.Contains(r.Header.Get("Location"), "fehler=") {
			t.Errorf("neu in Abteilung %q: %s", dept, r.Header.Get("Location"))
		}
		if pr := preview(editA, url.Values{"name": {"Fremd " + e.sfx}, "department_id": {dept}}); !strings.Contains(pr.Header.Get("Location"), "fehler=") {
			t.Errorf("Vorschau neu in Abteilung %q: %d %s", dept, pr.StatusCode, pr.Header.Get("Location"))
		}
	}
	if n := e.count(`SELECT count(*) FROM part_boms WHERE name = $1`, "Fremd "+e.sfx); n != 0 {
		t.Errorf("fremde Stückliste angelegt: %d", n)
	}

	// ── Positionslimit 500: nichts wird teilweise übernommen ──
	full := e.bom("Import voll ", e.dA)
	e.exec(`INSERT INTO part_bom_items (bom_id, pos, free_number, free_name, qty, unit)
		SELECT $1::uuid, g, 'F' || g, 'Frei ' || g, 1, 'Stk' FROM generate_series(1, 499) g`, full)
	pv2 := e.serve("/inventory/boms/import", e.h.PartBomImportWeb, e.importPost(editA, "liste.csv", csv, url.Values{"bom": {full}}))
	if !strings.Contains(pv2.Body.String(), "mehr als die erlaubten") || !strings.Contains(pv2.Body.String(), "disabled") {
		t.Error("Vorschau meldet das Positionslimit nicht")
	}
	r = apply(editA, url.Values{"bom": {full}, "rows": {rows}})
	if !strings.Contains(r.Header.Get("Location"), "fehler=") {
		t.Errorf("Limit: %s", r.Header.Get("Location"))
	}
	if n := items(full); n != 499 {
		t.Errorf("Limit: %d Positionen, erwartet 499", n)
	}
	// genau bis 500 passt
	if r = apply(editA, url.Values{"bom": {full}, "rows": {`[{"l":2,"n":"","b":"Letzte","m":"1"}]`}}); !strings.Contains(r.Header.Get("Location"), "ok=imported") {
		t.Errorf("500. Position: %s", r.Header.Get("Location"))
	}
	if n := items(full); n != 500 {
		t.Errorf("nach der 500. Position: %d", n)
	}

	// ── nur Fehlerzeilen / leere Datei ──
	only := "Nummer;Menge\r\nQ-1;x\r\n"
	pr := e.serve("/inventory/boms/import", e.h.PartBomImportWeb, e.importPost(editA, "e.csv", only, url.Values{"bom": {bomA}}))
	if pr.Code != 200 || !strings.Contains(pr.Body.String(), "Fehler: Menge ungültig") || !strings.Contains(pr.Body.String(), "disabled") {
		t.Errorf("nur Fehlerzeilen: %d", pr.Code)
	}
	bad := e.serve("/inventory/boms/import", e.h.PartBomImportWeb, e.importPost(editA, "e.csv", "Name;Anzahl\r\n", url.Values{"bom": {bomA}})).Result()
	if !strings.Contains(bad.Header.Get("Location"), "fehler=") {
		t.Errorf("Datei ohne Zeilen: %d %s", bad.StatusCode, bad.Header.Get("Location"))
	}
}
