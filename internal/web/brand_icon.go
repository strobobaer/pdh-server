package web

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"net/http"
	"os"
	"strings"
	"sync"

	xdraw "golang.org/x/image/draw"
)

// Symbol auf dem Home-Bildschirm: Ist ein Firmenlogo hinterlegt, liefern die festen Adressen der App-Symbole das Logo auf
// weißem Quadrat (das iPhone nimmt nur PNG und macht Durchsichtiges schwarz). Ohne Logo bleibt das PDH-Symbol.

var brandIconSizes = map[string]int{"apple-touch-icon.png": 180, "icon-192.png": 192, "icon-512.png": 512}

// brandIconMaxPixels: größere Logos werden nicht entpackt.
const brandIconMaxPixels = 40_000_000

var brandIconCache = struct {
	sync.Mutex
	m map[string]*staticAsset // Datei, Stand und Größe; nil = kein brauchbares Bild
}{m: map[string]*staticAsset{}}

// BrandIcons: next liefert das PDH-Symbol und alles andere (Manifest, sw.js).
func (h *Handler) BrandIcons(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/")
		if size := brandIconSizes[name]; size > 0 {
			if a := brandIcon(h.branding().appFile, size); a != nil {
				w.Header().Set("Content-Type", "image/png")
				serveAsset(w, r, name, a, "public, max-age=3600")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func brandIcon(file string, size int) *staticAsset {
	if file == "" {
		return nil
	}
	st, err := os.Stat(file)
	if err != nil {
		return nil
	}
	key := fmt.Sprintf("%s|%d|%d|%d", file, st.ModTime().UnixNano(), st.Size(), size)
	brandIconCache.Lock()
	defer brandIconCache.Unlock()
	if a, ok := brandIconCache.m[key]; ok {
		return a
	}
	if len(brandIconCache.m) > 30 { // nach vielen Logowechseln neu beginnen
		clear(brandIconCache.m)
	}
	a, err := drawBrandIcon(file, size)
	if err != nil {
		componentLog("gestaltung").Warn().Err(err).Str("datei", file).Msg("symbol aus dem logo: es bleibt beim pdh-symbol")
	}
	brandIconCache.m[key] = a
	return a
}

func drawBrandIcon(file string, size int) (*staticAsset, error) {
	raw, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	if cfg.Width < 1 || cfg.Height < 1 || cfg.Width*cfg.Height > brandIconMaxPixels {
		return nil, fmt.Errorf("bildgröße %d × %d", cfg.Width, cfg.Height)
	}
	src, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	out := image.NewRGBA(image.Rect(0, 0, size, size))
	draw.Draw(out, out.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	room := size * 84 / 100 // Rand, weil das Handy die Ecken abrundet
	b := src.Bounds()
	w, hh := room, max(1, room*b.Dy()/b.Dx())
	if b.Dy() > b.Dx() {
		w, hh = max(1, room*b.Dx()/b.Dy()), room
	}
	x, y := (size-w)/2, (size-hh)/2
	xdraw.CatmullRom.Scale(out, image.Rect(x, y, x+w, y+hh), src, b, xdraw.Over, nil)
	var buf bytes.Buffer
	if err := png.Encode(&buf, out); err != nil {
		return nil, err
	}
	return plainAsset(buf.Bytes()), nil
}
