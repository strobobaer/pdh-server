package protocol

import (
	"bytes"
	"strings"
	"testing"

	"pdh/internal/core/office"
)

func timesRows() Table {
	row := func(infra, date, dur string) Row {
		return Row{Cells: map[string]string{"infra": infra, "date": date, "duration": dur}}
	}
	muted := row("Presse", "03.02.", "5h 00min")
	muted.Muted = true
	return Table{Empty: "Keine Buchungen.", Rows: []Row{
		{Group: "Tim"}, row("Presse", "01.02.", "1h 30min"), row("Säge", "01.02.", "20min"),
		{Sum: true, Cells: map[string]string{"duration": "1h 50min", "infra": "Summe 01.02."}},
		row("Presse", "02.02.", "45min"), muted,
	}}
}

func groupedTableTpl(by, sum string) Template {
	return Template{Margin: 15, Body: []Element{{Type: ElTable, Source: "times", W: 180, H: 10, GroupBy: by, GroupSum: sum,
		Columns: []Column{{Key: "date", W: 30}, {Key: "infra", W: 110}, {Key: "duration", W: 40}}}}}
}

func texts(list []drawn) string {
	var b []string
	for _, d := range list {
		b = append(b, d.text)
	}
	return strings.Join(b, "|")
}

func TestGroupedTableWithSubtotals(t *testing.T) {
	d := Data{Tables: map[string]Table{"times": timesRows()}}
	list, _ := traced(t, groupedTableTpl("infra", "duration"), d)
	want := "Presse|01.02.|Presse|1h 30min|02.02.|Presse|45min|03.02.|Presse|5h 00min|Summe Presse|2h 15min|Säge|01.02.|Säge|20min|Summe Säge|20min"
	if got := texts(list); got != want {
		t.Fatalf("gezeichnet:\n%s\nerwartet:\n%s", got, want)
	}
	if len(d.Tables["times"].Rows) != 6 {
		t.Fatal("Daten wurden verändert")
	}
	list, _ = traced(t, groupedTableTpl("infra", ""), d)
	if has(list, "Summe") || has(list, "Tim") {
		t.Fatalf("ohne Zwischensumme keine Summen, keine Überschriften der Quelle: %v", texts(list))
	}
	list, _ = traced(t, groupedTableTpl("", ""), d)
	find(t, list, "Tim")
	find(t, list, "Summe 01.02.")
}

func TestGroupedTableOffice(t *testing.T) {
	doc := Office(groupedTableTpl("infra", "duration"), Data{Tables: map[string]Table{"times": timesRows()}}, Stamp{})
	out := officeAll(doc.Body)
	for _, s := range []string{"Summe Presse", "2h 15min", "Summe Säge"} {
		if !strings.Contains(out, s) {
			t.Errorf("%q fehlt: %s", s, out)
		}
	}
}

func officeAll(blocks []office.Block) string {
	var b strings.Builder
	for _, bl := range blocks {
		if bl.Para != nil {
			b.WriteString(bl.Para.Text + "|")
		}
		if bl.Table != nil {
			for _, r := range bl.Table.Rows {
				for _, c := range r.Cells {
					for _, p := range c.Paras {
						b.WriteString(p.Text + "|")
					}
				}
			}
		}
	}
	return b.String()
}

func TestSubtotalValues(t *testing.T) {
	for _, c := range []struct {
		in   []string
		want string
	}{
		{[]string{"2 Stk.", "3 Stk."}, "5 Stk."},
		{[]string{"2.5 Stk.", "1 Stk."}, "3.5 Stk."},
		{[]string{"0,1 l", "0,2 l"}, "0,3 l"},
		{[]string{"2 Stk.", "1,5 m", "1 Stk."}, "3 Stk. + 1,5 m"},
		{[]string{"4", "", "–", "1"}, "5"},
		{[]string{"-1 Stk.", "3 Stk."}, "2 Stk."},
		{[]string{"45min", "1h 30min"}, "2h 15min"},
		{[]string{"", "–"}, "–"},
		{[]string{"2 Stk.", "viele"}, "–"},
		{[]string{"45min", "2 Stk."}, "–"},
	} {
		if got := subtotal(c.in); got != c.want {
			t.Errorf("subtotal(%q) = %q, erwartet %q", c.in, got, c.want)
		}
	}
}

func TestGroupedRepeat(t *testing.T) {
	tpl := Template{Margin: 15, Body: []Element{
		{Type: ElRepeat, Source: "times", W: 80, H: 12, Cols: 2, Gap: 4, GroupBy: "infra", GroupSum: "duration",
			Columns: []Column{{Key: "date"}, {Key: "infra"}, {Key: "duration"}}},
		{Type: ElText, Text: "Am {date}", X: 2, Y: 1, W: 70, H: 5},
	}}
	d := Data{Tables: map[string]Table{"times": timesRows()}}
	list, _ := traced(t, tpl, d)
	want := "Presse|Am 01.02.|Am 02.02.|Am 03.02.|Summe Presse: 2h 15min|Säge|Am 01.02.|Summe Säge: 20min"
	if got := texts(list); got != want {
		t.Fatalf("gezeichnet:\n%s\nerwartet:\n%s", got, want)
	}
	foot, next := find(t, list, "Summe Presse: 2h 15min"), find(t, list, "Säge")
	if foot.y <= find(t, list, "Am 03.02.").y || next.y <= foot.y {
		t.Fatalf("Summe steht nicht zwischen den Gruppen: %v %v", foot, next)
	}
	out := officeAll(Office(tpl, d, Stamp{}).Body)
	if !strings.Contains(out, "Summe Presse: 2h 15min") || !strings.Contains(out, "Summe Säge: 20min") {
		t.Fatalf("Word/Excel ohne Zwischensummen: %s", out)
	}
}

func condTpl(when string) Template {
	page := func(text, when string) PageSet {
		return PageSet{Margin: 15, When: when, Body: []Element{{Type: ElText, Text: text, W: 80, H: 5}}}
	}
	return Template{Margin: 15, Body: []Element{{Type: ElText, Text: "eins", W: 80, H: 5}},
		More: []PageSet{page("zwei", when), page("drei", "")}}
}

func TestPageCondition(t *testing.T) {
	full := Data{Fields: map[string]string{"notes": "x"}, Tables: map[string]Table{"parts": {Rows: []Row{{}}}}}
	empty := Data{Fields: map[string]string{"notes": "  "}, Tables: map[string]Table{"parts": {Empty: "nichts"}}}
	for _, when := range []string{"notes", "parts"} {
		list, pages := traced(t, condTpl(when), full)
		if pages != 3 || !has(list, "zwei") {
			t.Fatalf("%s erfüllt: %d Seiten %s", when, pages, texts(list))
		}
		list, pages = traced(t, condTpl(when), empty)
		if pages != 2 || has(list, "zwei") || find(t, list, "drei").page != 2 {
			t.Fatalf("%s leer: %d Seiten %s", when, pages, texts(list))
		}
		doc := Office(condTpl(when), empty, Stamp{})
		var sheets []string
		for _, b := range doc.Body {
			if b.Sheet != "" {
				sheets = append(sheets, b.Sheet)
			}
		}
		if len(sheets) != 1 || sheets[0] != "Seite 2" || strings.Contains(officeAll(doc.Body), "zwei") {
			t.Fatalf("Word/Excel %s: %v", when, sheets)
		}
		if out, err := Render(condTpl(when), empty, Stamp{}); err != nil || !bytes.HasPrefix(out, []byte("%PDF")) {
			t.Fatal(err)
		}
	}
}
