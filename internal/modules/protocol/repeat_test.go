package protocol

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"pdh/internal/core/office"
)

type drawn struct {
	page int
	x, y float64
	text string
}

func traced(t *testing.T, tpl Template, d Data) ([]drawn, int) {
	t.Helper()
	var out []drawn
	pages := 0
	_, err := RenderWith(tpl, d, Stamp{}, RenderOptions{trace: func(p int, x, y float64, s string) {
		out = append(out, drawn{p, x, y, s})
		pages = max(pages, p)
	}})
	if err != nil {
		t.Fatal(err)
	}
	return out, pages
}

func find(t *testing.T, list []drawn, text string) drawn {
	t.Helper()
	for _, d := range list {
		if d.text == text {
			return d
		}
	}
	t.Fatalf("Text %q nicht gezeichnet: %v", text, list)
	return drawn{}
}

func has(list []drawn, text string) bool {
	for _, d := range list {
		if strings.Contains(d.text, text) {
			return true
		}
	}
	return false
}

func labels(n int) Table {
	t := Table{Empty: "Nichts erfasst."}
	for i := 1; i <= n; i++ {
		t.Rows = append(t.Rows, Row{Cells: map[string]string{"label": fmt.Sprintf("Punkt %d", i)}})
	}
	return t
}

func repeatTpl(cols int, h float64) Template {
	return Template{Margin: 15, Body: []Element{
		{Type: ElRepeat, Source: "checklist", X: 0, Y: 0, W: 80, H: h, Cols: cols, Gap: 4},
		{Type: ElText, Text: "{label}", X: 2, Y: 1, W: 70, H: 5},
		{Type: ElText, Text: "danach", X: 0, Y: h + 3, W: 80, H: 5},
	}}
}

func TestRepeatDownAndFollowing(t *testing.T) {
	list, pages := traced(t, repeatTpl(1, 20), Data{Tables: map[string]Table{"checklist": labels(3)}})
	a, b, c, after := find(t, list, "Punkt 1"), find(t, list, "Punkt 2"), find(t, list, "Punkt 3"), find(t, list, "danach")
	if pages != 1 || a.x != b.x || b.y-a.y != 24 || c.y-b.y != 24 || after.y <= c.y+10 {
		t.Fatalf("Lage falsch: %v %v %v %v", a, b, c, after)
	}
}

func TestRepeatAcross(t *testing.T) {
	list, _ := traced(t, repeatTpl(2, 20), Data{Tables: map[string]Table{"checklist": labels(3)}})
	a, b, c := find(t, list, "Punkt 1"), find(t, list, "Punkt 2"), find(t, list, "Punkt 3")
	if a.y != b.y || b.x-a.x != 84 || c.x != a.x || c.y <= a.y {
		t.Fatalf("Lage falsch: %v %v %v", a, b, c)
	}
}

func TestRepeatPageBreakKeepsRowsWhole(t *testing.T) {
	list, pages := traced(t, repeatTpl(1, 30), Data{Tables: map[string]Table{"checklist": labels(20)}})
	if pages < 3 {
		t.Fatalf("zu wenige Seiten: %d", pages)
	}
	for _, d := range list {
		if d.y > 297-9-30+6 && strings.HasPrefix(d.text, "Punkt") {
			t.Fatalf("Karte ragt über den Inhaltsbereich: %v", d)
		}
	}
	find(t, list, "Punkt 20")
}

func TestRepeatEmpty(t *testing.T) {
	tpl := repeatTpl(1, 20)
	list, _ := traced(t, tpl, Data{Tables: map[string]Table{"checklist": labels(0)}})
	find(t, list, "Nichts erfasst.")
	tpl.Body[0].HideEmpty = true
	list, _ = traced(t, tpl, Data{Tables: map[string]Table{"checklist": labels(0)}})
	if has(list, "Nichts erfasst.") {
		t.Fatal("HideEmpty zeigt den Leertext")
	}
}

