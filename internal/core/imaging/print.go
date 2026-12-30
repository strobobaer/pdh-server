package imaging

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
)

// ErrTooLarge: Das Bild bräuchte beim Dekodieren zu viel Speicher.
var ErrTooLarge = errors.New("Bild hat zu viele Pixel")

// decodeBudget: so viel Speicher darf ein dekodiertes Bild brauchen. A3 mit 300 dpi (3508 × 4961) passt in jedem Format, auch als
// progressives JPEG oder PNG mit 16 Bit je Farbe.
const decodeBudget = 300 << 20

// decodeCost schätzt den Speicher beim Dekodieren in Bytes.
func decodeCost(data []byte, cfg image.Config, format string) int {
	per := 4
	switch format {
	case "jpeg":
		per = 3
		if progressive(data) { // alle Koeffizienten stehen bis zum Ende im Speicher
			per = 15
		}
	case "webp":
		per = 8
	default:
		switch cfg.ColorModel {
		case color.RGBA64Model, color.NRGBA64Model:
			per = 8
		case color.Gray16Model:
			per = 2
		case color.GrayModel:
			per = 1
		}
		if format == "png" && len(data) > 28 && data[28] == 1 { // Interlace: jeder Durchgang ist ein eigenes Bild
			per *= 2
		}
	}
	return cfg.Width * cfg.Height * per
}

func progressive(b []byte) bool {
	for i := 2; i+4 <= len(b) && b[i] == 0xFF; {
		switch m := b[i+1]; m {
		case 0xC2:
			return true
		case 0xFF: // Füllbyte
			i++
			continue
		case 0xC0, 0xC1, 0xDA:
			return false
		}
		i += 2 + int(b[i+2])<<8 + int(b[i+3])
	}
	return false
}

// PrintReady: data ist schon ein aufrechtes JPEG in passender Größe und kann ohne Dekodieren in eine PDF.
func PrintReady(data []byte, maxEdge int) (size image.Point, ok bool) {
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || format != "jpeg" || max(cfg.Width, cfg.Height) > maxEdge || exifOrientation(data) != 1 {
		return size, false
	}
	if cfg.ColorModel != color.YCbCrModel && cfg.ColorModel != color.GrayModel {
		return size, false
	}
	return image.Pt(cfg.Width, cfg.Height), true
}

// Printable macht aus einem Bild ein JPEG für den Druck: aufrecht, Durchsichtiges auf Weiß, lange Seite höchstens maxEdge Pixel, höchstens
// maxBytes groß. Anders als Upright hält es außer dem dekodierten Bild und dem Ergebnis nichts Großes im Speicher.
func Printable(data []byte, maxEdge, maxBytes int) ([]byte, image.Point, error) {
	var none image.Point
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, none, ErrUnsupported
	}
	if cfg.Width < 1 || cfg.Height < 1 || cfg.Width > maxPixels/cfg.Height || decodeCost(data, cfg, format) > decodeBudget {
		return nil, none, ErrTooLarge
	}
	src, err := decode(data)
	if err != nil {
		return nil, none, ErrUnsupported
	}
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	if long := max(w, h); long > maxEdge {
		w, h = max(1, w*maxEdge/long), max(1, h*maxEdge/long)
	}
	flat := flatten(src, w, h)
	src = nil
	orient := 1
	if format == "jpeg" {
		orient = exifOrientation(data)
	}
	img := orientImage(flat, orient)
	for q := 90; ; q -= 15 {
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: q}); err != nil {
			return nil, none, err
		}
		if buf.Len() <= maxBytes {
			return buf.Bytes(), img.Bounds().Size(), nil
		}
		if q <= 45 {
			return nil, none, ErrTooLarge
		}
	}
}

// flatten legt src auf Weiß und verkleinert es auf w × h (nie größer als src): Jeder Punkt ist der Mittelwert der Fläche, die er
// bedeckt. Gelesen wird Zeile für Zeile.
func flatten(src image.Image, w, h int) *image.RGBA {
	b := src.Bounds()
	sw, sh := b.Dx(), b.Dy()
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	if w == sw && h == sh {
		draw.Draw(dst, dst.Bounds(), image.White, image.Point{}, draw.Src)
		draw.Draw(dst, dst.Bounds(), src, b.Min, draw.Over)
		return dst
	}
	// share: Zielpunkt des Quellpunkts i und wie viel von ihm dorthin (a) und zum nächsten (c) gehört; Summe je Zielpunkt = 1
	share := func(i, from, to int) (at int, a, c float32) {
		at = i * to / from
		c = float32(max(0, (i+1)*to-(at+1)*from)) / float32(from)
		return at, float32(to)/float32(from) - c, c
	}
	row := image.NewRGBA(image.Rect(0, 0, sw, 1))
	line, acc := make([]float32, (w+1)*3), make([]float32, (w+1)*3)
	for y := range sh {
		draw.Draw(row, row.Bounds(), image.White, image.Point{}, draw.Src)
		draw.Draw(row, row.Bounds(), src, image.Pt(b.Min.X, b.Min.Y+y), draw.Over)
		clear(line)
		for x := range sw {
			at, a, c := share(x, sw, w)
			for k := range 3 {
				v := float32(row.Pix[x*4+k])
				line[at*3+k] += v * a
				line[at*3+3+k] += v * c
			}
		}
		at, a, c := share(y, sh, h)
		for i, v := range line {
			acc[i] += v * a
		}
		if (y+1)*h < (at+1)*sh {
			continue
		}
		out := dst.Pix[at*dst.Stride:]
		for x := range w {
			for k := range 3 {
				out[x*4+k] = uint8(min(255, acc[x*3+k]+0.5))
			}
			out[x*4+3] = 255
		}
		for i, v := range line {
			acc[i] = v * c
		}
	}
	return dst
}
