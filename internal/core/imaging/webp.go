package imaging

import (
	"bytes"
	"image"
)

// decode liest ein Bild wie image.Decode. Verlustbehaftetes WebP speichert Farben in eingeschränktem Umfang (Helligkeit 16–235),
// golang.org/x/image/webp reicht sie unverändert als vollen Umfang weiter; ohne Umrechnung würde Weiß grau und Schwarz blass.
func decode(data []byte) (image.Image, error) {
	img, format, err := image.Decode(bytes.NewReader(data))
	if err != nil || format != "webp" {
		return img, err
	}
	switch m := img.(type) {
	case *image.YCbCr:
		fullRange(m)
	case *image.NYCbCrA:
		fullRange(&m.YCbCr)
	}
	return img, nil
}

func fullRange(m *image.YCbCr) {
	var luma, chroma [256]uint8
	for i := range 256 {
		luma[i] = uint8(max(0, min(255, ((i-16)*255+109)/219)))
		chroma[i] = uint8(max(0, min(255, 128+(i-128)*255/224)))
	}
	for i, v := range m.Y {
		m.Y[i] = luma[v]
	}
	for i := range m.Cb {
		m.Cb[i], m.Cr[i] = chroma[m.Cb[i]], chroma[m.Cr[i]]
	}
}
