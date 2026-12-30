package web

// Zeilen und Schriftgröße eines Etikettenfelds mit „kleinster Schrift“ (labelElement.Min). Alle Ausgaben – Browser, PDF, Zebra,
// DYMO und die Zeichenfläche (pdh-designer-label.js, fitText) – nehmen die hier gerechneten Zeilen; Go und JS rechnen gleich
// (testdata/label_fit.json, TestLabelFitFuzzJS). Reihenfolge: erlaubte Zeilen in voller Schrift, dann kleinere Schrift bis zur
// Mindestgröße, dann lange Wörter trennen, erst zuletzt „…“. Teile- und Seriennummern werden dafür noch kleiner, Pfade vorn gekürzt
// (das Ende nennt den Platz). Eine Zahl wird nie gekürzt: Passt sie nicht, fehlt sie ganz und „…“ steht an ihrer Stelle.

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
	labelNumberPt = 3.0       // eine Nummer, die nicht passt, wird bis hierher kleiner statt gekürzt; flache Felder ebenso
	labelFloorPt  = 1.0       // nie kleiner, auch nicht auf stark verkleinerten Karten
	labelFitEps   = 1e-6      // gegen Rundungsreste: Go und JS zählen gleich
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
	case labelJoins(r): // Akzent zum Zeichen davor; in der PDF-Schrift steht dafür ein Punkt
		return 278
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

// labelJoins: Das Zeichen gehört zum sichtbaren Zeichen davor (Akzent, Verbinder, Hautton, Flaggenkennung).
func labelJoins(r rune) bool {
	return unicode.Is(unicode.M, r) || r == 0x200D || r >= 0x1F3FB && r <= 0x1F3FF || r >= 0xE0020 && r <= 0xE007F
}

// labelGlyphs zerlegt einen Text in sichtbare Zeichen; nur dazwischen wird umgebrochen und gekürzt. Hinter
// einem Verbinder gehört nur ein Bildzeichen dazu.
func labelGlyphs(t string) [][]rune {
	rs := []rune(t)
	flag := func(i int) bool { return i < len(rs) && rs[i] >= 0x1F1E6 && rs[i] <= 0x1F1FF }
	var out [][]rune
	for i := 0; i < len(rs); {
		j := i + 1
		if flag(i) && flag(j) {
			j++
		}
		for j < len(rs) && (labelJoins(rs[j]) || rs[j-1] == 0x200D && rs[j] >= 0x2600) {
			j++
		}
		out = append(out, rs[i:j])
		i = j
	}
	return out
}

// labelFit: Ergebnis der Anpassung. Cut = etwas fehlt oder das Feld ist zu flach für die kleinste Schrift.
type labelFit struct {
	Size  float64
	Lines []string
	Cut   bool
}

// Height: Höhe der Zeilen in mm.
func (f labelFit) Height() float64 { return float64(len(f.Lines)) * f.Size * labelPtMM * labelLineH }

const (
	labelFitWords  = iota // Bezeichnung und übrige Texte
	labelFitNumber        // erst unter der kleinsten Schrift kürzen, ohne Trennstrich umbrechen
	labelFitPath          // vorn kürzen, ohne Trennstrich umbrechen
	labelFitQty           // Menge: die Zahl zählt, Einheit und Vorsatz fallen notfalls weg
)

func labelFitMode(key string) int {
	switch key {
	case "pn", "num", "no", "ean", "mpn", "ip":
		return labelFitNumber
	case "min", "qty", "lead":
		return labelFitQty
	}
	if isPathKey(key) {
		return labelFitPath
	}
	return labelFitWords
}

// Härte des Umbruchs.
const (
	labelWrapSoft  = iota // nur zwischen Wörtern
	labelWrapHard         // lange Wörter trennen, Zahlen nie
	labelWrapSplit        // nur Nummern: überall, auch in langen Ziffernfolgen
)

// fitted: Das Feld passt seine Schrift selbst an.
func (e labelElement) fitted() bool {
	return e.Min > 0 && e.Key != "qr" && e.Key != "logo" && (!isLabelExtraKey(e.Key) || e.Key == labelKeyXText)
}

