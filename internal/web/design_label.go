package web

// Profil Etikett des gemeinsamen Designers (Paket 3, 0.82.353; Entwurf docs/superpowers/specs/2026-12-22-folien-designer-design.md).
// Etikettenvorlagen sind Dokumente der Arten label.part, label.asset, label.it und label.kanban (label_docs.go). Die Seite
// /design/d/{id}/edit gestaltet sie auf der Zeichenfläche des Kerns: Felder der Art mit Beispielwerten, Freitext, Linie, Kasten,
// Barcode (Code 128), QR-Code und Logo, Drehung in 90°-Schritten, Größe frei oder aus der Liste, Vorschau je Drucker (Zebra
// 203/300 dpi, DYMO, PDF) mit Hinweisen. Gespeichert wird wie im alten Editor über saveLabelTemplate (Prüfung, neue Revision, Stand
// gegen gleichzeitiges Speichern). Der alte Editor (/labels/designer/{id}) bleibt erreichbar; mit dem Rückfall-Schalter
// „forms.fallback.label_editor“ führen alle Links wieder dorthin.
//
// Rechte: Gestalten und Speichern verlangen das bisherige Recht der Etiketten (forms.labels überall) UND design.edit am Dokument
// (die Migration 438 hat beides den bisherigen Inhabern gegeben, niemand wird ausgesperrt, niemand bekommt mehr).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/go-chi/chi/v5"
	"rsc.io/qr"

	"pdh/internal/modules/document"
)

const (
	settingLabelEditorFallback = "forms.fallback.label_editor"
	designLabelPage            = "design-label"
	designLabelMaxBody         = 256 << 10
)

// labelEditorLegacy: true = Etiketten im alten Editor gestalten.
func (h *Handler) labelEditorLegacy(ctx context.Context) bool {
	return h.labelsLegacy(ctx) || h.appSetting(ctx, settingLabelEditorFallback, "0") == "1"
}

// labelEditHref: wohin „Bearbeiten“ einer Etikettenvorlage führt – auf die Zeichenfläche des Designers, im Rückfall oder ohne
// das Recht zum Gestalten dort in den alten Editor.
func (h *Handler) labelEditHref(r *http.Request, id string) string {
	if h.labelEditorLegacy(r.Context()) || !h.hasPermEverywhere(r, permDesignEdit) {
		return "/labels/designer/" + id
	}
	return "/design/d/" + id + "/edit"
}

// DesignEdit: GET /design/d/{id}/edit – je nach Art des Dokuments die Zeichenfläche der Folie oder des Etiketts.
func (h *Handler) DesignEdit(w http.ResponseWriter, r *http.Request) {
	if id := chi.URLParam(r, "id"); isUUIDString(id) && h.db != nil {
		if doc, err := h.docStore().Get(r.Context(), h.db, id); err == nil {
			switch {
			case document.IsLabel(document.Kind(doc.Kind)):
				h.DesignLabelEdit(w, r)
				return
			case document.IsFill(document.Kind(doc.Kind)):
				h.DesignFormEdit(w, r)
				return
			case document.DesignKind(document.Kind(doc.Kind)) != "":
				h.DesignDocEdit(w, r)
				return
			}
		}
	}
	h.DesignSlideEdit(w, r)
}

// designLabelDoc: Dokument und Vorlage, wenn die Person sie gestalten darf; sonst Fehlerantwort.
func (h *Handler) designLabelDoc(w http.ResponseWriter, r *http.Request, asJSON bool) (*document.Document, labelTemplate, bool) {
	lang := h.requestLang(r)
	fail := func(status int, msg string) (*document.Document, labelTemplate, bool) {
		if asJSON {
			writeJSON(w, status, map[string]any{"error": tr(lang, msg)})
		} else {
			http.Error(w, tr(lang, msg), status)
		}
		return nil, labelTemplate{}, false
	}
	id := chi.URLParam(r, "id")
	if !isUUIDString(id) {
		return fail(http.StatusNotFound, "Das Dokument gibt es nicht.")
	}
	doc, err := h.docStore().Get(r.Context(), h.db, id)
	if err != nil || !document.IsLabel(document.Kind(doc.Kind)) || !h.designHas(r, permDesignView, doc) {
		return fail(http.StatusNotFound, "Das Dokument gibt es nicht.")
	}
	if !h.canLabelDesign(r) || !h.designHas(r, permDesignEdit, doc) {
		return fail(http.StatusForbidden, "Dir fehlt das Recht, Etiketten zu gestalten.")
	}
	if h.labelsLegacy(r.Context()) {
		return fail(http.StatusConflict, "Die Etiketten laufen gerade im Rückfall auf die alten Vorlagen; der Designer ist dafür nicht da.")
	}
	t, err := h.getLabelDoc(r.Context(), id)
	if err != nil {
		return fail(http.StatusNotFound, "Das Dokument gibt es nicht.")
	}
	return doc, t, true
}

