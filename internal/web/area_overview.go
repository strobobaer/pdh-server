package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
)

// Übersicht eines Bereichs (0.90.0, Rastervorlage je Bereich): Jeder Bereich der Bereichsleiste
// außer Start (dort ist die Startseite) und Verwaltung (dort das Cockpit der Core-Einstellungen)
// hat unter /uebersicht/<bereich> ein Widget-Raster wie die Startseite. Die Zusammenstellung
// steht je Person in user_widget_layouts (page = 'bereich-<bereich>'); ohne eigene gilt die
// Firmenvorgabe (app_settings defaults.widgets.bereich.<bereich>), sonst die Vorgabe im Programm.
// Jedes Widget prüft sein Recht und zeigt nur, was die Person in ihrer Abteilung sieht – das
// Anzeigerecht des Bereichs blendet nur aus (area_rights.go). Nur im neuen Rahmen.

// overviewBand: Stand der Übersicht für das Menüband (page_actions.go).
type overviewBand struct {
	Area string // Schlüssel des Bereichs
	Firm bool   // darf die Firmenvorgabe setzen (Oberflächen-Vorgaben überall)
}

// errOverviewNotSaved: Fehlertext beim Speichern – nie der Wortlaut der Datenbank.
var errOverviewNotSaved = errors.New("nicht gespeichert")

// areaOverviewKnown: hat der Bereich eine Übersicht?
func areaOverviewKnown(key string) bool {
	return key == overviewUsersKey || key != "start" && key != "verwaltung" && quickAreaKnown(key)
}

// overviewDefs: der Katalog der Startseite ohne die Widgets, die Daten der Startseite selbst
// brauchen (Tabelle und Zeitstrahl der offenen Vorgänge lesen die Liste der Seite).
var overviewDefs = func() []WidgetDef {
	var out []WidgetDef
	for _, d := range widgetDefs {
		if d.Type != "vg_table" && d.Type != "vg_timeline" {
			out = append(out, d)
		}
	}
	return out
}()

// overviewDefaultTypes: Vorgabe im Programm je Bereich (Typ, Breite 1–4, Bereich für Schnellstart).
var overviewDefaultTypes = map[string][]string{
	"vorgaenge":  {"stat_faults", "stat_tickets", "stat_maintenance", "stat_my_tasks", "list_faults", "list_mine", "list_downtimes", "list_planned_stops", "list_setups", "list_overhauls"},
	"anlagen":    {"stat_plant_state", "stat_faults", "stat_tickets", "stat_maintenance", "stat_obligations", "list_plant_hot", "list_downtimes", "list_obligations", "list_faults", "list_planned_stops", "list_chamber_failures", "list_it", "list_it_deletions", "list_esppdh"},
	"betriebsmittel": {"stat_equipment_state", "list_equipment_hot", "list_equipment_due", "list_equipment_captured", "quickstart"},
	"werkzeuge":  {"stat_tooling", "stat_tooling_parts", "stat_tooling_stats", "list_tooling_due", "list_tooling_waiting", "list_tooling_heads", "list_tooling_orders", "list_tooling_costs", "list_tooling_changes", "list_tooling_unplanned", "quickstart"},
	"material":   {"stat_stock", "stat_purchases", "list_stock", "list_purchases", "quickstart"},
	"messmittel": {"stat_gauges", "list_gauges", "quickstart"},
	"labor":      {"stat_lab", "list_lab", "list_lab_flow", "quickstart"},
	"planung":    {"stat_maintenance", "stat_my_hours", "my_calendar", "list_maintenance", "list_maint_paused", "my_shifts", "list_projects", "list_milestones", "list_overhauls", "list_budget", "list_resources"},
	"wissen":     {"quickstart", "stat_obligations", "list_obligations", "list_legal", "list_legal_company"},
	"daten":      {"quickstart", "chart_trend"},
	"dienste":    {"quickstart", "list_vault"},
	"design":     {"quickstart"},
	// Benutzerverwaltung (users_widgets.go)
	overviewUsersKey: {"stat_users", "stat_users_never", "list_users_open", "list_users_dept", "list_users_role", "list_users_recent"},
}

// overviewDefault: Vorgabe im Programm eines Bereichs.
func overviewDefault(key string) []WidgetInstance {
	var out []WidgetInstance
	for i, t := range overviewDefaultTypes[key] {
		d, ok := widgetDef(t)
		if !ok {
			continue
		}
		w := WidgetInstance{ID: fmt.Sprintf("u%d", i+1), Type: t, Size: d.Size}
		if t == "quickstart" {
			w.Config = map[string]string{"area": key}
		}
		out = append(out, w)
	}
	return out
}

