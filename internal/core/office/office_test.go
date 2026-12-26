package office

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"encoding/xml"
	"fmt"
	"image"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/xuri/excelize/v2"
)

func TestParse(t *testing.T) {
	for in, want := range map[string]struct {
		v any
		f string
	}{
		"12":                    {12.0, "0"},
		"-3,50":                 {-3.5, "0.00"},
		"1.234,5":               {1234.5, "#,##0.0"},
		"5 Stk.":                {5.0, `0" Stk."`},
		"2,5 h":                 {2.5, `0.0" h"`},
		"1:30 h":                {90.0 / 1440, "[h]:mm"},
		"1h 05min":              {65.0 / 1440, "[h]:mm"},
		"45min":                 {45.0 / 1440, "[h]:mm"},
		"31.01.2026":            {time.Date(2026, 1, 31, 0, 0, 0, 0, time.UTC), "dd.mm.yyyy"},
		"31.01.2026, 13:45 Uhr": {time.Date(2026, 1, 31, 13, 45, 0, 0, time.UTC), "dd.mm.yyyy hh:mm"},
	} {
		v, f, ok := Parse(in)
		if !ok || v != want.v || f != want.f {
			t.Errorf("%q: %v %q %v, erwartet %v %q", in, v, f, ok, want.v, want.f)
		}
	}
	for _, in := range []string{"", "00123", "1.2", "01.02.", "=1+1", "+49 170 1", "06:00–14:00", "1234567890123456789", "4 von 5", "FB-1", "1 2"} {
		if v, _, ok := Parse(in); ok {
			t.Errorf("%q wurde gelesen: %v", in, v)
		}
	}
}

const evil = `=HYPERLINK("http://x","a") <b>&amp;` + "\x01"

func sample() *Doc {
	long := strings.Repeat("Pflichtangabe ", 30)
	return &Doc{Title: "Probe <1>",
		Header: []Block{{Table: &Table{Widths: []float64{100, 80}, Rows: []Row{{Cells: []Cell{T("Firma & Söhne"), T("Nr. WP-1")}}}}}},
		Footer: []Block{P(Para{Text: "Seite " + PageToken + " von " + PagesToken}), P(Para{Text: long})},
		Body: []Block{
			P(Para{Text: evil}),
			{Table: &Table{Grid: true, Widths: []float64{60, 60, 60}, Rows: []Row{
				{Head: true, Cells: []Cell{T("Text"), T("Menge"), T("Datum")}},
				{Cells: []Cell{T("@SUM(A1)"), {Paras: []Para{{Text: "2,5 kg"}}, Typed: true}, {Paras: []Para{{Text: "03.02.2026"}}, Typed: true}}},
				{Cells: []Cell{T("-1"), T("+2"), {Paras: []Para{{Text: "x"}}, Span: 1}}},
				{Cells: []Cell{{Paras: []Para{{Text: "Gruppe"}}, Span: 3}}},
			}}},
		}}
}

func unzip(t *testing.T, data []byte) map[string]string {
	t.Helper()
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, f := range z.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		out[f.Name] = string(b)
		if strings.HasSuffix(f.Name, ".xml") || strings.HasSuffix(f.Name, ".rels") {
			d := xml.NewDecoder(bytes.NewReader(b))
			for {
				if _, err := d.Token(); err == io.EOF {
					break
				} else if err != nil {
					t.Fatalf("%s: %v", f.Name, err)
				}
			}
		}
	}
	return out
}

func TestDocx(t *testing.T) {
	data, err := Docx(sample())
	if err != nil {
		t.Fatal(err)
	}
	parts := unzip(t, data)
	for part, wants := range map[string][]string{
		"word/header1.xml":  {"Firma &amp; Söhne", "Nr. WP-1", "<w:tbl>"},
		"word/footer1.xml":  {`w:instr=" PAGE "`, `w:instr=" NUMPAGES "`, "Pflichtangabe"},
		"word/document.xml": {"=HYPERLINK(", "&lt;b&gt;&amp;amp;", "@SUM(A1)", "<w:tblHeader/>", `<w:gridSpan w:val="3"/>`, "rHeader", "rFooter"},
	} {
		for _, w := range wants {
			if !strings.Contains(parts[part], w) {
				t.Errorf("%s: %q fehlt", part, w)
			}
		}
	}
	if strings.ContainsRune(parts["word/document.xml"], '\x01') || strings.Contains(parts["word/document.xml"], "&#x1;") {
		t.Error("Steuerzeichen im Dokument")
	}
}

