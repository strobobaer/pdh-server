package web

// Aushang mit Anlagen-QR in A5, A4 und A3 (hochkant): Bildfläche für ein eigenes Bild, der QR-Code auf einem Schild, darunter
// Freitext, Anlage, Linie und Gerät. Der Aushang ist eine gewöhnliche Etikettenvorlage der Art „Anlage“; dazu kommen hier die
// Blattgrößen, das Element „Bild“, der Freitext beim Drucken und die Ebenen aus dem Anlagenbaum.

import (
	"bytes"
	"context"
	"fmt"
	"html/template"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/go-pdf/fpdf"

	"pdh/internal/core/imaging"
	"pdh/internal/modules/document"
)

// posterSizes: ganze Blätter hochkant. Nicht in labelSizes, denn die sind Rollen und Bögen.
var posterSizes = []labelSize{
	{Key: "a5", Label: "A5 hoch (148 × 210 mm)", W: 148, H: 210},
	{Key: "a4", Label: "A4 hoch (210 × 297 mm)", W: 210, H: 297},
	{Key: "a3", Label: "A3 hoch (297 × 420 mm)", W: 297, H: 420},
}

// allLabelSizes: alle Formate, die eine Vorlage haben kann.
func allLabelSizes() []labelSize { return append(slices.Clone(labelSizes), posterSizes...) }

// poster: ein ganzes Blatt (A5 bis A3).
func (s labelSize) poster() bool {
	return slices.ContainsFunc(posterSizes, func(p labelSize) bool { return p.Key == s.Key })
}

// labelMaxPt: größte Schrift in pt; auf ganzen Blättern mehr als auf Etiketten (wie maxPt in pdh-designer-label.js).
func labelMaxPt(s labelSize) float64 {
	if math.Min(s.W, s.H) >= 148 {
		return 72
	}
	return 40
}

// posterLayout: der Aushang in A4, auf die Größe s umgerechnet. Die Maße des Schilds sind Anteile eines Bilds im Seitenverhältnis
// einer A-Seite (877 × 1241): Schild 475–840 × 435–800, QR-Code samt Ruhezone 500–815 × 460–775, Bildende bei 1041.
func posterLayout(s labelSize) labelLayout {
	a4 := labelSizeByKey("a4")
	const k = 210.0 / 877
	text := func(key string, y, h, pt float64, lines int, bold bool) labelElement {
		return labelElement{Key: key, X: 8, Y: y, W: 194, H: h, Size: pt, Min: 4, Lines: lines, Bold: bold, Align: "center", Visible: true}
	}
	return scaleLayout(labelLayout{Elements: []labelElement{
		{Key: labelKeyBox, ID: "schild", Name: "Schildrahmen", X: 475 * k, Y: 435 * k, W: 365 * k, H: 365 * k, Th: 1, Lines: 1, Visible: true},
		{Key: labelKeyImage, ID: "bild", Name: "Bild", X: 0, Y: 0, W: a4.W, H: a4.H, Lines: 1, Visible: true},
		{Key: "qr", X: 500 * k, Y: 460 * k, W: 315 * k, H: 315 * k, Visible: true},
		text("text", 250.5, 12.5, 18, 6, false),
		text("anlage", 263.5, 14, 36, 5, true),
		text("linie", 278, 7, 18, 3, false),
		text("geraet", 285.3, 7, 18, 3, false),
	}}, a4, s)
}

// ── Bild ──────────────────────────────────────────────────────

// labelKeyImage: eigenes Bild aus den Bildern der Vorlage (doc_assets).
const labelKeyImage = "image"

// labelImages: Arten, die ein Bild tragen dürfen (gedruckt über /a/labels).
func labelImages(kind string) bool { return kind == "asset" || kind == "it" }

// labelImageFits: Einpassen (Vorgabe), Füllen, Strecken.
var labelImageFits = []string{"", "cover", "fill"}

// imageUnder: das eingepasste Bild, zu dem Element i gehört – es selbst oder das, auf dem seine Mitte liegt.
func (l labelLayout) imageUnder(i int) *labelElement {
	e := l.Elements[i]
	x, y := e.X+e.W/2, e.Y+e.H/2
	for j := range l.Elements {
		m := &l.Elements[j]
		if m.Key != labelKeyImage || m.Fit != "" || e.Key == labelKeyImage && i != j {
			continue
		}
		if i == j || m.Visible && x >= m.X && x <= m.X+m.W && y >= m.Y && y <= m.Y+m.H {
			return m
		}
	}
	return nil
}

const labelImageURL = "/a/labels/bild/"

