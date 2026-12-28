package web

// Zeichnen des Schichtplan-PDF (Daten: shift_pdf.go): das Raster wie im Planer, eine Woche je Seite im
// Querformat A4 oder A3 oder im Hochformat A4, Schriften wie beim Inventurprotokoll (auch ș, ğ und Kyrillisch).
// Passt eine Woche nicht, werden zuerst Schrift und Zeilen kleiner, dann stehen zwei Namen
// nebeneinander; erst danach gibt es eine Folgeseite mit wiederholtem Kopf.

import (
	"maps"
	"strconv"
	"strings"
	"time"

	"pdh/internal/modules/protocol"
)

const (
	sfMargin   = stMargin
	sfLabelA4  = 40.0
	sfLabelA3  = 52.0
	sfLabelA4P = 34.0
	sfHeadH    = 9.4
	sfSepH     = 4.8
	sfMinScale = 0.72
	sfFooterH  = 9.0
	sfLegendH  = 3.8 // zweite Zeile der Legende, nur hoch
)

type sfColor struct{ r, g, b int }

// sfParse: „#RRGGBB“, sonst Grau.
func sfParse(s string) sfColor {
	if hexColorRe.MatchString(s) {
		if n, err := strconv.ParseUint(s[1:], 16, 32); err == nil {
			return sfColor{int(n >> 16), int(n >> 8 & 0xff), int(n & 0xff)}
		}
	}
	return sfColor{120, 130, 140}
}

// light: Richtung Weiß aufgehellt, damit schwarze Schrift auch im Schwarzweißdruck lesbar bleibt.
func (c sfColor) light(f float64) sfColor {
	m := func(v int) int { return v + int(float64(255-v)*f) }
	return sfColor{m(c.r), m(c.g), m(c.b)}
}

type shiftSheet struct {
	*stPDF
	d     *shiftPDFDoc
	tpl   shiftDocTemplate // was um das Raster steht (Dokument „Schichtplan“)
	week  *shiftPDFWeek
	label float64 // Breite der ersten Spalte
	col   float64 // Breite eines Tages
	scale float64 // Verkleinerung von Schrift und Zeilen
	cols  int     // Namen nebeneinander je Feld
	extra float64 // zusätzliche Höhe der Legende (hoch: zweite Zeile)

	// Firmenkopf: Kopf- und Fußelemente und ihre Höhen (leer = nicht vom Firmenkopf).
	painter   *protocol.FramePainter
	lh        protocol.Letterhead
	headTitle bool // der Firmenkopf zeigt die Überschrift des Plans selbst
}

// sfPart: Zwischenzeile (title) oder Zeile des Rasters.
type sfPart struct {
	title string
	row   *shiftPDFRow
}

// fit: Text auf die Breite kürzen.
func (s *shiftSheet) fit(text string, width float64) string {
	text = stPDFText(text)
	if s.GetStringWidth(text) <= width {
		return text
	}
	r := []rune(text)
	for len(r) > 1 && s.GetStringWidth(string(r)+"…") > width {
		r = r[:len(r)-1]
	}
	return string(r) + "…"
}

// fontS: Schrift im Maßstab der Seite.
func (s *shiftSheet) fontS(style string, size float64) { s.font(style, size*s.scale) }

// text: eine Zeile in einem Kasten ohne Innenabstand.
func (s *shiftSheet) text(x, y, w, h float64, text, align string) {
	s.SetCellMargin(0)
	s.SetXY(x, y)
	s.CellFormat(w, h, s.fit(text, w), "", 0, align, false, 0, "")
	s.SetCellMargin(1)
}

func (s *shiftSheet) parts(w *shiftPDFWeek) []sfPart {
	var out []sfPart
	for i := range w.Shifts {
		out = append(out, sfPart{row: &w.Shifts[i]})
	}
	if len(w.Duties) > 0 {
		out = append(out, sfPart{title: tr(s.d.Lang, "Sonderdienste, Bereitschaft & Zusatzaufgaben")})
		for i := range w.Duties {
			out = append(out, sfPart{row: &w.Duties[i]})
		}
	}
	if w.Away != nil {
		out = append(out, sfPart{row: w.Away})
	}
	return out
}

// shortName: „V. Nachname“ für zwei Namen nebeneinander.
func shortName(name string) string {
	first, rest, ok := strings.Cut(name, " ")
	if r := []rune(first); ok && len(r) > 1 {
		return string(r[0]) + ". " + rest
	}
	return name
}

