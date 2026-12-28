package protocol

// Wiederholbereich (Entwurf Dokumenten-Designer 5.3 und 5.5): Der Rahmen (X, Y, W, H) ist die Fläche einer Wiederholung.
// Objekte, die ganz im Rahmen liegen, werden je Zeile der Quelle einmal gezeichnet; {Spalte} und das Feld eines Objekts
// meinen dort die Spalte dieser Zeile. Cols Wiederholungen stehen nebeneinander, die nächste Reihe darunter. Eine Reihe
// wird nie über zwei Blätter geteilt; wächst ein Text, rückt alles darunter in seiner Karte nach und die Reihe wird höher.
// Nur was höher als ein Blatt ist, wird dort abgeschnitten. Summenzeilen sind keine Datensätze, Gruppen werden
// Zwischenüberschriften.

import (
	"maps"
	"slices"
	"sort"
	"strconv"
	"strings"

	"pdh/internal/core/office"
)

const (
	// MaxRepeatRecords: so viele Datensätze druckt ein Wiederholbereich höchstens.
	MaxRepeatRecords = 2000
	// MaxRepeatPages: ab diesem Blatt beginnt ein Wiederholbereich keine neue Seite mehr.
	MaxRepeatPages = 300
)

// RepeatMemberTypes: die Objektarten, die in einem Wiederholbereich stehen dürfen.
var RepeatMemberTypes = []string{ElText, ElField, ElKPI, ElImage, ElLine, ElBox}

// Contains: liegt e ganz im Rahmen f?
func (f Element) Contains(e Element) bool {
	const eps = 0.01
	return e.X >= f.X-eps && e.Y >= f.Y-eps && e.X+e.W <= f.X+f.W+eps && e.Y+e.H <= f.Y+f.H+eps
}

// RepeatOf: je Objekt die Nummer des Wiederholbereichs, in dem es steht; -1 = in keinem.
func RepeatOf(els []Element) []int {
	out := make([]int, len(els))
	for i, e := range els {
		out[i] = -1
		if e.Type == ElRepeat {
			continue
		}
		for j, f := range els {
			if f.Type == ElRepeat && f.Contains(e) && slices.Contains(RepeatMemberTypes, e.Type) {
				out[i] = j
				break
			}
		}
	}
	return out
}

// splitRepeats: die Objekte ohne die der Wiederholbereiche; diese hängen an ihrem Rahmen. Immer eine Kopie.
func splitRepeats(list []Element) []Element {
	if !slices.ContainsFunc(list, func(e Element) bool { return e.Type == ElRepeat }) {
		return append([]Element(nil), list...)
	}
	owner := RepeatOf(list)
	at := map[int]int{}
	var out []Element
	for i, e := range list {
		if owner[i] < 0 {
			e.kids = nil
			at[i] = len(out)
			out = append(out, e)
		}
	}
	for i, e := range list {
		if j := owner[i]; j >= 0 {
			out[at[j]].kids = append(out[at[j]].kids, e)
		}
	}
	return out
}

// records: wie viele Zeilen eine Wiederholung bekämen (ohne Gruppen und Summen).
func records(t Table) (n int) {
	for _, row := range t.Rows {
		if row.Group == "" && !row.Sum {
			n++
		}
	}
	return n
}

// repeatKeys: die Spalten, die innerhalb der Karte vor gleichnamigen Angaben des Dokuments gehen.
func repeatKeys(e Element, t Table) []string {
	// nur was gedruckt wird, und jede Spalte einmal: die Zeilengrenze gilt auch für das Vorab-Sammeln
	set := map[string]bool{}
	for _, c := range e.Columns {
		set[c.Key] = true
	}
	seen := 0
	for _, row := range t.Rows {
		if row.Group != "" || row.Sum {
			continue
		}
		if seen++; seen > MaxRepeatRecords {
			break
		}
		for k := range row.Cells {
			set[k] = true
		}
	}
	return slices.Sorted(maps.Keys(set))
}

// overlay: die Felder einer Zeile über die des Dokuments legen.
func overlay(base map[string]string, keys []string, row Row) map[string]string {
	m := maps.Clone(base)
	for _, k := range keys {
		m[k] = row.Cells[k]
	}
	return m
}

