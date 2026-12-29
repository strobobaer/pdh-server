package web

// Zeilen und Schriftgröße eines Etikettenfelds mit „kleinster Schrift“ (labelElement.Min). Alle Ausgaben – Browser, PDF, Zebra,
// DYMO und die Zeichenfläche (pdh-designer-label.js, fitText) – nehmen die hier gerechneten Zeilen; Go und JS rechnen gleich
// (testdata/label_fit.json). Reihenfolge: erlaubte Zeilen in voller Schrift, dann kleinere Schrift bis zur Mindestgröße, dann lange
// Wörter trennen, erst zuletzt „…“. Nummern werden nie gekürzt, Pfade vorn (das Ende nennt den Platz).

import (
	"bytes"
	"fmt"
	"html/template"
	"math"
	"strings"
	"unicode"

	"github.com/go-pdf/fpdf"
)

const (
	labelPtMM     = 25.4 / 72 // ein Punkt in mm
	labelLineH    = 1.05      // Zeilenabstand
	labelUnderH   = 0.5       // Platz für „Linie darunter“ (Abstand und Strich) in mm
	labelFitStep  = 0.25      // Schritt beim Verkleinern in pt
	labelNumberPt = 3.0       // eine Nummer, die nicht passt, wird bis hierher kleiner statt gekürzt
	labelMaxLines = 8         // höchstens so viele Zeilen je Feld
)

// Zeichenbreiten von Helvetica/Arial in Tausendstel der Schriftgröße, Zeichen 32–126 und 160–255.
var labelWidths = [2][]int{
	{
		278, 278, 355, 556, 556, 889, 667, 191, 333, 333, 389, 584, 278, 333, 278, 278, 556, 556, 556, 556, 556, 556, 556, 556, 556, 556, 278, 278, 584, 584, 584, 556,
		1015, 667, 667, 722, 722, 667, 611, 778, 722, 278, 500, 667, 556, 833, 722, 778, 667, 778, 722, 667, 611, 722, 667, 944, 667, 667, 611, 278, 278, 278, 469, 556,
		333, 556, 556, 500, 556, 556, 278, 556, 556, 222, 222, 500, 222, 833, 556, 556, 556, 556, 333, 500, 278, 556, 500, 722, 500, 500, 500, 334, 260, 334, 584, 278,
		333, 556, 556, 556, 556, 260, 556, 333, 737, 370, 556, 584, 333, 737, 333, 400, 584, 333, 333, 333, 556, 537, 278, 333, 333, 365, 556, 834, 834, 834, 611, 667,
		667, 667, 667, 667, 667, 1000, 722, 667, 667, 667, 667, 278, 278, 278, 278, 722, 722, 778, 778, 778, 778, 778, 584, 778, 722, 722, 722, 722, 667, 667, 611, 556,
		556, 556, 556, 556, 556, 889, 500, 556, 556, 556, 556, 278, 278, 278, 278, 556, 556, 556, 556, 556, 556, 556, 584, 611, 556, 556, 556, 556, 500, 556, 500,
	},
	{
		278, 333, 474, 556, 556, 889, 722, 238, 333, 333, 389, 584, 278, 333, 278, 278, 556, 556, 556, 556, 556, 556, 556, 556, 556, 556, 333, 333, 584, 584, 584, 611,
		975, 722, 722, 722, 722, 667, 611, 778, 722, 278, 556, 722, 611, 833, 722, 778, 667, 778, 722, 667, 611, 722, 667, 944, 667, 667, 611, 333, 278, 333, 584, 556,
		333, 556, 611, 556, 611, 556, 333, 611, 611, 278, 278, 556, 278, 889, 611, 611, 611, 611, 389, 556, 333, 611, 556, 778, 556, 556, 500, 389, 280, 389, 584, 278,
		333, 556, 556, 556, 556, 280, 556, 333, 737, 370, 556, 584, 333, 737, 333, 400, 584, 333, 333, 333, 611, 556, 278, 333, 333, 365, 556, 834, 834, 834, 611, 722,
		722, 722, 722, 722, 722, 1000, 722, 667, 667, 667, 667, 278, 278, 278, 278, 722, 722, 778, 778, 778, 778, 778, 584, 778, 722, 722, 722, 722, 667, 667, 611, 556,
		556, 556, 556, 556, 556, 889, 556, 556, 556, 556, 556, 278, 278, 278, 278, 611, 611, 611, 611, 611, 611, 611, 584, 611, 611, 611, 611, 611, 556, 611, 556,
	},
}

