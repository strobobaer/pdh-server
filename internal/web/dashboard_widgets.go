package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
)

// Dashboard-Widgets: Jeder Benutzer stellt sich sein Dashboard aus einem
// Katalog zusammen (Schnellzugriffe, Kennzahlen, Listen, Persoenliches).
// Die Zusammenstellung liegt als JSON am Konto (users.dashboard_widgets);
// NULL = Standard. Jedes Widget laedt seinen Inhalt per htmx nach
// (GET /dashboard/w/{id}) und aktualisiert sich regelmaessig. Widgets mit
// Berechtigung erscheinen nur, wenn der Benutzer sie hat.

// WidgetInstance: ein Widget auf dem Dashboard eines Benutzers.
// Size (1–4) ist die alte Breitenangabe und bleibt gültig; Col/Row/Span/Height
// sind die Lage im Zwölf-Spalten-Raster (widget_grid.go), 0 = automatisch.
type WidgetInstance struct {
	ID     string            `json:"id"`
	Type   string            `json:"type"`
	Size   int               `json:"size"`             // Spalten 1–4 (alte Angabe)
	Col    int               `json:"col,omitempty"`    // Rasterspalte 1–12
	Row    int               `json:"row,omitempty"`    // Rasterzeile 1–40
	Span   int               `json:"span,omitempty"`   // Breite in Spalten 1–12
	Height int               `json:"height,omitempty"` // Höhe in Zeilen 1–6
	Config map[string]string `json:"config,omitempty"`
}

// WidgetDef: Eintrag im Widget-Katalog. Kind: zeigt das Widget eine Vorgangsart, gilt deren Symbol
// aus dem Register (Icon()), sonst das feste icon.
type WidgetDef struct {
	Type, Name, icon, Category, Desc string
	Kind                             string
	Size                             int    // Standardbreite in Spalten (1–4)
	Perm                             string // noetige Berechtigung ("" = alle)
	Config                           string // "" | "links" | "note" | "watch" | "docs"
	Refresh                          int    // Sekunden bis zur Aktualisierung (0 = nie)
	Single                           bool   // höchstens einmal je Dashboard (feste Element-IDs)
	load                             func(h *Handler, ctx context.Context, uid string, inst WidgetInstance, can func(string) bool) (any, error)
}

const (
	catQuick    = "Schnellzugriff"
	catStats    = "Kennzahlen"
	catLists    = "Listen"
	catPersonal = "Persönlich"
	maxWidgets  = 40
)

var widgetCategories = []string{catQuick, catStats, catLists, catPersonal}

