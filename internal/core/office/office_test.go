package office

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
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