// labelBaseLetters: Buchstaben mit Zeichen außerhalb von Latin-1 sind so breit wie ihr Grundbuchstabe.
var labelBaseLetters = strings.NewReplacer("ş", "s", "Ş", "S", "ș", "s", "Ș", "S", "ț", "t", "Ț", "T", "ţ", "t", "Ţ", "T", "ă", "a", "Ă", "A",
	"ğ", "g", "Ğ", "G", "ı", "i", "İ", "I", "ł", "l", "Ł", "L", "č", "c", "Č", "C", "ć", "c", "š", "s", "Š", "S", "ž", "z", "Ž", "Z", "ő", "o", "ű", "u")

// labelCharW: Breite eines Zeichens; Unbekanntes (z. B. Kyrillisch) vorsichtig breit.
func labelCharW(r rune, bold, mono bool) int {
	if mono {
		return 600
	}
	w := labelWidths[0]
	if bold {
		w = labelWidths[1]
	}
	if r > 255 {
		for _, b := range labelBaseLetters.Replace(string(r)) {
			r = b
		}
	}
	switch {
	case r >= 32 && r <= 126:
		return w[r-32]
	case r >= 160 && r <= 255:
		return w[r-160+95]
	case strings.ContainsRune("–„“”€", r):
		return 556
	case strings.ContainsRune("‚‘’›", r):
		return 334
	case strings.ContainsRune("…—жшщюфмыњљџЖШЩЮФМЫЊЉЏ", r):
		return 1000
	}
	return 750
}

func labelTextW(rs []rune, bold, mono bool) int {
	n := 0
	for _, r := range rs {
		n += labelCharW(r, bold, mono)
	}
	return n
}

// labelFit: Ergebnis der Anpassung. Cut = gekürzt mit „…“.
type labelFit struct {
	Size  float64
	Lines []string
	Cut   bool
}

// Height: Höhe der Zeilen in mm.
func (f labelFit) Height() float64 { return float64(len(f.Lines)) * f.Size * labelPtMM * labelLineH }

const (
	labelFitWords  = iota // Bezeichnung und übrige Texte
	labelFitNumber        // nie kürzen, ohne Trennstrich umbrechen
	labelFitPath          // vorn kürzen, ohne Trennstrich umbrechen
)

func labelFitMode(key string) int {
	switch key {
	case "pn", "num", "no", "ean", "mpn", "ip":
		return labelFitNumber
	}
	if isPathKey(key) {
		return labelFitPath
	}
	return labelFitWords
}

// fitted: Das Feld passt seine Schrift selbst an.
func (e labelElement) fitted() bool {
	return e.Min > 0 && e.Key != "qr" && e.Key != "logo" && (!isLabelExtraKey(e.Key) || e.Key == labelKeyXText)
}

func (e labelElement) fit(t string) labelFit {
	mode := labelFitMode(e.Key)
	segs := strings.Split(t, "\n")
	maxLines := e.lineCount(t)
	h := e.H + 0.05
	if e.Line {
		h -= labelUnderH
	}
	low := math.Min(e.Min, e.Size)
	rows := func(size float64) int { return min(maxLines, int(h/(size*labelPtMM*labelLineH))) }
	wrap := func(size float64, hard bool) ([]string, bool) {
		var out []string
		units := (e.W - 0.1) / (size * labelPtMM) * 1000
		for _, s := range segs {
			l, ok := e.wrapFit([]rune(s), units, mode, hard)
			if !ok {
				return nil, false
			}
			out = append(out, l...)
		}
		return out, true
	}
	for _, hard := range []bool{false, true} {
		for i := 0; ; i++ {
			size := math.Max(low, e.Size-float64(i)*labelFitStep)
			if n := rows(size); n > 0 {
				if l, ok := wrap(size, hard); ok && len(l) <= n {
					return labelFit{Size: size, Lines: l}
				}
			}
			if size <= low {
				break
			}
		}
	}
	if mode == labelFitNumber {
		for size := low; size > labelNumberPt; {
			size = math.Max(labelNumberPt, size-labelFitStep)
			if n := rows(size); n > 0 {
				if l, ok := wrap(size, true); ok && len(l) <= n {
					return labelFit{Size: size, Lines: l}
				}
			}
		}
		low = math.Min(low, labelNumberPt)
	}
	if rows(low) < 1 { // das Feld ist flacher als eine Zeile in der kleinsten Schrift
		low = h / (labelPtMM * labelLineH)
	}
	n := max(1, rows(low))
	l, ok := wrap(low, true)
	if !ok { // nicht einmal ein Zeichen je Zeile
		l = []string{t}
	}
	if ok && len(l) <= n {
		return labelFit{Size: low, Lines: l}
	}
	units := (e.W - 0.1) / (low * labelPtMM) * 1000
	fits := func(r []rune) bool {
		return float64(labelTextW(r, e.Bold, e.Mono)+labelCharW('…', e.Bold, e.Mono)) <= units
	}
	if mode == labelFitPath {
		l = append([]string(nil), l[max(0, len(l)-n):]...)
		r := []rune(l[0])
		for len(r) > 0 && !fits(r) {
			r = r[1:]
		}
		l[0] = "…" + strings.TrimLeft(string(r), " ")
	} else {
		l = append([]string(nil), l[:min(n, len(l))]...)
		r := []rune(strings.TrimRight(l[len(l)-1], " -–"))
		for len(r) > 0 && !fits(r) {
			r = r[:len(r)-1]
		}
		l[len(l)-1] = strings.TrimRight(string(r), " -–") + "…"
	}
	return labelFit{Size: low, Lines: l, Cut: true}
}

