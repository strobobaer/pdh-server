package protocol

import (
	"bytes"
	"sort"
	"strconv"
	"strings"
	"time"

	"pdh/internal/core/office"

	"github.com/go-pdf/fpdf"
	"golang.org/x/image/font/sfnt"
)

// Stamp: Nummer und Stand, die beim Drucken aufgebracht werden.
type Stamp struct {
	Number       string
	Version      int
	Draft        bool
	ReleasedBy   string
	ReleasedAt   time.Time
	SelfReleased bool
	Partial      bool      // „Auszug“: nicht alle Zeiten des Zeitraums waren sichtbar
	Doc          *DocStamp // Angaben des Dokuments (Kopf, Historie); nil = Protokoll wie bisher
	AsOf         time.Time // Word/Excel von Festgeschriebenem: {today} ist dieser Tag; leer = heute
}

func stampLines(s Stamp) (number, release string) {
	number = s.Number
	if s.Version > 1 {
		number += " · Fassung " + strconv.Itoa(s.Version)
	}
	if s.Partial {
		number += " · Auszug"
	}
	number = strings.TrimPrefix(number, " · ")
	if s.Draft {
		return number, "Entwurf – noch nicht freigegeben"
	}
	if s.ReleasedAt.IsZero() {
		return number, ""
	}
	release = "Freigegeben von " + s.ReleasedBy + " am " + s.ReleasedAt.In(time.Local).Format("02.01.2006, 15:04") + " Uhr"
	if s.SelfReleased {
		release += " · selbst freigegeben"
	}
	return number, release
}

const (
	font       = "go"
	pageHeight = 297.0
	// Obergrenze je Textfeld: schützt vor tausendseitigen PDFs durch Fehleingaben.
	maxText = 20000
	rowPad  = 1.0
	photoH  = 32.0
)

// clean ersetzt Zeichen, die die eingebaute Schrift nicht hat (fpdf stürzt sonst ab), und kürzt.
func clean(s string) string { return cleanFor(goFace().glyphs, s) }

// glyphAlt: ähnliche Zeichen, wenn eine Schrift eines nicht hat (z. B. rumänisch ș als ş).
var glyphAlt = map[rune]rune{'ș': 'ş', 'ț': 'ţ', 'Ș': 'Ş', 'Ț': 'Ţ', '→': '>', '✓': 'x', '⌀': 'Ø'}

func cleanFor(f *sfnt.Font, s string) string {
	var buf sfnt.Buffer
	has := func(r rune) bool {
		if r > 0xFFFF {
			return false
		}
		i, err := f.GlyphIndex(&buf, r)
		return err == nil && i != 0
	}
	n := 0
	return strings.Map(func(r rune) rune {
		n++
		if n > maxText {
			return -1
		}
		switch r {
		case '\n':
			return r
		case '\t':
			return ' '
		case '\r':
			return -1
		case '⌀', '✓': // immer gleich, unabhängig von der Schrift
			return glyphAlt[r]
		}
		if has(r) {
			return r
		}
		if a, ok := glyphAlt[r]; ok && has(a) {
			return a
		}
		return '?'
	}, s)
}

type renderer struct {
	pdf     *fpdf.Fpdf
	t       Template
	d       Data
	s       Stamp
	fields  map[string]string
	top     float64 // Beginn des Inhalts
	bottom  float64 // Ende des Inhalts
	left    float64
	y       float64
	footerY float64
	pageH   float64
	trace   func(page int, x, y float64, text string)
	images  map[string]*office.Image // Word/Excel: schon geladene Bilder (loadImage)
	faces   map[string]*face         // geladene Schriften je Schlüssel (fonts.go)
	face    *face                    // gerade gewählte Schrift
	slant   bool                     // Kursiv durch Schrägstellen
}

// Render baut das PDF (A4 hoch) aus Vorlage, Daten und Stempel.
func Render(t Template, d Data, s Stamp) ([]byte, error) {
	return RenderWith(t, d, s, RenderOptions{})
}

