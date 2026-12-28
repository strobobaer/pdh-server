package web

// Hoch- und Querformat (Designer-Umzug Paket 4): Formatwahl beim Speichern, Schichtplan A4 hoch, Etiketten hochkant.

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/pdfcpu/pdfcpu/pkg/api"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"

	"pdh/internal/modules/document"
	"pdh/internal/modules/protocol"
)

func pdfPageSizes(t *testing.T, pdf []byte) []string {
	t.Helper()
	dims, err := api.PageDims(context.Background(), bytes.NewReader(pdf), model.NewDefaultConfiguration())
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, d := range dims {
		out = append(out, fmt.Sprintf("%.0fx%.0f", d.Width/72*25.4, d.Height/72*25.4))
	}
	return out
}

func TestDesignSetFormat(t *testing.T) {
	kind := document.KindProtocolTime
	def := keepDef()
	for _, key := range []string{"", "a4p"} { // nichts gewählt oder unverändert
		d := def
		d.Format = document.Format{} // alte Entwürfe ohne Angabe bleiben wörtlich
		if err := designSetFormat(kind, false, &d, key); err != nil || d.Format != (document.Format{}) {
			t.Errorf("%q: %+v, %v", key, d.Format, err)
		}
	}
	d := def
	if err := designSetFormat(kind, false, &d, "a4l"); err != nil || d.Format != document.FormatA4Landscape {
		t.Errorf("quer: %+v, %v", d.Format, err)
	}
	for _, key := range []string{"a3l", "A4", "quatsch"} {
		if err := designSetFormat(kind, false, &d, key); err == nil {
			t.Errorf("%q angenommen", key)
		}
	}
	if err := designSetFormat(document.KindMailNotify, false, &document.Definition{Format: document.A4Portrait}, "a4l"); err == nil {
		t.Error("Mails haben kein Querformat")
	}
	// Ableitung: ein gesperrtes Objekt passt nur quer
	wide := document.Reformat(def, document.FormatA4Landscape)
	wide.Pages[0].Body[1].W = 250
	if err := designSetFormat(kind, true, &wide, "a4p"); err == nil || err.Error() != msgFormatLocked {
		t.Errorf("gesperrtes Objekt ragt hinaus: %v", err)
	}
}

func TestShiftPlanSizes(t *testing.T) {
	for size, f := range planSizes {
		def, err := mergeDocPlan(document.DefaultShiftDefinition(), docSaveIn{Plan: &document.PlanSpec{}, Size: size})
		if err != nil || def.Format != f || planSizeOf(def.Format) != size {
			t.Errorf("%s: %+v, %v", size, def.Format, err)
		}
		if p := document.Validate(document.KindScheduleShift, def); len(p) > 0 {
			t.Errorf("%s: %v", size, p)
		}
		grid := def.Pages[0].Body[0]
		if size == "a4p" && grid.W != 190 || size != "a4p" && grid.W != 277 {
			t.Errorf("%s: Planraster %v mm", size, grid.W)
		}
	}
	if _, err := mergeDocPlan(document.DefaultShiftDefinition(), docSaveIn{Plan: &document.PlanSpec{}, Size: "a3p"}); err == nil {
		t.Error("A3 hoch angenommen")
	}
}

// Die Wochentabelle hoch: gleiche Angaben, schmalere Spalten, alles auf dem Blatt; mit und ohne Firmenkopf.
func TestShiftPDFPortrait(t *testing.T) {
	for _, c := range []struct {
		name           string
		persons, weeks int
		mode           string
		pages          int // 0 = Folgeseiten
	}{{"hoch", 9, 2, "", 2}, {"hoch-firmenkopf", 9, 1, protocol.FrameCompany, 1}, {"hoch-40", 40, 1, protocol.FrameOwn, 1}, {"hoch-viele", 200, 1, "", 0}} {
		d := shiftPDFSample(c.persons, c.weeks, false)
		d.setSize("a4p")
		d.Group, d.Plan, d.Model = "Gruppe Mechanik Nord", "Jahresplan 2026", "Dreischicht mit Rufbereitschaft"
		if strings.Contains(c.name, "kopf") || c.mode == protocol.FrameOwn {
			d.Frame = shiftFrameSample(document.KindLetterheadPortrait)
			d.Frame.HeadMode, d.Frame.FootMode = c.mode, c.mode
		}
		data, pages := shiftPDFRender(t, c.name, d)
		if c.pages > 0 && pages != c.pages || c.pages == 0 && pages < 2 {
			t.Errorf("%s: %d Seiten, erwartet %d", c.name, pages, c.pages)
		}
		text := strings.Join(shiftPDFPages(t, data), "")
		for _, want := range []string{"Rufbereitschaft", "Abwesend", "Mobil 0170 1234567", "+49 821 90 55 123-45", "Dreischicht mit Rufbereitschaft"} {
			if !strings.Contains(text, want) {
				t.Errorf("%s: %q fehlt oder ist abgeschnitten", c.name, want)
			}
		}
		for n := range c.persons {
			if !strings.Contains(text, fmt.Sprintf("P%03d", n)) {
				t.Errorf("%s: P%03d fehlt", c.name, n)
			}
		}
		for _, s := range pdfPageSizes(t, data) {
			if s != "210x297" {
				t.Errorf("%s: Seite %s", c.name, s)
			}
		}
	}
	d := shiftPDFSample(9, 1, false)
	d.setSize("a4p")
	doc := shiftOfficeDoc(d, shiftDocTemplateDefault)
	sum := 0.0
	for _, b := range doc.Body {
		if b.Table != nil {
			for _, w := range b.Table.Widths {
				sum += w
			}
		}
	}
	if doc.Landscape || doc.A3 || sum < 185.9 || sum > 186.1 {
		t.Errorf("Word/Excel hoch: quer %v, A3 %v, Tabelle %v mm", doc.Landscape, doc.A3, sum)
	}
	if again := shiftPreviewDoc("a4p"); !again.Portrait || again.A3 || shiftPreviewDoc("a3").Portrait || !shiftPreviewDoc("a3").A3 {
		t.Error("Vorschau folgt nicht dem Format")
	}
}

