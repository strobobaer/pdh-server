package web

// Aufteilung der mitgelieferten Etiketten: QR-Code links (quer) oder unten (hoch), daneben Zeilen, deren Höhe so gerechnet ist, dass
// jede in der kleinsten Schrift die nötigen Zeilen fasst. Bleibt Platz, wird die Schrift größer. Die Texte passt label_fit.go ein.

import "math"

// Kleinste Schrift: Hauptzeile (Lagerplatz, Name, Bezeichnung) 7 pt – aus Armlänge lesbar; Nummern und Nebenzeilen 6 pt – die
// übliche Untergrenze für gedruckten Text und bei 203 dpi noch 17 Punkte hoch.
const (
	labelMinHead = 7.0
	labelMinSide = 6.0
)

// QR-Code: freier Rand zum Text. Der Code selbst hat in PDF und auf dem Zebra nur ein Modul Rand in seinem Feld.
const (
	labelPad      = 1.5
	labelTextPad  = 1.1 // Text oben und unten: jede Zeile hat schon etwas Luft in ihrer Höhe
	labelUnderPad = 1.2 // QR-Code unten: Abstand zum Rand
	labelQRGap    = 2.3
	labelMinText  = 22.5 // schmaler wird die Textspalte neben dem QR-Code nicht
)

type fitRow struct {
	key              string
	pt, min          float64
	nom, need, lines int // Zeilen in voller Schrift, in der kleinsten Schrift mindestens, höchstens
	bold, mono, line bool
	prefix           string
	share            float64 // Anteil an der Breite; die nächste Zeile steht rechts daneben
	hidden           string  // ausgeblendetes Feld an derselben Stelle
	least            float64 // Mindesthöhe, etwa neben dem Logo
}

func (r fitRow) low() float64 {
	h := float64(r.need) * r.min * labelPtMM * labelLineH
	if r.line {
		h += labelUnderH
	}
	return math.Max(r.least, math.Ceil(h*100-0.01)/100)
}

func (r fitRow) want(k float64) float64 {
	h := math.Max(float64(r.nom)*r.pt*k, float64(r.lines)*r.min) * labelPtMM * labelLineH
	if r.line {
		h += labelUnderH
	}
	return math.Max(r.low(), math.Ceil(h*100-0.01)/100)
}

// fitGrow: Platz, der über eine Zeile je Feld hinaus da ist, geht in dieser Reihenfolge an: ein Feld ergänzen (add) oder ihm weitere
// Zeilen in der kleinsten Schrift sichern (need). „pair“: die beiden nebeneinander stehenden Felder – schmal untereinander, sonst
// zweizeilig. „logo“: das Firmenlogo über den Texten.
type fitGrow struct {
	key  string
	need int
}

var partGrow = []fitGrow{{"path", 1}, {"path", 2}, {"name", 3}, {"pair", 2}, {"pn", 2}, {"name", 4}, {"path", 3}, {"logo", 1}, {"cat", 1}, {"loc", 2},
	{"path", 4}, {"name", 5}, {"mf", 2}, {"cat", 2}, {"path", 5}, {"name", 6}, {"mf", 3}}

// partGrowNarrow: In einer schmalen Spalte steht ein üblicher Platzname („ZZ-499 Regal 12 Platz 3“) nicht in einer Zeile – seine zweite
// Zeile geht dort vor weiteren Zeilen des Lagerpfads, aber nicht zulasten der Bezeichnung.
var partGrowNarrow = []fitGrow{{"path", 1}, {"path", 2}, {"name", 3}, {"pair", 2}, {"pn", 2}, {"name", 4}, {"loc", 2}, {"path", 3}, {"logo", 1}, {"cat", 1},
	{"path", 4}, {"name", 5}, {"mf", 2}, {"cat", 2}, {"path", 5}, {"name", 6}, {"mf", 3}}

var assetGrow = []fitGrow{{"pair", 2}, {"type", 2}, {"name", 2}, {"path", 1}, {"num", 2}, {"path", 2}, {"logo", 1}, {"type", 3}, {"name", 3}, {"path", 3}, {"type", 4}, {"path", 4},
	{"name", 4}, {"path", 5}, {"type", 5}}

