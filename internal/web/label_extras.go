package web

import (
	"bytes"
	"fmt"
	"html"
	"html/template"
	"math"
	"strings"

	"github.com/go-pdf/fpdf"
)

// Zusatzelemente des Etiketten-Designers (Linie, Kasten, Barcode) und Drehung für alle vier
// Ausgaben. Ein Etikett ohne gedrehte oder zusätzliche Elemente läuft nirgends durch diesen Code
// (Gleichheitsnachweis: testdata/label_outputs.golden).

// barcodeHRI: Höhe des Klartextes unter dem Barcode in mm (0 = ohne).
func (e labelElement) barcodeHRI() float64 {
	if !e.Hri {
		return 0
	}
	return math.Max(2, math.Min(4, e.H*0.25))
}

// rectMM: das Rechteck einer Linie oder eines Kastens nach der Drehung (in mm des Etiketts).
// Eine Linie liegt waagerecht in der Mitte ihres Rahmens, ihre Länge ist die Breite.
func (e labelElement) rectMM() (x, y, w, h float64) {
	cx, cy := e.X+e.W/2, e.Y+e.H/2
	vertical := e.Rot == 90 || e.Rot == 270
	switch {
	case e.Key == labelKeyLine && vertical:
		return cx - e.Th/2, cy - e.W/2, e.Th, e.W
	case e.Key == labelKeyLine:
		return e.X, cy - e.Th/2, e.W, e.Th
	case vertical:
		return cx - e.H/2, cy - e.W/2, e.H, e.W
	}
	return e.X, e.Y, e.W, e.H
}

// ── Browser ───────────────────────────────────────────────────

func (e labelElement) extraPart(it labelItem, css string) (labelPart, bool) {
	switch e.Key {
	case labelKeyImage:
		return e.imagePart(css)
	case labelKeyLine:
		return labelPart{Kind: "html", Style: template.CSS(css), HTML: template.HTML(fmt.Sprintf(
			`<div style="position:absolute;left:0;width:100%%;top:%.2fmm;border-top:%.2fmm solid #000"></div>`, (e.H-e.Th)/2, e.Th))}, true
	case labelKeyBox:
		return labelPart{Kind: "html", Style: template.CSS(css), HTML: template.HTML(fmt.Sprintf(
			`<div style="box-sizing:border-box;width:100%%;height:100%%;border:%.2fmm solid #000"></div>`, e.Th))}, true
	case labelKeyBarcode:
		v := e.barcodeValue(it)
		svg, ok := barcodeSVG(v)
		if !ok {
			return labelPart{}, false
		}
		hri := e.barcodeHRI()
		inner := fmt.Sprintf(`<div style="height:%.2fmm">%s</div>`, e.H-hri, svg)
		if hri > 0 {
			inner += fmt.Sprintf(`<div style="height:%.2fmm;font:%.1fpt 'Courier New',monospace;line-height:%.2fmm;text-align:center;white-space:nowrap;overflow:hidden">%s</div>`,
				hri, hri/0.3528*0.8, hri, html.EscapeString(v))
		}
		return labelPart{Kind: "html", Style: template.CSS(css), HTML: template.HTML(inner)}, true
	}
	return labelPart{}, false
}

// ── PDF ───────────────────────────────────────────────────────

func drawExtraPDF(p *fpdf.Fpdf, e labelElement, it labelItem, x, y float64) {
	p.SetFillColor(0, 0, 0)
	switch e.Key {
	case labelKeyImage:
		e.drawImage(p, x, y)
	case labelKeyLine:
		p.Rect(x, y+(e.H-e.Th)/2, e.W, e.Th, "F")
	case labelKeyBox:
		t := math.Min(e.Th, math.Min(e.W, e.H)/2)
		p.Rect(x, y, e.W, t, "F")
		p.Rect(x, y+e.H-t, e.W, t, "F")
		p.Rect(x, y, t, e.H, "F")
		p.Rect(x+e.W-t, y, t, e.H, "F")
	case labelKeyBarcode:
		v := e.barcodeValue(it)
		bars, n, err := code128Bars(v)
		if err != nil {
			return
		}
		hri := e.barcodeHRI()
		mw := e.W / float64(n+2*barcodeQuiet)
		for _, b := range bars {
			p.Rect(x+float64(b.X+barcodeQuiet)*mw, y, float64(b.W)*mw, e.H-hri, "F")
		}
		if hri > 0 {
			p.SetFont("Courier", "", hri/0.3528*0.8)
			p.SetXY(x, y+e.H-hri)
			p.CellFormat(e.W, hri, pdfText(p, v), "", 0, "C", false, 0, "")
		}
	}
}

// ── Zebra ─────────────────────────────────────────────────────

// zplOrient: Schreibrichtung der ^A-/^BC-Befehle (N, R=90°, I=180°, B=270°, im Uhrzeigersinn).
func zplOrient(rot int) string {
	switch rot {
	case 90:
		return "R"
	case 180:
		return "I"
	case 270:
		return "B"
	}
	return "N"
}