// chipLines: weitere Zeilen eines Namensfelds (extern, Grund der Abwesenheit, Telefon).
func (s *shiftSheet) chipLines(c shiftPDFChip) []string {
	var out []string
	if c.External {
		out = append(out, tr(s.d.Lang, "extern"))
	}
	if c.Note != "" {
		n := c.Note
		if c.Pending {
			n += "?"
		}
		out = append(out, n)
	}
	return out
}

// chipNumbers: Mobil und Festnetz, je eine Zeile; die Nummer wird nie umbrochen.
func (s *shiftSheet) chipNumbers(c shiftPDFChip) []string {
	var out []string
	if c.Mobile != "" {
		out = append(out, tr(s.d.Lang, "Mobil")+" "+c.Mobile)
	}
	if c.Landline != "" {
		out = append(out, tr(s.d.Lang, "Festnetz")+" "+c.Landline)
	}
	return out
}

// nameLines: bei der Bereitschaft bricht ein langer Name um, sonst wird er gekürzt.
func (s *shiftSheet) nameLines(c shiftPDFChip, name string, free float64) []string {
	if !c.Wrap {
		return []string{name}
	}
	s.fontS("", 8)
	return s.lines(name, free)
}

// chipFree: Platz für den Namen (rechts bleibt die Schraffur frei).
func (s *shiftSheet) chipFree(c shiftPDFChip, w float64) float64 {
	if c.Hatch {
		return w - 2 - 5*s.scale
	}
	return w - 2
}

func (s *shiftSheet) chipH(c shiftPDFChip) float64 {
	name := c.Name
	if c.Draft {
		name += " *"
	}
	extra := len(s.nameLines(c, name, s.chipFree(c, s.col-1.4))) - 1
	return (3.9 + 3.3*float64(extra) + 2.7*float64(len(s.chipLines(c))+len(s.chipNumbers(c)))) * s.scale
}

// colsFor: ein einzelner Name bekommt immer die ganze Breite.
func (s *shiftSheet) colsFor(cell shiftPDFCell) int {
	if len(cell.People) <= 1 || cell.People[0].Wrap {
		return 1
	}
	return s.cols
}

// cellH: Höhe der Namen eines Felds (bei zwei Spalten je Reihe der höhere).
func (s *shiftSheet) cellH(cell shiftPDFCell) float64 {
	sum, cols := 0.0, s.colsFor(cell)
	for i := 0; i < len(cell.People); i += cols {
		h := 0.0
		for _, c := range cell.People[i:min(i+cols, len(cell.People))] {
			h = max(h, s.chipH(c))
		}
		sum += h + 0.5*s.scale
	}
	return sum
}

func (s *shiftSheet) rowH(row *shiftPDFRow) float64 {
	h := 9.0 * s.scale // Name und Zeit in der ersten Spalte
	if row.Standby {
		h *= 2 // Bereitschaft: Platz für Name und beide Nummern
	}
	for _, cell := range row.Cells {
		n := s.cellH(cell) + 1.2*s.scale
		if row.MinStaff > 0 {
			n += 3.2 * s.scale
		}
		h = max(h, n)
	}
	return h
}

func (s *shiftSheet) partH(p sfPart) float64 {
	if p.row == nil {
		return sfSepH * s.scale
	}
	return s.rowH(p.row)
}

// layout: größte Darstellung, bei der die Woche auf eine Seite passt. false = Folgeseiten nötig.
func (s *shiftSheet) layout(parts []sfPart, avail float64) bool {
	maxCols := 2
	if s.d.Portrait { // hoch sind die Tage zu schmal für zwei Namen nebeneinander, dafür ist die Seite höher
		maxCols = 1
	}
	for cols := 1; cols <= maxCols; cols++ {
		for scale := 1.0; scale >= sfMinScale-0.001; scale -= 0.04 {
			s.cols, s.scale = cols, scale
			sum := sfHeadH
			for _, p := range parts {
				sum += s.partH(p)
			}
			if sum <= avail {
				return true
			}
		}
	}
	s.cols, s.scale = maxCols, 0.84
	return false
}

