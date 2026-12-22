package document

import (
	"slices"
	"sort"
	"strings"

	"rsc.io/qr"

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
	// Gemeinsamer Designer (alles optional, ältere Player ignorieren es): Kennung, Farben (#rrggbb), Schriftart (Schlüssel der
	// festen Liste), Zeilenabstand, senkrechte Ausrichtung, Rand in Prozent der Breite, Ecken, Deckkraft, Textabschnitte und
	// das Bild-Asset samt Anpassung und Alternativtext.
	ID          string      `json:"id,omitempty"`
	Fg          string      `json:"fg,omitempty"`
	Bg          string      `json:"bg,omitempty"`
	Font        string      `json:"font,omitempty"`
	LineH       float64     `json:"line,omitempty"`
	VAlign      string      `json:"valign,omitempty"`
	BorderW     float64     `json:"border,omitempty"`
	BorderColor string      `json:"border_color,omitempty"`
	Radius      float64     `json:"radius,omitempty"`
	Opacity     int         `json:"opacity,omitempty"`
	Runs        []ScreenRun `json:"runs,omitempty"`
	Asset       string      `json:"asset,omitempty"`
	Fit         string      `json:"fit,omitempty"`
	Alt         string      `json:"alt,omitempty"`
	Format      string      `json:"format,omitempty"` // Uhr/Datum: Format (ClockFormats), der Bildschirm rechnet mit seiner Ortszeit
	// Paket 2: Daten-Objekte. Live: Folienart des Live-Objekts, Label: Bezeichnung des Messwerts. Die Daten stehen nicht hier,
	// sondern je Kennung (ID) in „lives“ und „values“ der Folienliste – sie hängen an den Rechten des Betrachters. QR: fertig
	// berechnete Module (kein Aufruf nach außen, auch offline darstellbar).
	LiveKind string    `json:"live,omitempty"`
	Label    string    `json:"label,omitempty"`
	QR       *ScreenQR `json:"qr,omitempty"`
}

// ScreenQR: ein QR-Code als Quadrat aus N × N Modulen; Bits hat N·N Zeichen „0“ oder „1“ (zeilenweise, 1 = dunkel).
type ScreenQR struct {
	N    int    `json:"n"`
	Bits string `json:"bits"`
}

// qrScreen berechnet die Module eines QR-Codes (Fehlerkorrektur M); false, wenn der Text sich nicht kodieren lässt.
func qrScreen(text string) (*ScreenQR, bool) {
	code, err := qr.Encode(text, qr.M)
	if err != nil || code.Size <= 0 {
		return nil, false
	}
	b := make([]byte, 0, code.Size*code.Size)
	for y := 0; y < code.Size; y++ {
		for x := 0; x < code.Size; x++ {
			if code.Black(x, y) {
				b = append(b, '1')
			} else {
				b = append(b, '0')
			}
		}
	}
	return &ScreenQR{N: code.Size, Bits: string(b)}, true
}

// ScreenRun: ein Textabschnitt (Size in Prozent der Breite, 0 = die Größe des Objekts).
type ScreenRun struct {
	Text   string  `json:"text"`
	Para   string  `json:"para,omitempty"`
	Bold   bool    `json:"b,omitempty"`
	Italic bool    `json:"i,omitempty"`
	Under  bool    `json:"u,omitempty"`
	Fg     string  `json:"fg,omitempty"`
	Hl     string  `json:"hl,omitempty"`
	Size   float64 `json:"size,omitempty"`
}

