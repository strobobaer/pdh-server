package web

import (
	"bytes"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/go-pdf/fpdf"
)

const (
	testPathShort = "Lager-Regal A-Fach 3-Platz 2"
	testPathLong  = "Zentrallager Halle Nord-Regalzeile 14-Regal B-Fachboden 3-Behälter Kugellager-Platz 12"
)

func pathItem(path string) labelItem {
	loc := strings.ReplaceAll(path, "-", " › ")
	parts := strings.Split(loc, " › ")
	return labelItem{PartID: "p1", PartNumber: "4711-6205-2RSH-C3", Manufacturer: "SKF", Name: "Rillenkugellager 6205-2RSH beidseitig gedichtet",
		Unit: "Stück", MinQty: "4", Location: loc, LocationLeaf: parts[len(parts)-1], URL: "https://pdh.local/inventory/p1"}
}

// Lange Pfade werden umbrochen, möglichst nach „-“ oder Leerzeichen geteilt, nichts geht verloren.
func TestLabelPathLines(t *testing.T) {
	fits := func(n int) func(string) bool { return func(s string) bool { return len([]rune(s)) <= n } }
	if got := pathLines("A-B", fits(10)); len(got) != 1 || got[0] != "A-B" {
		t.Errorf("kurzer Pfad = %q", got)
	}
	got := pathLines(testPathShort, fits(20))
	if len(got) != 2 || got[0] != "Lager-Regal A-Fach " || got[1] != "3-Platz 2" {
		t.Errorf("geteilt = %q", got)
	}
	got = pathLines(strings.Repeat("x", 30), fits(10))
	if len(got) != 3 || strings.Join(got, "") != strings.Repeat("x", 30) {
		t.Errorf("ohne Trennstelle = %q", got)
	}
}

// Extrem lange Pfade laufen nicht in die Fußzeile: höchstens drei Zeilen, das Ende bleibt.
func TestLabelPathCapped(t *testing.T) {
	fits := func(s string) bool { return len([]rune(s)) <= 10 }
	got := capLines(pathLines(strings.Repeat("Halle-", 20)+"Platz 9", fits), 3, fits)
	if len(got) != 3 || !strings.HasPrefix(got[0], "…") || !strings.HasSuffix(got[2], "Platz 9") {
		t.Errorf("gekappt = %q", got)
	}
	for _, l := range got {
		if !fits(l) {
			t.Errorf("Zeile zu lang: %q", l)
		}
	}
	z := zebraSettingsFrom(map[string]string{"label_width_mm": "30", "label_height_mm": "25"})
	it := pathItem(strings.Repeat("Regalzeile-", 40) + "Platz 9")
	if n := strings.Count(zplPartLabel(it, z, true, 1), "Regalzeile"); n > 3 {
		t.Errorf("ZPL: %d Teile", n)
	}
}

// Designer-PDF: zwei Zeilen bleiben in der Höhe des Pfadfelds, das Feld darunter wird nicht berührt.
func TestLabelPathPDFHeight(t *testing.T) {
	for _, w := range []float64{23, 27, 31} {
		p := fpdf.New("P", "mm", "A4", "")
		p.SetMargins(0, 0, 0)
		p.AddPage()
		drawPathPDF(p, testPathLong, 10, 10, w, 2, 2.6)
		if h := p.GetY() - 10; h > 2.6 {
			t.Errorf("Breite %v: Pfad %.2f mm hoch", w, h)
		}
	}
}

// Der Pfad steht auch auf den kleinen Etiketten der Druckansicht; Anlagen-Etiketten bleiben wie bisher.
func TestLabelsPagePathOnCompact(t *testing.T) {
	tmpl := loadTestTemplates(t)
	render := func(size string, it labelItem) string {
		s := labelSizeByKey(size)
		c, _ := tmpl.Clone()
		if _, err := c.ParseFiles(filepath.Join("..", "..", "web", "templates", "labels.gohtml")); err != nil {
			t.Fatal(err)
		}
		items := []labelItem{it}
		applyBuiltin(items, s, true, "")
		it = items[0]
		var buf bytes.Buffer
		if err := c.ExecuteTemplate(&buf, "labels-page", LabelsPageData{Size: s, Sizes: labelSizes, Labels: []labelItem{it}, Copies: 1, ShowCat: true, Pages: [][]*labelItem{{&it}}}); err != nil {
			t.Fatal(err)
		}
		return buf.String()
	}
	asset := labelItem{Asset: true, LocationLeaf: "Presse 3", Location: "Halle 2 › Presse 3", Name: "Anlage"}
	for _, size := range []string{"62x29", "54x25", "57x32"} {
		if out := render(size, pathItem(testPathShort)); !pathShown(out, testPathShort) {
			t.Errorf("%s: Pfad fehlt", size)
		}
		if out := render(size, asset); strings.Contains(out, "Halle 2") {
			t.Errorf("%s: Anlagen-Etikett hat plötzlich eine Pfadzeile", size)
		}
	}
}

