package protocol

// Derselbe Ausdruck für Word und Excel: Vorlage, Daten und Stempel werden statt auf ein PDF-Blatt in Absätze und Tabellen
// gelegt (internal/core/office). Inhalt, Platzhalter und Ausblendungen wie beim PDF; das Layout ist nur ähnlich.

import (
	"slices"
	"sort"
	"strconv"
	"strings"

	"pdh/internal/core/office"
)

// textColumns: Spalten, die Kennungen oder freien Text enthalten – sie bleiben in Excel Text.
var textColumns = []string{"number", "serial", "name", "label", "text", "title", "note", "ref", "person", "infra"}

const (
	officeImageMissing = "(Bild nicht mehr vorhanden)"
	officeBox          = "☐"
	officeBoxChecked   = "☒"
)

func officeRenderer(t Template, d Data, s Stamp) *renderer {
	r := &renderer{t: t, d: d, s: s, fields: make(map[string]string, len(d.Fields)+4)}
	for k, v := range d.Fields {
		r.fields[k] = v
	}
	r.fields["number_line"], r.fields["release_line"] = stampLines(s)
	r.fields["page"] = office.PageToken
	r.docFields()
	if !s.AsOf.IsZero() {
		r.fields["today"] = dateText(s.AsOf)
	}
	return r
}

func (r *renderer) text(s string) string { return strings.ReplaceAll(r.expand(s), "{nb}", office.PagesToken) }

func officePara(st Style, text string) office.Para {
	return office.Para{Text: text, Bold: st.Bold, Italic: st.Italic, Size: st.Size, Gray: st.Gray, Align: st.Align}
}

// Office baut den Ausdruck für Word und Excel.
func Office(t Template, d Data, s Stamp) *office.Doc {
	if t.Margin <= 0 {
		t.Margin = 15
	}
	r := officeRenderer(t, d, s)
	pageW := 210.0
	if t.Landscape {
		pageW = 297
	}
	width := pageW - 2*t.Margin
	doc := &office.Doc{Title: t.Name, Landscape: t.Landscape, Margin: t.Margin}
	doc.Header = r.officeBlocks(t.Header, width)
	doc.Footer = r.officeBlocks(t.Footer, width)
	doc.Body = r.officeBlocks(t.Body, width)
	draft := func(head []office.Block) []office.Block {
		if !s.Draft {
			return head
		}
		return append([]office.Block{office.P(office.Para{Text: "ENTWURF – noch nicht freigegeben", Bold: true, Size: 12, Align: "C"})}, head...)
	}
	// Weitere Seitenarten beginnen eine neue Seite (Word: eigener Abschnitt, Excel: eigenes Blatt) mit Kopf und Fuß ihres
	// Masters. Die Seitenränder bleiben die der ersten Seitenart.
	for i, ps := range r.printed(t.More) {
		w := pageW - 2*ps.Margin
		doc.Body = append(doc.Body, office.Block{Sheet: "Seite " + strconv.Itoa(i+2),
			Frame: &office.Frame{Header: draft(r.officeBlocks(ps.Header, w)), Footer: r.officeBlocks(ps.Footer, w)}})
		doc.Body = append(doc.Body, r.officeBlocks(ps.Body, w)...)
	}
	doc.Header = draft(doc.Header)
	return doc
}

// OfficeFrame: nur Kopf- und Fußelemente eines Firmenkopfs (Schichtplan).
func OfficeFrame(header, footer []Element, width float64, d Data, s Stamp) (h, f []office.Block) {
	r := officeRenderer(Template{}, d, s)
	return r.officeBlocks(header, width), r.officeBlocks(footer, width)
}

