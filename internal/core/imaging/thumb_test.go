package imaging

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"testing"
)

func testPNG(t *testing.T, w, h int, c color.NRGBA) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, c)
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestThumbShrinksAndKeepsTransparency(t *testing.T) {
	out, w, h, err := Thumb(testPNG(t, 800, 400, color.NRGBA{R: 200, A: 0}), 256)
	if err != nil {
		t.Fatal(err)
	}
	if w != 256 || h != 128 {
		t.Fatalf("Größe %dx%d, erwartet 256x128", w, h)
	}
	img, err := png.Decode(bytes.NewReader(out))
	if err != nil {
		t.Fatalf("Ergebnis ist kein PNG: %v", err)
	}
	if _, _, _, a := img.At(10, 10).RGBA(); a != 0 {
		t.Errorf("Durchsichtiges wurde undurchsichtig (alpha %d)", a)
	}
}

func TestThumbNeverEnlarges(t *testing.T) {
	_, w, h, err := Thumb(testPNG(t, 40, 30, color.NRGBA{B: 255, A: 255}), 256)
	if err != nil || w != 40 || h != 30 {
		t.Fatalf("%dx%d %v", w, h, err)
	}
}

func TestThumbJPEGBecomesPNG(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 64, 64))
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, nil); err != nil {
		t.Fatal(err)
	}
	out, _, _, err := Thumb(b.Bytes(), 32)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := png.Decode(bytes.NewReader(out)); err != nil {
		t.Fatalf("kein PNG: %v", err)
	}
}

func TestThumbRejectsNonImages(t *testing.T) {
	for name, data := range map[string][]byte{
		"leer": nil,
		"text": []byte("hallo"),
		"svg":  []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`),
		"html": []byte("<html><body>x</body></html>"),
	} {
		if _, _, _, err := Thumb(data, 256); err == nil {
			t.Errorf("%s: kein Fehler", name)
		}
	}
}
