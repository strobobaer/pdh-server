package document

import (
	"strings"

	"pdh/internal/modules/protocol"
)

// Ausgabeart „Bildschirm“ (Entwurf 5.6): Eine frei gestaltete Folie wird zu einer Liste von Objekten in
// Prozent der Folie. Der Bildschirm zeichnet sie maßstäblich (Schriftgröße in Prozent der Breite), ohne
// Pixelmaße im Dokument. Diese Ausgabe liest keine Daten des PDH: Platzhalter kennen nur die Angaben aus
// dem Folienverzeichnis (Firmenzeile, Datum, Titel, Dokumentname); Live-Objekte gehören nicht hierher.

// ScreenObj ist ein Objekt der Bildschirmausgabe. X, Y, W, H in Prozent der Folie, Size in Prozent der Breite.
type ScreenObj struct {
	Type   string  `json:"type"` // text, line, box, image
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	W      float64 `json:"w"`
	H      float64 `json:"h"`
	Text   string  `json:"text,omitempty"`
	Size   float64 `json:"size,omitempty"`
	Bold   bool    `json:"bold,omitempty"`
	Italic bool    `json:"italic,omitempty"`
	Align  string  `json:"align,omitempty"` // left, center, right
	Gray   int     `json:"gray,omitempty"`  // 0 (Textfarbe) bis 200, hellere Schrift
	Image  string  `json:"image,omitempty"` // logo
}

// ScreenDoc ist die Bildschirmausgabe einer Folie. Ratio = Breite durch Höhe.
type ScreenDoc struct {
	Ratio   float64     `json:"ratio"`
	Objects []ScreenObj `json:"objects"`
}

const ptToMM = 25.4 / 72

// RenderScreen zeichnet die erste Seitenart der Definition für den Bildschirm. vars: Werte der Platzhalter.
func RenderScreen(d Definition, vars map[string]string) ScreenDoc {
	out := ScreenDoc{Ratio: 16.0 / 9.0, Objects: []ScreenObj{}}
	if d.Format.H > 0 {
		out.Ratio = d.Format.W / d.Format.H
	}
	if len(d.Masters) == 0 || len(d.Pages) == 0 || d.Format.W <= 0 || d.Format.H <= 0 {
		return out
	}
	m := d.Masters[0]
	for _, mm := range d.Masters {
		if mm.Key == d.Pages[0].Master {
			m = mm
		}
	}
	W, H := d.Format.W, d.Format.H
	add := func(els []protocol.Element, y0 float64) {
		for _, e := range els {
			o, ok := screenObject(e, vars, W, H, m.Margin, y0)
			if ok {
				out.Objects = append(out.Objects, o)
			}
		}
	}
	add(m.Header, m.Margin)
	add(d.Pages[0].Body, m.Margin+m.HeaderH)
	add(m.Footer, H-m.Margin-m.FooterH)
	return out
}

func pct(v, total float64) float64 {
	p := v / total * 100
	return float64(int(p*1000+0.5)) / 1000
}

func screenObject(e protocol.Element, vars map[string]string, W, H, margin, y0 float64) (ScreenObj, bool) {
	o := ScreenObj{X: pct(margin+e.X, W), Y: pct(y0+e.Y, H), W: pct(e.W, W), H: pct(e.H, H),
		Bold: e.Style.Bold, Italic: e.Style.Italic, Gray: e.Style.Gray}
	switch e.Style.Align {
	case "C":
		o.Align = "center"
	case "R":
		o.Align = "right"
	default:
		o.Align = "left"
	}
	size := e.Style.Size
	if size <= 0 {
		size = 14
	}
	o.Size = pct(size*ptToMM, W)
	switch e.Type {
	case protocol.ElText:
		o.Type, o.Text = "text", fillVars(e.Text, vars)
	case protocol.ElField:
		o.Type = "text"
		o.Text = strings.TrimSpace(fillVars(e.Text, vars) + " " + vars[e.Field])
	case protocol.ElDate:
		o.Type, o.Text = "text", vars["today"]
	case protocol.ElLine:
		o.Type, o.H = "line", 0
	case protocol.ElBox:
		o.Type = "box"
	case protocol.ElImage:
		o.Type, o.Image = "image", e.Field
	default:
		return ScreenObj{}, false
	}
	if o.Type == "text" && strings.TrimSpace(o.Text) == "" {
		return ScreenObj{}, false
	}
	return o, true
}

// fillVars ersetzt {name} durch den Wert; Unbekanntes wird leer (nie stehen Platzhalter auf dem Bildschirm).
func fillVars(s string, vars map[string]string) string {
	return placeholderRe.ReplaceAllStringFunc(s, func(m string) string {
		return vars[m[1:len(m)-1]]
	})
}