// officeBlocks legt die Elemente eines Bereichs in Höhenbändern nacheinander ab (wie body).
func (r *renderer) officeBlocks(list []Element, width float64) []office.Block {
	els := splitRepeats(list)
	sort.SliceStable(els, func(i, j int) bool { return els[i].Y < els[j].Y })
	var out []office.Block
	// Aufeinanderfolgende Felder mit gleicher Aufteilung bilden eine Tabelle.
	var pairs *office.Table
	flush := func() {
		if pairs != nil {
			out = append(out, office.Block{Table: pairs})
			pairs = nil
		}
	}
	for i := 0; i < len(els); {
		bottom := els[i].Y + max(els[i].H, 0.1)
		j := i + 1
		for j < len(els) && els[j].Y < bottom-0.01 {
			bottom = max(bottom, els[j].Y+els[j].H)
			j++
		}
		var shown, tables []Element
		for _, e := range els[i:j] {
			switch {
			case r.hidden(e) || e.Type == ElLine || e.Type == ElBox:
			case e.Type == ElTable || e.Type == ElRepeat || e.Type == ElHistory || e.Type == ElDocHeader:
				tables = append(tables, e)
			default:
				shown = append(shown, e)
			}
		}
		i = j
		if len(shown) > 0 {
			switch {
			case allOf(shown, isPair):
				t := r.officePairs(shown, width)
				if pairs != nil && slices.Equal(pairs.Widths, t.Widths) {
					pairs.Rows = append(pairs.Rows, t.Rows...)
				} else {
					flush()
					pairs = t
				}
			case allOf(shown, func(e Element) bool { return e.Type == ElKPI }):
				flush()
				out = append(out, r.officeKPI(shown, width))
			default:
				flush()
				out = append(out, r.officeColumns(shown, width)...)
			}
		}
		for _, e := range tables {
			flush()
			switch e.Type {
			case ElTable:
				if t := r.officeTable(e); t != nil {
					out = append(out, *t)
				}
			case ElRepeat:
				if t := r.officeRepeat(e); t != nil {
					out = append(out, *t)
				}
			case ElHistory:
				if t := r.officeHistory(e); t != nil {
					out = append(out, office.Block{Table: t})
				}
			case ElDocHeader:
				if t := r.officeDocHeader(e, width); t != nil {
					out = append(out, office.Block{Table: t})
				}
			}
		}
	}
	flush()
	return out
}

func allOf(els []Element, ok func(Element) bool) bool {
	for _, e := range els {
		if !ok(e) {
			return false
		}
	}
	return true
}

// isPair: Feld oder Eingabeobjekt – Bezeichnung und Wert.
func isPair(e Element) bool { return e.Type == ElField || IsInput(e.Type) && e.Input != nil }

// officePairs: nebeneinander stehende Felder als Zeilen „Bezeichnung | Wert“.
func (r *renderer) officePairs(els []Element, width float64) *office.Table {
	sort.SliceStable(els, func(i, j int) bool {
		if els[i].Y != els[j].Y {
			return els[i].Y < els[j].Y
		}
		return els[i].X < els[j].X
	})
	var rows [][]Element
	cols := 1
	for i := 0; i < len(els); {
		j := i + 1
		for j < len(els) && els[j].Y < els[i].Y+0.5 {
			j++
		}
		rows = append(rows, els[i:j])
		cols = max(cols, j-i)
		i = j
	}
	part := width / float64(cols)
	label := min(labelW, part*0.4)
	t := &office.Table{}
	for range cols {
		t.Widths = append(t.Widths, label, part-label)
	}
	for _, row := range rows {
		var cells []office.Cell
		for _, e := range row {
			l, v := r.officePair(e, part-label)
			cells = append(cells, l, v)
		}
		t.Rows = append(t.Rows, office.Row{Cells: cells})
	}
	return t
}