func TestXlsx(t *testing.T) {
	data, err := Xlsx(sample())
	if err != nil {
		t.Fatal(err)
	}
	unzip(t, data)
	f, err := excelize.OpenReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sheet := f.GetSheetList()[0]
	rows, err := f.GetRows(sheet, excelize.Options{RawCellValue: true})
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]string{}
	for r, row := range rows {
		for c, v := range row {
			at, _ := excelize.CoordinatesToCellName(c+1, r+1)
			found[v] = at
			if formula, _ := f.GetCellFormula(sheet, at); formula != "" {
				t.Errorf("%s: Formel %q", at, formula)
			}
		}
	}
	for _, text := range []string{"Firma & Söhne", "@SUM(A1)", "-1", "+2", "Gruppe", `=HYPERLINK("http://x","a") <b>&amp;`} {
		at, ok := found[text]
		if !ok {
			t.Errorf("Text %q fehlt: %v", text, found)
			continue
		}
		if kind, _ := f.GetCellType(sheet, at); kind != excelize.CellTypeSharedString {
			t.Errorf("%q ist kein Text: %v", text, kind)
		}
	}
	for raw, shown := range map[string]string{"2.5": "2.5 kg", "46056": "03.02.2026"} {
		at, ok := found[raw]
		if !ok {
			t.Errorf("Wert %s fehlt: %v", raw, found)
			continue
		}
		if kind, _ := f.GetCellType(sheet, at); kind == excelize.CellTypeSharedString {
			t.Errorf("%s ist Text", raw)
		}
		if got, _ := f.GetCellValue(sheet, at); got != shown {
			t.Errorf("%s angezeigt als %q, erwartet %q", raw, got, shown)
		}
	}
	hf, err := f.GetHeaderFooter(sheet)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(hf.OddHeader, "&LFirma && Söhne") || !strings.Contains(hf.OddHeader, "&RNr. WP-1") {
		t.Errorf("Druck-Kopfzeile: %q", hf.OddHeader)
	}
	if !strings.Contains(hf.OddFooter, "&P") || !strings.Contains(hf.OddFooter, "&N") || len(hf.OddFooter) > 255 {
		t.Errorf("Druck-Fußzeile: %d %q", len(hf.OddFooter), hf.OddFooter)
	}
	// zu lang für die Druck-Fußzeile: steht auch als Zelle da
	if _, ok := found[strings.Repeat("Pflichtangabe ", 30)]; !ok {
		t.Error("abgeschnittene Fußzeile fehlt als Zelle")
	}
}

func TestSheetNames(t *testing.T) {
	d := &Doc{Body: []Block{{Sheet: "KW 1/2: [x]"}, P(Para{Text: "a"}), {Sheet: "KW 1/2: [x]"}, P(Para{Text: "b"})}}
	data, err := Xlsx(d)
	if err != nil {
		t.Fatal(err)
	}
	f, err := excelize.OpenReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if got := f.GetSheetList(); len(got) != 2 || got[0] == got[1] {
		t.Fatalf("Blätter: %v", got)
	}
}

func TestXlsxPrintMargins(t *testing.T) {
	var head []Block
	for i := range 8 {
		head = append(head, Block{Para: &Para{Text: fmt.Sprintf("Kopfzeile %d", i)}})
	}
	data, err := Xlsx(&Doc{Title: "T", Header: head, Body: []Block{{Para: &Para{Text: "Inhalt"}}}})
	if err != nil {
		t.Fatal(err)
	}
	f, err := excelize.OpenReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	m, err := f.GetPageMargins(f.GetSheetList()[0])
	if err != nil || m.Top == nil || *m.Top < 1.9 {
		t.Fatalf("oberer Rand fasst acht Kopfzeilen nicht: %v %v", m.Top, err)
	}
}