var widgetDefs = []WidgetDef{
	{Type: "quick_actions", Name: "Schnellaktionen", icon: "ti-bolt", Category: catQuick, Size: 2, Desc: "Große Knöpfe für das, was du oft brauchst: melden, Zeit erfassen, Ersatzteil suchen …", load: loadQuickActions},
	{Type: "scan", Name: "Scannen", icon: "ti-scan", Category: catQuick, Size: 1, Desc: "QR-Code oder Barcode mit der Handy-Kamera scannen – öffnet Anlage, Ersatzteil oder Kanban-Karte; auch für Handscanner", load: loadScan},
	{Type: "quickstart", Name: "Schnellstart", icon: "ti-bolt", Category: catQuick, Size: 2, Config: "qarea", Desc: "Die Schnellstart-Funktionen eines Bereichs als große Kacheln – dieselben wie im Menüband, für jeden Bereich eigens auswählbar", load: loadQuickstartTiles},
	{Type: "quick_links", Name: "Eigene Links", icon: "ti-link", Category: catQuick, Size: 1, Config: "links", Desc: "Deine Lesezeichen – Seiten im PDH oder im Netz", load: loadQuickLinks},
	{Type: "stat_tickets", Name: "Offene Tickets", Kind: "ticket", Category: catStats, Size: 1, Perm: "tickets.view", Refresh: 60, Desc: "Anzahl offener Tickets, davon kritisch", load: loadStatTickets},
	{Type: "stat_faults", Name: "Aktive Störungen", Kind: "fault", Category: catStats, Size: 1, Perm: "faults.view", Refresh: 30, Desc: "Störungen, die noch nicht behoben sind, davon neu gemeldet", load: loadStatFaults},
	{Type: "stat_maintenance", Name: "Wartung fällig", Kind: "maintenance_task", Category: catStats, Size: 1, Perm: "maintenance.view", Refresh: 300, Desc: "Bis heute fällige Wartungen, davon überfällig", load: loadStatMaintenance},
	{Type: "stat_stock", Name: "Nachbestellen", icon: "ti-package", Category: catStats, Size: 1, Perm: "inventory.view", Refresh: 300, Desc: "Ersatzteile unter Mindestbestand, davon kritisch", load: loadStatStock},
	{Type: "stat_kvp", Name: "KVP-Vorschläge", Kind: "kvp", Category: catStats, Size: 1, Perm: permKVPView, Refresh: 300, Desc: "Verbesserungsvorschläge, die auf eine Entscheidung warten, davon über der Rückmeldefrist", load: loadStatKVP},
	{Type: "stat_my_tasks", Name: "Meine Aufgaben", Kind: "task", Category: catStats, Size: 1, Refresh: 120, Desc: "Deine offenen Aufgaben, davon überfällig", load: loadStatMyTasks},
	{Type: "stat_my_hours", Name: "Meine Stunden", icon: "ti-clock", Category: catStats, Size: 1, Refresh: 120, Desc: "Erfasste Zeit diese Woche und heute", load: loadStatMyHours},
	{Type: "chart_trend", Name: "Verlauf 14 Tage", icon: "ti-chart-bar", Category: catStats, Size: 2, Refresh: 600, Desc: "Neue Tickets und Störungen pro Tag der letzten zwei Wochen", load: loadChartTrend},
	{Type: "vg_table", Name: "Tabelle offener Vorgänge", icon: "ti-table", Category: catLists, Size: 4, Single: true, Desc: "Alle offenen Störungen, Tickets, Wartungen und Aufgaben – wie im Leitstand nach Art, „nur überfällig“ und „ohne Zuständigen“ filterbar", load: loadNone},
	{Type: "vg_timeline", Name: "Zeitstrahl", icon: "ti-timeline", Category: catLists, Size: 4, Single: true, Desc: "Offene Vorgänge mit Termin im Zeitstrahl – Termin per Ziehen verschieben, Doppelklick öffnet", load: loadNone},
	{Type: "list_mine", Name: "Mir zugewiesen", icon: "ti-user-check", Category: catLists, Size: 2, Refresh: 60, Desc: "Deine offenen Tickets, Störungen, Aufgaben und Wartungen – das Dringendste zuerst", load: loadListMine},
	{Type: "list_faults", Name: "Aktuelle Störungen", icon: "ti-alert-octagon", Category: catLists, Size: 2, Perm: "faults.view", Refresh: 30, Desc: "Die neuesten offenen Störungen mit Anlage", load: loadListFaults},
	{Type: "list_maintenance", Name: "Wartungen nächste 7 Tage", Kind: "maintenance_task", Category: catLists, Size: 2, Perm: "maintenance.view", Refresh: 300, Desc: "Was in den nächsten Tagen fällig wird", load: loadListMaintenance},
	{Type: "plant_watch", Name: "Anlagen-Schnellübersicht", icon: "ti-eye", Category: catLists, Size: 2, Perm: "infrastructure.view", Config: "watch", Refresh: 60, Desc: "Ampel einer Schnellübersicht – z. B. alle Trockenkammern mit NOK-Bauteilen und offenen Störungen", load: loadPlantWatch},
	{Type: "list_stock", Name: "Bestellliste", icon: "ti-shopping-cart", Category: catLists, Size: 2, Perm: "inventory.view", Refresh: 300, Desc: "Ersatzteile unter Mindestbestand mit Bestand und Lagerort", load: loadListStock},
	{Type: "my_calendar", Name: "Mein Kalender", icon: "ti-calendar", Category: catPersonal, Size: 2, Perm: "calendar.view", Refresh: 300, Desc: "Deine nächsten 7 Tage: Schicht, Urlaub, fällige Vorgänge und Prüfpflichten", load: loadMyCalendar},
	{Type: "shift_grid", Name: "Schichtplan", icon: "ti-calendar-week", Category: catLists, Size: 4, Perm: "shifts.view", Refresh: 600, Desc: "Der Schichtplan wie im Planer: Schichten × Tage mit den Namen, darunter Sonderdienste und Bereitschaft (mit Telefon) – Woche, Schichtmodell und Feldhöhe oben wählen", load: loadNone},
	{Type: "team_shifts", Name: "Schichtplan Team", icon: "ti-calendar-user", Category: catLists, Size: 4, Perm: "shifts.view", Refresh: 600, Desc: "Wer aus deiner Abteilung in den nächsten 7 Tagen welche Schicht hat – mit Urlaub und Abwesenheit", load: loadTeamShifts},
	{Type: "my_shifts", Name: "Meine Schichten", icon: "ti-calendar-time", Category: catPersonal, Size: 2, Refresh: 600, Desc: "Deine Schichten der nächsten 7 Tage", load: loadMyShifts},
	{Type: "documents", Name: "Dokumente", icon: "ti-files", Category: catLists, Size: 2, Config: "docs", Desc: "Bilder, PDF, Word- und Excel-Dateien anzeigen – mehrere wechseln sich ab", load: loadDisplayDocs},
	{Type: "note", Name: "Notizzettel", icon: "ti-note", Category: catPersonal, Size: 1, Config: "note", Desc: "Eine persönliche Notiz, nur für dich sichtbar", load: loadNote},
}

func widgetDef(t string) (WidgetDef, bool) {
	for _, d := range widgetDefs {
		if d.Type == t {
			return d, true
		}
	}
	return WidgetDef{}, false
}

// defaultWidgets: Zusammenstellung fuer Benutzer ohne eigene Auswahl und ohne
// Firmenstandard (user_defaults.go) – Kennzahlen, Persoenliches und die
// frueher fest eingebauten Teile (Tabelle, Zeitstrahl, Stoerungen,
// Schichten, Wartung).
func defaultWidgets() []WidgetInstance {
	types := []string{"stat_tickets", "stat_faults", "stat_maintenance", "stat_stock", "quick_actions", "list_mine",
		"vg_table", "vg_timeline", "list_faults", "my_shifts", "list_maintenance"}
	var out []WidgetInstance
	for i, t := range types {
		d, _ := widgetDef(t)
		size := d.Size
		if t == "list_maintenance" {
			size = 4 // volle Zeile wie frueher „Wartung fällig“
		}
		out = append(out, WidgetInstance{ID: fmt.Sprintf("d%d", i+1), Type: t, Size: size})
	}
	return out
}