func TestRepeatRowFieldsGoFirst(t *testing.T) {
	tpl := Template{Body: []Element{
		{Type: ElRepeat, Source: "times", W: 100, H: 20, Columns: []Column{{Key: "date"}}},
		{Type: ElText, Text: "Am {date} für {title}", W: 90, H: 5},
	}}
	d := Data{Fields: map[string]string{"date": "31.12.", "title": "Presse"}, Tables: map[string]Table{"times": {Rows: []Row{
		{Cells: map[string]string{"date": "01.02."}}, {Cells: map[string]string{}},
		{Group: "Gruppe A"}, {Sum: true, Cells: map[string]string{"date": "Summe"}},
	}}}}
	list, _ := traced(t, tpl, d)
	find(t, list, "Am 01.02. für Presse")
	find(t, list, "Am für Presse")
	find(t, list, "Gruppe A")
	if has(list, "31.12.") || has(list, "Summe") {
		t.Fatalf("Angaben des Dokuments oder Summe in einer Karte: %v", list)
	}
}

func TestRepeatGrowsWithoutOverlap(t *testing.T) {
	tpl := Template{Body: []Element{
		{Type: ElRepeat, Source: "checklist", W: 60, H: 14},
		{Type: ElText, Text: "{label}", W: 40, H: 5},
		{Type: ElText, Text: "unten", Y: 6, W: 40, H: 5},
	}}
	long := strings.Repeat("Wort ", 60)
	list, _ := traced(t, tpl, Data{Tables: map[string]Table{"checklist": {Rows: []Row{{Cells: map[string]string{"label": long}}, {Cells: map[string]string{"label": "kurz"}}}}}})
	var last drawn
	for _, d := range list {
		if d.text == "unten" {
			break
		}
		last = d
	}
	below, short := find(t, list, "unten"), find(t, list, "kurz")
	if below.y < last.y+4 || short.y <= below.y {
		t.Fatalf("Überlappung: %v %v %v", last, below, short)
	}
}

func TestRepeatLimits(t *testing.T) {
	list, pages := traced(t, repeatTpl(1, 20), Data{Tables: map[string]Table{"checklist": labels(MaxRepeatRecords + 7)}})
	if !has(list, "7 weitere Einträge nicht gedruckt") {
		t.Fatal("Hinweis zur Zeilengrenze fehlt")
	}
	list, pages = traced(t, repeatTpl(1, 250), Data{Tables: map[string]Table{"checklist": labels(400)}})
	if pages > MaxRepeatPages+1 || !has(list, "weitere Einträge nicht gedruckt") {
		t.Fatalf("Seitengrenze: %d Seiten", pages)
	}
}

func TestMorePages(t *testing.T) {
	tpl := Template{Margin: 15, HeaderH: 10, Header: []Element{{Type: ElText, Text: "Kopf eins", W: 50, H: 5}},
		Body: []Element{{Type: ElText, Text: "Seite eins", W: 50, H: 5}},
		More: []PageSet{{Margin: 30, Header: []Element{{Type: ElText, Text: "Kopf zwei", W: 50, H: 5}},
			Body: []Element{{Type: ElText, Text: "Seite zwei", W: 50, H: 5}}}}}
	list, pages := traced(t, tpl, Data{})
	one, two, head := find(t, list, "Seite eins"), find(t, list, "Seite zwei"), find(t, list, "Kopf zwei")
	if pages != 2 || one.page != 1 || one.x != 15 || two.page != 2 || two.x != 30 || head.page != 2 {
		t.Fatalf("Seitenarten falsch: %d %v %v %v", pages, one, two, head)
	}
	lh := Letterhead{Margin: 15, HeaderH: 8, Width: 180, Header: []Element{{Type: ElText, Text: "Firma", W: 50, H: 5}}}
	list, _ = traced(t, tpl.WithLetterhead(lh), Data{})
	n := 0
	for _, d := range list {
		if d.text == "Firma" {
			n++
		}
	}
	if n != 2 || has(list, "Kopf zwei") || tpl.More[0].Header[0].Text != "Kopf zwei" {
		t.Fatalf("Firmenkopf nicht auf jeder Seitenart: %d %v", n, list)
	}
}