func (r *renderer) officePair(e Element, valueW float64) (label, value office.Cell) {
	if e.Type == ElField {
		l := officePara(e.Style, e.Text)
		l.Gray, l.Bold, l.Align = 100, false, ""
		v := officePara(e.Style, r.fields[e.Field])
		v.Bold, v.Gray, v.Align = true, 0, ""
		return office.Cell{Paras: []office.Para{l}}, office.Cell{Paras: []office.Para{v}, Typed: !slices.Contains(textColumns, e.Field) && e.Field != "subject"}
	}
	in := e.Input
	text := in.Label
	if in.Required {
		text += " *"
	}
	if in.Unit != "" {
		text += " [" + in.Unit + "]"
	}
	label = office.Cell{Paras: []office.Para{{Text: text, Bold: true, Size: 8.5, Gray: 70}}}
	var a Answer
	if r.d.Answers != nil {
		a = r.d.Answers[in.Key]
	}
	switch e.Type {
	case ElInCheck:
		mark := officeBox
		if a.Checked {
			mark = officeBoxChecked
		}
		value = office.T(mark)
	case ElInChoice:
		var lines []string
		for _, o := range in.Options {
			mark := officeBox
			if slices.Contains(a.Chosen, o) {
				mark = officeBoxChecked
			}
			lines = append(lines, mark+" "+o)
		}
		value = office.T(strings.Join(lines, "\n"))
	case ElInPhoto:
		value = office.Cell{Paras: r.officeImages(a.Photos, min(valueW-4, 80), 55)}
	case ElInSign:
		var paras []office.Para
		if a.SignImage != "" {
			paras = r.officeImages([]string{a.SignImage}, min(valueW-4, 75), 20)
		}
		paras = append(paras, office.Para{Text: strings.TrimSpace(a.SignedBy + " " + a.SignedAt), Size: 7.5, Gray: 70})
		value = office.Cell{Paras: paras}
	default:
		value = office.T(a.Text)
		if a.Number != nil {
			value.Value, value.NumFmt = *a.Number, "General"
			if in.Unit != "" && !strings.ContainsAny(in.Unit, `"\;`) {
				value.NumFmt = `General" ` + in.Unit + `"`
			}
		}
		value.Typed = e.Type == ElInDate
	}
	return label, value
}

// loadImage: jedes Bild je Export und Größe nur einmal lesen; alle Vorkommen teilen sich die Bytes.
func (r *renderer) loadImage(path string, maxW, maxH float64) *office.Image {
	key := path + "|" + strconv.FormatFloat(maxW, 'f', 2, 64) + "|" + strconv.FormatFloat(maxH, 'f', 2, 64)
	img, ok := r.images[key]
	if !ok {
		img = office.LoadImage(path, maxW, maxH)
		if r.images == nil {
			r.images = map[string]*office.Image{}
		}
		r.images[key] = img
	}
	return img
}

func (r *renderer) officeImages(paths []string, maxW, maxH float64) []office.Para {
	var out []office.Para
	for _, p := range paths {
		if img := r.loadImage(p, maxW, maxH); img != nil {
			out = append(out, office.Para{Image: img})
		} else {
			out = append(out, office.Para{Text: officeImageMissing, Italic: true, Gray: 110})
		}
	}
	return out
}

// officeKPI: Zahlen als eigene Zeile, darunter die Bezeichnungen.
func (r *renderer) officeKPI(els []Element, width float64) office.Block {
	sort.SliceStable(els, func(i, j int) bool { return els[i].X < els[j].X })
	t := &office.Table{}
	var values, labels []office.Cell
	for _, e := range els {
		t.Widths = append(t.Widths, width/float64(len(els)))
		values = append(values, office.Cell{Paras: []office.Para{{Text: r.fields[e.Field], Bold: true, Size: 20, Align: "C"}}, Typed: true})
		labels = append(labels, office.Cell{Paras: []office.Para{{Text: e.Text, Size: 8, Align: "C"}}})
	}
	t.Rows = []office.Row{{Cells: values}, {Cells: labels}}
	return office.Block{Table: t}
}

