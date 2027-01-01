package document

// Von der Definition zur Vorlage des Zeichners: welche Seitenarten gedruckt werden und mit welchem Master.

import (
	"errors"
	"slices"

	"pdh/internal/modules/protocol"
)

// ProtocolTemplate liefert die Vorlage für den Protokoll-Zeichner: die erste Seite mit ihrem Master. Weitere Seiten
// folgen nur mit AllPages; Ausfüllformulare drucken immer alle Seiten, auf denen etwas steht (sonst fehlten im PDF die
// Antworten der Felder ab Seite 2).
func (d Definition) ProtocolTemplate(key string, k protocol.Kind, name string) (protocol.Template, error) {
	if len(d.Masters) == 0 || len(d.Pages) == 0 {
		return protocol.Template{}, errors.New("die Definition hat keinen Master oder keine Seite")
	}
	t := d.pageTemplate(d.Pages[0])
	t.Key, t.Kind, t.Name = key, k, name
	t.HeadMode, t.FootMode, t.Landscape = d.HeadMode, d.FootMode, d.Format.Orientation == "L"
	fill := Kind(k) == KindFormFill
	sessions := func() {
		if d.Sessions && k == protocol.KindMaintenance {
			placeSessions(&t, d.width())
		}
	}
	if !d.AllPages && !fill {
		sessions()
		return t, nil
	}
	for _, pg := range d.Pages[1:] {
		if fill && !d.AllPages && len(pg.Body) == 0 {
			continue
		}
		p := d.pageTemplate(pg)
		when := pg.When
		if fill { // Ausfüllformulare drucken immer alle Seiten (sonst fehlten Antworten)
			when = ""
		}
		t.More = append(t.More, protocol.PageSet{When: when, Margin: p.Margin, HeaderH: p.HeaderH, FooterH: p.FooterH, DocHeaderH: p.DocHeaderH,
			Header: p.Header, Body: p.Body, Footer: p.Footer})
	}
	sessions()
	return t, nil
}

// width: Seitenbreite in Millimetern; ohne Angabe A4 hoch.
func (d Definition) width() float64 {
	if d.Format.W <= 0 {
		return A4Portrait.W
	}
	return d.Format.W
}

// pageTemplate: Ränder, Kopf, Inhalt und Fuß einer Seitenart samt Dokumentenkopf.
func (d Definition) pageTemplate(pg Page) protocol.Template {
	m := d.Masters[0]
	for _, mm := range d.Masters {
		if mm.Key == pg.Master {
			m = mm
		}
	}
	header, headerH, docH := m.Header, m.HeaderH, 0.0
	if h, ok := docHeaderHeight[d.Header.Style]; ok {
		// Dokumentenkopf: eigener Block ganz oben, der bisherige Kopf rückt darunter.
		style := protocol.Style{}
		if d.Header.Style == HeaderCompact {
			style.Align = "compact"
		}
		header = []protocol.Element{{Type: protocol.ElDocHeader, X: 0, Y: 0, W: d.width() - 2*m.Margin, H: h, Style: style}}
		for _, e := range m.Header {
			e.Y += h + 2
			header = append(header, e)
		}
		headerH += h + 2
		docH = h
	}
	return protocol.Template{Margin: m.Margin, HeaderH: headerH, FooterH: m.FooterH,
		Header: header, Body: repeatBody(pg.Body), Footer: m.Footer, DocHeaderH: docH}
}

// repeatBody: der Zeichner kennt den Katalog nicht; die Spalten der Quelle eines Wiederholbereichs stehen deshalb in
// seinen Columns. So zeigt ein leeres Feld einer Zeile nichts statt der gleichnamigen Angabe des Dokuments.
func repeatBody(body []protocol.Element) []protocol.Element {
	if !slices.ContainsFunc(body, func(e protocol.Element) bool { return e.Type == protocol.ElRepeat }) {
		return body
	}
	out := slices.Clone(body)
	for i, e := range out {
		if e.Type != protocol.ElRepeat {
			continue
		}
		out[i].Columns = nil
		for _, c := range SourceColumns(e.Source) {
			out[i].Columns = append(out[i].Columns, protocol.Column{Key: c})
		}
	}
	return out
}

// PagesChoice: wirkt „Alle Seiten drucken“ bei dieser Art? Nur Protokolle und Scheine: Ausfüllformulare drucken ohnehin alle
// Seiten, Firmenkopf, Schichtplan, Mails, Folien und Etiketten drucken keine weiteren Seitenarten.
func PagesChoice(k Kind) bool {
	info, ok := kinds[k]
	return ok && k != KindFormFill && !IsLetterhead(k) && (info.Protocol != "" || info.Builtin != nil)
}
