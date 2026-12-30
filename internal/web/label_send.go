package web

// Etiketten und Kanban-Karten: Die Druckansicht ist die Vorschau, gedruckt wird erst nach der Bestätigung (POST mit
// Kennung, print_job.go). Der Drucker ist schon in der Ansicht gewählt; bei Zebra und DYMO zeigt sie das Etikett in der
// Größe, die im Drucker liegt.

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
)

// labelTarget: der in der Druckansicht gewählte Drucker (nil = dieses Gerät). Ohne Wahl gilt der eingerichtete
// Standarddrucker: für ganze Blätter ein Netzwerkdrucker, für einzelne Etiketten Zebra, dann DYMO.
func (h *Handler) labelTarget(r *http.Request, list []labelPrintOption, sheet bool) *printerView {
	if q := r.URL.Query(); q.Has("printer") {
		return h.printerIn(r.Context(), list, q.Get("printer"))
	}
	if sheet {
		return h.printerIn(r.Context(), list, defaultPrinter(list, "network"))
	}
	return h.printerIn(r.Context(), list, defaultPrinter(list, "zebra", "dymo"))
}

// labelSaveTarget: der Drucker, für den ein Etikett bemessen wird. Beim Speichern ist es der in der Ansicht gewählte
// („fuer“) – die Datei hat dann dasselbe Format wie das Bild.
func (h *Handler) labelSaveTarget(r *http.Request, list []labelPrintOption) *printerView {
	id := r.FormValue("printer")
	if id == printTargetFile {
		id = r.FormValue("fuer")
	}
	return h.printerIn(r.Context(), list, id)
}

// printerIn: Drucker id, wenn er in der Liste der erlaubten steht.
func (h *Handler) printerIn(ctx context.Context, list []labelPrintOption, id string) *printerView {
	if id == "" || !slices.ContainsFunc(list, func(p labelPrintOption) bool { return p.ID == id }) {
		return nil
	}
	p, err := h.loadPrinter(ctx, id)
	if err != nil || !p.Enabled {
		return nil
	}
	return &p
}

// printerLabelSize: Größe des Etiketts im Zebra- oder DYMO-Drucker; false = der Drucker nimmt die gewählte Größe.
func printerLabelSize(p *printerView, upright bool) (labelSize, bool) {
	if p == nil {
		return labelSize{}, false
	}
	switch p.Kind {
	case "zebra":
		z := zebraSettingsFrom(p.Config)
		return mediaLabelSize(z.WidthMM, z.HeightMM), true
	case "dymo":
		return dymoLabelTypeByKey(p.Config["label_type"]).size(upright), true
	}
	return labelSize{}, false
}

// size: das Etikett auf dem Band, liegend oder hochkant.
func (t dymoLabelType) size(upright bool) labelSize {
	if upright {
		return mediaLabelSize(t.ShortMM, t.LongMM)
	}
	return mediaLabelSize(t.LongMM, t.ShortMM)
}

func mediaLabelSize(w, h float64) labelSize {
	s, ok := labelSizeFor("", w, h)
	if !ok { // außerhalb der Grenzen eigener Größen
		s = labelSize{W: w, H: h, Compact: h < 34, Label: fmtMM(w) + " × " + fmtMM(h) + " mm"}
	}
	return s
}

// fitTo rechnet die Vorlagen auf das Etikett des Druckers um – so, wie zplLayoutLabel und dymoLayoutLabel es tun.
func (m labelLayouts) fitTo(from, to labelSize) labelLayouts {
	out := labelLayouts{}
	for k, l := range m {
		if l != nil {
			x := scaleLayout(*l, from, to)
			for i := range x.Elements { // Zebra und DYMO drucken kein Bild
				x.Elements[i].Visible = x.Elements[i].Visible && x.Elements[i].Key != labelKeyImage
			}
			out[k] = &x
		}
	}
	return out
}

// labelMayUse: Drucker des PDH brauchen „Drucker benutzen“ (Kanban-Karten an Netzwerkdrucker ein eigenes Recht), am
// eigenen Gerät drucken und speichern nicht.
func (h *Handler) labelMayUse(w http.ResponseWriter, r *http.Request, pages bool) bool {
	id := r.FormValue("printer")
	switch id {
	case printTargetPC, printTargetFile:
		return true
	}
	right := permPrintersUse
	if isUUIDString(id) && h.db != nil {
		if p, err := h.loadPrinter(r.Context(), id); err == nil {
			right = printerRight(p.Kind, pages)
		}
	}
	if !h.hasPerm(r, right) {
		printFail(w, http.StatusForbidden, printStateFree, tr(h.requestLang(r), "keine Berechtigung"))
		return false
	}
	return true
}

