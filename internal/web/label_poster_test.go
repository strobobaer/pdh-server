package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"math"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/go-pdf/fpdf"

	"pdh/internal/modules/document"
)

// Ebenen aus dem Anlagenbaum: Linie = nächste Linie, Anlage = nächste Anlage darüber (sonst das Objekt selbst), Gerät = das
// Objekt unter einer Anlage. Fehlende Ebenen bleiben leer, nichts steht doppelt.
func TestAssetLabelLevels(t *testing.T) {
	n := func(name, typ string) assetNode { return assetNode{name, typ} }
	halle, linie, presse := n("Halle 1", "building"), n("Linie 2", "line"), n("Presse 3", "plant")
	for _, c := range []struct {
		name                   string
		chain                  []assetNode // vom Objekt nach oben
		anlage, linie, geraete string
	}{
		{"Gerät an Anlage in Linie", []assetNode{n("Motor M1", "device"), presse, linie, halle}, "Presse 3", "Linie 2", "Motor M1"},
		{"Schlauch am Aggregat", []assetNode{n("Schlauch 7", "hose"), n("Aggregat", "hydraulic_unit"), presse, linie}, "Presse 3", "Linie 2", "Schlauch 7"},
		{"Anlage in Linie", []assetNode{presse, linie, halle}, "Presse 3", "Linie 2", ""},
		{"Linie unter Anlage", []assetNode{linie, n("Säge", "plant"), halle}, "Säge", "Linie 2", ""},
		{"Linie allein", []assetNode{linie, halle}, "", "Linie 2", ""},
		{"Anlage ohne Linie", []assetNode{presse, halle}, "Presse 3", "", ""},
		{"Teilanlage", []assetNode{n("Entstapler", "plant"), presse, linie}, "Presse 3", "Linie 2", "Entstapler"},
		{"Gerät ohne Anlage", []assetNode{n("Kompressor", "device"), halle}, "", "", "Kompressor"},
		{"Gerät direkt an der Linie", []assetNode{n("Waage", "device"), linie, halle}, "", "Linie 2", "Waage"},
		{"Halle", []assetNode{halle}, "Halle 1", "", ""},
		{"Stapler", []assetNode{n("Stapler 4", "vehicle")}, "", "", "Stapler 4"},
		{"leer", nil, "", "", ""},
	} {
		if a, l, g := assetLevels(c.chain); a != c.anlage || l != c.linie || g != c.geraete {
			t.Errorf("%s: Anlage %q Linie %q Gerät %q, erwartet %q %q %q", c.name, a, l, g, c.anlage, c.linie, c.geraete)
		}
	}
}

func posterItem(name string) labelItem {
	it := assetLabel("asset", labelItem{LocationLeaf: name, URL: "https://pdh.example/a/01939c0e-0000-7000-8000-000000000001"}, "")
	it.setLevels([]assetNode{{name, "device"}, {name, "plant"}, {name, "line"}})
	return it
}

func posterTemplate(t *testing.T) labelTemplate {
	t.Helper()
	for _, x := range labelShippedList() {
		if x.Variant != "" {
			key, w, h, els := labelFromDefinition(x.Def)
			return labelTemplate{ID: "p", Kind: "asset", Name: x.Name, SizeKey: key, W: w, H: h, Elements: els}
		}
	}
	t.Fatal("kein mitgelieferter Aushang")
	return labelTemplate{}
}

