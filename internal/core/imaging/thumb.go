package imaging

import (
	"bytes"
	"errors"
	"image"
	"image/png"

	"golang.org/x/image/draw"
)

// ErrTooBig: das Bild hat zu viele Pixel, um es zu verkleinern.
var ErrTooBig = errors.New("Bild hat zu viele Pixel")

// Thumb macht aus einem Bild (PNG, JPEG, WebP oder GIF) ein neues, kleines PNG: die lange
// Seite höchstens maxEdge Pixel (nie vergrößert), Durchsichtiges bleibt durchsichtig, alle
// Zusatzdaten (EXIF, Textblöcke) fallen weg. Gedacht für Logos. w, h: Größe des Ergebnisses.
func Thumb(data []byte, maxEdge int) (out []byte, w, h int, err error) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return nil, 0, 0, ErrUnsupported
	}
	if cfg.Width*cfg.Height > maxPixels {
		return nil, 0, 0, ErrTooBig
	}
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, 0, 0, ErrUnsupported
	}
	w, h = cfg.Width, cfg.Height
	if long := max(w, h); long > maxEdge {
		w, h = max(1, w*maxEdge/long), max(1, h*maxEdge/long)
	}
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	draw.CatmullRom.Scale(dst, dst.Bounds(), src, src.Bounds(), draw.Src, nil)
	var buf bytes.Buffer
	if err := png.Encode(&buf, dst); err != nil {
		return nil, 0, 0, err
	}
	return buf.Bytes(), w, h, nil
}
