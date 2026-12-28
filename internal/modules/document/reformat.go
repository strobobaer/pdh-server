package document

// Format umstellen (Designer-Umzug Paket 4): Lage und Breite der Objekte im Verhältnis der nutzbaren Breiten umrechnen. Höhen,
// senkrechte Lage, Kennungen, Reihenfolge, Ebenen und Sperren bleiben; kein Objekt geht verloren und keines ragt rechts über den
// Rand. Die Zeichenfläche rechnet genauso (pdh-designer-form.js, reformatList); beide prüfen dieselben Beispiele
// (testdata/reformat.json).

import (
	"math"
	"slices"

	"pdh/internal/modules/protocol"
)

// FormatKey: Schlüssel eines Formats in der Auswahl: a4p (hoch), a4l (quer), a3l.
func FormatKey(f Format) string {
	if f.Size == "" {
		return "a4p"
	}
	o := "p"
	if f.Orientation == "L" {
		o = "l"
	}
	return map[string]string{"A4": "a4", "A3": "a3"}[f.Size] + o
}

// FormatByKey: das Format einer Art zum Schlüssel; false, wenn die Art es nicht kennt.
func FormatByKey(k Kind, key string) (Format, bool) {
	for _, f := range kinds[k].Formats {
		if FormatKey(f) == key {
			return f, true
		}
	}
	return Format{}, false
}

// mmDown: auf Hundertstel nach unten. So bleiben aneinanderliegende Objekte aneinander und nichts wächst über den Rand.
func mmDown(v float64) float64 { return math.Floor(v*100+1e-4) / 100 }

func mmRound(v float64) float64 { return math.Round(v*100) / 100 }

// span: linker Rand und Breite eines Abschnitts nach dem Umrechnen. Was ganz oder fast ganz rechts neben der Seite läge, rückt nach
// innen; was eine Breite hatte, behält eine.
func span(x, w, f, limit float64) (float64, float64) {
	left := min(mmDown(x*f), limit)
	right := min(mmDown((x+w)*f), limit)
	width := mmRound(right - left)
	if w <= 0 {
		return left, width
	}
	if full := max(mmDown(w*f), 0.01); (x+w)*f > limit+0.01 && width < min(full, 1) {
		width = min(full, limit)
		left = mmRound(limit - width)
	} else if width <= 0 {
		width = 0.01
		left = min(left, mmRound(limit-width))
	}
	return left, width
}

// reformatList rechnet die Objekte eines Bereichs von der Breite from auf die Breite to um.
func reformatList(els []protocol.Element, from, to float64) []protocol.Element {
	out := slices.Clone(els)
	if from <= 0 || to <= 0 || from == to {
		return out
	}
	f := to / from
	for i, e := range els {
		out[i].X, out[i].W = span(e.X, e.W, f, to)
		if len(e.Columns) > 0 {
			cols, at := slices.Clone(e.Columns), 0.0
			for j, c := range cols {
				_, cols[j].W = span(at, c.W, f, math.Inf(1)) // breiter als die Seite bleibt breiter: keine Spalte verschwindet
				at += c.W
			}
			out[i].Columns = cols
		}
		if e.Type == protocol.ElRepeat && e.Gap > 0 {
			out[i].Gap = mmDown(e.Gap * f)
		}
	}
	// Wiederholbereiche mit mehreren Spalten: Rundungsreste gehen zulasten des Abstands, notfalls der Breite.
	owner := protocol.RepeatOf(els)
	for i, e := range els {
		if e.Type != protocol.ElRepeat || e.Cols < 2 {
			continue
		}
		r, n := &out[i], float64(e.Cols)
		if room := mmDown((to - r.X - n*r.W) / (n - 1)); r.Gap > room {
			r.Gap = max(room, 0)
		}
		if w := mmDown((to - r.X - (n-1)*r.Gap) / n); r.W > w && w > 0 {
			r.W = w
			for j := range els {
				if owner[j] == i && out[j].X+out[j].W > r.X+w {
					out[j].X = min(out[j].X, r.X+w)
					out[j].W = mmRound(r.X + w - out[j].X)
					if out[j].W <= 0 && els[j].W > 0 { // lag ganz neben der gekürzten Spalte
						out[j].X, out[j].W = mmRound(r.X+w-0.01), 0.01
					}
				}
			}
		}
	}
	return out
}