// fitSeg: eine feste Zeile des Texts, einmal zerlegt und vermessen.
type fitSeg struct {
	g    [][]rune // sichtbare Zeichen
	c    []rune   // ihr Grundzeichen
	w    []int    // Breite bis vor Zeichen i
	in   []bool   // zwischen Zeichen i-1 und i steht das Innere einer Zahl
	end  []int    // Ende des Worts, in dem Zeichen i steht
	code []bool   // dieses Wort enthält Ziffern
}

func newFitSeg(t string, mode int, bold, mono bool) *fitSeg {
	g := labelGlyphs(t)
	n := len(g)
	s := &fitSeg{g: g, c: make([]rune, n), w: make([]int, n+1), in: make([]bool, n+1), end: make([]int, n), code: make([]bool, n)}
	for i, x := range g {
		s.c[i] = x[0]
		s.w[i+1] = s.w[i] + labelTextW(x, bold, mono)
	}
	for i := 0; i < n; {
		j, digits := i, false
		for j < n && s.c[j] != ' ' {
			digits = digits || s.digit(j)
			j++
		}
		for k := i; k < j; k++ {
			s.end[k], s.code[k] = j, digits
		}
		i = max(j, i+1)
	}
	for i := 0; i < n; i++ {
		if !s.digit(i) {
			continue
		}
		j := s.numberEnd(i, mode)
		s.in[i] = s.signed(i, mode)
		for k := i + 1; k < j; k++ {
			s.in[k] = true
		}
		i = j - 1
	}
	return s
}

func (s *fitSeg) digit(i int) bool { return i >= 0 && i < len(s.c) && unicode.IsDigit(s.c[i]) }

// sign: „-“ oder „+“ direkt vor einer Ziffer. Am Anfang einer Druckzeile sähe es immer wie ein Vorzeichen aus.
func (s *fitSeg) sign(i int) bool {
	return i < len(s.c) && strings.ContainsRune("+-−–±", s.c[i]) && s.digit(i+1)
}

// signed: Vor der Zahl bei i steht ein Vorzeichen, das dazugehört („-12,5“, nicht „15-20“ oder „A-12“; Nummern haben keins).
func (s *fitSeg) signed(i, mode int) bool {
	if mode == labelFitNumber || i == 0 || !s.sign(i-1) {
		return false
	}
	return i == 1 || strings.ContainsRune(" \u00A0\u202F(:=<>", s.c[i-2])
}

// numberEnd: Ende der Zahl, die bei i beginnt – mit Komma, Punkt und Bruchstrich, in Mengen auch mit Leerzeichen vor drei Ziffern.
// In Nummern und Codes zählt jede Ziffernfolge für sich.
func (s *fitSeg) numberEnd(i, mode int) int {
	for run := i; ; i++ {
		for s.digit(i) {
			i++
		}
		if mode == labelFitNumber || !s.digit(i+1) {
			return i
		}
		switch c := s.c[i]; {
		case c == '.', c == ',', c == '/' && mode != labelFitPath:
		case mode == labelFitQty && (c == ' ' || c == 0xA0 || c == 0x202F) && i-run <= 3 && s.digit(i+2) && s.digit(i+3) && !s.digit(i+4):
		default:
			return i
		}
		run = i + 1
	}
}

func (s *fitSeg) str(a, b int) string {
	var out strings.Builder
	for _, x := range s.g[a:b] {
		out.WriteString(string(x))
	}
	return out.String()
}

// breakBefore: vor Zeichen i darf umgebrochen werden (nach Leerzeichen, Binde- und Schrägstrich; in Nummern auch nach Punkt und
// Unterstrich), aber nie in einer Zahl.
func (s *fitSeg) breakBefore(i, mode int) bool {
	p := s.c[i-1]
	switch {
	case s.in[i] || s.c[i] == ' ':
		return false
	case p == ' ':
		return true
	case mode != labelFitNumber && s.sign(i):
		return false
	case (mode == labelFitWords || mode == labelFitQty) && (p == '-' || p == '/'):
		return i >= 3 && s.c[i-2] != ' ' && !(s.digit(i-2) && s.digit(i))
	case mode == labelFitNumber:
		return p == '-' || p == '/' || p == '.' || p == '_'
	}
	return p == '-' || p == '/'
}

