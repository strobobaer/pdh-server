package web

// Zentraler Etiketten-Designer: Liste der Vorlagen (/labels/designer), Bearbeiten
// (/labels/designer/{id}) und die Aktionen dazu. Ansehen, Anlegen und Ändern verlangt
// „Etiketten gestalten“ (forms.labels, überall), Löschen zusätzlich den Bereichsadministrator der Art – beides überall,
// weil Vorlagen für das ganze Unternehmen gelten.

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
)

// permLabelsDesign: Etiketten gestalten (seit D5 das eigene Recht forms.labels; Migration 410 hat die Zeilen
// von labels.design 1:1 übernommen). Es gilt überall, weil Vorlagen für das ganze Unternehmen gelten.
const permLabelsDesign = "forms.labels"

// labelDeletePerm: Recht zum Löschen je Art (Bereichsadministrator).
var labelDeletePerm = map[string]string{"part": "inventory.admin", "kanban": "inventory.admin", "asset": "infrastructure.admin", "it": "it.admin", "tool": permToolingAdmin}

func (h *Handler) canLabelDesign(r *http.Request) bool {
	return h.hasPermEverywhere(r, permLabelsDesign)
}

func (h *Handler) canLabelDelete(r *http.Request, kind string) bool {
	p := labelDeletePerm[kind]
	return p != "" && h.canLabelDesign(r) && h.hasPermEverywhere(r, p)
}

type labelTemplateRow struct {
	ID, Name, SizeLabel    string
	IsDefault, SizeDefault bool
	Changed                string
}

type labelTemplateGroup struct {
	Key, Label string
	CanDelete  bool
	HasDefault bool
	Rows       []labelTemplateRow
}

type LabelTemplatesPageData struct {
	BaseData
	Groups         []labelTemplateGroup
	Sizes          []labelSize
	Kind           string // aufgeklappte Art (?art=)
	Message, Error string
	Pending        bool // alte Vorlagen warten noch auf die Übernahme als Dokumente
}