// Jede feste Rollengröße gibt es auch hochkant, mit vertauschten Seiten und eigenem Schlüssel.
func TestLabelUprightSizes(t *testing.T) {
	n := 0
	for _, s := range labelSizes {
		if s.Sheet || s.upright() {
			continue
		}
		n++
		up := labelSizeByKey(fmt.Sprintf("%gx%g", s.H, s.W))
		if !up.upright() || up.W != s.H || up.H != s.W {
			t.Errorf("%s: hochkant fehlt (%+v)", s.Key, up)
		}
		for _, k := range labelKinds {
			l := defaultKindLayout(k.Key, up)
			if l.Size != up.Key || !usableLayout(l) {
				t.Errorf("%s %s: Ausgangslayout überlappt oder ist zu klein", k.Key, up.Key)
			}
			for _, e := range l.Elements {
				if e.Rot != 0 {
					t.Errorf("%s %s: %s ist gedreht", k.Key, up.Key, e.Key)
				}
			}
		}
	}
	if n != 6 {
		t.Errorf("%d Rollengrößen", n)
	}
}

// Hochkant ohne Vorlage: das Ausgangslayout der Art, denn die mitgelieferte Gestaltung ist quer aufgebaut.
func TestLabelUprightPrint(t *testing.T) {
	q := map[string][]string{"size": {"29x62"}}
	job := buildLabelJob([]string{"part", "asset"}, nil, q)
	if job.Size.Key != "29x62" || job.Layouts["part"] == nil || job.Layouts["asset"] == nil || len(job.Used) != 0 || job.Template != "" {
		t.Fatalf("Auftrag: %+v", job)
	}
	it := labelItem{PartNumber: "4711", Name: "Kugellager", LocationLeaf: "Fach 3", URL: "https://pdh.example/p/1"}
	pdf, err := labelsPDF([]labelItem{it}, job.Size, 1, 0, true, job.Layouts)
	if err != nil {
		t.Fatal(err)
	}
	if s := pdfPageSizes(t, pdf); len(s) != 1 || s[0] != "29x62" {
		t.Errorf("Seite: %v", s)
	}
	up := dymoLayoutLabel(job.Layouts["part"], it, job.Size, dymoLabelTypes[0], "")
	if !strings.Contains(up, "<PaperOrientation>Portrait<") || strings.Contains(up, "Rotation90") {
		t.Error("DYMO: hochkant nicht als Hochformat ohne Drehung")
	}
	flat := defaultKindLayout("part", labelSizeByKey("62x29"))
	if x := dymoLayoutLabel(&flat, it, labelSizeByKey("62x29"), dymoLabelTypes[0], ""); !strings.Contains(x, "<PaperOrientation>Landscape<") {
		t.Error("DYMO: quer verändert")
	}
	if z := zplLayoutLabel(job.Layouts["part"], it, job.Size, zebraSettings{WidthMM: 29, HeightMM: 62, DPI: 203, Speed: 3, Darkness: 10}, 1); !strings.Contains(z, "^A0N,") || strings.Contains(z, "^A0R") {
		t.Error("Zebra: Text gedreht")
	}
}

func TestShippedLabels(t *testing.T) {
	seen := map[string]bool{}
	for _, x := range labelShippedList() {
		seen[fmt.Sprintf("%s/%v", x.Kind, x.Landscape)] = true
		if (x.Def.Format.W > x.Def.Format.H) != x.Landscape || x.Def.Format.Size != x.SizeKey {
			t.Errorf("%s: %+v", x.Name, x.Def.Format)
		}
		if p := document.Validate(x.Kind, x.Def); len(p) > 0 {
			t.Errorf("%s: %v", x.Name, p)
		}
	}
	if len(seen) != 2*len(labelKinds) {
		t.Errorf("je Art hoch und quer: %v", seen)
	}
}