// ScreenDoc ist die Bildschirmausgabe einer Folie. Ratio = Breite durch Höhe. Bg, Fg und Font: Hintergrund, Schriftfarbe und
// Schriftart des Masters (leer = Vorgabe des Players), BgAsset: Hintergrundbild.
type ScreenDoc struct {
	Ratio   float64     `json:"ratio"`
	Bg      string      `json:"bg,omitempty"`
	Fg      string      `json:"fg,omitempty"`
	Font    string      `json:"font,omitempty"`
	BgAsset string      `json:"bg_asset,omitempty"`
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
	out.Bg, out.Fg, out.Font, out.BgAsset = m.Bg, m.Fg, m.Font, m.BgAsset
	type zObj struct {
		o ScreenObj
		z int
	}
	var all []zObj
	add := func(els []protocol.Element, y0 float64) {
		for _, e := range els {
			if e.Hidden {
				continue
			}
			o, ok := screenObject(e, vars, W, H, m.Margin, y0)
			if ok {
				all = append(all, zObj{o, e.Z})
			}
		}
	}
	add(m.Header, m.Margin)
	add(d.Pages[0].Body, m.Margin+m.HeaderH)
	add(m.Footer, H-m.Margin-m.FooterH)
	sort.SliceStable(all, func(i, j int) bool { return all[i].z < all[j].z }) // Ebene; bei gleicher Ebene bleibt die Reihenfolge
	for _, z := range all {
		out.Objects = append(out.Objects, z.o)
	}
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
	st := e.Style
	o.ID, o.Fg, o.Bg, o.Font, o.LineH, o.VAlign, o.BorderColor, o.Opacity = e.ID, st.Fg, st.Bg, st.Font, st.LineH, st.VAlign, st.BorderColor, st.Opacity
	if st.BorderW > 0 {
		o.BorderW = pct(st.BorderW, W)
	}
	if st.Radius > 0 {
		o.Radius = pct(st.Radius, W)
	}
	if e.Asset != "" {
		o.Asset, o.Fit, o.Alt = e.Asset, e.Fit, e.Alt
	}
	for _, r := range e.Runs {
		sr := ScreenRun{Text: fillVars(r.Text, vars), Para: r.Para, Bold: r.Bold, Italic: r.Italic, Under: r.Under, Fg: r.Fg, Hl: r.Hl}
		if r.Size > 0 {
			sr.Size = pct(r.Size*ptToMM, W)
		}
		o.Runs = append(o.Runs, sr)
	}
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
	case protocol.ElClock:
		o.Type, o.Format = "clock", e.Field
	case protocol.ElImage:
		o.Type, o.Image = "image", e.Field
	case protocol.ElLive:
		// Nur Live-Objekte mit Kennung stehen frei auf der Folie; die ganze-Fläche-Folien der alten Arten zeichnet der Player selbst.
		if e.Live == nil || e.ID == "" || !slices.Contains(EmbedLiveKinds, e.Live.Kind) {
			return ScreenObj{}, false
		}
		o.Type, o.LiveKind = "live", e.Live.Kind
	case protocol.ElValue:
		if e.Value == nil || e.ID == "" {
			return ScreenObj{}, false
		}
		o.Type, o.Label = "value", strings.TrimSpace(fillVars(e.Value.Label, vars))
	case protocol.ElQR:
		text := strings.TrimSpace(fillVars(e.Text, vars))
		if text == "" || len([]rune(text)) > MaxQRText {
			return ScreenObj{}, false
		}
		q, ok := qrScreen(text)
		if !ok {
			return ScreenObj{}, false
		}
		o.Type, o.QR, o.Text = "qr", q, ""
	default:
		return ScreenObj{}, false
	}
	if o.Type == "text" && strings.TrimSpace(o.Text) == "" && !hasRunText(o.Runs) {
		return ScreenObj{}, false
	}
	return o, true
}

func hasRunText(rs []ScreenRun) bool {
	for _, r := range rs {
		if strings.TrimSpace(r.Text) != "" {
			return true
		}
	}
	return false
}

// fillVars ersetzt {name} durch den Wert; Unbekanntes wird leer (nie stehen Platzhalter auf dem Bildschirm).
func fillVars(s string, vars map[string]string) string {
	return placeholderRe.ReplaceAllStringFunc(s, func(m string) string {
		return vars[m[1:len(m)-1]]
	})
}
