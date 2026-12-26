package office

import (
	"bytes"
	"fmt"
	_ "image/gif"  // Bildmaße
	_ "image/jpeg" // Bildmaße
	_ "image/png"  // Bildmaße
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/xuri/excelize/v2"
)

// mmPerChar: ungefähre Breite eines Zeichens (Spaltenbreiten in Excel zählen in Zeichen).
const mmPerChar = 2.0

type styleKey struct {
	bold, italic, grid, wrap bool
	size                     float64
	gray                     int
	align, fill, numFmt      string
}

type xlsxSheet struct {
	f      *excelize.File
	name   string
	row    int
	widths []float64 // Zeichen je Spalte
	styles map[styleKey]int
	err    error
}

func (s *xlsxSheet) check(err error) {
	if s.err == nil {
		s.err = err
	}
}

func (s *xlsxSheet) style(k styleKey) int {
	if id, ok := s.styles[k]; ok {
		return id
	}
	size := k.size
	if size == 0 {
		size = 9.5
	}
	font := &excelize.Font{Bold: k.bold, Italic: k.italic, Size: size, Family: "Calibri"}
	if k.gray > 0 && k.gray < 256 {
		font.Color = fmt.Sprintf("%02X%02X%02X", k.gray, k.gray, k.gray)
	}
	st := &excelize.Style{Font: font, Alignment: &excelize.Alignment{Vertical: "top", WrapText: k.wrap,
		Horizontal: map[string]string{"C": "center", "R": "right", "L": "left"}[k.align]}}
	if k.fill != "" {
		st.Fill = excelize.Fill{Type: "pattern", Pattern: 1, Color: []string{k.fill}}
	}
	if k.grid {
		for _, side := range []string{"left", "top", "right", "bottom"} {
			st.Border = append(st.Border, excelize.Border{Type: side, Color: "999999", Style: 1})
		}
	}
	if k.numFmt != "" {
		f := k.numFmt
		st.CustomNumFmt = &f
	}
	id, err := s.f.NewStyle(st)
	s.check(err)
	s.styles[k] = id
	return id
}

func (s *xlsxSheet) cellName(col, row int) string {
	n, err := excelize.CoordinatesToCellName(col+1, row)
	s.check(err)
	return n
}

// put schreibt eine Zelle über span Spalten und liefert die nötige Zeilenhöhe in Punkt.
func (s *xlsxSheet) put(c Cell, col, span int, grid bool) (height float64) {
	chars := 0.0
	for _, w := range s.widths[col : col+span] {
		chars += w
	}
	var first Para
	var images []*Image
	found := false
	for _, p := range c.Paras {
		if p.Image != nil {
			images = append(images, p.Image)
		}
		if p.Text != "" && !found {
			first, found = p, true
		}
	}
	text := strings.NewReplacer(PageToken, "?", PagesToken, "?").Replace(xmlText(c.text()))
	value, numFmt := c.Value, c.NumFmt
	if value == nil && c.Typed {
		if v, f, ok := Parse(text); ok {
			value, numFmt = v, f
		}
	}
	at := s.cellName(col, s.row)
	key := styleKey{bold: first.Bold, italic: first.Italic, size: first.Size, gray: first.Gray, align: first.Align, fill: c.Fill, grid: grid,
		wrap: value == nil}
	switch v := value.(type) {
	case float64:
		key.numFmt = numFmt
		s.check(s.f.SetCellValue(s.name, at, v))
	case time.Time:
		key.numFmt = numFmt
		if key.align == "" {
			key.align = "L"
		}
		// Die Uhrzeit bleibt, wie sie dasteht (Excel kennt keine Zeitzonen).
		s.check(s.f.SetCellValue(s.name, at, time.Date(v.Year(), v.Month(), v.Day(), v.Hour(), v.Minute(), v.Second(), 0, time.UTC)))
	default:
		if text != "" {
			// Immer als Text: auch „=…“, „+…“, „-…“ und „@…“ werden nie als Formel gelesen.
			s.check(s.f.SetCellStr(s.name, at, text))
		}
	}
	id := s.style(key)
	if span > 1 {
		end := s.cellName(col+span-1, s.row)
		s.check(s.f.MergeCell(s.name, at, end))
		s.check(s.f.SetCellStyle(s.name, at, end, id))
	} else {
		s.check(s.f.SetCellStyle(s.name, at, at, id))
	}
	size := first.Size
	if size == 0 {
		size = 9.5
	}
	lines := 0
	if value == nil && text != "" {
		perLine := max(int(chars*10/size), 1)
		for _, l := range strings.Split(text, "\n") {
			lines += max((utf8.RuneCountInString(l)+perLine-1)/perLine, 1)
		}
	}
	height = float64(max(lines, 1)) * size * 1.5
	// Bilder liegen über den Zellen: unter dem Text derselben Zelle anfangen, sonst verdecken sie ihn.
	under := 0.0
	if lines > 0 {
		under = height
	}
	for i, img := range images {
		ext := "." + img.Ext
		if ext == ".jpeg" {
			ext = ".jpg"
		}
		w, h := img.W, img.H
		if maxW := chars * mmPerChar / float64(len(images)); w > maxW && maxW > 0 {
			w, h = maxW, h*maxW/w
		}
		pxW, pxH := w*96/25.4, h*96/25.4
		cfgW, cfgH := imagePixels(img.Data)
		if cfgW == 0 || cfgH == 0 {
			continue
		}
		need := under + h*72/25.4 + 4
		height = max(height, need)
		s.rowHeight(need) // vor dem Bild: der Versatz muss in die Zeile passen
		s.check(s.f.AddPictureFromBytes(s.name, at, &excelize.Picture{Extension: ext, File: img.Data, Format: &excelize.GraphicOptions{
			ScaleX: pxW / float64(cfgW), ScaleY: pxH / float64(cfgH), OffsetX: int(float64(i)*pxW) + 2*i,
			OffsetY: int(under * 96 / 72), Positioning: "oneCell"}}))
	}
	return height
}

