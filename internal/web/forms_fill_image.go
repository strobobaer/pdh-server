package web

// Ausfüllformulare D9b: Fotos und Unterschriftsbilder prüfen und bereinigen.
// Ein Foto wird vollständig gelesen und neu kodiert (JPEG oder PNG), bevor es gespeichert wird: so steht nie ein
// beschädigtes Bild oder fremder Inhalt (Metadaten, angehängte Daten) in der Datenbank, und die Größe ist begrenzt
// (Breite, Höhe und Pixelzahl) – ein kleines, hoch komprimiertes Bild mit riesiger Pixelzahl wird abgewiesen.

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
)

const (
	formPhotoMaxSide   = 12000    // Pixel je Seite
	formPhotoMaxPixels = 40000000 // 40 Megapixel
	formPhotoJPEGQ     = 88
	formSignMinInk     = 50 // so viele dunkle Pixel muss eine gezeichnete Unterschrift mindestens haben
)

var (
	errPhotoDims    = errors.New("foto: abmessungen")
	errPhotoDecode  = errors.New("foto: beschädigt")
	errPhotoTooBig  = errors.New("foto: zu groß")
	errSignTooEmpty = errors.New("unterschrift: leer")
)

// formImgSem begrenzt, wie viele große Bilder gleichzeitig im Speicher entpackt werden.
var formImgSem = make(chan struct{}, 2)

// formSanitizePhoto prüft ein Foto (JPEG oder PNG) und kodiert es neu. ct = erkannter Inhaltstyp.
func formSanitizePhoto(data []byte, ct string, maxBytes int) ([]byte, string, error) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, "", errPhotoDecode
	}
	if cfg.Width < 1 || cfg.Height < 1 || cfg.Width > formPhotoMaxSide || cfg.Height > formPhotoMaxSide ||
		int64(cfg.Width)*int64(cfg.Height) > formPhotoMaxPixels {
		return nil, "", errPhotoDims
	}
	formImgSem <- struct{}{}
	defer func() { <-formImgSem }()
	var img image.Image
	switch ct {
	case "image/jpeg":
		img, err = jpeg.Decode(bytes.NewReader(data))
	case "image/png":
		img, err = png.Decode(bytes.NewReader(data))
	default:
		return nil, "", errPhotoDecode
	}
	if err != nil {
		return nil, "", errPhotoDecode
	}
	var buf bytes.Buffer
	if ct == "image/jpeg" {
		out := formOrient(img, jpegOrientation(data))
		if err := jpeg.Encode(&buf, out, &jpeg.Options{Quality: formPhotoJPEGQ}); err != nil {
			return nil, "", errPhotoDecode
		}
	} else if err := png.Encode(&buf, img); err != nil {
		return nil, "", errPhotoDecode
	}
	if buf.Len() == 0 || buf.Len() > maxBytes {
		return nil, "", errPhotoTooBig
	}
	return buf.Bytes(), ct, nil
}

// jpegOrientation liest die Drehung (EXIF, Kennung 0x0112, 1–8) aus einem JPEG; 1 = keine Angabe oder unlesbar.
func jpegOrientation(b []byte) int {
	if len(b) < 4 || b[0] != 0xFF || b[1] != 0xD8 {
		return 1
	}
	i := 2
	for i+4 <= len(b) {
		if b[i] != 0xFF {
			return 1
		}
		m := b[i+1]
		if m == 0xFF { // Füllbyte
			i++
			continue
		}
		if m == 0xD8 || (m >= 0xD0 && m <= 0xD7) || m == 0x01 {
			i += 2
			continue
		}
		if m == 0xDA || m == 0xD9 { // Bilddaten beginnen: kein EXIF mehr
			return 1
		}
		n := int(binary.BigEndian.Uint16(b[i+2 : i+4]))
		if n < 2 || i+2+n > len(b) {
			return 1
		}
		if m == 0xE1 && n >= 16 && string(b[i+4:i+10]) == "Exif\x00\x00" {
			return exifOrientation(b[i+10 : i+2+n])
		}
		i += 2 + n
	}
	return 1
}

func exifOrientation(t []byte) int {
	if len(t) < 8 {
		return 1
	}
	var bo binary.ByteOrder
	switch string(t[:2]) {
	case "II":
		bo = binary.LittleEndian
	case "MM":
		bo = binary.BigEndian
	default:
		return 1
	}
	if bo.Uint16(t[2:4]) != 42 {
		return 1
	}
	off := int(bo.Uint32(t[4:8]))
	if off < 8 || off+2 > len(t) {
		return 1
	}
	n := int(bo.Uint16(t[off : off+2]))
	for k := 0; k < n; k++ {
		e := off + 2 + k*12
		if e+12 > len(t) {
			return 1
		}
		if bo.Uint16(t[e:e+2]) == 0x0112 && bo.Uint16(t[e+2:e+4]) == 3 {
			if v := int(bo.Uint16(t[e+8 : e+10])); v >= 1 && v <= 8 {
				return v
			}
			return 1
		}
	}
	return 1
}

// formOrient dreht und spiegelt ein Bild gemäß EXIF-Drehung (1–8) in ein RGBA-Bild; beim Neukodieren gehen die
// Metadaten verloren, das Bild soll aber so stehen, wie es auf dem Gerät zu sehen war.
func formOrient(src image.Image, o int) image.Image {
	if o <= 1 || o > 8 {
		return src
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	rgba := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(rgba, rgba.Bounds(), src, b.Min, draw.Src)
	dw, dh := w, h
	if o >= 5 {
		dw, dh = h, w
	}
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var nx, ny int
			switch o {
			case 2:
				nx, ny = w-1-x, y
			case 3:
				nx, ny = w-1-x, h-1-y
			case 4:
				nx, ny = x, h-1-y
			case 5:
				nx, ny = y, x
			case 6:
				nx, ny = h-1-y, x
			case 7:
				nx, ny = h-1-y, w-1-x
			default: // 8
				nx, ny = y, w-1-x
			}
			si := rgba.PixOffset(x, y)
			di := dst.PixOffset(nx, ny)
			copy(dst.Pix[di:di+4], rgba.Pix[si:si+4])
		}
	}
	return dst
}

// signatureInk zählt die dunklen Pixel eines Unterschriftsbilds (auf weißem Grund).
func signatureInk(img image.Image) int {
	b := img.Bounds()
	n := 0
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			c := color.GrayModel.Convert(img.At(x, y)).(color.Gray)
			if c.Y < 160 {
				n++
			}
		}
	}
	return n
}
