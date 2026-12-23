package web

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"pdh/internal/core/messenger"
)

// writeTestLogo legt ein durchsichtiges PNG an (Seitenverhältnis 2:1, so groß wie angegeben).
func writeTestLogo(t *testing.T, w, h int) string {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for x := 0; x < w/2; x++ {
		for y := 0; y < h; y++ {
			img.Set(x, y, color.NRGBA{R: 200, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "logo.png")
	if err := os.WriteFile(p, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func setTestBranding(t *testing.T, appFile string) {
	t.Helper()
	brandMu.Lock()
	old := brandCache
	brandCache = &Branding{AppName: "Test", appFile: appFile}
	brandMu.Unlock()
	t.Cleanup(func() { brandMu.Lock(); brandCache = old; brandMu.Unlock() })
}

func TestMsgrLogoJPEG(t *testing.T) {
	if msgrLogoJPEG("") != nil || msgrLogoJPEG(filepath.Join(t.TempDir(), "gibts-nicht.png")) != nil {
		t.Error("ohne Datei kein Bild")
	}
	junk := filepath.Join(t.TempDir(), "x.png")
	_ = os.WriteFile(junk, []byte("kein bild"), 0o644)
	if msgrLogoJPEG(junk) != nil {
		t.Error("kein Bild: nil")
	}
	// groß: wird auf 1280 Pixel verkleinert, immer JPEG, Durchsichtiges weiß
	out := msgrLogoJPEG(writeTestLogo(t, 3000, 1500))
	if out == nil {
		t.Fatal("Logo nicht umgewandelt")
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(out))
	if err != nil || cfg.Width != msgrLogoEdge || cfg.Height != msgrLogoEdge/2 {
		t.Fatalf("Größe: %+v %v", cfg, err)
	}
	im, _ := jpeg.Decode(bytes.NewReader(out))
	r, g, b, _ := im.At(cfg.Width-5, 5).RGBA() // rechte Hälfte war durchsichtig
	if r>>8 < 240 || g>>8 < 240 || b>>8 < 240 {
		t.Errorf("Durchsichtiges nicht weiß: %d %d %d", r>>8, g>>8, b>>8)
	}
	// klein: bleibt klein
	small := msgrLogoJPEG(writeTestLogo(t, 100, 50))
	if c, err := jpeg.DecodeConfig(bytes.NewReader(small)); err != nil || c.Width != 100 {
		t.Errorf("kleines Logo: %+v %v", c, err)
	}
}

func TestMsgrSendLogo(t *testing.T) {
	ctx := context.Background()
	h := &Handler{} // ohne Datenbank: Schalter gilt als an
	logo := writeTestLogo(t, 400, 200)

	// mit Logo: ein Bild an den Chat
	setTestBranding(t, logo)
	f := &messenger.Fake{}
	h.msgrSendLogo(ctx, f, "42")
	if p := f.PhotoList(); len(p) != 1 || p[0].To != "42" || p[0].Size == 0 {
		t.Fatalf("mit Logo: %+v", p)
	}

	// ohne Logo: kein Bild, kein Fehler
	setTestBranding(t, "")
	f = &messenger.Fake{}
	h.msgrSendLogo(ctx, f, "42")
	if len(f.PhotoList()) != 0 {
		t.Error("ohne Logo darf kein Bild gehen")
	}

	// Logo-Datei fehlt
	setTestBranding(t, filepath.Join(t.TempDir(), "weg.png"))
	h.msgrSendLogo(ctx, f, "42")
	if len(f.PhotoList()) != 0 {
		t.Error("fehlende Datei: kein Bild")
	}

	// Fehler beim Bild: still, nichts bleibt hängen
	setTestBranding(t, logo)
	f = &messenger.Fake{FailPhotoErr: errors.New("Telegram nicht erreichbar")}
	h.msgrSendLogo(ctx, f, "42")
	if len(f.PhotoList()) != 0 {
		t.Error("Fehler: kein Bild")
	}

	// Anbieter ohne Bildfunktion: nichts (kein Absturz)
	h.msgrSendLogo(ctx, textOnlyChannel{}, "42")
}

// textOnlyChannel kann nur Text (kein PhotoSender).
type textOnlyChannel struct{}

func (textOnlyChannel) Kind() string { return "x" }
func (textOnlyChannel) Me(context.Context) (messenger.BotInfo, error) {
	return messenger.BotInfo{}, nil
}
func (textOnlyChannel) Send(context.Context, string, string) (string, error) { return "1", nil }
func (textOnlyChannel) Updates(context.Context, int64, int) ([]messenger.Update, error) {
	return nil, nil
}