func (s *xlsxSheet) rowHeight(h float64) {
	if h > 15 {
		s.check(s.f.SetRowHeight(s.name, s.row, min(h, 409)))
	}
}

func (s *xlsxSheet) blocks(list []Block) {
	n := len(s.widths)
	for _, b := range list {
		switch {
		case b.Table != nil:
			for _, row := range b.Table.Rows {
				col, height := 0, 0.0
				cells := row.Cells
				for col < len(b.Table.Widths) {
					var c Cell
					if len(cells) > 0 {
						c, cells = cells[0], cells[1:]
					}
					span := min(max(c.Span, 1), len(b.Table.Widths)-col)
					use := span
					// Ohne Rahmen (Kopf, Felder) reicht die letzte Zelle bis zum rechten Rand, ebenso eine einspaltige Tabelle.
					if col+span == len(b.Table.Widths) && (!b.Table.Grid || len(b.Table.Widths) == 1) {
						use = n - col
					}
					height = max(height, s.put(c, col, use, b.Table.Grid))
					col += span
				}
				s.rowHeight(height)
				s.row++
			}
			s.row++
		case b.Para != nil:
			if b.Para.Text == "" && b.Para.Image == nil {
				continue
			}
			s.rowHeight(s.put(Cell{Paras: []Para{*b.Para}}, 0, n, false))
			s.row++
		}
	}
}

// columns: Spaltenzahl und -breiten eines Blatts – Spalte i jeder Tabelle steht in Spalte i. Die Breiten bestimmt der
// Inhalt; haben Kopf oder Fuß mehr Spalten, kommen diese mit deren Breite dazu.
func columns(body []Block, frame ...[]Block) []float64 {
	out := bodyColumns(body)
	have := len(out)
	for _, b := range slices.Concat(frame...) {
		if b.Table == nil {
			continue
		}
		for i, w := range b.Table.Widths {
			if i < have {
				continue
			}
			if i >= len(out) {
				out = append(out, 4)
			}
			out[i] = max(out[i], min(w/mmPerChar, 60))
		}
	}
	return out
}

func bodyColumns(body []Block) []float64 {
	var out []float64
	total := 0.0
	// Die Breiten bestimmen die Tabellen mit Rahmen (Daten), sonst alle Tabellen. Kopfangaben zählen nicht.
	grid := slices.ContainsFunc(body, func(b Block) bool { return b.Table != nil && b.Table.Grid && len(b.Table.Widths) > 1 })
	cols := 0
	for _, b := range body {
		if b.Table == nil {
			continue
		}
		cols = max(cols, len(b.Table.Widths))
		sum := 0.0
		for _, w := range b.Table.Widths {
			sum += w
		}
		total = max(total, sum)
	}
	if cols <= 1 {
		return []float64{min(max(total, 180)/mmPerChar, 100)}
	}
	out = make([]float64, cols)
	for _, wanted := range []bool{true, false} {
		if !grid && wanted {
			continue
		}
		have := slices.Clone(out)
		for _, b := range body {
			if b.Table == nil || len(b.Table.Widths) == 1 || grid && b.Table.Grid != wanted {
				continue
			}
			for i, w := range b.Table.Widths {
				if have[i] == 0 { // eine Spalte aus den Daten bleibt, wie sie ist
					out[i] = max(out[i], min(max(w/mmPerChar, 4), 60))
				}
			}
		}
	}
	return out
}