// split: eine Zeile, die höher als eine Seite ist, in Stücke teilen.
func (s *shiftSheet) split(row *shiftPDFRow, avail float64) []*shiftPDFRow {
	if s.rowH(row) <= avail {
		return []*shiftPDFRow{row}
	}
	limit := avail - 6*s.scale
	var at [7]int
	var out []*shiftPDFRow
	for {
		part := *row
		more := false
		for i := range part.Cells {
			list := row.Cells[i].People
			cols, n, h := s.colsFor(row.Cells[i]), at[i], 0.0
			for n < len(list) {
				next := min(n+cols, len(list))
				line := s.cellH(shiftPDFCell{People: list[n:next]})
				if n > at[i] && h+line > limit {
					break
				}
				n, h = next, h+line
			}
			part.Cells[i].People = list[at[i]:n]
			at[i] = n
			more = more || n < len(list)
		}
		out = append(out, &part)
		if !more {
			return out
		}
		row = &shiftPDFRow{Title: row.Title, Sub: row.Sub, Color: row.Color, Standby: row.Standby, Cells: row.Cells}
	}
}

// renderShiftPDF zeichnet mit der mitgelieferten Vorlage (alles, was der Schichtplan vor D7 zeigte).
func renderShiftPDF(d *shiftPDFDoc) ([]byte, error) {
	return renderShiftPDFWith(d, shiftDocTemplateDefault)
}

// renderShiftPDFWith zeichnet das Raster; was um das Raster steht, bestimmt die Vorlage des Dokuments.
func renderShiftPDFWith(d *shiftPDFDoc, tpl shiftDocTemplate) ([]byte, error) {
	size, label := "A4", sfLabelA4
	if d.A3 {
		size, label = "A3", sfLabelA3
	}
	orient, extra := "L", 0.0
	if d.Portrait {
		orient, label, extra = "P", sfLabelA4P, sfLegendH
	}
	s := &shiftSheet{stPDF: newSTPDFSize(orient, size, d.Stamp, sfFooterH), d: d, tpl: tpl, label: label, scale: 1, cols: 1, extra: extra}
	s.col = (s.w - s.label) / 7
	s.bottom = s.h - sfMargin - sfFooterH - s.extra
	s.applyFrame()

	logoW, logoH := 0.0, 0.0
	if d.Logo != "" && tpl.Logo {
		if w, h := imageSize(d.Logo); w > 0 && h > 0 {
			logoH = 10
			logoW = float64(w) * logoH / float64(h)
			if logoW > 40 {
				logoW, logoH = 40, 40*float64(h)/float64(w)
			}
		}
	}
	s.SetHeaderFunc(func() { s.header(&logoW, &logoH) })
	s.SetFooterFunc(s.footer)

	for i := range d.Weeks {
		s.week = &d.Weeks[i]
		s.scale, s.cols = 1, 1
		s.AddPage()
		top := s.GetY()
		parts := s.parts(s.week)
		if len(parts) == 0 {
			s.font("", 10)
			s.SetXY(sfMargin, top+4)
			s.CellFormat(s.w, 6, stPDFText(tr(d.Lang, "Keine Einteilungen in diesem Zeitraum.")), "", 1, "L", false, 0, "")
			continue
		}
		onePage := s.layout(parts, s.bottom-top)
		s.tableHead()
		start := s.GetY()
		for j, p := range parts {
			if p.row == nil {
				// eine Zwischenzeile nie allein am Seitenende
				next := sfSepH * s.scale
				if j+1 < len(parts) {
					next += min(s.partH(parts[j+1]), 30)
				}
				if !onePage && s.GetY() > start && s.GetY()+next > s.bottom {
					s.newTablePage()
					start = s.GetY()
				}
				s.separator(p.title)
				continue
			}
			rows := []*shiftPDFRow{p.row}
			if !onePage {
				rows = s.split(p.row, s.bottom-top-sfHeadH-sfSepH)
			}
			for _, row := range rows {
				h := s.rowH(row)
				if !onePage && s.GetY() > start && s.GetY()+h > s.bottom {
					s.newTablePage()
					start = s.GetY()
				}
				s.row(row, h)
			}
		}
	}
	return s.bytes()
}

