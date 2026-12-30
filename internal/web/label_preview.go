package web

import (
	"fmt"
	"math"
	"strings"

	"github.com/go-pdf/fpdf"
)

// Vorschau je Drucker im Etiketten-Designer: zeigt, was ein Zebra mit 203 oder 300 dpi und ein DYMO aus dem Layout machen
// (der echte Druckcode) und warnt vor Dingen, die nur auf dem Papier auffallen würden – zu kleine Schrift in Punkten, zu
// feine QR- und Strichcodes, Elemente außerhalb des Etiketts. Rechnet mit denselben Zeichnern wie der Druck.

type labelPreviewProfile struct {
	ID    string   `json:"id"`
	Label string   `json:"label"`
	Dots  string   `json:"dots,omitempty"` // Größe in Punkten, z. B. „496 × 232 Punkte“
	Code  string   `json:"code,omitempty"` // ZPL oder DYMO-XML (gekürzt)
	Hints []string `json:"hints,omitempty"`
}

const (
	labelPreviewCodeMax  = 6000 // Zeichen des Druckcodes in der Vorschau
	zplMinFontDots       = 10   // darunter ist Schrift kaum zu lesen
	zplMinQRModuleDots   = 3
	zplMinBarModuleDots  = 2
	labelPreviewTextName = 40
)

// labelElementName: Anzeigename in Hinweisen.
func labelElementName(lang, kind string, e labelElement) string {
	if e.Name != "" {
		return e.Name
	}
	if isLabelExtraKey(e.Key) {
		return tr(lang, map[string]string{labelKeyXText: "Freitext", labelKeyLine: "Linie", labelKeyBox: "Kasten", labelKeyBarcode: "Barcode", labelKeyImage: "Bild"}[e.Key]) + " " + e.ID
	}
	for _, f := range labelFieldsFor(kind) { // jede Art hat eigene Felder: „num“ heißt an der Anlage Serien-Nr.
		if f.Key == e.Key {
			return tr(lang, f.Label)
		}
	}
	return labelFieldLabel(e.Key)
}

func labelHint(lang, tmpl string, kv ...string) string {
	return strings.NewReplacer(kv...).Replace(tr(lang, tmpl))
}

// labelBBox: Umriss des gedrehten Elements in mm.
func labelBBox(e labelElement) (x, y, w, h float64) {
	if e.Rot == 90 || e.Rot == 270 {
		cx, cy := e.X+e.W/2, e.Y+e.H/2
		return cx - e.H/2, cy - e.W/2, e.H, e.W
	}
	return e.X, e.Y, e.W, e.H
}

func fmtMM(v float64) string { return strings.Replace(fmt.Sprintf("%.1f", v), ".", ",", 1) }

// labelCommonHints: gilt für jeden Drucker.
func labelCommonHints(lang string, l labelLayout, s labelSize, it labelItem) []string {
	var out []string
	for _, e := range l.Elements {
		if !e.Visible {
			continue
		}
		x, y, w, h := labelBBox(e)
		if x < -0.01 || y < -0.01 || x+w > s.W+0.01 || y+h > s.H+0.01 {
			out = append(out, labelHint(lang, "{n} ragt über den Rand des Etiketts hinaus.", "{n}", labelElementName(lang, it.Kind, e)))
		}
		if e.Key == labelKeyBarcode && !code128Valid(e.barcodeValue(it)) {
			out = append(out, labelHint(lang, "{n}: Der Inhalt ist leer oder kein gültiger Code 128 (nur Zeichen ohne Umlaute, höchstens 40).", "{n}", labelElementName(lang, it.Kind, e)))
		}
	}
	return out
}

// labelHasText: Felder und Freitexte (nicht QR, Logo, Barcode, Linie, Kasten).
func labelHasText(e labelElement) bool {
	return e.Key != "qr" && e.Key != "logo" && (!isLabelExtraKey(e.Key) || e.Key == labelKeyXText)
}

