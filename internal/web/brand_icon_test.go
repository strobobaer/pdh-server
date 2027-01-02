package web

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

// Mit Firmenlogo ist das Symbol ein deckendes Quadrat mit dem Logo, ohne oder mit unlesbarem Logo bleibt das PDH-Symbol.
func TestBrandIcons(t *testing.T) {
	logo := image.NewRGBA(image.Rect(0, 0, 200, 50)) // breit, links durchsichtig
	for x := 100; x < 200; x++ {
		for y := 0; y < 50; y++ {
			logo.Set(x, y, color.RGBA{200, 0, 0, 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, logo); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	good, bad := filepath.Join(dir, "logo.png"), filepath.Join(dir, "kaputt.png")
	for f, b := range map[string][]byte{good: buf.Bytes(), bad: []byte("kein bild")} {
		if err := os.WriteFile(f, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	h := &Handler{}
	get := func(file, path string) *httptest.ResponseRecorder {
		brandMu.Lock()
		old := brandCache
		brandCache = &Branding{appFile: file}
		brandMu.Unlock()
		defer func() { brandMu.Lock(); brandCache = old; brandMu.Unlock() }()
		rec := httptest.NewRecorder()
		h.BrandIcons(AppIconHandler()).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != 200 {
			t.Fatalf("%s: %d", path, rec.Code)
		}
		return rec
	}
	plain := get("", "/apple-touch-icon.png").Body.Bytes()
	if !bytes.Equal(get(bad, "/apple-touch-icon.png").Body.Bytes(), plain) {
		t.Error("unlesbares Logo: PDH-Symbol erwartet")
	}
	img, err := png.Decode(get(good, "/apple-touch-icon.png").Body)
	if err != nil {
		t.Fatal(err)
	}
	if img.Bounds().Dx() != 180 || img.Bounds().Dy() != 180 {
		t.Errorf("größe %v", img.Bounds())
	}
	if r, g, _, a := img.At(50, 90).RGBA(); a != 0xffff || g != 0xffff || r != 0xffff {
		t.Error("durchsichtiges muss weiß sein")
	}
	if r, g, _, _ := img.At(130, 90).RGBA(); r < 0xb000 || g > 0x2000 {
		t.Error("logo fehlt")
	}
	if ct := get(good, "/site.webmanifest").Header().Get("Content-Type"); ct != "application/manifest+json" {
		t.Errorf("manifest: %s", ct)
	}
}
