package web

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"html/template"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/go-pdf/fpdf"
)

// Etiketten-Designer (/inventory/labels/designer): je Etikettengröße ein
// Layout aus frei platzierbaren Feldern – Position und Größe in mm,
// Schriftgröße in pt, fett/Festbreite, Ausrichtung, maximale Zeichenzahl und
// Zeilen, Präfix, Unterstrich. Gespeichert in app_settings
// ("label_layout:<Größe>"). Ohne gespeichertes Layout druckt PDH wie bisher.
// Mit Layout zeichnen alle Wege danach: Browser, PDF (Netzwerkdrucker),
// Zebra (ZPL) und Dymo – bei abweichender Medien-Größe maßstäblich.

type labelElement struct {
	Key     string  `json:"key"`
	X       float64 `json:"x"`
	Y       float64 `json:"y"`
	W       float64 `json:"w"`
	H       float64 `json:"h"`
	Size    float64 `json:"size"`  // Schrift in pt
	Bold    bool    `json:"bold"`  // fett
	Mono    bool    `json:"mono"`  // Festbreite (Nummern)
	Align   string  `json:"align"` // left|center|right
	Max     int     `json:"max"`   // höchstens so viele Zeichen (0 = egal)
	Lines   int     `json:"lines"` // höchstens so viele Zeilen (1–4)
	Line    bool    `json:"line"`  // Linie unter dem Feld
	Prefix  string  `json:"prefix"`
	Text    string  `json:"text"` // Freitext
	Visible bool    `json:"visible"`

	// Seit 0.82.353 (Designer Paket 3): Drehung und frei platzierbare Zusatzelemente.
	// Alles omitempty – ältere Layouts und ihre Ausgaben bleiben byte-gleich.
	ID   string  `json:"id,omitempty"`   // Kennung eines Zusatzelements (a-z, 0-9, _ -)
	Name string  `json:"name,omitempty"` // Anzeigename im Designer
	Rot  int     `json:"rot,omitempty"`  // Drehung im Uhrzeigersinn: 0, 90, 180, 270 (nicht bei QR/Logo)
	Th   float64 `json:"th,omitempty"`   // Strichstärke Linie/Kasten in mm
	Src  string  `json:"src,omitempty"`  // Barcode: Feld, dessen Wert kodiert wird (leer = Text)
	Hri  bool    `json:"hri,omitempty"`  // Barcode: Klartext darunter
}

// Zusatzelemente: gibt es beliebig oft, ohne Katalogfeld.
const (
	labelKeyXText   = "xtext"   // weiterer Freitext
	labelKeyLine    = "line"    // Linie
	labelKeyBox     = "box"     // Kasten (Rahmen)
	labelKeyBarcode = "barcode" // Code 128
)

func isLabelExtraKey(k string) bool {
	return k == labelKeyXText || k == labelKeyLine || k == labelKeyBox || k == labelKeyBarcode
}

type labelLayout struct {
	Size     string         `json:"size"`
	Elements []labelElement `json:"elements"`
}

// labelFields: Felder, die der Designer kennt (Reihenfolge = Liste im Designer).
var labelFields = []labelField{
	{"qr", "QR-Code (Buchung)", ""},
	{"logo", "Logo", ""},
	{"loc", "Lagerplatz", "Fach 3"},
	{"path", "Lagerpfad", "Halle 1-Regal A-Fach 3-Platz 2"},
	{"infra", "Anlage (Zugehörigkeit)", "Halle 1-Linie 2-Presse 3"},
	{"name", "Bezeichnung", "Rillenkugellager 6205-2RSH"},
	{"cat", "Kategorie", "Wälzlager"},
	{"pn", "Teilenummer", "4711-6205-2RSH-C3"},
	{"mf", "Hersteller", "SKF"},
	{"mpn", "Hersteller-Teilenr.", "6205-2RSH/C3"},
	{"min", "Mindestmenge", "4 Stück"},
	{"ean", "EAN", "7316571234567"},
	{"text", "Freitext", "Freitext"},
}

func labelFieldLabel(key string) string {
	for _, f := range labelFields {
		if f.Key == key {
			return f.Label
		}
	}
	return key
}