// fitLine: Zeichen a bis b eines Abschnitts als Druckzeile.
type fitLine struct {
	s      *fitSeg
	a, b   int
	hyphen bool
}

func (l fitLine) String() string {
	t := strings.TrimRight(l.s.str(l.a, l.b), " ")
	if l.hyphen {
		t += "-"
	}
	return t
}

// wrap hängt Druckzeilen von höchstens units Breite ab Zeichen i an out an, höchstens bis limit Zeilen. stop ist -1, wenn alles
// untergebracht ist, sonst das erste Zeichen, das fehlt.
func (s *fitSeg) wrap(out []fitLine, i int, units float64, hyphen, mode, level, limit int) (lines []fitLine, stop int) {
	n := len(s.c)
	units += labelFitEps
	for len(out) < limit {
		j, cut, hy := i, 0, i
		for j < n && (s.c[j] == ' ' || float64(s.w[j+1]-s.w[i]) <= units) {
			j++
			if float64(s.w[j]-s.w[i]+hyphen) <= units {
				hy = j
			}
			if j < n && s.breakBefore(j, mode) {
				cut = j
			}
		}
		if j == n {
			return append(out, fitLine{s: s, a: i, b: n}), -1
		}
		to, dash := cut, false
		switch {
		case cut > i:
		case level == labelWrapSoft:
			return out, i
		case level == labelWrapSplit:
			to = j
		case mode == labelFitNumber, mode == labelFitPath, s.code[j]: // Codes ohne Trennstrich: er sähe aus wie ein Teil davon
			for to = j; to > i && (s.in[to] || mode != labelFitNumber && s.sign(to)); {
				to--
			}
		default:
			most := min(hy, s.end[j]-1)
			if e := s.end[j] - 3; hy > e && e > i { // wenigstens drei Buchstaben kommen in die nächste Zeile
				hy = e
			}
			to = hy
			if hy > i {
				to, dash = labelSyllable(s.c, i, hy, most), true
			}
		}
		if to <= i {
			return out, i
		}
		out = append(out, fitLine{s, i, to, dash})
		for i = to; i < n && s.c[i] == ' '; {
			i++
		}
	}
	return out, i
}