// applyFrame richtet Kopf und Fuß nach der Wahl des Dokuments ein: „Firmenkopf“ und „ohne“ ersetzen Logo, Firma, Anschrift bzw.
// Pflichtangaben und Seitenzahl des Plans.
func (s *shiftSheet) applyFrame() {
	f := s.d.Frame
	if f == nil {
		return
	}
	lh := f.Letterhead.Scaled(s.w)
	if f.HeadMode != protocol.FrameOwn {
		s.tpl.Logo, s.tpl.Company, s.tpl.Address = false, false, false
	}
	if f.FootMode != protocol.FrameOwn {
		s.tpl.Legal, s.tpl.PageNumbers = false, false
	}
	if f.HeadMode == protocol.FrameCompany {
		s.lh.Header, s.lh.HeaderH = lh.Header, lh.HeaderH
	}
	if f.FootMode == protocol.FrameCompany {
		s.lh.Footer, s.lh.FooterH = lh.Footer, lh.FooterH
		// 7 mm unterer Rand wie bei den Protokollen, darüber der Fuß, darüber die Legende
		s.bottom = s.h - 7 - lh.FooterH - 5.5 - s.extra
	}
	if s.lh.Header == nil && s.lh.Footer == nil {
		return
	}
	for _, e := range s.lh.Header {
		s.headTitle = s.headTitle || strings.Contains(e.Text, "{head_title}")
	}
	data := f.Data
	data.Fields = maps.Clone(f.Data.Fields)
	s.font("B", 16)
	data.Fields["head_title"] = s.titleText(s.w * 0.6)
	data.Fields["title"], data.Fields["date"] = data.Fields["head_title"], formDate(s.d.Stamp)
	data.Fields["doc_name"] = data.Fields["head_title"]
	s.painter = protocol.NewFramePainter(s.Fpdf, data, protocol.Stamp{Number: f.Number})
}

func (s *shiftSheet) newTablePage() {
	s.AddPage()
	s.tableHead()
}

// titleText: „Schichtplan – Abteilungen“, lange Listen als „A, B +3“.
func (s *shiftSheet) titleText(width float64) string {
	base := tr(s.d.Lang, "Schichtplan")
	if s.tpl.Title != "" {
		base = s.tpl.Title
	}
	names := s.d.Title
	if len(names) == 0 {
		return base
	}
	for n := len(names); n > 0; n-- {
		t := base + " – " + strings.Join(names[:n], ", ")
		if n < len(names) {
			t += " +" + strconv.Itoa(len(names)-n)
		}
		if s.GetStringWidth(stPDFText(t)) <= width {
			return t
		}
	}
	return base + " – " + names[0]
}

func (s *shiftSheet) header(logoW, logoH *float64) {
	lang := s.d.Lang
	d := s.d
	x, top := sfMargin, sfMargin
	if s.painter != nil && len(s.lh.Header) > 0 {
		s.painter.Paint(s.lh.Header, sfMargin, top)
		top += s.lh.HeaderH
	}
	if *logoH > 0 {
		if pdfImage(s.Fpdf, d.Logo, x, top, *logoW, *logoH) {
			x += *logoW + 3
		} else {
			*logoW, *logoH = 0, 0
		}
	}
	right := 70.0
	if d.Portrait {
		right = 58
	}
	s.SetTextColor(100, 100, 100)
	s.font("", 7.5)
	for i, l := range []string{d.Company, d.Address} {
		if (i == 0 && !s.tpl.Company) || (i == 1 && !s.tpl.Address) {
			continue
		}
		s.text(sfMargin+s.w-right, top+float64(i)*3.5, right, 3.5, l, "R")
	}
	wide := s.w - (x - sfMargin) - right - 3
	s.SetTextColor(20, 20, 20)
	line := 6.2 // Höhe der Überschrift; entfällt, wenn der Firmenkopf sie zeigt
	if s.headTitle {
		line = 0
	} else {
		s.font("B", 14)
		s.text(x, top, wide, 6, s.titleText(wide), "L")
	}

	first, last := s.week.Days[0].Date, s.week.Days[6].Date
	_, wk := first.ISOWeek()
	info := []string{tr(lang, "KW") + " " + strconv.Itoa(wk) + " · " + first.Format("02.01.") + " – " + last.Format("02.01.2006")}
	for _, f := range [][2]string{{"Gruppe", d.Group}, {"Plan", d.Plan}, {"Schichtmodell", d.Model}} {
		if f[1] != "" && s.tpl.Filters {
			info = append(info, tr(lang, f[0])+": "+f[1])
		}
	}
	s.font("B", 9)
	var more []string // hoch: was neben dem Stand keinen Platz hat, steht darunter in voller Breite
	if all := strings.Join(info, "  ·  "); d.Portrait && s.GetStringWidth(stPDFText(all)) > wide {
		info, more = info[:1], info[1:]
	}
	s.text(x, top+line, wide, 4.2, strings.Join(info, "  ·  "), "L")
	if s.tpl.Stand {
		stand := tr(lang, "Stand") + ": " + d.Stamp.In(workLocation).Format("02.01.2006 15:04")
		if d.By != "" {
			stand += " · " + d.By
		}
		s.font("", 7.5)
		s.SetTextColor(100, 100, 100)
		s.text(sfMargin+s.w-right, top+line+0.8, right, 3.5, stand, "R")
		s.SetTextColor(20, 20, 20)
	}
	y := max(top+line+5.2, top+*logoH+1)
	if len(more) > 0 {
		s.font("B", 9)
		for _, l := range s.lines(strings.Join(more, "  ·  "), s.w) {
			s.text(sfMargin, y, s.w, 4.2, l, "L")
			y += 4.2
		}
	}
	if len(d.Responsible) > 0 && s.tpl.Responsible {
		s.font("B", 9.5)
		for _, l := range s.lines(tr(lang, "Verantwortlich")+": "+strings.Join(d.Responsible, ", "), s.w) {
			s.text(sfMargin, y, s.w, 4.4, l, "L")
			y += 4.4
		}
		y += 0.4
	}
	s.SetXY(sfMargin, y)
}