// cutFooter: die Zwischensumme einer Gruppe, von der nicht alle Einträge gedruckt werden; sie zählt trotzdem alle.
func cutFooter(footer string) string {
	const mark = " (samt nicht gedruckter Einträge)"
	if strings.HasSuffix(footer, mark) {
		return footer
	}
	return footer + mark
}

func restNote(n int) string {
	return "… " + strconv.Itoa(n) + " weitere Einträge nicht gedruckt."
}

// card: die Objekte einer Wiederholung an ihrer Lage innerhalb der Karte (X, Y ab linker oberer Ecke) und ihre Höhe.
func (r *renderer) card(e Element) (placed []Element, height float64) {
	els := append([]Element(nil), e.kids...)
	sort.SliceStable(els, func(i, j int) bool { return els[i].Y < els[j].Y })
	// Höhenbänder der Texte: was in einem Band wächst, schiebt alles unter dem Band nach unten.
	type band struct{ bottom, growth float64 }
	var bands []band
	var text []Element
	for _, m := range els {
		if m.Type != ElLine && m.Type != ElBox && !r.hidden(m) {
			text = append(text, m)
		}
	}
	for i := 0; i < len(text); {
		top, bottom := text[i].Y, text[i].Y+max(text[i].H, 0.1)
		j := i + 1
		for j < len(text) && text[j].Y < bottom-0.01 {
			bottom = max(bottom, text[j].Y+text[j].H)
			j++
		}
		need := 0.0
		for _, m := range text[i:j] {
			need = max(need, m.Y-top+r.cardHeight(m))
		}
		bands = append(bands, band{bottom: bottom, growth: max(need-(bottom-top), 0)})
		i = j
	}
	shift := func(y float64) float64 {
		s := 0.0
		for _, b := range bands {
			if b.bottom <= y+0.01 {
				s += b.growth
			}
		}
		return s
	}
	total := 0.0
	for _, b := range bands {
		total += b.growth
	}
	for _, m := range els {
		if r.hidden(m) {
			continue
		}
		y := m.Y + shift(m.Y)
		if m.Type == ElBox {
			m.H += shift(m.Y+m.H) - shift(m.Y)
		}
		m.X, m.Y = m.X-e.X, y-e.Y
		placed = append(placed, m)
	}
	return placed, e.H + total
}

// labelWidth: Breite der Bezeichnung eines Felds in einer Karte.
func labelWidth(w float64) float64 { return min(labelW, w*0.4) }

func (r *renderer) cardHeight(e Element) float64 {
	switch e.Type {
	case ElText:
		lh := r.setStyle(e.Style, false)
		return max(e.H, float64(len(r.wrap(r.expand(e.Text), e.W)))*lh)
	case ElField:
		lh := r.setStyle(e.Style, true)
		return max(e.H, float64(len(r.wrap(r.fields[e.Field], e.W-labelWidth(e.W))))*lh)
	}
	return e.H
}

// cardMember zeichnet ein Objekt einer Karte; unter limit wird abgeschnitten.
func (r *renderer) cardMember(m Element, x, y, limit float64, row Row) {
	tone := func(bold bool) float64 {
		lh := r.setStyle(m.Style, bold)
		if row.Muted {
			r.pdf.SetTextColor(130, 130, 130)
		}
		return lh
	}
	cut := func(lines []string, lh float64) []string {
		if fit := int((limit - y + 0.01) / lh); len(lines) > fit {
			if fit <= 0 {
				return nil
			}
			lines = append(lines[:fit-1:fit-1], lines[fit-1]+" …")
		}
		return lines
	}
	switch m.Type {
	case ElText:
		lh := tone(false)
		lines := cut(r.wrap(r.expand(m.Text), m.W), lh)
		r.lines(x, y, m.W, lh, lines, m.Style.Align)
		if m.Style.Underline {
			r.hline(x, min(y+max(m.H, float64(len(lines))*lh), limit), m.W, 60)
		}
	case ElField:
		lw := labelWidth(m.W)
		lh := r.setStyle(m.Style, false)
		if y+lh > limit {
			return
		}
		r.pdf.SetTextColor(100, 100, 100)
		if label := r.wrap(m.Text, lw-1); len(label) > 0 {
			r.cell(x, y, lw, lh, label[0], "L")
		}
		lh = tone(true)
		if m.Field == "rating" && row.Tone != "" {
			if row.Tone == "ok" {
				r.pdf.SetTextColor(5, 120, 70)
			} else {
				r.pdf.SetTextColor(190, 30, 30)
			}
		}
		r.lines(x+lw, y, m.W-lw, lh, cut(r.wrap(r.fields[m.Field], m.W-lw), lh), "L")
	default:
		if y >= limit {
			return
		}
		m.H = min(m.H, limit-y)
		m.X = x - r.left
		r.draw(m, y)
	}
}

