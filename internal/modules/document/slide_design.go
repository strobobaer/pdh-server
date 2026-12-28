package document

import (
	"context"
	"errors"
	"slices"

	"pdh/internal/modules/protocol"
)

// Profil Folie des gemeinsamen Designers (Paket 1, 0.82.344): Vorlagen einer neuen Folie, Umwandlung der Folienart „Text“,
// Kopie samt Bild-Assets. Die Folie ist 16:9 (320 × 180 als Bezugsgröße); Schriftgrößen stehen in Punkt.

// SlideTemplate: eine Vorlage für eine neue Folie.
type SlideTemplate struct{ Key, Label string }

// SlideTemplates: die Vorlagen im Dialog „Neue Folie“ (die erste ist die leere Folie mit Titel).
var SlideTemplates = []SlideTemplate{
	{"blank", "Leere Folie"},
	{"title", "Titel"},
	{"title_image", "Titel und Bild"},
	{"two_columns", "Zwei Spalten"},
	// Paket 2: Vorlagen mit Daten-Objekten (die Daten stellt der Anwender an den Objekten ein; Anlagen und Abteilungen leer = alle)
	{"faults_tickets", "Störungen und Tickets"},
	{"stats_pair", "Statistik Störungen und Tickets"},
	{"plan_tasks", "Schichtplan und Aufgaben"},
	{"board", "Betriebstafel mit Uhr"},
	{"info_qr", "Information mit QR-Code"},
}

// ValidSlideTemplate: gibt es die Vorlage?
func ValidSlideTemplate(key string) bool {
	return slices.ContainsFunc(SlideTemplates, func(t SlideTemplate) bool { return t.Key == key })
}

// Standardfarben neuer Folien: heller Text auf dunklem Grund wie die Textfolie (Nutzdaten, keine Farben der Oberfläche).
const (
	slideDefaultBg = "#000000"
	slideDefaultFg = "#d0d0d0"
)

func slideBase(bg, fg, font string) Definition {
	f := SlideFormat169
	return Definition{
		Schema: 1, Format: f, Outputs: []string{"screen"}, Header: HeaderSpec{Style: HeaderOff},
		Masters: []Master{{Key: standardMaster, Margin: 0, Header: []protocol.Element{}, Footer: []protocol.Element{}, Bg: bg, Fg: fg, Font: font}},
		Pages:   []Page{{Master: standardMaster, Body: []protocol.Element{}}},
	}
}

