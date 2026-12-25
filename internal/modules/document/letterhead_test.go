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