func (s *shiftSheet) footer() {
	lang := s.d.Lang
	y := s.bottom + 1.5
	x := sfMargin
	s.font("", 7)
	s.SetTextColor(60, 60, 60)
	item := func(text string, swatch func(x, y float64)) {
		w := s.GetStringWidth(stPDFText(text)) + 1
		if room := sfMargin + s.w - x - 4.4; s.extra > 0 && w > room && x > sfMargin && y < s.bottom+2 {
			x, y = sfMargin, y+s.extra
		}
		if swatch != nil {
			swatch(x, y+0.5)
			x += 4.4
		}
		s.text(x, y, min(w, sfMargin+s.w-x), 3.6, text, "L")
		x += w + 4
	}
	if s.tpl.LegendUnder {
		item(tr(lang, "Mindestbesetzung unterschritten"), func(x, y float64) {
			s.SetDrawColor(220, 60, 40)
			s.SetLineWidth(0.5)
			s.Rect(x, y, 3, 2.6, "D")
			s.SetLineWidth(0.2)
		})
	}
	if s.tpl.LegendVacation {
		item(tr(lang, "Urlaub"), func(x, y float64) {
			c := sfParse(shiftPDFAbsenceColor["vacation"]).light(0.65)
			s.SetFillColor(c.r, c.g, c.b)
			s.SetDrawColor(130, 130, 130)
			s.Rect(x, y, 3, 2.6, "FD")
			s.hatch(x, y, 3, 2.6)
		})
	}
	if s.d.HasExternal && s.tpl.LegendExternal {
		item(tr(lang, "extern = ohne Benutzerkonto"), nil)
	}
	if s.d.HasPending && s.tpl.LegendPending {
		item("? = "+tr(lang, "beantragt, noch nicht genehmigt"), nil)
	}
	if s.d.HasDraft && s.tpl.LegendDraft {
		item("* = "+tr(lang, "Entwurf, noch nicht veröffentlicht"), nil)
	}
	y = s.bottom + 1.5 + s.extra
	s.SetTextColor(110, 110, 110)
	left := s.d.Legal
	if left == "" {
		left = s.d.Company
	}
	if s.tpl.Legal {
		s.text(sfMargin, y+4.6, s.w-35, 3.6, left, "L")
	}
	if s.tpl.PageNumbers {
		s.text(sfMargin+s.w-35, y+4.6, 35, 3.6, tr(lang, "Seite %d von %s", s.PageNo(), "{nb}"), "R")
	}
	if s.painter != nil && len(s.lh.Footer) > 0 {
		s.painter.Paint(s.lh.Footer, sfMargin, s.bottom+5.5+s.extra)
	}
	s.SetTextColor(20, 20, 20)
}