// rotBounds: Umriss eines um seine Mitte gedrehten Rechtecks (bei 90/270 vertauscht).
func rotBounds(rot, x, y, w, h int) (int, int, int, int) {
	if rot == 90 || rot == 270 {
		cx, cy := x+w/2, y+h/2
		return cx - h/2, cy - w/2, h, w
	}
	return x, y, w, h
}

// zplRotBox: linke obere Ecke des gedrehten Umrisses (Annahme: ^FO nennt sie).
func zplRotBox(rot, x, y, w, h int) (int, int) {
	nx, ny, _, _ := rotBounds(rot, x, y, w, h)
	return nx, ny
}

func zplExtra(b *bytes.Buffer, e labelElement, it labelItem, z zebraSettings, sx, sy float64) {
	dots := func(mm float64) int { return mmToDots(mm, z.DPI) }
	switch e.Key {
	case labelKeyLine, labelKeyBox:
		x, y, w, h := e.rectMM()
		th := max(1, dots(e.Th*math.Min(sx, sy)))
		fmt.Fprintf(b, "^FO%d,%d^GB%d,%d,%d^FS", dots(x*sx), dots(y*sy), max(1, dots(w*sx)), max(1, dots(h*sy)), th)
	case labelKeyBarcode:
		v := e.barcodeValue(it)
		_, n, err := code128Bars(v)
		if err != nil {
			return
		}
		hri := e.barcodeHRI()
		w, h := dots(e.W*sx), dots((e.H-hri)*sy)
		mod := max(1, min(10, w/(n+2*barcodeQuiet)))
		x, y := zplRotBox(e.Rot, dots(e.X*sx), dots(e.Y*sy), w, dots(e.H*sy))
		yn := "N"
		if hri > 0 {
			yn = "Y"
		}
		fmt.Fprintf(b, "^BY%d,3,%d^FO%d,%d^BC%s,%d,%s,N,N,A^FD%s^FS", mod, h, x, y, zplOrient(e.Rot), h, yn, zplText(v))
	}
}

// ── DYMO ──────────────────────────────────────────────────────

// dymoRotate setzt die Drehung eines Objekts (Bounds müssen schon der gedrehte Umriss sein).
func dymoRotate(xml string, rot int) string {
	if rot == 0 {
		return xml
	}
	return strings.Replace(xml, "<Rotation>Rotation0</Rotation>", fmt.Sprintf("<Rotation>Rotation%d</Rotation>", rot), 1)
}

func dymoExtra(e labelElement, it labelItem, sx, sy float64) string {
	name := strings.ToUpper(firstNonEmpty(e.ID, e.Key))
	switch e.Key {
	case labelKeyLine, labelKeyBox:
		x, y, w, h := e.rectMM()
		typ := "Rectangle"
		if e.Key == labelKeyLine {
			typ = "HorizontalLine"
			if w < h {
				typ = "VerticalLine"
			}
		}
		return fmt.Sprintf(`<ObjectInfo><ShapeObject><Name>%s</Name>%s<LinkedObjectName></LinkedObjectName><Rotation>Rotation0</Rotation><IsMirrored>False</IsMirrored><IsVariable>False</IsVariable>`+
			`<ShapeType>%s</ShapeType><LineWidth>%d</LineWidth><LineAlignment>Center</LineAlignment><FillColor Alpha="0" Red="255" Green="255" Blue="255" /></ShapeObject>`+
			`<Bounds X="%d" Y="%d" Width="%d" Height="%d" /></ObjectInfo>`,
			xmlEsc(name), dymoColors, typ, max(1, twips(e.Th*math.Min(sx, sy))), twips(x*sx), twips(y*sy), max(1, twips(w*sx)), max(1, twips(h*sy)))
	case labelKeyBarcode:
		v := e.barcodeValue(it)
		if _, err := code128Symbols(v); err != nil {
			return ""
		}
		pos := "None"
		if e.Hri {
			pos = "Bottom"
		}
		x, y, w, h := rotBounds(e.Rot, twips(e.X*sx), twips(e.Y*sy), twips(e.W*sx), twips(e.H*sy))
		return dymoRotate(fmt.Sprintf(`<ObjectInfo><BarcodeObject><Name>%s</Name>%s<LinkedObjectName></LinkedObjectName><Rotation>Rotation0</Rotation><IsMirrored>False</IsMirrored><IsVariable>False</IsVariable>`+
			`<Text>%s</Text><Type>Code128Auto</Type><Size>Medium</Size><TextPosition>%s</TextPosition>`+
			`<TextFont Family="Arial" Size="8" Bold="False" Italic="False" Underline="False" Strikeout="False" /><CheckSumFont Family="Arial" Size="8" Bold="False" Italic="False" Underline="False" Strikeout="False" />`+
			`<TextEmbedding>None</TextEmbedding><ECLevel>0</ECLevel><HorizontalAlignment>Center</HorizontalAlignment><QuietZonesPadding Left="0" Top="0" Right="0" Bottom="0" />`+
			`</BarcodeObject><Bounds X="%d" Y="%d" Width="%d" Height="%d" /></ObjectInfo>`, xmlEsc(name), dymoColors, xmlEsc(v), pos, x, y, w, h), e.Rot)
	}
	return ""
}