// loadNone: Widgets ohne Serverdaten (Tabelle, Zeitstrahl zeichnen sich im
// Browser aus den Vorgängen der Dashboard-Seite).
func loadNone(*Handler, context.Context, string, WidgetInstance, func(string) bool) (any, error) {
	return nil, nil
}

// ── Laden/Speichern ──────────────────────────────────────────

func (h *Handler) userWidgets(ctx context.Context, uid string) []WidgetInstance {
	var raw []byte
	var role string
	if h.db != nil && uid != "" {
		_ = h.db.QueryRow(ctx, `SELECT dashboard_widgets, COALESCE(role, '') FROM users WHERE id = $1::uuid`, uid).Scan(&raw, &role)
	} else if uid != "" { // nur Tests ohne Datenbank
		role = h.getUpdateSetting(ctx, "users."+uid+".role", "")
	}
	var list []WidgetInstance
	if len(raw) == 0 || json.Unmarshal(raw, &list) != nil {
		// nichts Eigenes: Vorgabe der Rolle (dashboard_roles.go), sonst
		// Firmenstandard (user_defaults.go), sonst Vorgabe im Code.
		if rw := h.roleWidgets(ctx, role); rw != nil {
			return layoutWidgets(rw)
		}
		if c := h.companyWidgets(ctx); c != nil {
			// Alte Stände ohne Lage werden beim Lesen eingerastet (widget_grid.go).
			return layoutWidgets(c)
		}
		return layoutWidgets(defaultWidgets())
	}
	return layoutWidgets(list)
}

// sanitizeWidgets prueft eine vom Browser gesendete Zusammenstellung.
func sanitizeWidgets(in []WidgetInstance) ([]WidgetInstance, error) {
	if len(in) > maxWidgets {
		return nil, fmt.Errorf("höchstens %d Widgets", maxWidgets)
	}
	seen, single := map[string]bool{}, map[string]bool{}
	var out []WidgetInstance
	for i, w := range in {
		d, ok := widgetDef(w.Type)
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

// widgetLink: ein Eintrag aus "Eigene Links".
type widgetLink struct{ Name, URL string }

// parseLinks: Zeilen "Name | Adresse"; nur PDH-Pfade (/…) oder http(s).
func parseLinks(s string) []widgetLink {
	var out []widgetLink
	for _, line := range strings.Split(s, "\n") {
		name, u, ok := strings.Cut(line, "|")
		if !ok {
			u, name = line, ""
		}
		name, u = strings.TrimSpace(name), strings.TrimSpace(u)
		if u == "" || !safeWidgetURL(u) {
			continue
		}
		if name == "" {
			name = u
		}
		out = append(out, widgetLink{Name: name, URL: u})
		if len(out) == 12 {
			break
		}
	}
	return out
}

func safeWidgetURL(u string) bool {
	if strings.HasPrefix(u, "/") && !strings.HasPrefix(u, "//") {
		return true
	}
	p, err := url.Parse(u)
	return err == nil && (p.Scheme == "https" || p.Scheme == "http") && p.Host != ""
}

func cleanLinks(s string) string {
	var lines []string
	for _, l := range parseLinks(s) {
		lines = append(lines, l.Name+" | "+l.URL)
	}
	return strings.Join(lines, "\n")
}

// ── Ansicht ─────────────────────────────────────────────────

// DashboardWidgetView: ein Widget fuer die Dashboard-Seite.
type DashboardWidgetView struct {
	WidgetInstance
	Def   WidgetDef
	Title string
}

// widgetBgColors: helle Hintergründe je Kachel (Schlüssel „bg“ in Config, leer = Standard).
// Die Farbwerte stehen in widgets/dashboard_widgets.gohtml (.dw-bg-…, hell und gedämpft dunkel).
var widgetBgColors = []struct{ Key, Name string }{
	{"blue", "Hellblau"}, {"mint", "Mint"}, {"green", "Hellgrün"}, {"yellow", "Hellgelb"},
	{"peach", "Pfirsich"}, {"rose", "Rosé"}, {"lilac", "Flieder"}, {"gray", "Hellgrau"},
}

func widgetBgOK(key string) bool {
	for _, c := range widgetBgColors {
		if c.Key == key {
			return true
		}
	}
	return false
}

// Bg: gewählte Hintergrundfarbe der Kachel ("" = Standard); nur Werte aus widgetBgColors.
func (v DashboardWidgetView) Bg() string {
	if bg := v.Config["bg"]; widgetBgOK(bg) {
		return bg
	}
	return ""
}

// dwBgColorList: Auswahl im Einstellungsbereich (Vorlagenfunktion dwBgColors – auch für die
// leere Vorlage neuer Kacheln, die keine DashboardWidgetView bekommt).
func dwBgColorList() []struct{ Key, Name string } { return widgetBgColors }

// WidgetCatalogGroup: Katalog nach Kategorien (nur erlaubte Widgets).
type WidgetCatalogGroup struct {
	Name  string
	Items []WidgetDef
}

func (h *Handler) canFn(r *http.Request) func(string) bool {
	u := getUser(r)
	return func(perm string) bool {
		return perm == "" || (h.rbac != nil && h.rbac.HasPermissionForUser(u.ID, string(u.Role), perm))
	}
}

func (h *Handler) dashboardWidgetViews(r *http.Request) ([]DashboardWidgetView, []WidgetCatalogGroup, string) {
	can := h.canFn(r)
	var views []DashboardWidgetView
	for _, w := range h.userWidgets(r.Context(), getUser(r).ID) {
		d, ok := widgetDef(w.Type)
		if !ok || !can(d.Perm) {
			continue
		}
		lang := h.requestLang(r)
		d.Name, d.Desc = tr(lang, d.Name), tr(lang, d.Desc)
		title := d.Name
		if t := w.Config["title"]; t != "" {
			title = t
		}
		views = append(views, DashboardWidgetView{WidgetInstance: w, Def: d, Title: title})
	}
	var cat []WidgetCatalogGroup
	for _, c := range widgetCategories {
		lang := h.requestLang(r)
		g := WidgetCatalogGroup{Name: tr(lang, c)}
		for _, d := range widgetDefs {
			if d.Category == c && can(d.Perm) {
				d.Name, d.Desc = tr(lang, d.Name), tr(lang, d.Desc)
				g.Items = append(g.Items, d)
			}
		}
		if len(g.Items) > 0 {
			cat = append(cat, g)
		}
	}
	data, _ := json.Marshal(views)
	return views, cat, string(data)
}

// widgetBody: Daten fuer das Fragment eines Widgets.
type widgetBody struct {
	Def  WidgetDef
	Inst WidgetInstance
	Data any
	Err  string
	Lang string
}

func (b widgetBody) Language() string { return b.Lang }

// DashboardWidgetWeb: GET /dashboard/w/{id} – Inhalt eines Widgets.
func (h *Handler) DashboardWidgetWeb(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	uid := getUser(r).ID
	can := h.canFn(r)
	var inst *WidgetInstance
	for _, x := range h.userWidgets(r.Context(), uid) {
		if x.ID == id {
			x := x
			inst = &x
			break
		}
	}
	// Vorschau aus dem Katalog: /dashboard/w/new?type=…
	if inst == nil && id == "new" {
		if d, ok := widgetDef(r.URL.Query().Get("type")); ok {
			inst = &WidgetInstance{ID: "new", Type: d.Type, Size: d.Size}
		}
	}
	if inst == nil {
		h.renderFragment(w, "dw-body", widgetBody{Err: tr(h.requestLang(r), "Widget nicht gefunden – bitte Seite neu laden."), Lang: h.requestLang(r)})
		return
	}
	d, _ := widgetDef(inst.Type)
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
	b := widgetBody{Def: d, Inst: *inst, Data: data, Lang: h.requestLang(r)}
	if err != nil {
		b.Err = tr(b.Lang, "Konnte nicht geladen werden.")
		componentLog("system").Warn().Err(err).Str("widget", inst.Type).Msg("dashboard-widget")
	}
	h.renderFragment(w, "dw-body", b)
}

// DashboardWidgetsSaveWeb: POST /dashboard/widgets (JSON-Liste; leer = Standard)
func (h *Handler) DashboardWidgetsSaveWeb(w http.ResponseWriter, r *http.Request) {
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
		_, err = h.db.Exec(r.Context(), `UPDATE users SET dashboard_widgets = NULL WHERE id = $1::uuid`, uid)
	} else {
		list, e := sanitizeWidgets(req.Widgets)
		if e != nil {
			fail(e)
			return
		}
		if list == nil {
			list = []WidgetInstance{}
		}
		data, _ := json.Marshal(list)
		_, err = h.db.Exec(r.Context(), `UPDATE users SET dashboard_widgets = $1::jsonb WHERE id = $2::uuid`, string(data), uid)
	}
	if err != nil {
		fail(err)
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"success": true})
}

