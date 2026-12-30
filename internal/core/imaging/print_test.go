package imaging

import (
	"bytes"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"runtime"
	"testing"
)

func pngOf(t *testing.T, m image.Image) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := (&png.Encoder{CompressionLevel: png.BestSpeed}).Encode(&b, m); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// pngHeader: PNG, das nur seine Größe nennt.
func pngHeader(w, h int, depth, colorType byte) []byte {
	d := []byte{'I', 'H', 'D', 'R', byte(w >> 24), byte(w >> 16), byte(w >> 8), byte(w), byte(h >> 24), byte(h >> 16), byte(h >> 8), byte(h), depth, colorType, 0, 0, 0}
	c := crc32.ChecksumIEEE(d)
	return append(append([]byte("\x89PNG\r\n\x1a\n\x00\x00\x00\x0d"), d...), byte(c>>24), byte(c>>16), byte(c>>8), byte(c))
}

// A3 mit 300 dpi geht unverkleinert durch und braucht dabei keine hunderte MB; größere werden verkleinert, riesige abgelehnt.
func TestPrintable(t *testing.T) {
	a3 := pngOf(t, image.NewNRGBA(image.Rect(0, 0, 3508, 4961)))
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	out, size, err := Printable(a3, 4961, 10<<20)
	runtime.ReadMemStats(&after)
	if err != nil || size != image.Pt(3508, 4961) {
		t.Fatalf("A3: %v %v", size, err)
	}
	if mb := (after.TotalAlloc - before.TotalAlloc) >> 20; mb > 200 {
		t.Errorf("A3 braucht %d MB", mb)
	}
	if s, ok := PrintReady(out, 4961); !ok || s != size {
		t.Errorf("Ergebnis nicht druckfertig: %v %v", s, ok)
	}
	if _, ok := PrintReady(a3, 4961); ok {
		t.Error("PNG gilt als druckfertig")
	}
	if _, ok := PrintReady(out, 4000); ok {
		t.Error("zu großes JPEG gilt als druckfertig")
	}
	img, err := jpeg.Decode(bytes.NewReader(out))
	if err != nil {
		t.Fatal(err)
	}
	if r, _, _, _ := img.At(100, 100).RGBA(); r>>8 < 250 {
		t.Error("Durchsichtiges ist nicht weiß")
	}
	for _, x := range []struct {
		name  string
		w, h  int
		depth byte
		typ   byte
	}{{"119 MP mit 16 Bit", 10000, 11900, 16, 6}, {"über 120 MP", 20000, 20000, 1, 0}, {"Überlauf", 1 << 30, 1 << 30, 8, 2}} {
		if _, _, err := Printable(pngHeader(x.w, x.h, x.depth, x.typ), 4961, 10<<20); err == nil {
			t.Errorf("%s angenommen", x.name)
		} else if x.name != "Überlauf" && !errors.Is(err, ErrTooLarge) {
			t.Errorf("%s: %v", x.name, err)
		}
	}
	if _, _, err := Printable([]byte("RIFF\x1a\x00\x00\x00WEBPVP8X\x0a\x00\x00\x00\x02\x00\x00\x00\x07\x00\x00\x07\x00\x00ANIM"), 4961, 10<<20); !errors.Is(err, ErrUnsupported) {
		t.Errorf("bewegtes WebP: %v", err)
	}
}

// Verkleinern mittelt die Fläche: Ein feines Schachbrett wird grau, eine Kante bleibt an ihrer Stelle.
func TestFlatten(t *testing.T) {
	m := image.NewNRGBA(image.Rect(5, 7, 305, 207)) // Ursprung nicht bei 0
	for y := range 200 {
		for x := range 300 {
			c := color.NRGBA{A: 255}
			if x < 150 && (x+y)%2 == 0 || x >= 150 && y >= 100 {
				c = color.NRGBA{255, 255, 255, 255}
			}
			m.Set(5+x, 7+y, c)
		}
	}
	d := flatten(m, 130, 87)
	for _, p := range []struct{ x, y, lo, hi int }{{30, 40, 110, 145}, {100, 20, 0, 0}, {100, 70, 255, 255}, {129, 86, 255, 255}} {
		if v := int(d.RGBAAt(p.x, p.y).G); v < p.lo || v > p.hi {
			t.Errorf("%d/%d: %d statt %d–%d", p.x, p.y, v, p.lo, p.hi)
		}
	}
}