// labelCutHint: Hinweis, wenn der Druck den Text dieses Felds abschneidet („…“). dpi 0 = Browser und PDF, sonst Zebra: der setzt
// einzeilige Texte bis auf die halbe Größe kleiner. DYMO passt die Schrift selbst ein.
func labelCutHint(lang string, p *fpdf.Fpdf, e labelElement, it labelItem, dpi int) string {
	t := e.text(it)
	if t == "" || !labelTextCut(p, e, t, dpi) {
		return ""
	}
	short := t
	if r := []rune(short); len(r) > labelPreviewTextName {
		short = string(r[:labelPreviewTextName]) + "…"
	}
	return labelHint(lang, "{n}: „{t}“ passt nicht in das Feld und wird abgeschnitten. Feld breiter oder Schrift kleiner machen.",
		"{n}", labelElementName(lang, it.Kind, e), "{t}", strings.ReplaceAll(short, "\n", " "))
}

func labelTextCut(p *fpdf.Fpdf, e labelElement, t string, dpi int) bool {
	if e.fitted() {
		return e.fit(t).Cut
	}
	lines := e.lineCount(t)
	if dpi > 0 {
		fh, w := e.Size*float64(dpi)/72, float64(mmToDots(e.W, dpi))
		if e.Lines == 1 && lines == 1 { // wie zplLayoutLabel: höchstens auf die halbe Höhe verkleinert
			fh /= 2
		}
		n := 0
		for _, seg := range strings.Split(t, "\n") { // jede feste Zeile für sich: eine lange braucht mehrere Druckzeilen, eine kurze trotzdem eine ganze
			n += max(1, int(math.Ceil(float64(len([]rune(seg)))*0.5*fh/w)))
		}
		return n > max(lines, 1)
	}
	family, style := "Helvetica", ""
	if e.Mono {
		family = "Courier"
	}
	if e.Bold {
		style = "B"
	}
	size := e.Size
	if isPathKey(e.Key) { // der Pfad wird kleiner gesetzt und notfalls umgebrochen
		size = math.Min(size, 3.5)
		if e.wrapsPath(t) {
			lines = 2
		}
	}
	p.SetFont(family, style, size)
	if lines <= 1 {
		return p.GetStringWidth(pdfText(p, t)) > e.W+0.2 // Rundung der Feldmaße
	}
	n := 0
	for _, seg := range strings.Split(t, "\n") {
		n += max(1, len(p.SplitText(pdfLatin1(seg), e.W)))
	}
	return n > lines
}

// labelImageHint: Etikettendrucker lassen das Bild weg.
func labelImageHint(lang string, l labelLayout) []string {
	for _, e := range l.Elements {
		if e.Key == labelKeyImage && e.Visible && e.Asset != "" {
			return []string{tr(lang, "Dieser Drucker druckt das Bild nicht mit. Mit Bild nur über dieses Gerät, einen Netzwerkdrucker oder als PDF.")}
		}
	}
	return nil
}

func code128Valid(v string) bool { _, err := code128Symbols(v); return err == nil }

func clipCode(s string) string {
	if r := []rune(s); len(r) > labelPreviewCodeMax {
		return string(r[:labelPreviewCodeMax]) + "\n…"
	}
	return s
}