// Reformat stellt eine Definition auf ein anderes Format um. Die übergebene Definition bleibt unverändert. Sperren gelten für die
// Ableitungen, nicht für die Vorlage selbst: Auch gesperrte Objekte werden umgerechnet, wie auf der Zeichenfläche.
func Reformat(d Definition, to Format) Definition {
	from := d.width()
	margin := map[string]float64{}
	masters := slices.Clone(d.Masters)
	for i, m := range d.Masters {
		margin[m.Key] = m.Margin
		masters[i].Header = reformatList(m.Header, from-2*m.Margin, to.W-2*m.Margin)
		masters[i].Footer = reformatList(m.Footer, from-2*m.Margin, to.W-2*m.Margin)
	}
	pages := slices.Clone(d.Pages)
	for i, p := range d.Pages {
		m := margin[p.Master]
		pages[i].Body = reformatList(p.Body, from-2*m, to.W-2*m)
	}
	d.Format, d.Masters, d.Pages = to, masters, pages
	return d
}

// overRight: ragt das Objekt (ein Wiederholbereich mit allen Spalten) rechts über die nutzbare Breite hinaus?
func overRight(e protocol.Element, width float64) bool {
	n := float64(max(e.Cols, 1))
	return e.X+n*e.W+(n-1)*e.Gap > width+0.01
}

// flows: läuft das Objekt beim Drucken auf der nächsten Seite weiter? Alles andere muss auf eine Seite passen.
func flows(t string) bool {
	return t == protocol.ElText || t == protocol.ElTable || t == protocol.ElRepeat
}

// pageRest: was von der Seitenhöhe neben Kopf und Fuß nicht für den Inhalt bleibt (protocol, renderer.geometry).
const pageRest = 21.0

// LockedOverflow: passt etwas Gesperrtes nicht auf das Format? Gesperrte Objekte des Inhalts und, bei gesperrten Seitengestaltungen,
// Kopf und Fuß werden beim Umstellen einer Ableitung nicht umgerechnet; passen sie nicht, bleibt das Format. Einzelne Objekte in
// Kopf und Fuß lassen sich nicht sperren, nur beide als Ganzes. Die Zeichenfläche prüft gleich (reformatState).
func LockedOverflow(d Definition, masters bool) bool {
	byKey := map[string]Master{}
	for _, m := range d.Masters {
		byKey[m.Key] = m
		if !masters {
			continue
		}
		if m.HeaderH+m.FooterH > d.Format.H-20 { // wie Validate
			return true
		}
		for _, e := range slices.Concat(m.Header, m.Footer) {
			if overRight(e, d.width()-2*m.Margin) {
				return true
			}
		}
	}
	for _, p := range d.Pages {
		m := byKey[p.Master]
		for _, e := range p.Body {
			if e.Lock && (overRight(e, d.width()-2*m.Margin) || !flows(e.Type) && e.H > d.Format.H-pageRest-m.HeaderH-m.FooterH+0.01) {
				return true
			}
		}
	}
	return false
}

// OutsidePage: ragt irgendein Objekt rechts über die Seite hinaus?
func OutsidePage(d Definition) bool {
	margin := map[string]float64{}
	for _, m := range d.Masters {
		margin[m.Key] = m.Margin
		for _, e := range slices.Concat(m.Header, m.Footer) {
			if overRight(e, d.width()-2*m.Margin) {
				return true
			}
		}
	}
	for _, p := range d.Pages {
		for _, e := range p.Body {
			if overRight(e, d.width()-2*margin[p.Master]) {
				return true
			}
		}
	}
	return false
}