// RenderWith wie Render, mit festen Optionen.
func RenderWith(t Template, d Data, s Stamp, o RenderOptions) ([]byte, error) {
	if t.Margin <= 0 {
		t.Margin = 15
	}
	orient, pageH := "P", pageHeight
	if t.Landscape {
		orient, pageH = "L", 210.0
	}
	pdf := fpdf.New(orient, "mm", "A4", "")
	addFace(pdf, goFace())
	pdf.SetAutoPageBreak(false, 0)
	pdf.SetCellMargin(0)
	pdf.AliasNbPages("{nb}")
	if !o.CreationDate.IsZero() {
		pdf.SetCreationDate(o.CreationDate)
	}
	r := &renderer{pdf: pdf, t: t, d: d, s: s, pageH: pageH, trace: o.trace}
	r.geometry()
	r.fields = make(map[string]string, len(d.Fields)+4)
	for k, v := range d.Fields {
		r.fields[k] = v
	}
	r.fields["number_line"], r.fields["release_line"] = stampLines(s)
	r.docFields()
	r.newPage()
	r.body()
	for _, ps := range r.printed(t.More) {
		r.usePage(ps)
		r.newPage()
		r.body()
	}
	if err := pdf.Error(); err != nil {
		return nil, err
	}
	var out bytes.Buffer
	if err := pdf.Output(&out); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func (r *renderer) newPage() {
	r.pdf.AddPage()
	if r.s.Draft {
		r.watermark()
	}
	r.fields["page"], r.fields["pages"] = strconv.Itoa(r.pdf.PageNo()), "{nb}"
	body := r.left
	if r.t.HeadMargin > 0 {
		r.left = r.t.HeadMargin
	}
	for _, e := range r.t.Header {
		r.fixed(e, 12)
	}
	r.left = body
	if r.t.FootMargin > 0 {
		r.left = r.t.FootMargin
	}
	for _, e := range r.t.Footer {
		r.fixed(e, r.footerY)
	}
	r.left = body
	r.y = r.top
}

func (r *renderer) watermark() {
	r.setFont("", "B", 90)
	r.pdf.SetTextColor(226, 226, 226)
	r.pdf.TransformBegin()
	cx, cy := 105.0, 148.0
	if r.t.Landscape {
		cx, cy = 148, 105
	}
	r.pdf.TransformRotate(45, cx, cy)
	w := r.pdf.GetStringWidth("Entwurf")
	r.pdf.Text(cx-w/2, cy+10, "Entwurf")
	r.pdf.TransformEnd()
	r.pdf.SetTextColor(20, 20, 20)
}

// expand setzt {Platzhalter} ein; unbekannte bleiben leer.
func (r *renderer) expand(s string) string {
	if !strings.Contains(s, "{") {
		return s
	}
	var b strings.Builder
	for {
		i := strings.IndexByte(s, '{')
		if i < 0 {
			break
		}
		j := strings.IndexByte(s[i:], '}')
		if j < 0 {
			break
		}
		b.WriteString(s[:i])
		key := s[i+1 : i+j]
		if key == "pages" {
			b.WriteString("{nb}")
		} else {
			b.WriteString(r.fields[key])
		}
		s = s[i+j+1:]
	}
	b.WriteString(s)
	return b.String()
}

func (r *renderer) setStyle(st Style, bold bool) float64 {
	size := st.Size
	if size == 0 {
		size = 9.5
	}
	mode := ""
	switch {
	case st.Bold || bold:
		mode = "B"
	case st.Italic:
		mode = "I"
	}
	r.setFont(st.Font, mode, size)
	g := st.Gray
	if g == 0 {
		g = 20
	}
	r.pdf.SetTextColor(g, g, g)
	return size * 0.48 // Zeilenhöhe in mm
}

// wrap bricht Text auf die Breite um; überlange Wörter werden getrennt.
func (r *renderer) wrap(text string, width float64) []string {
	if width < 4 {
		width = 4
	}
	var out []string
	for _, para := range strings.Split(r.clean(text), "\n") {
		line, lineW := "", 0.0
		space := r.pdf.GetStringWidth(" ")
		for _, word := range strings.Fields(para) {
			w := r.pdf.GetStringWidth(word)
			if line != "" && lineW+space+w <= width {
				line, lineW = line+" "+word, lineW+space+w
				continue
			}
			if line != "" {
				out = append(out, line)
				line, lineW = "", 0
			}
			for w > width {
				cut, cw := 0, 0.0
				for i, c := range word {
					x := r.pdf.GetStringWidth(string(c))
					if cw+x > width && i > 0 {
						break
					}
					cw, cut = cw+x, i+len(string(c))
				}
				out = append(out, word[:cut])
				word = word[cut:]
				w = r.pdf.GetStringWidth(word)
			}
			line, lineW = word, w
		}
		out = append(out, line)
	}
	return out
}

func (r *renderer) cell(x, y, w, h float64, text, align string) {
	if align == "" {
		align = "L"
	}
	if r.trace != nil && text != "" {
		r.trace(r.pdf.PageNo(), x, y, text)
	}
	r.pdf.SetXY(x, y)
	if r.slant && text != "" {
		r.pdf.TransformBegin()
		r.pdf.TransformSkewX(12, x, y+h*0.75)
		defer r.pdf.TransformEnd()
	}
	r.pdf.CellFormat(w, h, text, "", 0, align, false, 0, "")
}

func (r *renderer) lines(x, y, w, lh float64, lines []string, align string) {
	for i, l := range lines {
		r.cell(x, y+float64(i)*lh, w, lh, l, align)
	}
}

func (r *renderer) hline(x, y, w float64, gray int) {
	r.pdf.SetDrawColor(gray, gray, gray)
	r.pdf.Line(x, y, x+w, y)
}

// image bettet ein Bild in den Rahmen ein; fehlende oder beschädigte werden übersprungen.
func (r *renderer) image(path string, x, y, maxW, maxH float64) (w float64) {
	if path == "" {
		return 0
	}
	defer func() {
		if recover() != nil {
			w = 0
		}
		if r.pdf.Error() != nil {
			r.pdf.ClearError()
			w = 0
		}
	}()
	info := r.pdf.RegisterImageOptions(path, fpdf.ImageOptions{})
	if r.pdf.Error() != nil || info == nil || info.Height() <= 0 {
		return 0
	}
	w, h := info.Width()*maxH/info.Height(), maxH
	if w > maxW {
		w, h = maxW, info.Height()*maxW/info.Width()
	}
	r.pdf.ImageOptions(path, x, y, w, h, false, fpdf.ImageOptions{}, 0, "")
	return w
}

// fixed zeichnet ein Element von Kopf oder Fuß an seiner Stelle.
func (r *renderer) fixed(e Element, baseY float64) {
	x, y := r.left+e.X, baseY+e.Y
	switch e.Type {
	case ElLine:
		r.hline(x, y, e.W, 200)
	case ElBox:
		r.pdf.SetDrawColor(200, 200, 200)
		r.pdf.Rect(x, y, e.W, e.H, "D")
	case ElImage:
		r.image(r.d.Images[e.Field], x, y, e.W, e.H)
	case ElText:
		text := r.expand(e.Text)
		if strings.TrimSpace(text) == "" {
			return
		}
		lh := r.setStyle(e.Style, false)
		r.lines(x, y, e.W, lh, r.wrap(text, e.W), e.Style.Align)
	case ElDocHeader:
		r.docHeader(e, x, y)
	case ElHistory:
		r.history(e, x, y)
	case ElPageNumber:
		lh := r.setStyle(e.Style, false)
		r.cell(x, y, e.W, lh, "Seite "+r.fields["page"]+" von {nb}", e.Style.Align)
	case ElDate:
		lh := r.setStyle(e.Style, false)
		day := r.fields["today"]
		if r.s.Doc != nil && !r.s.ReleasedAt.IsZero() {
			day = dateText(r.s.ReleasedAt)
		}
		r.cell(x, y, e.W, lh, day, e.Style.Align)
	}
}

// hasContent: ob ein Feld oder eine Tabelle etwas enthält.
func (r *renderer) hasContent(key string) bool {
	return strings.TrimSpace(r.fields[key]) != "" || len(r.d.Tables[key].Rows) > 0
}

func (r *renderer) hidden(e Element) bool {
	if e.When != "" && !r.hasContent(e.When) {
		return true
	}
	if !e.HideEmpty {
		return false
	}
	switch e.Type {
	case ElText:
		return strings.TrimSpace(r.expand(e.Text)) == ""
	case ElField:
		return strings.TrimSpace(r.fields[e.Field]) == ""
	case ElTable:
		return len(r.d.Tables[e.Source].Rows) == 0
	case ElPhotos:
		return len(r.d.Photos[e.Source]) == 0
	case ElRepeat:
		return records(r.d.Tables[e.Source]) == 0
	}
	return false
}

const labelW = 38.0

// height: Platzbedarf ohne Tabellen (die brechen selbst um).
func (r *renderer) height(e Element) float64 {
	switch e.Type {
	case ElText:
		lh := r.setStyle(e.Style, false)
		return max(e.H, float64(len(r.wrap(r.expand(e.Text), e.W)))*lh)
	case ElField:
		lh := r.setStyle(e.Style, true)
		return max(e.H, float64(len(r.wrap(r.fields[e.Field], e.W-labelW)))*lh+1.4)
	case ElPhotos:
		return max(e.H, photoH+2)
	}
	return e.H
}

// body legt die Elemente in Höhenbändern nacheinander ab.
func (r *renderer) body() {
	els := splitRepeats(r.t.Body)
	sort.SliceStable(els, func(i, j int) bool { return els[i].Y < els[j].Y })
	prevDesignBottom := 0.0
	for i := 0; i < len(els); {
		bandY, bandBottom := els[i].Y, els[i].Y+max(els[i].H, 0.1)
		j := i + 1
		for j < len(els) && els[j].Y < bandBottom-0.01 {
			bandBottom = max(bandBottom, els[j].Y+els[j].H)
			j++
		}
		band := els[i:j]
		i = j
		gap := bandY - prevDesignBottom
		prevDesignBottom = bandBottom
		var shown []Element
		need, keep := 0.0, false
		for _, e := range band {
			if r.hidden(e) {
				continue
			}
			shown = append(shown, e)
			keep = keep || e.Style.KeepWithNext
			if e.Type != ElTable && e.Type != ElRepeat {
				need = max(need, e.Y-bandY+r.height(e))
			}
		}
		if len(shown) == 0 {
			continue
		}
		if r.y > r.top {
			r.y += max(gap, 0)
		}
		room := need
		if keep {
			room += 20
		}
		if r.y > r.top && (r.y+room > r.bottom || r.y > r.bottom-6) && (need <= r.bottom-r.top) {
			r.newPage()
		}
		start, end := r.y, r.y+need
		var tables []Element
		for _, e := range shown {
			switch {
			case e.Type == ElTable || e.Type == ElRepeat:
				tables = append(tables, e)
			case e.Type == ElText && start+need > r.bottom:
				end = r.longText(e, start+e.Y-bandY)
			default:
				r.draw(e, start+e.Y-bandY)
			}
		}
		r.y = end
		for _, e := range tables {
			if e.Type == ElRepeat {
				r.repeat(e)
			} else {
				r.table(e)
			}
		}
	}
}

// longText: Text, der höher als eine Seite ist, läuft Zeile für Zeile um.
func (r *renderer) longText(e Element, y float64) float64 {
	lh := r.setStyle(e.Style, false)
	all := r.wrap(r.expand(e.Text), e.W)
	for _, l := range all {
		if y+lh > r.bottom {
			r.newPage()
			y = r.y
			r.setStyle(e.Style, false)
		}
		r.cell(r.left+e.X, y, e.W, lh, l, e.Style.Align)
		y += lh
	}
	return y
}

func (r *renderer) draw(e Element, y float64) {
	x := r.left + e.X
	switch e.Type {
	case ElText:
		lh := r.setStyle(e.Style, false)
		lines := r.wrap(r.expand(e.Text), e.W)
		r.lines(x, y, e.W, lh, lines, e.Style.Align)
		if e.Style.Underline {
			r.hline(x, y+max(e.H, float64(len(lines))*lh), e.W, 60)
		}
	case ElField:
		st := e.Style
		lh := r.setStyle(st, false)
		r.pdf.SetTextColor(100, 100, 100)
		r.cell(x, y, labelW, lh, r.clean(e.Text), "L")
		lh = r.setStyle(st, true)
		r.lines(x+labelW, y, e.W-labelW, lh, r.wrap(r.fields[e.Field], e.W-labelW), "L")
	case ElKPI:
		r.setFont(e.Style.Font, "B", 20)
		r.pdf.SetTextColor(20, 20, 20)
		r.cell(x, y, e.W, 9, r.clean(r.fields[e.Field]), "C")
		r.setFont(e.Style.Font, "", 8)
		r.cell(x, y+9, e.W, 4, r.clean(e.Text), "C")
	case ElPhotos:
		r.photos(r.d.Photos[e.Source], x, y, e.W)
	case ElSignature:
		captions := strings.Split(e.Text, "|")
		w := min(75.0, e.W/float64(len(captions))-4)
		step := 0.0
		if len(captions) > 1 {
			step = (e.W - w) / float64(len(captions)-1)
		}
		lh := r.setStyle(e.Style, false)
		for i, c := range captions {
			cx := x + float64(i)*step
			r.hline(cx, y+e.H-lh-2, w, 150)
			r.lines(cx, y+e.H-lh-1, w, lh, r.wrap(r.expand(c), w)[:1], "L")
		}
	case ElInText, ElInNumber, ElInDate, ElInChoice, ElInCheck, ElInPhoto, ElInSign, ElInRef:
		r.input(e, x, y)
	default:
		r.fixed(e, y-e.Y)
	}
}

// input zeichnet ein Eingabeobjekt eines Ausfüllformulars als leeres Feld mit Beschriftung (Vorschau der Vorlage; die
// Antworten setzt später die Ausfüllseite). Texte der Vorlage werden nur als Text gesetzt.
func (r *renderer) input(e Element, x, y float64) {
	in := e.Input
	if in == nil {
		return
	}
	lh := r.setStyle(Style{Size: 8.5, Bold: true, Font: e.Style.Font}, true)
	r.pdf.SetTextColor(70, 70, 70)
	label := in.Label
	if in.Required {
		label += " *"
	}
	if in.Unit != "" {
		label += " [" + in.Unit + "]"
	}
	r.cell(x, y, e.W, lh, r.clean(label), "L")
	top := y + lh + 0.8
	h := max(e.H-lh-0.8, 5)
	r.pdf.SetDrawColor(150, 150, 150)
	r.setStyle(Style{Size: 8.5, Font: e.Style.Font}, false)
	r.pdf.SetTextColor(120, 120, 120)
	if r.d.Answers != nil {
		r.inputAnswer(e, in, r.d.Answers[in.Key], x, y, top, h, lh)
		return
	}
	switch e.Type {
	case ElInCheck:
		r.pdf.Rect(x, top, 4.5, 4.5, "D")
	case ElInChoice:
		mark := "( ) "
		if in.Multi {
			mark = "[ ] "
		}
		yy := top
		for _, o := range in.Options {
			if yy+lh > y+max(e.H, lh*float64(len(in.Options)+1)+1) {
				break
			}
			r.cell(x, yy, e.W, lh, r.clean(mark+o), "L")
			yy += lh
		}
	case ElInSign:
		r.hline(x, y+e.H-1, min(e.W, 75), 150)
	case ElInPhoto:
		r.pdf.SetDashPattern([]float64{1.5, 1.5}, 0)
		r.pdf.Rect(x, top, e.W, h, "D")
		r.pdf.SetDashPattern([]float64{}, 0)
		r.cell(x+2, top+1.5, e.W-4, lh, "Foto", "L")
	default:
		r.pdf.Rect(x, top, e.W, h, "D")
	}
}

// inputAnswer zeichnet die Antwort in das Feld (Ausfüllformular nach der Abgabe). Alle Texte stammen von Menschen und
// werden nur als Text gesetzt; zu lange Antworten laufen in der Feldhöhe zeilenweise weiter und werden dort gekürzt.
func (r *renderer) inputAnswer(e Element, in *Input, a Answer, x, y, top, h, lh float64) {
	r.pdf.SetTextColor(20, 20, 20)
	r.setStyle(Style{Size: 9.5, Font: e.Style.Font}, false)
	lh = r.setStyle(Style{Size: 9.5, Font: e.Style.Font}, false)
	switch e.Type {
	case ElInCheck:
		r.pdf.Rect(x, top, 4.5, 4.5, "D")
		if a.Checked {
			r.setFont(e.Style.Font, "B", 10)
			r.cell(x, top, 4.5, 4.5, "X", "C")
		}
	case ElInChoice:
		mark, on := "( ) ", "(x) "
		if in.Multi {
			mark, on = "[ ] ", "[x] "
		}
		yy := top
		for _, o := range in.Options {
			m := mark
			for _, c := range a.Chosen {
				if c == o {
					m = on
				}
			}
			if yy+lh > y+max(e.H, lh*float64(len(in.Options)+1)+1) {
				break
			}
			r.cell(x, yy, e.W, lh, r.clean(m+o), "L")
			yy += lh
		}
	case ElInPhoto:
		r.pdf.SetDrawColor(150, 150, 150)
		r.pdf.Rect(x, top, e.W, h, "D")
		r.photos(a.Photos, x+1, top+1, e.W-2)
	case ElInSign:
		w := min(e.W, 75)
		if a.SignImage != "" {
			r.image(a.SignImage, x, y+lh+1, w, max(e.H-2*lh-4, 6))
		}
		r.hline(x, y+e.H-lh-1.5, w, 150)
		r.setStyle(Style{Size: 7.5, Font: e.Style.Font}, false)
		r.pdf.SetTextColor(70, 70, 70)
		capt := strings.TrimSpace(a.SignedBy + " " + a.SignedAt)
		if capt != "" {
			r.cell(x, y+e.H-lh-1, w+20, lh, r.clean(capt), "L")
		}
	default:
		r.pdf.SetDrawColor(150, 150, 150)
		r.pdf.Rect(x, top, e.W, h, "D")
		var lines []string
		for _, part := range strings.Split(a.Text, "\n") {
			lines = append(lines, r.wrap(part, e.W-3)...)
		}
		fit := max(int((h-1)/lh), 1)
		if len(lines) > fit {
			lines = lines[:fit]
			lines[fit-1] += " …"
		}
		r.lines(x+1.5, top+0.8, e.W-3, lh, lines, "L")
	}
}

func (r *renderer) photos(paths []string, x, y, width float64) {
	ix := x
	for _, p := range paths {
		if x+width-ix < 10 {
			return
		}
		if w := r.image(p, ix, y, min(60, x+width-ix), photoH); w > 0 {
			ix += w + 3
		}
	}
}

func (r *renderer) table(e Element) {
	t := r.tableFor(e)
	x := r.left + e.X
	grid := e.Style.Grid
	pad := 0.0
	if grid {
		pad = rowPad
	}
	if len(t.Rows) == 0 {
		lh := r.setStyle(Style{Size: e.Style.Size, Italic: true, Gray: 90, Font: e.Style.Font}, false)
		if t.Empty != "" {
			if r.y+lh > r.bottom {
				r.newPage()
				r.setStyle(Style{Size: e.Style.Size, Italic: true, Gray: 90, Font: e.Style.Font}, false)
			}
			r.cell(x, r.y, e.W, lh, r.clean(t.Empty), "L")
			r.y += lh + 1
		}
		return
	}
	titled := false
	for _, c := range e.Columns {
		titled = titled || c.Title != ""
	}
	head := func() {
		if !grid || !titled {
			return
		}
		lh := r.setStyle(e.Style, true)
		cx := x
		r.pdf.SetFillColor(238, 241, 245)
		r.pdf.SetDrawColor(150, 150, 150)
		for _, c := range e.Columns {
			r.pdf.Rect(cx, r.y, c.W, lh+2*pad+0.5, "FD")
			r.cell(cx+pad, r.y+pad, c.W-2*pad, lh, r.clean(c.Title), c.Align)
			cx += c.W
		}
		r.y += lh + 2*pad + 0.5
	}
	lhBase := r.setStyle(e.Style, false)
	if r.y+3*lhBase+8 > r.bottom {
		r.newPage()
	}
	head()
	breakFor := func(h float64) {
		if r.y+h > r.bottom && h <= r.bottom-r.top-12 {
			r.newPage()
			head()
		}
	}
	for _, row := range t.Rows {
		if row.Group != "" {
			lh := r.setStyle(e.Style, true)
			breakFor(2*lh + 8)
			lh = r.setStyle(e.Style, true)
			r.pdf.SetFillColor(250, 246, 232)
			r.pdf.SetDrawColor(150, 150, 150)
			r.pdf.Rect(x, r.y, e.W, lh+2*rowPad, "FD")
			r.cell(x+rowPad, r.y+rowPad, e.W-2*rowPad, lh, r.clean(row.Group), "L")
			r.y += lh + 2*rowPad
			continue
		}
		lh := r.setStyle(e.Style, row.Sum)
		cells := make([][]string, len(e.Columns))
		n := 1
		for i, c := range e.Columns {
			cells[i] = r.wrap(row.Cells[c.Key], c.W-2*pad)
			n = max(n, len(cells[i]))
		}
		var sub []string
		if row.Sub != "" && len(e.Columns) > 0 {
			sub = r.wrap(row.Sub, e.Columns[0].W-2*pad)
		}
		// Zeilen, die höher als eine Seite wären, laufen in Abschnitten weiter.
		// Der Untertext folgt auf die Zellen und wird wie sie auf Abschnitte verteilt.
		limit := max(int((r.bottom-r.top-20)/lh), 1)
		total := n + len(sub)
		for from := 0; from < total; from += limit {
			part := min(total-from, limit)
			under := sub[max(from-n, 0):max(from+part-n, 0)]
			h := float64(part)*lh + 2*pad
			if !grid {
				h += 1
			}
			breakFor(h)
			lh = r.setStyle(e.Style, row.Sum)
			cx := x
			for i, c := range e.Columns {
				if grid {
					r.pdf.SetDrawColor(150, 150, 150)
					r.pdf.Rect(cx, r.y, c.W, h, "D")
				}
				r.setStyle(e.Style, row.Sum)
				if row.Muted {
					r.pdf.SetTextColor(130, 130, 130)
				}
				if c.Key == "rating" && row.Tone != "" {
					r.setStyle(e.Style, true)
					if row.Tone == "ok" {
						r.pdf.SetTextColor(5, 120, 70)
					} else {
						r.pdf.SetTextColor(190, 30, 30)
					}
				}
				chunk := cells[i][min(from, len(cells[i])):min(from+part, len(cells[i]))]
				r.lines(cx+pad, r.y+pad, c.W-2*pad, lh, chunk, c.Align)
				cx += c.W
			}
			if len(under) > 0 {
				slh := r.setStyle(Style{Size: max(e.Style.Size-1.5, 7), Gray: 110, Font: e.Style.Font}, false)
				r.lines(x+pad, r.y+pad+float64(max(n-from, 0))*lh, e.Columns[0].W-2*pad, slh, under, "L")
			}
			if e.Style.Underline && from+part == total {
				r.hline(x, r.y+h, e.W, 190)
			}
			r.y += h
		}
		if len(row.Photos) > 0 {
			breakFor(photoH + 4)
			r.photos(row.Photos, x+9, r.y+2, e.W-9)
			r.y += photoH + 4
		}
	}
}
