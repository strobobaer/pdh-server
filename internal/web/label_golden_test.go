package web

// Gleichheitsnachweis der Etiketten-Ausgabe (Designer Paket 3, Entwurf 2026-12-22, Abschnitt „Tests“):
// Die Ausgaben des Etiketten-Zeichners – Browser (Felder), Zebra (ZPL, 203 und 300 dpi), DYMO (XML) und PDF – werden für feste
// Vorlagen Zeichen für Zeichen festgehalten (testdata/label_outputs.golden). Das Golden entstand VOR der Umstellung auf den
// gemeinsamen Designer und muss danach unverändert gelten: Drehung 0, keine zusätzlichen Objekte = dieselbe Ausgabe.
// Neu schreiben nur bewusst mit PDH_GOLDEN_UPDATE=1 (und den Unterschied im Commit nennen).

import (
	"bytes"
	"compress/zlib"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// pdfPageContent: die entpackten Seiteninhalte des PDF (Zeichenbefehle). Die Schrift- und Objektnummern des Dokuments stehen in
// fpdf in Zufallsreihenfolge (Map), der Seiteninhalt selbst ist wiederholbar und zeigt jede Abweichung der Zeichnung.
var pdfStreamRe = regexp.MustCompile(`(?s)stream\r?\n(.*?)\r?\nendstream`)

func pdfPageContent(t *testing.T, pdf []byte) string {
	t.Helper()
	var out strings.Builder
	for _, m := range pdfStreamRe.FindAllSubmatch(pdf, -1) {
		zr, err := zlib.NewReader(bytes.NewReader(m[1]))
		if err != nil {
			continue
		}
		raw, err := io.ReadAll(zr)
		if err != nil {
			continue
		}
		out.Write(raw)
		out.WriteString("\n")
	}
	return out.String()
}

// goldenLabelCases: feste Vorlagen und Beispieldaten.
func goldenLabelCases(t *testing.T) []struct {
	Name   string
	Kind   string
	Size   labelSize
	Layout labelLayout
	Item   labelItem
} {
	old := oldLayouts(t)
	part := testLabel
	part.Manufacturer, part.MPN, part.EAN = "SKF", "6205-2RSH/C3", "7316571234567"
	part.Infra = "Halle 1 › Linie 2 › Presse 3"

	size62x50 := labelSizeByKey("62x50")
	rich := defaultLabelLayout(size62x50)
	for i := range rich.Elements {
		e := &rich.Elements[i]
		switch e.Key {
		case "path", "infra", "mpn", "ean", "text":
			e.Visible = true
		}
		switch e.Key {
		case "loc":
			e.Align = "center"
		case "name":
			e.Lines = 2
		case "mf":
			e.Prefix, e.Max = "Herst.: ", 6
		case "ean":
			e.Mono, e.Align = true, "right"
		case "text":
			e.Text = "Freitext ÄÖÜ ß ^~"
		}
	}
	for i := range rich.Elements { // Felder nicht übereinander legen: nur die Zahlen fürs Golden, nicht für den Druck
		if rich.Elements[i].Key == "infra" || rich.Elements[i].Key == "mpn" || rich.Elements[i].Key == "ean" || rich.Elements[i].Key == "text" {
			rich.Elements[i].Y = float64(i) * 1.7
		}
	}

	asset := labelItem{Asset: true, Kind: "asset", Name: "Presse 3", PartNumber: "SN 2024-00817", URL: "https://pdh.local/a/1",
		Values: map[string]string{"name": "Presse 3", "type": "Maschine TSP 400", "path": "Halle 1-Linie 2", "numkey": "Serien-Nr.",
			"num": "SN 2024-00817", "hintkey": "Störung?", "hint": "QR scannen", "text": ""}}
	size89 := labelSizeByKey("89x36")

	kanban := labelItem{Kind: "kanban", URL: "https://pdh.local/k/1",
		Values: map[string]string{"no": "2/3", "name": "Rillenkugellager 6205-2RSH", "pn": "4711-6205-2RSH-C3", "qty": "50 Stück",
			"path": "Lager-Regal A-Fach 3", "infra": "Halle 1-Linie 2-Presse 3", "supplier": "Muster GmbH", "contract": "RV 2026-004",
			"lead": "5 Tage", "notes": "Nur Originalteile", "empty": kanbanEmptyHint}}
	card, _ := labelSizeFor("", 90, 128)

	return []struct {
		Name   string
		Kind   string
		Size   labelSize
		Layout labelLayout
		Item   labelItem
	}{
		{"part-62x29", "part", labelSizeByKey("62x29"), defaultLabelLayout(labelSizeByKey("62x29")), part},
		{"part-100x50", "part", labelSizeByKey("100x50"), defaultLabelLayout(labelSizeByKey("100x50")), part},
		{"part-62x50-reich", "part", size62x50, rich, part},
		{"asset-89x36", "asset", size89, old["asset-89x36"], asset},
		{"kanban-90x128", "kanban", card, old["kanban-90x128"], kanban},
	}
}

// goldenLabelOutputs: alle Ausgaben aller Fälle als ein Text.
func goldenLabelOutputs(t *testing.T) string {
	t.Helper()
	var b strings.Builder
	for _, c := range goldenLabelCases(t) {
		l := c.Layout
		it := c.Item
		fmt.Fprintf(&b, "=== %s ===\n", c.Name)
		b.WriteString("--- Browser (Felder) ---\n")
		for _, p := range l.parts(it, "/logo.png") {
			fmt.Fprintf(&b, "%s | %s | %s\n", p.Kind, p.Style, p.Text)
		}
		for _, dpi := range []string{"203", "300"} {
			z := zebraSettingsFrom(map[string]string{"dpi": dpi, "label_width_mm": fmt.Sprint(c.Size.W), "label_height_mm": fmt.Sprint(c.Size.H)})
			fmt.Fprintf(&b, "--- ZPL %s dpi ---\n%s", dpi, zplLayoutLabel(&l, it, c.Size, z, 2))
		}
		for _, dt := range []string{"11354", "99012"} {
			fmt.Fprintf(&b, "--- DYMO %s ---\n%s\n", dt, dymoLayoutLabel(&l, it, c.Size, dymoLabelTypeByKey(dt), ""))
		}
		pdf, err := labelsPDF([]labelItem{it}, c.Size, 1, 0, true, labelLayouts{c.Kind: &l})
		if err != nil {
			t.Fatalf("%s: PDF: %v", c.Name, err)
		}
		content := pdfPageContent(t, pdf)
		sum := sha256.Sum256([]byte(content))
		fmt.Fprintf(&b, "--- PDF (Seiteninhalt) ---\n%d Zeichen sha256 %s\n", len(content), hex.EncodeToString(sum[:]))
	}
	return b.String()
}

func TestLabelOutputsGolden(t *testing.T) {
	got := goldenLabelOutputs(t)
	golden := filepath.Join("testdata", "label_outputs.golden")
	if os.Getenv("PDH_GOLDEN_UPDATE") == "1" {
		if err := os.WriteFile(golden, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("%s fehlt – mit PDH_GOLDEN_UPDATE=1 erzeugen: %v", golden, err)
	}
	if strings.ReplaceAll(string(want), "\r\n", "\n") != got {
		gl, wl := strings.Split(got, "\n"), strings.Split(strings.ReplaceAll(string(want), "\r\n", "\n"), "\n")
		for i := 0; i < len(gl) && i < len(wl); i++ {
			if gl[i] != wl[i] {
				t.Fatalf("Ausgabe der Etiketten weicht ab (Zeile %d):\n  erwartet: %s\n  erhalten: %s", i+1, wl[i], gl[i])
			}
		}
		t.Fatalf("Ausgabe der Etiketten weicht ab (Länge %d statt %d)", len(gl), len(wl))
	}
}

// Das PDF ist wiederholbar (gleiche Eingabe, gleiche Bytes bis auf das Erstellungsdatum), sonst taugt der Nachweis nichts.
func TestLabelPDFRepeatable(t *testing.T) {
	if a, b := goldenLabelOutputs(t), goldenLabelOutputs(t); a != b {
		t.Fatal("Die Ausgabe ist nicht wiederholbar")
	}
}
