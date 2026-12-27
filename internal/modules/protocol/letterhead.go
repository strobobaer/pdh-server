package protocol

// Firmenweite Kopf- und Fußzeile (0.82.422): Der freigegebene Firmenkopf ersetzt beim Erzeugen eines Ausdrucks Kopf und Fuß
// einer Vorlage, sofern das Dokument nicht „eigener“ oder „ohne“ verlangt. Die Vorlage selbst bleibt unverändert gespeichert.

import (
	"strconv"

	"github.com/go-pdf/fpdf"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/goitalic"
	"golang.org/x/image/font/gofont/goregular"
)

// Wahl je Dokument, getrennt für Kopf und Fuß. Leer = Firmenkopf (Vorgabe, auch für alle Vorlagen von früher).
const (
	FrameCompany = ""
	FrameOwn     = "own"
	FrameNone    = "none"
)

// Letterhead: Kopf und Fuß einer Ausrichtung. Width ist die Inhaltsbreite, für die die Elemente gestaltet sind.
type Letterhead struct {
	Margin, HeaderH, FooterH, Width float64
	Header, Footer                  []Element
}

// WithLetterhead liefert die Vorlage mit dem Firmenkopf nach der Wahl des Dokuments. Ein Dokumentenkopf (ISO) bleibt
// oberhalb erhalten.
func (t Template) WithLetterhead(l Letterhead) Template {
	if len(t.More) > 0 { // jede weitere Seitenart bekommt denselben Firmenkopf
		more := make([]PageSet, len(t.More))
		for i, ps := range t.More {
			page := t.page(ps)
			page.More = nil
			more[i] = page.WithLetterhead(l).pageSet()
			more[i].Body = ps.Body
		}
		t.More = more
	}
	switch t.HeadMode {
	case FrameCompany, FrameNone:
		var head []Element
		h := 0.0
		// Am Element erkannt: vor 0.82.422 gespeicherte Protokoll-Vorlagen kennen DocHeaderH nicht.
		for _, e := range t.Header {
			if e.Type == ElDocHeader {
				e.W = l.Width
				head, h = []Element{e}, e.H+2
				break
			}
		}
		if t.HeadMode == FrameCompany {
			for _, e := range l.Header {
				e.Y += h
				head = append(head, e)
			}
			h += l.HeaderH
		}
		t.Header, t.HeaderH, t.HeadMargin = head, h, l.Margin
	}
	switch t.FootMode {
	case FrameCompany:
		t.Footer, t.FooterH, t.FootMargin = l.Footer, l.FooterH, l.Margin
	case FrameNone:
		t.Footer, t.FooterH = nil, 0
	}
	return t
}

// Scaled: die Elemente waagrecht auf eine andere Inhaltsbreite gestreckt (Schichtplan A3, Raster mit eigenem Rand).
func (l Letterhead) Scaled(width float64) Letterhead {
	if l.Width <= 0 || width <= 0 || width == l.Width {
		return l
	}
	f := width / l.Width
	scale := func(els []Element) []Element {
		out := append([]Element(nil), els...)
		for i := range out {
			out[i].X *= f
			out[i].W *= f
		}
		return out
	}
	l.Header, l.Footer, l.Width = scale(l.Header), scale(l.Footer), width
	return l
}

// FramePainter zeichnet Kopf- oder Fußelemente auf ein fremdes PDF (Schichtplan).
type FramePainter struct{ r *renderer }

// NewFramePainter lädt die Schriften in das PDF. Danach muss der Aufrufer seine Schrift neu setzen.
func NewFramePainter(pdf *fpdf.Fpdf, d Data, s Stamp) *FramePainter {
	pdf.AddUTF8FontFromBytes(font, "", goregular.TTF)
	pdf.AddUTF8FontFromBytes(font, "B", gobold.TTF)
	pdf.AddUTF8FontFromBytes(font, "I", goitalic.TTF)
	pdf.AliasNbPages("{nb}")
	r := &renderer{pdf: pdf, d: d, s: s, fields: map[string]string{}}
	for k, v := range d.Fields {
		r.fields[k] = v
	}
	r.fields["number_line"], r.fields["release_line"] = stampLines(s)
	r.docFields()
	return &FramePainter{r: r}
}

// Paint zeichnet die Elemente ab (left, top).
func (p *FramePainter) Paint(els []Element, left, top float64) {
	r := p.r
	margin := r.pdf.GetCellMargin()
	r.pdf.SetCellMargin(0)
	r.left = left
	r.fields["page"], r.fields["pages"] = strconv.Itoa(r.pdf.PageNo()), "{nb}"
	for _, e := range els {
		r.fixed(e, top)
	}
	r.pdf.SetCellMargin(margin)
	r.pdf.SetDrawColor(0, 0, 0)
	r.pdf.SetTextColor(20, 20, 20)
}
