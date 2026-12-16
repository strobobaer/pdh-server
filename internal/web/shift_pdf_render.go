package web

// Zeichnen des Schichtplan-PDF (Daten: shift_pdf.go). Querformat A4 oder A3, Schriften wie beim
// Inventurprotokoll (Go-Schriften, auch ș, ğ und Kyrillisch). Jede Person ist eine Zeile: Passt sie
// nicht mehr auf die Seite, beginnt sie auf der nächsten – Kopf, Tageszeile und Legende stehen auf
// jeder Seite.

import (
	"strconv"
	"strings"
	"time"
)

const (
	sfMargin    = stMargin
	sfNameA4    = 46.0
	sfNameA3    = 55.0
	sfMaxDaysA4 = 35 // fünf Wochen je Tabelle
	sfMaxDaysA3 = 56 // acht Wochen
	sfEntry     = 3.9
	sfEntryTime = 6.6
	sfGroupH    = 5.6
	sfHeadH     = 12.6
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

type sfLegendItem struct {
	text  string
	color string // "" = ohne Farbfeld
	hatch bool
	x     float64
	line  int
}

type shiftSheet struct {
	*stPDF
	d     *shiftPDFDoc
	name  float64 // Breite der Namensspalte
	col   float64 // Breite eines Tages
	days  []shiftPDFDay
	times bool // Uhrzeit unter dem Kürzel
}

// fit: Text auf die Breite kürzen.
func (s *shiftSheet) fit(text string, width float64) string {
	text = stPDFText(text)
	if s.GetStringWidth(text) <= width {
		return text
	}
	r := []rune(text)
	for len(r) > 1 && s.GetStringWidth(string(r)) > width {
		r = r[:len(r)-1]
	}
	return string(r)
}

// legendLayout verteilt die Legende auf Zeilen; die Höhe steht vor dem ersten Blatt fest.
func (s *shiftSheet) legendLayout() ([]sfLegendItem, int) {
	lang := s.d.Lang
	var items []sfLegendItem
	for _, l := range s.d.Shifts {
		items = append(items, sfLegendItem{text: l.Code + " = " + l.Text, color: l.Color})
	}
	for _, l := range s.d.Duties {
		items = append(items, sfLegendItem{text: l.Code + " = " + l.Text, color: l.Color})
	}
	for _, l := range s.d.Absences {
		items = append(items, sfLegendItem{text: l.Code + " = " + l.Text, color: l.Color, hatch: l.Color == shiftPDFAbsenceColor["vacation"]})
	}
	if s.d.HasPending {
		items = append(items, sfLegendItem{text: "? = " + tr(lang, "beantragt, noch nicht genehmigt")})
	}
	if s.d.HasDraft {
		items = append(items, sfLegendItem{text: "* = " + tr(lang, "Entwurf, noch nicht veröffentlicht")})
	}
	var holidays []string
	for _, day := range s.d.Days {
		if day.Holiday != "" {
			holidays = append(holidays, day.Date.Format("02.01.")+" "+day.Holiday)
		}
	}
	if len(holidays) > 0 {
		items = append(items, sfLegendItem{text: tr(lang, "Feiertage") + ": " + strings.Join(holidays, ", ")})
	}
	s.font("", 7.5)
	x, line := 0.0, 0
	var out []sfLegendItem
	for _, it := range items {
		sw := 0.0
		if it.color != "" {
			sw = 4.5
		}
		for _, part := range s.lines(it.text, s.w-sw) { // sehr lange Einträge umbrechen
			w := s.GetStringWidth(part) + sw + 5
			if x > 0 && x+w > s.w {
				x, line = 0, line+1
			}
			out = append(out, sfLegendItem{text: part, color: it.color, hatch: it.hatch && it.color != "", x: x, line: line})
			x += w
			it.color = "" // Farbfeld nur vor der ersten Zeile
			sw = 0
		}
	}
	if len(out) == 0 {
		return nil, 0
	}
	return out, line + 1
}

func renderShiftPDF(d *shiftPDFDoc) ([]byte, error) {
	size, name, maxDays := "A4", sfNameA4, sfMaxDaysA4
	if d.A3 {
		size, name, maxDays = "A3", sfNameA3, sfMaxDaysA3
	}
	lang := d.Lang
	s := &shiftSheet{stPDF: newSTPDFSize("L", size, d.Stamp, 10), d: d, name: name}
	legend, legendLines := s.legendLayout()
	legendH := float64(legendLines) * 4.2
	s.bottom = s.h - sfMargin - 5 - legendH - 1

	logoW, logoH := 0.0, 0.0
	if d.Logo != "" {
		if w, h := imageSize(d.Logo); w > 0 && h > 0 {
			logoH = 12
			logoW = float64(w) * logoH / float64(h)
			if logoW > 45 {
				logoW, logoH = 45, 45*float64(h)/float64(w)
			}
		}
	}

	info := []string{}
	add := func(label, v string) {
		if v != "" {
			info = append(info, tr(lang, label)+": "+v)
		}
	}
	dept := d.Dept
	if dept == "" {
		dept = tr(lang, "Alle Abteilungen")
	}
	add("Abteilung", dept)
	add("Gruppe", d.Group)
	plan := d.Plan
	if plan == "" {
		plan = tr(lang, "Alle Pläne")
	}
	add("Plan", plan)
	add("Schichtmodell", d.Model)
	from, to := d.Days[0].Date, d.Days[len(d.Days)-1].Date
	_, w1 := from.ISOWeek()
	_, w2 := to.ISOWeek()
	week := tr(lang, "KW") + " " + strconv.Itoa(w1)
	if w2 != w1 {
		week += "–" + strconv.Itoa(w2)
	}
	add("Zeitraum", from.Format("02.01.2006")+" – "+to.Format("02.01.2006")+" ("+week+")")

	s.SetHeaderFunc(func() {
		s.SetTextColor(20, 20, 20)
		top := sfMargin
		if logoH > 0 && !pdfImage(s.Fpdf, d.Logo, sfMargin, top, logoW, logoH) {
			logoW, logoH = 0, 0
		}
		s.font("B", 14)
		s.SetXY(sfMargin, top)
		s.CellFormat(s.w, 6.5, stPDFText(tr(lang, "Schichtplan")), "", 1, "R", false, 0, "")
		s.font("", 8)
		s.SetTextColor(90, 90, 90)
		for _, l := range []string{d.Company, d.Address} {
			if l != "" {
				s.SetX(sfMargin)
				s.CellFormat(s.w, 3.8, stPDFText(l), "", 1, "R", false, 0, "")
			}
		}
		y := max(s.GetY(), top+logoH, top+9) + 1.5
		s.SetDrawColor(190, 190, 190)
		s.SetLineWidth(0.2)
		s.Line(sfMargin, y, sfMargin+s.w, y)
		y += 1.2
		s.SetTextColor(20, 20, 20)
		s.font("B", 9)
		for _, l := range s.lines(strings.Join(info, "  ·  "), s.w) {
			s.SetXY(sfMargin, y)
			s.CellFormat(s.w, 4.4, l, "", 0, "L", false, 0, "")
			y += 4.4
		}
		s.font("", 7.5)
		s.SetTextColor(110, 110, 110)
		stand := tr(lang, "Stand") + ": " + d.Stamp.In(workLocation).Format("02.01.2006 15:04")
		if d.By != "" {
			stand += " · " + d.By
		}
		s.SetXY(sfMargin, y)
		s.CellFormat(s.w, 3.8, stPDFText(stand), "", 0, "L", false, 0, "")
		s.SetTextColor(20, 20, 20)
		s.SetXY(sfMargin, y+5)
		if len(s.days) > 0 {
			s.dayHead()
		}
	})
	s.SetFooterFunc(func() {
		y := s.bottom + 1.5
		for _, it := range legend {
			x, ly := sfMargin+it.x, y+float64(it.line)*4.2
			if it.color != "" {
				c := sfParse(it.color).light(0.55)
				s.SetFillColor(c.r, c.g, c.b)
				s.SetDrawColor(130, 130, 130)
				s.Rect(x, ly+0.7, 3.2, 2.8, "FD")
				if it.hatch {
					s.hatch(x, ly+0.7, 3.2, 2.8)
				}
				x += 4.5
			}
			s.font("", 7.5)
			s.SetTextColor(40, 40, 40)
			s.SetXY(x, ly)
			s.CellFormat(s.GetStringWidth(it.text)+1, 4.2, it.text, "", 0, "L", false, 0, "")
		}
		s.font("", 7)
		s.SetTextColor(110, 110, 110)
		s.SetXY(sfMargin, s.h-sfMargin+1)
		left := d.Legal
		if left == "" {
			left = d.Company
		}
		s.CellFormat(s.w-35, 4, s.fit(left, s.w-37), "", 0, "L", false, 0, "")
		s.SetXY(sfMargin+s.w-35, s.h-sfMargin+1)
		s.CellFormat(35, 4, stPDFText(tr(lang, "Seite %d von %s", s.PageNo(), "{nb}")), "", 0, "R", false, 0, "")
		s.SetTextColor(20, 20, 20)
	})

	for at := 0; at < len(d.Days); at += maxDays {
		s.days = d.Days[at:min(at+maxDays, len(d.Days))]
		s.col = (s.w - s.name) / float64(len(s.days))
		s.times = s.col >= 18
		s.AddPage()
		s.table()
	}
	if len(d.Phones) > 0 {
		s.phones()
	}
	return s.bytes()
}

// dayHead: Tageszeile der Tabelle (Wochentag, Datum, Kalenderwoche am Montag).
func (s *shiftSheet) dayHead() {
	lang := s.d.Lang
	y := s.GetY()
	s.SetDrawColor(150, 150, 150)
	s.SetLineWidth(0.2)
	s.SetFillColor(238, 241, 245)
	s.Rect(sfMargin, y, s.name, sfHeadH, "FD")
	s.font("B", 8.5)
	s.SetXY(sfMargin, y+4.2)
	s.CellFormat(s.name, 4.2, stPDFText(tr(lang, "Mitarbeiter")), "", 0, "L", false, 0, "")
	x := sfMargin + s.name
	size := 8.0
	if s.col < 11 {
		size = 6.5
	}
	for _, day := range s.days {
		s.dayFill(day, 238, 241, 245)
		s.Rect(x, y, s.col, sfHeadH, "FD")
		s.font("", size)
		s.SetXY(x, y+0.6)
		s.CellFormat(s.col, 3.6, s.fit(shortWeekday(lang, day.Date.Weekday()), s.col-0.4), "", 0, "C", false, 0, "")
		s.font("B", size)
		s.SetXY(x, y+4.2)
		// Datum mit Monat, notfalls etwas kleiner; nur in ganz schmalen Spalten der Tag allein
		label, ds := day.Date.Format("02.01."), size
		s.SetCellMargin(0)
		for ds > 5.5 && s.GetStringWidth(label) > s.col-0.3 {
			ds -= 0.25
			s.font("B", ds)
		}
		if s.GetStringWidth(label) > s.col-0.3 {
			label = day.Date.Format("2.")
			s.font("B", size)
		}
		s.CellFormat(s.col, 3.8, label, "", 0, "C", false, 0, "")
		s.SetCellMargin(1)
		s.font("", 6)
		s.SetTextColor(100, 100, 100)
		s.SetXY(x, y+8.3)
		switch {
		case day.Holiday != "" && s.col >= 18:
			s.CellFormat(s.col, 3.4, s.fit(day.Holiday, s.col-0.6), "", 0, "C", false, 0, "")
		case day.Date.Weekday() == time.Monday || day.Date.Equal(s.days[0].Date):
			_, wk := day.Date.ISOWeek()
			kw := tr(lang, "KW") + " " + strconv.Itoa(wk)
			if s.col < 9 {
				kw = strconv.Itoa(wk)
			}
			s.CellFormat(s.col, 3.4, s.fit(kw, s.col-0.2), "", 0, "C", false, 0, "")
		}
		s.SetTextColor(20, 20, 20)
		x += s.col
	}
	s.weekLines(y, sfHeadH)
	s.SetXY(sfMargin, y+sfHeadH)
}

// dayFill: Hintergrund eines Tages (Feiertag, Wochenende, sonst die genannte Farbe).
func (s *shiftSheet) dayFill(day shiftPDFDay, r, g, b int) {
	switch wd := day.Date.Weekday(); {
	case day.Holiday != "":
		s.SetFillColor(250, 228, 228)
	case wd == time.Saturday || wd == time.Sunday:
		s.SetFillColor(222, 226, 232)
	default:
		s.SetFillColor(r, g, b)
	}
}

// weekLines: kräftigere Linie vor jedem Montag.
func (s *shiftSheet) weekLines(y, h float64) {
	s.SetDrawColor(80, 80, 80)
	s.SetLineWidth(0.45)
	for i, day := range s.days {
		if i > 0 && day.Date.Weekday() == time.Monday {
			x := sfMargin + s.name + float64(i)*s.col
			s.Line(x, y, x, y+h)
		}
	}
	s.SetLineWidth(0.2)
}

func (s *shiftSheet) groupRow(title string) {
	y := s.GetY()
	s.SetFillColor(250, 246, 232)
	s.SetDrawColor(150, 150, 150)
	s.Rect(sfMargin, y, s.w, sfGroupH, "FD")
	s.font("B", 8.5)
	s.SetXY(sfMargin, y)
	s.CellFormat(s.w, sfGroupH, s.fit(title, s.w-3), "", 0, "L", false, 0, "")
	s.SetXY(sfMargin, y+sfGroupH)
}

func (s *shiftSheet) entryHeight(e shiftPDFEntry) float64 {
	if s.times && e.Kind == shiftPDFShift {
		return sfEntryTime
	}
	return sfEntry
}

// rowHeight: Höhe einer Person – Name (auch zweizeilig) und das vollste Tagesfeld.
func (s *shiftSheet) rowHeight(row shiftPDFRow) (float64, []string) {
	s.font("B", 8)
	name := s.lines(row.Name, s.name)
	h := float64(len(name))*3.8 + 1.4
	for _, day := range s.days {
		sum := 1.0
		for _, e := range row.Cells[day.Date.Format(dayISO)] {
			sum += s.entryHeight(e)
		}
		h = max(h, sum)
	}
	return max(h, 6.2), name
}

func (s *shiftSheet) table() {
	if len(s.d.Groups) == 0 {
		s.font("", 10)
		s.SetXY(sfMargin, s.GetY()+4)
		s.CellFormat(s.w, 6, stPDFText(tr(s.d.Lang, "Keine Einteilungen in diesem Zeitraum.")), "", 1, "L", false, 0, "")
		return
	}
	for _, g := range s.d.Groups {
		for i, row := range g.Rows {
			h, name := s.rowHeight(row)
			head := 0.0
			if i == 0 && g.Title != "" {
				head = sfGroupH
			}
			title := g.Title
			if s.GetY()+head+h > s.bottom {
				s.AddPage()
				if i > 0 && title != "" {
					title += " " + tr(s.d.Lang, "(Fortsetzung)")
					head = sfGroupH
				}
			}
			if head > 0 {
				s.groupRow(title)
			}
			s.row(row, name, h)
		}
	}
}

func (s *shiftSheet) row(row shiftPDFRow, name []string, h float64) {
	y := s.GetY()
	s.SetDrawColor(170, 170, 170)
	s.Rect(sfMargin, y, s.name, h, "D")
	s.font("B", 8)
	for i, l := range name {
		s.SetXY(sfMargin, y+0.7+float64(i)*3.8)
		s.CellFormat(s.name, 3.8, l, "", 0, "L", false, 0, "")
	}
	x := sfMargin + s.name
	size := 7.5
	if s.col < 9 {
		size = 6.2
	}
	for _, day := range s.days {
		s.dayFill(day, 255, 255, 255)
		s.SetDrawColor(170, 170, 170)
		s.Rect(x, y, s.col, h, "FD")
		ey := y + 0.5
		for _, e := range row.Cells[day.Date.Format(dayISO)] {
			eh := s.entryHeight(e)
			c := sfColor{226, 232, 240}
			if e.Color != "" {
				c = sfParse(e.Color).light(0.6)
			}
			s.SetFillColor(c.r, c.g, c.b)
			s.SetDrawColor(120, 120, 120)
			style := "F"
			if e.Draft || e.Pending {
				style = "FD"
				s.SetDashPattern([]float64{0.8, 0.6}, 0)
			}
			if e.Hatch && style == "F" {
				style = "FD"
			}
			s.Rect(x+0.4, ey, s.col-0.8, eh-0.4, style)
			s.SetDashPattern([]float64{}, 0)
			if e.Hatch {
				s.hatch(x+0.4, ey, s.col-0.8, eh-0.4)
			}
			code := e.Code
			if e.Draft {
				code += "*"
			}
			if e.Pending {
				code += "?"
			}
			s.font("B", size)
			s.SetCellMargin(0)
			if e.Full != "" {
				full := e.Full
				if e.Pending {
					full += "?"
				}
				if s.GetStringWidth(full) <= s.col-1.6 {
					code = full
				}
			}
			s.SetXY(x+0.5, ey)
			s.CellFormat(s.col-1, sfEntry-0.4, s.fit(code, s.col-1.2), "", 0, "C", false, 0, "")
			if s.times && e.Time != "" {
				s.font("", 6.2)
				s.SetXY(x+0.5, ey+3)
				s.CellFormat(s.col-1, 3, s.fit(e.Time, s.col-1.2), "", 0, "C", false, 0, "")
			}
			s.SetCellMargin(1)
			ey += eh
		}
		x += s.col
	}
	s.weekLines(y, h)
	s.SetXY(sfMargin, y+h)
}

// hatch: dünne schräge Linien – Urlaub bleibt auch im Schwarzweißdruck von den Schichten unterscheidbar.
func (s *shiftSheet) hatch(x, y, w, h float64) {
	s.ClipRect(x, y, w, h, false)
	s.SetDrawColor(110, 110, 110)
	s.SetLineWidth(0.1)
	for at := x - h; at < x+w; at += 2.2 {
		s.Line(at, y+h, at+h, y)
	}
	s.ClipEnd()
	s.SetLineWidth(0.2)
}

// phones: Telefonnummern der Sonderdienste (nur Dienstarten mit „Telefon anzeigen“).
func (s *shiftSheet) phones() {
	lang := s.d.Lang
	s.days = nil // keine Tageszeile auf Folgeseiten
	heading := func() {
		s.SetXY(sfMargin, s.GetY()+3)
		s.font("B", 9.5)
		s.CellFormat(s.w, 5.5, stPDFText(tr(lang, "Erreichbarkeit der Sonderdienste")), "B", 1, "L", false, 0, "")
	}
	if s.GetY()+16 > s.bottom {
		s.AddPage()
	}
	heading()
	for _, p := range s.d.Phones {
		if s.GetY()+4.6 > s.bottom {
			s.AddPage()
			heading()
		}
		s.font("", 8.5)
		s.SetX(sfMargin)
		s.CellFormat(70, 4.6, s.fit(p.Duty, 68), "", 0, "L", false, 0, "")
		s.CellFormat(80, 4.6, s.fit(p.Name, 78), "", 0, "L", false, 0, "")
		s.CellFormat(60, 4.6, s.fit(p.Phone, 58), "", 1, "L", false, 0, "")
	}
}
