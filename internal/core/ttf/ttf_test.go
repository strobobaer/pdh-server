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

func u16s(vs ...int) []byte {
	var b []byte
	for _, v := range vs {
		b = binary.BigEndian.AppendUint16(b, uint16(v))
	}
	return b
}

// Tausende gleichrangige Einträge auf denselben langen Text: gelesen wird nur der erste.
func TestReadNamesBounded(t *testing.T) {
	const n = 5000
	b := u16s(0, n, 6+12*n)
	for i := 0; i < n; i++ {
		b = append(b, u16s(3, 1, 0x409, 1, 60000, 0)...)
	}
	b = append(b, bytes.Repeat([]byte{0, 'A'}, 30000)...)
	var got map[int]string
	if allocs := testing.AllocsPerRun(1, func() { got = readNames(b) }); allocs > 50 {
		t.Errorf("%v Zuteilungen", allocs)
	}
	if len(got[1]) != maxNameBytes/2 {
		t.Errorf("Länge %d", len(got[1]))
	}
	// Englisch geht vor, auch wenn es später kommt
	b = u16s(0, 3, 6+36)
	b = append(b, u16s(1, 0, 0, 1, 2, 0, 3, 1, 0x407, 1, 4, 2, 3, 1, 0x409, 1, 4, 6)...)
	b = append(b, 'm', 'm', 0, 'd', 0, 'e', 0, 'e', 0, 'n')
	if got := readNames(b); got[1] != "en" {
		t.Errorf("%q", got[1])
	}
}

// Wenige Bytes mit Wiederholungen ergeben zehntausende Punkte.
func TestGlyphPointsBounded(t *testing.T) {
	glyph := func(points int) []byte {
		b := append(u16s(1, 0, 0, 0, 0), u16s(points-1, 0)...)
		for left := points; left > 0; {
			k := min(left, 256)
			b = append(b, 16|32|8, byte(k-1))
			left -= k
		}
		return b
	}
	if _, info, err := rebuildGlyph(glyph(maxPoints), 2); err != nil || info.points != maxPoints {
		t.Errorf("erlaubt: %v, %d", err, info.points)
	}
	if _, _, err := rebuildGlyph(glyph(maxPoints+1), 2); !errors.Is(err, ErrTooMuch) {
		t.Errorf("zu viele Punkte: %v", err)
	}
	g := glyph(maxPoints)
	loca := []byte{} // alle Einträge abwechselnd auf dieselbe Glyphe geht nicht (aufsteigend), deshalb viele hintereinander
	var glyf []byte
	for i := 0; i <= maxAllPoints/maxPoints+1; i++ {
		loca = binary.BigEndian.AppendUint32(loca, uint32(len(glyf)))
		glyf = append(glyf, g...)
	}
	loca = binary.BigEndian.AppendUint32(loca, uint32(len(glyf)))
	if _, _, _, err := rebuildGlyphs(glyf, loca, 1, len(loca)/4-1); !errors.Is(err, ErrTooMuch) {
		t.Errorf("alle Punkte: %v", err)
	}
}

// OFL „Reserved Font Name“: Die geänderte Datei trägt einen neutralen Namen, die Angaben des Urhebers bleiben.
func TestReservedFontName(t *testing.T) {
	src, err := Rebuild(goregular.TTF)
	if err != nil || src.Reserved {
		t.Fatal(err, src.Reserved)
	}
	in, err := readTables(src.Data)
	if err != nil {
		t.Fatal(err)
	}
	named := *src
	named.Copyright = "Copyright 2020 X, with Reserved Font  Name \"Muster\"."
	named.Family = "Muster"
	in["name"] = writeNames(&named)
	f, err := Rebuild(assemble(in))
	if err != nil {
		t.Fatal(err)
	}
	out, _ := readTables(f.Data)
	n := readNames(out["name"])
	if !f.Reserved || f.Family != "Muster" || n[1] != NeutralName || n[0] != named.Copyright {
		t.Errorf("%v %q %q %q", f.Reserved, f.Family, n[1], n[0])
	}
	if bytes.Contains(out["name"], u16s('M', 'u', 's', 't', 'e', 'r', '-')) {
		t.Error("vorbehaltener Name steht noch im PostScript-Namen")
	}
}
