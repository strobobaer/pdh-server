package web

// Schichtplan als Word und Excel: dieselben Daten wie das PDF (shift_pdf.go), je Woche eine Seite bzw. ein Blatt.

import (
	"fmt"
	"maps"
	"strconv"
	"strings"
	"time"

	"pdh/internal/core/office"
	"pdh/internal/modules/protocol"
)

func (c sfColor) hex() string { return fmt.Sprintf("%02X%02X%02X", c.r, c.g, c.b) }

func shiftOfficeDoc(d *shiftPDFDoc, tpl shiftDocTemplate) *office.Doc {
	lang := d.Lang
	doc := &office.Doc{Title: tr(lang, "Schichtplan"), Landscape: !d.Portrait, A3: d.A3, Margin: sfMargin}
	pageW, label := 297.0, sfLabelA4
	if d.A3 {
		pageW, label = 420, sfLabelA3
	} else if d.Portrait {
		pageW, label = 210, sfLabelA4P
	}
	width := pageW - 2*sfMargin
	title := tr(lang, "Schichtplan")
	if tpl.Title != "" {
		title = tpl.Title
	}
	if len(d.Title) > 0 {
		title += " – " + strings.Join(d.Title, ", ")
	}

	// Kopf und Fuß wie applyFrame: „Firmenkopf“ und „ohne“ ersetzen Logo, Firma, Anschrift bzw. Pflichtangaben und Seitenzahl.
	headTitle := false
	var frameHead, frameFoot []office.Block
	if f := d.Frame; f != nil {
		if f.HeadMode != protocol.FrameOwn {
			tpl.Logo, tpl.Company, tpl.Address = false, false, false
		}
		if f.FootMode != protocol.FrameOwn {
			tpl.Legal, tpl.PageNumbers = false, false
		}
		lh := f.Letterhead.Scaled(width)
		var head, foot []protocol.Element
		if f.HeadMode == protocol.FrameCompany {
			head = lh.Header
		}
		if f.FootMode == protocol.FrameCompany {
			foot = lh.Footer
		}
		for _, e := range head {
			headTitle = headTitle || strings.Contains(e.Text, "{head_title}")
		}
		data := f.Data
		data.Fields = maps.Clone(f.Data.Fields)
		if data.Fields == nil {
			data.Fields = map[string]string{}
		}
		data.Fields["head_title"], data.Fields["title"], data.Fields["doc_name"] = title, title, title
		data.Fields["date"] = formDate(d.Stamp)
		frameHead, frameFoot = protocol.OfficeFrame(head, foot, width, data, protocol.Stamp{Number: f.Number})
	}
	doc.Header = frameHead
	if tpl.Logo {
		if img := office.LoadImage(d.Logo, 40, 10); img != nil {
			doc.Header = append(doc.Header, office.P(office.Para{Image: img}))
		}
	}
	if tpl.Company && d.Company != "" {
		doc.Header = append(doc.Header, office.P(office.Para{Text: d.Company, Gray: 100, Size: 7.5, Align: "R"}))
	}
	if tpl.Address && d.Address != "" {
		doc.Header = append(doc.Header, office.P(office.Para{Text: d.Address, Gray: 100, Size: 7.5, Align: "R"}))
	}
	left := d.Legal
	if left == "" {
		left = d.Company
	}
	if tpl.Legal && left != "" {
		doc.Footer = append(doc.Footer, office.P(office.Para{Text: left, Gray: 110, Size: 7}))
	}
	if tpl.PageNumbers {
		page := strings.NewReplacer("%d", office.PageToken, "%s", office.PagesToken).Replace(tr(lang, "Seite %d von %s"))
		doc.Footer = append(doc.Footer, office.P(office.Para{Text: page, Gray: 110, Size: 7, Align: "R"}))
	}
	doc.Footer = append(doc.Footer, frameFoot...)

	sheet := &shiftSheet{d: d}
	chipParas := func(c shiftPDFChip) []office.Para {
		name := c.Name
		if c.Draft {
			name += " *"
		}
		out := []office.Para{{Text: name, Size: 8}}
		for _, l := range append(sheet.chipLines(c), sheet.chipNumbers(c)...) {
			out = append(out, office.Para{Text: l, Size: 7})
		}
		return out
	}
	day := (width - label) / 7
	for i := range d.Weeks {
		week := &d.Weeks[i]
		first, lastDay := week.Days[0].Date, week.Days[6].Date
		_, wk := first.ISOWeek()
		kw := tr(lang, "KW") + " " + strconv.Itoa(wk)
		doc.Body = append(doc.Body, office.Block{Sheet: kw})
		if !headTitle {
			doc.Body = append(doc.Body, office.P(office.Para{Text: title, Bold: true, Size: 14}))
		}
		info := []string{kw + " · " + first.Format("02.01.") + " – " + lastDay.Format("02.01.2006")}
		for _, f := range [][2]string{{"Gruppe", d.Group}, {"Plan", d.Plan}, {"Schichtmodell", d.Model}} {
			if f[1] != "" && tpl.Filters {
				info = append(info, tr(lang, f[0])+": "+f[1])
			}
		}
		doc.Body = append(doc.Body, office.P(office.Para{Text: strings.Join(info, "  ·  "), Bold: true, Size: 9}))
		if tpl.Stand {
			stand := tr(lang, "Stand") + ": " + d.Stamp.In(workLocation).Format("02.01.2006 15:04")
			if d.By != "" {
				stand += " · " + d.By
			}
			doc.Body = append(doc.Body, office.P(office.Para{Text: stand, Gray: 100, Size: 7.5}))
		}
		if len(d.Responsible) > 0 && tpl.Responsible {
			doc.Body = append(doc.Body, office.P(office.Para{Text: tr(lang, "Verantwortlich") + ": " + strings.Join(d.Responsible, ", "), Bold: true}))
		}
		parts := sheet.parts(week)
		if len(parts) == 0 {
			doc.Body = append(doc.Body, office.P(office.Para{Text: tr(lang, "Keine Einteilungen in diesem Zeitraum."), Size: 10}))
			continue
		}

		t := &office.Table{Grid: true, Widths: []float64{label}}
		names := []office.Cell{{Paras: []office.Para{{Text: tr(lang, "Schicht"), Bold: true, Size: 8.5}}, Fill: "F3F3F3"}}
		dates := []office.Cell{{Fill: "F3F3F3"}}
		fill := func(x shiftPDFDay, base string) string {
			switch wd := x.Date.Weekday(); {
			case x.Outside:
				return "D6D6D6"
			case x.Holiday != "":
				return "FAE8E8"
			case wd == time.Saturday || wd == time.Sunday:
				return "E8E9EB"
			}
			return base
		}
		for _, x := range week.Days {
			t.Widths = append(t.Widths, day)
			top := shortWeekday(lang, x.Date.Weekday())
			if x.Holiday != "" {
				top += " · " + x.Holiday
			}
			names = append(names, office.Cell{Paras: []office.Para{{Text: top, Size: 7.5, Align: "C"}}, Fill: fill(x, "F3F3F3")})
			dates = append(dates, office.Cell{Paras: []office.Para{{Text: x.Date.Format("02.01."), Bold: true, Align: "C"}},
				Value: x.Date, NumFmt: "dd.mm.", Fill: fill(x, "F3F3F3")})
		}
		t.Rows = []office.Row{{Cells: names, Head: true}, {Cells: dates, Head: true}}
		for _, p := range parts {
			if p.row == nil {
				t.Rows = append(t.Rows, office.Row{Cells: []office.Cell{{Paras: []office.Para{{Text: p.title, Bold: true, Size: 8}}, Span: 8, Fill: "ECECEC"}}})
				continue
			}
			row := p.row
			cells := []office.Cell{{Paras: []office.Para{{Text: row.Title, Bold: true, Size: 8.5}, {Text: row.Sub, Gray: 90, Size: 7}},
				Fill: sfParse(row.Color).light(0.76).hex()}}
			for i, c := range row.Cells {
				x := week.Days[i]
				cell := office.Cell{Fill: fill(x, "")}
				for _, person := range c.People {
					cell.Paras = append(cell.Paras, chipParas(person)...)
				}
				if row.MinStaff > 0 && !x.Outside {
					cell.Paras = append(cell.Paras, office.Para{Text: strconv.Itoa(len(c.People)) + "/" + strconv.Itoa(row.MinStaff), Size: 7, Bold: c.Under})
				}
				if c.Under && !x.Outside {
					cell.Fill = "FFD9D2"
				}
				cells = append(cells, cell)
			}
			t.Rows = append(t.Rows, office.Row{Cells: cells})
		}
		doc.Body = append(doc.Body, office.Block{Table: t})

		var legend []string
		add := func(on bool, text string) {
			if on {
				legend = append(legend, text)
			}
		}
		add(tpl.LegendUnder, tr(lang, "Mindestbesetzung unterschritten"))
		add(d.HasExternal && tpl.LegendExternal, tr(lang, "extern = ohne Benutzerkonto"))
		add(d.HasPending && tpl.LegendPending, "? = "+tr(lang, "beantragt, noch nicht genehmigt"))
		add(d.HasDraft && tpl.LegendDraft, "* = "+tr(lang, "Entwurf, noch nicht veröffentlicht"))
		if len(legend) > 0 {
			doc.Body = append(doc.Body, office.P(office.Para{Text: strings.Join(legend, "  ·  "), Gray: 60, Size: 7}))
		}
	}
	return doc
}
