package document

import (
	"encoding/json"
	"math"
	"os"
	"reflect"
	"slices"
	"testing"

	"pdh/internal/modules/protocol"
)

// Dieselben Beispiele prüft die Zeichenfläche (web/static/ui/pdh-designer-form.test.mjs).
func TestReformatSharedCases(t *testing.T) {
	raw, err := os.ReadFile("testdata/reformat.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name     string             `json:"name"`
		From, To float64
		In, Out  []protocol.Element
	}
	if err := json.Unmarshal(raw, &cases); err != nil || len(cases) < 4 {
		t.Fatalf("Beispiele: %d, %v", len(cases), err)
	}
	for _, c := range cases {
		if got := reformatList(c.In, c.From, c.To); !reflect.DeepEqual(got, c.Out) {
			g, _ := json.Marshal(got)
			t.Errorf("%s: %s", c.Name, g)
		}
	}
}

// shippedForReformat: alle mitgelieferten Vorlagen und die Testvorlagen mit ihrer Art.
func shippedForReformat() []printCase {
	var out []printCase
	for _, c := range printCases() {
		if _, ok := kinds[c.kind]; ok && c.def.Format.W > 0 {
			out = append(out, c)
		}
	}
	return out
}

func TestReformatKeepsEverything(t *testing.T) {
	for _, c := range shippedForReformat() {
		before, _ := Canonical(c.def)
		quer := Reformat(c.def, FormatA4Landscape)
		hoch := Reformat(quer, A4Portrait)
		if after, _ := Canonical(c.def); string(after) != string(before) {
			t.Fatalf("%s: die Ausgangsvorlage wurde verändert", c.name)
		}
		for _, x := range []Definition{quer, hoch} {
			if p := Validate(c.kind, x); len(p) > 0 && len(Validate(c.kind, c.def)) == 0 {
				t.Errorf("%s (%s): %v", c.name, x.Format.Orientation, p)
			}
			if len(x.Pages) != len(c.def.Pages) || len(x.Masters) != len(c.def.Masters) || LockedOverflow(x, false) {
				t.Fatalf("%s: Aufbau verändert", c.name)
			}
			for i, p := range x.Pages {
				same(t, c.name, c.def.Pages[i].Body, p.Body)
			}
			for i, m := range x.Masters {
				same(t, c.name, c.def.Masters[i].Header, m.Header)
				same(t, c.name, c.def.Masters[i].Footer, m.Footer)
				if m.Margin != c.def.Masters[i].Margin || m.HeaderH != c.def.Masters[i].HeaderH || m.FooterH != c.def.Masters[i].FooterH {
					t.Errorf("%s: Maße der Gestaltung verändert", c.name)
				}
			}
		}
		for i, p := range hoch.Pages { // hin und zurück: höchstens zwei Hundertstel Abweichung
			for j, e := range p.Body {
				o := c.def.Pages[i].Body[j]
				if math.Abs(e.X-o.X) > 0.021 || math.Abs(e.W-o.W) > 0.031 {
					t.Errorf("%s: hin und zurück %v/%v statt %v/%v", c.name, e.X, e.W, o.X, o.W)
				}
			}
		}
	}
}

// same: gleiche Objekte in gleicher Folge; nur x, w, Spaltenbreiten und Abstand dürfen sich unterscheiden.
func same(t *testing.T, name string, a, b []protocol.Element) {
	t.Helper()
	if len(a) != len(b) {
		t.Fatalf("%s: %d Objekte statt %d", name, len(b), len(a))
	}
	for i := range a {
		x, y := a[i], b[i]
		sum := 0.0
		for _, c := range y.Columns {
			sum += c.W
		}
		orig := 0.0
		for _, c := range x.Columns {
			orig += c.W
		}
		if orig <= x.W && sum > y.W+0.001 {
			t.Errorf("%s: Spalten %v breiter als die Tabelle %v", name, sum, y.W)
		}
		x.X, x.W, x.Gap, y.X, y.W, y.Gap = 0, 0, 0, 0, 0, 0
		x.Columns, y.Columns = slices.Clone(x.Columns), slices.Clone(y.Columns)
		for j := range x.Columns {
			x.Columns[j].W, y.Columns[j].W = 0, 0
		}
		if !reflect.DeepEqual(x, y) {
			t.Fatalf("%s: Objekt %d verändert: %+v statt %+v", name, i, y, x)
		}
	}
}

