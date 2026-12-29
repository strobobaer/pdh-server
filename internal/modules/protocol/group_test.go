package protocol

import (
	"bytes"
	"reflect"
	"strconv"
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
		// große und kleine Anteile zusammen: nichts geht verloren (float64 rundete hier)
		{[]string{"900000000000 Stk.", "0.000001 Stk."}, "900000000000.000001 Stk."},
		{[]string{"100000000000,000001 l", "100000000000,000001 l"}, "200000000000,000002 l"},
		{[]string{"0.1", "0.2", "-0.3"}, "0"},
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

// Der Firmenkopf ändert nur Kopf, Fuß und Ränder einer Seite: Bedingung und Inhalt bleiben (Browserprüfung 28.12.2026).
func TestPageConditionWithLetterhead(t *testing.T) {
	lh := Letterhead{Margin: 15, HeaderH: 10, FooterH: 8, Width: 180, Header: []Element{{Type: ElText, Text: "Firma", W: 80, H: 5}}}
	empty := Data{Tables: map[string]Table{"parts": {}}}
	for _, mode := range []string{FrameCompany, FrameNone, FrameOwn} {
		tpl := condTpl("parts")
		tpl.HeadMode, tpl.FootMode = mode, mode
		tpl = tpl.WithLetterhead(lh)
		if list, pages := traced(t, tpl, empty); pages != 2 || has(list, "zwei") {
			t.Errorf("Kopf %q: leere Seite gedruckt (%d Seiten) %s", mode, pages, texts(list))
		}
		if strings.Contains(officeAll(Office(tpl, empty, Stamp{}).Body), "zwei") {
			t.Errorf("Kopf %q: Word/Excel enthält die leere Seite", mode)
		}
	}
	// Jedes Feld der Seitenart kommt wieder heraus (neue Felder dürfen nicht still verloren gehen).
	var full PageSet
	v := reflect.ValueOf(&full).Elem()
	for i := range v.NumField() {
		switch f := v.Field(i); f.Kind() {
		case reflect.Float64:
			f.SetFloat(float64(i + 1))
		case reflect.String:
			f.SetString("x")
		default:
			f.Set(reflect.ValueOf([]Element{{Type: ElText, Text: v.Type().Field(i).Name}}))
		}
	}
	tpl := Template{HeadMode: FrameOwn, FootMode: FrameOwn, More: []PageSet{full}}
	if got := tpl.WithLetterhead(lh).More[0]; !reflect.DeepEqual(got, full) {
		t.Errorf("Seitenart verändert:\n%+v\n%+v", got, full)
	}
}

// Kappt die Datensatzgrenze eine Gruppe, steht ihre Zwischensumme (über alle Datensätze) trotzdem da, gekennzeichnet.
func TestGroupedRepeatLimitKeepsSubtotal(t *testing.T) {
	tpl := Template{Margin: 15, Body: []Element{
		{Type: ElRepeat, Source: "parts", W: 30, H: 5, Cols: 6, GroupBy: "name", GroupSum: "qty", Columns: []Column{{Key: "name"}, {Key: "qty"}}},
		{Type: ElText, Text: "{qty}", W: 25, H: 4},
	}}
	parts := func(a, b int) Data {
		var tab Table
		for i := range a + b {
			name := "A"
			if i >= a {
				name = "B"
			}
			tab.Rows = append(tab.Rows, Row{Cells: map[string]string{"name": name, "qty": "1 Stk."}})
		}
		return Data{Tables: map[string]Table{"parts": tab}}
	}
	cut := "Summe A: " + strconv.Itoa(MaxRepeatRecords+10) + " Stk. (samt nicht gedruckter Einträge)"
	full := "Summe A: " + strconv.Itoa(MaxRepeatRecords) + " Stk."
	for _, c := range []struct {
		a, b int
		want string
	}{{MaxRepeatRecords + 10, 3, cut}, {MaxRepeatRecords, 3, full}} {
		d := parts(c.a, c.b)
		list, _ := traced(t, tpl, d)
		find(t, list, c.want)
		if has(list, "Summe B") || !has(list, "weitere Einträge nicht gedruckt") {
			t.Fatalf("a=%d: Rest falsch", c.a)
		}
		if out := officeAll(Office(tpl, d, Stamp{}).Body); !strings.Contains(out, c.want+"|") || strings.Contains(out, "Summe B") {
			t.Fatalf("a=%d: Word/Excel ohne %q", c.a, c.want)
		}
	}
	// Die Tabelle hat keine Datensatzgrenze: sie druckt alles samt beider Summen.
	table := Template{Margin: 15, Body: []Element{{Type: ElTable, Source: "parts", W: 80, H: 10, GroupBy: "name", GroupSum: "qty",
		Columns: []Column{{Key: "name", W: 50}, {Key: "qty", W: 30}}}}}
	list, _ := traced(t, table, parts(MaxRepeatRecords+10, 3))
	find(t, list, "Summe A")
	find(t, list, "Summe B")
	find(t, list, "3 Stk.")
}

// Dasselbe an der Seitengrenze: was nicht mehr gedruckt wird, fehlt nicht in der Summe.
func TestGroupedRepeatPageLimitKeepsSubtotal(t *testing.T) {
	var tab Table
	for range MaxRepeatPages + 50 {
		tab.Rows = append(tab.Rows, Row{Cells: map[string]string{"name": "A", "qty": "1 Stk."}})
	}
	tpl := Template{Margin: 15, Body: []Element{
		{Type: ElRepeat, Source: "parts", W: 80, H: 200, GroupBy: "name", GroupSum: "qty", Columns: []Column{{Key: "name"}, {Key: "qty"}}},
		{Type: ElText, Text: "{qty}", W: 25, H: 4},
	}}
	list, _ := traced(t, tpl, Data{Tables: map[string]Table{"parts": tab}})
	find(t, list, "Summe A: "+strconv.Itoa(MaxRepeatPages+50)+" Stk. (samt nicht gedruckter Einträge)")
}

// Alle Datensätze passen noch bis zur Seitengrenze, nur die letzte Zwischensumme nicht mehr: sie fehlt trotzdem nicht.
func TestGroupedRepeatPageLimitLastSubtotal(t *testing.T) {
	var tab Table
	for range MaxRepeatPages - 1 { // Blatt 1 trägt die Überschrift, jede Karte füllt ein eigenes Blatt
		tab.Rows = append(tab.Rows, Row{Cells: map[string]string{"name": "A", "qty": "1 Stk."}})
	}
	tpl := Template{Margin: 15, Body: []Element{
		{Type: ElRepeat, Source: "parts", W: 80, H: 272, GroupBy: "name", GroupSum: "qty", Columns: []Column{{Key: "name"}, {Key: "qty"}}},
		{Type: ElText, Text: "{qty}", W: 25, H: 4},
	}}
	list, pages := traced(t, tpl, Data{Tables: map[string]Table{"parts": tab}})
	find(t, list, "Summe A: "+strconv.Itoa(MaxRepeatPages-1)+" Stk.")
	if pages != MaxRepeatPages || has(list, "weitere Einträge") || has(list, "samt nicht gedruckter") {
		t.Fatalf("nicht der gemeinte Fall: %d Seiten", pages)
	}
}