func (e labelElement) fit(t string) labelFit {
	mode := labelFitMode(e.Key)
	var segs []*fitSeg
	for _, s := range strings.Split(t, "\n") {
		segs = append(segs, newFitSeg(s, mode, e.Bold, e.Mono))
	}
	maxLines := e.lineCount(t)
	h := e.H + 0.05
	if e.Line {
		h -= labelUnderH
	}
	hyphen, dots, space := labelCharW('-', e.Bold, e.Mono), labelCharW('…', e.Bold, e.Mono), labelCharW(' ', e.Bold, e.Mono)
	low := math.Max(labelFloorPt, math.Min(e.Min, e.Size))
	floor := math.Min(low, labelNumberPt)
	rows := func(size float64) int {
		return min(maxLines, int(math.Max(0, h/(size*labelPtMM*labelLineH)+labelFitEps)))
	}
	units := func(size float64) float64 { return (e.W - 0.1) / (size * labelPtMM) * 1000 }
	// wrap: Abschnitte ab Zeichen from des ersten; ok = alles steht in höchstens n Zeilen.
	wrap := func(segs []*fitSeg, from int, size float64, level, n int) (out []fitLine, ok bool) {
		for _, s := range segs {
			var stop int
			if out, stop = s.wrap(out, from, units(size), hyphen, mode, level, n); stop >= 0 {
				return out, false
			}
			from = 0
		}
		return out, true
	}
	done := func(size float64, lines []fitLine, cut bool) labelFit {
		f := labelFit{Size: size, Cut: cut}
		for _, l := range lines {
			f.Lines = append(f.Lines, l.String())
		}
		return f
	}
	levels, hard := []int{labelWrapSoft, labelWrapHard}, labelWrapHard
	if mode == labelFitNumber {
		levels, hard = append(levels, labelWrapSplit), labelWrapSplit
	}
	for _, level := range levels {
		for i := 0; ; i++ {
			size := math.Max(low, e.Size-float64(i)*labelFitStep)
			if l, ok := wrap(segs, 0, size, level, rows(size)); ok {
				return done(size, l, false)
			}
			if size <= low {
				break
			}
		}
	}
	if mode == labelFitNumber {
		for size := low; size > floor; {
			size = math.Max(floor, size-labelFitStep)
			if l, ok := wrap(segs, 0, size, hard, rows(size)); ok {
				return done(size, l, false)
			}
		}
		low = floor
	}
	flat := false
	if rows(low) < 1 { // das Feld ist flacher als eine Zeile in der kleinsten Schrift
		low = math.Max(floor, h/(labelPtMM*labelLineH))
		flat = rows(low) < 1
	}
	n := max(1, rows(low))
	if l, ok := wrap(segs, 0, low, hard, n); ok {
		return done(low, l, flat)
	}
	room := units(low) + labelFitEps
	none := labelFit{Size: math.Max(floor, math.Min(low, (e.W-0.1)*1000/(float64(dots)*labelPtMM))), Lines: []string{"…"}, Cut: true}
	// cutEnd kürzt hinten und nennt das Ende dessen, was noch dasteht. Nach einer ganzen Zahl steht „…“ mit Abstand.
	cutEnd := func(segs []*fitSeg, from int) (labelFit, fitLine) {
		l, _ := wrap(segs, from, low, labelWrapHard, n)
		if len(l) == 0 {
			return none, fitLine{}
		}
		last := l[len(l)-1]
		s, end := last.s, "…"
		for ; last.b > last.a; last.b-- {
			if s.in[last.b] || strings.ContainsRune(" -–", s.c[last.b-1]) {
				continue
			}
			w := dots
			if end = "…"; s.digit(last.b - 1) {
				w, end = w+space, " …"
			}
			if float64(s.w[last.b]-s.w[last.a]+w) <= room {
				break
			}
		}
		if last.b == last.a {
			if end = "…"; len(l) == 1 {
				return none, last
			}
		}
		f := done(low, l[:len(l)-1], true)
		f.Lines = append(f.Lines, s.str(last.a, last.b)+end)
		return f, last
	}
	switch mode {
	case labelFitPath:
		var l []fitLine
		for _, s := range segs {
			for i := 0; i >= 0; {
				if l, i = s.wrap(l, i, units(low), hyphen, mode, labelWrapHard, math.MaxInt); i >= 0 { // eine Zahl, breiter als das Feld: nur, was danach kommt
					l = nil
					for i++; s.in[i]; {
						i++
					}
				}
			}
		}
		l = l[max(0, len(l)-n):]
		first := l[0]
		s, start := first.s, "…"
		for ; first.a < first.b; first.a++ {
			if s.in[first.a] || s.c[first.a] == ' ' || s.sign(first.a) && !s.in[first.a+1] {
				continue
			}
			w := dots
			if start = "…"; s.digit(first.a) || s.in[first.a+1] {
				w, start = w+space, "… "
			}
			if float64(s.w[first.b]-s.w[first.a]+w) <= room {
				break
			}
		}
		if first.a == first.b {
			if start = "…"; len(l) == 1 {
				return none
			}
		}
		f := done(low, l, true)
		f.Lines[0] = start + first.String()
		return f
	case labelFitQty:
		for k, s := range segs {
			p := 0
			for p < len(s.c) && !s.digit(p) {
				p++
			}
			if p == len(s.c) {
				continue
			}
			q := s.numberEnd(p, mode)
			if s.in[p] { // samt Vorzeichen
				p--
			}
			whole := func(l fitLine) bool { // die Zahl steht ganz da
				for _, x := range segs[k+1:] {
					if l.s == x {
						return true
					}
				}
				return l.s == s && l.b >= q
			}
			if f, l := cutEnd(segs, 0); whole(l) {
				return f
			}
			if l, ok := wrap(segs[k:], p, low, labelWrapHard, n); ok {
				return done(low, l, true)
			}
			if f, l := cutEnd(segs[k:], p); whole(l) {
				return f
			}
			for size := low; ; size = math.Max(floor, size-labelFitStep) {
				if float64(s.w[q]-s.w[p]) <= units(size)+labelFitEps {
					return done(size, []fitLine{{s: s, a: p, b: q}}, true)
				}
				if size <= floor {
					return none
				}
			}
		}
	}
	f, _ := cutEnd(segs, 0)
	return f
}