// dayFill: Hintergrund eines Tages (Feiertag, Wochenende bzw. außerhalb des Zeitraums, sonst Grundfarbe).
func (s *shiftSheet) dayFill(day shiftPDFDay, base int) {
	switch wd := day.Date.Weekday(); {
	case day.Outside:
		s.SetFillColor(214, 214, 214)
	case day.Holiday != "":
		s.SetFillColor(250, 232, 232)
	case wd == time.Saturday || wd == time.Sunday:
		s.SetFillColor(232, 233, 235)
	default:
		s.SetFillColor(base, base, base)
	}
}

// tableHead: „Schicht“ und die Tage (Wochentag über dem Datum).
func (s *shiftSheet) tableHead() {
	lang := s.d.Lang
	y := s.GetY()
	height := sfHeadH
	s.SetDrawColor(190, 190, 190)
	s.SetLineWidth(0.2)
	s.SetFillColor(243, 243, 243)
	s.Rect(sfMargin, y, s.label, height, "FD")
	s.font("B", 8.5)
	s.text(sfMargin+2, y+1.2, s.label-3, 4, tr(lang, "Schicht"), "L")
	x := sfMargin + s.label
	for _, day := range s.week.Days {
		s.dayFill(day, 243)
		s.Rect(x, y, s.col, height, "FD")
		s.font("", 7.5)
		top := shortWeekday(lang, day.Date.Weekday())
		if day.Holiday != "" {
			top += " · " + day.Holiday
		}
		s.text(x+0.5, y+0.8, s.col-1, 3.4, top, "C")
		s.font("B", 9.5)
		s.text(x+0.5, y+4.4, s.col-1, 4.2, day.Date.Format("02.01."), "C")
		x += s.col
	}
	s.SetXY(sfMargin, y+height)
}
func (s *shiftSheet) separator(title string) {
	y, h := s.GetY(), sfSepH*s.scale
	s.SetFillColor(236, 236, 236)
	s.SetDrawColor(190, 190, 190)
	s.Rect(sfMargin, y, s.w, h, "FD")
	s.fontS("B", 8)
	s.text(sfMargin+2, y, s.w-3, h, title, "L")
	s.SetXY(sfMargin, y+h)
}

// bar: Fläche mit farbigem Balken links.
func (s *shiftSheet) bar(x, y, w, h float64, color sfColor) {
	s.SetFillColor(color.r, color.g, color.b)
	s.Rect(x, y, w, h, "F")
}

func (s *shiftSheet) chip(c shiftPDFChip, x, y, w float64, color string, short bool) {
	if c.Color != "" {
		color = c.Color
	}
	base := sfParse(color)
	h := s.chipH(c)
	fill := base.light(0.76)
	if c.Hatch {
		fill = sfParse(shiftPDFAbsenceColor["vacation"]).light(0.72)
	}
	s.SetFillColor(fill.r, fill.g, fill.b)
	s.Rect(x, y, w, h, "F")
	if c.Hatch { // nur am rechten Rand, damit die Schrift frei bleibt
		s.hatch(x+w-6*s.scale, y, 6*s.scale, h)
	}
	if c.External { // freier Eintrag: weiß mit Rahmen statt Farbfläche
		s.SetFillColor(255, 255, 255)
		s.SetDrawColor(base.r, base.g, base.b)
		s.Rect(x, y, w, h, "FD")
	}
	if c.Draft || c.Pending {
		s.SetDrawColor(90, 90, 90)
		s.SetDashPattern([]float64{0.8, 0.6}, 0)
		s.Rect(x, y, w, h, "D")
		s.SetDashPattern([]float64{}, 0)
	}
	s.bar(x, y, 0.9, h, base)
	name := c.Name
	if short {
		name = shortName(name)
	}
	if c.Draft {
		name += " *"
	}
	if s.d.Portrait && !short && !c.Wrap { // schmale Spalte: lieber „V. Nachname“ als ein abgeschnittener Name
		s.fontS("", 8)
		if s.GetStringWidth(stPDFText(name)) > s.chipFree(c, w) {
			name = shortName(name)
		}
	}
	lines := s.nameLines(c, name, s.chipFree(c, w))
	s.fontS("", 8)
	ty := y + 0.3*s.scale
	for _, l := range lines {
		s.text(x+1.6, ty, s.chipFree(c, w), 3.3*s.scale, l, "L")
		ty += 3.3 * s.scale
	}
	ty -= 0.1 * s.scale
	s.fontS("", 6.8)
	for _, l := range s.chipLines(c) {
		s.text(x+1.6, ty, w-2, 2.8*s.scale, l, "L")
		ty += 2.7 * s.scale
	}
	for _, l := range s.chipNumbers(c) {
		// lange Nummern kleiner statt abgeschnitten
		if !s.shrink(l, w-2) && s.d.Portrait { // hoch: lieber nur die Nummer als eine unvollständige
			l = l[max(strings.IndexAny(l, "+(0123456789"), 0):]
			s.shrink(l, w-2)
		}
		s.text(x+1.6, ty, w-2, 2.8*s.scale, l, "L")
		ty += 2.7 * s.scale
	}
}

