package web

import (
	"bytes"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"
	"golang.org/x/text/encoding/charmap"
)

func TestBomImportCSVSemicolonUmlauts(t *testing.T) {
	csv := "Teilenummer;Bezeichnung;Menge;Einheit;Bemerkung\r\nA-100;Dichtung für Pumpe;2,5;m;Größe M\r\n\r\n;Keilriemen;4;Stk;\r\n"
	rows, err := bomImportParse("x.csv", []byte(csv))
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("Zeilen: %d", len(rows))
	}
	if rows[0].Number != "A-100" || rows[0].Name != "Dichtung für Pumpe" || rows[0].Qty != "2,5" || rows[0].Unit != "m" || rows[0].Note != "Größe M" {
		t.Errorf("Zeile 1: %+v", rows[0])
	}
	if rows[1].Line != 4 || rows[1].Number != "" || rows[1].Name != "Keilriemen" {
		t.Errorf("Zeile 2: %+v", rows[1])
	}
}

func TestBomImportCSVWindows1252AndComma(t *testing.T) {
	enc, err := charmap.Windows1252.NewEncoder().String("Menge,Name,Nummer\n3,Schraube Ø8 äöü,S-1\n")
	if err != nil {
		t.Fatal(err)
	}
	rows, err := bomImportParse("liste.csv", []byte(enc))
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Name != "Schraube Ø8 äöü" || rows[0].Number != "S-1" || rows[0].Qty != "3" {
		t.Errorf("%+v", rows)
	}
}

func TestBomImportHeaderAliasesAndBOM(t *testing.T) {
	csv := "\xef\xbb\xbfArt.-Nr.\tBenennung\tAnzahl\n7\tLager\t1\n"
	rows, err := bomImportParse("a.csv", []byte(csv))
	if err != nil || len(rows) != 1 || rows[0].Number != "7" || rows[0].Name != "Lager" {
		t.Fatalf("%v %+v", err, rows)
	}
}

func TestBomImportMissingColumns(t *testing.T) {
	for name, csv := range map[string]string{
		"ohne Menge":  "Nummer;Bezeichnung\nA;B\n",
		"ohne Nummer": "Menge;Einheit\n1;m\n",
		"nur Kopf":    "Nummer;Menge\n",
		"leer":        "\n\n",
		"xls":         "",
	} {
		if _, err := bomImportParse("a.csv", []byte(csv)); err == nil {
			t.Errorf("%s: Fehler erwartet", name)
		}
	}
	if _, err := bomImportParse("a.xls", []byte("x")); err == nil {
		t.Error("XLS muss abgelehnt werden")
	}
}

func TestBomImportXLSX(t *testing.T) {
	f := excelize.NewFile()
	sh := f.GetSheetName(0)
	for i, row := range [][]any{{"Nummer", "Bezeichnung", "Menge", "Einheit", "Bemerkung"}, {"A-1", "Filter", 2, "Stk", "Ersatz"}, {"", "", "", "", ""}, {"B-2", "Öl", "1,5", "l", ""}} {
		cell, _ := excelize.CoordinatesToCellName(1, i+1)
		if err := f.SetSheetRow(sh, cell, &row); err != nil {
			t.Fatal(err)
		}
	}
	var buf bytes.Buffer
	if err := f.Write(&buf); err != nil {
		t.Fatal(err)
	}
	rows, err := bomImportParse("liste.xlsx", buf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].Number != "A-1" || rows[0].Qty != "2" || rows[1].Name != "Öl" || rows[1].Qty != "1,5" {
		t.Errorf("%+v", rows)
	}
}

func TestBomImportLimits(t *testing.T) {
	if _, err := bomImportParse("a.csv", bytes.Repeat([]byte("a"), bomImportMaxBytes+1)); err == nil || !strings.Contains(err.Error(), "zu groß") {
		t.Errorf("Größe: %v", err)
	}
	var b strings.Builder
	b.WriteString("Nummer;Menge\n")
	for i := 0; i < bomImportMaxRows+1; i++ {
		b.WriteString("N;1\n")
	}
	if _, err := bomImportParse("a.csv", []byte(b.String())); err == nil || !strings.Contains(err.Error(), "mehr als") {
		t.Errorf("Zeilen: %v", err)
	}
	b.Reset()
	b.WriteString("Nummer;Bezeichnung;Menge\nX;" + strings.Repeat("ä", 500) + ";1\n")
	rows, err := bomImportParse("a.csv", []byte(b.String()))
	if err != nil || len([]rune(rows[0].Name)) != bomNameMax {
		t.Errorf("Kürzen: %v %d", err, len([]rune(rows[0].Name)))
	}
}