// labelPreviewProfiles: Browser/PDF, Zebra 203 dpi, Zebra 300 dpi und das passende DYMO-Papier.
func labelPreviewProfiles(lang string, l labelLayout, s labelSize, it labelItem) []labelPreviewProfile {
	common := labelCommonHints(lang, l, s, it)
	out := []labelPreviewProfile{{ID: "pdf", Label: tr(lang, "Browser und PDF (Netzwerkdrucker)"),
		Dots: fmtMM(s.W) + " × " + fmtMM(s.H) + " mm", Hints: append([]string(nil), common...)}}
	metrics := fpdf.New("P", "mm", "A4", "")
	for _, e := range l.Elements {
		if h := labelCutHint(lang, metrics, e, it, 0); e.Visible && labelHasText(e) && h != "" {
			out[0].Hints = append(out[0].Hints, h)
		}
	}
	for _, dpi := range []int{203, 300} {
		z := zebraSettingsFrom(map[string]string{"dpi": fmt.Sprint(dpi), "label_width_mm": fmt.Sprint(s.W), "label_height_mm": fmt.Sprint(s.H)})
		dots := func(mm float64) int { return mmToDots(mm, dpi) }
		p := labelPreviewProfile{ID: fmt.Sprintf("zpl%d", dpi), Label: fmt.Sprintf(tr(lang, "Zebra %d dpi"), dpi),
			Dots: fmt.Sprintf("%d × %d %s", dots(s.W), dots(s.H), tr(lang, "Punkte")), Hints: append([]string(nil), common...)}
		for _, e := range l.Elements {
			if !e.Visible {
				continue
			}
			name := labelElementName(lang, it.Kind, e)
			switch {
			case e.Key == "qr":
				if it.URL != "" {
					if mag := qrMagnification(it.URL, min(dots(e.W), dots(e.H))); mag < zplMinQRModuleDots {
						p.Hints = append(p.Hints, labelHint(lang, "{n}: nur {d} Punkte je Modul – der QR-Code lässt sich schlecht scannen (ab {m} Punkten sicher). Größer machen.",
							"{n}", name, "{d}", fmt.Sprint(mag), "{m}", fmt.Sprint(zplMinQRModuleDots)))
					}
				}
			case e.Key == labelKeyBarcode:
				if _, n, err := code128Bars(e.barcodeValue(it)); err == nil {
					if mod := dots(e.W) / (n + 2*barcodeQuiet); mod < zplMinBarModuleDots {
						p.Hints = append(p.Hints, labelHint(lang, "{n}: nur {d} Punkt je Strich – der Barcode lässt sich schlecht scannen. Breiter machen oder kürzeren Inhalt wählen.",
							"{n}", name, "{d}", fmt.Sprint(max(mod, 0))))
					}
				}
			case e.Key == "logo", e.Key == labelKeyLine, e.Key == labelKeyBox, e.Key == labelKeyImage:
			default:
				t := e.text(it)
				if t == "" {
					continue
				}
				size := e.Size
				if e.fitted() {
					size = e.fit(t).Size
				}
				if h := labelCutHint(lang, metrics, e, it, dpi); h != "" {
					p.Hints = append(p.Hints, h)
				}
				if fh := int(math.Round(size * float64(dpi) / 72)); fh < zplMinFontDots {
					p.Hints = append(p.Hints, labelHint(lang, "{n}: Schrift nur {d} Punkte hoch – bei diesem Drucker kaum lesbar (ab {m} Punkten, größer als {pt} pt).",
						"{n}", name, "{d}", fmt.Sprint(fh), "{m}", fmt.Sprint(zplMinFontDots), "{pt}", fmt.Sprintf("%.1f", float64(zplMinFontDots)*72/float64(dpi))))
				}
			}
		}
		p.Hints = append(p.Hints, labelImageHint(lang, l)...)
		p.Code = clipCode(zplLayoutLabel(&l, it, s, z, 1))
		out = append(out, p)
	}
	best, bestD := dymoLabelTypes[0], math.MaxFloat64
	for _, t := range dymoLabelTypes {
		if d := math.Abs(t.LongMM-s.W) + math.Abs(t.ShortMM-s.H); d < bestD {
			best, bestD = t, d
		}
	}
	dp := labelPreviewProfile{ID: "dymo", Label: "DYMO " + best.Label, Dots: best.Label, Hints: append([]string(nil), common...)}
	if bestD > 4 {
		dp.Hints = append(dp.Hints, labelHint(lang, "Die Größe passt zu keinem der bekannten DYMO-Papiere; es wird maßstäblich auf {p} umgerechnet.", "{p}", best.Label))
	}
	for _, e := range l.Elements {
		if h := labelCutHint(lang, metrics, e, it, 0); e.Visible && e.fitted() && h != "" {
			dp.Hints = append(dp.Hints, h)
		}
	}
	for _, e := range l.Elements {
		if e.Visible && e.Rot != 0 {
			dp.Hints = append(dp.Hints, tr(lang, "Gedrehte Elemente bitte mit einem Probedruck auf dem DYMO prüfen."))
			break
		}
	}
	dp.Hints = append(dp.Hints, labelImageHint(lang, l)...)
	dp.Code = clipCode(dymoLayoutLabel(&l, it, s, best, ""))
	return append(out, dp)
}
