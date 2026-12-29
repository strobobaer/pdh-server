package web

// Kanban-Karten mit eigener Vorlage: Druckansicht (A4-Bogen oder eine Karte je Etikett) und
// Direktdruck auf Zebra/Dymo. Ohne Vorlage bleibt der A4-Bogen wie mitgeliefert.

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strings"
	"time"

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

// kanbanPrintOptionsFor: Auswahl der Druckansicht; gestaltete Seiten nur, wenn nötig.
func (h *Handler) kanbanPrintOptionsFor(ctx context.Context, r *http.Request, k *kanbanLoopView, q url.Values) kanbanPrintOptions {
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

// KanbanPrintDirectWeb: POST /procurement/kanban/{id}/print – je Karte ein Etikett auf einem
// Zebra- oder Dymo-Drucker, bei Bedarf gleichmäßig verkleinert.
func (h *Handler) KanbanPrintDirectWeb(w http.ResponseWriter, r *http.Request) {
	if (!h.canProcurement(r) && !h.canKanbanSetup(r)) || !h.hasPerm(r, "printers.use") {
		writeGlobalBoardError(w, http.StatusForbidden, "keine Berechtigung")
		return
	}
	id := chi.URLParam(r, "id")
	if !uuidInPathRe.MatchString(id) {
		writeGlobalBoardError(w, http.StatusNotFound, "Regelkreis nicht gefunden")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	k := h.kanbanLoop(ctx, id)
	if k == nil {
		writeGlobalBoardError(w, http.StatusNotFound, "Regelkreis nicht gefunden")
		return
	}
	_ = r.ParseForm()
	p, err := h.loadPrinter(ctx, r.FormValue("printer"))
	if err != nil || !p.Enabled || (p.Kind != "zebra" && p.Kind != "dymo") {
		writeGlobalBoardError(w, http.StatusBadRequest, "Bitte einen aktiven Zebra- oder Dymo-Drucker wählen")
		return
	}
	items := h.kanbanLabelItems(r, k, r.FormValue("card"))
	if len(items) == 0 {
		writeGlobalBoardError(w, http.StatusBadRequest, "Keine Karten für diese Auswahl")
		return
	}
	list, err := h.listLabelTemplates(ctx, "kanban")
	if err != nil {
		componentLog("etiketten").Error().Err(err).Msg("vorlagen für kanban-karten")
		writeGlobalBoardError(w, http.StatusInternalServerError, "Die Vorlagen konnten nicht geladen werden.")
		return
	}
	size, layout := kanbanDesign(list, r.FormValue("tpl"))
	// Ohne eigene Vorlage gleich für das Etikett des Druckers aufteilen, statt die große Karte zu verkleinern
	layoutFor := func(target labelSize) labelLayout {
		if layout == nil {
			return defaultKindLayout("kanban", target)
		}
		return fitLayout(*layout, size, target.W, target.H)
	}
	copies := clampInt(r.FormValue("copies"), 1, 1, 50)
	if p.Kind == "dymo" {
		t := dymoLabelTypeByKey(p.Config["label_type"])
		target := labelSize{W: t.LongMM, H: t.ShortMM}
		l := layoutFor(target)
		var labels []string
		for _, it := range items {
			x := dymoLayoutLabel(&l, it, target, t, p.Config["paper_name"])
			for c := 0; c < copies; c++ {
				labels = append(labels, x)
			}
		}
		_, _ = h.db.Exec(ctx, `UPDATE printers SET last_print_at = NOW() WHERE id::text = $1`, p.ID)
		h.recordLabelUse(ctx, resolveLabelChoice(list, "kanban", r.FormValue("tpl"), ""), "dymo", len(items)*copies, getUser(r).ID)
		writeJSON(w, http.StatusOK, map[string]any{"success": true, "dymo": true, "printer_name": p.Config["printer_name"],
			"service_port": parsePort(p.Config["service_port"], "41951"), "labels": labels})
		return
	}
	z := zebraSettingsFrom(p.Config)
	target := labelSize{W: z.WidthMM, H: z.HeightMM}
	l := layoutFor(target)
	var zpl strings.Builder
	for _, it := range items {
		zpl.WriteString(zplLayoutLabel(&l, it, target, z, copies))
	}
	if err := rawSend(ctx, p.Config["host"], parsePort(p.Config["port"], "9100"), []byte(zpl.String())); err != nil {
		writeGlobalBoardError(w, http.StatusBadGateway, "Druck auf „"+p.Name+"“ fehlgeschlagen: "+err.Error())
		return
	}
	_, _ = h.db.Exec(ctx, `UPDATE printers SET last_print_at = NOW() WHERE id::text = $1`, p.ID)
	h.recordLabelUse(ctx, resolveLabelChoice(list, "kanban", r.FormValue("tpl"), ""), "zpl", len(items)*copies, getUser(r).ID)
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "message": fmt.Sprintf("%d Etikett(en) an „%s“ gesendet", len(items)*copies, p.Name)})
}
