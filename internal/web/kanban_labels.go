package web

// Kanban-Karten mit eigener Vorlage: Druckansicht (A4-Bogen oder eine Karte je Etikett) und
// Direktdruck auf Zebra/Dymo. Ohne Vorlage bleibt der A4-Bogen wie mitgeliefert.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strings"

	"github.com/go-chi/chi/v5"
)

// Nutzbare Fläche des A4-Bogens (10 mm Rand) und Abstand zwischen den Karten.
const (
	kanbanSheetW, kanbanSheetH, kanbanSheetGap = 190.0, 277.0, 4.0
	kanbanCardW, kanbanCardH                   = 90.0, 128.0
)

type kanbanPrintOptions struct {
	Templates []labelTemplate
	Tpl, Mode string // Tpl: "" automatisch, "std", ID; Mode: "a4" oder "single"
	Size      labelSize
	Sheets    [][]labelItem // Karten je Seite
	Std       bool          // mitgelieferte Gestaltung: die Karte bekommt einen Rahmen
	Cols      int
	DesignURL string // Link zum Designer (nur mit forms.create)
	Layout    *labelLayout
	Items     []labelItem
	FixedSize string // Größe des Etiketts im gewählten Zebra- oder DYMO-Drucker, "" = frei wählbar
}

// kanbanLabelSize: Größe der mitgelieferten Karte als eigene Etikettengröße.
func kanbanLabelSize() labelSize {
	s, _ := labelSizeFor("", kanbanCardW, kanbanCardH)
	return s
}

// kanbanDesign: Größe und Layout eines Drucks. nil = mitgelieferte Gestaltung.
func kanbanDesign(list []labelTemplate, tpl string) (labelSize, *labelLayout) {
	t := resolveLabelChoice(list, "kanban", tpl, "")
	if t == nil {
		return kanbanLabelSize(), nil
	}
	s := t.Size()
	l := t.LayoutFor(s)
	return s, &l
}

// kanbanPerSheet: Karten nebeneinander und untereinander auf A4.
func kanbanPerSheet(s labelSize) (cols, rows int) {
	cols = max(1, int((kanbanSheetW+kanbanSheetGap)/(s.W+kanbanSheetGap)))
	rows = max(1, int((kanbanSheetH+kanbanSheetGap)/(s.H+kanbanSheetGap)))
	return
}

// fitLayout: Layout gleichmäßig so verkleinern, dass es auf w × h passt (nie vergrößern).
func fitLayout(l labelLayout, from labelSize, w, h float64) labelLayout {
	k := math.Min(1, math.Min(w/from.W, h/from.H))
	out := labelLayout{Elements: append([]labelElement(nil), l.Elements...)}
	for i := range out.Elements {
		e := &out.Elements[i]
		e.X, e.Y, e.W, e.H, e.Size, e.Min, e.Th = e.X*k, e.Y*k, e.W*k, e.H*k, e.Size*k, e.Min*k, e.Th*k
	}
	return out
}

// kanbanSheetFit: ist die Vorlage größer als die Druckfläche des A4-Bogens, Karte samt Feldern
// gleichmäßig verkleinern, damit sie nicht abgeschnitten wird.
func kanbanSheetFit(s labelSize, l labelLayout) (labelSize, labelLayout) {
	f := math.Min(1, math.Min(kanbanSheetW/s.W, kanbanSheetH/s.H))
	if f >= 1 {
		return s, l
	}
	out := fitLayout(l, s, s.W*f, s.H*f)
	s.Key, s.W, s.H = "", s.W*f, s.H*f
	return s, out
}

