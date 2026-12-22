package web

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"pdh/internal/modules/document"
)

func TestCode128Patterns(t *testing.T) {
	seen := map[string]int{}
	for v, p := range code128Patterns {
		sum := 0
		for _, c := range p {
			sum += int(c - '0')
		}
		want := 11
		if v == code128Stop {
			want = 13
		}
		if sum != want {
			t.Errorf("Muster %d (%s) hat Summe %d", v, p, sum)
		}
		if o, dup := seen[p]; dup {
			t.Errorf("Muster %d = %d (%s)", v, o, p)
		}
		seen[p] = v
	}
}

// Die Muster im Browser-Skript sind dieselben wie im Server (sonst zeigt der Designer andere Striche als der Druck).
func TestCode128PatternsMatchScript(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("..", "..", "web", "static", "ui", "pdh-designer-label.js"))
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?s)var PATTERNS = \[(.*?)\];`).FindSubmatch(src)
	if m == nil {
		t.Fatal("PATTERNS im Skript nicht gefunden")
	}
	got := regexp.MustCompile(`'(\d+)'`).FindAllSubmatch(m[1], -1)
	if len(got) != len(code128Patterns) {
		t.Fatalf("%d Muster im Skript, %d im Server", len(got), len(code128Patterns))
	}
	for i, g := range got {
		if string(g[1]) != code128Patterns[i] {
			t.Errorf("Muster %d: Skript %s, Server %s", i, g[1], code128Patterns[i])
		}
	}
	if w, _ := code128Widths("A"); len(w) != 6*3+7 || w[0] != 2 || w[1] != 1 {
		t.Errorf("Breiten von A: %v", w)
	}
}

func TestCode128Symbols(t *testing.T) {
	s, err := code128Symbols("PJJ123C")
	if err != nil {
		t.Fatal(err)
	}
	// Start B 104; Prüfzeichen (104 + Σ i·Wert) mod 103 = 879 mod 103 = 55 (von Hand gerechnet)
	if s[0] != 104 || s[len(s)-2] != 55 || s[len(s)-1] != code128Stop || len(s) != 7+3 {
		t.Fatalf("PJJ123C: %v", s)
	}
	s, _ = code128Symbols("123456")
	if s[0] != code128StartC || s[1] != 12 || s[2] != 34 || s[3] != 56 {
		t.Fatalf("Ziffern: %v", s)
	}
	if s, _ := code128Symbols("12345"); s[0] != code128StartB { // ungerade Länge: Zeichensatz B
		t.Fatalf("ungerade: %v", s)
	}
	for _, bad := range []string{"", "äb", "a\tb", strings.Repeat("x", 41)} {
		if _, err := code128Symbols(bad); err == nil {
			t.Errorf("%q sollte abgelehnt werden", bad)
		}
	}
	w, _ := code128Widths("PJJ123C")
	if n := code128Modules(w); n != 11*9+13 {
		t.Fatalf("Module: %d", n)
	}
	if len(w)%2 != 1 { // endet mit dem Strich des Stoppzeichens (7 Werte)
		t.Fatalf("Werte: %d", len(w))
	}
}

func extrasLayout() (labelSize, labelLayout) {
	s := labelSizeByKey("62x29")
	l := defaultLabelLayout(s)
	l.Elements = append(l.Elements,
		labelElement{Key: labelKeyBarcode, ID: "bc1", X: 2, Y: 20, W: 40, H: 8, Src: "pn", Hri: true, Visible: true},
		labelElement{Key: labelKeyLine, ID: "ln1", X: 2, Y: 14, W: 50, H: 1, Th: 0.5, Visible: true},
		labelElement{Key: labelKeyBox, ID: "bx1", X: 1, Y: 1, W: 60, H: 27, Visible: true},
		labelElement{Key: labelKeyXText, ID: "tx1", X: 45, Y: 20, W: 14, H: 3, Size: 7, Text: "Neu", Rot: 90, Visible: true},
	)
	for i := range l.Elements {
		if l.Elements[i].Key == "name" {
			l.Elements[i].Rot = 180
		}
	}
	return s, l
}

func TestLabelExtrasFill(t *testing.T) {
	s, l := extrasLayout()
	l.Elements = append(l.Elements,
		labelElement{Key: labelKeyLine, ID: "ln1", X: 1, Y: 1, W: 5, H: 1},      // doppelte Kennung
		labelElement{Key: labelKeyLine, ID: "Böse Kennung", X: 1, Y: 1, W: 5, H: 1}, // ungültig
		labelElement{Key: labelKeyBarcode, ID: "bc2", Src: "qr", Text: "A1", X: 1, Y: 1, W: 5, H: 5, Rot: 45},
		labelElement{Key: "qr", X: 1, Y: 1, W: 5, H: 5, Rot: 90}, // schon vorhanden: fällt als Doppel weg
	)
	l.sanitize(s)
	var bc2, qr *labelElement
	ids := map[string]int{}
	for i := range l.Elements {
		e := &l.Elements[i]
		if e.ID != "" {
			ids[e.ID]++
		}
		if e.ID == "bc2" {
			bc2 = e
		}
		if e.Key == "qr" {
			qr = e
		}
	}
	if ids["ln1"] != 1 || ids["Böse Kennung"] != 0 || bc2 == nil {
		t.Fatalf("Kennungen: %v", ids)
	}
	if bc2.Src != "" || bc2.Rot != 0 {
		t.Fatalf("Barcode-Quelle/Drehung nicht bereinigt: %+v", bc2)
	}
	if qr == nil || qr.Rot != 0 {
		t.Fatalf("QR darf nicht gedreht werden: %+v", qr)
	}
	for _, e := range l.Elements {
		if e.Key == labelKeyLine && e.Th != 0.5 && e.ID == "ln1" {
			t.Errorf("Strichstärke verloren: %v", e.Th)
		}
		if e.Key == labelKeyBox && e.Th != 0.3 {
			t.Errorf("Vorgabe-Strichstärke: %v", e.Th)
		}
	}
	// Ältere Layouts schreiben keine neuen Schlüssel
	raw, _ := json.Marshal(defaultLabelLayout(s))
	for _, k := range []string{`"id"`, `"rot"`, `"th"`, `"src"`, `"hri"`, `"name":"`} {
		if k == `"name":"` {
			continue
		}
		if strings.Contains(string(raw), k) {
			t.Errorf("neuer Schlüssel %s im alten Layout", k)
		}
	}
}