// printSize: Größe eines Bilds in der Druckzeile in Punkt (höchstens 70 × 25 mm).
func printSize(img *Image) (w, h float64) {
	f := min(1, 70/img.W, 25/img.H)
	return img.W * f * 72 / 25.4, img.H * f * 72 / 25.4
}

// pictures setzt die Bilder zu den &G der Druckzeile ein.
func (s *xlsxSheet) pictures(pics [3]*Image, footer bool) {
	for i, img := range pics {
		if img == nil || img.W <= 0 || img.H <= 0 {
			continue
		}
		ext := "." + img.Ext
		if ext == ".jpeg" {
			ext = ".jpg"
		}
		w, h := printSize(img)
		s.check(s.f.AddHeaderFooterImage(s.name, &excelize.HeaderFooterImageOptions{
			Position: []excelize.HeaderFooterImagePositionType{excelize.HeaderFooterImagePositionLeft,
				excelize.HeaderFooterImagePositionCenter, excelize.HeaderFooterImagePositionRight}[i],
			File: img.Data, IsFooter: footer, Extension: ext, Width: fmt.Sprintf("%.1fpt", w), Height: fmt.Sprintf("%.1fpt", h)}))
	}
}

// margin: Seitenrand in Zoll, der die Druck-Kopf- bzw. Fußzeile samt Bild und Abstand zum Blatt aufnimmt.
func margin(printed string, pics [3]*Image) float64 {
	picture := 0.0
	for _, img := range pics {
		if img != nil && img.W > 0 && img.H > 0 {
			_, h := printSize(img)
			picture = max(picture, h/72)
		}
	}
	lines := 0
	for _, code := range []string{"&C", "&R"} {
		printed = strings.ReplaceAll(printed, code, "\x00")
	}
	for _, part := range strings.Split(printed, "\x00") {
		if part != "" {
			lines = max(lines, strings.Count(part, "\n")+1)
		}
	}
	return max(0.75, 0.3+float64(lines)*0.2+0.1+picture)
}

// printText: Kopf oder Fuß als Druckzeile von Excel (höchstens 255 Zeichen). Erste Spalte links, letzte rechts,
// dazwischen mittig. cut = nicht alles hat Platz gefunden. Mit withImages steht je Teil das erste Bild (Logo) als &G
// davor; pics nennt die dafür einzusetzenden Bilder.
func printText(list []Block, withImages bool) (out string, cut bool, pics [3]*Image) {
	var part [3][]string
	add := func(i int, paras ...Para) {
		for _, p := range paras {
			if withImages && p.Image != nil && pics[i] == nil {
				pics[i] = p.Image
			}
			if t := strings.TrimSpace(xmlText(p.Text)); t != "" {
				t = strings.ReplaceAll(t, "&", "&&")
				part[i] = append(part[i], strings.NewReplacer(PageToken, "&P", PagesToken, "&N").Replace(t))
			}
		}
	}
	for _, b := range list {
		if b.Para != nil {
			i := map[string]int{"C": 1, "R": 2}[b.Para.Align]
			add(i, *b.Para)
		}
		if b.Table == nil {
			continue
		}
		for _, row := range b.Table.Rows {
			for k, c := range row.Cells {
				i := 1
				switch {
				case k == 0:
					i = 0
				case k == len(row.Cells)-1:
					i = 2
				}
				add(i, c.Paras...)
			}
		}
	}
	const limit = 255
	length := 0
	var b strings.Builder
	for i, code := range []string{"&L", "&C", "&R"} {
		if pics[i] != nil {
			part[i] = append([]string{"&G"}, part[i]...)
		}
		if len(part[i]) == 0 {
			continue
		}
		b.WriteString(code)
		length += 2
		for k, line := range part[i] {
			if k > 0 {
				line = "\n" + line
			}
			n := 0
			for _, r := range line {
				n++
				if r > 0xFFFF {
					n++
				}
			}
			if length+n > limit {
				cut = true
				break
			}
			b.WriteString(line)
			length += n
		}
	}
	return b.String(), cut, pics
}

var sheetBad = strings.NewReplacer("\\", " ", "/", " ", "?", " ", "*", " ", "[", "(", "]", ")", ":", " ", "'", " ")

func sheetName(name string, used []string) string {
	name = strings.TrimSpace(sheetBad.Replace(xmlText(name)))
	if name == "" {
		name = "Blatt"
	}
	r := []rune(name)
	if len(r) > 27 {
		r = r[:27]
	}
	out := string(r)
	for i := 2; slices.ContainsFunc(used, func(u string) bool { return strings.EqualFold(u, out) }); i++ {
		out = string(r) + " " + strconv.Itoa(i)
	}
	return out
}