// SlideTemplateDefinition baut die Vorlage; title ist der Name der Folie und wird zur Überschrift.
func SlideTemplateDefinition(key, title string) Definition {
	if key == "" || key == "blank" {
		d := SlideFreeDefinition(title)
		d.Masters[0].Bg, d.Masters[0].Fg, d.Masters[0].Font = slideDefaultBg, slideDefaultFg, "system"
		return d
	}
	if title == "" {
		title = "Titel"
	}
	d := slideBase(slideDefaultBg, slideDefaultFg, "system")
	head := func(y, h float64, align string) protocol.Element {
		return protocol.Element{Type: protocol.ElText, ID: "titel", Name: "Titel", X: 16, Y: y, W: 288, H: h,
			Runs:  []protocol.Run{{Text: title, Para: "p", Bold: true}},
			Style: protocol.Style{Size: 36, Align: align, VAlign: "middle", Fg: "#ffffff"}}
	}
	list := func(id, name string, x, w float64) protocol.Element {
		return protocol.Element{Type: protocol.ElText, ID: id, Name: name, X: x, Y: 54, W: w, H: 112,
			Runs: []protocol.Run{
				{Text: "Erster Punkt", Para: "li"}, {Text: "Zweiter Punkt", Para: "li"}, {Text: "Dritter Punkt", Para: "li"},
			},
			Style: protocol.Style{Size: 20, LineH: 1.3}}
	}
	liveObj := func(id, name string, x, y, w, h float64, l protocol.Live) protocol.Element {
		return protocol.Element{Type: protocol.ElLive, ID: id, Name: name, X: x, Y: y, W: w, H: h, Live: &l}
	}
	switch key {
	case "faults_tickets":
		d.Pages[0].Body = []protocol.Element{
			head(6, 26, "L"),
			liveObj("vorgaenge", "Störungen und Tickets", 8, 36, 304, 136, protocol.Live{Kind: "vorgaenge", ShowFaults: true, ShowTickets: true}),
		}
	case "stats_pair":
		d.Pages[0].Body = []protocol.Element{
			head(6, 26, "L"),
			liveObj("stoerungen", "Statistik Störungen", 8, 36, 150, 136, protocol.Live{Kind: "stats_faults", StatsDays: 7}),
			liveObj("tickets", "Statistik Tickets", 162, 36, 150, 136, protocol.Live{Kind: "stats_tickets", StatsDays: 7}),
		}
	case "plan_tasks":
		d.Pages[0].Body = []protocol.Element{
			head(6, 26, "L"),
			liveObj("schichtplan", "Schichtplan", 8, 36, 150, 136, protocol.Live{Kind: "plan_shifts", PlanRange: "today"}),
			liveObj("aufgaben", "Aufgaben", 162, 36, 150, 136, protocol.Live{Kind: "tasks", TaskRange: "week"}),
		}
	case "board":
		clock := protocol.Element{Type: protocol.ElClock, ID: "uhr", Name: "Uhrzeit", Field: "time", X: 232, Y: 6, W: 80, H: 20,
			Style: protocol.Style{Size: 22, Align: "R", VAlign: "middle"}}
		title := head(6, 26, "L")
		title.W = 212
		d.Pages[0].Body = []protocol.Element{
			title, clock,
			liveObj("vorgaenge", "Störungen und Tickets", 8, 36, 196, 136, protocol.Live{Kind: "vorgaenge", ShowFaults: true, ShowTickets: true}),
			liveObj("aufgaben", "Aufgaben", 208, 36, 104, 136, protocol.Live{Kind: "tasks", TaskRange: "week"}),
		}
	case "info_qr":
		d.Pages[0].Body = []protocol.Element{
			head(12, 30, "L"),
			list("text", "Text", 16, 170),
			{Type: protocol.ElQR, ID: "qr", Name: "QR-Code", Text: "Bitte hier die Adresse eintragen", X: 214, Y: 54, W: 90, H: 90},
		}
	case "title":
		d.Pages[0].Body = []protocol.Element{
			head(52, 44, "C"),
			{Type: protocol.ElText, ID: "untertitel", Name: "Untertitel", X: 16, Y: 100, W: 288, H: 24,
				Runs:  []protocol.Run{{Text: "Untertitel oder Datum", Para: "p"}},
				Style: protocol.Style{Size: 20, Align: "C", VAlign: "top"}},
		}
	case "title_image":
		d.Pages[0].Body = []protocol.Element{
			head(12, 30, "L"),
			list("text", "Text", 16, 140),
			{Type: protocol.ElImage, ID: "bild", Name: "Bild", X: 168, Y: 54, W: 136, H: 112, Fit: "contain", Alt: "Bild"},
		}
	case "two_columns":
		d.Pages[0].Body = []protocol.Element{
			head(12, 30, "L"),
			list("links", "Linke Spalte", 16, 140),
			list("rechts", "Rechte Spalte", 164, 140),
		}
	default:
		return SlideTemplateDefinition("blank", title)
	}
	return d
}

// SlideFromText wandelt eine Folie der Art „Text“ in eine frei gestaltete Folie: Titel und Text stehen als Objekte in der
// Mitte, Hintergrund, Schriftfarbe und Schriftart wandern in den Master. Aussehen und Größen entsprechen der Textfolie.
func SlideFromText(title, body, bg, fg, font string) Definition {
	if bg == "" {
		bg = slideDefaultBg
	}
	if fg == "" {
		fg = slideDefaultFg
	}
	if font == "" {
		font = "system"
	}
	d := slideBase(bg, fg, font)
	if title != "" {
		d.Pages[0].Body = append(d.Pages[0].Body, protocol.Element{Type: protocol.ElText, ID: "titel", Name: "Titel", Text: title,
			X: 16, Y: 18, W: 288, H: 44, Style: protocol.Style{Size: 54, Bold: true, Align: "C", VAlign: "bottom"}})
	}
	if body != "" {
		d.Pages[0].Body = append(d.Pages[0].Body, protocol.Element{Type: protocol.ElText, ID: "text", Name: "Text", Text: body,
			X: 16, Y: 70, W: 288, H: 96, Style: protocol.Style{Size: 30, Align: "C", VAlign: "top", LineH: 1.3}})
	}
	return d
}