func TestLabelRotatedExtrasOutputs(t *testing.T) {
	s, l := extrasLayout()
	l.sanitize(s)
	it := testLabel
	parts := l.parts(it, "")
	var rot, html int
	for _, p := range parts {
		if strings.Contains(string(p.Style), "rotate(180deg)") || strings.Contains(string(p.Style), "rotate(90deg)") {
			rot++
		}
		if p.Kind == "html" {
			html++
		}
	}
	if rot != 2 || html != 3 {
		t.Fatalf("Browser: gedreht %d, html %d", rot, html)
	}
	z := zebraSettingsFrom(map[string]string{"dpi": "203", "label_width_mm": "62", "label_height_mm": "29"})
	zpl := zplLayoutLabel(&l, it, s, z, 1)
	for _, want := range []string{"^A0I,", "^A0R,", "^BC", "^GB"} {
		if !strings.Contains(zpl, want) {
			t.Errorf("ZPL ohne %s:\n%s", want, zpl)
		}
	}
	if !strings.Contains(zpl, "^FD"+it.PartNumber+"^FS") {
		t.Errorf("Barcode-Daten fehlen:\n%s", zpl)
	}
	dy := dymoLayoutLabel(&l, it, s, dymoLabelTypeByKey("11354"), "")
	for _, want := range []string{"<Type>Code128Auto</Type>", "Rotation180", "Rotation90", "<ShapeType>HorizontalLine</ShapeType>", "<ShapeType>Rectangle</ShapeType>"} {
		if !strings.Contains(dy, want) {
			t.Errorf("DYMO ohne %s", want)
		}
	}
	pdf, err := labelsPDF([]labelItem{it}, s, 1, 0, true, labelLayouts{"part": &l})
	if err != nil || len(pdf) < 500 {
		t.Fatalf("PDF: %v (%d)", err, len(pdf))
	}
	// gedrehtes Etikett unterscheidet sich vom ungedrehten
	l0 := l
	l0.Elements = append([]labelElement(nil), l.Elements...)
	for i := range l0.Elements {
		l0.Elements[i].Rot = 0
	}
	pdf0, _ := labelsPDF([]labelItem{it}, s, 1, 0, true, labelLayouts{"part": &l0})
	if pdfPageContent(t, pdf) == pdfPageContent(t, pdf0) {
		t.Fatal("PDF zeigt keine Drehung")
	}
}

// Dokument-Abbildung: hin und zurück, und die Prüfung des Dokumentenmoduls lässt die neuen Objekte zu.
func TestLabelDocRoundTripExtras(t *testing.T) {
	s, l := extrasLayout()
	l.sanitize(s)
	def := labelDocDefinition(s, l.Elements)
	if ps := document.Validate(document.Kind("label.part"), def); len(ps) > 0 {
		t.Fatalf("Prüfung: %+v", ps)
	}
	raw, _ := json.Marshal(def)
	var back document.Definition
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	_, _, _, els := labelFromDefinition(back)
	if len(els) != len(l.Elements) {
		t.Fatalf("Anzahl %d statt %d", len(els), len(l.Elements))
	}
	for i, e := range els {
		w := l.Elements[i]
		if e.Key != w.Key || e.ID != w.ID || e.Rot != w.Rot || e.Th != w.Th || e.Src != w.Src || e.Hri != w.Hri || e.Visible != w.Visible || e.Text != w.Text {
			t.Errorf("Element %d weicht ab:\n  hin  %+v\n  rück %+v", i, w, e)
		}
	}
}

func TestScaleLayoutRotated(t *testing.T) {
	from, to := labelSizeByKey("62x29"), labelSizeByKey("100x50")
	l := labelLayout{Size: from.Key, Elements: []labelElement{{Key: labelKeyLine, ID: "a", X: 10, Y: 5, W: 20, H: 4, Th: 1, Rot: 90, Visible: true}}}
	out := scaleLayout(l, from, to)
	e := out.Elements[0]
	sx, sy := to.W/from.W, to.H/from.H
	if e.Th < 1 || e.W < 20*sy-0.2 || e.W > 20*sy+0.2 {
		t.Fatalf("gedreht: Länge folgt der anderen Achse: %+v", e)
	}
	_ = sx
}