// labelBreakBefore: vor Zeichen i darf umgebrochen werden (nach Leerzeichen, Binde- und Schrägstrich; in Nummern auch nach Punkt und
// Unterstrich).
func labelBreakBefore(r []rune, i, mode int) bool {
	p := r[i-1]
	switch {
	case r[i] == ' ':
		return false
	case p == ' ':
		return true
	case mode == labelFitWords && (p == '-' || p == '/'):
		return i >= 3 && r[i-2] != ' ' && !(unicode.IsDigit(r[i-2]) && unicode.IsDigit(r[i]))
	case mode == labelFitNumber:
		return p == '-' || p == '/' || p == '.' || p == '_'
	}
	return p == '-' || p == '/'
}

// wrapFit bricht eine feste Zeile in Druckzeilen von höchstens units Breite. hard: lange Wörter trennen; ohne hard ist false die
// Antwort, wenn ein Wort nicht passt.
func (e labelElement) wrapFit(r []rune, units float64, mode int, hard bool) ([]string, bool) {
	var out []string
	hyphen := labelCharW('-', e.Bold, e.Mono)
	for i := 0; ; {
		w, j, cut, hy := 0, i, 0, i
		for j < len(r) {
			c := labelCharW(r[j], e.Bold, e.Mono)
			if float64(w+c) > units && r[j] != ' ' {
				break
			}
			w += c
			j++
			if float64(w+hyphen) <= units {
				hy = j
			}
			if j < len(r) && labelBreakBefore(r, j, mode) {
				cut = j
			}
		}
		if j == len(r) {
			return append(out, strings.TrimRight(string(r[i:]), " ")), true
		}
		switch {
		case cut > i:
			out = append(out, strings.TrimRight(string(r[i:cut]), " "))
			i = cut
		case !hard:
			return nil, false
		case mode != labelFitWords:
			if j == i {
				return nil, false
			}
			out = append(out, string(r[i:j]))
			i = j
		default:
			end := j // Ende des Wortes: wenigstens drei Buchstaben kommen in die nächste Zeile
			for end < len(r) && r[end] != ' ' {
				end++
			}
			if hy > end-3 && end-3 > i {
				hy = end - 3
			}
			if hy <= i {
				return nil, false
			}
			hy = labelSyllable(r, i, hy)
			out = append(out, string(r[i:hy])+"-")
			i = hy
		}
		for i < len(r) && r[i] == ' ' {
			i++
		}
	}
}

const labelVowels = "aeiouyäöüáéíóúàèâêîôûăAEIOUYÄÖÜаеиоуАЕИОУıİ"

// labelSyllable rückt die Trennstelle eines langen Worts bis zu fünf Zeichen nach vorn, sodass die neue Zeile mit einem Mitlaut vor
// einem Selbstlaut beginnt („Hydraulik-komponenten“); „ch“, „ck“, „ph“, „th“ und „sch“ bleiben zusammen.
func labelSyllable(r []rune, from, at int) int {
	for i := at; i > at-6 && i-from >= 3 && i+1 < len(r); i-- {
		c, n := r[i], r[i+1]
		if strings.ContainsRune(labelVowels, c) || !unicode.IsLetter(c) || !unicode.IsLetter(r[i-1]) {
			continue
		}
		if strings.ContainsRune(labelVowels, n) {
			if c == 'h' && strings.ContainsRune("cCpPtT", r[i-1]) || c == 'k' && r[i-1] == 'c' {
				continue
			}
			if i-from >= 6 && strings.ContainsRune("mnlrw", c) && string(r[i-3:i]) == "sch" { // Temperatur-schmier
				return i - 3
			}
			return i
		}
		if (c == 'c' && n == 'h' || c == 's' && n == 'c') && i+2 < len(r) && r[i-1] != 's' {
			return i
		}
	}
	return at
}