// officeElement: die Absätze eines Elements.
func (r *renderer) officeElement(e Element, w float64) []office.Para {
	switch e.Type {
	case ElText:
		if text := r.text(e.Text); strings.TrimSpace(text) != "" {
			return []office.Para{officePara(e.Style, text)}
		}
	case ElImage:
		if img := r.loadImage(r.d.Images[e.Field], min(e.W, w), e.H); img != nil {
			return []office.Para{{Image: img, Align: e.Style.Align}}
		}
	case ElPageNumber:
		return []office.Para{officePara(e.Style, "Seite "+office.PageToken+" von "+office.PagesToken)}
	case ElDate:
		day := r.fields["today"]
		if r.s.Doc != nil && !r.s.ReleasedAt.IsZero() {
			day = dateText(r.s.ReleasedAt)
		}
		return []office.Para{officePara(e.Style, day)}
	case ElPhotos:
		return r.officeImages(r.d.Photos[e.Source], min(60, w), photoH)
	case ElSignature:
		var out []office.Para
		for _, c := range strings.Split(e.Text, "|") {
			out = append(out, office.Para{Text: "\n\n______________________________"}, officePara(e.Style, r.text(c)))
		}
		return out
	default:
		if isPair(e) {
			l, v := r.officePair(e, w)
			return append(l.Paras, v.Paras...)
		}
	}
	return nil
}

// officeColumns: waagrecht getrennte Gruppen eines Bands werden Spalten einer Tabelle ohne Rahmen.
func (r *renderer) officeColumns(els []Element, width float64) []office.Block {
	// Unterschriften mit mehreren Beschriftungen: eine Spalte je Beschriftung.
	if len(els) == 1 && els[0].Type == ElSignature {
		t := &office.Table{}
		var cells []office.Cell
		captions := strings.Split(els[0].Text, "|")
		for _, c := range captions {
			t.Widths = append(t.Widths, width/float64(len(captions)))
			cells = append(cells, office.Cell{Paras: []office.Para{{Text: "\n\n______________________________"}, officePara(els[0].Style, r.text(c))}})
		}
		t.Rows = []office.Row{{Cells: cells}}
		return []office.Block{{Table: t}}
	}
	byX := append([]Element(nil), els...)
	sort.SliceStable(byX, func(i, j int) bool { return byX[i].X < byX[j].X })
	type column struct {
		left, right float64
		els         []Element
	}
	var cols []*column
	for _, e := range byX {
		if n := len(cols); n > 0 && e.X < cols[n-1].right-0.5 {
			cols[n-1].right = max(cols[n-1].right, e.X+e.W)
			cols[n-1].els = append(cols[n-1].els, e)
			continue
		}
		cols = append(cols, &column{left: e.X, right: e.X + e.W, els: []Element{e}})
	}
	t := &office.Table{}
	var cells []office.Cell
	for i, c := range cols {
		left, right := c.left, width
		if i == 0 {
			left = 0
		}
		if i+1 < len(cols) {
			right = cols[i+1].left
		}
		w := max(right-left, 5)
		sort.SliceStable(c.els, func(a, b int) bool { return c.els[a].Y < c.els[b].Y })
		var paras []office.Para
		for _, e := range c.els {
			paras = append(paras, r.officeElement(e, w)...)
		}
		t.Widths = append(t.Widths, w)
		cells = append(cells, office.Cell{Paras: paras})
	}
	if slices.IndexFunc(cells, func(c office.Cell) bool { return len(c.Paras) > 0 }) < 0 {
		return nil
	}
	if len(cells) == 1 { // nur eine Spalte: einfache Absätze
		var out []office.Block
		for _, p := range cells[0].Paras {
			out = append(out, office.P(p))
		}
		return out
	}
	t.Rows = []office.Row{{Cells: cells}}
	return []office.Block{{Table: t}}
}

