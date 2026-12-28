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

// Das Ausgangslayout für Anlage, IT und Kanban überlappt bei keiner erlaubten Größe (20–210 × 10–297 mm),
// liegt ganz auf dem Etikett und zeigt mindestens QR-Code und Namen.
func TestAssetDefaultLayoutNeverOverlaps(t *testing.T) {
	sizes := append([]labelSize{}, labelSizes...)
	var ws, hs []float64
	for w := 20.0; w <= 210; w++ {
		ws = append(ws, w)
	}
	for h := 10.0; h <= 297; h++ {
		hs = append(hs, h)
	}
	ws, hs = append(ws, 20.1, 29.9, 209.9), append(hs, 10.1, 10.5, 16.7, 296.9)
	for _, w := range ws {
		for _, h := range hs {
			s, ok := labelSizeFor("", w, h)
			if !ok {
				t.Fatalf("Größe %g × %g abgelehnt", w, h)
			}
			sizes = append(sizes, s)
		}
	}
	for _, kind := range []string{"asset", "it", "kanban"} {
		bad := 0
		fail := func(format string, args ...any) {
			if bad++; bad <= 5 {
				t.Errorf(format, args...)
			}
		}
		for _, s := range sizes {
			l := defaultKindLayout(kind, s)
			for i, a := range l.Elements {
				if !a.Visible {
					continue
				}
				if a.X < 0 || a.Y < 0 || a.W < 0.95 || a.H < 0.95 || a.X+a.W > s.W+0.05 || a.Y+a.H > s.H+0.05 {
					fail("%s %gx%g: Feld %s ragt hinaus: %+v", kind, s.W, s.H, a.Key, a)
				}
				for _, b := range l.Elements[i+1:] {
					if b.Visible && a.X+a.W > b.X+0.05 && b.X+b.W > a.X+0.05 && a.Y+a.H > b.Y+0.05 && b.Y+b.H > a.Y+0.05 {
						fail("%s %gx%g: %s und %s überlappen", kind, s.W, s.H, a.Key, b.Key)
					}
				}
			}
			for _, key := range []string{"qr", "name"} {
				if e, ok := elementByKey(l, key); !ok || !e.Visible {
					fail("%s %gx%g: %s fehlt", kind, s.W, s.H, key)
				}
			}
		}
		if bad > 5 {
			t.Errorf("%s: insgesamt %d Fehler", kind, bad)
		}
	}
	// ein höheres Etikett zeigt nie weniger Textfelder (der Pfad fehlt kompakt auch in der Nachbildung)
	for w := 20.0; w <= 210; w++ {
		had := 0
		for h := 10.0; h <= 297; h += 0.1 {
			s, _ := labelSizeFor("", w, h)
			l, n := defaultKindLayout("asset", s), 0
			for _, key := range []string{"name", "num", "type", "hint", "numkey", "hintkey"} {
				if e, ok := elementByKey(l, key); ok && e.Visible {
					n++
				}
			}
			if n < had {
				t.Fatalf("%g x %g: nur noch %d statt %d Felder", s.W, s.H, n, had)
			}
			had = n
		}
	}
	// auch die Kanban-Karte zeigt mit der Höhe nie weniger, die mitgelieferte Größe bleibt wie sie ist
	for w := 20.0; w <= 210; w++ {
		had := 0
		for h := 10.0; h <= 297; h++ {
			s, _ := labelSizeFor("", w, h)
			l, n := defaultKindLayout("kanban", s), 0
			for _, key := range []string{"no", "name", "pn", "qty"} {
				if e, ok := elementByKey(l, key); ok && e.Visible {
					n++
				}
			}
			if n < had {
				t.Fatalf("kanban %g x %g: nur noch %d statt %d Felder", w, h, n, had)
			}
			had = n
		}
	}
	card := kanbanLabelSize()
	for _, want := range kanbanCardLayout(card).Elements {
		if got, ok := elementByKey(defaultKindLayout("kanban", card), want.Key); !ok || got.X != want.X || got.Y != want.Y || got.W != want.W || got.H != want.H || got.Visible != want.Visible {
			t.Errorf("Kanban-Karte verändert: %+v statt %+v", got, want)
		}
	}
	// kompakt bleibt der Anlagenpfad aus, wie im mitgelieferten Etikett
	for _, wh := range [][2]float64{{20, 10}, {20, 12}, {33, 18}} {
		s, _ := labelSizeFor("", wh[0], wh[1])
		if e, ok := elementByKey(defaultKindLayout("asset", s), "path"); s.Compact && ok && e.Visible {
			t.Errorf("%g x %g: Pfad trotz kompakter Größe", s.W, s.H)
		}
	}
	// an den festen Formaten bleiben alle bisher sichtbaren Felder sichtbar
	for _, s := range labelSizes {
		l := defaultKindLayout("asset", s)
		for _, key := range []string{"name", "type", "numkey", "num", "hintkey", "hint"} {
			if e, ok := elementByKey(l, key); !ok || !e.Visible {
				t.Errorf("%s: %s fehlt", s.Key, key)
			}
		}
	}
}

