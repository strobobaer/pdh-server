package web

import (
	"bytes"
	"strconv"
	"testing"

	"github.com/xuri/excelize/v2"

	"pdh/internal/core/office"
)

// Excel Trockenkammern: „Gemeldet“/„Behoben“ sind Datumswerte, die Dauer ist eine Zahl (rechnen und sortieren).
func TestChamberExcelTypes(t *testing.T) {
	head := []string{"Trockenkammer", "Art", "Bauteil", "Titel", "Gemeldet", "Behoben", "Dauer (Stunden)", "Stand", "Ursache", "Repariert/Getauscht"}
	row := []string{"Kammer 1", "Ausfall", "Motor 1", "2", "05.03.2026 08:30", "05.03.2026 10:00", "1,5", "erledigt", "Lager", "getauscht"}
	b, err := office.Xlsx(chamberDoc("Statistik", chamberPeriod{}, head, [][]string{row}))
	if err != nil {
		t.Fatal(err)
	}
	f, err := excelize.OpenReader(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sheet := f.GetSheetName(0)
	rows, _ := f.GetRows(sheet)
	at := 0
	for i, r := range rows {
		if len(r) > 0 && r[0] == "Kammer 1" {
			at = i + 1
		}
	}
	if at == 0 {
		t.Fatalf("Zeile fehlt: %v", rows)
	}
	for col, text := range map[string]bool{"E": false, "F": false, "G": false, "D": true} {
		cell := col + strconv.Itoa(at)
		ct, err := f.GetCellType(sheet, cell)
		if err != nil {
			t.Fatal(err)
		}
		isText := ct == excelize.CellTypeSharedString || ct == excelize.CellTypeInlineString
		if isText != text {
			v, _ := f.GetCellValue(sheet, cell)
			t.Errorf("Spalte %s (%q): Text = %v, erwartet %v", col, v, isText, text)
		}
	}
}
