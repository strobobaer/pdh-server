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

	// Excel-Dateien sind gepackt: entpackt höchstens so viel (Schutz vor Zip-Bomben).
	excelUnzipLimit    = 64 << 20
	excelUnzipXMLLimit = 24 << 20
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

// detectDelimiter zählt Semikolon, Komma und Tabulator in der ersten Zeile außerhalb von
// Anführungszeichen (Zeilenumbrüche in Anführungszeichen gehören noch zur ersten Zeile).
func detectDelimiter(text string) rune {
	counts := map[rune]int{}
	inQuote := false
	justClosed := false // direkt nach einem schließenden Anführungszeichen („""“ = maskiertes Zeichen)
	start := true       // am Anfang eines Feldes: nur dort öffnet ein Anführungszeichen (5" Zoll zählt nicht)
loop:
	for _, c := range text {
		wasClosed := justClosed
		justClosed = false
		switch {
		case c == '"':
			switch {
			case inQuote:
				inQuote, justClosed = false, true
			case wasClosed, start:
				inQuote = true
			}
			start = false
		case inQuote:
		case c == '\n':
			break loop
		case c == ';' || c == ',' || c == '\t':
			counts[c]++
			start = true
		case c == ' ' && start:
		default:
			start = false
		}
	}
	delim, best := ';', counts[';']
	for _, d := range []rune{',', '\t'} {
		if counts[d] > best {
			best, delim = counts[d], d
		}
	}
	return delim
}

// ParseTable liest eine CSV- oder Excel-Datei (.xlsx) als Tabelle aus Texten; die erste Zeile ist
// die Kopfzeile. Bei CSV erkennt es Semikolon, Komma oder Tabulator sowie UTF-8 und Windows-
// Zeichensatz. Bei Excel zählt das erste Tabellenblatt, Zahlen kommen ohne Formatierung.
// Zeilen ohne Inhalt entfallen und zählen nicht zur Grenze. Mehr als MaxImportRows Zeilen oder
// MaxImportCols Spalten, doppelte Spaltenüberschriften und zu große Excel-Dateien weist es ab.
func ParseTable(name string, data []byte) ([][]string, error) {
	var out [][]string
	tooMany := false
	add := func(r []string) error {
		empty := true
		for i := range r {
			r[i] = strings.TrimSpace(r[i])
			if r[i] != "" {
				empty = false
			}
		}
		if empty {
			return nil
		}
		if len(r) > MaxImportCols {
			return fmt.Errorf("Mehr als %d Spalten", MaxImportCols)
		}
		if len(out) >= MaxImportRows+1 {
			tooMany = true
			return nil
		}
		out = append(out, r)
		return nil
	}
	switch strings.ToLower(filepath.Ext(name)) {
	case ".xlsx", ".xlsm":
		f, err := excelize.OpenReader(bytes.NewReader(data), excelize.Options{UnzipSizeLimit: excelUnzipLimit, UnzipXMLSizeLimit: excelUnzipXMLLimit})
		if err != nil {
			return nil, errors.New("Die Excel-Datei lässt sich nicht lesen (oder ist entpackt zu groß)")
		}
		defer f.Close()
		sheets := f.GetSheetList()
		if len(sheets) == 0 {
			return nil, errors.New("Die Excel-Datei hat kein Tabellenblatt")
		}
		it, err := f.Rows(sheets[0])
		if err != nil {
			return nil, errors.New("Das Tabellenblatt lässt sich nicht lesen")
		}
		defer it.Close()
		for it.Next() {
			cols, err := it.Columns(excelize.Options{RawCellValue: true})
			if err != nil {
				return nil, errors.New("Das Tabellenblatt lässt sich nicht lesen")
			}
			// Excel speichert keine leeren Zellen am Zeilenende: auf die Breite der Kopfzeile auffüllen
			for len(out) > 0 && len(cols) < len(out[0]) {
				cols = append(cols, "")
			}
			if err := add(cols); err != nil {
				return nil, err
			}
			if tooMany {
				break
			}
		}
	case ".csv", ".txt", ".tsv":
		text := decodeText(data)
		rd := csv.NewReader(strings.NewReader(text))
		rd.Comma = detectDelimiter(text)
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
			if err := add(rec); err != nil {
				return nil, err
			}
			if tooMany {
				break
			}
		}
	default:
		return nil, errors.New("Nur CSV- oder Excel-Dateien (.csv, .xlsx) können importiert werden")
	}
	if tooMany {
		return nil, fmt.Errorf("Mehr als %d Zeilen – die Datei bitte teilen", MaxImportRows)
	}
	if len(out) < 2 {
		return nil, errors.New("Die Datei braucht eine Kopfzeile und mindestens eine Zeile mit Werten")
	}
	if err := checkHeader(out[0]); err != nil {
		return nil, err
	}
	return out, nil
}

// checkHeader: Spaltenüberschriften dürfen nicht doppelt vorkommen (die Zuordnung hinge sonst am Zufall).
func checkHeader(h []string) error {
	seen := map[string]int{}
	for i, c := range h {
		k := strings.ToLower(strings.TrimSpace(c))
		if k == "" {
			continue
		}
		if j, dup := seen[k]; dup {
			return fmt.Errorf("Die Spaltenüberschrift „%s“ steht doppelt (Spalte %d und %d)", c, j+1, i+1)
		}
		seen[k] = i
	}
	return nil
}