// shrink verkleinert die Schrift (6,8 bis 4,8), bis die Zeile passt; false = sie passt auch klein nicht.
func (s *shiftSheet) shrink(l string, width float64) bool {
	for size := 6.8; size > 4.6; size -= 0.2 {
		s.fontS("", size)
		if s.GetStringWidth(stPDFText(l)) <= width {
			return true
		}
	}
	return false
}

func (s *shiftSheet) row(row *shiftPDFRow, h float64) {
	y := s.GetY()
	color := sfParse(row.Color)
	s.SetDrawColor(190, 190, 190)
	s.SetFillColor(250, 250, 250)
	s.Rect(sfMargin, y, s.label, h, "FD")
	s.bar(sfMargin, y, 1.2, h, color)
	s.fontS("B", 8.5)
	ty := y + 0.8*s.scale
	title := s.lines(row.Title, s.label-3)
	if len(title) > 2 || (len(title) == 2 && h < 11*s.scale) {
		title = []string{row.Title}
	}
	for _, l := range title {
		s.text(sfMargin+2.4, ty, s.label-3, 3.6*s.scale, l, "L")
		ty += 3.6 * s.scale
	}
	s.fontS("", 6.8)
	s.SetTextColor(90, 90, 90)
	s.text(sfMargin+2.4, ty, s.label-3, 3.2*s.scale, row.Sub, "L")
	s.SetTextColor(20, 20, 20)

	x := sfMargin + s.label
	for i, cell := range row.Cells {
		day := s.week.Days[i]
		s.dayFill(day, 255)
		s.SetDrawColor(190, 190, 190)
		s.Rect(x, y, s.col, h, "FD")
		cy := y + 0.7*s.scale
		cols := s.colsFor(cell)
		cw := (s.col - 1.4 - 0.6*float64(cols-1)) / float64(cols)
		for at := 0; at < len(cell.People); at += cols {
			lineH := 0.0
			for k, c := range cell.People[at:min(at+cols, len(cell.People))] {
				s.chip(c, x+0.7+float64(k)*(cw+0.6), cy, cw, row.Color, cols > 1)
				lineH = max(lineH, s.chipH(c))
			}
			cy += lineH + 0.5*s.scale
		}
		if row.MinStaff > 0 && !day.Outside {
			s.fontS("", 6.8)
			if cell.Under {
				s.fontS("B", 6.8)
				s.SetTextColor(200, 40, 20)
			}
			s.text(x+1.2, y+h-3.4*s.scale, s.col-2, 3*s.scale, strconv.Itoa(len(cell.People))+"/"+strconv.Itoa(row.MinStaff), "L")
			s.SetTextColor(20, 20, 20)
		}
		if cell.Under && !day.Outside {
			s.SetDrawColor(225, 70, 45)
			s.SetLineWidth(0.5)
			s.Rect(x+0.35, y+0.35, s.col-0.7, h-0.7, "D")
			s.SetLineWidth(0.2)
		}
		x += s.col
	}
	s.SetXY(sfMargin, y+h)
}

// hatch: dünne schräge Linien – Urlaub bleibt auch im Schwarzweißdruck von den Schichten unterscheidbar.
func (s *shiftSheet) hatch(x, y, w, h float64) {
	s.ClipRect(x, y, w, h, false)
	s.SetDrawColor(90, 90, 90)
	s.SetLineWidth(0.1)
	for at := x - h; at < x+w; at += 1.6 {
		s.Line(at, y+h, at+h, y)
	}
	s.ClipEnd()
	s.SetLineWidth(0.2)
}