// defaultLabelLayout: entspricht der bisherigen festen Gestaltung.
func defaultLabelLayout(s labelSize) labelLayout {
	pad := 1.5
	q := s.H - 2*pad
	tx := pad + q + 1.5
	tw := s.W - tx - 2
	fs := func(c, n float64) float64 {
		if s.Compact {
			return c
		}
		return n
	}
	locH, nameH, rowH := fs(3.6, 4.4), fs(5.6, 6.8), fs(3.2, 3.8)
	pnY := s.H - pad - rowH - fs(2.6, 3.0)
	el := []labelElement{
		{Key: "qr", X: pad, Y: pad, W: q, H: q, Visible: true},
		{Key: "logo", X: s.W - 13.5, Y: 1.2, W: 12, H: 3.6, Visible: !s.Compact},
		{Key: "loc", X: tx, Y: pad, W: tw, H: locH, Size: fs(9, 11), Bold: true, Lines: 1, Line: true, Visible: true},
		{Key: "path", X: tx, Y: pad + locH + 0.3, W: tw, H: 2.6, Size: 5.5, Lines: 1, Visible: true},
		{Key: "infra", X: tx, Y: pnY - 2.6, W: tw, H: 2.4, Size: 5.5, Lines: 1, Visible: false},
		{Key: "name", X: tx, Y: pad + locH + 3.0, W: tw, H: nameH, Size: fs(7, 8.5), Bold: true, Lines: 2, Visible: true},
		{Key: "cat", X: tx, Y: pad + locH + 3.0 + nameH + 0.2, W: tw, H: 2.2, Size: 5.5, Lines: 1, Visible: !s.Compact},
		{Key: "pn", X: tx, Y: pnY, W: tw, H: fs(3.0, 3.6), Size: fs(8, 10), Bold: true, Mono: true, Lines: 2, Visible: true},
		{Key: "mf", X: tx, Y: s.H - pad - rowH + 0.4, W: tw * 0.62, H: rowH - 0.4, Size: fs(6, 7), Bold: true, Lines: 1, Visible: true},
		{Key: "min", X: tx + tw*0.62, Y: s.H - pad - rowH + 0.4, W: tw * 0.38, H: rowH - 0.4, Size: fs(6.5, 7.5), Bold: true, Align: "right", Lines: 1, Prefix: "Min ", Visible: true},
		{Key: "mpn", X: tx, Y: pnY - 2.6, W: tw, H: 2.4, Size: 6, Lines: 1, Visible: false},
		{Key: "ean", X: tx, Y: pnY - 2.6, W: tw, H: 2.4, Size: 6, Mono: true, Lines: 1, Visible: false},
		{Key: "text", X: tx, Y: pnY - 2.6, W: tw, H: 2.4, Size: 6, Lines: 1, Text: "Freitext", Visible: false},
	}
	for i := range el {
		el[i] = roundElement(el[i])
	}
	return labelLayout{Size: s.Key, Elements: el}
}

func roundElement(e labelElement) labelElement {
	r := func(v float64) float64 { return math.Round(v*10) / 10 }
	e.X, e.Y, e.W, e.H = r(e.X), r(e.Y), r(e.W), r(e.H)
	if e.Align == "" {
		e.Align = "left"
	}
	if e.Lines < 1 {
		e.Lines = 1
	}
	return e
}

// sanitize: wie sanitizeFor für das Lagerplatz-Etikett.
func (l *labelLayout) sanitize(s labelSize) { l.sanitizeFor("part", s) }

// shows: Das Layout zeigt das Feld (nil = nein).
func (l *labelLayout) shows(key string) bool {
	if l == nil {
		return false
	}
	for _, e := range l.Elements {
		if e.Key == key && e.Visible {
			return true
		}
	}
	return false
}

