package protocol

import (
	_ "embed"
	"fmt"
	"io"
	"sync"
	"sync/atomic"

	"github.com/go-pdf/fpdf"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/goitalic"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/sfnt"
)

// Schriften im PDF (0.82.480). Ohne Angabe gilt die eingebaute Schrift wie bisher. „inter“ und „roboto“ liefert das PDH
// mit (Lizenz OFL 1.1, fonts/OFL-*.txt; erzeugt mit scripts/schriften-pdf.py); weitere kommen über SetFontSource
// (Import im Design-Arbeitsplatz). In das PDF gelangen nur die benutzten Zeichen.

//go:embed fonts/inter-regular.ttf
var interRegular []byte

//go:embed fonts/inter-bold.ttf
var interBold []byte

//go:embed fonts/roboto-regular.ttf
var robotoRegular []byte

//go:embed fonts/roboto-bold.ttf
var robotoBold []byte

// BundledFonts: Schlüssel der mitgelieferten Schriften, die auf dem Bildschirm und im PDF gleich aussehen.
var BundledFonts = []string{"inter", "roboto"}

// FontSource liefert die Dateien einer importierten Schrift (geprüftes TrueType). bold darf fehlen.
type FontSource func(key string) (regular, bold []byte, ok bool)

var fontSource atomic.Pointer[FontSource]

// SetFontSource setzt die Quelle der importierten Schriften (nil = keine).
func SetFontSource(f FontSource) {
	if f == nil {
		fontSource.Store(nil)
		return
	}
	fontSource.Store(&f)
}

// face: eine Schrift für das PDF. Ohne eigenen Kursivschnitt wird schräg gestellt (skew), wie es der Browser auch tut.
type face struct {
	family                string
	regular, bold, italic []byte
	glyphs, boldGlyphs    *sfnt.Font
	skew                  bool
}

// cut: die Zeichen des normalen oder des fetten Schnitts. Ein Fettschnitt kann weniger Zeichen haben als der normale.
func (f *face) cut(bold bool) *sfnt.Font {
	if bold {
		return f.boldGlyphs
	}
	return f.glyphs
}

var goFace = sync.OnceValue(func() *face {
	return &face{family: font, regular: goregular.TTF, bold: gobold.TTF, italic: goitalic.TTF, glyphs: mustParse(goregular.TTF), boldGlyphs: mustParse(gobold.TTF)}
})

// Die mitgelieferten Schriften heißen im PDF anders als die Schrift, auf der sie beruhen. So kann eine Angabe „Inter“ oder
// „Roboto“ aus einer anderen Quelle nie versehentlich sie treffen.
var bundledFaces = map[string]func() *face{
	"inter": sync.OnceValue(func() *face {
		return &face{family: "pdh-inter", regular: interRegular, bold: interBold, glyphs: mustParse(interRegular), boldGlyphs: mustParse(interBold), skew: true}
	}),
	"roboto": sync.OnceValue(func() *face {
		return &face{family: "pdh-roboto", regular: robotoRegular, bold: robotoBold, glyphs: mustParse(robotoRegular), boldGlyphs: mustParse(robotoBold), skew: true}
	}),
}

// fallbackFace: daraus kommen Zeichen, die der gewählten Schrift fehlen (✓, ✗, →).
func fallbackFace() *face { return bundledFaces["inter"]() }

func mustParse(b []byte) *sfnt.Font {
	f, err := sfnt.Parse(b)
	if err != nil {
		panic(err)
	}
	return f
}

// loadFace: Schrift zu einem Schlüssel; Systemschriften und Unbekanntes fallen auf die eingebaute zurück.
func loadFace(key string) *face {
	if f, ok := bundledFaces[key]; ok {
		return f()
	}
	if src := fontSource.Load(); src != nil && key != "" {
		if reg, bold, ok := (*src)(key); ok {
			if len(bold) == 0 {
				bold = reg
			}
			g, err := sfnt.Parse(reg)
			gb, errB := sfnt.Parse(bold)
			if err == nil && errB == nil {
				return &face{family: "pdh-" + key, regular: reg, bold: bold, glyphs: g, boldGlyphs: gb, skew: true}
			}
		}
	}
	return goFace()
}

// useFace wählt die Schrift für das Folgende und lädt sie beim ersten Gebrauch.
func (r *renderer) useFace(key string) *face {
	f := r.faces[key]
	if f == nil {
		f = loadFace(key)
		if f.family != font {
			r.pdf.add(f)
		}
		if r.faces == nil {
			r.faces = map[string]*face{}
		}
		r.faces[key] = f
	}
	return f
}

// setFont: Schrift, Schnitt ("" / "B" / "I") und Größe.
func (r *renderer) setFont(key, mode string, size float64) {
	f := r.useFace(key)
	r.slant = mode == "I" && f.skew
	r.pdf.SetFont(f.family, mode, size)
}

// ProbeFont druckt mit der Schrift eine Probeseite. Eine Schrift, an der der PDF-Teil scheitert, wird so vor dem Speichern erkannt.
func ProbeFont(regular, bold []byte) (err error) {
	defer func() {
		if e := recover(); e != nil {
			err = fmt.Errorf("schrift im ausdruck: %v", e)
		}
	}()
	if len(bold) == 0 {
		bold = regular
	}
	g, err := sfnt.Parse(regular)
	if err != nil {
		return err
	}
	gb, err := sfnt.Parse(bold)
	if err != nil {
		return err
	}
	r := &renderer{pdf: NewTextPDF(fpdf.New("P", "mm", "A4", ""))}
	pdf := r.pdf
	pdf.add(&face{family: "probe", regular: regular, bold: bold, glyphs: g, boldGlyphs: gb})
	pdf.AddPage()
	for _, mode := range []string{"", "B", "I"} {
		pdf.SetFont("probe", mode, 12)
		text := r.clean("Größe ÄÖÜ äöüß 0123456789 ğış ășț абв ѓќ € ✓")
		if w := pdf.GetStringWidth(text); w <= 0 || w > 2000 {
			return fmt.Errorf("schrift im ausdruck: Breite %v", w)
		}
		pdf.CellFormat(100, 8, text, "", 1, "L", false, 0, "")
	}
	return pdf.Output(io.Discard)
}
