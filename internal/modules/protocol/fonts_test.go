package protocol

import (
	"bytes"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/go-pdf/fpdf"
	"golang.org/x/image/font/sfnt"
)

const fontProbe = "äöüÄÖÜß ğĞıİşŞçÇöü ășțâîĂȘȚÂÎ ѓѕјљњќџЃЅЈЉЊЌЏабвгдежзијклмноп € ° ² – „“ • ≤ ≥"

// Beide mitgelieferten Schriften decken Deutsch, Türkisch, Rumänisch und Mazedonisch ab – normal und fett.
func TestBundledFontsCoverLanguages(t *testing.T) {
	for _, k := range BundledFonts {
		f := loadFace(k)
		if f.family != "pdh-"+k {
			t.Fatalf("%s wird nicht mitgeliefert", k)
		}
		for name, data := range map[string][]byte{"normal": f.regular, "fett": f.bold} {
			g, err := sfnt.Parse(data)
			if err != nil {
				t.Fatal(k, name, err)
			}
			for _, r := range fontProbe {
				if !hasGlyph(g, r) {
					t.Errorf("%s %s: %q fehlt", k, name, r)
				}
			}
		}
		if len(f.regular)+len(f.bold) > 200<<10 {
			t.Errorf("%s ist zu groß: %d Byte", k, len(f.regular)+len(f.bold))
		}
	}
}

func testRenderer(key, mode string) *renderer {
	r := &renderer{pdf: NewTextPDF(fpdf.New("P", "mm", "A4", ""))}
	r.pdf.add(goFace())
	r.pdf.AddPage()
	r.setFont(key, mode, 10)
	return r
}

// Ein Haken bleibt ein Haken, ein Kreuz ein Kreuz; nur was keine Schrift hat, wird „?“.
func TestCleanKeepsMarks(t *testing.T) {
	for _, key := range []string{"", "inter", "roboto"} {
		for _, mode := range []string{"", "B", "I"} {
			r := testRenderer(key, mode)
			for in, want := range map[string]string{
				"Mașină ȘȚ → \U0001F600": "Mașină ȘȚ → ?", "✓ ✗ ✔ ✘": "✓ ✗ ✓ ✗", "☑☐☒": "[✓][ ][✗]", "⌀ 5\tm\r\nx": "Ø 5 m\nx",
			} {
				if got := r.clean(in); got != want {
					t.Errorf("%q %q: %q statt %q", key, mode, got, want)
				}
			}
		}
	}
	if got := PrintableText("ok ✔ ☐"); got != "ok ✓ [ ]" {
		t.Errorf("%q", got)
	}
}

// Fehlende Zeichen kommen aus der Ersatzschrift und werden in ihr gemessen; der Platzhalter der Seitenzahl bleibt zusammen.
func TestFallbackRunsAndWidth(t *testing.T) {
	r := testRenderer("roboto", "B")
	p := r.pdf
	rs := p.runs("ab ✓✗ c {nb}")
	if len(rs) != 3 || rs[0].text != "ab " || rs[1] != (textRun{"✓✗", true}) || rs[2].text != " c {nb}" {
		t.Fatalf("%+v", rs)
	}
	if p.runs("Größe {nb} °C") != nil {
		t.Error("Text ohne fehlende Zeichen wird zerlegt")
	}
	p.GetStringWidth("✓") // lädt die Ersatzschrift
	sum := p.Fpdf.GetStringWidth("ab ") + p.Fpdf.GetStringWidth(" c {nb}")
	p.Fpdf.SetFont("pdh-inter", "B", 10)
	marks := p.Fpdf.GetStringWidth("✓✗")
	p.SetFont("pdh-roboto", "B", 10)
	if w := p.GetStringWidth("ab ✓✗ c {nb}"); marks <= 0 || math.Abs(w-sum-marks) > 1e-6 {
		t.Errorf("Breite %v statt %v", w, sum+marks)
	}
	// Schreibmarke wie bei einer gewöhnlichen Zelle, die gewählte Schrift gilt weiter
	for ln := 0; ln < 3; ln++ {
		p.SetXY(20, 30)
		p.CellFormat(40, 6, "ab c", "1", ln, "R", false, 0, "")
		x, y := p.GetXY()
		p.SetXY(20, 30)
		p.CellFormat(40, 6, "ab ✓ c", "1", ln, "R", false, 0, "")
		if gx, gy := p.GetXY(); math.Abs(gx-x) > 1e-6 || math.Abs(gy-y) > 1e-6 {
			t.Errorf("ln %d: %v/%v statt %v/%v", ln, gx, gy, x, y)
		}
	}
	if w := p.Fpdf.GetStringWidth("ab  c {nb}"); math.Abs(w-sum) > 1e-6 || p.Error() != nil {
		t.Errorf("Schrift nach der Ersatzschrift: %v statt %v, %v", w, sum, p.Error())
	}
}

// Hat nur der normale Schnitt ein Zeichen, kommt es im Fettdruck aus der Ersatzschrift statt zu verschwinden.
func TestBoldCutMissingGlyph(t *testing.T) {
	defer SetFontSource(nil)
	SetFontSource(func(string) ([]byte, []byte, bool) { return interRegular, robotoBold, true })
	if testRenderer("f-probe", "").pdf.runs("a → b") != nil {
		t.Error("normaler Schnitt: unnötig ersetzt")
	}
	if rs := testRenderer("f-probe", "B").pdf.runs("a → b"); len(rs) != 3 || !rs[1].fallback {
		t.Errorf("Fettschnitt: %+v", rs)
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
	if strings.Contains(string(base), "pdh-inter") {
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
