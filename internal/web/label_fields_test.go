package web

import (
	"math"
	"strings"
	"testing"
)

func elementByKey(l labelLayout, key string) (labelElement, bool) {
	for _, e := range l.Elements {
		if e.Key == key {
			return e, true
		}
	}
	return labelElement{}, false
}

func TestLabelFieldsPerKind(t *testing.T) {
	want := map[string][]string{
		"part":   {"qr", "logo", "loc", "path", "infra", "name", "cat", "pn", "mf", "mpn", "min", "ean", "text"},
		"asset":  {"qr", "logo", "name", "type", "path", "numkey", "num", "hintkey", "hint", "text"},
		"it":     {"qr", "logo", "name", "type", "path", "numkey", "num", "ip", "hintkey", "hint", "text"},
		"kanban": {"qr", "logo", "no", "name", "pn", "qty", "path", "infra", "supplier", "contract", "lead", "notes", "empty", "text"},
	}
	if len(labelKinds) != len(want) {
		t.Fatalf("Arten: %d", len(labelKinds))
	}
	for kind, keys := range want {
		var got []string
		for _, f := range labelFieldsFor(kind) {
			got = append(got, f.Key)
		}
		if strings.Join(got, ",") != strings.Join(keys, ",") {
			t.Errorf("%s: %v, erwartet %v", kind, got, keys)
		}
	}
	if labelFieldsFor("gibtsnicht") != nil {
		t.Error("unbekannte Art hat Felder")
	}
}

// Jedes Ausgangslayout hat alle Felder der Art, liegt ganz auf dem Etikett und zeigt den QR-Code.
func TestDefaultKindLayouts(t *testing.T) {
	sizes := append([]labelSize{}, labelSizes...)
	for _, wh := range [][2]float64{{20, 10}, {40, 80}, {90, 128}, {210, 297}, {150, 40}} {
		s, ok := labelSizeFor("", wh[0], wh[1])
		if !ok {
			t.Fatalf("Größe %v abgelehnt", wh)
		}
		sizes = append(sizes, s)
	}
	for _, k := range labelKinds {
		for _, s := range sizes {
			l := defaultKindLayout(k.Key, s)
			if len(l.Elements) != len(labelFieldsFor(k.Key)) {
				t.Errorf("%s %gx%g: %d Felder", k.Key, s.W, s.H, len(l.Elements))
			}
			for _, e := range l.Elements {
				if e.Visible && (e.X < 0 || e.Y < 0 || e.W < 0.9 || e.H < 0.9 || e.X+e.W > s.W+0.2 || e.Y+e.H > s.H+0.2) {
					t.Errorf("%s %gx%g: Feld %s ragt hinaus: %+v", k.Key, s.W, s.H, e.Key, e)
				}
			}
			if q, ok := elementByKey(l, "qr"); !ok || !q.Visible {
				t.Errorf("%s %gx%g: kein QR-Code", k.Key, s.W, s.H)
			}
		}
	}
}

// Das Lagerplatz-Ausgangslayout der festen Formate bleibt wie bisher; „Anlage“ ist neu und aus.
func TestDefaultPartLayoutUnchanged(t *testing.T) {
	for _, s := range labelSizes {
		a, b := defaultLabelLayout(s), defaultKindLayout("part", s)
		if len(a.Elements) != len(b.Elements) {
			t.Fatalf("%s: Feldzahl", s.Key)
		}
		for i := range a.Elements {
			if a.Elements[i] != b.Elements[i] {
				t.Errorf("%s: %+v / %+v", s.Key, a.Elements[i], b.Elements[i])
			}
		}
		if e, ok := elementByKey(a, "infra"); !ok || e.Visible {
			t.Errorf("%s: Anlage muss vorhanden und ausgeblendet sein", s.Key)
		}
	}
}

