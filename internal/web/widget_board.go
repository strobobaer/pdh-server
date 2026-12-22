package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
)

// widgetBoard: ein Widget-Raster (Startseite, später das Cockpit der Core-Einstellungen).
// Das Raster selbst (Katalog, Ziehen, Speichern) ist für alle Boards gleich; ein Board legt nur
// fest, welche Widgets es gibt, unter welcher Adresse es liegt und wo die Zusammenstellung steht.
type widgetBoard struct {
	Key        string // "start" | "cockpit"
	Base       string // "/dashboard" | "/core/settings/cockpit"
	Defs       []WidgetDef
	Categories []string
	Default    func() []WidgetInstance
	// Load: Zusammenstellung der Person (eigene → Vorgabe).
	Load func(h *Handler, ctx context.Context, uid string) []WidgetInstance
	// Store: Zusammenstellung speichern; nil = zurücksetzen (wieder die Vorgabe).
	Store func(h *Handler, ctx context.Context, uid string, list []WidgetInstance) error
}

// startBoard: die Startseite (users.dashboard_widgets).
var startBoard = widgetBoard{
	Key:        "start",
	Base:       "/dashboard",
	Defs:       widgetDefs,
	Categories: widgetCategories,
	Default:    defaultWidgets,
	Load: func(h *Handler, ctx context.Context, uid string) []WidgetInstance {
		return h.userWidgets(ctx, uid)
	},
	Store: func(h *Handler, ctx context.Context, uid string, list []WidgetInstance) error {
		if list == nil {
			_, err := h.db.Exec(ctx, `UPDATE users SET dashboard_widgets = NULL WHERE id = $1::uuid`, uid)
			return err
		}
		data, _ := json.Marshal(list)
		_, err := h.db.Exec(ctx, `UPDATE users SET dashboard_widgets = $1::jsonb WHERE id = $2::uuid`, string(data), uid)
		return err
	},
}

func (wb widgetBoard) def(t string) (WidgetDef, bool) {
	for _, d := range wb.Defs {
		if d.Type == t {
			return d, true
		}
	}
	return WidgetDef{}, false
}

// sanitizeWidgetsFor prüft eine vom Browser gesendete Zusammenstellung für ein Board.
func sanitizeWidgetsFor(wb widgetBoard, in []WidgetInstance) ([]WidgetInstance, error) {
	if len(in) > maxWidgets {
		return nil, fmt.Errorf("höchstens %d Widgets", maxWidgets)
	}
	seen, single := map[string]bool{}, map[string]bool{}
	var out []WidgetInstance
	for i, w := range in {
		d, ok := wb.def(w.Type)
		if !ok || (d.Single && single[d.Type]) {
			continue
		}
		single[d.Type] = true
		if w.ID == "" || len(w.ID) > 40 || seen[w.ID] {
			w.ID = fmt.Sprintf("w%d%d", time.Now().UnixNano()%1e9, i)
		}
		seen[w.ID] = true
		if w.Size < 1 || w.Size > 4 {
			w.Size = d.Size
		}
		cfg := map[string]string{}
		switch d.Config {
		case "links":
			cfg["links"] = cleanLinks(w.Config["links"])
		case "note":
			note := w.Config["note"]
			if len([]rune(note)) > 2000 {
				note = string([]rune(note)[:2000])
			}
			cfg["note"] = note
		case "docs":
			cleanDocConfig(w.Config, cfg)
		case "qarea":
			if a := strings.TrimSpace(w.Config["area"]); quickAreaKnown(a) {
				cfg["area"] = a
			}
		case "mstl":
			if sc := timelineScope(w.Config["scope"]); sc != "" {
				cfg["scope"] = sc
			}
			if m := w.Config["months"]; m == "3" || m == "6" || m == "12" {
				cfg["months"] = m
			}
		case "vorg":
			if k := widgetArtText(map[string]string{"art": w.Config["art"]}); k != "" {
				cfg["art"] = k
			}
			if t := widgetDaysText(map[string]string{"tage": w.Config["tage"]}); t != "" {
				cfg["tage"] = t
			}
			if w.Config["zaehler"] == "0" {
				cfg["zaehler"] = "0"
			}
		case "grafana":
			grafanaCleanConfig(w.Config, cfg)
		case "watch":
			if b := strings.TrimSpace(w.Config["board"]); b != "" && len(b) <= 40 && strings.Trim(b, "0123456789abcdef-") == "" {
				cfg["board"] = b
			}
			if w.Config["only"] == "1" {
				cfg["only"] = "1"
			}
		}
		if t := strings.TrimSpace(w.Config["title"]); t != "" {
			if len([]rune(t)) > 40 {
				t = string([]rune(t)[:40])
			}
			cfg["title"] = t
		}
		if bg := w.Config["bg"]; widgetBgOK(bg) {
			cfg["bg"] = bg
		}
		if d := w.Config["dev"]; widgetDevOK(d) {
			cfg["dev"] = d
		}
		if len(cfg) > 0 {
			w.Config = cfg
		} else {
			w.Config = nil
		}
		out = append(out, w)
	}
	// Lage im Zwölf-Spalten-Raster: prüfen, einrasten, Lücken schließen.
	return layoutWidgets(out), nil
}