// labelClip kürzt auf höchstens n Zeichen samt „…“, nie in einer Zahl (Einstellung „höchstens … Zeichen“ in Feldern mit Mindestgröße).
func labelClip(t, key string, n int) string {
	s := newFitSeg(t, labelFitMode(key), false, false)
	if len(s.c) <= n {
		return t
	}
	for k := n - 1; k > 0; k-- {
		switch {
		case s.in[k]:
		case !s.digit(k - 1):
			return s.str(0, k) + "…"
		case k+2 <= n: // nach einer Zahl mit Abstand, der mitzählt
			return s.str(0, k) + " …"
		}
	}
	return "…"
}

const labelVowels = "aeiouyäöüáéíóúàèâêîôûăAEIOUYÄÖÜаеиоуАЕИОУıİ"

// labelSyllable rückt die Trennstelle eines langen Worts bis zu fünf Zeichen nach vorn, sodass die neue Zeile mit einem Mitlaut vor
// einem Selbstlaut beginnt („Hydraulik-komponenten“); „ch“, „ck“, „ph“, „th“ und „sch“ bleiben zusammen, groß wie klein.
// most: letzte Stelle, bis zu der die Zeile samt Trennstrich noch passt. Das Ergebnis liegt immer hinter from.
func labelSyllable(r []rune, from, at, most int) int {
	for i := at; i > at-6 && i-from >= 3 && i+1 < len(r); i-- {
		c, n, p := unicode.ToLower(r[i]), unicode.ToLower(r[i+1]), unicode.ToLower(r[i-1])
		if a, _ := labelGroupAt(r, i); a >= 0 || strings.ContainsRune(labelVowels, r[i]) || !unicode.IsLetter(r[i]) || !unicode.IsLetter(r[i-1]) {
			continue
		}
		if strings.ContainsRune(labelVowels, r[i+1]) {
			if c == 'h' && (p == 'p' || p == 't') {
				continue
			}
			if strings.ContainsRune("mnlrw", c) && strings.ToLower(string(r[i-3:i])) == "sch" {
				if i-from >= 6 { // Temperatur-schmier
					return i - 3
				}
				if i-from == 3 { // „Sch-“ allein in einer Zeile
					continue
				}
			}
			return i
		}
		if (c == 'c' && n == 'h' || c == 's' && n == 'c') && i+2 < len(r) && p != 's' {
			return i
		}
	}
	return labelKeepGroup(r, from, at, most)
}

// labelGroupAt: Anfang und Ende von „sch“, „ch“ oder „ck“, wenn die Stelle i mitten darin liegt; sonst -1.
func labelGroupAt(r []rune, i int) (int, int) {
	for _, g := range []string{"sch", "ch", "ck"} {
		for d := 1; d < len(g); d++ {
			if a := i - d; a >= 0 && a+len(g) <= len(r) && strings.ToLower(string(r[a:a+len(g)])) == g {
				return a, a + len(g)
			}
		}
	}
	return -1, -1
}

// labelKeepGroup: „sch“, „ch“ und „ck“ bleiben auch zusammen, wenn keine Silbe passt – die Gruppe kommt ganz in die neue Zeile oder,
// wenn die Zeile mit ihr beginnt, ganz in diese. Nur wenn sie allein schon zu breit ist, wird sie getrennt (sonst ginge es nicht weiter).
func labelKeepGroup(r []rune, from, at, most int) int {
	a, e := labelGroupAt(r, at)
	switch {
	case a > from:
		return a
	case a >= 0 && e <= most:
		return e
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
		s := labelPDFText(p, ln)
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