// qrPathData: QR-Code als Pfad (wie qrSVG) für die Zeichenfläche: Pfad „d“ und Kantenlänge samt Ruhezone.
func qrPathData(text string) (string, int, bool) {
	code, err := qr.Encode(text, qr.M)
	if err != nil {
		return "", 0, false
	}
	const quiet = 4
	var b strings.Builder
	for y := 0; y < code.Size; y++ {
		for x := 0; x < code.Size; {
			if !code.Black(x, y) {
				x++
				continue
			}
			run := 1
			for x+run < code.Size && code.Black(x+run, y) {
				run++
			}
			fmt.Fprintf(&b, "M%d %dh%dv1h-%dz", x+quiet, y+quiet, run, run)
			x += run
		}
	}
	return b.String(), code.Size + 2*quiet, true
}

// labelSamplePath: Beispielpfad des QR-Codes je Art.
func labelSamplePath(kind string) string {
	switch kind {
	case "part":
		return "/inventory/00000000-0000-0000-0000-000000000000/booking"
	case "kanban":
		return "/k/00000000-0000-0000-0000-000000000000"
	}
	return "/a/00000000-0000-0000-0000-000000000000"
}

// labelSampleValues: Beispieltexte der Felder der Art (Lagerplatz: ein echtes, sichtbares Teil, falls vorhanden).
func (h *Handler) labelSampleValues(r *http.Request, kind, part string) map[string]string {
	sample := map[string]string{}
	for _, f := range labelFieldsFor(kind) {
		sample[f.Key] = f.Sample
	}
	if kind == "part" {
		h.samplePart(r, part, sample)
	}
	return sample
}

type designLabelData struct {
	BaseData
	Boot      map[string]any
	Name      string
	KindLabel string
	PrintURL  string
	HideOld   bool // Alte Editoren ausgeblendet (design_migrate.go)
}

// DesignLabelEdit: GET /design/d/{id}/edit für Etiketten – die Zeichenfläche.
func (h *Handler) DesignLabelEdit(w http.ResponseWriter, r *http.Request) {
	doc, t, ok := h.designLabelDoc(w, r, false)
	if !ok {
		return
	}
	if h.labelEditorLegacy(r.Context()) {
		http.Redirect(w, r, "/labels/designer/"+doc.ID+"?alt=1", http.StatusSeeOther)
		return
	}
	lang := h.requestLang(r)
	l, size := t.Layout(), t.Size()
	var fields []map[string]string
	for _, f := range labelFieldsFor(t.Kind) {
		fields = append(fields, map[string]string{"key": f.Key, "label": tr(lang, f.Label)})
	}
	var sizes []map[string]any
	for _, s := range labelSizes {
		if s.Sheet {
			continue
		}
		sizes = append(sizes, map[string]any{"key": s.Key, "label": s.Label, "w": s.W, "h": s.H})
	}
	boot := map[string]any{
		"id": doc.ID, "name": t.Name, "kind": t.Kind, "version": labelVersion(t.UpdatedAt),
		"size": map[string]any{"key": size.Key, "w": size.W, "h": size.H}, "sizes": sizes, "elements": l.Elements, "fields": fields, "insert": h.designInsertBoot(lang, doc),
		"sample": h.labelSampleValues(r, t.Kind, r.URL.Query().Get("part")), "logo": h.labelLogo(),
		"limits": map[string]float64{"minW": labelMinW, "maxW": labelMaxW, "minH": labelMinH, "maxH": labelMaxH},
		"urls": map[string]string{"save": "/design/d/" + doc.ID + "/label-save", "preview": "/design/d/" + doc.ID + "/label-preview"},
	}
	if d, n, ok := qrPathData(h.publicBaseURL(r) + labelSamplePath(t.Kind)); ok {
		boot["qr"] = map[string]any{"d": d, "n": n}
	}
	d := designLabelData{BaseData: h.baseData(r, designLabelPage, "Etikett gestalten", "Design"), Boot: boot, Name: t.Name, KindLabel: tr(lang, labelKindLabel(t.Kind))}
	if t.Kind == "part" {
		d.PrintURL = "/inventory/labels?tpl=" + url.QueryEscape(doc.ID)
	}
	d.HideOld = h.oldEditorsHidden(r.Context())
	h.attachDesignLabelFrame(r, &d.BaseData, doc.ID, d.HideOld)
	h.render(w, "design_label", d)
}