// widgetViewsFor: die Kacheln der Person samt Katalog (nur erlaubte Widgets) und als JSON.
func (h *Handler) widgetViewsFor(r *http.Request, wb widgetBoard, can func(string) bool) ([]DashboardWidgetView, []WidgetCatalogGroup, string) {
	var views []DashboardWidgetView
	for _, w := range wb.Load(h, r.Context(), getUser(r).ID) {
		d, ok := wb.def(w.Type)
		if !ok || !can(d.Perm) {
			continue
		}
		lang := h.requestLang(r)
		d.Name, d.Desc = tr(lang, d.Name), tr(lang, d.Desc)
		if d.Config == "vorg" {
			d.Name = tr(lang, widgetTitle(w.Config))
		}
		title := d.Name
		if t := w.Config["title"]; t != "" {
			title = t
		}
		views = append(views, DashboardWidgetView{WidgetInstance: w, Def: d, Title: title})
	}
	var cat []WidgetCatalogGroup
	for _, c := range wb.Categories {
		lang := h.requestLang(r)
		g := WidgetCatalogGroup{Name: tr(lang, c)}
		for _, d := range wb.Defs {
			if d.Category == c && can(d.Perm) {
				d.Name, d.Desc = tr(lang, d.Name), tr(lang, d.Desc)
				g.Items = append(g.Items, d)
			}
		}
		if len(g.Items) > 0 {
			cat = append(cat, g)
		}
	}
	if g := h.tplCatalogGroup(r, wb.def, can); g != nil {
		cat = append(cat, *g)
	}
	data, _ := json.Marshal(views)
	return views, cat, string(data)
}

// widgetFragment: GET <Base>/w/{id} – Inhalt eines Widgets.
func (h *Handler) widgetFragment(w http.ResponseWriter, r *http.Request, wb widgetBoard, can func(string) bool) {
	id := chi.URLParam(r, "id")
	uid := getUser(r).ID
	var inst *WidgetInstance
	for _, x := range wb.Load(h, r.Context(), uid) {
		if x.ID == id {
			x := x
			inst = &x
			break
		}
	}
	// Vorschau aus dem Katalog: <Base>/w/new?type=…
	if inst == nil && id == "new" {
		if d, ok := wb.def(r.URL.Query().Get("type")); ok {
			inst = &WidgetInstance{ID: "new", Type: d.Type, Size: d.Size}
			applyWidgetTemplate(inst, r.URL.Query().Get("tpl")) // Vorschau einer Vorlage (widget_templates.go)
		}
	}
	if inst == nil {
		h.renderFragment(w, "dw-body", widgetBody{Err: tr(h.requestLang(r), "Widget nicht gefunden – bitte Seite neu laden."), Lang: h.requestLang(r)})
		return
	}
	d, _ := wb.def(inst.Type)
	if !can(d.Perm) {
		h.renderFragment(w, "dw-body", widgetBody{Def: d, Err: tr(h.requestLang(r), "Keine Berechtigung."), Lang: h.requestLang(r)})
		return
	}
	ctx := r.Context()
	if inst.Type == "quickstart" { // Kacheln sehen wie das Menü: mit allen Merkmalen des Rahmens (quickstart.go)
		base := h.baseData(r, "dashboard", "", "")
		ctx = context.WithValue(ctx, quickBaseKey{}, &base)
	}
	data, err := d.load(h, ctx, uid, *inst, can)
	b := widgetBody{Def: d, Inst: *inst, Data: data, Lang: h.requestLang(r), Feed: h.frameOf(r)}
	if err != nil {
		b.Err = tr(b.Lang, "Konnte nicht geladen werden.")
		componentLog("system").Warn().Err(err).Str("widget", inst.Type).Msg("dashboard-widget")
	}
	h.renderFragment(w, "dw-body", b)
}

// widgetsSave: POST <Base>/widgets (JSON-Liste; leer = Standard).
func (h *Handler) widgetsSave(w http.ResponseWriter, r *http.Request, wb widgetBoard) {
	uid := getUser(r).ID
	w.Header().Set("Content-Type", "application/json")
	fail := func(err error) {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": err.Error()})
	}
	if uid == "" {
		fail(errors.New("nicht angemeldet"))
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 256<<10))
	if err != nil {
		fail(err)
		return
	}
	var req struct {
		Reset   bool             `json:"reset"`
		Widgets []WidgetInstance `json:"widgets"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		fail(errors.New("ungültige Daten"))
		return
	}
	if req.Reset {
		err = wb.Store(h, r.Context(), uid, nil)
	} else {
		list, e := sanitizeWidgetsFor(wb, req.Widgets)
		if e != nil {
			fail(e)
			return
		}
		if list == nil {
			list = []WidgetInstance{}
		}
		err = wb.Store(h, r.Context(), uid, list)
	}
	if err != nil {
		fail(err)
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"success": true})
}
