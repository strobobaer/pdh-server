// Package office schreibt Ausdrucke als Word (.docx) und Excel (.xlsx). Die Erzeuger (Protokolle, Scheine, Formulare,
// Schichtplan) beschreiben den Inhalt einmal als Doc; beide Ausgaben entstehen daraus. Ohne Web, Rechte und Datenbank.
package office

import (
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
)

// Platzhalter im Text: Seitenzahl und Seitenanzahl. Die Ausgaben setzen dafür Felder ein.
const (
	PageToken  = "\uE000"
	PagesToken = "\uE001"
)

// MIME-Typen der Ausgaben.
const (
	MimeDocx = "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
	MimeXlsx = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
)

// Image: ein Bild (png, jpeg oder gif) mit Größe in Millimetern.
type Image struct {
	Data []byte
	Ext  string // "png", "jpeg", "gif"
	W, H float64
}

// Para: ein Absatz. Text darf Zeilenumbrüche enthalten.
type Para struct {
	Text         string
	Bold, Italic bool
	Size         float64 // Punkt (0 = 9,5)
	Gray         int     // 0 = schwarz
	Align        string  // "L", "C", "R"
	Image        *Image
}

// Cell: eine Zelle. Value (float64 oder time.Time) mit NumFmt ist der rechenbare Wert für Excel; Word zeigt den Text.
// Typed: fehlt Value, wird er aus dem Text gelesen (Zahl, Datum, Dauer).
type Cell struct {
	Paras  []Para
	Span   int
	Fill   string // RRGGBB
	Typed  bool
	Value  any
	NumFmt string
}

// Row einer Tabelle. Head: Kopfzeile (wird auf Folgeseiten wiederholt).
type Row struct {
	Cells []Cell
	Head  bool
}

// Table mit Spaltenbreiten in Millimetern.
type Table struct {
	Widths []float64
	Rows   []Row
	Grid   bool
}

// Block: Absatz, Tabelle oder Umbruch. Sheet: beginnt in Excel ein neues Blatt dieses Namens und in Word eine neue Seite.
type Block struct {
	Para  *Para
	Table *Table
	Sheet string
	// Frame: eigener Kopf und Fuß ab diesem Umbruch (nur mit Sheet); nil = wie bisher.
	Frame *Frame
}

// Frame: Kopf und Fuß eines Abschnitts.
type Frame struct{ Header, Footer []Block }

// Doc: ein Ausdruck.
type Doc struct {
	Title          string
	Landscape, A3  bool
	Margin         float64 // Seitenrand in mm (0 = 15)
	Header, Footer []Block
	Body           []Block
}

// P: ein Absatz als Block.
func P(p Para) Block { return Block{Para: &p} }

// T: eine Zelle mit einem Absatz.
func T(text string) Cell { return Cell{Paras: []Para{{Text: text}}} }

func (c Cell) text() string {
	var parts []string
	for _, p := range c.Paras {
		if p.Text != "" {
			parts = append(parts, p.Text)
		}
	}
	return strings.Join(parts, "\n")
}

func (d *Doc) pageSize() (w, h float64) {
	w, h = 210, 297
	if d.A3 {
		w, h = 297, 420
	}
	if d.Landscape {
		w, h = h, w
	}
	return
}

func (d *Doc) margin() float64 {
	if d.Margin <= 0 {
		return 15
	}
	return d.Margin
}

// xmlText entfernt Zeichen, die in XML 1.0 nicht vorkommen dürfen.
func xmlText(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\t':
			return r
		case r < 0x20 || r == 0xFFFE || r == 0xFFFF || utf16.IsSurrogate(r):
			return -1
		}
		return r
	}, s)
}

var (
	reNumber   = regexp.MustCompile(`^(-?(?:0|[1-9]\d{0,2}(?:\.\d{3})+|[1-9]\d*))(,\d{1,6})?(?: ([^\d\s"\\;/:]{1,8}))?$`)
	reClock    = regexp.MustCompile(`^(\d{1,5}):([0-5]\d) h$`)
	reDuration = regexp.MustCompile(`^(?:(\d{1,5})h )?(\d{1,2})min$`)
	dateForms  = []struct{ layout, numFmt string }{
		{"02.01.2006", "dd.mm.yyyy"},
		{"02.01.2006 15:04", "dd.mm.yyyy hh:mm"},
		{"02.01.2006, 15:04", "dd.mm.yyyy hh:mm"},
		{"02.01.2006, 15:04 Uhr", "dd.mm.yyyy hh:mm"},
	}
)

// Parse liest aus einem fertig formatierten Text den Wert für Excel: deutsche Zahl (auch mit Einheit), Datum, Dauer.
// Alles Uneindeutige (führende Nullen, Kennungen, lange Ziffernfolgen) bleibt Text.
func Parse(s string) (value any, numFmt string, ok bool) {
	s = strings.TrimSpace(s)
	if s == "" || len(s) > 40 {
		return nil, "", false
	}
	for _, f := range dateForms {
		if t, err := time.Parse(f.layout, s); err == nil && t.Year() > 1900 {
			return t, f.numFmt, true
		}
	}
	minutes := func(h, m string) (any, string, bool) {
		hh, _ := strconv.Atoi(h)
		mm, _ := strconv.Atoi(m)
		return float64(hh*60+mm) / 1440, "[h]:mm", true
	}
	if m := reClock.FindStringSubmatch(s); m != nil {
		return minutes(m[1], m[2])
	}
	if m := reDuration.FindStringSubmatch(s); m != nil {
		return minutes(m[1], m[2])
	}
	m := reNumber.FindStringSubmatch(s)
	if m == nil {
		return nil, "", false
	}
	whole := strings.ReplaceAll(m[1], ".", "")
	if len(strings.TrimPrefix(whole, "-"))+max(len(m[2])-1, 0) > 15 {
		return nil, "", false
	}
	v, err := strconv.ParseFloat(whole+strings.Replace(m[2], ",", ".", 1), 64)
	if err != nil {
		return nil, "", false
	}
	numFmt = "0"
	if strings.Contains(m[1], ".") {
		numFmt = "#,##0"
	}
	if n := len(m[2]); n > 1 {
		numFmt += "." + strings.Repeat("0", n-1)
	}
	if m[3] != "" {
		numFmt += `" ` + m[3] + `"`
	}
	return v, numFmt, true
}