// text eines Feldes für ein Etikett (mit Präfix und Kürzung).
func (e labelElement) text(it labelItem) string {
	var v string
	key := e.Key
	if it.Values != nil && key != "text" && key != labelKeyXText { //Anlage, IT, Kanban: die Werte stehen fertig im Etikett
		v, key = it.Values[key], ""
	}
	switch key {
	case "loc":
		v = it.headText()
	case "path":
		v = it.pathText()
	case "infra":
		v = strings.ReplaceAll(it.Infra, " › ", "-")
	case "name":
		v = it.Name
	case "cat":
		v = it.Category
	case "pn":
		v = it.PartNumber
	case "mf":
		v = it.Manufacturer
	case "mpn":
		v = it.MPN
	case "ean":
		v = it.EAN
	case "min":
		v = strings.TrimSpace(it.MinQty + " " + it.Unit)
	case "text", labelKeyXText:
		v = e.Text
	}
	if (e.Key == "text" || e.Key == labelKeyXText) && strings.ContainsAny(v, "\r\n") {
		v = printSafeNL(v) // fester Zeilenumbruch des Freitexts (Alt+Enter im Designer)
	} else {
		v = strings.TrimSpace(printSafe(v))
	}
	if v == "" {
		return ""
	}
	if e.Max > 0 {
		if r := []rune(v); len(r) > e.Max {
			v = string(r[:e.Max-1]) + "…"
		}
	}
	return printSafe(e.Prefix) + v
}

// lineCount: wie viele Zeilen der Text belegen darf – die eingestellten, mindestens aber die festen Umbrüche (höchstens 4).
func (e labelElement) lineCount(t string) int {
	n := strings.Count(t, "\n") + 1
	if n == 1 {
		return e.Lines
	}
	if n > 4 {
		n = 4
	}
	return max(e.Lines, n)
}

// zplTextNL: Text fürs ZPL-Feld mit festen Umbrüchen („\&“ im Feldblock).
func zplTextNL(t string) string {
	parts := strings.Split(t, "\n")
	for i, p := range parts {
		parts[i] = zplText(p)
	}
	return strings.Join(parts, `\&`)
}

// wrapsPath: selbst in der kleinsten Schrift zu lang und hoch genug für zwei Zeilen –
// dann bricht der Lagerpfad um, statt abgeschnitten zu werden.
func (e labelElement) wrapsPath(t string) bool {
	return isPathKey(e.Key) && e.H >= 2.5 && !e.Bold && !e.Mono && !e.Line && e.Align == "left" &&
		float64(len([]rune(t)))*0.19*3.5 > e.W
}

// ── Browser-Druck ─────────────────────────────────────────────

type labelPart struct {
	Kind  string // qr|logo|text|html
	Style template.CSS
	Text  string
	HTML  template.HTML // nur Kind "html": Barcode, Linie, Kasten (vom Server erzeugt, Werte maskiert)
}

func (l *labelLayout) parts(it labelItem, logo string) []labelPart {
	var out []labelPart
	for _, e := range l.Elements {
		if !e.Visible {
			continue
		}
		css := fmt.Sprintf("left:%.2fmm;top:%.2fmm;width:%.2fmm;height:%.2fmm;", e.X, e.Y, e.W, e.H)
		if e.Rot != 0 {
			css += fmt.Sprintf("transform:rotate(%ddeg);", e.Rot)
		}
		if isLabelExtraKey(e.Key) && e.Key != labelKeyXText {
			if p, ok := e.extraPart(it, css); ok {
				out = append(out, p)
			}
			continue
		}
		switch e.Key {
		case "qr":
			if it.URL != "" {
				out = append(out, labelPart{Kind: "qr", Style: template.CSS(css)})
			}
		case "logo":
			if logo != "" {
				out = append(out, labelPart{Kind: "logo", Style: template.CSS(css)})
			}
		default:
			t := e.text(it)
			if t == "" {
				continue
			}
			size := e.Size
			if isPathKey(e.Key) { // der Pfad soll ganz zu lesen sein
				size = fitPt(t, e.W, size)
			}
			lines := e.lineCount(t)
			if e.wrapsPath(t) { // zwei Zeilen, notfalls noch etwas kleiner
				lines = 2
				size = math.Max(3, math.Min(size, 2*e.W/(float64(len([]rune(t)))*0.19)))
			}
			css += fmt.Sprintf("font-size:%.1fpt;text-align:%s;-webkit-line-clamp:%d;", size, e.Align, lines)
			if e.Bold {
				css += "font-weight:700;"
			}
			if e.Mono {
				css += "font-family:'Courier New',monospace;"
			}
			if e.Line {
				css += "border-bottom:.3mm solid #000;"
			}
			if e.wrapsPath(t) {
				css += "overflow-wrap:anywhere;line-height:1.05;"
			} else if lines == 1 {
				css += "white-space:nowrap;text-overflow:ellipsis;display:block;"
			} else if strings.Contains(t, "\n") {
				css += "white-space:pre-line;" // feste Zeilenumbrüche des Freitexts
			}
			out = append(out, labelPart{Kind: "text", Style: template.CSS(css), Text: t})
		}
	}
	return out
}

