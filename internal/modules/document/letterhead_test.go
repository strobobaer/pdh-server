package document

import (
	"bytes"
	"testing"
	"time"

	"github.com/go-pdf/fpdf"

	"pdh/internal/modules/protocol"
)

func lhTemplate() protocol.Template {
	header, footer := protocol.Frame("{head_title}")
	return protocol.Template{Name: "Test", Margin: 15, HeaderH: 29, FooterH: 9, Header: header, Footer: footer,
		Body: []protocol.Element{{Type: protocol.ElText, Text: "Inhalt", W: 180, H: 6}}}
}

func lhRender(t *testing.T, tpl protocol.Template) []byte {
	t.Helper()
	// Ohne feste Reihenfolge und Änderungszeit schreibt fpdf dasselbe Blatt jedes Mal anders.
	fpdf.SetDefaultCatalogSort(true)
	fpdf.SetDefaultModificationDate(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	d := protocol.Data{Fields: map[string]string{"head_title": "Titel", "company_line": "Beispiel GmbH", "legal_line": "Pflichtangaben"}}
	out, err := protocol.RenderWith(tpl, d, protocol.Stamp{Number: "FB-1"}, protocol.RenderOptions{CreationDate: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// Der Ausgangsstand druckt genau wie der bisher eingebaute Firmenkopf: das Update ändert kein Aussehen.
func TestDefaultLetterheadPrintsLikeBuiltinFrame(t *testing.T) {
	tpl := lhTemplate()
	lh := DefaultLetterhead(KindLetterheadPortrait).Letterhead()
	if !bytes.Equal(lhRender(t, tpl), lhRender(t, tpl.WithLetterhead(lh))) {
		t.Fatal("der Ausgangsstand druckt anders als der eingebaute Firmenkopf")
	}
}

// Ein geänderter Firmenkopf wirkt auf eine Vorlage von früher; „eigener“ und „ohne“ bleiben davon unberührt.
func TestLetterheadModes(t *testing.T) {
	lh := DefaultLetterhead(KindLetterheadPortrait).Letterhead()
	lh.Header = append(lh.Header, protocol.Element{ID: "neu", Type: protocol.ElText, Text: "Neuer Kopf", Y: 20, W: 80, H: 5})
	tpl := lhTemplate()
	if got := tpl.WithLetterhead(lh); len(got.Header) != len(lh.Header) || bytes.Equal(lhRender(t, tpl), lhRender(t, got)) {
		t.Fatal("der Firmenkopf gilt nicht für die Vorlage")
	}
	tpl.HeadMode, tpl.FootMode = protocol.FrameOwn, protocol.FrameOwn
	if got := tpl.WithLetterhead(lh); !bytes.Equal(lhRender(t, tpl), lhRender(t, got)) {
		t.Fatal("eigener Kopf wurde ersetzt")
	}
	tpl.HeadMode, tpl.FootMode = protocol.FrameNone, protocol.FrameNone
	if got := tpl.WithLetterhead(lh); len(got.Header) != 0 || len(got.Footer) != 0 || got.HeaderH != 0 || got.FooterH != 0 {
		t.Fatalf("ohne: Kopf %d, Fuß %d", len(got.Header), len(got.Footer))
	}
}

func TestDefaultLetterheadsValid(t *testing.T) {
	for k, width := range map[Kind]float64{KindLetterheadPortrait: 180, KindLetterheadLandscape: 267} {
		def := DefaultLetterhead(k)
		if p := Validate(k, def); len(p) > 0 {
			t.Errorf("%s: %v", k, p)
		}
		right := 0.0
		for _, m := range def.Masters {
			for _, e := range append(append([]protocol.Element{}, m.Header...), m.Footer...) {
				right = max(right, e.X+e.W)
			}
		}
		if right != width {
			t.Errorf("%s: rechter Rand %v, erwartet %v", k, right, width)
		}
	}
}

// Protokoll-Vorlagen, die vor 0.82.422 gespeichert wurden, kennen doc_header_h nicht: der Dokumentenkopf bleibt trotzdem.
func TestLetterheadKeepsDocHeaderOfOldTemplates(t *testing.T) {
	lh := DefaultLetterhead(KindLetterheadPortrait).Letterhead()
	for _, h := range []float64{24, 8} {
		for _, mode := range []string{protocol.FrameCompany, protocol.FrameNone} {
			tpl := lhTemplate()
			tpl.HeadMode = mode
			tpl.Header = append([]protocol.Element{{Type: protocol.ElDocHeader, W: 180, H: h}}, tpl.Header...)
			tpl.HeaderH += h + 2
			got := tpl.WithLetterhead(lh)
			want := h + 2
			if mode == protocol.FrameCompany {
				want += lh.HeaderH
			}
			if len(got.Header) == 0 || got.Header[0].Type != protocol.ElDocHeader || got.HeaderH != want {
				t.Errorf("Höhe %v, Wahl %q: Kopf %d Objekte, %v mm, erwartet Dokumentenkopf und %v mm", h, mode, len(got.Header), got.HeaderH, want)
			}
		}
	}
}

// Die Wahl einer Ableitung bleibt erhalten; ohne eigene Wahl gilt die der Firmenvorlage; gesperrte Master sperren sie mit.
func TestLetterheadModesInDerivations(t *testing.T) {
	base := DefaultLetterhead(KindLetterheadPortrait)
	base.FootMode = protocol.FrameNone
	def := clone(base)
	def.HeadMode, def.FootMode = protocol.FrameOwn, protocol.FrameCompany
	got := Resolve(base, Diff(base, def, Open{}), Open{})
	if got.HeadMode != protocol.FrameOwn || got.FootMode != protocol.FrameCompany {
		t.Errorf("Ableitung verliert die Wahl: Kopf %q, Fuß %q", got.HeadMode, got.FootMode)
	}
	if Diff(base, def, Open{}).Empty() {
		t.Error("die Abweichung gilt als leer")
	}
	if got := Resolve(base, Diff(base, base, Open{}), Open{}); got.FootMode != protocol.FrameNone {
		t.Errorf("ohne Abweichung gilt die Basis: %q", got.FootMode)
	}
	base.Locked = []string{LockMasters}
	def = clone(base)
	def.HeadMode = protocol.FrameOwn
	if len(CheckLocked(base, def, Open{})) == 0 {
		t.Error("gesperrte Master: geänderte Wahl wird nicht abgelehnt")
	}
	if got := Resolve(base, Diff(base, def, Open{}), Open{}); got.HeadMode != protocol.FrameCompany {
		t.Errorf("gesperrte Master: Wahl %q", got.HeadMode)
	}
}