func TestBomImportQty(t *testing.T) {
	for in, want := range map[string]float64{"2": 2, "2,5": 2.5, "2.5": 2.5, "1.000,5": 1000.5, "1,000.5": 1000.5, " 3 ": 3, "0,0004": 0} {
		got, msg := bomImportQty(in)
		if want == 0 {
			if msg == "" {
				t.Errorf("%q: Fehler erwartet", in)
			}
			continue
		}
		if msg != "" || got != want {
			t.Errorf("%q: %v %q", in, got, msg)
		}
	}
	for _, in := range []string{"", "abc", "0", "-1", "NaN", "1e99"} {
		if _, msg := bomImportQty(in); msg == "" {
			t.Errorf("%q muss ungültig sein", in)
		}
	}
}

func TestBomImportClassify(t *testing.T) {
	known := map[string]bomImportPart{"a-100": {ID: "p1", Number: "A-100", Name: "Dichtung", Unit: "Stk"}}
	rows := []bomImportRow{
		{Line: 2, Number: "a-100", Qty: "2"},               // Teil, Einheit vom Teil
		{Line: 3, Number: "a-100", Qty: "1", Unit: "Satz"}, // Teil, eigene Einheit
		{Line: 4, Number: "Z-9", Name: "Neu", Qty: "1"},    // Freitext
		{Line: 5, Name: "Nur Name", Qty: "3"},              // Freitext ohne Nummer
		{Line: 6, Number: "Z-9", Qty: "1"},                 // unbekannt ohne Name
		{Line: 7, Number: "a-100"},                         // Menge fehlt
		{Line: 8, Number: "a-100", Qty: "x"},               // Menge ungültig
		{Line: 9, Qty: "1"},                                // weder noch
	}
	got := bomImportClassify(rows, known)
	want := []string{bomImpPart, bomImpPart, bomImpFree, bomImpFree, bomImpError, bomImpError, bomImpError, bomImpError}
	for i, w := range want {
		if got[i].Status != w {
			t.Errorf("Zeile %d: %s (%s), erwartet %s", rows[i].Line, got[i].Status, got[i].Reason, w)
		}
	}
	if got[0].UnitVal != "Stk" || got[1].UnitVal != "Satz" || got[0].PartID != "p1" || got[0].PartNam != "Dichtung" || got[0].QtyVal != 2 {
		t.Errorf("Teilzeile: %+v", got[0])
	}
	if got[5].Reason != "Menge fehlt" || got[4].Reason == "" {
		t.Errorf("Gründe: %q / %q", got[5].Reason, got[4].Reason)
	}
}

// Die Vorschau muss mit der Vorlage erscheinen (Übernehmen, Zeilen, Marken).
func TestBomImportPreviewRenders(t *testing.T) {
	tmpl := loadTestTemplates(t)
	imp := &bomImportView{New: true, BomName: "Satz", FileName: "x.csv", Parts: 1, Frees: 1, Errors: 1, Total: 2, CanApply: true, Rows: `[{"l":2}]`,
		Lines: []bomImportLine{
			{bomImportRow: bomImportRow{Line: 2, Qty: "1"}, Status: bomImpPart, PartNum: "A-1", PartNam: "Filter"},
			{bomImportRow: bomImportRow{Line: 3, Name: "Frei", Qty: "2"}, Status: bomImpFree},
			{bomImportRow: bomImportRow{Line: 4}, Status: bomImpError, Reason: "Menge fehlt"},
		}}
	d := PartBomsPageData{BaseData: BaseData{Page: "inventory-boms"}, Import: imp, CanCreate: true}
	out := renderPage(t, tmpl, "inventory_boms", d)
	for _, want := range []string{"data-bom-import-preview", "Teil gefunden", "nicht im Lager", "Fehler: Menge fehlt", "/inventory/boms/import/apply", "Übernehmen (2 Positionen)", "data-bom-import-new"} {
		if !strings.Contains(out, want) {
			t.Errorf("fehlt: %s", want)
		}
	}
}