func overviewPage(key string) string    { return "bereich-" + key }
func overviewFirmKey(key string) string { return "defaults.widgets.bereich." + key }

// overviewBoard: das Raster eines Bereichs.
func overviewBoard(key string) widgetBoard {
	return widgetBoard{
		Key:        overviewPage(key),
		Base:       "/uebersicht/" + key,
		Defs:       overviewDefs,
		Categories: widgetCategories,
		Default:    func() []WidgetInstance { return overviewDefault(key) },
		Load: func(h *Handler, ctx context.Context, uid string) []WidgetInstance {
			list, err := overviewLoadErr(h, ctx, key, uid)
			if err != nil {
				componentLog("system").Warn().Err(err).Str("bereich", key).Msg("übersicht laden")
				return layoutWidgets(overviewDefault(key))
			}
			return list
		},
		Store: func(h *Handler, ctx context.Context, uid string, list []WidgetInstance) error {
			return overviewStore(h, ctx, key, uid, list)
		},
	}
}

// overviewLoadErr: eigene Zusammenstellung → Firmenvorgabe → Vorgabe im Programm; ein Lesefehler
// kommt zurück (für „Als Standard für alle“ darf nie die Vorgabe still an die Stelle treten).
func overviewLoadErr(h *Handler, ctx context.Context, key, uid string) ([]WidgetInstance, error) {
	if h.db != nil && uid != "" {
		var own []byte
		var firm *string
		if err := h.db.QueryRow(ctx, `SELECT (SELECT widgets FROM user_widget_layouts WHERE user_id = $1::uuid AND page = $2),
			(SELECT value FROM app_settings WHERE key = $3)`, uid, overviewPage(key), overviewFirmKey(key)).Scan(&own, &firm); err != nil {
			return nil, err
		}
		var list []WidgetInstance
		if len(own) > 0 && json.Unmarshal(own, &list) == nil {
			return layoutWidgets(list), nil
		}
		list = nil
		if firm != nil && strings.TrimSpace(*firm) != "" && json.Unmarshal([]byte(*firm), &list) == nil {
			return layoutWidgets(list), nil
		}
	}
	return layoutWidgets(overviewDefault(key)), nil
}

// overviewStore: eigene Zusammenstellung speichern; nil = zurücksetzen (Zeile löschen).
func overviewStore(h *Handler, ctx context.Context, key, uid string, list []WidgetInstance) error {
	if h.db == nil {
		return errOverviewNotSaved
	}
	var err error
	if list == nil {
		_, err = h.db.Exec(ctx, `DELETE FROM user_widget_layouts WHERE user_id = $1::uuid AND page = $2`, uid, overviewPage(key))
	} else {
		data, _ := json.Marshal(list)
		_, err = h.db.Exec(ctx, `INSERT INTO user_widget_layouts (user_id, page, widgets) VALUES ($1::uuid, $2, $3::jsonb)
			ON CONFLICT (user_id, page) DO UPDATE SET widgets = EXCLUDED.widgets, updated_at = now()`, uid, overviewPage(key), string(data))
	}
	if err != nil {
		componentLog("system").Error().Err(err).Str("user", uid).Str("bereich", key).Msg("übersicht speichern")
		return errOverviewNotSaved
	}
	return nil
}

// overviewKey: Bereich aus der Adresse; "" = keiner mit Übersicht.
func overviewKey(r *http.Request) string {
	if k := chi.URLParam(r, "area"); areaOverviewKnown(k) {
		return k
	}
	return ""
}

// overviewUserOK: angemeldete Person, kein Terminal und keine Kurzsitzung am Leitstand – nur sie
// hat eine eigene Zusammenstellung.
func overviewUserOK(r *http.Request) bool {
	u := getUser(r)
	return u != nil && u.ID != "" && !u.IsSystemUser && !isBoardVisit(r)
}

// AreaOverviewData: Seite „Übersicht“ eines Bereichs (Vorlage area_overview).
type AreaOverviewData struct {
	BaseData
	AreaLabel     string
	Widgets       []DashboardWidgetView
	WidgetCatalog []WidgetCatalogGroup
	WatchBoards   []watchBoard
	ProjectOpts   []UserOption
	WidgetBase    string
}