// labelOutput: ein fertiger Druckauftrag in den Sprachen der Drucker; used schreibt den Verwendungsvermerk.
type labelOutput struct {
	Count int  // Etiketten samt Kopien
	Pages bool // Kanban-Karten: an Netzwerkdrucker nur mit dem Recht für Unterlagen
	File  string
	ZPL   func(z zebraSettings) string
	Dymo  func(t dymoLabelType, paper string) []string
	PDF   func() ([]byte, error)
	Used  func(output string)
	Stale bool // die gezeigte Ansicht gilt nicht mehr
}

// labelHandStep: DYMO – der Browser meldet, wie weit er ist, auch wenn sich die Daten inzwischen geändert haben. true =
// beantwortet. Das Recht am Drucker ist schon geprüft (labelMayUse).
func (h *Handler) labelHandStep(w http.ResponseWriter, r *http.Request, cards bool, used func(n int)) bool {
	if r.PostFormValue(handStep) == "" {
		return false
	}
	to, name := r.FormValue("printer"), "DYMO"
	if p, err := h.loadPrinter(r.Context(), to); err == nil {
		name = p.Name
	}
	h.printHandStep(w, r, to, name, cards, func(n int) { used(n); h.printTouch(context.WithoutCancel(r.Context()), to) })
	return true
}

// labelHandGone: die Rückmeldung zu Etiketten, deren Daten es nicht mehr gibt (leere Auswahl, gelöschter Regelkreis).
// Gedruckt sind sie trotzdem; vermerkt wird die Vorlage der Art kind.
func (h *Handler) labelHandGone(w http.ResponseWriter, r *http.Request, kind string, pages bool) bool {
	if r.PostFormValue(handStep) == "" {
		return false
	}
	return !h.labelMayUse(w, r, pages) || h.labelHandStep(w, r, pages, func(n int) {
		ctx := context.WithoutCancel(r.Context())
		list, err := h.listLabelTemplates(ctx, kind)
		if err != nil {
			componentLog("etiketten").Error().Err(err).Str("art", kind).Msg("vorlagen für den vermerk")
		}
		h.recordLabelUse(ctx, buildLabelJob([]string{kind}, map[string][]labelTemplate{kind: list}, r.Form).Used[kind], "dymo", n, getUser(r).ID)
	})
}

// labelSentText: Erfolgsmeldung – Karten bei Kanban, sonst Etiketten.
func labelSentText(lang string, cards bool, n int, name string) string {
	if cards {
		return tr(lang, "%d Karte(n) an „%s“ gesendet", n, name)
	}
	return tr(lang, "%d Etikett(en) an „%s“ gesendet", n, name)
}

// printRefuse: eine Angabe der Druckansicht ist ungültig; gesendet wurde nichts.
func printRefuse(w http.ResponseWriter, lang string, err error) {
	writeJSON(w, http.StatusBadRequest, map[string]any{"success": false, "state": printStateFree, "error": trErr(lang, err), "field": errField(err)})
}

// render erzeugt die PDF. Bilder und Datei stehen dabei ganz im Speicher, deshalb zählt sie als Ausdruck (printSlot).
func (o labelOutput) render(ctx context.Context) ([]byte, error) {
	free := printSlot(ctx)
	if free == nil {
		return nil, printReject{http.StatusServiceUnavailable, msgPrintBusy, ""}
	}
	defer free()
	return o.PDF()
}

