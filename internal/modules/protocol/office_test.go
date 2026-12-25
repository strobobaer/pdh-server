package protocol

import (
	"testing"

	"pdh/internal/core/office"
)

func officeText(blocks []office.Block) string {
	out := ""
	for _, b := range blocks {
		if b.Para != nil {
			out += b.Para.Text + "\n"
		}
		if b.Table != nil {
			for _, r := range b.Table.Rows {
				for _, c := range r.Cells {
					for _, p := range c.Paras {
						out += p.Text + "|"
					}
				}
				out += "\n"
			}
		}
	}
	return out
}

func TestOfficeFromTemplate(t *testing.T) {
	num := 12.5
	tpl := Template{Name: "Probe", Margin: 15,
		Header: []Element{{Type: ElText, Text: "{company}", W: 100, H: 6}, {Type: ElText, Text: "{number_line}", X: 110, W: 70, H: 6}},
		Footer: []Element{{Type: ElPageNumber, W: 180, H: 4}},
		Body: []Element{
			{Type: ElText, Text: "Hallo {person}", W: 180, H: 6},
			{Type: ElText, Text: "{leer}", Y: 6, W: 180, H: 6, HideEmpty: true},
			{Type: ElField, Text: "Datum", Field: "date", Y: 12, W: 90, H: 5},
			{Type: ElField, Text: "Anlage", Field: "infra", Y: 17, W: 90, H: 5},
			{Type: ElTable, Source: "t", Y: 24, W: 180, H: 8, Style: Style{Grid: true}, Columns: []Column{{Key: "number", Title: "Nummer", W: 90}, {Key: "qty", Title: "Menge", W: 90}}},
			{Type: ElInNumber, Y: 36, W: 90, H: 10, Input: &Input{Key: "n", Label: "Gewicht", Unit: "kg"}},
		}}
	d := Data{Fields: map[string]string{"company": "ACME", "person": "Ina", "date": "01.02.2026", "infra": "Presse"},
		Tables:  map[string]Table{"t": {Rows: []Row{{Cells: map[string]string{"number": "4711", "qty": "3 Stk"}}}}},
		Answers: map[string]Answer{"n": {Text: "12,5 kg", Number: &num}}}
	doc := Office(tpl, d, Stamp{Number: "WP-1", Draft: true})
	if got := officeText(doc.Header); got != "ENTWURF – noch nicht freigegeben\nACME|WP-1|\n" {
		t.Errorf("Kopf: %q", got)
	}
	if got, want := officeText(doc.Footer), "Seite "+office.PageToken+" von "+office.PagesToken+"\n"; got != want {
		t.Errorf("Fuß: %q", got)
	}
	want := "Hallo Ina\nDatum|01.02.2026|\nAnlage|Presse|\nNummer|Menge|\n4711|3 Stk|\nGewicht [kg]|12,5 kg|\n"
	if got := officeText(doc.Body); got != want {
		t.Errorf("Inhalt: %q", got)
	}
	for _, b := range doc.Body {
		if b.Table == nil {
			continue
		}
		for _, r := range b.Table.Rows {
			for _, c := range r.Cells {
				switch c.Paras[0].Text {
				case "4711":
					if c.Typed {
						t.Error("Kennung wird als Zahl gelesen")
					}
				case "3 Stk", "01.02.2026":
					if !c.Typed {
						t.Errorf("%q wird nicht gelesen", c.Paras[0].Text)
					}
				case "12,5 kg":
					if c.Value != 12.5 {
						t.Errorf("Zahl der Antwort: %v", c.Value)
					}
				}
			}
		}
	}
}