// AreaOverviewPage: GET /uebersicht/{area}.
func (h *Handler) AreaOverviewPage(w http.ResponseWriter, r *http.Request) {
	key := overviewKey(r)
	if key == "" || !overviewUserOK(r) {
		http.Redirect(w, r, "/", http.StatusFound)
		return
	}
	// Die Übersicht der Benutzerverwaltung gehört zum Bereich Verwaltung und nur zu „Benutzer
	// verwalten“; ohne das Recht gilt die Liste (dort sehen Vorgesetzte ihr Team).
	area := key
	if key == overviewUsersKey {
		if !h.canManageUsers(r) {
			http.Redirect(w, r, "/users", http.StatusFound)
			return
		}
		area = "verwaltung"
	}
	// Bereich der Leiste aus ?bereich= (nav_areas.go), damit Reiter und Schnellstart passen
	r2 := r.Clone(r.Context())
	q := r2.URL.Query()
	q.Set("bereich", area)
	r2.URL.RawQuery = q.Encode()
	b := h.baseData(r2, "uebersicht", "", "")
	if !b.NewFrame {
		http.Redirect(w, r, "/", http.StatusFound)
		return
	}
	label := ""
	for _, a := range b.Rail.Areas {
		if a.Key == key {
			label = a.Label
		}
	}
	if key == overviewUsersKey {
		label = tr(b.Lang, "Benutzerverwaltung")
	}
	// ohne Recht bleibt der Bereich Betriebsmittel leer: wie seine Seiten 403
	if label == "" && key == "betriebsmittel" && !h.canViewEquipment(r) {
		http.Error(w, tr(b.Lang, "Keine Berechtigung."), http.StatusForbidden)
		return
	}
	if label == "" && key == "werkzeuge" && !h.hasPerm(r, permToolingView) {
		http.Error(w, tr(b.Lang, "Keine Berechtigung."), http.StatusForbidden)
		return
	}
	if label == "" { // Bereich ausgeblendet oder leer
		http.Redirect(w, r, "/", http.StatusFound)
		return
	}
	b.Title = label + " – " + tr(b.Lang, "Übersicht")
	b.Overview = &overviewBand{Area: key, Firm: h.hasPermEverywhere(r, permUIDefaults)}
	b.Ribbon = ribbonFor(&b)
	wb := overviewBoard(key)
	d := AreaOverviewData{BaseData: b, AreaLabel: label, WidgetBase: wb.Base}
	d.Widgets, d.WidgetCatalog, _ = h.widgetViewsFor(r, wb, h.canFn(r))
	if h.canViewInfra(r) {
		d.WatchBoards = h.watchBoards(r.Context(), getUser(r).ID, h.canManageWatch(r))
	}
	d.ProjectOpts = h.timelineProjectOptions(r)
	if key == "anlagen" && h.canViewInfra(r) { // der Anlagenbaum bleibt links
		nodes := h.infraTreeFor(r)
		v := buildInfraTree(infraTreeInput{Nodes: nodes, All: nodes, Lang: d.Lang})
		v.View = "detail"
		d.InfraFrame = &infraFrame{Page: "overview", Tree: &v}
	}
	if key == "betriebsmittel" { // der Gerätebaum bleibt links
		h.attachEquipmentOverviewFrame(r, &d.BaseData)
	}
	if key == "werkzeuge" { // der Werkzeugbaum bleibt links
		h.attachToolingOverviewFrame(r, &d.BaseData)
	}
	h.render(w, "area_overview", d)
}

// AreaOverviewWidgetWeb: GET /uebersicht/{area}/w/{id} – Inhalt eines Widgets (lädt je Kachel
// für sich; Recht des Widgets wie auf der Startseite).
func (h *Handler) AreaOverviewWidgetWeb(w http.ResponseWriter, r *http.Request) {
	key := overviewKey(r)
	if key == "" || !overviewUserOK(r) {
		http.Error(w, tr(h.requestLang(r), "Keine Berechtigung."), http.StatusForbidden)
		return
	}
	h.widgetFragment(w, r, overviewBoard(key), h.canFn(r))
}

// AreaOverviewSaveWeb: POST /uebersicht/{area}/widgets – eigene Zusammenstellung
// (JSON wie die Startseite; {"reset":true} = wieder die Vorgabe).
func (h *Handler) AreaOverviewSaveWeb(w http.ResponseWriter, r *http.Request) {
	key := overviewKey(r)
	if key == "" || !overviewUserOK(r) {
		http.Error(w, tr(h.requestLang(r), "Keine Berechtigung."), http.StatusForbidden)
		return
	}
	h.widgetsSave(w, r, overviewBoard(key))
}