func repeatText(b []office.Block) string {
	var s strings.Builder
	for _, x := range b {
		if x.Sheet != "" {
			s.WriteString("[" + x.Sheet + "]")
		}
		if x.Para != nil {
			s.WriteString(x.Para.Text + ";")
		}
		if x.Table != nil {
			for _, row := range x.Table.Rows {
				for _, c := range row.Cells {
					for _, p := range c.Paras {
						s.WriteString(p.Text + ";")
					}
					s.WriteString("|")
				}
				s.WriteString("/")
			}
		}
	}
	return s.String()
}

func TestOfficeRepeatAndPages(t *testing.T) {
	tpl := repeatTpl(2, 20)
	tpl.More = []PageSet{{Margin: 15, Body: []Element{{Type: ElText, Text: "Anhang", W: 50, H: 5}}}}
	got := repeatText(Office(tpl, Data{Tables: map[string]Table{"checklist": labels(3)}}, Stamp{}).Body)
	want := "Punkt 1;|Punkt 2;|/Punkt 3;|/danach;[Seite 2]Anhang;"
	if got != want {
		t.Fatalf("Word/Excel: %s", got)
	}
}

// Vorschau: Quellen eines Wiederholbereichs ohne Beispielzeilen bekommen welche, sonst bliebe der Bereich leer.
func TestSampleRepeats(t *testing.T) {
	cols := []Column{{Key: "text", Title: "Maßnahme"}}
	tpl := Template{Body: []Element{{Type: ElRepeat, Source: "checklist", Columns: cols}},
		More: []PageSet{{Body: []Element{{Type: ElRepeat, Source: "actions", Columns: cols}}}}}
	d := Data{Tables: map[string]Table{"checklist": {Rows: []Row{{Cells: map[string]string{"text": "echt"}}}}}}
	SampleRepeats(tpl, &d, 3)
	if n := len(d.Tables["checklist"].Rows); n != 1 {
		t.Fatalf("vorhandene Zeilen geändert: %d", n)
	}
	a := d.Tables["actions"].Rows
	if len(a) != 3 || a[0].Cells["text"] != "Maßnahme" {
		t.Fatalf("Beispielzeilen: %+v", a)
	}
}

// Bild je Karte: einmal geladen (dieselben Bytes) und in Word nur einmal abgelegt.
func TestOfficeRepeatImageLoadedOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "b.png")
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewGray(image.Rect(0, 0, 8, 8))); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	tpl := Template{Body: []Element{{Type: ElRepeat, Source: "checklist", W: 80, H: 20}, {Type: ElImage, Field: "logo", W: 10, H: 10}}}
	doc := Office(tpl, Data{Images: map[string]string{"logo": path}, Tables: map[string]Table{"checklist": labels(3)}}, Stamp{})
	var imgs []*office.Image
	for _, b := range doc.Body {
		if b.Table == nil {
			continue
		}
		for _, row := range b.Table.Rows {
			for _, c := range row.Cells {
				for _, p := range c.Paras {
					if p.Image != nil {
						imgs = append(imgs, p.Image)
					}
				}
			}
		}
	}
	if len(imgs) != 3 || &imgs[0].Data[0] != &imgs[2].Data[0] {
		t.Fatalf("Bild je Karte neu geladen: %d", len(imgs))
	}
}