// printLabelOutput führt den bestätigten Druck aus: genau einmal je Kennung, egal wie oft das POST kommt.
func (h *Handler) printLabelOutput(w http.ResponseWriter, r *http.Request, o labelOutput) {
	lang, to := h.requestLang(r), r.FormValue("printer")
	if !h.labelMayUse(w, r, o.Pages) {
		return
	}
	if h.labelHandStep(w, r, o.Pages, func(int) { o.Used("dymo") }) {
		return
	}
	if to == printTargetFile {
		if o.Stale {
			printFail(w, http.StatusConflict, printStateStale, tr(lang, msgPrintStale))
			return
		}
		h.printFile(w, r, o.File, func() ([]byte, error) { return o.render(r.Context()) }, func() { o.Used("pdf") })
		return
	}
	h.printOnce(w, r, to, func(ctx context.Context, again bool) (printOut, error) {
		if o.Stale {
			return printOut{}, printReject{http.StatusConflict, msgPrintStale, printStateStale}
		}
		if to == printTargetPC { // gedruckt wird gleich im Browser
			o.Used("print")
			return printOut{}, nil
		}
		p, err := h.loadPrinter(ctx, to)
		if err != nil || !p.Enabled || again && p.Kind != "dymo" {
			return printOut{}, printReject{http.StatusBadRequest, "Bitte einen aktiven Drucker wählen.", ""}
		}
		if p.Kind != "dymo" { // DYMO druckt der Browser
			free, err := printerSlot(ctx, lang, p)
			if err != nil {
				return printOut{}, err
			}
			defer free()
		}
		output := ""
		switch p.Kind {
		case "zebra":
			output = "zpl"
			err = rawSend(ctx, p.Config["host"], parsePort(p.Config["port"], "9100"), []byte(o.ZPL(zebraSettingsFrom(p.Config))))
		case "network":
			output = "pdf"
			var pdf []byte
			if pdf, err = o.render(ctx); err != nil {
				if rej := (printReject{}); errors.As(err, &rej) {
					return printOut{}, rej
				}
				componentLog("etiketten").Error().Err(err).Msg("pdf für den druck")
				return printOut{}, printReject{http.StatusInternalServerError, "Der Ausdruck konnte nicht erzeugt werden.", ""}
			}
			_, err = sendToNetworkPrinter(ctx, p.Config, "PDH "+strings.TrimSuffix(o.File, ".pdf"), pdf, 1)
		case "dymo": // das XML geht an den Browser, der es an DYMO Connect auf dem PC weitergibt; gedruckt ist damit noch nichts
			if handParam(r, handWindow) == "" {
				return printOut{}, printReject{http.StatusBadRequest, msgPrintNoJob, ""}
			}
			labels := o.Dymo(dymoLabelTypeByKey(p.Config["label_type"]), p.Config["paper_name"])
			return printOut{hand: len(labels), extra: map[string]any{"dymo": true, "printer_name": p.Config["printer_name"],
				"service_port": parsePort(p.Config["service_port"], "41951"), "labels": labels}}, nil
		}
		if err != nil {
			return printOut{}, printerFailed(lang, p.Name, err)
		}
		h.printTouch(ctx, p.ID)
		o.Used(output)
		return printOut{msg: labelSentText(lang, o.Pages, o.Count, p.Name)}, nil
	})
}

// printLabelItems druckt fertige Etiketten (Ersatzteile und Anlagen/IT-Assets) mit den Angaben der Druckansicht.
func (h *Handler) printLabelItems(w http.ResponseWriter, r *http.Request, items []labelItem) {
	_ = r.ParseForm()
	copies, start, err := labelCounts(r.Form)
	err = cmp.Or(err, labelTextErr(r.Form))
	if err != nil {
		printRefuse(w, h.requestLang(r), err)
		return
	}
	showCat := r.FormValue("cat_line") != "0"
	// Vorlage und Größe wie in der Druckansicht (label_print.go), für alle Druckwege
	job := h.labelJobFor(r.Context(), items, r.Form)
	if job.Layouts["part"].shows("infra") {
		h.fillLabelInfra(r, items)
	}
	h.printLabelOutput(w, r, labelOutput{Count: len(items) * copies, File: "Etiketten.pdf", Stale: standStale(r, labelStand(items, job.Layouts, job.Size)),
		ZPL: func(z zebraSettings) string {
			var b strings.Builder
			for _, it := range items {
				if l := job.Layouts.of(it); l != nil {
					b.WriteString(zplLayoutLabel(l, it, job.Size, z, copies))
				} else {
					b.WriteString(zplPartLabel(it, z, showCat, copies))
				}
			}
			return b.String()
		},
		Dymo: func(t dymoLabelType, paper string) []string {
			var out []string
			for _, it := range items {
				x := dymoPartLabel(it, t, paper, showCat, job.Size.upright())
				if l := job.Layouts.of(it); l != nil {
					x = dymoLayoutLabel(l, it, job.Size, t, paper)
				}
				for c := 0; c < copies; c++ {
					out = append(out, x)
				}
			}
			return out
		},
		PDF: func() ([]byte, error) {
			size, layouts := job.Size, job.Layouts
			if s, ok := printerLabelSize(h.labelSaveTarget(r, h.printersFor(r, false)), size.upright()); ok {
				size, layouts = s, layouts.fitTo(size, s)
			}
			if err := h.loadLabelImages(r.Context(), layouts); err != nil {
				return nil, err
			}
			return labelsPDF(items, size, copies, start, showCat, layouts)
		},
		Used: func(output string) {
			h.recordLabelJobUses(context.WithoutCancel(r.Context()), job, items, copies, output, getUser(r).ID)
		},
	})
}