// AreaOverviewDefaultWeb: POST /uebersicht/{area}/default – „Als Standard für alle“ (action=set:
// die eigene Zusammenstellung wird Firmenvorgabe, die eigene Zeile entfällt) bzw. Werksvorgabe
// (action=reset). Nur mit Oberflächen-Vorgaben überall (Gate-Regel in perm_gate.go).
func (h *Handler) AreaOverviewDefaultWeb(w http.ResponseWriter, r *http.Request) {
	lang := h.requestLang(r)
	key := overviewKey(r)
	if key == "" || !overviewUserOK(r) || !h.hasPermEverywhere(r, permUIDefaults) {
		http.Error(w, tr(lang, "Keine Berechtigung."), http.StatusForbidden)
		return
	}
	_ = r.ParseForm()
	action := r.FormValue("action")
	if action != "set" && action != "reset" {
		http.Error(w, tr(lang, "Ungültige Anfrage."), http.StatusBadRequest)
		return
	}
	if h.db == nil {
		http.Error(w, tr(lang, "Nicht gespeichert."), http.StatusInternalServerError)
		return
	}
	ctx := r.Context()
	u := getUser(r)
	value, info := "", ""
	if action == "set" {
		list, err := overviewLoadErr(h, ctx, key, u.ID)
		if err != nil {
			componentLog("konfiguration").Error().Err(err).Str("bereich", key).Msg("übersicht-vorgabe lesen")
			http.Error(w, tr(lang, "Nicht gespeichert."), http.StatusInternalServerError)
			return
		}
		data, _ := json.Marshal(list)
		value = string(data)
		info = time.Now().Format("02.01.2006 15:04") + " von " + strings.TrimSpace(u.FirstName+" "+u.LastName)
	}
	if err := h.overviewSetDefault(ctx, key, u.ID, value, info, action == "set"); err != nil {
		componentLog("konfiguration").Error().Err(err).Str("bereich", key).Msg("übersicht-vorgabe")
		http.Error(w, tr(lang, "Nicht gespeichert."), http.StatusInternalServerError)
		return
	}
	componentLog("konfiguration").Info().Str("standard", overviewPage(key)).Str("aktion", action).Str("user", u.ID).Msg("standard für alle gesetzt")
	http.Redirect(w, r, "/uebersicht/"+url.PathEscape(key), http.StatusSeeOther)
}

// overviewSetDefault: Firmenvorgabe, Vermerk und (beim Setzen) die eigene Zeile in einem Schritt.
func (h *Handler) overviewSetDefault(ctx context.Context, key, uid, value, info string, dropOwn bool) error {
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	for k, v := range map[string]string{overviewFirmKey(key): value, defaultsInfoKey(overviewPage(key)): info} {
		if _, err := tx.Exec(ctx, `INSERT INTO app_settings (key, value, updated_at) VALUES ($1, $2, NOW())
			ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = NOW()`, k, v); err != nil {
			return err
		}
	}
	if dropOwn {
		if _, err := tx.Exec(ctx, `DELETE FROM user_widget_layouts WHERE user_id = $1::uuid AND page = $2`, uid, overviewPage(key)); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

// overviewPageActs: Menüband der Übersicht (Vorlage Cockpit wie die Startseite).
func overviewPageActs(b *BaseData) pageActs {
	l := func(s string) string { return tr(b.Lang, s) }
	items := []ribbonItem{
		{Key: "grid-edit", Label: l("Bearbeiten"), Icon: "ti-edit", Action: "grid-edit", When: "idle"},
		{Key: "addw", Label: l("Widget hinzufügen"), Icon: "ti-plus", Action: "addw", When: "editing"},
		{Key: "dash-reset", Label: l("Auf Vorgabe zurücksetzen"), Icon: "ti-restore", Action: "dash-reset", When: "idle"},
	}
	if b.Overview != nil && b.Overview.Firm {
		items = append(items, ribbonItem{Key: "area-standard", Label: l("Als Standard für alle setzen"), Icon: "ti-users", Action: "area-standard",
			Arg: b.Overview.Area, When: "idle", Tip: l("Die jetzige Zusammenstellung dieser Übersicht wird die Vorgabe der Firma")})
	}
	return pageActs{Band: []ribbonGroup{{Label: l("Übersicht"), Items: items}}, Std: defaultStd(b, tplCockpit)}
}