// Die Zeilengrenze gilt auch für das, was vorab gesammelt wird, und für Gruppenüberschriften dahinter.
func TestRepeatLimitBoundsKeysAndGroups(t *testing.T) {
	tab := labels(MaxRepeatRecords)
	tab.Rows = append(tab.Rows, Row{Group: "NACHGRUPPE"}, Row{Cells: map[string]string{"zuviel": "x"}})
	if keys := repeatKeys(Element{}, tab); !slices.Equal(keys, []string{"label"}) {
		t.Fatalf("Spalten hinter der Grenze gesammelt: %v", keys)
	}
	tpl := repeatTpl(1, 20)
	d := Data{Tables: map[string]Table{"checklist": tab}}
	list, _ := traced(t, tpl, d)
	if has(list, "NACHGRUPPE") || strings.Contains(repeatText(Office(tpl, d, Stamp{}).Body), "NACHGRUPPE") {
		t.Fatal("Gruppe hinter der Grenze gedruckt")
	}
	// nur Gruppen, kaum Datensätze: auch die Überschriften sind begrenzt
	many := Table{}
	for i := 0; i < MaxRepeatRecords+500; i++ {
		many.Rows = append(many.Rows, Row{Group: "G"})
	}
	many.Rows = append(many.Rows, labels(1).Rows...)
	doc := Office(tpl, Data{Tables: map[string]Table{"checklist": many}}, Stamp{})
	for _, b := range doc.Body {
		if b.Table != nil && len(b.Table.Rows) > MaxRepeatRecords+2 {
			t.Fatalf("%d Zeilen", len(b.Table.Rows))
		}
	}
}

// Eine Gruppenüberschrift steht nie allein am Seitenende, auch wenn die erste Karte durch ihren Text wächst.
func TestRepeatGroupStaysWithFirstCard(t *testing.T) {
	tab := labels(10)
	tab.Rows = append(tab.Rows, Row{Group: "NACHGRUPPE"}, Row{Cells: map[string]string{"label": "ANFANG " + strings.Repeat("Wort ", 200)}})
	list, _ := traced(t, repeatTpl(1, 20), Data{Tables: map[string]Table{"checklist": tab}})
	group := find(t, list, "NACHGRUPPE")
	for _, d := range list {
		if strings.HasPrefix(d.text, "ANFANG") {
			if d.page != group.page {
				t.Fatalf("Überschrift auf Blatt %d, Karte auf Blatt %d", group.page, d.page)
			}
			return
		}
	}
	t.Fatal("Karte fehlt")
}

// Werkzeugauswertung: Beginnt mitten in einer Gruppe eine neue Seite, nennt sie die Gruppe noch einmal – sonst weiß niemand, wozu
// die Zahlen gehören. Ohne RepeatGroup bleibt die Tabelle, wie sie ist.
func TestTableRepeatsGroupOnNewPage(t *testing.T) {
	tpl := toolingTemplate()
	for _, repeat := range []bool{true, false} {
		tab := Table{RepeatGroup: repeat}
		for _, g := range []string{"Gruppe A", "Gruppe B"} {
			tab.Rows = append(tab.Rows, Row{Group: g})
			for i := range 60 {
				tab.Rows = append(tab.Rows, Row{Cells: map[string]string{"label": g + " " + strconv.Itoa(i)}})
			}
		}
		list, pages := traced(t, tpl, Data{Tables: map[string]Table{"figures": tab}})
		if pages < 3 {
			t.Fatalf("%d Seiten", pages)
		}
		for p := 2; p <= pages; p++ {
			first := ""
			for _, d := range list {
				if d.page == p && strings.HasPrefix(d.text, "Gruppe") && first == "" {
					first = d.text
				}
			}
			if head := strings.HasSuffix(first, "(Fortsetzung)"); head != repeat && first != "Gruppe B" {
				t.Errorf("Seite %d (Wiederholen %v) beginnt mit %q", p, repeat, first)
			}
		}
		if has(list, "Gruppe A (Fortsetzung)") != repeat || has(list, "Gruppe B (Fortsetzung)") != repeat {
			t.Errorf("Wiederholen %v: Überschrift falsch", repeat)
		}
	}
}