// kanbanLabelItems: je Karte ein Etikett mit den Werten aller Felder.
func (h *Handler) kanbanLabelItems(r *http.Request, k *kanbanLoopView, only string) []labelItem {
	base := h.publicBaseURL(r)
	dash := func(s string) string { return strings.ReplaceAll(s, " › ", "-") }
	lead := ""
	if k.LeadTime > 0 {
		lead = fmt.Sprintf("%d Tage", k.LeadTime)
	}
	infra := dash(h.labelInfraPaths(r.Context(), r, []string{k.PartID})[k.PartID])
	var out []labelItem
	for _, c := range k.Cards {
		if only != "" && only != c.ID {
			continue
		}
		it := labelItem{Kind: "kanban", PartID: k.PartID, PartNumber: k.PartNumber, Name: k.PartName, URL: base + "/k/" + c.ID,
			Values: map[string]string{
				"no": fmt.Sprintf("%d/%d", c.No, k.CardCount), "name": k.PartName, "pn": k.PartNumber,
				"qty": strings.TrimSpace(k.Q(k.CardQty) + " " + k.Unit), "path": dash(k.StoragePath), "infra": infra,
				"supplier": k.SupplierName, "contract": k.ContractLabel, "lead": lead, "notes": k.Notes, "empty": kanbanEmptyHint,
			}}
		if svg, err := qrSVG(it.URL); err == nil {
			it.QR = svg
		}
		out = append(out, it)
	}
	return out
}

// kanbanPrintOptionsFor: Karten, Gestaltung und Seiten der Druckansicht; der bestätigte Druck nimmt dieselben. Zebra und
// DYMO (p) drucken immer eine Karte je Etikett, passend zum Etikett im Drucker.
func (h *Handler) kanbanPrintOptionsFor(ctx context.Context, r *http.Request, k *kanbanLoopView, q url.Values, p *printerView) kanbanPrintOptions {
	o := kanbanPrintOptions{Tpl: q.Get("tpl"), Mode: "a4"}
	if q.Get("mode") == "single" {
		o.Mode = "single"
	}
	list, err := h.listLabelTemplates(ctx, "kanban")
	if err != nil {
		componentLog("etiketten").Error().Err(err).Msg("vorlagen für kanban-karten")
	}
	o.Templates = list
	if h.canLabelDesign(r) {
		o.DesignURL = "/labels/designer?art=kanban"
		if t := resolveLabelChoice(list, "kanban", o.Tpl, ""); t != nil {
			o.DesignURL = "/labels/designer/" + t.ID
		}
	}
	size, layout := kanbanDesign(list, o.Tpl)
	target, fixed := printerLabelSize(p, false)
	if fixed {
		o.Mode, o.FixedSize = "single", target.Label
		l := defaultKindLayout("kanban", target) // ohne eigene Vorlage gleich für dieses Etikett aufteilen
		if layout != nil {
			l = fitLayout(*layout, size, target.W, target.H)
		}
		size, layout = target, &l
	}
	o.Size = size
	if layout == nil {
		l := defaultKindLayout("kanban", size)
		layout, o.Std = &l, o.Mode != "single"
	}
	if o.Mode == "a4" {
		fs, fl := kanbanSheetFit(size, *layout)
		size, o.Size, layout = fs, fs, &fl
	}
	items := h.kanbanLabelItems(r, k, q.Get("card"))
	logo := h.labelLogo()
	if p != nil { // Logo nur beim Drucken über den Browser
		logo = ""
	}
	o.Layout, o.Items = layout, items
	for i := range items {
		items[i].Parts = layout.parts(items[i], logo)
	}
	per := 1
	o.Cols = 1
	if o.Mode == "a4" {
		cols, rows := kanbanPerSheet(size)
		o.Cols, per = cols, cols*rows
	}
	for i := 0; i < len(items); i += per {
		o.Sheets = append(o.Sheets, items[i:min(i+per, len(items))])
	}
	return o
}

// stand: Daten und Gestaltung der gezeigten Karten.
func (o kanbanPrintOptions) stand() string {
	return labelStand(o.Items, labelLayouts{"kanban": o.Layout}, o.Size)
}

