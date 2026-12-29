package web

// Etiketten und Kanban-Karten: Die Druckansicht ist die Vorschau, gedruckt wird erst nach der Bestätigung (POST mit
// Kennung, print_job.go). Der Drucker ist schon in der Ansicht gewählt; bei Zebra und DYMO zeigt sie das Etikett in der
// Größe, die im Drucker liegt.

import (
	"context"
	"errors"
	"net/http"
	"strings"
)

// labelTarget: der in der Druckansicht gewählte Drucker (nil = dieses Gerät).
func (h *Handler) labelTarget(r *http.Request) *printerView {
	id := r.URL.Query().Get("printer")
	if !isUUIDString(id) || h.db == nil || h.Mirror().On || !h.hasPerm(r, "printers.use") {
		return nil
	}
	p, err := h.loadPrinter(r.Context(), id)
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
	var w, hgt float64
	switch p.Kind {
	case "zebra":
		z := zebraSettingsFrom(p.Config)
		w, hgt = z.WidthMM, z.HeightMM
	case "dymo":
		t := dymoLabelTypeByKey(p.Config["label_type"])
		w, hgt = t.LongMM, t.ShortMM
		if upright {
			w, hgt = hgt, w
		}
	default:
		return labelSize{}, false
	}
	s, ok := labelSizeFor("", w, hgt)
	if !ok { // außerhalb der Grenzen eigener Größen
		s = labelSize{W: w, H: hgt, Compact: hgt < 34, Label: fmtMM(w) + " × " + fmtMM(hgt) + " mm"}
	}
	return s, true
}

// fitTo rechnet die Vorlagen auf das Etikett des Druckers um – so, wie zplLayoutLabel und dymoLayoutLabel es tun.
func (m labelLayouts) fitTo(from, to labelSize) labelLayouts {
	out := labelLayouts{}
	for k, l := range m {
		if l != nil {
			x := scaleLayout(*l, from, to)
			out[k] = &x
		}
	}
	return out
}

// labelMayUse: Drucker des PDH brauchen „Drucker benutzen“, am eigenen Gerät drucken und speichern nicht.
func (h *Handler) labelMayUse(w http.ResponseWriter, r *http.Request) bool {
	switch r.FormValue("printer") {
	case printTargetPC, printTargetFile:
		return true
	}
	if !h.hasPerm(r, "printers.use") {
		writeGlobalBoardError(w, http.StatusForbidden, tr(h.requestLang(r), "keine Berechtigung"))
		return false
	}
	return true
}

// labelOutput: ein fertiger Druckauftrag in den Sprachen der Drucker; used schreibt den Verwendungsvermerk.
type labelOutput struct {
	Count int // Etiketten samt Kopien
	File  string
	ZPL   func(z zebraSettings) string
	Dymo  func(t dymoLabelType, paper string) []string
	PDF   func() ([]byte, error)
	Used  func(output string)
}

// printLabelOutput führt den bestätigten Druck aus: genau einmal je Kennung, egal wie oft das POST kommt.
func (h *Handler) printLabelOutput(w http.ResponseWriter, r *http.Request, o labelOutput) {
	lang, to := h.requestLang(r), r.FormValue("printer")
	if !h.labelMayUse(w, r) {
		return
	}
	if to == printTargetFile {
		h.printFile(w, r, o.File, o.PDF, func() { o.Used("pdf") })
		return
	}
	h.printOnce(w, r, to, func(ctx context.Context) (string, map[string]any, error) {
		if to == printTargetPC { // gedruckt wird gleich im Browser
			o.Used("print")
			return "", nil, nil
		}
		p, err := h.loadPrinter(ctx, to)
		if err != nil || !p.Enabled {
			return "", nil, printReject{http.StatusBadRequest, "Bitte einen aktiven Drucker wählen."}
		}
		output, extra := "", map[string]any(nil)
		msg := tr(lang, "%d Etikett(en) an „%s“ gesendet", o.Count, p.Name)
		switch p.Kind {
		case "zebra":
			output = "zpl"
			err = rawSend(ctx, p.Config["host"], parsePort(p.Config["port"], "9100"), []byte(o.ZPL(zebraSettingsFrom(p.Config))))
		case "network":
			output = "pdf"
			var pdf []byte
			if pdf, err = o.PDF(); err != nil {
				componentLog("etiketten").Error().Err(err).Msg("pdf für den druck")
				return "", nil, printReject{http.StatusInternalServerError, "Der Ausdruck konnte nicht erzeugt werden."}
			}
			err = sendToNetworkPrinter(ctx, p.Config, "PDH "+strings.TrimSuffix(o.File, ".pdf"), pdf, 1)
		case "dymo": // das XML geht an den Browser, der es an DYMO Connect auf dem PC weitergibt
			output = "dymo"
			extra = map[string]any{"dymo": true, "printer_name": p.Config["printer_name"],
				"service_port": parsePort(p.Config["service_port"], "41951"),
				"labels":       o.Dymo(dymoLabelTypeByKey(p.Config["label_type"]), p.Config["paper_name"])}
		}
		if err != nil {
			return "", nil, errors.New(tr(lang, "Druck auf „%s“ fehlgeschlagen: %s.", p.Name, strings.TrimSuffix(err.Error(), ".")))
		}
		h.printTouch(ctx, p.ID)
		o.Used(output)
		return msg, extra, nil
	})
}

// printLabelItems druckt fertige Etiketten (Ersatzteile und Anlagen/IT-Assets) mit den Angaben der Druckansicht.
func (h *Handler) printLabelItems(w http.ResponseWriter, r *http.Request, items []labelItem) {
	copies := clampInt(r.FormValue("copies"), 1, 1, 50)
	showCat := r.FormValue("cat_line") != "0"
	// Vorlage und Größe wie in der Druckansicht (label_print.go), für alle Druckwege
	job := h.labelJobFor(r.Context(), items, r.Form)
	if job.Layouts["part"].shows("infra") {
		h.fillLabelInfra(r, items)
	}
	h.printLabelOutput(w, r, labelOutput{Count: len(items) * copies, File: "Etiketten.pdf",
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
				x := dymoPartLabel(it, t, paper, showCat)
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
			return labelsPDF(items, job.Size, copies, clampInt(r.FormValue("start"), 0, 0, 40), showCat, job.Layouts)
		},
		Used: func(output string) {
			h.recordLabelJobUses(context.WithoutCancel(r.Context()), job, items, copies, output, getUser(r).ID)
		},
	})
}