// cleanImage: nur gültige Angaben, nichts außerhalb eines Bilds.
func (e *labelElement) cleanImage() {
	if e.Key != labelKeyImage || !document.ValidAssetID(e.Asset) {
		e.Asset = ""
	}
	if e.Key != labelKeyImage || !slices.Contains(labelImageFits, e.Fit) {
		e.Fit = ""
	}
}

func (e labelElement) imagePart(css string) (labelPart, bool) {
	if e.Asset == "" {
		return labelPart{}, false
	}
	fit := e.Fit
	if fit == "" {
		fit = "contain"
	}
	return labelPart{Kind: "html", Style: template.CSS(css), HTML: template.HTML(fmt.Sprintf(
		`<img src="%s%s" alt="" style="display:block;width:100%%;height:100%%;object-fit:%s;background:#fff">`, labelImageURL, e.Asset, fit))}, true
}

// labelImage: das Bild fertig für die PDF.
type labelImage struct {
	jpg  []byte
	w, h float64
}

// setImage bereitet das Bild vor: aufrecht, Durchsichtiges auf Weiß, auch aus WebP. 3500 Punkte sind auf A3 gut 200 dpi.
func (e *labelElement) setImage(data []byte) error {
	jpg, size, err := imaging.Upright(data, 3500)
	if err != nil {
		return err
	}
	e.img = &labelImage{jpg, float64(size.X), float64(size.Y)}
	return nil
}

func (e labelElement) drawImage(p *fpdf.Fpdf, x, y float64) {
	if e.img == nil {
		return
	}
	opt := fpdf.ImageOptions{ImageType: "JPG"}
	if p.GetImageInfo(e.Asset) == nil {
		p.RegisterImageOptionsReader(e.Asset, opt, bytes.NewReader(e.img.jpg))
	}
	p.SetFillColor(255, 255, 255)
	p.Rect(x, y, e.W, e.H, "F")
	w, h := e.W, e.H
	switch k := math.Min(e.W/e.img.w, e.H/e.img.h); e.Fit {
	case "fill":
	case "cover":
		k = math.Max(e.W/e.img.w, e.H/e.img.h)
		w, h = e.img.w*k, e.img.h*k
	default:
		w, h = e.img.w*k, e.img.h*k
	}
	p.ClipRect(x, y, e.W, e.H, false)
	p.ImageOptions(e.Asset, x+(e.W-w)/2, y+(e.H-h)/2, w, h, false, opt, 0, "")
	p.ClipEnd()
}

// loadLabelImages lädt die Bilder der benutzten Vorlagen für die PDF. Fehlt eines, wird nicht gedruckt.
func (h *Handler) loadLabelImages(ctx context.Context, m labelLayouts) error {
	for _, l := range m {
		if l == nil {
			continue
		}
		for i := range l.Elements {
			e := &l.Elements[i]
			if e.Key != labelKeyImage || e.Asset == "" || !e.Visible || e.img != nil {
				continue
			}
			a, err := h.docStore().GetAsset(ctx, h.db, e.Asset)
			if err != nil {
				return err
			}
			if err := e.setImage(a.Data); err != nil {
				return err
			}
		}
	}
	return nil
}

// AssetLabelImageWeb: GET /a/labels/bild/{id} – das Bild einer Etikettenvorlage für die Druckvorschau. Wer Etiketten druckt, braucht
// dafür kein Recht am Design; andere Dokumente gibt dieser Weg nicht heraus.
func (h *Handler) AssetLabelImageWeb(w http.ResponseWriter, r *http.Request) {
	a, err := h.docStore().GetAsset(r.Context(), h.db, chi.URLParam(r, "id"))
	if err == nil {
		var doc *document.Document
		if doc, err = h.docStore().Get(r.Context(), h.db, a.DocumentID); err == nil && (!document.IsLabel(document.Kind(doc.Kind)) || !labelImages(labelKindOfDoc(doc.Kind))) {
			err = document.ErrAssetFound
		}
	}
	if err != nil {
		http.Error(w, tr(h.requestLang(r), "Das Bild gibt es nicht."), http.StatusNotFound)
		return
	}
	writeDocAsset(w, a)
}

func writeDocAsset(w http.ResponseWriter, a *document.Asset) {
	hd := w.Header()
	hd.Set("Content-Type", a.Mime)
	hd.Set("Content-Length", strconv.Itoa(len(a.Data)))
	hd.Set("X-Content-Type-Options", "nosniff")
	hd.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	hd.Set("Content-Disposition", "inline")
	hd.Set("Cache-Control", "private, max-age=3600")
	_, _ = w.Write(a.Data)
}

