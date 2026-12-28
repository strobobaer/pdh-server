package protocol

import (
	"bytes"
	"compress/zlib"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"testing"
	"time"
)

// pageStreams: die Zeichenbefehle aller Seiten (Text, Lagen, Schriftgrößen, Linien) ohne Schriftdateien und Zeitangaben.
func pageStreams(t *testing.T, pdf []byte) []byte {
	t.Helper()
	var out []byte
	for rest := pdf; ; {
		i := bytes.Index(rest, []byte("stream\n"))
		if i < 0 {
			return out
		}
		rest = rest[i+7:]
		j := bytes.Index(rest, []byte("endstream"))
		if j < 0 {
			t.Fatal("Datenstrom ohne Ende")
		}
		if z, err := zlib.NewReader(bytes.NewReader(rest[:j])); err == nil {
			if b, _ := io.ReadAll(z); bytes.Contains(b, []byte(" Tf ET")) {
				out = append(out, b...)
			}
		}
		rest = rest[j+9:]
	}
}

// Ausdrucke ohne fehlende Zeichen bleiben Zeichenbefehl für Zeichenbefehl wie vor den mitgelieferten Schriften. Die Summe
// stammt vom Stand 38b36458 (0.82.478 und älter).
func TestPrintUnchanged(t *testing.T) {
	text := "Größe {number} · „Prüfung“ – 20 °C ± 5 % ≤ 3 µm → ășț ĞğİışŞ Ø 5² €\nZweite Zeile mit einem überlangen Wort: " +
		"Donaudampfschifffahrtsgesellschaftskapitänsmützenabzeichen \U0001F600 ⌀ 40"
	tpl := Template{Header: []Element{{Type: ElText, W: 180, H: 6, Text: "Seite {page} von {pages}", Style: Style{Align: "R", Size: 8}}},
		Body: []Element{
			{Type: ElText, W: 90, H: 8, Text: text},
			{Type: ElText, X: 95, W: 60, H: 8, Text: text, Style: Style{Bold: true, Size: 12, Align: "C"}},
			{Type: ElText, Y: 60, W: 120, H: 8, Text: text, Style: Style{Italic: true, Size: 7}},
			{Type: ElField, Y: 100, W: 120, H: 6, Text: "Nummer", Field: "number"},
			{Type: ElKPI, Y: 110, W: 40, H: 14, Text: "Anzahl", Field: "n"},
			{Type: ElTable, Y: 130, W: 180, Source: "t", Style: Style{Grid: true, Size: 8},
				Columns: []Column{{Key: "a", Title: "Größe", W: 60}, {Key: "b", Title: "Wert", W: 120, Align: "R"}}},
		}}
	d := Data{Fields: map[string]string{"number": "P-1 ä", "n": "42"},
		Tables: map[string]Table{"t": {Rows: []Row{{Cells: map[string]string{"a": text, "b": "1,5 mm"}}, {Cells: map[string]string{"a": "x", "b": text}}}}}}
	b, err := RenderWith(tpl, d, Stamp{Number: "P-1"}, RenderOptions{CreationDate: time.Unix(0, 0)})
	if err != nil {
		t.Fatal(err)
	}
	s := pageStreams(t, b)
	sum := sha256.Sum256(s)
	const want = "ea21de9cacf1262cc442559c5a5a52505b48c686b67ba3dd4587a18b13dfdd0c"
	if got := hex.EncodeToString(sum[:]); len(s) < 4000 || got != want {
		t.Errorf("Ausdruck verändert: %s (%d Byte)", got, len(s))
	}
}