// ── PDF (Netzwerkdrucker) ─────────────────────────────────────

func drawLayoutPDF(p *fpdf.Fpdf, l *labelLayout, it labelItem, x0, y0 float64) {
	for _, e := range l.Elements {
		if !e.Visible {
			continue
		}
		if e.Rot != 0 { // im Uhrzeigersinn um die Mitte des Rahmens (fpdf dreht gegen den Uhrzeigersinn)
			p.TransformBegin()
			p.TransformRotate(-float64(e.Rot), x0+e.X+e.W/2, y0+e.Y+e.H/2)
			drawElementPDF(p, e, it, x0, y0)
			p.TransformEnd()
			continue
		}
		drawElementPDF(p, e, it, x0, y0)
	}
}

func drawElementPDF(p *fpdf.Fpdf, e labelElement, it labelItem, x0, y0 float64) {
	{
		x, y := x0+e.X, y0+e.Y
		if isLabelExtraKey(e.Key) && e.Key != labelKeyXText {
			drawExtraPDF(p, e, it, x, y)
			return
		}
		switch e.Key {
		case "qr":
			if it.URL != "" {
				pdfQR(p, it.URL, x, y, math.Min(e.W, e.H))
			}
			return
		case "logo":
			return // Logo nur im Browser-Druck
		}
		t := e.text(it)
		if t == "" {
			return
		}
		family, style := "Helvetica", ""
		if e.Mono {
			family = "Courier"
		}
		if e.Bold {
			style = "B"
		}
		p.SetFont(family, style, e.Size)
		if isPathKey(e.Key) { // der Pfad soll ganz zu lesen sein
			for size := e.Size; size > 3.5 && p.GetStringWidth(pdfText(p, t)) > e.W; size -= 0.25 {
				p.SetFontSize(size - 0.25)
			}
			if p.GetStringWidth(pdfText(p, t)) > e.W && e.wrapsPath(t) {
				drawPathPDF(p, t, x, y, e.W, 2, e.H)
				return
			}
		}
		lh := e.Size * 0.3528 * 1.15 // pt → mm, Zeilenabstand
		align := map[string]string{"left": "L", "center": "C", "right": "R"}[e.Align]
		border := ""
		if e.Line {
			border = "B"
		}
		maxLines := e.lineCount(t)
		if maxLines <= 1 {
			p.SetXY(x, y)
			p.CellFormat(e.W, math.Min(e.H, lh), pdfText(p, fitPDF(p, t, e.W)), border, 0, align, false, 0, "")
			return
		}
		var lines []string
		for _, seg := range strings.Split(t, "\n") { // feste Umbrüche (Alt+Enter) zuerst, dann nach Breite
			// SplitText schlägt Zeichen als Zahl nach: vorher auf Latin-1 bringen
			part := p.SplitText(pdfLatin1(seg), e.W)
			if len(part) == 0 {
				part = []string{""}
			}
			lines = append(lines, part...)
		}
		if len(lines) > maxLines {
			lines = lines[:maxLines]
			lines[maxLines-1] = fitPDF(p, lines[maxLines-1]+"…", e.W)
		}
		for i, ln := range lines {
			p.SetXY(x, y+float64(i)*lh)
			b := ""
			if i == len(lines)-1 {
				b = border
			}
			p.CellFormat(e.W, lh, pdfText(p, ln), b, 0, align, false, 0, "")
		}
	}
}

// ── Zebra (ZPL) ───────────────────────────────────────────────