// Der Aushang passt in A5, A4 und A3: Seitengröße, QR auf dem Schild, Texte darunter, auch 255 Zeichen lange Namen ganz.
func TestLabelPosterSizes(t *testing.T) {
	tpl := posterTemplate(t)
	long := strings.TrimSpace(strings.Repeat("Förderband-Antriebsstation Süd ", 9))[:255]
	free := strings.Repeat("Bei Störung melden\n", 3) + strings.TrimSpace(strings.Repeat("Halle 1 Tor 7 ", 10))
	for key, want := range map[string]string{"a5": "[0 0 419.53 595.28]", "a4": "[0 0 595.28 841.89]", "a3": "[0 0 841.89 1190.55]"} {
		q := url.Values{"size": {key}, "tpl_asset": {"p"}, "text_asset": {free}}
		job := buildLabelJob([]string{"asset"}, map[string][]labelTemplate{"asset": {tpl}}, q)
		if job.Size.Key != key {
			t.Fatalf("%s: Größe %+v", key, job.Size)
		}
		l := job.Layouts["asset"]
		kx, ky := job.Size.W/877, job.Size.H/1241 // A5, A4 und A3 haben nicht ganz dasselbe Seitenverhältnis
		for _, name := range []string{"Presse 3", long} {
			it := posterItem(name)
			bottom := 0.0
			for _, e := range l.Elements {
				if !e.Visible {
					continue
				}
				if e.X < 0 || e.Y < 0 || e.X+e.W > job.Size.W+0.11 || e.Y+e.H > job.Size.H+0.11 {
					t.Errorf("%s: %s ragt hinaus", key, e.Key)
				}
				if e.Key == "qr" && (e.X < 500*kx-0.2 || e.X+e.W > 815*kx+0.2 || e.Y < 460*ky-0.2 || e.Y+e.H > 775*ky+0.2) {
					t.Errorf("%s: QR außerhalb des Schilds: %+v", key, e)
				}
				if !labelHasText(e) {
					continue
				}
				if e.Y < 1041*ky-0.2 || e.Y < bottom-0.11 {
					t.Errorf("%s: %s liegt im Bild oder über dem Text davor", key, e.Key)
				}
				bottom = e.Y + e.H
				if e.text(it) == "" || !e.fitted() || e.fit(e.text(it)).Cut {
					t.Errorf("%s: %s (%d Zeichen) wird gekürzt oder fehlt", key, e.Key, len([]rune(name)))
				}
			}
			pdf, err := labelsPDF([]labelItem{it}, job.Size, 1, 0, true, job.Layouts)
			if err != nil {
				t.Fatal(err)
			}
			if got := regexp.MustCompile(`/MediaBox \[[^\]]*\]`).FindString(string(pdf)); !strings.HasSuffix(got, want) {
				t.Errorf("%s: %s statt %s", key, got, want)
			}
		}
	}
	var order []string
	for _, e := range tpl.Elements {
		if e.Visible {
			order = append(order, e.Key)
		}
	}
	if want := []string{"box", "image", "qr", "text", "anlage", "linie", "geraet"}; !slices.Equal(order, want) {
		t.Errorf("Reihenfolge %v statt %v", order, want)
	}
}

// Der Freitext lässt sich beim Drucken ändern und gehört zum Stand; ohne Angabe gilt der Text der Vorlage.
func TestLabelFreeTextAtPrint(t *testing.T) {
	tpl := posterTemplate(t)
	for i := range tpl.Elements {
		if tpl.Elements[i].Key == "text" {
			tpl.Elements[i].Text = "aus der Vorlage"
		}
	}
	run := func(q url.Values) (string, string) {
		q.Set("tpl_asset", "p")
		job := buildLabelJob([]string{"asset"}, map[string][]labelTemplate{"asset": {tpl}}, q)
		for _, e := range job.Layouts["asset"].Elements {
			if e.Key == "text" {
				return e.text(posterItem("x")), labelStand(nil, job.Layouts, job.Size)
			}
		}
		return "?", ""
	}
	std, a := run(url.Values{})
	own, b := run(url.Values{"text_asset": {"Störung? \r\nBitte melden"}})
	none, c := run(url.Values{"text_asset": {""}})
	if std != "aus der Vorlage" || own != "Störung?\nBitte melden" || none != "" {
		t.Errorf("Freitext: %q %q %q", std, own, none)
	}
	if a == b || b == c || a == c {
		t.Error("Freitext gehört nicht zum Stand")
	}
	if err := labelTextErr(url.Values{"text_it": {strings.Repeat("ä", labelPrintTextMax)}}); err != nil {
		t.Error(err)
	}
	if err := labelTextErr(url.Values{"text_it": {strings.Repeat("ä", labelPrintTextMax+1)}}); err == nil || errField(err) != "text_it" {
		t.Errorf("zu lang angenommen: %v", err)
	}
}

