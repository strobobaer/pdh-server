package ttf

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math/rand"
	"testing"

	"github.com/go-pdf/fpdf"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/sfnt"
)

func pdfWith(t *testing.T, data []byte) {
	t.Helper()
	p := fpdf.New("P", "mm", "A4", "")
	p.AddUTF8FontFromBytes("x", "", append([]byte(nil), data...))
	p.AddPage()
	p.SetFont("x", "", 12)
	p.CellFormat(100, 8, "Grüße äöüß Å é", "", 0, "L", false, 0, "")
	var b bytes.Buffer
	if err := p.Output(&b); err != nil || b.Len() < 2000 {
		t.Fatalf("PDF: %v, %d Byte", err, b.Len())
	}
}

func TestRebuildKeepsGlyphs(t *testing.T) {
	for _, src := range [][]byte{goregular.TTF, gobold.TTF} {
		f, err := Rebuild(src)
		if err != nil {
			t.Fatal(err)
		}
		if f.Family == "" || f.Copyright == "" || len(f.Data) > len(src) {
			t.Errorf("%q %q %d", f.Family, f.Copyright, len(f.Data))
		}
		a, _ := sfnt.Parse(src)
		b, err := sfnt.Parse(f.Data)
		if err != nil {
			t.Fatal(err)
		}
		var ba, bb sfnt.Buffer
		for r := rune(0x20); r < 0x2600; r++ {
			ga, _ := a.GlyphIndex(&ba, r)
			gb, _ := b.GlyphIndex(&bb, r)
			if ga != gb {
				t.Fatalf("U+%04X: %d statt %d", r, gb, ga)
			}
			if ga == 0 {
				continue
			}
			sa, ea := a.LoadGlyph(&ba, ga, 640, nil)
			sb, eb := b.LoadGlyph(&bb, gb, 640, nil)
			if ea != nil || eb != nil || len(sa) != len(sb) {
				t.Fatalf("U+%04X: Umriss verändert (%v, %v)", r, ea, eb)
			}
		}
		for _, bad := range []string{"fpgm", "prep", "cvt ", "gasp", "GPOS", "kern", "SVG "} {
			if bytes.Contains(f.Data[:12+16*16], []byte(bad)) {
				t.Errorf("Tabelle %q ist noch da", bad)
			}
		}
		pdfWith(t, f.Data)
		again, err := Rebuild(f.Data)
		if err != nil || !bytes.Equal(again.Data, f.Data) {
			t.Error("zweiter Durchlauf ändert die Datei")
		}
	}
}

func TestRebuildRejects(t *testing.T) {
	for name, c := range map[string]struct {
		in   []byte
		want error
	}{
		"leer":  {nil, ErrSize},
		"groß":  {make([]byte, MaxBytes+1), ErrSize},
		"woff2": {append([]byte("wOF2"), make([]byte, 100)...), ErrFormat},
		"otf":   {append([]byte("OTTO"), make([]byte, 100)...), ErrFormat},
		"html":  {[]byte("<html><script>alert(1)</script></html>"), ErrFormat},
	} {
		if _, err := Rebuild(c.in); !errors.Is(err, c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	at := func(tag string) int {
		for i := 12; ; i += 16 {
			if string(goregular.TTF[i:i+4]) == tag {
				return u32(goregular.TTF, i+8)
			}
		}
	}
	b := append([]byte(nil), goregular.TTF...)
	binary.BigEndian.PutUint16(b[at("OS/2")+8:], 2)
	if _, err := Rebuild(b); !errors.Is(err, ErrEmbed) {
		t.Errorf("Einbettung verboten: %v", err)
	}
}

// Kreise und Verzweigungen in zusammengesetzten Glyphen würden den PDF-Teil endlos beschäftigen.
func TestResolveCyclesAndFanout(t *testing.T) {
	if err := resolve([]glyphInfo{{parts: []int{1}}, {parts: []int{0}}}, 0, 0); !errors.Is(err, ErrTooMuch) {
		t.Errorf("Kreis: %v", err)
	}
	wide := make([]glyphInfo, 5)
	for i := 0; i < 4; i++ {
		for k := 0; k < 20; k++ {
			wide[i].parts = append(wide[i].parts, i+1)
		}
	}
	if err := resolve(wide, 0, 0); !errors.Is(err, ErrTooMuch) {
		t.Errorf("Verzweigung: %v", err)
	}
}

// Zufällig veränderte Dateien: entweder Ablehnung oder ein Ergebnis, das der PDF-Teil verträgt.
func TestRebuildDamaged(t *testing.T) {
	rnd := rand.New(rand.NewSource(1))
	ok := 0
	for i := 0; i < 400; i++ {
		b := append([]byte(nil), goregular.TTF...)
		for k := 0; k < 1+rnd.Intn(6); k++ {
			at := rnd.Intn(len(b))
			if k%2 == 0 {
				at = rnd.Intn(2000)
			}
			b[at] = byte(rnd.Intn(256))
		}
		if i%10 == 0 {
			b = b[:rnd.Intn(len(b))]
		}
		f, err := Rebuild(b)
		if err != nil {
			continue
		}
		if ok++; ok%8 == 0 {
			pdfWith(t, f.Data)
		}
	}
	t.Logf("%d von 400 angenommen", ok)
}
