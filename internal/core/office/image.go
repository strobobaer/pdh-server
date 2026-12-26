package office

import (
	"bytes"
	"image"
	"image/png"
	"os"

	_ "golang.org/x/image/webp" // WebP-Fotos sind erlaubt; Word und Excel bekommen sie als PNG
)

const (
	maxImageBytes  = 20 << 20
	maxConvertArea = 50_000_000 // Pixel: größere Bilder werden nicht zum Wandeln entpackt
)

func imagePixels(data []byte) (w, h int) {
	c, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return 0, 0
	}
	return c.Width, c.Height
}

// LoadImage liest eine Bilddatei und passt sie in den Rahmen (mm) ein. nil = fehlt oder nicht lesbar.
func LoadImage(path string, maxW, maxH float64) *Image {
	if path == "" || maxW <= 0 || maxH <= 0 {
		return nil
	}
	info, err := os.Stat(path)
	if err != nil || info.IsDir() || info.Size() > maxImageBytes {
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	c, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || c.Width <= 0 || c.Height <= 0 {
		return nil
	}
	if format != "png" && format != "jpeg" && format != "gif" { // kennen Word und Excel nicht
		if c.Width > maxConvertArea/c.Height {
			return nil
		}
		img, _, err := image.Decode(bytes.NewReader(data))
		if err != nil {
			return nil
		}
		var out bytes.Buffer
		if err := png.Encode(&out, img); err != nil {
			return nil
		}
		data, format = out.Bytes(), "png"
	}
	w, h := float64(c.Width)*maxH/float64(c.Height), maxH
	if w > maxW {
		w, h = maxW, float64(c.Height)*maxW/float64(c.Width)
	}
	return &Image{Data: data, Ext: format, W: w, H: h}
}