// Anlagen und IT zusammen: Jede Art hat ihren eigenen Freitext, und unverändert abgeschickt ergibt sich derselbe Stand.
func TestLabelFreeTextPerKind(t *testing.T) {
	tpls := map[string][]labelTemplate{}
	for kind, text := range map[string]string{"asset": "Anlage  melden ", "it": "IT anrufen"} {
		tpl := posterTemplate(t)
		tpl.Kind, tpl.Elements = kind, slices.Clone(tpl.Elements)
		for i := range tpl.Elements {
			if tpl.Elements[i].Key == "text" {
				tpl.Elements[i].Text = text
			}
		}
		tpls[kind] = []labelTemplate{tpl}
	}
	q := url.Values{"tpl_asset": {"p"}, "tpl_it": {"p"}}
	job := buildLabelJob([]string{"asset", "it"}, tpls, q)
	notes := job.printNotes(q)
	if len(notes) != 2 || notes[0].Param != "text_asset" || notes[1].Param != "text_it" || notes[1].Text != "IT anrufen" || notes[0].Template != "tpl_asset" {
		t.Fatalf("Felder: %+v", notes)
	}
	form := url.Values{"tpl_asset": {"p"}, "tpl_it": {"p"}}
	for _, n := range notes {
		form.Set(n.Param, n.Text)
	}
	again := buildLabelJob([]string{"asset", "it"}, tpls, form)
	if labelStand(nil, job.Layouts, job.Size) != labelStand(nil, again.Layouts, again.Size) {
		t.Error("unverändert abgeschickt, aber anderer Stand")
	}
	form.Set("text_it", "neu")
	again = buildLabelJob([]string{"asset", "it"}, tpls, form)
	for kind, want := range map[string]string{"asset": "Anlage  melden ", "it": "neu"} {
		for _, e := range again.Layouts[kind].Elements {
			if e.Key == "text" && e.Text != want && strings.TrimSpace(e.Text) != strings.TrimSpace(want) {
				t.Errorf("%s: %q statt %q", kind, e.Text, want)
			}
		}
	}
}

// Der alte Editor bietet nur an, was er auch annimmt, und rechnet Größen wie die Zeichenfläche um.
func TestOldEditorSizes(t *testing.T) {
	keys := func(own string) (out []string) {
		for _, s := range oldEditorSizes(labelSizeByKey(own)) {
			out = append(out, s.Key)
		}
		return
	}
	if k := keys("a4"); slices.Contains(k, "a3") || !slices.Contains(k, "a4") || !slices.Contains(k, "a5") {
		t.Errorf("A4-Vorlage: %v", k)
	}
	if k := keys("a3"); !slices.Contains(k, "a3") {
		t.Errorf("A3-Vorlage: %v", k)
	}
	raw, err := os.ReadFile("../../web/templates/label_designer.gohtml")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "PDHLabelDesigner.scaleElements(") {
		t.Error("alter Editor rechnet Größen selbst um")
	}
}