// pathShown: der Pfad steht ganz da – oder, wenn er auch in der kleinsten Schrift nicht passt, sein Ende hinter „…“.
func pathShown(text, path string) bool {
	squash := func(s string) string { return strings.NewReplacer(" ", "", `\&`, "", "\n", "").Replace(s) }
	text, path = squash(text), squash(path)
	if strings.Contains(text, path) {
		return true
	}
	for i := 1; i < len(path)-35; i++ { // wenigstens die letzten 35 Zeichen
		if strings.Contains(text, "..."+path[i:]) || strings.Contains(text, "…"+path[i:]) {
			return true
		}
	}
	return false
}

// Standard-PDF: der ganze Pfad in mehreren Zeilen; ein zu langer verliert nur den Anfang.
func TestLabelPDFPath(t *testing.T) {
	for _, size := range []string{"54x25", "57x32", "62x29", "89x36"} {
		s := labelSizeByKey(size)
		for _, path := range []string{testPathShort, testPathLong} {
			p := fpdf.NewCustom(&fpdf.InitType{OrientationStr: "P", UnitStr: "mm", Size: fpdf.SizeType{Wd: s.W, Ht: s.H}})
			p.SetCompression(false)
			p.SetAutoPageBreak(false, 0)
			p.SetMargins(0, 0, 0)
			p.AddPage()
			drawLabelPDF(p, pathItem(path), 0, 0, s, true)
			var buf bytes.Buffer
			if err := p.Output(&buf); err != nil {
				t.Fatal(err)
			}
			// alle Textstücke in der Reihenfolge, in der sie gezeichnet werden
			var text strings.Builder
			for _, m := range regexp.MustCompile(`\(((?:[^()\\]|\\.)*)\) ?Tj`).FindAllStringSubmatch(buf.String(), -1) {
				text.WriteString(m[1])
			}
			want := pdfText(p, path)
			if !pathShown(text.String(), want) {
				t.Errorf("%s: Pfad nicht ganz im PDF: %q", size, text.String())
			}
		}
	}
}

func TestZPLPartLabelPath(t *testing.T) {
	for _, mm := range [][2]string{{"54", "25"}, {"57", "32"}, {"62", "29"}, {"100", "50"}} {
		z := zebraSettingsFrom(map[string]string{"label_width_mm": mm[0], "label_height_mm": mm[1]})
		for _, path := range []string{testPathShort, testPathLong} {
			zpl := zplPartLabel(pathItem(path), z, true, 1)
			var text strings.Builder
			for _, m := range regexp.MustCompile(`\^FD([^\^]*)\^FS`).FindAllStringSubmatch(zpl, -1) {
				text.WriteString(m[1])
			}
			if !pathShown(text.String(), path) {
				t.Errorf("%v: Pfad nicht ganz im ZPL:\n%s", mm, zpl)
			}
		}
	}
}

// Dymo: der Pfad steht drauf, und keine zwei Textfelder liegen übereinander.
func TestDymoPartLabelPath(t *testing.T) {
	re := regexp.MustCompile(`<Name>([A-Z]+)</Name>.*?<Bounds X="(\d+)" Y="(\d+)" Width="(\d+)" Height="(\d+)"`)
	type box struct {
		name       string
		x, y, w, h int
	}
	for _, typ := range dymoLabelTypes {
		x := dymoPartLabel(pathItem(testPathShort), typ, "", true, false)
		if !pathShown(x, testPathShort) {
			t.Errorf("%s: Pfad fehlt", typ.Key)
		}
		var boxes []box
		for _, obj := range strings.Split(x, "<ObjectInfo>")[1:] {
			m := re.FindStringSubmatch(obj)
			if m == nil {
				continue // QR hat ein eigenes Format
			}
			n := func(i int) int { v, _ := strconv.Atoi(m[i]); return v }
			boxes = append(boxes, box{m[1], n(2), n(3), n(4), n(5)})
		}
		for i, a := range boxes {
			for _, b := range boxes[i+1:] {
				if a.x < b.x+b.w && b.x < a.x+a.w && a.y < b.y+b.h && b.y < a.y+a.h {
					t.Errorf("%s: %s und %s überlappen", typ.Key, a.name, b.name)
				}
			}
		}
	}
}

// Designer-Vorlage: der Pfad ist bei jeder Größe sichtbar und überlappt kein anderes Feld.
func TestDefaultLayoutPathVisible(t *testing.T) {
	for _, s := range labelSizes {
		l := defaultKindLayout("part", s)
		var path labelElement
		for _, e := range l.Elements {
			if e.Key == "path" {
				path = e
			}
		}
		for _, pt := range l.parts(pathItem(testPathLong), "") {
			if pt.Text == testPathLong && s.W < 80 && strings.Contains(string(pt.Style), "nowrap") {
				t.Errorf("%s: langer Pfad in der Vorlage abgeschnitten statt umbrochen", s.Key)
			}
		}
		if !path.Visible {
			t.Errorf("%s: Pfad in der Vorlage ausgeblendet", s.Key)
		}
		for _, e := range l.Elements {
			if !e.Visible || e.Key == "path" || e.Key == "logo" {
				continue
			}
			const eps = 0.05
			if path.X+eps < e.X+e.W && e.X+eps < path.X+path.W && path.Y+eps < e.Y+e.H && e.Y+eps < path.Y+path.H {
				t.Errorf("%s: Pfad überlappt %s", s.Key, e.Key)
			}
		}
	}
}
