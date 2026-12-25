package document

// Firmenweite Kopf- und Fußzeile (0.82.422): je Ausrichtung ein Firmendokument. Gestaltet werden nur Kopf und Fuß des
// Masters; es gilt immer die freigegebene Revision.

import (
	"context"
	"slices"
	"strconv"
	"time"

	"pdh/internal/modules/protocol"
)

const (
	KindLetterheadPortrait  Kind = "letterhead.portrait"
	KindLetterheadLandscape Kind = "letterhead.landscape"
	// ClassLetterhead: Klasse der firmenweiten Kopf- und Fußzeile.
	ClassLetterhead = "letterhead"
)

// LetterheadKinds in fester Reihenfolge (Hochformat, Querformat).
var LetterheadKinds = []Kind{KindLetterheadPortrait, KindLetterheadLandscape}

// LetterheadNote: Änderungsvermerk der mitgelieferten Revision 1.
const LetterheadNote = "Mitgeliefert (bisheriger eingebauter Firmenkopf)"

var letterheadElements = []string{protocol.ElText, protocol.ElField, protocol.ElImage, protocol.ElLine, protocol.ElBox, protocol.ElPageNumber, protocol.ElDate}

func init() {
	for k, v := range map[Kind]struct {
		label string
		f     Format
	}{
		KindLetterheadPortrait:  {"Firmenweiter Kopf und Fuß (Hochformat)", A4Portrait},
		KindLetterheadLandscape: {"Firmenweiter Kopf und Fuß (Querformat)", FormatA4Landscape},
	} {
		kinds[k] = KindInfo{Label: v.label, Formats: []Format{v.f}, Outputs: []string{"pdf"}, ReleaseRequired: true,
			Catalog: catalogOf(nil, map[string][]string{}), Elements: letterheadElements, Class: ClassLetterhead}
	}
}

// IsLetterhead: firmenweite Kopf- und Fußzeile?
func IsLetterhead(k Kind) bool { return slices.Contains(LetterheadKinds, k) }

// DefaultLetterhead: der Ausgangsstand – der bisher fest eingebaute Firmenkopf; quer auf die Breite 267 mm gezogen.
func DefaultLetterhead(k Kind) Definition {
	header, footer := protocol.Frame("{head_title}")
	format := A4Portrait
	if k == KindLetterheadLandscape {
		format = FormatA4Landscape
		const extra = 297 - 210 // um so viel ist die Seite breiter
		widen := func(els []protocol.Element) {
			for i := range els {
				switch {
				case els[i].W == 180 || (els[i].X == 0 && els[i].W == 130): // durchgehende Zeilen
					els[i].W += extra
				case els[i].X > 0 && els[i].Style.Align == "R": // rechtsbündige Angaben bekommen den Platz (lange Titel)
					els[i].W += extra
				case els[i].X > 0:
					els[i].X += extra
				}
			}
		}
		widen(header)
		widen(footer)
	}
	for i := range header {
		header[i].ID = "h" + strconv.Itoa(i+1)
	}
	for i := range footer {
		footer[i].ID = "f" + strconv.Itoa(i+1)
	}
	return Definition{Schema: 1, Format: format, Outputs: []string{"pdf"}, Header: HeaderSpec{Style: HeaderOff},
		Masters: []Master{{Key: standardMaster, Margin: 15, HeaderH: 29, FooterH: 9, Header: header, Footer: footer}},
		Pages:   []Page{{Master: standardMaster, Body: nz(nil)}}}
}

// Letterhead: Kopf und Fuß dieser Definition für den Zeichner.
func (d Definition) Letterhead() protocol.Letterhead {
	if len(d.Masters) == 0 {
		return protocol.Letterhead{}
	}
	m := d.Masters[0]
	return protocol.Letterhead{Margin: m.Margin, HeaderH: m.HeaderH, FooterH: m.FooterH, Width: d.Format.W - 2*m.Margin,
		Header: m.Header, Footer: m.Footer}
}

// EnsureLetterheadDocuments legt die beiden Firmendokumente mit freigegebener Revision 1 an, falls sie fehlen.
func EnsureLetterheadDocuments(ctx context.Context, s Store, today time.Time) error {
	for _, k := range LetterheadKinds {
		if err := ensureCompanyDoc(ctx, s, "document-ensure-letterhead", k, kinds[k].Label, LetterheadNote, today,
			func() (Definition, error) { return DefaultLetterhead(k), nil }); err != nil {
			return err
		}
	}
	return nil
}

// validateLetterhead: erlaubte Wahl je Dokument; beim Firmenkopf selbst nur Kopf und Fuß mit sinnvollen Maßen.
func validateLetterhead(k Kind, d Definition, add func(string, string, ...any)) {
	for path, mode := range map[string]string{"head_mode": d.HeadMode, "foot_mode": d.FootMode} {
		if mode != protocol.FrameCompany && mode != protocol.FrameOwn && mode != protocol.FrameNone {
			add(path, "Unbekannte Wahl für Kopf oder Fuß.")
		}
	}
	if !IsLetterhead(k) {
		return
	}
	if d.Header.Style != HeaderOff {
		add("doc_header.style", "Der Firmenkopf hat keinen Dokumentenkopf.")
	}
	if d.HeadMode != "" || d.FootMode != "" {
		add("head_mode", "Unbekannte Wahl für Kopf oder Fuß.")
	}
	if len(d.Masters) != 1 {
		add("masters", "Der Firmenkopf hat genau einen Kopf und einen Fuß.")
	}
	for _, m := range d.Masters {
		if m.Margin < 5 || m.Margin > 30 || m.HeaderH > 60 || m.FooterH > 30 {
			add("masters[0]", "Firmenkopf: Rand 5 bis 30 mm, Kopf höchstens 60 mm, Fuß höchstens 30 mm.")
		}
	}
	for _, pg := range d.Pages {
		if len(pg.Body) > 0 {
			add("pages", "Der Firmenkopf hat keinen Inhalt: Objekte gehören in Kopf oder Fuß.")
		}
	}
}