// kanbanPDF: dieselben Seiten wie die Druckansicht (ohne Logo) als PDF.
func (o kanbanPrintOptions) kanbanPDF(copies int) ([]byte, error) {
	if len(o.Items) == 0 {
		return nil, errors.New("keine Karten für diese Auswahl")
	}
	if o.Mode != "a4" {
		return labelsPDF(o.Items, o.Size, copies, 0, true, labelLayouts{"kanban": o.Layout})
	}
	pdf := newPDF("P", "mm", "A4", 0, 0)
	s := o.Size
	left := (210 - float64(o.Cols)*s.W - float64(o.Cols-1)*kanbanSheetGap) / 2
	for range copies {
		for _, sheet := range o.Sheets {
			pdf.AddPage()
			for i, it := range sheet {
				x := left + float64(i%o.Cols)*(s.W+kanbanSheetGap)
				y := (297-kanbanSheetH)/2 + float64(i/o.Cols)*(s.H+kanbanSheetGap)
				drawLayoutPDF(pdf, o.Layout, it, x, y)
				if o.Std {
					pdf.SetLineWidth(0.5)
					pdf.RoundedRect(x+0.25, y+0.25, s.W-0.5, s.H-0.5, 4, "1234", "D")
				}
			}
		}
	}
	var buf bytes.Buffer
	err := pdf.Output(&buf)
	return buf.Bytes(), err
}

// KanbanPrintDirectWeb: POST /procurement/kanban/{id}/print – bestätigter Druck aus der Druckansicht (label_send.go).
func (h *Handler) KanbanPrintDirectWeb(w http.ResponseWriter, r *http.Request) {
	if !h.canProcurement(r) && !h.canKanbanSetup(r) {
		writeGlobalBoardError(w, http.StatusForbidden, "keine Berechtigung")
		return
	}
	id := chi.URLParam(r, "id")
	if !uuidInPathRe.MatchString(id) {
		writeGlobalBoardError(w, http.StatusNotFound, "Regelkreis nicht gefunden")
		return
	}
	ctx := r.Context()
	_ = r.ParseForm()
	if h.labelHandGone(w, r, "kanban", true) { // Rückmeldung von DYMO: braucht weder Regelkreis noch Karten
		return
	}
	k := h.kanbanLoop(ctx, id)
	if k == nil {
		writeGlobalBoardError(w, http.StatusNotFound, "Regelkreis nicht gefunden")
		return
	}
	if !h.labelMayUse(w, r, true) {
		return
	}
	o := h.kanbanPrintOptionsFor(ctx, r, k, r.Form, h.labelSaveTarget(r, h.printersFor(r, true)))
	if len(o.Items) == 0 {
		writeGlobalBoardError(w, http.StatusBadRequest, "Keine Karten für diese Auswahl")
		return
	}
	copies, err := printCount(r.Form, "copies", "Anzahl", 1, 1, 50)
	if err != nil {
		printRefuse(w, h.requestLang(r), err)
		return
	}
	n := len(o.Items) * copies
	h.printLabelOutput(w, r, labelOutput{Count: n, Pages: true, Stale: standStale(r, o.stand()), File: safeFileName("Kanban-Karten "+k.PartNumber) + ".pdf",
		ZPL: func(z zebraSettings) string {
			var b strings.Builder
			for _, it := range o.Items {
				b.WriteString(zplLayoutLabel(o.Layout, it, o.Size, z, copies))
			}
			return b.String()
		},
		Dymo: func(t dymoLabelType, paper string) []string {
			var out []string
			for _, it := range o.Items {
				x := dymoLayoutLabel(o.Layout, it, o.Size, t, paper)
				for c := 0; c < copies; c++ {
					out = append(out, x)
				}
			}
			return out
		},
		PDF: func() ([]byte, error) { return o.kanbanPDF(copies) },
		Used: func(output string) {
			h.recordLabelUse(context.WithoutCancel(ctx), resolveLabelChoice(o.Templates, "kanban", o.Tpl, ""), output, n, getUser(r).ID)
		},
	})
}