// Die wiederholte Überschrift zählt beim Umbruch mit: Keine Zeile ragt in den Fuß, und keine verliert ihre Gruppe.
func TestTableRepeatedGroupKeepsRowsAboveFooter(t *testing.T) {
	for _, size := range []float64{9, 20, 30} { // eine Firmenvorlage darf größer schreiben
		tpl := toolingTemplate()
		for i := range tpl.Body {
			if tpl.Body[i].Source == "figures" {
				tpl.Body[i].Style.Size = size
			}
		}
		bottom := 297 - 7 - tpl.FooterH - 2 // wie renderer.geometry
		for n := 1; n <= 80; n++ {
			tab := Table{RepeatGroup: true, Rows: []Row{{Group: "Gruppe A"}, {Cells: map[string]string{"label": "kurz"}}, {Cells: map[string]string{"label": strings.TrimSuffix(strings.Repeat("ZEILE\n", n), "\n")}}}}
			list, _ := traced(t, tpl, Data{Tables: map[string]Table{"figures": tab}})
			seen, groups := 0, map[int]bool{}
			for _, d := range list {
				if strings.HasPrefix(d.text, "Gruppe A") {
					groups[d.page] = true
				}
				if d.text != "ZEILE" {
					continue
				}
				seen++
				if low := d.y + size*0.3528; low > bottom { // y ist die Oberkante der Textzeile
					t.Fatalf("Größe %g, %d Zeilen: Text bis %.1f mm auf Seite %d, Platz bis %.1f mm", size, n, low, d.page, bottom)
				}
				if !groups[d.page] {
					t.Fatalf("Größe %g, %d Zeilen: Seite %d ohne Gruppe", size, n, d.page)
				}
			}
			if seen != n {
				t.Fatalf("Größe %g: %d von %d Zeilen", size, seen, n)
			}
		}
	}
}

// {page} in einer Karte nennt das Blatt, auf dem sie steht.
func TestRepeatPageNumberInCard(t *testing.T) {
	tpl := Template{Body: []Element{{Type: ElRepeat, Source: "checklist", W: 80, H: 30}, {Type: ElText, Text: "{label} auf {page}", W: 70, H: 5}}}
	list, pages := traced(t, tpl, Data{Tables: map[string]Table{"checklist": labels(20)}})
	if pages < 2 {
		t.Fatal("zu wenig Seiten")
	}
	for _, d := range list {
		if strings.HasPrefix(d.text, "Punkt") && !strings.HasSuffix(d.text, fmt.Sprintf(" auf %d", d.page)) {
			t.Fatalf("falsche Seitenzahl auf Blatt %d: %s", d.page, d.text)
		}
	}
}

// Word und Excel: jede weitere Seitenart bringt Kopf und Fuß ihres Masters mit.
func TestOfficePageFrames(t *testing.T) {
	txt := func(s string) []Element { return []Element{{Type: ElText, Text: s, W: 50, H: 5}} }
	tpl := Template{Header: txt("Kopf eins"), Body: txt("eins"), More: []PageSet{{Header: txt("Kopf zwei"), Footer: txt("Fuß zwei"), Body: txt("zwei")}}}
	doc := Office(tpl, Data{}, Stamp{Draft: true})
	for _, b := range doc.Body {
		if b.Sheet == "" {
			continue
		}
		if b.Frame == nil || !strings.Contains(repeatText(b.Frame.Header), "Kopf zwei") || !strings.Contains(repeatText(b.Frame.Header), "ENTWURF") ||
			!strings.Contains(repeatText(b.Frame.Footer), "Fuß zwei") {
			t.Fatalf("Kopf und Fuß der zweiten Seitenart fehlen: %+v", b.Frame)
		}
		return
	}
	t.Fatal("zweite Seitenart fehlt")
}