func zplLayoutLabel(l *labelLayout, it labelItem, s labelSize, z zebraSettings, copies int) string {
	var b bytes.Buffer
	z.header(&b, copies)
	sx, sy := z.WidthMM/s.W, z.HeightMM/s.H
	dots := func(mm float64) int { return mmToDots(mm, z.DPI) }
	for _, e := range l.Elements {
		if !e.Visible {
			continue
		}
		x, y, w, hgt := dots(e.X*sx), dots(e.Y*sy), dots(e.W*sx), dots(e.H*sy)
		if isLabelExtraKey(e.Key) && e.Key != labelKeyXText {
			zplExtra(&b, e, it, z, sx, sy)
			continue
		}
		switch e.Key {
		case "qr":
			if it.URL != "" {
				fmt.Fprintf(&b, "^FO%d,%d^BQN,2,%d^FDMA,%s^FS", x, max(0, y-dots(0.7)), qrMagnification(it.URL, min(w, hgt)), zplText(it.URL))
			}
			continue
		case "logo":
			continue
		}
		t := e.text(it)
		if t == "" {
			continue
		}
		orient := "N"
		if e.Rot != 0 { // gedreht: Orientierung R/I/B, Ursprung links oben im gedrehten Rahmen
			orient = zplOrient(e.Rot)
			x, y = zplRotBox(e.Rot, x, y, w, hgt)
		}
		fh := int(e.Size * math.Min(sx, sy) * float64(z.DPI) / 72)
		zlines := e.lineCount(t)
		if e.Lines == 1 && zlines == 1 { // lange Texte kleiner setzen statt abschneiden
			if n := len([]rune(t)); n > 0 {
				if fit := int(float64(w) / (0.55 * float64(n))); fit < fh {
					fh = max(fit, fh/2)
				}
			}
		}
		align := map[string]string{"left": "L", "center": "C", "right": "R"}[e.Align]
		fw := fh
		if e.Bold {
			fw = fh * 11 / 10
		}
		fmt.Fprintf(&b, "^FO%d,%d^A0%s,%d,%d^FB%d,%d,0,%s^FD%s^FS", x, y, orient, fh, fw, w, zlines, align, zplTextNL(t))
		if e.Line && e.Rot == 0 {
			fmt.Fprintf(&b, "^FO%d,%d^GB%d,%d,%d^FS", x, y+hgt, w, 2, 2)
		}
	}
	b.WriteString("^XZ\n")
	return b.String()
}

// ── Dymo ──────────────────────────────────────────────────────

func dymoLayoutLabel(l *labelLayout, it labelItem, s labelSize, t dymoLabelType, paperName string) string {
	var b strings.Builder
	sx, sy := t.LongMM/s.W, t.ShortMM/s.H
	if s.upright() { // das Band steht hochkant: kurze Seite ist die Breite, nichts wird gedreht
		b.WriteString(strings.Replace(dymoLabelOpen(t, paperName), "<PaperOrientation>Landscape<", "<PaperOrientation>Portrait<", 1))
		sx, sy = t.ShortMM/s.W, t.LongMM/s.H
	} else {
		b.WriteString(dymoLabelOpen(t, paperName))
	}
	for _, e := range l.Elements {
		if !e.Visible {
			continue
		}
		x, y, w, hgt := twips(e.X*sx), twips(e.Y*sy), twips(e.W*sx), twips(e.H*sy)
		if isLabelExtraKey(e.Key) && e.Key != labelKeyXText {
			b.WriteString(dymoExtra(e, it, sx, sy))
			continue
		}
		switch e.Key {
		case "qr":
			if it.URL != "" {
				b.WriteString(dymoQR(it.URL, x, y, min(w, hgt)))
			}
			continue
		case "logo":
			continue
		}
		txt := e.text(it)
		if txt == "" {
			continue
		}
		align := map[string]string{"left": "Left", "center": "Center", "right": "Right"}[e.Align]
		name := strings.ToUpper(e.Key)
		if e.ID != "" {
			name = strings.ToUpper(e.ID)
		}
		if e.Rot != 0 { // Bounds sind der gedrehte Umriss um die Mitte
			x, y, w, hgt = rotBounds(e.Rot, x, y, w, hgt)
		}
		b.WriteString(dymoRotate(dymoText(name, txt, e.Size*math.Min(sx, sy), e.Bold, x, y, w, hgt, align), e.Rot))
	}
	b.WriteString(`</DieCutLabel>`)
	return b.String()
}

