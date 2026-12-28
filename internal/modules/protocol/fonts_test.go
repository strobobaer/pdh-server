package protocol

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"golang.org/x/image/font/sfnt"
)

const fontProbe = "äöüÄÖÜß ğĞıİşŞçÇöü ășțâîĂȘȚÂÎ ѓѕјљњќџЃЅЈЉЊЌЏабвгдежзијклмноп € ° ² – „“ • ≤ ≥"

// Beide mitgelieferten Schriften decken Deutsch, Türkisch, Rumänisch und Mazedonisch ab – normal und fett.
func TestBundledFontsCoverLanguages(t *testing.T) {
	for _, k := range BundledFonts {
		f := loadFace(k)
		if f.family != k {
			t.Fatalf("%s wird nicht mitgeliefert", k)
		}
		for name, data := range map[string][]byte{"normal": f.regular, "fett": f.bold} {
			g, err := sfnt.Parse(data)
			if err != nil {
				t.Fatal(k, name, err)
			}
			if got := cleanFor(g, fontProbe); got != fontProbe {
				t.Errorf("%s %s: %q", k, name, got)
			}
		}
		if len(f.regular)+len(f.bold) > 200<<10 {
			t.Errorf("%s ist zu groß: %d Byte", k, len(f.regular)+len(f.bold))
		}
	}
}

// Fehlt einer Schrift ein Zeichen, steht ein ähnliches da, sonst „?“. Rumänisch kann die eingebaute Schrift selbst.
func TestCleanFallback(t *testing.T) {
	if got := clean("Mașină țeavă ȘȚ → \U0001F600"); got != "Mașină țeavă ȘȚ → ?" {
		t.Errorf("%q", got)
	}
	if got := cleanFor(loadFace("roboto").glyphs, "a → b"); got != "a > b" {
		t.Errorf("%q", got)
	}
}

func fontPDF(t *testing.T, st Style) []byte {
	t.Helper()
	b, err := RenderWith(Template{Body: []Element{{Type: ElText, W: 100, H: 8, Text: fontProbe, Style: st}}},
		Data{}, Stamp{Number: "P-1"}, RenderOptions{CreationDate: time.Unix(0, 0)})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// sameSize: Änderungszeit und Kennungen im PDF wechseln, die Länge nicht (eine andere Schrift ändert sie deutlich).
func sameSize(a, b []byte) bool { return max(len(a), len(b))-min(len(a), len(b)) < 64 }

// Style.Font wirkt im PDF; ohne Angabe und bei Systemschriften bleibt die Ausgabe wie bisher.
func TestRenderUsesStyleFont(t *testing.T) {
	base := fontPDF(t, Style{})
	if !sameSize(base, fontPDF(t, Style{Font: "verdana"})) || !sameSize(base, fontPDF(t, Style{Font: "gibtsnicht"})) {
		t.Error("Systemschrift oder unbekannte Schrift verändert das PDF")
	}
	for _, k := range BundledFonts {
		for _, st := range []Style{{Font: k}, {Font: k, Bold: true}, {Font: k, Italic: true}} {
			if b := fontPDF(t, st); !bytes.Contains(b, []byte(k)) || len(b) > 300<<10 {
				t.Errorf("%+v: Schrift nicht eingebettet oder PDF zu groß (%d)", st, len(b))
			}
		}
	}
	if strings.Contains(string(base), "inter") {
		t.Error("unbenutzte Schrift eingebettet")
	}
}

// Importierte Schriften kommen aus der Quelle; ohne eigenen Fettschnitt gilt die normale Datei.
func TestFontSource(t *testing.T) {
	defer SetFontSource(nil)
	SetFontSource(func(key string) ([]byte, []byte, bool) { return robotoRegular, nil, key == "f-probe" })
	if !bytes.Contains(fontPDF(t, Style{Font: "f-probe", Bold: true}), []byte("f-probe")) {
		t.Error("importierte Schrift nicht benutzt")
	}
	SetFontSource(func(string) ([]byte, []byte, bool) { return []byte("kaputt"), nil, true })
	if !sameSize(fontPDF(t, Style{}), fontPDF(t, Style{Font: "f-probe"})) {
		t.Error("kaputte Schrift fällt nicht zurück")
	}
}