// DashboardNoteSaveWeb: POST /dashboard/w/{id}/note – Text eines Notizzettels
// direkt aus dem Widget speichern (ohne "Dashboard anpassen").
func (h *Handler) DashboardNoteSaveWeb(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	uid := getUser(r).ID
	w.Header().Set("Content-Type", "application/json")
	fail := func(code int, msg string) {
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": msg})
	}
	if uid == "" {
		fail(http.StatusUnauthorized, "nicht angemeldet")
		return
	}
	var req struct {
		Note string `json:"note"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&req); err != nil {
		fail(http.StatusBadRequest, "ungültige Daten")
		return
	}
	list := h.userWidgets(r.Context(), uid)
	found := false
	for i := range list {
		if list[i].ID == id && list[i].Type == "note" {
			if list[i].Config == nil {
				list[i].Config = map[string]string{}
			}
			list[i].Config["note"] = req.Note
			found = true
			break
		}
	}
	if !found {
		fail(http.StatusNotFound, "Notizzettel nicht gefunden – bitte Seite neu laden")
		return
	}
	list, err := sanitizeWidgets(list)
	if err != nil {
		fail(http.StatusBadRequest, err.Error())
		return
	}
	data, _ := json.Marshal(list)
	if _, err := h.db.Exec(r.Context(), `UPDATE users SET dashboard_widgets = $1::jsonb WHERE id = $2::uuid`, string(data), uid); err != nil {
		fail(http.StatusInternalServerError, "Speichern fehlgeschlagen")
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"success": true})
}

// ── Inhalte ─────────────────────────────────────────────────

// statData: Kennzahl mit Zusatzzeile.
type statData struct {
	Value string
	Sub   string
	Color string // blue|red|amber|green|accent
	URL   string
	Alert bool // Zusatzwert > 0 hervorheben
	// Origins: „davon 3 aus SAP PM · 2 aus der App“ (Herkunft, record_origin.go; "" = keine)
	Origins string
}

func count(ctx context.Context, h *Handler, q string, args ...any) int {
	var n int
	_ = h.db.QueryRow(ctx, q, args...).Scan(&n)
	return n
}

func loadStatTickets(h *Handler, ctx context.Context, uid string, _ WidgetInstance, can func(string) bool) (any, error) {
	var open, crit int
	cond, args := scopeSQL(h.scopeForUserID(ctx, uid), "ticket", "r", 0)
	err := h.db.QueryRow(ctx, `SELECT COUNT(*), COUNT(*) FILTER (WHERE priority = 'critical') FROM tickets r
		WHERE status IN ('open','in_progress','pending') AND archived_at IS NULL`+cond, args...).Scan(&open, &crit)
	d := statData{Value: fmt.Sprint(open), Sub: tr(ctxLang(ctx), "%d kritisch", crit), Color: "blue", URL: "/tickets?tab=items&chip=open", Alert: crit > 0}
	if err == nil {
		if cs, oerr := h.originCounts(ctx, "ticket", cond, args); oerr == nil {
			d.Origins = originCountLine(cs, h.syncVisibleForUID(ctx, uid))
		}
	}
	return d, err
}

func loadStatFaults(h *Handler, ctx context.Context, uid string, _ WidgetInstance, can func(string) bool) (any, error) {
	var active, fresh int
	cond, args := scopeSQL(h.scopeForUserID(ctx, uid), "fault", "r", 0)
	err := h.db.QueryRow(ctx, `SELECT COUNT(*), COUNT(*) FILTER (WHERE status = 'detected') FROM faults r
		WHERE status IN ('detected','analyzing','in_progress','pending') AND archived_at IS NULL`+cond, args...).Scan(&active, &fresh)
	d := statData{Value: fmt.Sprint(active), Sub: tr(ctxLang(ctx), "%d neu gemeldet", fresh), Color: "red", URL: "/faults?tab=items&chip=open", Alert: fresh > 0}
	if err == nil {
		if cs, oerr := h.originCounts(ctx, "fault", cond, args); oerr == nil {
			d.Origins = originCountLine(cs, h.syncVisibleForUID(ctx, uid))
		}
	}
	return d, err
}

func loadStatMaintenance(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	var due, overdue int
	cond, args := scopeSQL(h.scopeForUserID(ctx, uid), "maintenance_task", "r", 0)
	// due_date ist ein Zeitpunkt – fällig ist alles bis einschließlich heute (Chip „Fällig“)
	err := h.db.QueryRow(ctx, `SELECT COUNT(*), COUNT(*) FILTER (WHERE due_date::date < CURRENT_DATE) FROM maintenance_tasks r
		WHERE status::text IN ('open','in_progress','pending') AND due_date::date <= CURRENT_DATE AND archived_at IS NULL`+cond, args...).Scan(&due, &overdue)
	return statData{Value: fmt.Sprint(due), Sub: tr(ctxLang(ctx), "%d überfällig", overdue), Color: "amber", URL: "/maintenance?tab=items&chip=due", Alert: overdue > 0}, err
}

// stockWidgetScope: Abteilungsbedingung der Lager-Widgets für Platzhalter $p (Alias sp) –
// dieselbe Sicht wie die Ersatzteilliste (Kennzahlen zeigen nie mehr als die Liste).
// Braucht stockPartDeptCTE in der Abfrage; Fehler heißen „nichts sichtbar“.
func stockWidgetScope(h *Handler, ctx context.Context, uid string, p int) (string, any) {
	sc, err := h.stockScopeForUserID(ctx, uid)
	if err != nil {
		componentLog("lager").Warn().Err(err).Msg("abteilungen für das lager-widget")
		sc = stockScope{}
	}
	return stockPartVisibleSQL("sp", p), sc.Arg()
}

func loadStatStock(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	var low, crit int
	cond, deps := stockWidgetScope(h, ctx, uid, 1)
	err := h.db.QueryRow(ctx, `WITH `+stockPartDeptCTE+` SELECT COUNT(*) FILTER (WHERE stock_qty <= min_qty), COUNT(*) FILTER (WHERE critical_qty > 0 AND stock_qty <= critical_qty)
		FROM spare_parts sp WHERE active AND hidden_at IS NULL AND min_qty > 0 AND `+cond, deps).Scan(&low, &crit)
	return statData{Value: fmt.Sprint(low), Sub: tr(ctxLang(ctx), "%d kritisch", crit), Color: "green", URL: "/inventory", Alert: crit > 0}, err
}

// myTasksWhere: wie der Chip „Meine“ der Aufgaben – zuständig, verantwortlich oder über die Gruppe.
const myTasksWhere = `(EXISTS (SELECT 1 FROM task_assignees a WHERE a.task_id = t.id AND a.user_id = $1::uuid)
	     OR t.responsible_to = $1::uuid OR t.assigned_group_id IN ` + myGroupIDs + `)
	AND t.status IN ('open','in_progress','pending') AND t.archived_at IS NULL`

func loadStatMyTasks(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	var open, overdue int
	err := h.db.QueryRow(ctx, `SELECT COUNT(*), COUNT(*) FILTER (WHERE t.due_date < CURRENT_DATE) FROM tasks t WHERE `+myTasksWhere, uid).Scan(&open, &overdue)
	return statData{Value: fmt.Sprint(open), Sub: tr(ctxLang(ctx), "%d überfällig", overdue), Color: "accent", URL: "/tasks?tab=items&chip=mine", Alert: overdue > 0}, err
}

func fmtHours(min int) string {
	return fmt.Sprintf("%d:%02d h", min/60, min%60)
}

func loadStatMyHours(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	var week, today int
	err := h.db.QueryRow(ctx, `
		SELECT COALESCE(SUM(m), 0)::int, COALESCE(SUM(m) FILTER (WHERE d = CURRENT_DATE), 0)::int FROM (
			SELECT started_at::date AS d,
			       COALESCE(duration_min, EXTRACT(EPOCH FROM (COALESCE(ended_at, NOW()) - started_at))::int / 60) AS m
			FROM time_entries WHERE user_id = $1::uuid AND NOT pending AND started_at >= date_trunc('week', NOW())
		) x`, uid).Scan(&week, &today)
	return statData{Value: fmtHours(week), Sub: tr(ctxLang(ctx), "heute %s", fmtHours(today)), Color: "blue", URL: "/time"}, err
}

// trendData: Saeulen je Tag (Tickets/Stoerungen).
type trendDay struct {
	Label           string
	Tickets, Faults int
	HT, HF          int // Hoehe in Prozent
}
type trendData struct {
	Days                    []trendDay
	SumTickets, SumFaults   int
	ShowTickets, ShowFaults bool
}

func loadChartTrend(h *Handler, ctx context.Context, uid string, _ WidgetInstance, can func(string) bool) (any, error) {
	d := trendData{ShowTickets: can("tickets.view"), ShowFaults: can("faults.view")}
	sc := h.scopeForUserID(ctx, uid)
	tCond, args := scopeSQL(sc, "ticket", "tk", 0)
	fCond, _ := scopeSQL(sc, "fault", "fl", 0) // gleiche Platzhalter $1/$2
	rows, err := h.db.Query(ctx, `
		SELECT g::date,
		       (SELECT COUNT(*) FROM tickets tk WHERE tk.created_at::date = g::date`+tCond+`)::int,
		       (SELECT COUNT(*) FROM faults fl WHERE COALESCE(fl.detected_at, fl.created_at)::date = g::date`+fCond+`)::int
		FROM generate_series(CURRENT_DATE - 13, CURRENT_DATE, interval '1 day') g ORDER BY 1`, args...)
	if err != nil {
		return d, err
	}
	defer rows.Close()
	max := 1
	lang := ctxLang(ctx)
	for rows.Next() {
		var day time.Time
		var t, f int
		if err := rows.Scan(&day, &t, &f); err != nil {
			return d, err
		}
		if !d.ShowTickets {
			t = 0
		}
		if !d.ShowFaults {
			f = 0
		}
		d.SumTickets += t
		d.SumFaults += f
		if t > max {
			max = t
		}
		if f > max {
			max = f
		}
		d.Days = append(d.Days, trendDay{Label: shortWeekday(lang, day.Weekday()) + " " + day.Format("02."), Tickets: t, Faults: f})
	}
	for i := range d.Days {
		d.Days[i].HT = d.Days[i].Tickets * 100 / max
		d.Days[i].HF = d.Days[i].Faults * 100 / max
	}
	return d, rows.Err()
}

// listItem: Zeile in Listen-Widgets.
type listItem struct {
	Icon, Kind, Title, Sub, URL, Badge, BadgeClass string
	Origin                                         string // Herkunft als Schild (record_origin.go; "" = keins)
	refType, id                                    string // für die Herkunft (ticket/fault)
}

// listOrigins setzt die Herkunft der Tickets und Störungen einer Liste (eine Abfrage je Art).
func listOrigins(ctx context.Context, h *Handler, items []listItem, visible func(string) bool) {
	ids := map[string][]string{}
	for _, it := range items {
		if it.refType != "" {
			ids[it.refType] = append(ids[it.refType], it.id)
		}
	}
	for ref, list := range ids {
		texts := h.originTexts(ctx, ref, list, visible)
		for i := range items {
			if items[i].refType == ref {
				items[i].Origin = texts[items[i].id]
			}
		}
	}
}

func loadListMine(h *Handler, ctx context.Context, uid string, _ WidgetInstance, can func(string) bool) (any, error) {
	rows, err := h.myOpenWork(ctx, uid, []string{"ticket", "fault", "task", "maintenance", setupRef}, 8)
	if err != nil {
		return nil, err
	}
	meta := map[string][3]string{
		"ticket": {recordIcon("ticket"), "Ticket", "/tickets/"}, "fault": {recordIcon("fault"), "Störung", "/faults/"},
		"task": {recordIcon("task"), "Aufgabe", "/tasks/"}, "maintenance": {recordIcon("maintenance"), "Wartung", "/maintenance/tasks/"},
		setupRef: {recordIcon(setupRef), "Rüstzeit", "/setup/"},
	}
	perm := map[string]string{"ticket": "tickets.view", "fault": "faults.view", "task": "", "maintenance": "maintenance.view", setupRef: permSetupView}
	var out []listItem
	today := localDayStart(time.Now())
	for _, w := range rows {
		k, id, title, status, due := w.Type, w.ID, w.Title, w.Status, w.Due
		if !can(perm[k]) {
			continue
		}
		m := meta[k]
		lang := ctxLang(ctx)
		stat := statusLabel(status)
		if k == setupRef {
			stat = setupStatusText(status)
		}
		it := listItem{Icon: m[0], Kind: tr(lang, m[1]), Title: title, URL: m[2] + id, Sub: tr(lang, m[1]) + " · " + tr(lang, stat)}
		if k == "ticket" || k == "fault" {
			it.refType, it.id = k, id
		}
		if due != nil {
			it.Badge = due.Format("02.01.")
			it.BadgeClass = "b-gray"
			if due.Before(today) {
				it.Badge, it.BadgeClass = tr(ctxLang(ctx), "überfällig"), "b-red"
			} else if due.Equal(today) || due.Format("2006-01-02") == today.Format("2006-01-02") {
				it.Badge, it.BadgeClass = tr(ctxLang(ctx), "heute"), "b-amber"
			}
		}
		out = append(out, it)
	}
	listOrigins(ctx, h, out, h.syncVisibleForUID(ctx, uid))
	return out, nil
}

func loadListFaults(h *Handler, ctx context.Context, uid string, _ WidgetInstance, can func(string) bool) (any, error) {
	cond, args := scopeSQL(h.scopeForUserID(ctx, uid), "fault", "f", 0)
	rows, err := h.db.Query(ctx, `
		SELECT f.id::text, f.title, f.severity::text, f.status::text, COALESCE(i.name, ''), COALESCE(f.detected_at, f.created_at)
		FROM faults f LEFT JOIN infrastructure i ON i.id = f.infrastructure_id
		WHERE f.status IN ('detected','analyzing','in_progress','pending') AND f.archived_at IS NULL`+cond+`
		ORDER BY COALESCE(f.detected_at, f.created_at) DESC LIMIT 6`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []listItem
	for rows.Next() {
		var id, title, sev, status, infra string
		var at time.Time
		if err := rows.Scan(&id, &title, &sev, &status, &infra, &at); err != nil {
			return nil, err
		}
		lang := ctxLang(ctx)
		sub := tr(lang, statusLabel(status)) + " · " + timeAgo(at)
		sev = tr(lang, severityWord(sev))
		if infra != "" {
			sub = infra + " · " + sub
		}
		out = append(out, listItem{Icon: recordIcon("fault"), Title: title, Sub: sub, URL: "/faults/" + id, Badge: sev, BadgeClass: severityClass(sev),
			refType: "fault", id: id})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	listOrigins(ctx, h, out, h.syncVisibleForUID(ctx, uid))
	return out, nil
}

func loadListMaintenance(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	cond, args := scopeSQL(h.scopeForUserID(ctx, uid), "maintenance_task", "m", 0)
	rows, err := h.db.Query(ctx, `
		SELECT m.id::text, m.title, COALESCE(i.name, ''), m.due_date::date
		FROM maintenance_tasks m LEFT JOIN infrastructure i ON i.id = m.infrastructure_id
		WHERE m.status::text IN ('open','in_progress','pending') AND m.archived_at IS NULL AND m.due_date <= CURRENT_DATE + 7`+cond+`
		ORDER BY m.due_date LIMIT 6`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []listItem
	today := time.Now().Format("2006-01-02")
	for rows.Next() {
		var id, title, infra string
		var due time.Time
		if err := rows.Scan(&id, &title, &infra, &due); err != nil {
			return nil, err
		}
		it := listItem{Icon: recordIcon("maintenance_task"), Title: title, Sub: infra, URL: "/maintenance/tasks/" + id, Badge: due.Format("02.01."), BadgeClass: "b-gray"}
		if d := due.Format("2006-01-02"); d < today {
			it.Badge, it.BadgeClass = tr(ctxLang(ctx), "überfällig"), "b-red"
		} else if d == today {
			it.Badge, it.BadgeClass = tr(ctxLang(ctx), "heute"), "b-amber"
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

func loadListStock(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	// Lagerort: der Platz mit dem größten Bestand (spare_part_stock, seit Migration 027;
	// die alte Spalte spare_parts.storage_location heißt dort storage_location_legacy).
	// Abteilung (0.82.100): nur sichtbare Teile, als Lagerort nur ein sichtbarer Ort
	cond, deps := stockWidgetScope(h, ctx, uid, 1)
	rows, err := h.db.Query(ctx, `WITH `+stockPartDeptCTE+`
		SELECT sp.id::text, sp.name, COALESCE(sp.part_number, ''), sp.stock_qty::float8, sp.min_qty::float8, sp.critical_qty::float8, COALESCE(sp.unit, ''),
		       COALESCE((SELECT st.storage_node_id::text FROM spare_part_stock st WHERE st.part_id = sp.id AND st.qty > 0
		                   AND `+stockNodeColVisibleSQL("st.storage_node_id", 1)+` ORDER BY st.qty DESC LIMIT 1), '')
		FROM spare_parts sp WHERE sp.active AND sp.hidden_at IS NULL AND sp.min_qty > 0 AND sp.stock_qty <= sp.min_qty AND `+cond+`
		ORDER BY (sp.critical_qty > 0 AND sp.stock_qty <= sp.critical_qty) DESC, sp.stock_qty - sp.min_qty LIMIT 8`, deps)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type stockRow struct {
		id, name, pn, unit, node string
		stock, min, crit         float64
	}
	var list []stockRow
	for rows.Next() {
		var s stockRow
		if err := rows.Scan(&s.id, &s.name, &s.pn, &s.stock, &s.min, &s.crit, &s.unit, &s.node); err != nil {
			return nil, err
		}
		list = append(list, s)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	var paths map[string]string
	for _, s := range list {
		if s.node != "" {
			sc, _ := h.stockScopeForUserID(ctx, uid)
			_, paths, _ = h.stockVisiblePaths(ctx, sc) // Pfad wie in der Teile-Liste („Lager › Regal › Fach“), nur sichtbare Namen
			break
		}
	}
	var out []listItem
	for _, s := range list {
		id, name, pn, unit := s.id, s.name, s.pn, s.unit
		stock, min, crit := s.stock, s.min, s.crit
		sub := strings.Trim(pn+" · "+paths[s.node], " ·")
		it := listItem{Icon: "ti-package", Title: name, Sub: sub, URL: "/inventory/" + id,
			Badge: fmt.Sprintf("%s / %s %s", formatQty(stock), formatQty(min), unit), BadgeClass: "b-amber"}
		if crit > 0 && stock <= crit {
			it.BadgeClass = "b-red"
		}
		out = append(out, it)
	}
	return out, nil
}

// shiftDayView: Schicht an einem Tag.
type shiftDayView struct {
	Day, Date, Name, Short, Time, Color string
	Today                               bool
}

func loadMyShifts(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	rows, err := h.db.Query(ctx, `
		SELECT g::date, COALESCE(d.name, ''), COALESCE(d.short_name, ''), COALESCE(to_char(d.start_time, 'HH24:MI') || '–' || to_char(d.end_time, 'HH24:MI'), ''), COALESCE(d.color, '')
		FROM generate_series(CURRENT_DATE, CURRENT_DATE + 6, interval '1 day') g
		LEFT JOIN LATERAL (
			SELECT sd.* FROM shift_assignments sa JOIN shift_definitions sd ON sd.id = sa.shift_id
			WHERE sa.user_id = $1::uuid AND sa.date = g::date LIMIT 1
		) d ON true ORDER BY 1`, uid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	lang := ctxLang(ctx)
	var out []shiftDayView
	today := time.Now().Format("2006-01-02")
	for rows.Next() {
		var day time.Time
		var v shiftDayView
		if err := rows.Scan(&day, &v.Name, &v.Short, &v.Time, &v.Color); err != nil {
			return nil, err
		}
		if !hexColorRe.MatchString(v.Color) {
			v.Color = ""
		}
		v.Day, v.Date, v.Today = shortWeekday(lang, day.Weekday()), day.Format("02.01."), day.Format("2006-01-02") == today
		out = append(out, v)
	}
	return out, rows.Err()
}

func loadScan(_ *Handler, _ context.Context, _ string, _ WidgetInstance, _ func(string) bool) (any, error) {
	return nil, nil
}

func loadDisplayDocs(h *Handler, ctx context.Context, _ string, inst WidgetInstance, _ func(string) bool) (any, error) {
	return h.docViewFor(ctx, inst.Config, 320), nil
}

func loadNote(_ *Handler, _ context.Context, _ string, inst WidgetInstance, _ func(string) bool) (any, error) {
	return inst.Config["note"], nil
}

func loadQuickLinks(_ *Handler, _ context.Context, _ string, inst WidgetInstance, _ func(string) bool) (any, error) {
	return parseLinks(inst.Config["links"]), nil
}

// quickAction: Knopf im Widget "Schnellaktionen".
// Create: Art fuer den Erstellungs-Assistenten (oeffnet ihn statt URL)
type quickAction struct{ Name, Icon, URL, Color, Create string }

func loadQuickActions(_ *Handler, ctx context.Context, _ string, _ WidgetInstance, can func(string) bool) (any, error) {
	all := []struct {
		quickAction
		perm string
	}{
		{quickAction{"Neu anlegen", "ti-square-rounded-plus", "/assignments/new", "accent", "any"}, ""},
		{quickAction{"Störung melden", recordIcon("fault"), "/faults?create=fault", "red", "fault"}, "faults.view"},
		{quickAction{"Ticket anlegen", recordIcon("ticket"), "/tickets?create=ticket", "blue", "ticket"}, "tickets.view"},
		{quickAction{"Idee einreichen", recordIcon("kvp"), "/kvp?tab=ideas&create=1", "green", ""}, ""},
		{quickAction{"Rüstzeit erfassen", recordIcon("setup"), "/setup/new", "amber", ""}, permSetupEdit},
		{quickAction{"Zeit erfassen", "ti-clock-play", "/time", "green", ""}, ""},
		{quickAction{"Ersatzteil suchen", "ti-package", "/inventory", "amber", ""}, "inventory.view"},
		{quickAction{"Wartung", recordIcon("maintenance_task"), "/maintenance", "amber", ""}, "maintenance.view"},
		{quickAction{"Chat", "ti-messages", "/chat", "blue", ""}, "chat.use"},
		{quickAction{"Handbuch", "ti-book", "/help", "muted", ""}, ""},
	}
	var out []quickAction
	lang := ctxLang(ctx)
	for _, a := range all {
		a.Name = tr(lang, a.Name)
		if can(a.perm) {
			out = append(out, a.quickAction)
		}
	}
	return out, nil
}

// severityWord: Schweregrad als deutsches Wort (wird dann uebersetzt).
func severityWord(s string) string {
	switch s {
	case "low":
		return "Niedrig"
	case "medium":
		return "Mittel"
	case "high":
		return "Hoch"
	case "critical":
		return "Kritisch"
	}
	return s
}

// Icon: Symbol des Widgets – das der Vorgangsart (recordIcon), sonst das feste.
func (d WidgetDef) Icon() string {
	if d.Kind != "" {
		return recordIcon(d.Kind)
	}
	return d.icon
}