// toolGrow: Beim Werkzeug sagt die Bezeichnung das meiste („Kreissägeblatt HM 350 × 3,2 Z84“) – ihre Zeilen gehen vor.
var toolGrow = []fitGrow{{"name", 2}, {"pair", 2}, {"name", 3}, {"path", 1}, {"path", 2}, {"type", 2}, {"num", 2}, {"logo", 1}, {"type", 3}, {"path", 3}, {"name", 4},
	{"type", 4}, {"path", 4}, {"path", 5}, {"type", 5}}

const labelPairW = 30.0 // schmaler stehen „Hersteller | Mindestmenge“ und „Störung? | QR scannen“ untereinander

func partRows(s labelSize) []fitRow {
	pt := func(c, n float64) float64 {
		if s.Compact {
			return c
		}
		return n
	}
	return []fitRow{
		{key: "loc", pt: pt(9, 11), min: labelMinHead, nom: 1, need: 1, bold: true, line: true},
		{key: "path", pt: pt(6, 6.5), min: labelMinSide, nom: 1, hidden: "infra"},
		{key: "name", pt: pt(8, 9), min: labelMinHead, nom: 2, need: 2, bold: true, hidden: "text"},
		{key: "cat", pt: 6, min: labelMinSide, nom: 1},
		{key: "pn", pt: pt(8.5, 10.5), min: labelMinSide, nom: 1, need: 1, bold: true, mono: true, hidden: "mpn"},
		{key: "mf", pt: pt(6.5, 7.5), min: labelMinSide, nom: 1, need: 1, bold: true, share: 0.5, hidden: "ean"},
		{key: "min", pt: pt(6.5, 7.5), min: labelMinSide, nom: 1, need: 1, bold: true, prefix: "Min "},
	}
}

func assetRows(kind string, s labelSize) []fitRow {
	pt := func(c, n float64) float64 {
		if s.Compact {
			return c
		}
		return n
	}
	rows := []fitRow{
		{key: "name", pt: pt(9, 11), min: labelMinHead, nom: 1, need: 1, bold: true, line: true},
		{key: "type", pt: pt(7.5, 8.5), min: labelMinSide, nom: 2, need: 1, bold: true, hidden: "text"},
		{key: "path", pt: pt(6, 6.5), min: labelMinSide, nom: 1},
		{key: "numkey", pt: 6, min: labelMinSide, nom: 1, need: 1},
		{key: "num", pt: pt(9, 10.5), min: labelMinSide, nom: 1, need: 1, bold: true, mono: true},
		{key: "hintkey", pt: 6, min: labelMinSide, nom: 1, need: 1, share: 0.42},
		{key: "hint", pt: pt(7.5, 9), min: labelMinSide, nom: 1, need: 1, bold: true},
	}
	switch kind {
	case "it":
		rows[3].hidden = "ip"
	case "tool":
		rows[3].hidden, rows[2].hidden = "maker", "dims"
	}
	return rows
}

// kanbanRows: Die Karte hängt am Regal und wird aus größerem Abstand gelesen – Bezeichnung und Menge nie unter 12 pt, sonst 9 pt.
func kanbanRows() []fitRow {
	return []fitRow{
		{key: "no", pt: 20, min: 14, nom: 1, need: 1, lines: 1, bold: true, least: 7, prefix: "Kanban-Karte "},
		{key: "name", pt: 16, min: 12, nom: 2, need: 3, lines: 3, bold: true},
		{key: "pn", pt: 13, min: 10, nom: 1, need: 2, lines: 2, mono: true},
		{key: "qty", pt: 15, min: 12, nom: 1, need: 2, lines: 2, bold: true, prefix: "Menge je Behälter: "},
		{key: "path", pt: 10.5, min: 9, nom: 1, need: 2, lines: 3, prefix: "Lagerplatz: ", hidden: "infra"},
		{key: "supplier", pt: 10.5, min: 9, nom: 1, need: 2, lines: 2, prefix: "Lieferant: "},
		{key: "contract", pt: 10.5, min: 9, nom: 1, need: 2, lines: 2, prefix: "Rahmenvertrag: "},
		{key: "lead", pt: 10.5, min: 9, nom: 1, need: 1, lines: 1, prefix: "Lieferzeit: "},
		{key: "notes", pt: 10.5, min: 9, nom: 1, need: 3, lines: 4, prefix: "Hinweis: "},
	}
}