func (r *renderer) repeat(e Element) {
	t := r.tableFor(e)
	x := r.left + e.X
	cols := max(e.Cols, 1)
	width := float64(cols)*e.W + float64(cols-1)*e.Gap
	total := records(t)
	note := func(text string) {
		lh := r.setStyle(Style{Size: 8.5, Italic: true, Gray: 90, Font: e.Style.Font}, false)
		if r.y+lh > r.bottom && r.pdf.PageNo() < MaxRepeatPages {
			r.newPage()
			r.setStyle(Style{Size: 8.5, Italic: true, Gray: 90, Font: e.Style.Font}, false)
		}
		r.cell(x, r.y, width, lh, r.clean(text), "L")
		r.y += lh + 1
	}
	if total == 0 {
		if t.Empty != "" {
			note(t.Empty)
		}
		return
	}
	base, keys := r.fields, repeatKeys(e, t)
	defer func() { r.fields = base }()
	type card struct {
		row    Row
		els    []Element
		fields map[string]string
	}
	var line []card
	var heads []string // Gruppenüberschriften, die mit der nächsten Reihe auf dasselbe Blatt gehören
	lineH, done, started := 0.0, 0, false
	// room schafft Platz für h; false = die Seitengrenze ist erreicht.
	room := func(h float64) bool {
		if r.y+h <= r.bottom || r.y <= r.top {
			return true
		}
		if r.pdf.PageNo() >= MaxRepeatPages {
			return false
		}
		r.newPage()
		return true
	}
	gap := func() {
		if started && r.y > r.top { // der Abstand gehört zwischen die Reihen, nicht an den Anfang eines Blatts
			r.y += e.Gap
		}
	}
	drawHead := func(text string) {
		gap()
		lh := r.setStyle(e.Style, true)
		r.pdf.SetFillColor(250, 246, 232)
		r.pdf.SetDrawColor(150, 150, 150)
		r.pdf.Rect(x, r.y, width, lh+2*rowPad, "FD")
		r.cell(x+rowPad, r.y+rowPad, width-2*rowPad, lh, r.clean(text), "L")
		r.y += lh + 2*rowPad
		started = true
	}
	flush := func() bool {
		if len(line) == 0 && len(heads) == 0 {
			return true
		}
		headH := 0.0
		if len(heads) > 0 {
			headH = r.setStyle(e.Style, true) + 2*rowPad
		}
		step, pageH := headH+e.Gap, r.bottom-r.top
		// So viele Überschriften bleiben bei der Reihe, wie mit der vollständigen Reihe auf ein Blatt passen; passt keine,
		// beginnt die Reihe ein eigenes Blatt. Nur eine Reihe, die höher als ein Blatt ist, wird ohnehin beschnitten: sie
		// füllt den Rest unter einer Überschrift, solange diese höchstens das halbe Blatt belegt.
		keep, h := 0, min(lineH, pageH)
		if len(line) > 0 && len(heads) > 0 {
			if lineH <= pageH {
				keep = max(0, min(len(heads), int((pageH-lineH)/step)))
			} else if step <= pageH/2 {
				keep, h = 1, pageH-step
			}
		}
		for _, text := range heads[:len(heads)-keep] {
			need := headH
			if started {
				need += e.Gap
			}
			if !room(need) {
				return false
			}
			drawHead(text)
		}
		heads = heads[len(heads)-keep:]
		if len(line) == 0 {
			return true
		}
		need := float64(keep)*step + h
		if started {
			need += e.Gap
		}
		if !room(need) {
			return false
		}
		for _, text := range heads {
			drawHead(text)
		}
		heads = nil
		gap()
		for i, c := range line {
			cx := x + float64(i)*(e.W+e.Gap)
			if e.Style.Grid {
				r.pdf.SetDrawColor(150, 150, 150)
				r.pdf.Rect(cx, r.y, e.W, h, "D")
			}
			if !slices.Contains(keys, "page") {
				c.fields["page"] = base["page"] // das Blatt, auf dem die Karte wirklich steht
			}
			r.fields = c.fields
			for _, m := range c.els {
				r.cardMember(m, cx+m.X, r.y+m.Y, r.y+h, c.row)
			}
		}
		r.fields = base
		r.y += h
		done += len(line)
		line, lineH, started = nil, 0, true
		return true
	}
	// foot: die Zwischensumme einer Gruppe über die ganze Breite, unter ihrer letzten Reihe.
	foot := func(text string) bool {
		lh := r.setStyle(e.Style, true)
		need := lh + 2*rowPad
		if started {
			need += e.Gap
		}
		if !room(need) {
			return false
		}
		gap()
		lh = r.setStyle(e.Style, true)
		r.cell(x+rowPad, r.y+rowPad, width-2*rowPad, lh, r.clean(text), "R")
		r.y += lh + 2*rowPad
		started = true
		return true
	}
	rows := repeatRows(t)
	stop := len(rows) // ab hier hat die Seitengrenze abgebrochen
	lost := false     // dabei gingen Karten verloren (sonst fehlt nur die Summenzeile)
	for i, row := range rows {
		if row.Sum {
			if !flush() {
				stop, lost = i, true
				break
			}
			if !foot(row.footer) {
				stop = i
				break
			}
			continue
		}
		if row.Group != "" {
			// eine Reihe davor zuerst
			if len(line) > 0 && !flush() {
				stop, lost = i, true
				break
			}
			heads = append(heads, row.Group)
			continue
		}
		r.fields = overlay(base, keys, row)
		els, h := r.card(e)
		line = append(line, card{row, els, r.fields})
		r.fields = base
		lineH = max(lineH, h)
		if len(line) == cols && !flush() {
			stop, lost = i, true
			break
		}
	}
	flush()
	// Die an der Seitengrenze nicht mehr gezeichnete Zwischensumme nachtragen – auch wenn alle Datensätze gedruckt sind.
	for _, row := range rows[stop:] {
		if row.Sum {
			text := row.footer
			if lost {
				text = cutFooter(text)
			}
			r.y += 1
			note(text)
			break
		}
	}
	if done < total {
		r.y += 1
		note(restNote(total - done))
	}
}