// Kopf und Fuß mit mehr Spalten als der Inhalt: kein Absturz, jede Spalte hat eine Breite.
func TestXlsxFrameWiderThanBody(t *testing.T) {
	frame := func(n int) []Block {
		tb := &Table{}
		var cells []Cell
		for i := range n {
			tb.Widths = append(tb.Widths, 40)
			cells = append(cells, T(fmt.Sprintf("Rahmenzelle %d-%d", n, i)))
		}
		tb.Rows = []Row{{Cells: cells}}
		return []Block{{Table: tb}}
	}
	grid := Block{Table: &Table{Grid: true, Widths: []float64{60, 60}, Rows: []Row{{Cells: []Cell{T("a"), T("b")}}}}}
	for name, body := range map[string][]Block{"Absatz": {P(Para{Text: "Inhalt"})}, "Tabelle": {grid}} {
		data, err := Xlsx(&Doc{Title: "T", Header: frame(3), Body: body, Footer: []Block{frame(4)[0], P(Para{Text: strings.Repeat("lang ", 80)})}})
		if err != nil {
			t.Fatal(name, err)
		}
		f, err := excelize.OpenReader(bytes.NewReader(data))
		if err != nil {
			t.Fatal(name, err)
		}
		sheet := f.GetSheetList()[0]
		for _, col := range []string{"A", "B", "C", "D"} {
			if w, _ := f.GetColWidth(sheet, col); w < 4 {
				t.Errorf("%s: Spalte %s ist %v breit", name, col, w)
			}
		}
		if h, _ := f.GetRowHeight(sheet, 1); h > 60 {
			t.Errorf("%s: Kopfzeile ist %v Punkt hoch", name, h)
		}
		f.Close()
	}
}

// WebP (als Foto erlaubt) kennen Word und Excel nicht: wird als PNG eingebettet.
func TestLoadImageWebP(t *testing.T) {
	raw, err := base64.StdEncoding.DecodeString("UklGRhoAAABXRUJQVlA4TA0AAAAvAAAAEAcQERGIiP4HAA==")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "foto.webp")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	img := LoadImage(path, 20, 20)
	if img == nil || img.Ext != "png" || !bytes.HasPrefix(img.Data, []byte("\x89PNG")) {
		t.Fatalf("WebP nicht nach PNG gewandelt: %+v", img)
	}
	d := &Doc{Title: "T", Body: []Block{P(Para{Image: img})}}
	if _, err := Xlsx(d); err != nil {
		t.Fatal(err)
	}
	if _, err := Docx(d); err != nil {
		t.Fatal(err)
	}
}

// Das Logo des Kopfs kommt mit aufs Papier: als Bild in der Druck-Kopfzeile.
func TestXlsxPrintLogo(t *testing.T) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 40, 20))); err != nil {
		t.Fatal(err)
	}
	logo := &Image{Data: buf.Bytes(), Ext: "png", W: 40, H: 20}
	head := []Block{{Table: &Table{Widths: []float64{60, 60}, Rows: []Row{{Cells: []Cell{{Paras: []Para{{Image: logo}}}, T("Firma")}}}}}}
	body := []Block{{Sheet: "a"}, P(Para{Text: "x"}), {Sheet: "b"}, P(Para{Text: "y"})}
	data, err := Xlsx(&Doc{Title: "T", Header: head, Body: body})
	if err != nil {
		t.Fatal(err)
	}
	parts := unzip(t, data)
	for _, sheet := range []string{"xl/worksheets/sheet1.xml", "xl/worksheets/sheet2.xml"} {
		if !strings.Contains(parts[sheet], "legacyDrawingHF") || !strings.Contains(parts[sheet], "&amp;L&amp;G") {
			t.Errorf("%s: Logo fehlt in der Druck-Kopfzeile", sheet)
		}
	}
	f, err := excelize.OpenReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	// 20 mm Logo ≈ 0,8 Zoll über dem Inhalt.
	if m, err := f.GetPageMargins("a"); err != nil || m.Top == nil || *m.Top < 1.1 {
		t.Errorf("oberer Rand fasst das Logo nicht: %v %v", m.Top, err)
	}
}

