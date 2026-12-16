package web

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/go-pdf/fpdf"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/sfnt"
)

// PDF der Inventur (Inventur Paket A, B6): Zählliste, Protokoll und Storno-Nachtrag. Die Daten
// lädt stocktake_docs.go; hier wird nur gezeichnet. Schrift sind die Go-Schriften (im Programm
// enthalten) – die Kernschriften von fpdf kennen weder ș, ğ noch Kyrillisch. Die Texte sind
// deutsch: Das Protokoll ist ein Nachweis und entsteht auch ohne angemeldete Person.

// stDocument: alles, was auf einem Dokument der Inventur steht. Die Felder bis Storno sind die
// festgeschriebenen Daten, über die die Prüfsumme geht; Company, Logo und Late gehören nicht dazu.
type stDocument struct {
	Number, FiscalYear, Place string
	Status                    string // open | booked | cancelled
	CreatedBy                 string
	CreatedAt                 time.Time
	ClosedBy                  string
	ClosedAt                  *time.Time
	CancelReason              string
	Rows                      []stDocRow // in Baumreihenfolge der Lagerorte
	Counters                  []stDocCounter
	Unnamed                   bool // Zählungen ohne Namen oder aus Altdaten: ohne Bestätigung
	ConfirmVersion            string
	ExceptionBy               string // ohne alle Bestätigungen gebucht
	ExceptionReason           string
	ExceptionMissing          []string
	ReversedBy                string
	ReversedAt                *time.Time
	ReversedReason            string
	Storno                    []stDocStorno
	Original                  string // Storno-Nachtrag: Datei und Prüfsumme des Protokolls

	Company companyPrint `json:"-"`
	Legal   string       `json:"-"`
	Logo    string       `json:"-"`
	Late    *time.Time   `json:"-"` // Altinventur: nachträglich erstellt (FE-34)
}

// stDocRow: eine Zeile der Zählliste.
type stDocRow struct {
	Path, Number, Name, Unit string
	HasPart                  bool
	Expected                 float64
	Counted                  *float64
	Price                    *float64 // nil = ohne Preis bzw. unbekannt
	PriceKnown               bool     // beim Buchen wurde der Preis geprüft
	Reserved                 float64  // nur offene Inventur
	Entries                  []stDocEntry
}

type stDocEntry struct {
	Qty    float64
	By     string
	At     time.Time
	Legacy bool
}

type stDocCounter struct {
	Name        string
	Confirmed   bool
	ConfirmedAt *time.Time
}

type stDocStorno struct {
	Path, Number, Name, Unit string
	Qty                      float64 // Wirkung auf den Bestand
	Price, Value             *float64
}

// stocktakeConfirmationText: Wortlaut zur Fassung 1 (inventory.confirmationTextVersion).
const stocktakeConfirmationText = "Ich habe die von mir eingetragenen Mengen selbst gezählt."