func TestFormatKeys(t *testing.T) {
	for k, want := range map[Kind][]string{
		KindProtocolMaintenance: {"a4p", "a4l"}, KindProtocolTime: {"a4p", "a4l"}, KindFormIssue: {"a4p", "a4l"}, KindFormWork: {"a4p", "a4l"},
		KindFormInspection: {"a4p", "a4l"}, KindFormDelivery: {"a4p", "a4l"}, KindFormTooling: {"a4p", "a4l"}, KindFormFill: {"a4p", "a4l"}, KindScheduleShift: {"a4l", "a3l", "a4p"}, KindMailNotify: {"a4p"},
		KindLetterheadPortrait: {"a4p"}, KindLetterheadLandscape: {"a4l"},
	} {
		var got []string
		for _, f := range kinds[k].Formats {
			got = append(got, FormatKey(f))
			if x, ok := FormatByKey(k, FormatKey(f)); !ok || x != f {
				t.Errorf("%s: Format %+v nicht über den Schlüssel zu finden", k, f)
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: Formate %v statt %v", k, got, want)
		}
	}
	if _, ok := FormatByKey(KindMailNotify, "a4l"); ok {
		t.Error("Mails haben kein Querformat")
	}
	for _, f := range kinds[KindSlide].Formats {
		if f.Orientation != "L" {
			t.Error("Folien gibt es nur quer")
		}
	}
}

// Der Dokumentenkopf ist so breit wie das Format; ohne Angabe 210 mm wie bisher.
func TestDocHeaderWidthFollowsFormat(t *testing.T) {
	for _, c := range []struct {
		f    Format
		want float64
	}{{A4Portrait, 180}, {Format{}, 180}, {FormatA4Landscape, 267}} {
		d := FromProtocolTemplate(protocol.Builtin(protocol.KindTime))
		d.Header.Style, d.Format = HeaderISO, c.f
		tpl, err := d.ProtocolTemplate("k", protocol.KindTime, "n")
		if err != nil || tpl.Header[0].W != c.want || tpl.Landscape != (c.f.Orientation == "L") {
			t.Errorf("%+v: Kopf %v mm breit, quer %v (%v)", c.f, tpl.Header[0].W, tpl.Landscape, err)
		}
	}
}

func TestLockedOverflow(t *testing.T) {
	d := repeatDef(protocol.Element{Type: protocol.ElText, W: 250, H: 5, Lock: true})
	if d.Format = FormatA4Landscape; LockedOverflow(d, false) {
		t.Error("250 mm passen quer")
	}
	if d.Format = A4Portrait; !LockedOverflow(d, false) {
		t.Error("250 mm passen hoch nicht")
	}
	if d.Pages[0].Body[0].Lock = false; LockedOverflow(d, false) {
		t.Error("nur gesperrte Objekte zählen")
	}
	d.Masters[0].Header = []protocol.Element{{Type: protocol.ElText, W: 250, H: 5}}
	if LockedOverflow(d, false) || !LockedOverflow(d, true) {
		t.Error("gesperrte Seitengestaltung: Kopf und Fuß zählen mit")
	}
}

// Gesperrtes muss auch in der Höhe passen: quer ist eine Seite niedriger. Text und Tabellen laufen auf die nächste Seite weiter.
func TestLockedOverflowHeight(t *testing.T) {
	d := repeatDef(protocol.Element{Type: protocol.ElBox, W: 100, H: 220, Lock: true})
	d.Format = A4Portrait
	if LockedOverflow(d, false) {
		t.Error("220 mm passen hoch")
	}
	if d.Format = FormatA4Landscape; !LockedOverflow(d, false) {
		t.Error("220 mm passen quer nicht")
	}
	if d.Pages[0].Body[0].Type = protocol.ElTable; LockedOverflow(d, false) {
		t.Error("eine Tabelle bricht um")
	}
	d.Pages[0].Body = nil
	d.Masters[0].HeaderH, d.Masters[0].FooterH = 120, 80
	if LockedOverflow(d, false) || !LockedOverflow(d, true) {
		t.Error("gesperrter Kopf und Fuß: 200 mm passen quer nicht")
	}
}

func TestOutsidePage(t *testing.T) {
	d := repeatDef(protocol.Element{Type: protocol.ElText, W: 250, H: 5})
	if d.Format = FormatA4Landscape; OutsidePage(d) {
		t.Error("250 mm passen quer")
	}
	if d.Format = A4Portrait; !OutsidePage(d) {
		t.Error("250 mm passen hoch nicht")
	}
	if OutsidePage(Reformat(Reformat(d, FormatA4Landscape), A4Portrait)) {
		t.Error("umgerechnet liegt nichts außerhalb")
	}
}
