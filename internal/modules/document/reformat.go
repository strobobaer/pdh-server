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

// span: linker Rand und Breite eines Abschnitts nach dem Umrechnen.
func span(x, w, f, limit float64) (float64, float64) {
	left := min(mmDown(x*f), limit)
	right := min(mmDown((x+w)*f), limit)
	return left, math.Round((right-left)*100) / 100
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
				_, cols[j].W = span(at, c.W, f, to)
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
					out[j].W = math.Round((r.X+w-out[j].X)*100) / 100
				}
			}
		}
	}
	return out
}

// Reformat stellt eine Definition auf ein anderes Format um. Die übergebene Definition bleibt unverändert.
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

// LockedOverflow: ragt ein gesperrtes Objekt über die Breite des Formats hinaus? Gesperrte Objekte (und bei gesperrten
// Seitengestaltungen Kopf und Fuß) werden beim Umstellen nicht umgerechnet; passen sie nicht, bleibt das Format.
func LockedOverflow(d Definition, masters bool) bool {
	over := func(els []protocol.Element, all bool, margin float64) bool {
		for _, e := range els {
			n := float64(max(e.Cols, 1))
			if (all || e.Lock) && e.X+n*e.W+(n-1)*e.Gap > d.width()-2*margin+0.01 {
				return true
			}
		}
		return false
	}
	margin := map[string]float64{}
	for _, m := range d.Masters {
		margin[m.Key] = m.Margin
		if masters && (over(m.Header, true, m.Margin) || over(m.Footer, true, m.Margin)) {
			return true
		}
	}
	for _, p := range d.Pages {
		if over(p.Body, false, margin[p.Master]) {
			return true
		}
	}
	return false
}