// placeFitRows verteilt die Zeilen auf das Feld (x, y, w, height); false = passt auch in der kleinsten Schrift nicht.
func placeFitRows(rows []fitRow, x, y, w, height float64) ([]labelElement, bool) {
	const gap = 0.1
	type band struct {
		rows      []fitRow
		low, size float64
	}
	var bands []band
	rows = append([]fitRow(nil), rows...)
	for i := range rows {
		rows[i].lines = max(rows[i].lines, rows[i].need, 1)
	}
	for i := 0; i < len(rows); i++ {
		b := band{rows: rows[i : i+1], low: rows[i].low()}
		if rows[i].share > 0 && i+1 < len(rows) {
			b = band{rows: rows[i : i+2], low: math.Max(rows[i].low(), rows[i+1].low())}
			i++
		}
		bands = append(bands, b)
	}
	want := func(b band, k float64) float64 {
		h := b.low
		for _, r := range b.rows {
			h = math.Max(h, r.want(k))
		}
		return h
	}
	low, free := 0.0, height-gap*float64(len(bands)-1)
	for _, b := range bands {
		low += b.low
	}
	if low > free+0.001 {
		return nil, false
	}
	total := func(k float64) (h float64) {
		for _, b := range bands {
			h += want(b, k)
		}
		return
	}
	k := 1.8 // größer als das 1,8-Fache wird die Schrift nicht
	for k > 1 && total(k) > free {
		k -= 0.05
	}
	k = math.Max(1, k)
	share := 1.0
	if t := total(k); t > free {
		share = (free - low) / (t - low)
	}
	used := 0.0
	for i := range bands {
		b := &bands[i]
		b.size = math.Floor((b.low+(want(*b, k)-b.low)*share)*100+0.001) / 100
		used += b.size
	}
	space := gap
	if len(bands) > 1 { // Rest zwischen die Zeilen
		space = math.Min(1.5, gap+math.Floor(math.Max(0, free-used)/float64(len(bands)-1)*100)/100)
	}
	var out []labelElement
	for _, b := range bands {
		bx := x
		for i, r := range b.rows {
			e := labelElement{Key: r.key, X: bx, Y: y, W: w, H: b.size, Size: math.Round(r.pt*k*10) / 10, Min: r.min, Bold: r.bold, Mono: r.mono,
				Line: r.line, Lines: r.lines, Prefix: r.prefix, Visible: true}
			if len(b.rows) == 2 {
				e.W = math.Floor(w*b.rows[0].share*10) / 10
				if i == 1 {
					e.W = w - e.W
					e.Align = "right"
				}
				bx += e.W
			}
			// die Schrift ist nie höher als das Feld
			hh := b.size
			if r.line {
				hh -= labelUnderH
			}
			e.Size = math.Max(e.Min, math.Min(e.Size, math.Floor(hh/(labelPtMM*labelLineH)*10)/10))
			switch r.key { // eine übliche Nummer steht in einer Zeile
			case "num":
				e.Size = math.Min(e.Size, math.Floor(w/numberMMPerPt*10)/10)
			case "pn":
				if r.mono && r.bold {
					e.Size = math.Min(e.Size, math.Floor(w/partNumberMMPerPt*10)/10)
				}
			}
			e.Size = math.Max(e.Min, e.Size)
			out = append(out, e)
			if r.hidden != "" {
				h := labelElement{Key: r.hidden, X: x, Y: y, W: w, H: b.size, Size: labelMinSide, Min: labelMinSide, Lines: 2, Mono: r.hidden == "ean" || r.hidden == "ip"}
				switch r.hidden {
				case "ip":
					h.Prefix = "IP "
				case "infra":
					if r.min > labelMinSide { // Kanban-Karte
						h.Size, h.Min, h.Prefix = r.pt, r.min, "Anlage: "
					}
				case "text":
					h.Text = "Freitext"
				}
				out = append(out, h)
			}
		}
		y = math.Round((y+b.size+space)*100) / 100
	}
	return out, true
}