// ── Ausgabe ───────────────────────────────────────────────────

const labelBaseline = 0.87 // Grundlinie unter der Oberkante der Zeile, Anteil der Schriftgröße

// fitPart: Browser – genau die gerechneten Zeilen, das Feld endet unter der letzten (dort sitzt die Linie).
func (e labelElement) fitPart(t string) labelPart {
	f := e.fit(t)
	h := f.Height()
	if e.Line {
		h += labelUnderH
	}
	css := fmt.Sprintf("left:%.2fmm;top:%.2fmm;width:%.2fmm;height:%.2fmm;", e.X, e.Y, e.W, h)
	if e.Rot != 0 { // gedreht wird um die Mitte des ganzen Felds
		css += fmt.Sprintf("transform:rotate(%ddeg);transform-origin:50%% %.2fmm;", e.Rot, e.H/2)
	}
	css += fmt.Sprintf("display:block;overflow:visible;white-space:pre;line-height:%.2f;font-size:%.2fpt;text-align:%s;", labelLineH, f.Size, e.Align)
	if e.Bold {
		css += "font-weight:700;"
	}
	if e.Mono {
		css += "font-family:'Courier New',monospace;"
	}
	if e.Line {
		css += "border-bottom:.3mm solid #000;"
	}
	return labelPart{Kind: "text", Style: template.CSS(css), Text: strings.Join(f.Lines, "\n")}
}

func drawFitPDF(p *fpdf.Fpdf, e labelElement, t, family, style string, x, y float64) {
	f := e.fit(t)
	p.SetFont(family, style, f.Size)
	mm := f.Size * labelPtMM
	for i, ln := range f.Lines {
		s := pdfText(p, ln)
		tx := x
		switch e.Align {
		case "center":
			tx += (e.W - p.GetStringWidth(s)) / 2
		case "right":
			tx += e.W - p.GetStringWidth(s)
		}
		p.Text(tx, y+(float64(i)*labelLineH+labelBaseline)*mm, s)
	}
	if e.Line {
		p.SetFillColor(0, 0, 0)
		p.Rect(x, y+f.Height()+0.2, e.W, 0.3, "F")
	}
}

// zplFitText: Schrift 0 des Druckers (schmal, halbfett). Ist eine Zeile trotzdem zu breit, wird die Schrift schmaler – der Umbruch
// bleibt derselbe wie in der Vorschau.
func zplFitText(b *bytes.Buffer, e labelElement, t, orient string, x, y, w, lineY int, k float64, z zebraSettings) {
	f := e.fit(t)
	fh := max(1, int(f.Size*k*float64(z.DPI)/72))
	fw := fh
	if e.Bold {
		fw = fh * 11 / 10
	}
	widest := 1.0
	for _, ln := range f.Lines {
		widest = math.Max(widest, float64(labelTextW([]rune(ln), true, false))*0.9/1000)
	}
	fw = max(1, min(fw, int(float64(w)/widest)))
	gap := int(math.Round(float64(fh) * (labelLineH - 1)))
	align := map[string]string{"left": "L", "center": "C", "right": "R"}[e.Align]
	fmt.Fprintf(b, "^FO%d,%d^A0%s,%d,%d^FB%d,%d,%d,%s^FD%s^FS", x, y, orient, fh, fw, w, len(f.Lines), gap, align, zplTextNL(strings.Join(f.Lines, "\n")))
	if e.Line && e.Rot == 0 {
		fmt.Fprintf(b, "^FO%d,%d^GB%d,%d,%d^FS", x, lineY+len(f.Lines)*(fh+gap)+mmToDots(0.2*k, z.DPI), w, 2, 2)
	}
}

// dymoFit: Größe und Zeilen für das TextObject; dort steht immer Arial, breite Buchstaben einer Nummer brauchen dann mehr Platz.
func (e labelElement) dymoFit(t string) (float64, string) {
	f := e.fit(t)
	size := f.Size
	if e.Mono {
		for _, ln := range f.Lines {
			if u := float64(labelTextW([]rune(ln), e.Bold, false)); u > 0 {
				size = math.Min(size, e.W*1000/(u*labelPtMM))
			}
		}
	}
	return size, strings.Join(f.Lines, "\n")
}
