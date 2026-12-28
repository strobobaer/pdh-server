package protocol

import (
	"slices"
	"strings"

	"github.com/go-pdf/fpdf"
	"golang.org/x/image/font/sfnt"
)

// TextPDF schreibt Text mit Ersatzschrift: Was die gewählte Schrift nicht hat (✓, ✗, →), kommt aus der mitgelieferten
// Inter. Jeder Abschnitt wird in seiner eigenen Schrift gemessen. Text ohne solche Zeichen geht unverändert an fpdf.
type TextPDF struct {
	*fpdf.Fpdf
	faces map[string]*face // geladene Schriften je Familienname
	face  *face            // gerade gewählt (nil = keine TrueType-Schrift des PDH)
	mode  string           // "", "B" oder "I"
	known map[glyphKey]bool
}

type glyphKey struct {
	f    *face
	bold bool
	r    rune
}

// NewTextPDF umschließt ein PDF. Schriften mit dem Namen „go“ gelten als die eingebaute.
func NewTextPDF(pdf *fpdf.Fpdf) *TextPDF {
	return &TextPDF{Fpdf: pdf, faces: map[string]*face{font: goFace()}, known: map[glyphKey]bool{}}
}

// add lädt eine Schrift in das PDF. fpdf arbeitet auf den übergebenen Daten, deshalb je PDF eine eigene Kopie.
func (p *TextPDF) add(f *face) {
	italic := f.italic
	if italic == nil {
		italic = f.regular
	}
	p.AddUTF8FontFromBytes(f.family, "", slices.Clone(f.regular))
	p.AddUTF8FontFromBytes(f.family, "B", slices.Clone(f.bold))
	p.AddUTF8FontFromBytes(f.family, "I", slices.Clone(italic))
	p.faces[f.family] = f
}

// SetFont wie fpdf, merkt sich aber die Schrift für die Ersatzzeichen.
func (p *TextPDF) SetFont(family, style string, size float64) {
	p.face, p.mode = p.faces[family], ""
	for _, m := range []string{"I", "B"} {
		if strings.Contains(style, m) {
			p.mode = m
		}
	}
	p.Fpdf.SetFont(family, style, size)
}

// has: hat der gewählte Schnitt (normal oder fett) das Zeichen?
func (p *TextPDF) has(f *face, r rune) bool {
	k := glyphKey{f, p.mode == "B", r}
	v, ok := p.known[k]
	if !ok {
		v = hasGlyph(f.cut(k.bold), r)
		p.known[k] = v
	}
	return v
}

func hasGlyph(f *sfnt.Font, r rune) bool {
	if r > 0xFFFF { // damit kommt fpdf nicht zurecht
		return false
	}
	var buf sfnt.Buffer
	i, err := f.GlyphIndex(&buf, r)
	return err == nil && i != 0
}

type textRun struct {
	text     string
	fallback bool
}

const pagesAlias = "{nb}" // Platzhalter der Seitenzahl; ihn ersetzt fpdf am Ende, er bleibt deshalb zusammen

// runs teilt den Text in Abschnitte je Schrift; nil = alles in der gewählten Schrift.
func (p *TextPDF) runs(s string) []textRun {
	if p.face == nil {
		return nil
	}
	fb := fallbackFace()
	var out []textRun
	start, cur, any, alias := 0, false, false, 0
	for i, r := range s {
		if strings.HasPrefix(s[i:], pagesAlias) {
			alias = i + len(pagesAlias)
		}
		need := i >= alias && p.face != fb && !p.has(p.face, r) && p.has(fb, r)
		if need != cur {
			if i > start {
				out = append(out, textRun{s[start:i], cur})
			}
			start, cur = i, need
		}
		any = any || need
	}
	if !any {
		return nil
	}
	return append(out, textRun{s[start:], cur})
}

// inFont ruft f für jeden Abschnitt mit dessen Schrift auf und stellt danach die gewählte wieder her.
func (p *TextPDF) inFont(rs []textRun, f func(text string)) {
	size, _ := p.GetFontSize()
	main := p.face.family
	for _, r := range rs {
		if r.fallback {
			if fb := fallbackFace(); p.faces[fb.family] == nil {
				p.add(fb)
			}
			p.Fpdf.SetFont(fallbackFace().family, p.mode, size)
		}
		f(r.text)
		if r.fallback {
			p.Fpdf.SetFont(main, p.mode, size)
		}
	}
}