// ── Designer-Seite ────────────────────────────────────────────

type LabelDesignerData struct {
	BaseData
	ID, Kind, KindLabel, Name string
	Version                   string // Stand beim Öffnen (Speichern prüft ihn)
	Size                      labelSize
	Sizes                     []labelSize
	Layout                    labelLayout
	Fields                    []labelField
	Sample                    map[string]string // Feld -> Beispieltext (Lagerplatz: echtes Teil, falls vorhanden)
	SampleQR                  template.HTML
	Logo                      string
	CanDelete                 bool
	Message, Error            string
}

// LabelDesignerPage: GET /labels/designer/{id}[?part=...] - eine Vorlage bearbeiten.
func (h *Handler) LabelDesignerPage(w http.ResponseWriter, r *http.Request) {
	if !h.canLabelDesign(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	ctx := r.Context()
	t, err := h.getLabelTemplate(ctx, chi.URLParam(r, "id"))
	if err != nil {
		if !errors.Is(err, errLabelGone) {
			componentLog("etiketten").Error().Err(err).Msg("vorlage laden")
		}
		http.Redirect(w, r, labelListURL("", "err", h.errText(r, err)), http.StatusSeeOther)
		return
	}
	q := r.URL.Query()
	// Paket 3 (0.82.353): Standard ist die Zeichenfläche des Designers; ?alt=1 öffnet den alten Editor, der Rückfall-Schalter
	// (Dokumente-Einstellungen) und ein fehlendes Recht design.edit lassen es beim alten Editor.
	if (q.Get("alt") != "1" || h.oldEditorsHidden(r.Context())) && t.Rev > 0 {
		if href := h.labelEditHref(r, t.ID); !strings.HasPrefix(href, "/labels/") {
			if p := q.Get("part"); p != "" {
				href += "?part=" + url.QueryEscape(p)
			}
			http.Redirect(w, r, href, http.StatusSeeOther)
			return
		}
	}
	d := LabelDesignerData{
		BaseData: h.baseData(r, "labels-designer", "Etiketten-Designer", "Verwaltung"),
		ID:       t.ID, Kind: t.Kind, KindLabel: labelKindLabel(t.Kind), Name: t.Name, Version: labelVersion(t.UpdatedAt),
		Size: t.Size(), Sizes: labelSizes, Layout: t.Layout(), Logo: h.labelLogo(), CanDelete: h.canLabelDelete(r, t.Kind),
		Message: q.Get("msg"), Error: q.Get("err"), Sample: map[string]string{},
	}
	lang := h.requestLang(r)
	for _, f := range labelFieldsFor(t.Kind) {
		d.Fields = append(d.Fields, labelField{Key: f.Key, Label: tr(lang, f.Label), Sample: f.Sample})
		d.Sample[f.Key] = f.Sample
	}
	if t.Kind == "part" {
		h.samplePart(r, q.Get("part"), d.Sample)
	}
	path := map[string]string{"part": "/inventory/00000000-0000-0000-0000-000000000000/booking", "kanban": "/k/00000000-0000-0000-0000-000000000000"}[t.Kind]
	if path == "" {
		path = "/a/00000000-0000-0000-0000-000000000000"
	}
	if svg, err := qrSVG(h.publicBaseURL(r) + path); err == nil {
		d.SampleQR = svg
	}
	h.render(w, "label_designer", d)
}

// samplePart: echtes Teil als Beispiel (gewähltes oder eines mit Lagerplatz), nur sichtbare.
func (h *Handler) samplePart(r *http.Request, part string, sample map[string]string) {
	ctx := r.Context()
	if part == "" {
		if h.db.QueryRow(ctx, `SELECT part_id::text FROM spare_part_stock WHERE qty > 0 ORDER BY updated_at DESC LIMIT 1`).Scan(&part) != nil {
			return
		}
	}
	sc, err := h.stockScopeFor(r) // Beispiel nur aus einem sichtbaren Teil (0.82.100)
	if err != nil {
		return
	}
	items, err := h.loadLabelItems(ctx, url.Values{"part": {part}}, sc)
	if err != nil || len(items) == 0 {
		return
	}
	h.fillLabelInfra(r, items)
	for _, f := range labelFields {
		if f.Key == "qr" || f.Key == "logo" || f.Key == "text" {
			continue
		}
		if v := (labelElement{Key: f.Key}).text(items[0]); v != "" {
			sample[f.Key] = v
		}
	}
}

// StorageTreeOption: Lagerort für die Etiketten-Auswahl (eingerückt nach Ebene).
type storageTreeOption struct {
	ID, Name, Type, Path string
	Depth, Parts         int
	Selected             bool
}

var storageLevelLabels = map[string]string{"lagerort": "Lager", "regal": "Regal", "fach": "Fach", "platz": "Platz"}

// storageTree: die für sc sichtbaren aktiven Lagerorte als Baum (Tiefensuche) mit der Zahl
// der Etiketten darunter (Teil × Lagerplatz). Ein sichtbarer Ort unter einem fremden hängt am
// nächsten sichtbaren Vorfahren; Pfad und Einrückung nennen nur sichtbare Orte.
func (h *Handler) storageTree(ctx context.Context, selected []string, sc stockScope) []storageTreeOption {
	sel := map[string]bool{}
	for _, s := range selected {
		sel[s] = true
	}
	if sc.None() {
		return nil
	}
	rows, err := h.db.Query(ctx, `
		WITH RECURSIVE t AS (
			SELECT id, parent_id, name::text AS name, type::text AS type, 0 AS depth, ARRAY[lower(name::text)] AS sortkey
			FROM storage_nodes WHERE parent_id IS NULL AND active
			UNION ALL
			SELECT n.id, n.parent_id, n.name::text, n.type::text, t.depth + 1, t.sortkey || lower(n.name::text)
			FROM storage_nodes n JOIN t ON n.parent_id = t.id WHERE n.active AND t.depth < 12
		)
		SELECT t.id::text, COALESCE(t.parent_id::text, ''), t.name, t.type, `+stockNodeColVisibleSQL("t.id", 1)+`,
		       (SELECT COUNT(*) FROM spare_part_stock st JOIN spare_parts sp ON sp.id = st.part_id AND sp.active WHERE st.storage_node_id = t.id)
		FROM t ORDER BY t.sortkey`, sc.Arg())
	if err != nil {
		componentLog("etiketten").Warn().Err(err).Msg("lagerbaum")
		return nil
	}
	defer rows.Close()
	type node struct {
		parent, name string
		visible      bool
	}
	nodes := map[string]node{}
	var out []storageTreeOption
	idx := map[string]int{}
	for rows.Next() {
		var o storageTreeOption
		var p string
		var vis bool
		if rows.Scan(&o.ID, &p, &o.Name, &o.Type, &vis, &o.Parts) != nil {
			continue
		}
		nodes[o.ID] = node{p, o.Name, vis}
		if !vis {
			continue
		}
		// Pfad und Tiefe nur über sichtbare Vorfahren (die Eltern kommen in der Tiefensuche zuerst)
		path := []string{o.Name}
		for a := p; a != ""; a = nodes[a].parent {
			if n, ok := nodes[a]; ok && n.visible {
				path = append([]string{n.name}, path...)
			}
		}
		o.Path, o.Depth = strings.Join(path, " › "), len(path)-1
		o.Selected = sel[o.ID]
		o.Type = firstNonEmpty(storageLevelLabels[o.Type], o.Type)
		idx[o.ID] = len(out)
		out = append(out, o)
	}
	// Etiketten der Unterplätze nach oben aufsummieren (fremde Zwischenorte übersprungen)
	direct := make([]int, len(out))
	for i := range out {
		direct[i] = out[i].Parts
	}
	for i := range out {
		for a := nodes[out[i].ID].parent; a != ""; a = nodes[a].parent {
			if j, ok := idx[a]; ok {
				out[j].Parts += direct[i]
			}
			if _, known := nodes[a]; !known {
				break
			}
		}
	}
	return out
}

// Einrückung für die Baumanzeige
func (o storageTreeOption) Indent() template.CSS {
	return template.CSS("padding-left:" + strconv.Itoa(4+o.Depth*16) + "px")
}
