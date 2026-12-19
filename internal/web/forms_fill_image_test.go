package web

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func testJPEG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{R: uint8(x * 5), G: uint8(y * 5), B: 90, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, nil); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// withOrientation fügt einen EXIF-Block (Drehung o) direkt hinter den JPEG-Anfang ein.
func withOrientation(b []byte, o uint16) []byte {
	tiff := []byte{'M', 'M', 0, 42, 0, 0, 0, 8, 0, 1, 0x01, 0x12, 0, 3, 0, 0, 0, 1, 0, 0, 0, 0, 0, 0, 0, 0}
	binary.BigEndian.PutUint16(tiff[18:20], o)
	body := append([]byte("Exif\x00\x00"), tiff...)
	seg := []byte{0xFF, 0xE1, 0, 0}
	binary.BigEndian.PutUint16(seg[2:4], uint16(len(body)+2))
	seg = append(seg, body...)
	out := append([]byte{}, b[:2]...)
	out = append(out, seg...)
	return append(out, b[2:]...)
}

func TestFormSanitizePhoto(t *testing.T) {
	// gutes Foto: neu kodiert, lesbar
	out, ct, err := formSanitizePhoto(context.Background(), testJPEG(t, 40, 30), "image/jpeg", 1<<20)
	if err != nil || ct != "image/jpeg" {
		t.Fatalf("gutes Foto: %v %s", err, ct)
	}
	if _, err := jpeg.Decode(bytes.NewReader(out)); err != nil {
		t.Errorf("Ergebnis nicht lesbar: %v", err)
	}
	// beschädigt: Kopf in Ordnung, Daten abgeschnitten
	j := testJPEG(t, 200, 200)
	if _, _, err := formSanitizePhoto(context.Background(), j[:len(j)/3], "image/jpeg", 1<<20); !errors.Is(err, errPhotoDecode) {
		t.Errorf("beschädigtes Foto: %v", err)
	}
	// zu breit (Pixel je Seite)
	var buf bytes.Buffer
	_ = png.Encode(&buf, image.NewGray(image.Rect(0, 0, formPhotoMaxSide+1, 1)))
	if _, _, err := formSanitizePhoto(context.Background(), buf.Bytes(), "image/png", 1<<20); !errors.Is(err, errPhotoDims) {
		t.Errorf("zu breit: %v", err)
	}
	// zu viele Pixel insgesamt (je Seite erlaubt)
	buf.Reset()
	_ = png.Encode(&buf, image.NewGray(image.Rect(0, 0, 6000, 5000)))
	if _, _, err := formSanitizePhoto(context.Background(), buf.Bytes(), "image/png", 1<<20); !errors.Is(err, errPhotoDims) {
		t.Errorf("zu viele Pixel: %v", err)
	}
}

func TestFormSanitizePhotoOrientation(t *testing.T) {
	src := withOrientation(testJPEG(t, 40, 30), 6)
	if got := jpegOrientation(src); got != 6 {
		t.Fatalf("Drehung gelesen = %d", got)
	}
	out, _, err := formSanitizePhoto(context.Background(), src, "image/jpeg", 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	cfg, _, _ := image.DecodeConfig(bytes.NewReader(out))
	if cfg.Width != 30 || cfg.Height != 40 {
		t.Errorf("gedrehtes Foto %dx%d, erwartet 30x40", cfg.Width, cfg.Height)
	}
}

func TestFlattenSignatureEmpty(t *testing.T) {
	var buf bytes.Buffer
	_ = png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 200, 80)))
	if _, err := flattenSignature(buf.Bytes()); !errors.Is(err, errSignTooEmpty) {
		t.Errorf("leere Unterschrift: %v", err)
	}
	img := image.NewRGBA(image.Rect(0, 0, 200, 80))
	for x := 10; x < 190; x++ {
		img.Set(x, 40, color.Black)
		img.Set(x, 41, color.Black)
	}
	buf.Reset()
	_ = png.Encode(&buf, img)
	if _, err := flattenSignature(buf.Bytes()); err != nil {
		t.Errorf("gezeichnete Unterschrift: %v", err)
	}
}

// Die Bedingungen im Browser werten wie der Server aus (Dezimalkomma, Feldart, Mehrfachauswahl ≠ Ja/Nein).
func TestFormFillJSConditions(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node fehlt")
	}
	js, _ := filepath.Abs(filepath.Join("..", "..", "web", "static", "ui", "pdh-formfill.js"))
	script := `
const m = require(process.argv[1]);
const eq = (a, b, what) => { if (JSON.stringify(a) !== JSON.stringify(b)) { console.error(what, JSON.stringify(a), '!=', JSON.stringify(b)); process.exit(1); } };
eq(m.answerValues('in.number', [{value: '1,5'}]), ['1.5'], 'Dezimalkomma');
eq(m.answerValues('in.number', [{value: ' 12.50 '}]), ['12.5'], 'Zahl kürzen');
eq(m.answerValues('in.number', [{value: 'abc'}]), [], 'keine Zahl');
eq(m.answerValues('in.choice', [{checked: true, value: '1'}, {checked: true, value: 'Rot'}]), ['1', 'Rot'], 'Mehrfachauswahl bleibt Text');
eq(m.answerValues('in.check', [{checked: true, value: '1'}]), ['true'], 'Haken');
eq(m.answerValues('in.check', [{checked: false, value: '1'}]), [], 'Haken aus');
eq(m.answerValues('in.photo', [{value: 'x'}]), [], 'Foto');
eq(m.condition(m.answerValues('in.number', [{value: '1,5'}]), 'eq', '1.5'), true, 'eq 1,5');
eq(m.condition(m.answerValues('in.choice', [{checked: true, value: '1'}]), 'eq', 'true'), false, 'Auswahl 1 ist nicht Ja');
// bestehende eq-Bedingung auf einen Halbwert: Browser und Server (Soll im Datensatz) entscheiden gleich
eq(m.condition(m.answerValues('in.number', [{value: '0.00048828125'}]), 'eq', '0.0004882813'), true, 'eq Halbwert');
// Unterschrift: Änderung nach dem Klick verwirft, nur bestätigter Stand mit passender Änderungszahl wird gesendet
eq(m.signDecision({clickRev: 3, rev: 4, saveOk: true, snap: 4, photos: false}), 'changed', 'Klick, Feld geändert');
eq(m.signDecision({clickRev: 3, rev: 3, saveOk: false, snap: 3, photos: false}), 'hold', 'Speichern fehlgeschlagen');
eq(m.signDecision({clickRev: 3, rev: 3, saveOk: true, snap: 3, photos: true}), 'photos', 'Fotos offen');
eq(m.signDecision({clickRev: 3, rev: 3, saveOk: true, snap: 3, photos: false}), 'ok', 'alles gespeichert');
// gemeinsamer Datensatz mit dem Server (internal/modules/document/testdata)
const cases = JSON.parse(require('fs').readFileSync(process.argv[2], 'utf8'));
for (const c of cases) {
  let items;
  if (c.type === 'in.choice' || c.type === 'in.check') items = c.raw.map(v => ({checked: true, value: v}));
  else items = c.raw.map(v => ({value: v, multiline: !!c.multiline}));
  eq(m.answerValues(c.type, items), c.out || [], c.name);
}
`
	data, _ := filepath.Abs(filepath.Join("..", "modules", "document", "testdata", "fill_norm.json"))
	cmd := exec.Command(node, "-e", script, js, data)
	cmd.Env = append(os.Environ(), "NODE_NO_WARNINGS=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
}