// GetStringWidth: Breite über alle Abschnitte.
func (p *TextPDF) GetStringWidth(s string) float64 {
	rs := p.runs(s)
	if rs == nil {
		return p.Fpdf.GetStringWidth(s)
	}
	w := 0.0
	p.inFont(rs, func(t string) { w += p.Fpdf.GetStringWidth(t) })
	return w
}

// CellFormat: Rahmen und Fläche zuerst, dann die Abschnitte nebeneinander.
func (p *TextPDF) CellFormat(w, h float64, text, border string, ln int, align string, fill bool, link int, linkStr string) {
	rs := p.runs(text)
	if rs == nil {
		p.Fpdf.CellFormat(w, h, text, border, ln, align, fill, link, linkStr)
		return
	}
	if w == 0 {
		pw, _ := p.GetPageSize()
		_, _, right, _ := p.GetMargins()
		w = pw - right - p.GetX()
	}
	p.Fpdf.CellFormat(w, h, "", border, 0, "", fill, 0, "") // kann eine neue Seite beginnen
	x, y := p.GetX()-w, p.GetY()
	margin, tw := p.GetCellMargin(), p.GetStringWidth(text)
	at := x + margin
	switch {
	case strings.Contains(align, "R"):
		at = x + w - margin - tw
	case strings.Contains(align, "C"):
		at = x + (w-tw)/2
	}
	vertical := strings.Map(func(r rune) rune {
		if strings.ContainsRune("TBA", r) {
			return r
		}
		return -1
	}, align)
	p.SetCellMargin(0)
	p.inFont(rs, func(t string) {
		sw := p.Fpdf.GetStringWidth(t)
		p.SetXY(at, y)
		p.Fpdf.CellFormat(sw, h, t, "", 0, "L"+vertical, false, link, linkStr)
		at += sw
	})
	p.SetCellMargin(margin)
	p.SetXY(x, y)
	p.Fpdf.CellFormat(w, h, "", "", ln, "", false, 0, "") // Schreibmarke wie nach einer gewöhnlichen Zelle
}

// glyphAlt: Schreibweise für Zeichen, die weder die Schrift noch die Ersatzschrift hat. Ein Haken bleibt ein Haken – nie
// „x“, das liest sich wie „nicht in Ordnung“.
var glyphAlt = map[rune]string{'✔': "✓", '✘': "✗", '☑': "[✓]", '☐': "[ ]", '☒': "[✗]"}

// printable ersetzt, was sich nicht drucken lässt. has: hat die Schrift oder die Ersatzschrift das Zeichen?
func printable(has func(rune) bool, r rune) string {
	if r == '⌀' {
		return "Ø"
	}
	if has(r) {
		return string(r)
	}
	if a, ok := glyphAlt[r]; ok {
		return a
	}
	return "?"
}

func hasGoOrFallback(r rune) bool { return hasGlyph(goFace().glyphs, r) || hasGlyph(fallbackFace().glyphs, r) }

// PrintableText: Text für die eingebaute Schrift in einem TextPDF (auch außerhalb der Protokolle).
func PrintableText(s string) string {
	var b strings.Builder
	for _, r := range s {
		b.WriteString(printable(hasGoOrFallback, r))
	}
	return b.String()
}

// clean ersetzt Zeichen, die sich mit der gewählten Schrift nicht drucken lassen (fpdf stürzt sonst ab), und kürzt.
func (r *renderer) clean(s string) string {
	has := hasGoOrFallback
	if p := r.pdf; p != nil && p.face != nil {
		has = func(c rune) bool { return p.has(p.face, c) || p.has(fallbackFace(), c) }
	}
	return cleanWith(has, s)
}

func cleanWith(has func(rune) bool, s string) string {
	var b strings.Builder
	n := 0
	for _, r := range s {
		if n++; n > maxText {
			break
		}
		switch r {
		case '\n':
			b.WriteRune(r)
		case '\t':
			b.WriteByte(' ')
		case '\r':
		default:
			b.WriteString(printable(has, r))
		}
	}
	return b.String()
}