func (r *renderer) officeTable(e Element) *office.Block {
	data := r.tableFor(e)
	if len(data.Rows) == 0 {
		if data.Empty == "" {
			return nil
		}
		b := office.P(office.Para{Text: data.Empty, Italic: true, Size: e.Style.Size, Gray: 90})
		return &b
	}
	if len(e.Columns) == 0 {
		return nil
	}
	t := &office.Table{Grid: e.Style.Grid}
	titled := false
	var head []office.Cell
	for _, c := range e.Columns {
		t.Widths = append(t.Widths, c.W)
		titled = titled || c.Title != ""
		head = append(head, office.Cell{Paras: []office.Para{{Text: c.Title, Bold: true, Size: e.Style.Size, Align: c.Align}}, Fill: "EEF1F5"})
	}
	if e.Style.Grid && titled {
		t.Rows = append(t.Rows, office.Row{Cells: head, Head: true})
	}
	span := len(e.Columns)
	for _, row := range data.Rows {
		if row.Group != "" {
			t.Rows = append(t.Rows, office.Row{Cells: []office.Cell{{Paras: []office.Para{{Text: row.Group, Bold: true, Size: e.Style.Size}}, Span: span, Fill: "FAF6E8"}}})
			continue
		}
		var cells []office.Cell
		for i, c := range e.Columns {
			p := office.Para{Text: row.Cells[c.Key], Bold: row.Sum || e.Style.Bold, Size: e.Style.Size, Align: c.Align}
			if row.Muted {
				p.Gray = 130
			}
			if c.Key == "rating" && row.Tone != "" {
				p.Bold = true
			}
			cell := office.Cell{Paras: []office.Para{p}, Typed: !slices.Contains(textColumns, c.Key)}
			if i == 0 && row.Sub != "" {
				cell.Paras = append(cell.Paras, office.Para{Text: row.Sub, Size: max(e.Style.Size-1.5, 7), Gray: 110})
				cell.Typed = false
			}
			cells = append(cells, cell)
		}
		t.Rows = append(t.Rows, office.Row{Cells: cells})
		if len(row.Photos) > 0 {
			t.Rows = append(t.Rows, office.Row{Cells: []office.Cell{{Paras: r.officeImages(row.Photos, 60, photoH), Span: span}}})
		}
	}
	return &office.Block{Table: t}
}

func (r *renderer) officeHistory(e Element) *office.Table {
	d := r.s.Doc
	if d == nil || len(d.History) == 0 {
		return nil
	}
	t := &office.Table{Grid: true, Widths: []float64{12, 24, 40, max(e.W-76, 30)}}
	head := func(s string) office.Cell { return office.Cell{Paras: []office.Para{{Text: s, Bold: true, Size: 8}}} }
	t.Rows = []office.Row{{Head: true, Cells: []office.Cell{head("Rev."), head("Datum"), head("Bearbeiter"), head("Änderung")}}}
	cell := func(s string, typed bool) office.Cell {
		return office.Cell{Paras: []office.Para{{Text: s, Size: 8}}, Typed: typed}
	}
	for _, h := range d.History {
		t.Rows = append(t.Rows, office.Row{Cells: []office.Cell{
			{Paras: []office.Para{{Text: strconv.Itoa(h.Rev), Size: 8}}, Value: float64(h.Rev), NumFmt: "0"},
			cell(dateText(h.At), true), cell(h.Author, false), cell(h.Note, false)}})
	}
	return t
}

func (r *renderer) officeDocHeader(e Element, width float64) *office.Table {
	d := r.s.Doc
	if d == nil {
		return nil
	}
	cell := func(a office.Para, b office.Para) office.Cell { return office.Cell{Paras: []office.Para{a, b}} }
	small := func(s string) office.Para { return office.Para{Text: s, Size: 8, Gray: 70} }
	title := office.Para{Text: d.Name, Size: 11, Bold: true}
	number := "Dok.-Nr. " + d.Number
	rev := "Revision " + strconv.Itoa(d.Revision)
	page := "Seite " + office.PageToken + " von " + office.PagesToken
	if e.Style.Align == "compact" {
		return &office.Table{Widths: []float64{width * 0.6, width * 0.4}, Rows: []office.Row{{Cells: []office.Cell{
			{Paras: []office.Para{title}},
			cell(office.Para{Text: number + " · " + rev, Size: 8, Gray: 90, Align: "R"}, office.Para{Text: page, Size: 8, Gray: 90, Align: "R"}),
		}}}}
	}
	return &office.Table{Grid: true, Widths: []float64{width * 0.5, width * 0.28, width * 0.22}, Rows: []office.Row{{Cells: []office.Cell{
		cell(title, small("Gültig ab "+dateText(d.ValidFrom))),
		cell(small(number), small(rev)),
		cell(small(page), small(d.ReleasedBy)),
	}}}}
}