// Erzeugt wird eine Etiketten-PDF nur mit einem freien Platz; sonst gibt es eine Meldung statt eines Fehlers.
func TestLabelRenderSlot(t *testing.T) {
	for range cap(printRenderSlots) {
		printRenderSlots <- struct{}{}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	ran := false
	o := labelOutput{PDF: func() ([]byte, error) { ran = true; return []byte("x"), nil }}
	_, err := o.render(ctx)
	for range cap(printRenderSlots) {
		<-printRenderSlots
	}
	if rej := (printReject{}); !errors.As(err, &rej) || rej.Status != 503 || ran {
		t.Errorf("ohne Platz: %v, erzeugt %v", err, ran)
	}
	if b, err := o.render(t.Context()); err != nil || string(b) != "x" || len(printRenderSlots) != 0 {
		t.Errorf("mit Platz: %q %v, belegt %d", b, err, len(printRenderSlots))
	}
}

const posterAsset = "01939c0e-0000-7000-8000-00000000000a"

// Ein Bild geht durch Dokument und Begrenzung unverändert hin und zurück, ist nur bei Anlage und IT erlaubt und steht in Browser und
// PDF; Zebra und DYMO lassen es weg und sagen es.
func TestLabelImageElement(t *testing.T) {
	s := labelSizeByKey("a4")
	tpl := posterTemplate(t)
	set := func(e *labelElement) { e.Asset, e.Fit = posterAsset, "cover" }
	for i := range tpl.Elements {
		if tpl.Elements[i].Key == labelKeyImage {
			set(&tpl.Elements[i])
		}
	}
	l := tpl.Layout()
	def := labelDocDefinition(s, l.Elements)
	if p := document.Validate(document.KindLabelAsset, def); len(p) > 0 {
		t.Fatalf("Prüfung: %+v", p)
	}
	if !slices.Equal(def.AssetIDs(), []string{posterAsset}) {
		t.Errorf("Bilder: %v", def.AssetIDs())
	}
	_, _, _, back := labelFromDefinition(def)
	find := func(els []labelElement) *labelElement {
		for i := range els {
			if els[i].Key == labelKeyImage {
				return &els[i]
			}
		}
		return nil
	}
	if e := find(back); e == nil || e.Asset != posterAsset || e.Fit != "cover" || e.ID == "" {
		t.Fatalf("nach dem Dokument: %+v", e)
	}
	part := labelLayout{Elements: slices.Clone(back)}
	part.sanitizeFor("part", s)
	if find(part.Elements) != nil {
		t.Error("Bild bleibt am Lagerplatz-Etikett")
	}
	bad := labelLayout{Elements: slices.Clone(back)}
	find(bad.Elements).Asset, find(bad.Elements).Fit = `x"onerror=`, "quer"
	bad.sanitizeFor("asset", s)
	if e := find(bad.Elements); e.Asset != "" || e.Fit != "" {
		t.Errorf("ungültige Angaben bleiben: %+v", e)
	}

	it := posterItem("Presse 3")
	html := func(l labelLayout) (out string) {
		for _, p := range l.parts(it, "") {
			out += string(p.HTML)
		}
		return
	}
	if h := html(l); !strings.Contains(h, `src="/a/labels/bild/`+posterAsset+`"`) || !strings.Contains(h, "object-fit:cover") {
		t.Errorf("Browser ohne Bild: %s", h)
	}
	img := image.NewNRGBA(image.Rect(0, 0, 8, 12))
	img.Set(3, 3, color.NRGBA{R: 200, A: 120})
	var raw bytes.Buffer
	if err := png.Encode(&raw, img); err != nil {
		t.Fatal(err)
	}
	e := find(l.Elements)
	var err error
	if e.img, err = newLabelImage(t.Context(), raw.Bytes()); err != nil {
		t.Fatal(err)
	}
	pdf, err := labelsPDF([]labelItem{it, it}, s, 1, 0, true, labelLayouts{"asset": &l})
	if err != nil {
		t.Fatal(err)
	}
	if n := bytes.Count(pdf, []byte("/Subtype /Image")); n != 1 {
		t.Errorf("%d Bilder in der PDF statt einem", n)
	}
	if labelStand(nil, labelLayouts{"asset": &l}, s) != labelStand(nil, labelLayouts{"asset": func() *labelLayout { x := tpl.Layout(); return &x }()}, s) {
		t.Error("der Stand hängt am geladenen Bild")
	}
	for _, p := range labelPreviewProfiles("de", l, s, it) {
		has := slices.ContainsFunc(p.Hints, func(h string) bool { return strings.Contains(h, "Bild") })
		if has != (p.ID != "pdf") {
			t.Errorf("%s: Hinweise %v", p.ID, p.Hints)
		}
	}
	if x := (labelLayouts{"asset": &l}).fitTo(s, labelSizeByKey("62x29"))["asset"]; html(*x) != "" && strings.Contains(html(*x), "<img") {
		t.Error("Vorschau für den Etikettendrucker zeigt das Bild")
	}
}

// Mit Bild bekommt der QR-Code in der PDF Weiß und vier Module Rand, sonst bleibt er, wie er war.
func TestPosterQRQuietZone(t *testing.T) {
	draw := func(quiet bool) string {
		p := newPDF("P", "mm", "", 100, 100)
		p.SetCompression(false)
		p.AddPage()
		if quiet {
			pdfQRQuiet(p, "https://pdh.example/a/1", 10, 10, 50, 4)
		} else {
			pdfQR(p, "https://pdh.example/a/1", 10, 10, 50)
		}
		var b bytes.Buffer
		if err := p.Output(&b); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	if s := draw(true); !strings.Contains(s, "1.000 g") {
		t.Error("kein weißer Grund")
	}
	if s := draw(false); strings.Contains(s, "1.000 g") {
		t.Error("bisheriger QR-Code verändert")
	}
}

// Große Schrift nur auf großen Blättern: Etiketten behalten ihre Grenze von 40 pt.
func TestLabelMaxPt(t *testing.T) {
	for key, want := range map[string]float64{"62x29": 40, "a4-105x42": 40, "a5": 72, "a4": 72, "a3": 72} {
		if got := labelMaxPt(labelSizeByKey(key)); got != want {
			t.Errorf("%s: %v pt statt %v", key, got, want)
		}
	}
	if _, ok := labelSizeFor("", 297, 420); !ok {
		t.Error("A3 als eigene Größe abgelehnt")
	}
	if _, ok := labelSizeFor("", 298, 420); ok {
		t.Error("breiter als A3 angenommen")
	}
}

// Gedankenstriche stehen auch in der PDF, in einer Zeile, umgebrochen und mit „kleinster Schrift“.
func TestLabelPDFKeepsDashes(t *testing.T) {
	for _, e := range []labelElement{{W: 180, H: 10, Lines: 1}, {W: 40, H: 30, Lines: 4}, {W: 180, H: 20, Lines: 3, Min: 6}} {
		e.Key, e.Size, e.Text, e.Visible = "text", 14, "Halle 3 – Tor — außen", true
		p := fpdf.New("P", "mm", "A4", "")
		p.SetCompression(false)
		p.AddPage()
		drawElementPDF(p, e, labelItem{Values: map[string]string{}}, 10, 10)
		var buf bytes.Buffer
		if err := p.Output(&buf); err != nil {
			t.Fatal(err)
		}
		if n, m := bytes.Count(buf.Bytes(), []byte{0x96}), bytes.Count(buf.Bytes(), []byte{0x97}); n != 1 || m != 1 {
			t.Errorf("%v Zeilen, ab %v pt: %d Halbgeviert, %d Geviert", e.Lines, e.Min, n, m)
		}
	}
}

// Eingepasstes Bild: Es behält sein Seitenverhältnis, und was darauf liegt, wandert mit – der QR-Code bleibt auf dem Schild, auch wenn
// das Blatt eine andere Form hat. Dieselben Fälle rechnet pdh-designer-label.test.mjs.
func TestLabelScaleKeepsQROnImage(t *testing.T) {
	raw, err := os.ReadFile("testdata/label_image_scale.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name, Fit       string
		From, To        [2]float64
		QR, Image, Want [4]float64
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		l := scaleLayout(labelLayout{Elements: []labelElement{
			{Key: labelKeyImage, ID: "bild", Fit: c.Fit, W: c.From[0], H: c.From[1], Visible: true},
			{Key: "qr", X: c.QR[0], Y: c.QR[1], W: c.QR[2], H: c.QR[3], Visible: true},
		}}, labelSize{W: c.From[0], H: c.From[1]}, labelSize{W: c.To[0], H: c.To[1]})
		for i, want := range [][4]float64{c.Image, c.Want} {
			e := l.Elements[i]
			for j, v := range []float64{e.X, e.Y, e.W, e.H} {
				if math.Abs(v-want[j]) > 0.06 { // roundElement: Zehntelmillimeter
					t.Errorf("%s: %s %v statt %v", c.Name, e.Key, []float64{e.X, e.Y, e.W, e.H}, want)
					break
				}
			}
		}
	}
}