func TestLabelSizeFor(t *testing.T) {
	if s, ok := labelSizeFor("89x36", 0, 0); !ok || s.W != 89 || s.H != 36 {
		t.Errorf("festes Format: %+v %v", s, ok)
	}
	if s, ok := labelSizeFor("", 90.04, 128); !ok || s.W != 90 || s.H != 128 || s.Key != "" || s.Sheet || s.Label != "90 × 128 mm" {
		t.Errorf("eigene Größe: %+v %v", s, ok)
	}
	for _, c := range []struct {
		key  string
		w, h float64
	}{{"quatsch", 50, 30}, {"", 19.9, 30}, {"", 50, 9}, {"", 211, 30}, {"", 50, 298}, {"", math.NaN(), 30}, {"", 50, math.Inf(1)}} {
		if _, ok := labelSizeFor(c.key, c.w, c.h); ok {
			t.Errorf("%+v angenommen", c)
		}
	}
}

func TestScaleLayout(t *testing.T) {
	from, _ := labelSizeFor("", 100, 50)
	to, _ := labelSizeFor("", 50, 40)
	l := labelLayout{Elements: []labelElement{{Key: "name", X: 10, Y: 10, W: 60, H: 20, Size: 20, Visible: true}, {Key: "pn", X: 0, Y: 40, W: 100, H: 10, Size: 6, Visible: true}}}
	got := scaleLayout(l, from, to)
	n, _ := elementByKey(got, "name")
	if n.X != 5 || n.Y != 8 || n.W != 30 || n.H != 16 || n.Size != 10 { // Schrift mit dem kleineren Faktor 0,5
		t.Errorf("name: %+v", n)
	}
	if p, _ := elementByKey(got, "pn"); p.Size != 4 {
		t.Errorf("Schrift nicht unter 4 pt: %+v", p)
	}
	if o, _ := elementByKey(l, "name"); o.X != 10 {
		t.Error("Ausgangslayout wurde verändert")
	}
}

func TestSanitizeFor(t *testing.T) {
	s := labelSizeByKey("62x29")
	l := labelLayout{Elements: []labelElement{
		{Key: "no", X: 1, Y: 1, W: 10, H: 4, Visible: true},
		{Key: "loc", X: 1, Y: 1, W: 10, H: 4, Visible: true},
		{Key: "infra", X: 500, Y: -3, W: 500, H: 4, Size: 99, Lines: 9, Align: "x", Visible: true},
	}}
	l.sanitizeFor("kanban", s)
	if len(l.Elements) != len(labelFieldsFor("kanban")) {
		t.Fatalf("Felder: %d", len(l.Elements))
	}
	if _, ok := elementByKey(l, "loc"); ok {
		t.Error("fremdes Feld behalten")
	}
	e, _ := elementByKey(l, "infra")
	if e.Size != 40 || e.Lines != 1 || e.Align != "left" || e.X > s.W || e.Y != 0 {
		t.Errorf("nicht begrenzt: %+v", e)
	}
	if e, _ := elementByKey(l, "pn"); e.Visible {
		t.Error("ergänztes Feld sichtbar")
	}
}

func TestLabelElementValues(t *testing.T) {
	it := labelItem{Values: map[string]string{"name": "Pres\x00se\r\n3\x1b", "loc": "x"}}
	if got := (labelElement{Key: "name", Prefix: "A\t "}).text(it); got != "A  Presse  3" {
		t.Errorf("%q", got)
	}
	if got := (labelElement{Key: "text", Text: "frei\x02"}).text(it); got != "frei" {
		t.Errorf("Freitext: %q", got)
	}
	if got := (labelElement{Key: "num"}).text(it); got != "" {
		t.Errorf("leer: %q", got)
	}
	part := labelItem{Infra: "Halle 1 › Linie 2", Name: "Lager"}
	if got := (labelElement{Key: "infra", Prefix: "Anlage: "}).text(part); got != "Anlage: Halle 1-Linie 2" {
		t.Errorf("Anlage: %q", got)
	}
	if got := (labelElement{Key: "infra", Prefix: "Anlage: "}).text(labelItem{}); got != "" {
		t.Errorf("ohne Anlage: %q", got)
	}
}

// Steuerzeichen dürfen weder in ZPL noch in DYMO-XML gelangen.
func TestPrinterTextEscaping(t *testing.T) {
	if got := zplText("a^b~c\\d\x02\x00e"); got != "a b-c/de" {
		t.Errorf("zpl: %q", got)
	}
	if got := xmlEsc("<a&\x00\x01b￿\"'>\n"); got != "&lt;a&amp;b&quot;&apos;&gt;\n" {
		t.Errorf("xml: %q", got)
	}
}