// fitLabelLayout: Lagerplatz-, Anlagen- und IT-Etikett. false = die Größe ist dafür zu klein.
func fitLabelLayout(kind string, s labelSize) (labelLayout, bool) {
	if l, ok := fitLabelSide(kind, s, stacked(s)); ok {
		return l, true
	}
	return fitLabelSide(kind, s, !stacked(s))
}

// fitLabelSide: QR-Code links oder (under) unter den Texten.
func fitLabelSide(kind string, s labelSize, under bool) (labelLayout, bool) {
	q := math.Min(s.H-2*labelPad, s.W-2*labelPad-labelQRGap-labelMinText)
	x, y := labelPad+q+labelQRGap, labelPad
	w, h := s.W-x-labelPad, s.H-2*labelPad
	qr := labelElement{Key: "qr", X: labelPad, Y: labelPad, W: q, H: q, Visible: true}
	if under {
		q = math.Min(s.W-2*labelPad, s.H*0.45)
		qr = labelElement{Key: "qr", X: (s.W - q) / 2, Y: s.H - labelUnderPad - q, W: q, H: q, Visible: true}
		x, w, h = labelPad, s.W-2*labelPad, s.H-q-labelPad-labelUnderPad-labelQRGap
	}
	if q < 10 {
		return labelLayout{}, false
	}
	y, h = labelTextPad, h+labelPad-labelTextPad
	if !under {
		h += labelPad - labelTextPad
	}
	rows, grow := assetRows(kind, s), assetGrow
	if kind == "part" {
		rows, grow = partRows(s), partGrow
		if w < labelPairW {
			grow = partGrowNarrow
		}
	}
	if kind == "tool" {
		grow = toolGrow
	}
	wide := w >= 36 // das Logo steht neben der ersten Zeile, sonst darüber
	logo, top := !s.Compact && wide, 0.0
	if logo {
		rows[0].least = 4
	}
	place := func(rows []fitRow, top float64) ([]labelElement, bool) {
		var shown []fitRow
		for _, r := range rows {
			if r.need > 0 {
				shown = append(shown, r)
			}
		}
		return placeFitRows(shown, x, y+top, w, h-top)
	}
	el, ok := place(rows, 0)
	if !ok && logo {
		rows[0].least, logo = 0, false
		el, ok = place(rows, 0)
	}
	if !ok {
		return labelLayout{}, false
	}
	for _, g := range grow {
		more, t := append([]fitRow(nil), rows...), top
		switch {
		case g.key == "logo":
			if s.Compact || wide {
				continue
			}
			t = 4
		case s.Compact && (g.key == "cat" || g.key == "path" && kind != "part"): // kompakt ohne Kategorie und Anlagenpfad, wie bisher
			continue
		case g.key == "pair":
			for i := range more {
				if more[i].share > 0 {
					if w < labelPairW {
						more[i].share = 0
					} else {
						more[i].need, more[i+1].need = g.need, g.need
					}
				}
			}
		default:
			for i := range more {
				if more[i].key == g.key {
					more[i].need = g.need
				}
			}
		}
		if e, ok := place(more, t); ok {
			el, rows, top = e, more, t
		}
	}
	el = append([]labelElement{qr}, el...)
	if logo || top > 0 {
		el = append(el, labelElement{Key: "logo", X: x + w - 12, Y: labelPad, W: 12, H: 3.6, Visible: true})
		if wide {
			el[1].W = w - 12.5
		}
	}
	return labelLayout{Size: s.Key, Elements: el}, true
}

