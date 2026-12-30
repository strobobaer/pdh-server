package imaging

import (
	"bytes"
	"encoding/base64"
	"image/jpeg"
	"testing"
)

// Verlustbehaftetes WebP speichert Farben in eingeschränktem Umfang (16–235): Weiß bleibt trotzdem weiß, Schwarz schwarz.
func TestUprightWebPRange(t *testing.T) {
	data, err := base64.StdEncoding.DecodeString("UklGRjIAAABXRUJQVlA4ICYAAABwAgCdASogABAALk02m02hJCQkBABMS0gAB7KAAP789Pf/oAcAAA==")
	if err != nil {
		t.Fatal(err)
	}
	out, _, err := Upright(data, 100)
	if err != nil {
		t.Fatal(err)
	}
	img, err := jpeg.Decode(bytes.NewReader(out))
	if err != nil {
		t.Fatal(err)
	}
	if r, g, b, _ := img.At(4, 8).RGBA(); min(r, g, b)>>8 < 250 {
		t.Errorf("Weiß: %d %d %d", r>>8, g>>8, b>>8)
	}
	if r, g, b, _ := img.At(28, 8).RGBA(); max(r, g, b)>>8 > 5 {
		t.Errorf("Schwarz: %d %d %d", r>>8, g>>8, b>>8)
	}
}