// repeatRows: die Zeilen eines Wiederholbereichs ohne Summen der Quelle (nur die Zwischensummen der Gruppierung), höchstens MaxRepeatRecords Datensätze. Überschriften direkt vor
// einem Datensatz bleiben immer; nur Überschriften ohne Datensatz (es folgt eine weitere oder das Ende) sind zusätzlich auf
// MaxRepeatRecords begrenzt, damit sie weder die Ausgabe sprengen noch Datensätze verdrängen.
func repeatRows(t Table) []Row {
	var out []Row
	var run []Row // gesammelte Überschriften
	seen, empty := 0, 0
	addEmpty := func(rows []Row) {
		n := min(len(rows), MaxRepeatRecords-empty)
		out = append(out, rows[:n]...)
		empty += n
	}
	for i, row := range t.Rows {
		if row.Sum {
			if row.footer != "" { // folgt immer auf einen Datensatz
				out = append(out, row)
			}
			continue
		}
		if row.Group != "" {
			// mehr als die noch zulässigen leeren und die letzte werden nie gebraucht
			if len(run) > MaxRepeatRecords-empty {
				run[len(run)-1] = row
			} else {
				run = append(run, row)
			}
			continue
		}
		if len(run) > 0 {
			addEmpty(run[:len(run)-1])
			out = append(out, run[len(run)-1])
			run = run[:0]
		}
		out = append(out, row)
		if seen++; seen == MaxRepeatRecords {
			// endet die Grenze in einer Gruppe, gehört deren Zwischensumme trotzdem dazu
			cut := false
			for _, rest := range t.Rows[i+1:] {
				if rest.Group != "" {
					break
				}
				if rest.footer != "" {
					if cut {
						rest.footer = cutFooter(rest.footer)
					}
					return append(out, rest)
				}
				cut = cut || !rest.Sum
			}
			return out
		}
	}
	addEmpty(run)
	return out
}

