package web

import (
	"errors"
	"fmt"
	"strings"
)

// Code 128 (ISO/IEC 15417) für den Etiketten-Designer. Nur druckbares ASCII (32–126), höchstens
// 40 Zeichen. Reine Ziffernfolgen gerader Länge ab 4 Stellen laufen im Zeichensatz C (halb so
// breit), alles andere im Zeichensatz B. Die Breiten sind je Zeichen 6 Werte (Strich, Lücke, …)
// mit Summe 11 Modulen; das Stoppzeichen hat 7 Werte (13 Module).

const (
	code128StartB = 104
	code128StartC = 105
	code128Stop   = 106
	code128Max    = 40
)

var code128Patterns = [107]string{
	"212222", "222122", "222221", "121223", "121322", "131222", "122213", "122312", "132212", "221213",
	"221312", "231212", "112232", "122132", "122231", "113222", "123122", "123221", "223211", "221132",
	"221231", "213212", "223112", "312131", "311222", "321122", "321221", "312212", "322112", "322211",
	"212123", "212321", "232121", "111323", "131123", "131321", "112313", "132113", "132311", "211313",
	"231113", "231311", "112133", "112331", "132131", "113123", "113321", "133121", "313121", "211331",
	"231131", "213113", "213311", "213131", "311123", "311321", "331121", "312113", "312311", "332111",
	"314111", "221411", "431111", "111224", "111422", "121124", "121421", "141122", "141221", "112214",
	"112412", "122114", "122411", "142112", "142211", "241211", "221114", "413111", "241112", "134111",
	"111242", "121142", "121241", "114212", "124112", "124211", "411212", "421112", "421211", "212141",
	"214121", "412121", "111143", "111341", "131141", "114113", "114311", "411113", "411311", "113141",
	"114131", "311141", "411131", "211412", "211214", "211232", "2331112",
}

var errBarcodeText = errors.New("Barcode: nur Zeichen 32–126, höchstens 40")

// code128Symbols liefert die Zeichenwerte samt Startzeichen, Prüfzeichen und Stopp.
func code128Symbols(s string) ([]int, error) {
	if s == "" || len(s) > code128Max {
		return nil, errBarcodeText
	}
	digits := len(s) >= 4 && len(s)%2 == 0
	for i := 0; i < len(s); i++ {
		if s[i] < 32 || s[i] > 126 {
			return nil, errBarcodeText
		}
		if s[i] < '0' || s[i] > '9' {
			digits = false
		}
	}
	var sym []int
	if digits {
		sym = append(sym, code128StartC)
		for i := 0; i < len(s); i += 2 {
			sym = append(sym, int(s[i]-'0')*10+int(s[i+1]-'0'))
		}
	} else {
		sym = append(sym, code128StartB)
		for i := 0; i < len(s); i++ {
			sym = append(sym, int(s[i])-32)
		}
	}
	sum := sym[0]
	for i := 1; i < len(sym); i++ {
		sum += i * sym[i]
	}
	sym = append(sym, sum%103, code128Stop)
	return sym, nil
}

// code128Widths: Breiten in Modulen, abwechselnd Strich/Lücke, beginnend mit einem Strich.
func code128Widths(s string) ([]int, error) {
	sym, err := code128Symbols(s)
	if err != nil {
		return nil, err
	}
	var w []int
	for _, v := range sym {
		for _, c := range code128Patterns[v] {
			w = append(w, int(c-'0'))
		}
	}
	return w, nil
}

// code128Modules: Gesamtbreite in Modulen ohne Ruhezone.
func code128Modules(widths []int) int {
	n := 0
	for _, w := range widths {
		n += w
	}
	return n
}

type barRect struct{ X, W int } // Strich ab Modul X, W Module breit

// code128Bars: die Striche in Modulen (Ruhezone nicht enthalten).
func code128Bars(s string) (bars []barRect, modules int, err error) {
	w, err := code128Widths(s)
	if err != nil {
		return nil, 0, err
	}
	x := 0
	for i, n := range w {
		if i%2 == 0 {
			bars = append(bars, barRect{X: x, W: n})
		}
		x += n
	}
	return bars, x, nil
}

// barcodeQuiet: Ruhezone vor und hinter dem Code in Modulen.
const barcodeQuiet = 10

// barcodeValue: der zu kodierende Text eines Barcode-Elements. Zeichen außerhalb 32–126 werden
// weggelassen, bei mehr als 40 Zeichen gekürzt.
func (e labelElement) barcodeValue(it labelItem) string {
	v := e.Text
	if e.Src != "" {
		v = (labelElement{Key: e.Src}).text(it)
	}
	var b strings.Builder
	for _, r := range v {
		if r >= 32 && r <= 126 && b.Len() < code128Max {
			b.WriteRune(r)
		}
	}
	return strings.TrimSpace(b.String())
}

// barcodeSVG: die Striche als SVG (viewBox in Modulen, Ruhezone eingerechnet).
func barcodeSVG(value string) (string, bool) {
	bars, n, err := code128Bars(value)
	if err != nil {
		return "", false
	}
	total := n + 2*barcodeQuiet
	var b strings.Builder
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d 1" preserveAspectRatio="none" shape-rendering="crispEdges">`, total)
	for _, r := range bars {
		fmt.Fprintf(&b, `<rect x="%d" y="0" width="%d" height="1" fill="#000"/>`, r.X+barcodeQuiet, r.W)
	}
	b.WriteString(`</svg>`)
	return b.String(), true
}
