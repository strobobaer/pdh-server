package protocol

// Weitere Seitenarten eines Dokuments (Entwurf Dokumenten-Designer 5.1): Jede wird nach der ersten in ihrer Reihenfolge
// gezeichnet, beginnt ein neues Blatt und trägt Kopf, Fuß und Ränder ihres Masters. Läuft ihr Inhalt über, gelten auf den
// Folgeblättern dieselben. Vorlagen ohne More (alle früheren) werden wie bisher gezeichnet.

// PageSet: eine weitere Seitenart.
type PageSet struct {
	Margin     float64   `json:"margin"`
	HeaderH    float64   `json:"header_h"`
	FooterH    float64   `json:"footer_h"`
	HeadMargin float64   `json:"head_margin,omitempty"`
	FootMargin float64   `json:"foot_margin,omitempty"`
	DocHeaderH float64   `json:"doc_header_h,omitempty"`
	Header     []Element `json:"header"`
	Body       []Element `json:"body"`
	Footer     []Element `json:"footer"`
	// When: „Seite nur wenn“ – das genannte Feld oder die Tabelle hat Inhalt (wie Element.When).
	When string `json:"when,omitempty"`
}

// printed: die weiteren Seitenarten, deren Bedingung erfüllt ist.
func (r *renderer) printed(more []PageSet) []PageSet {
	var out []PageSet
	for _, ps := range more {
		if ps.When == "" || r.hasContent(ps.When) {
			out = append(out, ps)
		}
	}
	return out
}

// page: die Vorlage mit den Angaben der Seitenart ps.
func (t Template) page(ps PageSet) Template {
	t.Margin, t.HeaderH, t.FooterH = ps.Margin, ps.HeaderH, ps.FooterH
	t.HeadMargin, t.FootMargin, t.DocHeaderH = ps.HeadMargin, ps.FootMargin, ps.DocHeaderH
	t.Header, t.Body, t.Footer = ps.Header, ps.Body, ps.Footer
	return t
}

// PageSet: die Seitenart, die die Vorlage selbst beschreibt.
func (t Template) pageSet() PageSet {
	return PageSet{Margin: t.Margin, HeaderH: t.HeaderH, FooterH: t.FooterH, HeadMargin: t.HeadMargin, FootMargin: t.FootMargin,
		DocHeaderH: t.DocHeaderH, Header: t.Header, Body: t.Body, Footer: t.Footer}
}

// geometry: Ränder und Höhen aus der gerade gezeichneten Seitenart.
func (r *renderer) geometry() {
	if r.t.Margin <= 0 {
		r.t.Margin = 15
	}
	r.left, r.top, r.footerY = r.t.Margin, 12+r.t.HeaderH, r.pageH-7-r.t.FooterH
	r.bottom = r.footerY - 2
}

func (r *renderer) usePage(ps PageSet) {
	r.t = r.t.page(ps)
	r.geometry()
}
