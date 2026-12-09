package lab

import (
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/xuri/excelize/v2"
)

// Grenzen für eine Importdatei.
const (
	MaxImportRows = 5000
	MaxImportCols = 100
)

// cp1252High: Zeichen 0x80–0x9F der Windows-Zeichentabelle (Rest wie Latin-1).
var cp1252High = [32]rune{0x20AC, 0x81, 0x201A, 0x0192, 0x201E, 0x2026, 0x2020, 0x2021, 0x02C6, 0x2030, 0x0160, 0x2039, 0x0152, 0x8D, 0x017D, 0x8F,
	0x90, 0x2018, 0x2019, 0x201C, 0x201D, 0x2022, 0x2013, 0x2014, 0x02DC, 0x2122, 0x0161, 0x203A, 0x0153, 0x9D, 0x017E, 0x0178}

func decodeText(b []byte) string {
	b = bytes.TrimPrefix(b, []byte{0xEF, 0xBB, 0xBF})
	if utf8.Valid(b) {
		return string(b)
	}
	var sb strings.Builder
	for _, c := range b {
		switch {
		case c < 0x80, c >= 0xA0:
			sb.WriteRune(rune(c))
		default:
			sb.WriteRune(cp1252High[c-0x80])
		}
	}
	return sb.String()
}

// ParseTable liest eine CSV- oder Excel-Datei (.xlsx) als Tabelle aus Texten; die erste Zeile ist
// die Kopfzeile. Bei CSV erkennt es Semikolon, Komma oder Tabulator sowie UTF-8 und Windows-
// Zeichensatz. Bei Excel zählt das erste Tabellenblatt, Zahlen kommen ohne Formatierung.
// Zeilen ohne Inhalt entfallen. Mehr als MaxImportRows Zeilen oder MaxImportCols Spalten
// weist es ab.
func ParseTable(name string, data []byte) ([][]string, error) {
	var rows [][]string
	switch strings.ToLower(filepath.Ext(name)) {
	case ".xlsx", ".xlsm":
		f, err := excelize.OpenReader(bytes.NewReader(data))
		if err != nil {
			return nil, errors.New("Die Excel-Datei lässt sich nicht lesen")
		}
		defer f.Close()
		sheets := f.GetSheetList()
		if len(sheets) == 0 {
			return nil, errors.New("Die Excel-Datei hat kein Tabellenblatt")
		}
		rows, err = f.GetRows(sheets[0], excelize.Options{RawCellValue: true})
		if err != nil {
			return nil, errors.New("Das Tabellenblatt lässt sich nicht lesen")
		}
	case ".csv", ".txt", ".tsv":
		text := decodeText(data)
		first, _, _ := strings.Cut(text, "\n")
		delim := ';'
		best := strings.Count(first, ";")
		for _, d := range []rune{',', '\t'} {
			if n := strings.Count(first, string(d)); n > best {
				best, delim = n, d
			}
		}
		rd := csv.NewReader(strings.NewReader(text))
		rd.Comma = delim
		rd.FieldsPerRecord = -1
		rd.LazyQuotes = true
		for {
			rec, err := rd.Read()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return nil, errors.New("Die CSV-Datei lässt sich nicht lesen")
			}
			rows = append(rows, rec)
			if len(rows) > MaxImportRows+1 {
				break
			}
		}
	default:
		return nil, errors.New("Nur CSV- oder Excel-Dateien (.csv, .xlsx) können importiert werden")
	}
	var out [][]string
	for _, r := range rows {
		empty := true
		for i := range r {
			r[i] = strings.TrimSpace(r[i])
			if r[i] != "" {
				empty = false
			}
		}
		if empty {
			continue
		}
		if len(r) > MaxImportCols {
			return nil, fmt.Errorf("Mehr als %d Spalten", MaxImportCols)
		}
		out = append(out, r)
	}
	if len(out) > MaxImportRows+1 {
		return nil, fmt.Errorf("Mehr als %d Zeilen", MaxImportRows)
	}
	if len(out) < 2 {
		return nil, errors.New("Die Datei braucht eine Kopfzeile und mindestens eine Zeile mit Werten")
	}
	return out, nil
}