// Xlsx baut die Excel-Datei.
func Xlsx(d *Doc) ([]byte, error) {
	f := excelize.NewFile()
	defer f.Close()
	type part struct {
		name  string
		body  []Block
		frame Frame
	}
	var parts []part
	var used []string
	// liefert die erste Seitenart keinen Inhalt, behält sie trotzdem ihr Blatt mit Kopf und Fuß
	if len(d.Body) > 0 && d.Body[0].Sheet != "" && d.Body[0].Frame != nil {
		used = []string{sheetName(d.Title, nil)}
		parts = []part{{name: used[0], frame: Frame{Header: d.Header, Footer: d.Footer}}}
	}
	for _, b := range d.Body {
		if b.Sheet != "" || len(parts) == 0 {
			name := b.Sheet
			if name == "" {
				name = d.Title
			}
			name = sheetName(name, used)
			used = append(used, name)
			frame := Frame{Header: d.Header, Footer: d.Footer}
			if b.Frame != nil {
				frame = *b.Frame
			}
			parts = append(parts, part{name: name, frame: frame})
		}
		if b.Sheet == "" {
			parts[len(parts)-1].body = append(parts[len(parts)-1].body, b)
		}
	}
	if len(parts) == 0 {
		parts = []part{{name: sheetName(d.Title, nil), frame: Frame{Header: d.Header, Footer: d.Footer}}}
	}
	styles := map[styleKey]int{}
	for i, p := range parts {
		if i == 0 {
			if err := f.SetSheetName(f.GetSheetName(0), p.name); err != nil {
				return nil, err
			}
		} else if _, err := f.NewSheet(p.name); err != nil {
			return nil, err
		}
		s := &xlsxSheet{f: f, name: p.name, row: 1, widths: columns(p.body, p.frame.Header, p.frame.Footer), styles: styles}
		for c, w := range s.widths {
			col, err := excelize.ColumnNumberToName(c + 1)
			s.check(err)
			s.check(f.SetColWidth(p.name, col, col, w))
		}
		header, headCut, headPics := printText(p.frame.Header, true)
		footer, footCut, footPics := printText(p.frame.Footer, true)
		s.blocks(p.frame.Header)
		start := s.row
		s.blocks(p.body)
		if footCut { // Was nicht in die Druck-Fußzeile passt, steht auch als Zellen da.
			s.blocks(p.frame.Footer)
			footer, _, footPics = printText(p.frame.Footer, false) // das Bild steht dann schon in den Zellen
		}
		// Die Kopfangaben stehen als Zellen oben; gedruckt werden sie aus der Druck-Kopfzeile, nicht doppelt. Passen sie dort
		// nicht hin, druckt Excel die Zellen mit (samt Logo).
		ownArea := header != "" && !headCut && start > 1 && s.row > start
		if !ownArea {
			header, _, headPics = printText(p.frame.Header, false)
		}
		s.check(f.SetHeaderFooter(p.name, &excelize.HeaderFooterOptions{OddHeader: header, OddFooter: footer}))
		s.pictures(headPics, false)
		s.pictures(footPics, true)
		orient, size, fitW, fitH, yes := "portrait", 9, 1, 0, true
		if d.Landscape {
			orient = "landscape"
		}
		if d.A3 {
			size = 8
		}
		s.check(f.SetPageLayout(p.name, &excelize.PageLayoutOptions{Orientation: &orient, Size: &size, FitToWidth: &fitW, FitToHeight: &fitH}))
		edge, side, top, bottom := 0.3, 0.6, margin(header, headPics), margin(footer, footPics)
		s.check(f.SetPageMargins(p.name, &excelize.PageLayoutMarginsOptions{Left: &side, Right: &side, Header: &edge, Footer: &edge, Top: &top, Bottom: &bottom}))
		s.check(f.SetSheetProps(p.name, &excelize.SheetPropsOptions{FitToPage: &yes}))
		if ownArea {
			last, err := excelize.ColumnNumberToName(len(s.widths))
			s.check(err)
			s.check(f.SetDefinedName(&excelize.DefinedName{Name: "_xlnm.Print_Area", Scope: p.name,
				RefersTo: fmt.Sprintf("'%s'!$A$%d:$%s$%d", p.name, start, last, s.row-1)}))
		}
		if s.err != nil {
			return nil, s.err
		}
	}
	if err := f.SetDocProps(&excelize.DocProperties{Title: xmlText(d.Title)}); err != nil {
		return nil, err
	}
	var out bytes.Buffer
	if err := f.Write(&out); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}