// kanbanCardLayout: hochkant 90 × 128 mm (QR-Code unten rechts) oder quer (QR-Code links, der Hinweis darunter).
func kanbanCardLayout(s labelSize) labelLayout {
	var el []labelElement
	if s.W > s.H {
		const pad, gap = 3.0, 3.0
		q := math.Min(s.H-2*pad, s.W*0.38)
		x := pad + q + gap
		el, _ = placeFitRows(kanbanRows(), x, pad, s.W-x-pad, s.H-2*pad)
		return labelLayout{Size: s.Key, Elements: append(el,
			labelElement{Key: "empty", X: pad, Y: pad + q + gap, W: q, H: s.H - 2*pad - q - gap, Size: 11, Min: 9, Lines: labelMaxLines, Visible: true},
			labelElement{Key: "qr", X: pad, Y: pad, W: q, H: q, Visible: true})}
	}
	const pad, q, gap = 5.0, 36.0, 3.0
	w := s.W - 2*pad
	el, _ = placeFitRows(kanbanRows(), pad, pad, w, s.H-2*pad-q-gap)
	for i := range el {
		if el[i].Key == "no" {
			el[i].W = w - 24
		}
	}
	return labelLayout{Size: s.Key, Elements: append(el,
		labelElement{Key: "logo", X: s.W - pad - 22, Y: pad, W: 22, H: 7, Visible: true},
		labelElement{Key: "empty", X: pad, Y: s.H - pad - q, W: w - q - gap, H: q, Size: 11, Min: 9, Lines: labelMaxLines, Visible: true},
		labelElement{Key: "qr", X: s.W - pad - q, Y: s.H - pad - q, W: q, H: q, Visible: true})}
}

// fitOldRows: Ausgangslayouts sehr kleiner und eigener Größen – kleinste Schrift setzen und die Höhe der Felder nutzen.
func fitOldRows(l *labelLayout) {
	for i := range l.Elements {
		e := &l.Elements[i]
		if e.Key == "qr" || e.Key == "logo" || e.Min > 0 {
			continue
		}
		least := labelMinSide
		if e.Key == "loc" || e.Key == "name" {
			least = labelMinHead
		}
		if n := len([]rune(e.Prefix)); n > 0 { // der Vorsatz lässt dem Wert die halbe Breite
			least = math.Min(least, e.W/2/(0.19*float64(n)))
		}
		h := e.H
		if e.Line {
			h -= labelUnderH
		}
		room := math.Floor(h/(labelPtMM*labelLineH)*10) / 10
		if e.Key != "num" {
			e.Size = math.Max(e.Size, math.Min(least, room))
		}
		e.Min = math.Max(4, math.Min(least, e.Size))
		e.Size = math.Max(e.Size, e.Min)
		e.Lines = max(e.Lines, min(4, int(room/e.Min)))
	}
}

// builtinLabelLayout: Gestaltung ohne eigene Vorlage („mitgeliefert“) – dasselbe Ausgangslayout wie die mitgelieferten Vorlagen.
// extra: Kategorie bzw. Anlagenpfad zeigen.
func builtinLabelLayout(it labelItem, s labelSize, extra bool) *labelLayout {
	kind := it.labelKind()
	l := defaultKindLayout(kind, s)
	for i := range l.Elements {
		switch e := &l.Elements[i]; {
		case kind == "part" && e.Key == "path" && !it.HasPath(), !extra && (e.Key == "cat" || kind != "part" && e.Key == "path"):
			e.Visible = false
		}
	}
	return &l
}

// builtinItem: Anlagen- und IT-Etiketten ohne fertige Werte bekommen sie hier.
func builtinItem(it labelItem) labelItem {
	if it.Asset && it.Values == nil {
		return assetLabel(it.labelKind(), it, "")
	}
	return it
}

// applyBuiltin: Browser-Druck der Etiketten, für die keine Vorlage gilt.
func applyBuiltin(items []labelItem, s labelSize, extra bool, logo string) {
	for i := range items {
		if items[i].Parts == nil {
			it := builtinItem(items[i])
			items[i].Parts = builtinLabelLayout(it, s, extra).parts(it, logo)
		}
	}
}
