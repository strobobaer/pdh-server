package designpack

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"runtime"
	"strings"
	"testing"

	"pdh/internal/modules/document"
	"pdh/internal/modules/protocol"
)

const imgID = "01a18200-0000-7000-8000-0000000000ab"

func pngOf(w, h int) []byte {
	var b bytes.Buffer
	_ = png.Encode(&b, image.NewGray(image.Rect(0, 0, w, h)))
	return b.Bytes()
}

func sample() (document.Definition, []Image) {
	d := document.SlideTemplateDefinition("title", "Größe & <b>Titel</b>")
	d.Pages[0].Body = append(d.Pages[0].Body,
		protocol.Element{Type: protocol.ElImage, ID: "bild", X: 10, Y: 60, W: 50, H: 50, Asset: imgID, Fit: "contain"},
		protocol.Element{Type: protocol.ElText, ID: "t2", Name: "Fließtext", X: 10, Y: 120, W: 50, H: 20, Text: "x", Style: protocol.Style{Font: "roboto", Size: 14, Bold: true}})
	return d, []Image{NewImage(imgID, "bild.png", pngOf(4, 4))}
}

func build(t *testing.T) []byte {
	t.Helper()
	d, im := sample()
	b := BlockFromSlide("Kopf", d)
	raw, err := Build("Muster", &d, []Block{b}, StylesFromSlide(d), im)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestRoundTrip(t *testing.T) {
	p, err := Read(build(t))
	if err != nil {
		t.Fatal(err)
	}
	d, _ := sample()
	a, _ := document.Fingerprint(d)
	b, _ := document.Fingerprint(*p.Definition())
	if a != b || p.Name != "Muster" || len(p.Blocks) != 1 || len(p.Images) != 1 || len(p.Styles) < 2 {
		t.Errorf("%+v", p)
	}
	if f := strings.Join(p.Fonts(), ","); f != "roboto,system" {
		t.Errorf("Schriften %s", f)
	}
	// ein anderer Zeilenumbruch oder Einzug ändert den Inhalt nicht
	var c bytes.Buffer
	if err := json.Compact(&c, build(t)); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(c.Bytes()); err != nil {
		t.Errorf("verdichtet: %v", err)
	}
	lib := p.Blocks[0].WithImages(p.Images)
	raw, _ := json.Marshal(lib)
	rb, err := ReadBlock(raw)
	if err != nil || len(rb.Images) != 1 {
		t.Fatalf("Bibliothek: %v", err)
	}
	rb.Remap(map[string]string{imgID: "01a18200-0000-7000-8000-0000000000ac"})
	if s, _ := json.Marshal(rb.Elements); !strings.Contains(string(s), "00ac") || strings.Contains(string(s), "00ab") {
		t.Error("Bildkennung nicht ersetzt")
	}
}

// change verändert die Datei und rechnet die Prüfsumme neu: Die Prüfung des Inhalts muss allein tragen.
func change(t *testing.T, f func(m *Pack)) []byte {
	t.Helper()
	var p Pack
	if err := json.Unmarshal(build(t), &p); err != nil {
		t.Fatal(err)
	}
	f(&p)
	b, err := p.seal()
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestReadRejects(t *testing.T) {
	good := string(build(t))
	tpl := func(old, new string) func(*Pack) {
		return func(p *Pack) {
			var c bytes.Buffer // die Datei ist eingerückt
			_ = json.Compact(&c, p.Template)
			s := c.String()
			if !strings.Contains(s, old) {
				t.Fatalf("%q fehlt", old)
			}
			p.Template = json.RawMessage(strings.Replace(s, old, new, 1))
		}
	}
	for name, c := range map[string]struct {
		in   []byte
		want error
	}{
		"leer":              {nil, ErrSize},
		"html":              {[]byte("<html></html>"), ErrFormat},
		"zip":               {[]byte("PK\x03\x04"), ErrFormat},
		"fremdes JSON":      {[]byte(`{"a":1}`), ErrFormat},
		"neuere Fassung":    {[]byte(strings.Replace(good, "paket/1", "paket/2", 1)), ErrVersion},
		"unbekanntes Feld":  {[]byte(strings.Replace(good, `"name": "Muster"`, `"name": "Muster", "script": "x"`, 1)), ErrFormat},
		"angehängt":         {[]byte(good + "{}"), ErrFormat},
		"verändert":         {[]byte(strings.Replace(good, `"name": "Muster"`, `"name": "Anders"`, 1)), ErrChecksum},
		"Bild fehlt":        {change(t, func(p *Pack) { p.Images = nil }), ErrImageRef},
		"Bild ist HTML":     {change(t, func(p *Pack) { p.Images[0] = NewImage(imgID, "", []byte("<svg onload=x>")) }), ErrImage},
		"Bildsumme":         {change(t, func(p *Pack) { p.Images[0].SHA256 = strings.Repeat("0", 64) }), ErrImage},
		"Bildriese":         {change(t, func(p *Pack) { p.Images[0] = NewImage(imgID, "", hugePNG()) }), ErrImage},
		"Farbe":             {change(t, tpl(`"bg":"#000000"`, `"bg":"url(//x)"`)), nil},
		"Skriptfeld":        {change(t, tpl(`"schema":1`, `"schema":1,"onload":"x"`)), ErrFormat},
		"Schrift":           {change(t, tpl(`"font":"system"`, `"font":"Comic Sans"`)), nil},
		"Baustein mit Bild": {change(t, func(p *Pack) { p.Blocks[0].Images = p.Images }), ErrFormat},
		"Datenobjekt": {change(t, func(p *Pack) {
			p.Blocks[0].Elements = []protocol.Element{{Type: protocol.ElLive, ID: "l", W: 10, H: 10, Live: &protocol.Live{}}}
		}), nil},
		"leerer Stil": {change(t, func(p *Pack) { p.Styles[0].Style = protocol.Style{} }), nil},
		"nichts drin": {change(t, func(p *Pack) { p.Template, p.Blocks, p.Styles = nil, nil, nil }), ErrEmpty},
	} {
		_, err := Read(c.in)
		if err == nil || c.want != nil && !errors.Is(err, c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// hugePNG: kleiner Kopf, der ein riesiges Bild ankündigt.
func hugePNG() []byte {
	b := pngOf(4, 4)
	copy(b[16:24], []byte{0, 0, 0xff, 0xff, 0, 0, 0xff, 0xff})
	return b
}

// Viele leere Einträge: kleine Datei, ausgepackt aber Gigabyte. Sie muss vorher auffallen, auch mit richtiger Prüfsumme.
func TestReadManyEmptyEntries(t *testing.T) {
	many := func(el string) json.RawMessage {
		n := 2 << 20 / (len(el) + 1)
		return json.RawMessage("[" + strings.Repeat(el+",", n) + el + "]")
	}
	for _, el := range []string{"{}", "null", "[]"} {
		for name, rp := range map[string]rawPack{
			"Folie":          {Template: json.RawMessage(`{"schema":1,"masters":[],"pages":[{"body":` + string(many(el)) + `}]}`)},
			"Bausteine":      {Blocks: many(el)},
			"Objekte":        {Blocks: json.RawMessage(`[{"name":"x","elements":` + string(many(el)) + `}]`)},
			"Formatvorlagen": {Styles: many(el)},
			"Bilder":         {Images: many(el)},
		} {
			rp.Schema, rp.Name = Schema, "x"
			rp.Checksum, _ = rp.sum()
			raw, err := json.Marshal(rp)
			if err != nil {
				t.Fatal(err)
			}
			var a, b runtime.MemStats
			runtime.ReadMemStats(&a)
			_, err = Read(raw)
			runtime.ReadMemStats(&b)
			if !errors.Is(err, errTooMany) {
				t.Errorf("%s %s: %v", name, el, err)
			}
			if used := b.TotalAlloc - a.TotalAlloc; used > 40<<20 {
				t.Errorf("%s %s: %d MB belegt", name, el, used>>20)
			}
		}
	}
}

// Was der Export schreibt, lässt sich wieder einlesen; zu Großes meldet er selbst.
func TestBuildKeepsImportLimits(t *testing.T) {
	d, _ := sample()
	var im []Image
	for i := 0; i <= MaxImages; i++ {
		im = append(im, NewImage(fmt.Sprintf("01a18200-0000-7000-8000-%012d", i), "", pngOf(3, 3+i)))
	}
	im[0].ID = imgID
	if _, err := Build("x", &d, nil, nil, im); err == nil {
		t.Error("zu viele Bilder ausgegeben")
	}
	big := pngOf(3, 3)
	im = []Image{NewImage(imgID, "", append(big, make([]byte, 7<<20)...)), NewImage("01a18200-0000-7000-8000-000000000001", "", append(pngOf(2, 2), make([]byte, 7<<20)...))}
	if _, err := Build("x", &d, nil, nil, im); err == nil {
		t.Error("zu große Bilder ausgegeben")
	}
	if raw, err := Build("x", &d, nil, nil, im[:1]); err != nil || len(raw) > MaxBytes {
		t.Errorf("7 MB: %v", err)
	}
}