// officeRepeat: je Reihe eine Tabellenzeile mit Cols Karten; in einer Karte stehen die Objekte untereinander.
func (r *renderer) officeRepeat(e Element) *office.Block {
	t := r.tableFor(e)
	cols := max(e.Cols, 1)
	total := records(t)
	if total == 0 {
		if t.Empty == "" {
			return nil
		}
		b := office.P(office.Para{Text: t.Empty, Italic: true, Gray: 90})
		return &b
	}
	base, keys := r.fields, repeatKeys(e, t)
	defer func() { r.fields = base }()
	els := append([]Element(nil), e.kids...)
	sort.SliceStable(els, func(i, j int) bool {
		if els[i].Y != els[j].Y {
			return els[i].Y < els[j].Y
		}
		return els[i].X < els[j].X
	})
	out := &office.Table{Grid: e.Style.Grid}
	for range cols {
		out.Widths = append(out.Widths, e.W)
	}
	var line []office.Cell
	flush := func() {
		if len(line) > 0 {
			out.Rows = append(out.Rows, office.Row{Cells: line})
			line = nil
		}
	}
	seen := 0
	for _, row := range repeatRows(t) {
		if row.Sum {
			flush()
			out.Rows = append(out.Rows, office.Row{Cells: []office.Cell{{Paras: []office.Para{{Text: row.footer, Bold: true, Align: "R"}}, Span: cols}}})
			continue
		}
		if row.Group != "" {
			flush()
			out.Rows = append(out.Rows, office.Row{Cells: []office.Cell{{Paras: []office.Para{{Text: row.Group, Bold: true}}, Span: cols, Fill: "FAF6E8"}}})
			continue
		}
		seen++
		r.fields = overlay(base, keys, row)
		var paras []office.Para
		for _, m := range els {
			if r.hidden(m) || m.Type == ElLine || m.Type == ElBox {
				continue
			}
			var add []office.Para
			switch m.Type {
			case ElField:
				add = []office.Para{officePara(m.Style, strings.TrimSpace(m.Text+" "+r.fields[m.Field]))}
			case ElKPI:
				add = []office.Para{{Text: r.fields[m.Field], Bold: true, Size: 14}, {Text: m.Text, Size: 8}}
			default:
				add = r.officeElement(m, m.W)
			}
			for _, p := range add {
				if row.Muted {
					p.Gray = 130
				}
				paras = append(paras, p)
			}
		}
		line = append(line, office.Cell{Paras: paras})
		if len(line) == cols {
			flush()
		}
	}
	flush()
	if seen < total {
		out.Rows = append(out.Rows, office.Row{Cells: []office.Cell{{Paras: []office.Para{{Text: restNote(total - seen), Italic: true}}, Span: cols}}})
	}
	return &office.Block{Table: out}
}

// SampleRepeats füllt für die Vorschau die Quellen der Wiederholbereiche, zu denen es keine Beispielzeilen gibt; der Wert einer
// Spalte ist ihr Titel, sonst ihr Schlüssel. Nur für die Vorschau – gedruckte Vorgänge haben ihre echten Daten.
func SampleRepeats(t Template, d *Data, rows int) {
	bodies := [][]Element{t.Body}
	for _, ps := range t.More {
		bodies = append(bodies, ps.Body)
	}
	for _, body := range bodies {
		for _, e := range body {
			if e.Type != ElRepeat || len(d.Tables[e.Source].Rows) > 0 {
				continue
			}
			cells := map[string]string{}
			for _, c := range e.Columns {
				cells[c.Key] = c.Key
				if c.Title != "" {
					cells[c.Key] = c.Title
				}
			}
			tab := d.Tables[e.Source]
			for i := 0; i < rows; i++ {
				tab.Rows = append(tab.Rows, Row{Cells: cells})
			}
			if d.Tables == nil {
				d.Tables = map[string]Table{}
			}
			d.Tables[e.Source] = tab
		}
	}
}