// hash: Prüfsumme der festgeschriebenen Daten – steht im Dokument, damit ein Ausdruck sich mit
// einer neu erzeugten Fassung vergleichen lässt. Die Prüfsumme der Datei steht am Anhang.
func (d *stDocument) hash() string {
	b, err := json.Marshal(d)
	if err != nil { // nur bei NaN/Inf – die Spalten sind numeric
		return ""
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// ── Zeichen ──────────────────────────────────────────────────

var stGlyphs = sync.OnceValue(func() *sfnt.Font {
	f, err := sfnt.Parse(goregular.TTF)
	if err != nil {
		panic(err) // eingebaute Schrift
	}
	return f
})

// stPDFText: nur Zeichen, die die Schrift kennt – fpdf zeigt fehlende nicht und kommt mit
// Zeichen oberhalb von U+FFFF nicht zurecht.
func stPDFText(s string) string {
	var buf sfnt.Buffer
	return strings.Map(func(r rune) rune {
		switch r {
		case '\n', '\r', '\t':
			return ' '
		case '⌀':
			return 'Ø'
		case '✓':
			return 'x'
		}
		if r <= 0xFFFF {
			if i, err := stGlyphs().GlyphIndex(&buf, r); err == nil && i != 0 {
				return r
			}
		}
		return '?'
	}, s)
}

// ── Zeichnen ─────────────────────────────────────────────────

const (
	stFont   = "go"
	stMargin = 12.0
	stLine   = 4.6
)

type stPDF struct {
	*fpdf.Fpdf
	w, h, bottom float64 // nutzbare Breite, Seitenhöhe, unterer Rand des Inhalts
}

// newSTPDF: Dokument mit fester Erzeugungszeit und sortiertem Katalog, damit dieselben Daten
// dieselbe Datei ergeben. footer: Höhe des Fußes.
func newSTPDF(orientation string, stamp time.Time, footer float64) *stPDF {
	return newSTPDFSize(orientation, "A4", stamp, footer)
}

// newSTPDFSize: wie newSTPDF mit wählbarem Papierformat („A4“, „A3“).
func newSTPDFSize(orientation, size string, stamp time.Time, footer float64) *stPDF {
	p := fpdf.New(orientation, "mm", size, "")
	p.SetCatalogSort(true)
	p.SetCreationDate(stamp)
	p.SetModificationDate(stamp)
	p.SetProducer("PDH", true)
	p.AddUTF8FontFromBytes(stFont, "", slices.Clone(goregular.TTF)) // fpdf verändert die Daten
	p.AddUTF8FontFromBytes(stFont, "B", slices.Clone(gobold.TTF))
	p.SetMargins(stMargin, stMargin, stMargin)
	p.SetAutoPageBreak(false, 0) // Umbruch selbst, damit Kopfzeilen der Tabelle wiederkommen
	p.AliasNbPages("{nb}")
	w, h := p.GetPageSize()
	return &stPDF{Fpdf: p, w: w - 2*stMargin, h: h, bottom: h - footer - 4}
}

func (p *stPDF) font(style string, size float64) { p.SetFont(stFont, style, size) }

// lines: Text auf die Breite umbrechen (im gewählten Schriftschnitt).
func (p *stPDF) lines(text string, width float64) []string {
	var out []string
	for _, para := range strings.Split(text, "\n") {
		cur := ""
		for _, word := range strings.Fields(stPDFText(para)) {
			next := strings.TrimSpace(cur + " " + word)
			if p.GetStringWidth(next) <= width-2 {
				cur = next
				continue
			}
			if cur != "" {
				out = append(out, cur)
			}
			for p.GetStringWidth(word) > width-2 && len([]rune(word)) > 1 { // überlanges Wort
				r := []rune(word)
				n := len(r) - 1
				for n > 1 && p.GetStringWidth(string(r[:n])) > width-2 {
					n--
				}
				out = append(out, string(r[:n]))
				word = string(r[n:])
			}
			cur = word
		}
		out = append(out, cur)
	}
	return out
}

// para: Absatz über die ganze Breite.
func (p *stPDF) para(text string, style string, size, lh float64) {
	p.font(style, size)
	for _, l := range p.lines(text, p.w) {
		p.need(lh, nil)
		p.SetX(stMargin)
		p.CellFormat(p.w, lh, l, "", 1, "L", false, 0, "")
	}
}

// need: neue Seite, wenn height nicht mehr passt; again zeichnet z. B. den Tabellenkopf erneut.
func (p *stPDF) need(height float64, again func()) {
	if p.GetY()+height <= p.bottom {
		return
	}
	p.AddPage()
	if again != nil {
		again()
	}
}

type stColumn struct {
	Title string
	W     float64
	Right bool
}

func (p *stPDF) tableHead(cols []stColumn) {
	p.font("B", 8)
	p.SetFillColor(238, 241, 245)
	p.SetDrawColor(150, 150, 150)
	p.SetX(stMargin)
	for _, c := range cols {
		align := "L"
		if c.Right {
			align = "R"
		}
		p.CellFormat(c.W, 6.5, c.Title, "1", 0, align, true, 0, "")
	}
	p.Ln(-1)
}

// row: Tabellenzeile; jede Zelle darf umbrechen, die Höhe richtet sich nach der längsten.
// note: kleine Zeile darunter über die ganze Breite ("" = keine). minH: Mindesthöhe. Passt die
// note auf keine Seite, läuft sie auf den folgenden weiter.
func (p *stPDF) row(cols []stColumn, cells []string, note string, minH float64, again func()) {
	p.font("", 8.5)
	split := make([][]string, len(cols))
	n := 1
	for i, c := range cols {
		split[i] = p.lines(cells[i], c.W)
		n = max(n, len(split[i]))
	}
	height := max(float64(n)*stLine+1.6, minH)
	var notes []string
	noteH := 0.0
	if note != "" {
		p.font("", 7.5)
		notes = p.lines(note, p.w)
		noteH = float64(len(notes))*3.8 + 1
	}
	if noteH <= p.bottom/2 {
		p.need(height+noteH, again) // zusammenhalten
	} else {
		p.need(height+10, again)
	}
	x, y := stMargin, p.GetY()
	p.SetDrawColor(180, 180, 180)
	p.font("", 8.5)
	for i, c := range cols {
		p.Rect(x, y, c.W, height, "D")
		align := "L"
		if c.Right {
			align = "R"
		}
		for j, l := range split[i] {
			p.SetXY(x, y+0.8+float64(j)*stLine)
			p.CellFormat(c.W, stLine, l, "", 0, align, false, 0, "")
		}
		x += c.W
	}
	y += height
	for len(notes) > 0 {
		room := int((p.bottom - y - 1) / 3.8)
		if room < 1 {
			p.AddPage()
			if again != nil {
				again()
			}
			y = p.GetY()
			room = max(1, int((p.bottom-y-1)/3.8))
		}
		part := notes[:min(room, len(notes))]
		notes = notes[len(part):]
		h := float64(len(part))*3.8 + 1
		p.SetDrawColor(180, 180, 180)
		p.Rect(stMargin, y, p.w, h, "D")
		p.font("", 7.5)
		p.SetTextColor(90, 90, 90)
		for j, l := range part {
			p.SetXY(stMargin, y+0.5+float64(j)*3.8)
			p.CellFormat(p.w, 3.8, l, "", 0, "L", false, 0, "")
		}
		p.SetTextColor(20, 20, 20)
		y += h
	}
	p.SetXY(stMargin, y)
}

// group: Zwischenzeile je Lagerort.
func (p *stPDF) group(title string, again func()) {
	p.font("B", 9)
	lines := p.lines(title, p.w)
	p.need(float64(len(lines))*5+1+14, again) // nie allein am Seitenende
	p.SetFillColor(250, 246, 232)
	p.SetDrawColor(180, 180, 180)
	p.font("B", 9)
	y := p.GetY()
	p.Rect(stMargin, y, p.w, float64(len(lines))*5.5, "FD")
	for i, l := range lines {
		p.SetXY(stMargin, y+float64(i)*5.5)
		p.CellFormat(p.w, 5.5, l, "", 1, "L", false, 0, "")
	}
}

// head: Kopf jeder Seite (Logo, Titel, Firma); watermark quer über die Seite.
func (p *stPDF) head(d *stDocument, title, watermark string) {
	p.SetHeaderFunc(func() {
		logoH := 0.0
		if d.Logo != "" {
			if w, h := imageSize(d.Logo); h > 0 {
				hmm := 12.0
				wmm := float64(w) * hmm / float64(h)
				if wmm > 45 {
					wmm, hmm = 45, 45*float64(h)/float64(w)
				}
				if pdfImage(p.Fpdf, d.Logo, stMargin, stMargin, wmm, hmm) {
					logoH = hmm
				}
			}
		}
		if watermark != "" {
			p.TransformBegin()
			p.TransformRotate(35, p.w/2+stMargin, p.h/2)
			p.SetAlpha(0.13, "Normal")
			p.font("B", 90)
			p.SetTextColor(120, 30, 30)
			p.Text(p.w/2+stMargin-p.GetStringWidth(watermark)/2, p.h/2+10, watermark)
			p.SetAlpha(1, "Normal")
			p.TransformEnd()
		}
		p.SetTextColor(20, 20, 20)
		p.font("B", 14)
		p.SetXY(stMargin, stMargin)
		p.CellFormat(p.w, 7, stPDFText(title+" "+d.Number), "", 1, "R", false, 0, "")
		p.font("", 8.5)
		p.SetTextColor(90, 90, 90)
		for _, l := range []string{d.Company.Name, d.Company.Address} {
			if l != "" {
				p.CellFormat(p.w, 4, stPDFText(l), "", 1, "R", false, 0, "")
			}
		}
		y := max(p.GetY()+1, stMargin+logoH+2, stMargin+14)
		p.SetDrawColor(200, 200, 200)
		p.Line(stMargin, y, stMargin+p.w, y)
		p.SetXY(stMargin, y+3)
		p.SetTextColor(20, 20, 20)
	})
}

// facts: Eckdaten als Paare.
func (p *stPDF) facts(rows [][2]string) {
	for _, kv := range rows {
		if strings.TrimSpace(kv[1]) == "" {
			continue
		}
		p.font("B", 9)
		lines := p.lines(kv[1], p.w-42)
		p.need(float64(len(lines))*5, nil)
		y := p.GetY()
		p.font("", 9)
		p.SetTextColor(100, 100, 100)
		p.SetXY(stMargin, y)
		p.CellFormat(42, 5, kv[0], "", 0, "L", false, 0, "")
		p.SetTextColor(20, 20, 20)
		p.font("B", 9)
		for i, l := range lines {
			p.SetXY(stMargin+42, y+float64(i)*5)
			p.CellFormat(p.w-42, 5, l, "", 0, "L", false, 0, "")
		}
		p.SetXY(stMargin, y+float64(len(lines))*5)
	}
}

func (p *stPDF) section(title string) {
	p.need(20, nil)
	p.Ln(3)
	p.font("B", 10.5)
	p.SetDrawColor(180, 180, 180)
	p.SetX(stMargin)
	p.CellFormat(p.w, 6, title, "B", 1, "L", false, 0, "")
	p.Ln(1.5)
}

// signature: Unterschriftszeile mit Datum für eine Person.
func (p *stPDF) signature(label string) {
	p.need(16, nil)
	y := p.GetY() + 10
	p.SetDrawColor(120, 120, 120)
	p.Line(stMargin, y, stMargin+45, y)
	p.Line(stMargin+55, y, stMargin+135, y)
	p.font("", 8)
	p.SetTextColor(90, 90, 90)
	p.SetXY(stMargin, y+0.5)
	p.CellFormat(45, 4, "Datum", "", 0, "L", false, 0, "")
	p.SetXY(stMargin+55, y+0.5)
	p.CellFormat(p.w-55, 4, stPDFText("Unterschrift "+label), "", 0, "L", false, 0, "")
	p.SetTextColor(20, 20, 20)
	p.SetXY(stMargin, y+5)
}

func (p *stPDF) bytes() ([]byte, error) {
	var buf bytes.Buffer
	if err := p.Output(&buf); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// ── Zahlen ───────────────────────────────────────────────────

func stTime(t time.Time) string { return t.In(workLocation).Format(stocktakeTime) }

func stByAt(by string, at *time.Time) string {
	var p []string
	if by != "" {
		p = append(p, by)
	}
	if at != nil {
		p = append(p, stTime(*at))
	}
	if len(p) == 0 {
		return "unbekannt"
	}
	return strings.Join(p, ", ")
}

func stMoney(v float64) string { return formatMoney(math.Round(v*100)/100) + " €" }

// stPrice: Stückpreis mit zwei bis vier Nachkommastellen.
func stPrice(v float64) string {
	s := fmt.Sprintf("%.4f", v)
	for i := 0; i < 2 && strings.HasSuffix(s, "0"); i++ {
		s = strings.TrimSuffix(s, "0")
	}
	return strings.Replace(s, ".", ",", 1) + " €"
}

func stSigned(v float64, f func(float64) string) string {
	switch v = math.Round(v*1000) / 1000; {
	case v > 0:
		return "+" + f(v)
	case v < 0:
		return "−" + f(-v)
	}
	return f(0)
}

// stTotals: Summen über Zeilen mit Teil und Menge.
type stTotals struct {
	Positions, Differences, NoPrice int
	Value, Diff                     float64
}

func (t *stTotals) add(r stDocRow) {
	if !r.HasPart || r.Counted == nil {
		return
	}
	t.Positions++
	diff := math.Round((*r.Counted-r.Expected)*1000) / 1000
	if diff != 0 {
		t.Differences++
	}
	if r.Price == nil {
		t.NoPrice++
		return
	}
	t.Value += math.Round(*r.Counted**r.Price*100) / 100
	t.Diff += math.Round(diff**r.Price*100) / 100
}

func (t stTotals) text(title string) string {
	s := fmt.Sprintf("%s: %d Position(en), %d mit Differenz · Wert Ist %s · Wert der Differenzen %s",
		title, t.Positions, t.Differences, stMoney(t.Value), stSigned(t.Diff, stMoney))
	if t.NoPrice > 0 {
		s += fmt.Sprintf(" · %d ohne Preis (nicht in den Werten)", t.NoPrice)
	}
	return s
}

func stPartName(number, name string, hasPart bool) string {
	if !hasPart {
		return "(leerer Platz)"
	}
	return strings.TrimSpace(number + " " + name)
}

// ── Zählliste ────────────────────────────────────────────────

// renderStocktakeCountList: Blätter zum Zählen (A4 hoch), wahlweise ohne Soll; jedes Blatt hat
// ein Feld für Name, Datum und Unterschrift.
func renderStocktakeCountList(d *stDocument, withExpected bool) ([]byte, error) {
	const footer = 22.0
	p := newSTPDF("P", d.CreatedAt, footer)
	p.head(d, "Zählliste", "")
	p.SetFooterFunc(func() {
		y := p.h - footer
		p.SetDrawColor(120, 120, 120)
		p.font("", 8.5)
		p.SetTextColor(40, 40, 40)
		x := stMargin
		for _, f := range []struct {
			label string
			w     float64
		}{{"Gezählt von", 76}, {"Datum", 38}, {"Unterschrift", 72}} {
			p.SetXY(x, y+3)
			p.CellFormat(p.GetStringWidth(f.label)+2, 5, f.label, "", 0, "L", false, 0, "")
			p.Line(p.GetX(), y+8, x+f.w-3, y+8)
			x += f.w
		}
		p.SetXY(stMargin, p.h-10)
		p.font("", 8)
		p.SetTextColor(110, 110, 110)
		p.CellFormat(p.w, 4, fmt.Sprintf("%s · Blatt %d von {nb}", d.Number, p.PageNo()), "", 0, "R", false, 0, "")
	})
	p.AddPage()
	p.facts([][2]string{{"Bereich", d.Place}, {"Geschäftsjahr", d.FiscalYear}, {"Angelegt", stByAt(d.CreatedBy, &d.CreatedAt)}})
	p.Ln(1)
	p.para("Reservierte Teile nicht mitzählen – sie sind schon abgebucht. 0 eintragen, wenn nichts da ist.", "", 8.5, 4.4)
	p.Ln(2)
	cols := []stColumn{{"Teil", 79, false}, {"Einheit", 17, false}, {"Soll", 18, true}, {"Gezählte Menge", 34, false}, {"Bemerkung", 38, false}}
	if !withExpected {
		cols = []stColumn{{"Teil", 89, false}, {"Einheit", 17, false}, {"Gezählte Menge", 34, false}, {"Bemerkung", 46, false}}
	}
	head := func() { p.tableHead(cols) }
	head()
	path := "\x00"
	for _, r := range d.Rows {
		if r.Path != path {
			path = r.Path
			p.group(path, head)
		}
		name := stPartName(r.Number, r.Name, r.HasPart)
		if r.Reserved > 0 {
			name += " (reserviert: " + formatQty(r.Reserved) + " – nicht mitzählen)"
		}
		cells := []string{name, r.Unit}
		if withExpected {
			cells = append(cells, formatQty(r.Expected))
		}
		p.row(cols, append(cells, "", ""), "", 8.5, head)
	}
	return p.bytes()
}

// ── Protokoll ────────────────────────────────────────────────

func stFooter(p *stPDF, d *stDocument, sum string) {
	p.SetFooterFunc(func() {
		p.SetXY(stMargin, p.h-10)
		p.font("", 7.5)
		p.SetTextColor(110, 110, 110)
		left := d.Legal
		if left == "" {
			left = d.Company.Name
		}
		short := sum
		if len(short) > 16 {
			short = short[:16] + "…"
		}
		if l := p.lines(left, p.w-95); len(l) > 0 {
			p.CellFormat(p.w-95, 4, l[0], "", 0, "L", false, 0, "")
		}
		p.SetXY(stMargin+p.w-95, p.h-10)
		p.CellFormat(95, 4, fmt.Sprintf("%s · Prüfsumme %s · Seite %d von {nb}", d.Number, short, p.PageNo()), "", 0, "R", false, 0, "")
	})
}

// renderStocktakeProtocol: Protokoll (A4 quer). draft = offene Inventur (Wasserzeichen „Entwurf“,
// Preise vorläufig).
func renderStocktakeProtocol(d *stDocument) ([]byte, error) {
	draft, cancelled := d.Status == "open", d.Status == "cancelled"
	stamp := d.CreatedAt
	if d.ClosedAt != nil {
		stamp = *d.ClosedAt
	}
	p := newSTPDF("L", stamp, 14)
	mark := ""
	if draft {
		mark = "Entwurf"
	}
	sum := d.hash()
	p.head(d, "Inventurprotokoll", mark)
	stFooter(p, d, sum)
	p.AddPage()

	if d.Late != nil {
		p.para("Nachträglich erstellt am "+stTime(*d.Late)+" für eine Inventur von vor der Festschreibung: Wert, Bestätigung der Zählenden und frühere Zählungen sind unbekannt.", "B", 9, 4.8)
		p.Ln(1)
	}
	state := map[string]string{"open": "offen – noch nicht gebucht", "booked": "gebucht", "cancelled": "abgebrochen – nichts gebucht"}[d.Status]
	var days []string
	for _, r := range d.Rows {
		for _, e := range r.Entries {
			if day := e.At.In(workLocation).Format("02.01.2006"); !slices.Contains(days, day) {
				days = append(days, day)
			}
		}
	}
	slices.SortFunc(days, func(a, b string) int {
		x, _ := time.Parse("02.01.2006", a)
		y, _ := time.Parse("02.01.2006", b)
		return x.Compare(y)
	})
	facts := [][2]string{
		{"Bereich", d.Place},
		{"Geschäftsjahr", d.FiscalYear},
		{"Stand", state},
		{"Angelegt", stByAt(d.CreatedBy, &d.CreatedAt)},
		{"Zähltage", strings.Join(days, ", ")},
	}
	switch {
	case cancelled:
		facts = append(facts, [2]string{"Abgebrochen", stByAt(d.ClosedBy, d.ClosedAt)}, [2]string{"Grund des Abbruchs", d.CancelReason})
	case !draft:
		facts = append(facts, [2]string{"Gebucht", stByAt(d.ClosedBy, d.ClosedAt)})
	}
	p.facts(facts)
	if d.ExceptionReason != "" {
		p.Ln(2)
		p.SetTextColor(160, 30, 30)
		p.para("Unterschrift fehlt: Gebucht ohne Bestätigung von "+strings.Join(d.ExceptionMissing, ", ")+
			". Grund ("+d.ExceptionBy+"): "+d.ExceptionReason, "B", 10, 5)
		p.SetTextColor(20, 20, 20)
	}

	p.section("Positionen")
	switch {
	case draft:
		p.para("Preise vorläufig (Stammpreis heute); festgeschrieben werden sie beim Buchen.", "", 8, 4.2)
	case cancelled:
		p.para("Preise werden erst beim Buchen festgeschrieben – ein abgebrochener Vorgang hat keine Werte.", "", 8, 4.2)
	}
	cols := []stColumn{{"Teil", 72, false}, {"Einheit", 16, false}, {"Soll", 16, true}, {"Ist", 22, true}, {"Differenz", 18, true},
		{"Stückpreis", 24, true}, {"Wert Ist", 25, true}, {"Wert Differenz", 26, true}, {"Gezählt von, am", 54, false}}
	head := func() { p.tableHead(cols) }
	head()
	var total, group stTotals
	path, n := "\x00", 0
	closeGroup := func() {
		if n > 0 && group.Positions > 0 && !cancelled {
			p.need(6, head)
			p.font("B", 8)
			p.SetX(stMargin)
			p.CellFormat(p.w, 5.5, stPDFText(group.text("Summe Lagerort")), "1", 1, "R", false, 0, "")
		}
		group = stTotals{}
	}
	for _, r := range d.Rows {
		if r.Path != path {
			closeGroup()
			path = r.Path
			p.group(path, head)
		}
		n++
		total.add(r)
		group.add(r)
		cells := []string{stPartName(r.Number, r.Name, r.HasPart), r.Unit, formatQty(r.Expected), "nicht gezählt", "", "", "", "", ""}
		if r.Counted != nil {
			diff := *r.Counted - r.Expected
			cells[3], cells[4] = formatQty(*r.Counted), stSigned(diff, formatQty)
			switch {
			case !r.HasPart || cancelled:
			case r.Price != nil:
				cells[5] = stPrice(*r.Price)
				cells[6] = stMoney(*r.Counted * *r.Price)
				cells[7] = stSigned(math.Round(diff**r.Price*100)/100, stMoney)
			case r.PriceKnown || draft:
				cells[5] = "ohne Preis"
			default:
				cells[5] = "unbekannt"
			}
		}
		var history []string
		if last := len(r.Entries) - 1; last >= 0 {
			e := r.Entries[last]
			cells[8] = stByAt(e.By, &e.At)
			if e.Legacy {
				cells[8] += " (übernommen)"
			}
			if last > 0 {
				for i, x := range r.Entries {
					s := formatQty(x.Qty) + " – " + stByAt(x.By, &x.At)
					if i > 0 && x.Qty != r.Entries[i-1].Qty {
						s += " (abweichende Nachzählung)"
					}
					history = append(history, s)
				}
			}
		}
		note := ""
		if len(history) > 0 {
			note = "Zählungen: " + strings.Join(history, " · ")
		}
		p.row(cols, cells, note, 0, head)
	}
	closeGroup()
	if !cancelled {
		p.Ln(2)
		p.para(total.text("Gesamt"), "B", 9.5, 5)
	}

	p.section("Zählende und Bestätigung")
	if d.ConfirmVersion != "" {
		p.para("Wortlaut der elektronischen Bestätigung (Fassung "+d.ConfirmVersion+"): „"+stocktakeConfirmationText+"“", "", 8.5, 4.4)
	}
	for _, c := range d.Counters {
		s := c.Name + " – "
		if c.Confirmed {
			s += "bestätigt am " + stByAt("", c.ConfirmedAt)
		} else {
			s += "nicht bestätigt (Unterschrift fehlt)"
		}
		p.para(s, "", 9, 4.8)
	}
	if len(d.Counters) == 0 {
		p.para("Keine namentlich Zählenden.", "", 9, 4.8)
	}
	if d.Unnamed {
		p.para("Übernommene Zählungen und Zählungen ohne Namen sind von der Bestätigung ausgenommen.", "", 8.5, 4.4)
	}

	p.section("Unterschriften")
	for _, c := range d.Counters {
		p.signature(c.Name + " (gezählt)")
	}
	if len(d.Counters) == 0 {
		p.signature("der Zählenden")
	}
	if !draft {
		who := d.ClosedBy
		if cancelled {
			p.signature(strings.TrimSpace(who + " (abgebrochen)"))
		} else {
			p.signature(strings.TrimSpace(who + " (gebucht)"))
		}
	}
	p.Ln(3)
	p.para("Prüfsumme der Protokolldaten (SHA-256): "+sum, "", 8, 4.2)
	return p.bytes()
}

// renderStocktakeReversal: Storno-Nachtrag (A4 quer); das Protokoll bleibt unverändert.
func renderStocktakeReversal(d *stDocument) ([]byte, error) {
	stamp := d.CreatedAt
	if d.ReversedAt != nil {
		stamp = *d.ReversedAt
	}
	p := newSTPDF("L", stamp, 14)
	sum := d.hash()
	p.head(d, "Storno-Nachtrag zur Inventur", "")
	stFooter(p, d, sum)
	p.AddPage()
	p.facts([][2]string{
		{"Bereich", d.Place},
		{"Geschäftsjahr", d.FiscalYear},
		{"Gebucht", stByAt(d.ClosedBy, d.ClosedAt)},
		{"Storniert", stByAt(d.ReversedBy, d.ReversedAt)},
		{"Grund des Stornos", d.ReversedReason},
		{"Zum Protokoll", d.Original},
	})
	p.section("Gegenbuchungen")
	cols := []stColumn{{"Teil", 90, false}, {"Lagerort", 85, false}, {"Einheit", 17, false}, {"Menge", 19, true}, {"Stückpreis", 30, true}, {"Wertänderung", 32, true}}
	head := func() { p.tableHead(cols) }
	head()
	total, noPrice := 0.0, 0
	for _, s := range d.Storno {
		price, value := "ohne Preis", ""
		if s.Price != nil && s.Value != nil {
			price, value = stPrice(*s.Price), stSigned(*s.Value, stMoney)
			total += *s.Value
		} else {
			noPrice++
		}
		p.row(cols, []string{strings.TrimSpace(s.Number + " " + s.Name), s.Path, s.Unit, stSigned(s.Qty, formatQty), price, value}, "", 0, head)
	}
	if len(d.Storno) == 0 {
		p.para("Die Inventur hatte keine Abweichungen – es war nichts gegenzubuchen.", "", 9, 5)
	}
	text := fmt.Sprintf("Gesamt: %d Gegenbuchung(en) · Wertänderung %s", len(d.Storno), stSigned(total, stMoney))
	if noPrice > 0 {
		text += fmt.Sprintf(" · %d ohne Preis (nicht im Wert)", noPrice)
	}
	p.Ln(2)
	p.para(text, "B", 9.5, 5)
	p.section("Unterschrift")
	p.signature(strings.TrimSpace(d.ReversedBy + " (storniert)"))
	p.Ln(3)
	p.para("Prüfsumme der Nachtragsdaten (SHA-256): "+sum, "", 8, 4.2)
	return p.bytes()
}