// CloneDefinition: tiefe Kopie (über JSON, wie die Revision sie speichert).
func CloneDefinition(d Definition) (Definition, error) {
	b, err := Canonical(d)
	if err != nil {
		return Definition{}, err
	}
	return Decode(b)
}

// AssetIDs: alle Bild-Assets, auf die die Definition zeigt (Objekte und Hintergrundbild), jedes einmal.
func (d Definition) AssetIDs() []string {
	var out []string
	add := func(id string) {
		if id != "" && !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	for _, m := range d.Masters {
		add(m.BgAsset)
		for _, e := range m.Header {
			add(e.Asset)
		}
		for _, e := range m.Footer {
			add(e.Asset)
		}
	}
	for _, p := range d.Pages {
		for _, e := range p.Body {
			add(e.Asset)
		}
	}
	return out
}

// Fonts: die Schriftschlüssel der Definition, jeder einmal und sortiert.
func (d Definition) Fonts() []string {
	var out []string
	add := func(els []protocol.Element) {
		for _, e := range els {
			out = append(out, e.Style.Font)
		}
	}
	for _, m := range d.Masters {
		out = append(out, m.Font)
		add(m.Header)
		add(m.Footer)
	}
	for _, p := range d.Pages {
		add(p.Body)
	}
	slices.Sort(out)
	return slices.DeleteFunc(slices.Compact(out), func(s string) bool { return s == "" })
}

// AllDataObjects: jedes Objekt mit Datenbezug, auch verdeckte, die in Kopf und Fuß und auf weiteren Seiten. DataObjects nennt
// dagegen nur, was der Bildschirm zeigt.
func (d Definition) AllDataObjects() []DataObject {
	var out []DataObject
	d.eachList(func(els []protocol.Element) []protocol.Element {
		for _, e := range els {
			if o, ok := dataObject(e); ok {
				out = append(out, o)
			}
		}
		return els
	})
	return out
}

func dataObject(e protocol.Element) (DataObject, bool) {
	return DataObject{OID: e.ID, Live: e.Live, Value: e.Value}, e.Live != nil || e.Value != nil
}

// eachList ruft f für jede Objektliste (Kopf, Fuß, Seiten) auf und übernimmt das Ergebnis.
func (d Definition) eachList(f func([]protocol.Element) []protocol.Element) {
	for i := range d.Masters {
		d.Masters[i].Header, d.Masters[i].Footer = f(d.Masters[i].Header), f(d.Masters[i].Footer)
	}
	for i := range d.Pages {
		d.Pages[i].Body = f(d.Pages[i].Body)
	}
}

// ForExport entfernt verdeckte Objekte und Datenobjekte, die keep ablehnt, und nennt ihre Zahl. So verlässt nichts das PDH,
// was die Person nicht sieht. Lässt sich ein Objekt nicht prüfen, gilt der Fehler und nichts darf hinaus. Die Definition wird
// dabei verändert.
func (d Definition) ForExport(keep func(DataObject) (bool, error)) (dropped int, err error) {
	d.eachList(func(els []protocol.Element) []protocol.Element {
		return slices.DeleteFunc(els, func(e protocol.Element) bool {
			out := e.Hidden
			if o, data := dataObject(e); data && !out && err == nil {
				var ok bool
				ok, err = keep(o)
				out = !ok
			}
			if out {
				dropped++
			}
			return out
		})
	})
	return dropped, err
}

// ErrFontGone: eine benutzte Schrift wurde inzwischen gelöscht.
var ErrFontGone = errors.New("Eine benutzte Schrift gibt es hier nicht mehr. Bitte eine andere wählen.")

// Fonts: die Schriftschlüssel, die in der Abweichung stehen – auch in gesperrten Objekten der Basis, die sie festhält.
func (o Overlay) Fonts() []string {
	d := Definition{Masters: o.Masters}
	for _, p := range o.Pages {
		d.Pages = append(d.Pages, Page{Body: p.Body}, Page{Body: p.Locked})
	}
	return d.Fonts()
}

// lockSaved ist LockFonts für eine Revision: Schriften der Definition und ihres Overlays (JSON, nil = keine Ableitung).
func lockSaved(ctx context.Context, q Q, def Definition, overlay *string) error {
	fonts := def.Fonts()
	if overlay != nil {
		o, err := DecodeOverlay([]byte(*overlay))
		if err != nil {
			return err
		}
		fonts = append(fonts, o.Fonts()...)
	}
	return LockFonts(ctx, q, fonts)
}

// LockFonts hält die importierten Schriften bis zum Ende der Transaktion fest: Gleichzeitig löschen lassen sie sich nicht, und
// eine schon gelöschte wird bemerkt. Jeder Weg, der eine Definition speichert, ruft es auf.
func LockFonts(ctx context.Context, q Q, keys []string) error {
	var need []string
	for _, k := range keys {
		if ImportFontRe.MatchString(k) && !slices.Contains(need, k) {
			need = append(need, k)
		}
	}
	if len(need) == 0 {
		return nil
	}
	var n int
	if err := q.QueryRow(ctx, `SELECT count(*) FROM (SELECT 1 FROM design_fonts WHERE key = ANY($1) ORDER BY key FOR KEY SHARE) x`, need).Scan(&n); err != nil {
		return err
	}
	if n < len(need) {
		return ErrFontGone
	}
	return nil
}

// RemapAssets ersetzt die Kennungen der Bild-Assets (nach dem Kopieren in ein anderes Dokument).
func (d *Definition) RemapAssets(m map[string]string) {
	sub := func(id string) string {
		if n, ok := m[id]; ok {
			return n
		}
		return id
	}
	for i := range d.Masters {
		d.Masters[i].BgAsset = sub(d.Masters[i].BgAsset)
		for j := range d.Masters[i].Header {
			d.Masters[i].Header[j].Asset = sub(d.Masters[i].Header[j].Asset)
		}
		for j := range d.Masters[i].Footer {
			d.Masters[i].Footer[j].Asset = sub(d.Masters[i].Footer[j].Asset)
		}
	}
	for i := range d.Pages {
		for j := range d.Pages[i].Body {
			d.Pages[i].Body[j].Asset = sub(d.Pages[i].Body[j].Asset)
		}
	}
}

// AssetsOwned: gehören alle genannten Bild-Assets zu diesem Dokument? (Ein Bild eines anderen Dokuments einzutragen, ließe
// jeden, der die Folie sieht, es sehen.)
func (s Store) AssetsOwned(ctx context.Context, q Q, docID string, ids []string) (bool, error) {
	if len(ids) == 0 {
		return true, nil
	}
	for _, id := range ids {
		if !ValidAssetID(id) {
			return false, nil
		}
	}
	var n int
	if err := q.QueryRow(ctx, `SELECT count(*) FROM doc_assets WHERE document_id = $1::uuid AND id = ANY($2::uuid[])`, docID, ids).Scan(&n); err != nil {
		return false, err
	}
	return n == len(ids), nil
}

// CopyAssets kopiert die genannten Bild-Assets in ein anderes Dokument und liefert alt → neu.
func (s Store) CopyAssets(ctx context.Context, q Q, fromDoc, toDoc string, ids []string) (map[string]string, error) {
	out := map[string]string{}
	for _, id := range ids {
		var nid string
		err := q.QueryRow(ctx, `
			INSERT INTO doc_assets (document_id, name, mime, size_bytes, sha256, data, created_by)
			SELECT $2::uuid, name, mime, size_bytes, sha256, data, created_by FROM doc_assets WHERE id = $1::uuid AND document_id = $3::uuid
			ON CONFLICT (document_id, sha256) DO UPDATE SET name = doc_assets.name
			RETURNING id::text`, id, toDoc, fromDoc).Scan(&nid)
		if err != nil {
			return nil, err
		}
		out[id] = nid
	}
	return out, nil
}

// ReadDefinition liest die Definition der freigegebenen Revision (und deren Nummer) eines Dokuments.
func (s Store) ReadDefinition(ctx context.Context, q Q, docID string) (Definition, int, error) {
	var raw []byte
	var rev int
	if err := q.QueryRow(ctx, `SELECT r.definition, r.rev FROM documents d JOIN document_revisions r ON r.id = d.current_revision_id
		WHERE d.id = $1::uuid`, docID).Scan(&raw, &rev); err != nil {
		return Definition{}, 0, ErrNotFound
	}
	d, err := Decode(raw)
	return d, rev, err
}