// Dasselbe Bild mehrfach: in Word liegt es nur einmal in der Datei.
func TestDocxSameImageOnce(t *testing.T) {
	img := func() *Image { return &Image{Data: []byte("\x89PNG-gleich"), Ext: "png", W: 10, H: 10} }
	data, err := Docx(&Doc{Body: []Block{P(Para{Image: img()}), P(Para{Image: img()})}})
	if err != nil {
		t.Fatal(err)
	}
	files := unzip(t, data)
	n := 0
	for name := range files {
		if strings.HasPrefix(name, "word/media/") {
			n++
		}
	}
	if n != 1 || strings.Count(files["word/document.xml"], "<w:drawing>") != 2 || strings.Count(files["word/_rels/document.xml.rels"], "media/") != 1 {
		t.Fatalf("Mediendateien %d: %s", n, files["word/_rels/document.xml.rels"])
	}
}

// Ein neuer Abschnitt mit eigenem Kopf und Fuß: in Word ein zweiter Abschnitt, in Excel Kopf und Fuß je Blatt.
func TestSectionFrames(t *testing.T) {
	text := func(s string) []Block { return []Block{P(Para{Text: s})} }
	d := &Doc{Header: text("KOPFEINS"), Footer: text("FUSSEINS"), Body: []Block{P(Para{Text: "eins"}),
		{Sheet: "Seite 2", Frame: &Frame{Header: text("KOPFZWEI"), Footer: text("FUSSZWEI")}}, P(Para{Text: "zwei"})}}
	data, err := Docx(d)
	if err != nil {
		t.Fatal(err)
	}
	files := unzip(t, data)
	doc := files["word/document.xml"]
	if strings.Count(doc, "<w:sectPr>") != 2 || !strings.Contains(files["word/header2.xml"], "KOPFZWEI") ||
		!strings.Contains(files["word/footer2.xml"], "FUSSZWEI") || !strings.Contains(files["word/header1.xml"], "KOPFEINS") ||
		strings.Contains(doc, "pageBreakBefore") || strings.Index(doc, "rHeader2") < strings.Index(doc, `r:id="rHeader"`) {
		t.Fatalf("Abschnitte: %s", doc)
	}
	data, err = Xlsx(d)
	if err != nil {
		t.Fatal(err)
	}
	files = unzip(t, data)
	if !strings.Contains(files["xl/worksheets/sheet1.xml"], "KOPFEINS") || !strings.Contains(files["xl/worksheets/sheet2.xml"], "KOPFZWEI") ||
		strings.Contains(files["xl/worksheets/sheet2.xml"], "KOPFEINS") {
		t.Fatalf("Blätter: %s", files["xl/worksheets/sheet2.xml"])
	}
}

// Eine erste Seitenart ohne Inhalt behält in Excel ihr Blatt samt Kopf.
func TestXlsxEmptyFirstSectionKeepsFrame(t *testing.T) {
	text := func(s string) []Block { return []Block{P(Para{Text: s})} }
	data, err := Xlsx(&Doc{Title: "D", Header: text("KOPFEINS"), Body: []Block{{Sheet: "Seite 2", Frame: &Frame{Header: text("KOPFZWEI")}}, P(Para{Text: "zwei"})}})
	if err != nil {
		t.Fatal(err)
	}
	files := unzip(t, data)
	if !strings.Contains(files["xl/worksheets/sheet1.xml"], "KOPFEINS") || !strings.Contains(files["xl/worksheets/sheet2.xml"], "KOPFZWEI") {
		t.Fatalf("Kopf der ersten Seitenart fehlt: %s", files["xl/worksheets/sheet1.xml"])
	}
}