// ── Freitext beim Drucken ─────────────────────────────────────

const (
	labelTextParam    = "text"
	labelPrintTextMax = 200
)

// labelPrintText: der beim Drucken eingegebene Freitext; false = keine Angabe, es gilt der Text der Vorlage.
func labelPrintText(q url.Values) (string, bool) {
	return printSafeNL(q.Get(labelTextParam)), q.Has(labelTextParam)
}

// labelTextErr: zu langer Freitext wird abgelehnt, nie still gekürzt.
func labelTextErr(q url.Values) error {
	if t, _ := labelPrintText(q); len([]rune(t)) > labelPrintTextMax {
		return inField(labelTextParam, trErrorf("Freitext: höchstens %d Zeichen.", labelPrintTextMax))
	}
	return nil
}

// setText ersetzt den Freitext der Vorlage.
func (l *labelLayout) setText(t string) {
	for i := range l.Elements {
		if l.Elements[i].Key == "text" {
			l.Elements[i].Text = t
		}
	}
}

// labelPrintNote: Freitextfeld der Druckansicht.
type labelPrintNote struct {
	Text, Default string
	Max           int
}

// printNote: das Feld erscheint, wenn eine benutzte Vorlage den Freitext zeigt.
func (j labelJob) printNote(q url.Values) *labelPrintNote {
	for _, k := range labelKinds {
		if !labelImages(k.Key) || !j.Layouts[k.Key].shows("text") {
			continue
		}
		n := &labelPrintNote{Max: labelPrintTextMax}
		if t := j.Used[k.Key]; t != nil {
			for _, e := range t.Elements {
				if e.Key == "text" {
					n.Default = e.Text
				}
			}
		}
		n.Text = n.Default
		if t, ok := labelPrintText(q); ok {
			n.Text = t
		}
		return n
	}
	return nil
}

// ── Ebenen aus dem Anlagenbaum ────────────────────────────────

type assetNode struct{ Name, Type string }

// assetLevels: Anlage, Linie und Gerät eines Objekts; chain beginnt beim Objekt und geht nach oben.
//   - Linie: das Objekt selbst oder die nächste Linie darüber.
//   - Anlage: die nächste Anlage, Trockenkammer oder technische Gebäudeanlage darüber; gibt es keine, das Objekt selbst, wenn es
//     weder Linie noch Gerät ist.
//   - Gerät: das Objekt selbst, wenn es unter einer Anlage hängt oder seiner Art nach ein Gerät ist.
//
// Eine Ebene, die es nicht gibt, bleibt leer; kein Name steht doppelt.
func assetLevels(chain []assetNode) (anlage, linie, geraet string) {
	if len(chain) == 0 {
		return
	}
	for _, n := range chain {
		if n.Type == "line" {
			linie = n.Name
			break
		}
	}
	self := chain[0]
	for _, n := range chain[1:] {
		if n.Type == "plant" || n.Type == "drying_chamber" || n.Type == "building_system" {
			anlage = n.Name
			break
		}
	}
	switch self.Type {
	case "line":
	case "device", "pressure_device", "hydraulic_unit", "hose", "vehicle", "trailer":
		geraet = self.Name
	default:
		if anlage == "" {
			anlage = self.Name
		} else {
			geraet = self.Name
		}
	}
	return
}

func (it labelItem) setLevels(chain []assetNode) {
	it.Values["anlage"], it.Values["linie"], it.Values["geraet"] = assetLevels(chain)
}

// assetChains: je Anlage der Weg vom Objekt bis zur obersten Ebene.
func (h *Handler) assetChains(ctx context.Context, ids []string) (map[string][]assetNode, error) {
	rows, err := h.db.Query(ctx, `WITH RECURSIVE up AS (
			SELECT id AS start, parent_id, name::text AS name, type::text AS type, 0 AS depth FROM infrastructure WHERE id = ANY($1::uuid[])
			UNION ALL
			SELECT up.start, p.parent_id, p.name::text, p.type::text, up.depth + 1 FROM infrastructure p JOIN up ON p.id = up.parent_id WHERE up.depth < 30)
		SELECT start::text, name, type FROM up ORDER BY start, depth`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]assetNode{}
	for rows.Next() {
		var id string
		var n assetNode
		if err := rows.Scan(&id, &n.Name, &n.Type); err != nil {
			return nil, err
		}
		n.Name = strings.TrimSpace(n.Name)
		out[id] = append(out[id], n)
	}
	return out, rows.Err()
}