// Viele leere Gruppen verbrauchen nicht die Grenze für die Datensätze dahinter.
func TestRepeatManyGroupsKeepCards(t *testing.T) {
	tab := Table{}
	for i := 0; i < MaxRepeatRecords; i++ {
		tab.Rows = append(tab.Rows, Row{Group: "G"})
	}
	tab.Rows = append(tab.Rows, Row{Group: "LETZTE"}, Row{Cells: map[string]string{"label": "Punkt 1"}})
	got := repeatText(Office(repeatTpl(1, 20), Data{Tables: map[string]Table{"checklist": tab}}, Stamp{}).Body)
	if !strings.Contains(got, "LETZTE;|/Punkt 1;") {
		t.Fatal("Karte hinter vielen Gruppen fehlt")
	}
}

// Vier Überschriften hintereinander stehen mit ihrer Karte auf einem Blatt.
func TestRepeatSeveralGroupsStayWithCard(t *testing.T) {
	tab := labels(10)
	for _, g := range []string{"GA", "GB", "GC", "GD"} {
		tab.Rows = append(tab.Rows, Row{Group: g})
	}
	tab.Rows = append(tab.Rows, Row{Cells: map[string]string{"label": "ZIEL"}})
	list, _ := traced(t, repeatTpl(1, 20), Data{Tables: map[string]Table{"checklist": tab}})
	card := find(t, list, "ZIEL")
	for _, g := range []string{"GA", "GB", "GC", "GD"} {
		if d := find(t, list, g); d.page != card.page {
			t.Fatalf("%s auf Blatt %d, Karte auf Blatt %d", g, d.page, card.page)
		}
	}
}

// Füllen die Überschriften fast die Seite, behält die Karte trotzdem eine Höhe.
func TestRepeatHugeHeadingsKeepCard(t *testing.T) {
	tpl := repeatTpl(1, 20)
	tpl.Body[0].Style.Size = 200
	tab := Table{Rows: []Row{{Group: "A"}, {Group: "B"}, {Group: "C"}, {Cells: map[string]string{"label": "ZIEL"}}}}
	list, _ := traced(t, tpl, Data{Tables: map[string]Table{"checklist": tab}})
	find(t, list, "ZIEL")
}

// Lange Folgen von Überschriften werden nicht vollständig gesammelt (nur die zulässigen leeren und die letzte).
func TestRepeatRowsBoundedMemory(t *testing.T) {
	tab := Table{Rows: make([]Row, 200000)}
	for i := range tab.Rows {
		tab.Rows[i].Group = "G"
	}
	tab.Rows = append(tab.Rows, Row{Group: "LETZTE"}, Row{Cells: map[string]string{"label": "Punkt 1"}})
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	rows := repeatRows(tab)
	runtime.ReadMemStats(&after)
	if n := len(rows); n != MaxRepeatRecords+2 || rows[n-2].Group != "LETZTE" || rows[n-1].Cells["label"] != "Punkt 1" {
		t.Fatalf("Zeilen falsch: %d", n)
	}
	if got := after.TotalAlloc - before.TotalAlloc; got > 4<<20 {
		t.Fatalf("zu viel Speicher: %d Byte", got)
	}
}

// Passt die Kartenreihe nicht vollständig neben die Überschrift, aber auf ein eigenes Blatt, wird sie nicht abgeschnitten.
func TestRepeatTallCardNotCutByHeading(t *testing.T) {
	tpl := repeatTpl(1, 240)
	tpl.Body[0].Style.Size = 80
	tpl.Body = append(tpl.Body, Element{Type: ElText, Text: "unten", X: 2, Y: 232, W: 70, H: 5})
	tab := Table{Rows: []Row{{Group: "A"}, {Cells: map[string]string{"label": "ZIEL"}}}}
	list, _ := traced(t, tpl, Data{Tables: map[string]Table{"checklist": tab}})
	head, card, low := find(t, list, "A"), find(t, list, "ZIEL"), find(t, list, "unten")
	if card.page != head.page+1 || low.page != card.page || low.y-card.y < 230 || low.y+5 > 297-9 {
		t.Fatalf("Karte nicht ganz auf eigenem Blatt: %v %v %v", head, card, low)
	}
}