// LabelTemplatesPage: GET /labels/designer[?art=part|asset|it|kanban]
func (h *Handler) LabelTemplatesPage(w http.ResponseWriter, r *http.Request) {
	if !h.canLabelDesign(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	q := r.URL.Query()
	d := LabelTemplatesPageData{
		BaseData: h.baseData(r, "labels-designer", "Etiketten-Designer", "Verwaltung"),
		Sizes:    allLabelSizes(), Message: q.Get("msg"), Error: q.Get("err"),
	}
	if labelKindLabel(q.Get("art")) != "" {
		d.Kind = q.Get("art")
	}
	d.Pending = h.labelsPending(r.Context())
	list, err := h.listLabelTemplates(r.Context(), "")
	if err != nil {
		componentLog("etiketten").Error().Err(err).Msg("vorlagen laden")
		d.Error = "Die Vorlagen konnten nicht geladen werden."
	}
	for _, k := range labelKinds {
		g := labelTemplateGroup{Key: k.Key, Label: k.Label, CanDelete: h.canLabelDelete(r, k.Key)}
		for _, t := range list {
			if t.Kind != k.Key {
				continue
			}
			row := labelTemplateRow{ID: t.ID, Name: t.Name, SizeLabel: t.Size().Label, IsDefault: t.IsDefault, SizeDefault: t.SizeDefault,
				Changed: t.UpdatedAt.Local().Format("02.01.2006 15:04")}
			if t.UpdatedBy != "" {
				row.Changed += " · " + t.UpdatedBy
			}
			g.HasDefault = g.HasDefault || t.IsDefault
			g.Rows = append(g.Rows, row)
		}
		d.Groups = append(d.Groups, g)
	}
	h.render(w, "label_templates", d)
}

// labelSizeFromForm: size = festes Format, "custom" (w/h in mm) oder leer (nil).
func labelSizeFromForm(size, w, h string) (*labelSize, error) {
	switch size {
	case "":
		return nil, nil
	case "custom":
		num := func(v string) float64 {
			f, err := strconv.ParseFloat(strings.ReplaceAll(strings.TrimSpace(v), ",", "."), 64)
			if err != nil {
				return 0
			}
			return f
		}
		size = ""
		s, ok := labelSizeFor(size, num(w), num(h))
		if !ok {
			return nil, errLabelSize
		}
		return &s, nil
	}
	s, ok := labelSizeFor(size, 0, 0)
	if !ok {
		return nil, errLabelSize
	}
	return &s, nil
}

func labelListURL(kind string, key, msg string) string {
	v := url.Values{}
	if kind != "" {
		v.Set("art", kind)
	}
	if msg != "" {
		v.Set(key, msg)
	}
	return "/labels/designer?" + v.Encode()
}

// labelBack: wohin eine Etiketten-Aktion aus dem Design-Arbeitsplatz (back=design) zurückführt. Jeder andere Wert gilt nicht,
// so kann back nie zu einer frei gewählten Adresse umleiten.
func labelBack(r *http.Request, kind, id string) (string, bool) {
	if r.FormValue("back") != "design" {
		return "", false
	}
	if kind == "" { // die Vorlage ließ sich nicht laden
		return designLink("", ""), true
	}
	return designLink("label."+kind, id), true
}

// labelResultURL: Ziel nach einer Aktion mit Meldung (key msg oder err) – Arbeitsplatz oder Liste der Vorlagen.
func labelResultURL(r *http.Request, kind, id, key, msg string) string {
	to, ok := labelBack(r, kind, id)
	if !ok {
		return labelListURL(kind, key, msg)
	}
	sep := "?"
	if strings.Contains(to, "?") {
		sep = "&"
	}
	return to + sep + url.Values{key: {msg}}.Encode()
}

// LabelTemplateCreateWeb: POST /labels/designer – neu (from leer: Nachbildung der
// mitgelieferten Gestaltung) oder Kopie einer Vorlage (from = ID).
func (h *Handler) LabelTemplateCreateWeb(w http.ResponseWriter, r *http.Request) {
	if !h.canLabelDesign(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	kind, from := r.FormValue("kind"), r.FormValue("from")
	s, err := labelSizeFromForm(r.FormValue("size"), r.FormValue("w"), r.FormValue("h"))
	var id string
	if err == nil {
		id, err = h.copyLabelTemplate(r.Context(), kind, from, r.FormValue("name"), s, getUser(r).ID)
	}
	if err != nil {
		http.Redirect(w, r, labelResultURL(r, kind, from, "err", h.errText(r, err)), http.StatusSeeOther)
		return
	}
	componentLog("etiketten").Info().Str("vorlage", id).Str("von", getUser(r).ID).Msg("vorlage angelegt")
	to := "/labels/designer/" + id
	if _, ok := labelBack(r, kind, id); ok {
		to = "/design/d/" + id + "/edit"
	}
	http.Redirect(w, r, to, http.StatusSeeOther)
}

// labelAction: Vorlage laden, Recht prüfen, ausführen und zur Liste zurück.
func (h *Handler) labelAction(w http.ResponseWriter, r *http.Request, del bool, done string, run func(ctx context.Context, t labelTemplate) error) {
	if !h.canLabelDesign(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	ctx := r.Context()
	t, err := h.getLabelTemplate(ctx, chi.URLParam(r, "id"))
	if err == nil {
		if del && !h.canLabelDelete(r, t.Kind) {
			http.Error(w, "keine berechtigung", http.StatusForbidden)
			return
		}
		err = run(ctx, t)
	}
	if err != nil {
		http.Redirect(w, r, labelResultURL(r, t.Kind, t.ID, "err", h.errText(r, err)), http.StatusSeeOther)
		return
	}
	componentLog("etiketten").Info().Str("vorlage", t.ID).Str("name", t.Name).Str("aktion", done).Str("von", getUser(r).ID).Msg("vorlage geändert")
	back := t.ID
	if del {
		back = "" // die Vorlage gibt es nicht mehr
	}
	http.Redirect(w, r, labelResultURL(r, t.Kind, back, "msg", tr(h.requestLang(r), done)), http.StatusSeeOther)
}

// LabelTemplateRenameWeb: POST /labels/designer/{id}/rename
func (h *Handler) LabelTemplateRenameWeb(w http.ResponseWriter, r *http.Request) {
	h.labelAction(w, r, false, "Vorlage umbenannt.", func(ctx context.Context, t labelTemplate) error {
		return h.renameLabelTemplate(ctx, t.ID, r.FormValue("name"), getUser(r).ID)
	})
}

// LabelTemplateDefaultWeb: POST /labels/designer/{id}/default (on=1 setzen, on=0 aufheben)
func (h *Handler) LabelTemplateDefaultWeb(w http.ResponseWriter, r *http.Request) {
	h.labelAction(w, r, false, "Standardvorlage gespeichert.", func(ctx context.Context, t labelTemplate) error {
		return h.setLabelDefault(ctx, t.ID, r.FormValue("on") != "0")
	})
}

// LabelTemplateClearSizeWeb: POST /labels/designer/{id}/clear-size – „Vorgabe aufheben“.
func (h *Handler) LabelTemplateClearSizeWeb(w http.ResponseWriter, r *http.Request) {
	h.labelAction(w, r, false, "Vorgabe aufgehoben.", func(ctx context.Context, t labelTemplate) error {
		return h.clearLabelSizeDefault(ctx, t.ID)
	})
}

// LabelTemplateDeleteWeb: POST /labels/designer/{id}/delete
func (h *Handler) LabelTemplateDeleteWeb(w http.ResponseWriter, r *http.Request) {
	h.labelAction(w, r, true, "Vorlage gelöscht.", func(ctx context.Context, t labelTemplate) error {
		return h.deleteLabelTemplate(ctx, t.ID)
	})
}

// LabelTemplateSaveWeb: POST /labels/designer/{id}/save – JSON {name, size, w, h, elements};
// size leer = eigene Größe w × h.
func (h *Handler) LabelTemplateSaveWeb(w http.ResponseWriter, r *http.Request) {
	if !h.canLabelDesign(r) {
		completionJSON(w, http.StatusForbidden, map[string]any{"error": "Keine Berechtigung."})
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
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&in); err != nil {
		completionJSON(w, http.StatusBadRequest, map[string]any{"error": "ungültige Daten"})
		return
	}
	s, ok := labelSizeFor(in.Size, in.W, in.H)
	if !ok {
		completionJSON(w, http.StatusBadRequest, map[string]any{"error": h.errText(r, errLabelSize)})
		return
	}
	id := chi.URLParam(r, "id")
	if in.Version == "" { // ohne Stand kein Speichern (sonst wären fremde Änderungen weg)
		completionJSON(w, http.StatusConflict, map[string]any{"error": h.errText(r, errLabelStale)})
		return
	}
	version, err := h.saveLabelTemplate(r.Context(), id, in.Name, s, in.Elements, getUser(r).ID, in.Version)
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, errLabelGone) {
			status = http.StatusNotFound
		} else if errors.Is(err, errLabelStale) {
			status = http.StatusConflict
		}
		completionJSON(w, status, map[string]any{"error": h.errText(r, err)})
		return
	}
	componentLog("etiketten").Info().Str("vorlage", id).Str("von", getUser(r).ID).Msg("vorlage gespeichert")
	completionJSON(w, http.StatusOK, map[string]any{"success": true, "version": version})
}

// LabelDesignerLegacyWeb: GET /inventory/labels/designer – alte Adresse.
func (h *Handler) LabelDesignerLegacyWeb(w http.ResponseWriter, r *http.Request) {
	if size := r.URL.Query().Get("size"); size != "" && h.canLabelDesign(r) {
		var id string
		q := `SELECT id::text FROM documents WHERE kind = 'label.part' AND size_default AND size_key = $1 AND archived_at IS NULL`
		if h.labelsLegacy(r.Context()) {
			q = `SELECT id::text FROM label_templates WHERE kind = 'part' AND size_default AND size_key = $1`
		}
		if h.db.QueryRow(r.Context(), q, size).Scan(&id) == nil {
			http.Redirect(w, r, "/labels/designer/"+id, http.StatusSeeOther)
			return
		}
	}
	http.Redirect(w, r, "/labels/designer?art=part", http.StatusSeeOther)
}