// attachDesignLabelFrame: Menüband der Zeichenfläche (kein Baum).
func (h *Handler) attachDesignLabelFrame(r *http.Request, b *BaseData, docID string, hideOld bool) {
	if b == nil || !b.NewFrame {
		return
	}
	l := func(s string) string { return tr(b.Lang, s) }
	acts := pageActs{Std: defaultStd(b, tplDetail)}
	why := l("Gestaltet und gespeichert wird mit den Knöpfen über der Zeichenfläche.")
	acts.Std.Item[stdNew] = stdItem{Why: why}
	acts.Std.Item[stdSave] = stdItem{Why: why}
	acts.Std.Item[stdCancel] = stdItem{Why: why}
	acts.Band = []ribbonGroup{
		{Label: l("Design"), Items: []ribbonItem{{Key: "design-back", Label: l("Arbeitsplatz"), Icon: "ti-palette", Href: "/design?art=label&doc=" + docID}}},
		{Label: l("Etiketten"), Items: []ribbonItem{
			{Key: "design-labels", Label: l("Vorlagenliste"), Icon: "ti-tags", Href: "/labels/designer", Tip: l("Alle Etikettenvorlagen, Kopien und Standards")},
		}},
	}
	if !hideOld {
		acts.Band[1].Items = append(acts.Band[1].Items, ribbonItem{Key: "design-old", Label: l("Alter Editor"), Icon: "ti-table", Href: "/labels/designer/" + docID + "?alt=1", Tip: l("Das Etikett im bisherigen Editor öffnen")})
	}
	attachAreaFrame(b, &areaFrame{Key: designLabelPage, Acts: acts})
}

// DesignLabelSave: POST /design/d/{id}/label-save – wie der alte Editor (Name, Größe, Elemente, Stand), neue Revision.
func (h *Handler) DesignLabelSave(w http.ResponseWriter, r *http.Request) {
	doc, _, ok := h.designLabelDoc(w, r, true)
	if !ok {
		return
	}
	lang := h.requestLang(r)
	if h.protoStandIn(r) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": tr(lang, msgProtoStandIn)})
		return
	}
	var in struct {
		Name     string         `json:"name"`
		Size     string         `json:"size"`
		W        float64        `json:"w"`
		H        float64        `json:"h"`
		Elements []labelElement `json:"elements"`
		Version  string         `json:"version"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, designLabelMaxBody)).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": tr(lang, "Die Eingabe ist ungültig.")})
		return
	}
	s, ok := labelSizeFor(in.Size, in.W, in.H)
	if !ok {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": h.errText(r, errLabelSize)})
		return
	}
	if in.Version == "" {
		writeJSON(w, http.StatusConflict, map[string]any{"error": h.errText(r, errLabelStale), "conflict": true})
		return
	}
	version, err := h.saveLabelTemplate(r.Context(), doc.ID, in.Name, s, in.Elements, getUser(r).ID, in.Version)
	if err != nil {
		status := http.StatusBadRequest
		switch {
		case errors.Is(err, errLabelGone):
			status = http.StatusNotFound
		case errors.Is(err, errLabelStale):
			status = http.StatusConflict
		}
		writeJSON(w, status, map[string]any{"error": h.errText(r, err), "conflict": status == http.StatusConflict})
		return
	}
	componentLog("etiketten").Info().Str("vorlage", doc.ID).Str("von", getUser(r).ID).Msg("vorlage im designer gespeichert")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "version": version})
}

// DesignLabelPreview: POST /design/d/{id}/label-preview – Vorschau je Drucker für den Stand auf der Zeichenfläche (ohne zu speichern).
func (h *Handler) DesignLabelPreview(w http.ResponseWriter, r *http.Request) {
	doc, t, ok := h.designLabelDoc(w, r, true)
	if !ok {
		return
	}
	lang := h.requestLang(r)
	var in struct {
		Size     string         `json:"size"`
		W        float64        `json:"w"`
		H        float64        `json:"h"`
		Elements []labelElement `json:"elements"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, designLabelMaxBody)).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": tr(lang, "Die Eingabe ist ungültig.")})
		return
	}
	s, ok := labelSizeFor(in.Size, in.W, in.H)
	if !ok {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": h.errText(r, errLabelSize)})
		return
	}
	l := labelLayout{Elements: in.Elements}
	l.sanitizeFor(t.Kind, s)
	it := labelItem{Kind: t.Kind, URL: h.publicBaseURL(r) + labelSamplePath(t.Kind), Values: h.labelSampleValues(r, t.Kind, "")}
	_ = doc
	writeJSON(w, http.StatusOK, map[string]any{"profiles": labelPreviewProfiles(lang, l, s, it)})
}