// Das Lagerplatz-Ausgangslayout der festen Formate bleibt wie bisher; „Anlage“ ist neu und aus.
func TestDefaultPartLayoutUnchanged(t *testing.T) {
	for _, s := range labelSizes {
		if s.upright() {
			continue // hochkant ist neu
		}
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

// Auf schmalen Kanban-Karten darf der Vorsatz nicht den Wert verdrängen (etwa 0,19 mm je Zeichen und Punkt).
func TestKanbanNarrowPrefixLeavesRoomForValue(t *testing.T) {
	for w := 20; w <= 40; w++ {
		for h := 10; h <= 40; h++ {
			s, ok := labelSizeFor("", float64(w), float64(h))
			if !ok {
				t.Fatalf("Größe %d×%d ungültig", w, h)
			}
			l := defaultKindLayout("kanban", s)
			for _, e := range l.Elements {
				if e.Visible && float64(len([]rune(e.Prefix)))*0.19*e.Size > e.W/2+0.01 {
					t.Fatalf("%d×%d %s: Vorsatz %q zu breit für %.1f mm", w, h, e.Key, e.Prefix, e.W)
				}
			}
		}
	}
}

// Auch auf schmalen Etiketten bleibt der Name mindestens 12 mm breit.
func TestDefaultLayoutNameWidth(t *testing.T) {
	for _, kind := range []string{"asset", "it", "kanban"} {
		for w := 20; w <= 60; w++ {
			for h := 22; h <= 297; h++ {
				s, ok := labelSizeFor("", float64(w), float64(h))
				if !ok {
					t.Fatalf("Größe %d×%d ungültig", w, h)
				}
				e, ok := elementByKey(defaultKindLayout(kind, s), "name")
				if !ok || !e.Visible || e.W < 12 {
					t.Fatalf("%s %d×%d: Name %.1f mm breit, sichtbar %v", kind, w, h, e.W, e.Visible)
				}
			}
		}
	}
}

// Eigene Größen: die Nummer passt auch in der kleinsten Schrift ganz (Courier: 0,212 mm je Zeichen und Punkt).
func TestDefaultLayoutNumberFits(t *testing.T) {
	for _, kind := range []string{"asset", "it"} {
		for w := 20; w <= 210; w++ {
			for h := 22; h <= 297; h++ {
				s, _ := labelSizeFor("", float64(w), float64(h))
				e, ok := elementByKey(defaultKindLayout(kind, s), "num")
				if !ok || !e.Visible || 13*0.212*e.Size > e.W+0.1 {
					t.Fatalf("%s %d×%d: Nummer %.1f pt in %.1f mm, sichtbar %v", kind, w, h, e.Size, e.W, e.Visible)
				}
			}
		}
	}
}

// Ein höheres Etikett verliert das Logo nicht wieder.
func TestDefaultLayoutLogoStays(t *testing.T) {
	for _, kind := range []string{"asset", "it"} {
		for w := 34; w <= 210; w++ {
			seen := false
			for h := 34; h <= 297; h++ {
				s, _ := labelSizeFor("", float64(w), float64(h))
				e, ok := elementByKey(defaultKindLayout(kind, s), "logo")
				visible := ok && e.Visible
				if seen && !visible {
					t.Fatalf("%s %d×%d: Logo verschwindet", kind, w, h)
				}
				seen = seen || visible
			}
			if w >= 50 && !seen {
				t.Fatalf("%s Breite %d: nie ein Logo", kind, w)
			}
		}
	}
}

// Das Lagerplatz-Etikett überlappt auch bei eigenen Größen nicht.
func TestCustomPartLayoutNeverOverlaps(t *testing.T) {
	sizes := [][2]int{{20, 10}, {40, 20}, {80, 40}}
	for w := 20; w <= 210; w++ {
		for h := 10; h <= 297; h++ {
			sizes = append(sizes, [2]int{w, h})
		}
	}
	for _, wh := range sizes {
		s, ok := labelSizeFor("", float64(wh[0]), float64(wh[1]))
		if !ok {
			t.Fatalf("Größe %v ungültig", wh)
		}
		l := defaultKindLayout("part", s)
		for i, a := range l.Elements {
			if !a.Visible {
				continue
			}
			if a.X < 0 || a.Y < 0 || a.X+a.W > s.W+0.05 || a.Y+a.H > s.H+0.05 {
				t.Fatalf("%v %s außerhalb", wh, a.Key)
			}
			for _, b := range l.Elements[i+1:] {
				if b.Visible && a.X+a.W > b.X+0.05 && b.X+b.W > a.X+0.05 && a.Y+a.H > b.Y+0.05 && b.Y+b.H > a.Y+0.05 {
					t.Fatalf("%v: %s überlappt %s", wh, a.Key, b.Key)
				}
			}
		}
		for _, key := range []string{"qr", "loc"} {
			if e, ok := elementByKey(l, key); !ok || !e.Visible {
				t.Fatalf("%v: %s fehlt", wh, key)
			}
		}
	}
}
