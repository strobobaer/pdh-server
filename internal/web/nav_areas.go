package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
)

// Bereichsleiste des neuen Rahmens (0.90.0 Teil 2, Entwurf 5.2): die Bereiche sind für alle
// gleich, die Unterseiten eines Bereichs sind die Reiter. Jeder ändert nur Reihenfolge
// und Favoriten (Entscheidung „Bereiche gleich, Favoriten“); die Firma legt die
// Vorgabe fest (system.ui_defaults). Sichtbar ist nur, was navDefs mit dem Recht zeigt.

type navArea struct {
	Key, Label, Icon string
	Items            []navItem
	start            string // Ziel des Bereichsknopfs statt der ersten Unterseite (Übersicht)
}

// navAreaDefs: feste Zuordnung aller Menüeinträge (Schlüssel aus navDefs). Die
// Reihenfolge ist die Vorgabe; die ersten vier stehen am Handy unten (Entwurf 10.10).
var navAreaDefs = []struct {
	Key, Label, Icon string
	Items            []string
}{
	{"start", "Start", "ti-home", []string{"time", "dashboard", "leitstand"}},
	{"vorgaenge", "Vorgänge", "ti-list-details", []string{"faults", "tickets", "tasks", "maintenance", "setup", "downtime", "kvp", "projects", "mailin", "duedates"}},
	{"anlagen", "Anlagen", "ti-building-factory-2", []string{"infrastructure", "plantwatch", "chamberstats", "it", "vpn", "esppdh", "energy"}},
	{"betriebsmittel", "Betriebsmittel", "ti-forklift", []string{"equipment", "equipment-capture", "equipment-readings", "equipment-deadlines"}},
	{"werkzeuge", "Werkzeuge", "ti-blade", []string{"tooling", "tooling-change", "tooling-places", "tooling-parts", "tooling-sharpen", "tooling-stats", "tooling-settings"}},
	{"material", "Material", "ti-package", []string{"inventory", "inventory-boms", "inventory-book", "inventory-transfer", "inventory-stocktake", "bm", "storage", "inventory-movements", "inventory-stock-at", "inventory-ledger-audit", "procurement", "purchases", "directory"}},
	{"messmittel", "Messmittel", "ti-ruler-measure", []string{"gauges"}},
	{"labor", "Labor", "ti-flask", []string{"lab", "lab-apply", "lab-plans"}},
	{"planung", "Planung", "ti-calendar", []string{"time", "shifts", "calendar", "attendance"}},
	{"wissen", "Wissen", "ti-books", []string{"ms", "ms-handbook", "ms-process", "ms-instruction", "ms-form", "legal", "m365", "trainings"}},
	{"daten", "Daten", "ti-chart-bar", []string{"statistics", "import", "export", "sync", "datanet"}},
	{"design", "Design", "ti-palette", []string{"design"}},
	{"verwaltung", "Verwaltung", "ti-settings", []string{"users", "orgunits", "orgchart", "cards", "roles", "core", "serverconfig", "serverload", "network", "tailnet", "warp", "backup", "cleanup", "attachments-cleanup", "printers", "labeldesign", "documents", "formfill", "appdevices", "kiosk", "leitstaende", "terminal-slides", "costcenters", "masterdata", "categories", "icons", "ui-catalog", "ui-layout", "direktlinks", "saver-device", "saver-windows", "device-identities", "directory-sync", "support", "services-admin", "mcp", "mcp-proposals", "two_factor", "sso", "security", "messenger"}},
	{"dienste", "Dienste", "ti-apps", []string{"services", "vault", "vault-admin", "hostterm", "nextcloud"}},
}

// navOutsideAreas: Einträge außerhalb der Bereiche – „Neu anlegen“ (Menüband, Strg+K),
// Chat und Handbuch (rechte Leiste, Benutzermenü), Zuweisung („Zuweisen“ im Band Start,
// Entwurf 11.3).
// „Protokolle“ steht als fester Reiter in jedem Bereich (protocol_pages.go).
var navOutsideAreas = map[string]bool{"assign": true, "chat": true, "help": true, "assignments": true, "protocols": true}

// navSharedItems: Einträge, die in mehreren Bereichen stehen (Zeiterfassung in Start
// und Planung, Entwurf 11.9). Ihre Bänder tragen ?bereich=, damit der Bereich bleibt.
var navSharedItems = map[string]bool{"time": true}

const (
	keyDefaultUIAreas = "defaults.ui_areas"
	maxAreaFavorites  = 12
)

// uiAreaPrefs: Reihenfolge der Bereiche und Favoriten. Gespeichert je Benutzer
// (users.ui_areas): Order fehlt = Reihenfolge der Firma; Favoriten sind immer eigene.
// Die Firmenvorgabe (defaults.ui_areas) trägt nur die Reihenfolge.
type uiAreaPrefs struct {
	Order     []string `json:"order,omitempty"`
	Favorites []string `json:"favorites,omitempty"`
	// Quick: eigene Schnellstart-Auswahl je Bereich (quickstart.go, 0.82.83).
	Quick map[string][]string `json:"quick,omitempty"`
	// Tree: Baum der Vorgangsseiten (Ansicht › Baum, work_frame.go): "full" (Vorgabe)
	// oder "plant" (nur Anlagen). Eigener Schreibweg setOwnTreeMode.
	Tree string `json:"tree,omitempty"`
	// FeedRows: Zeilen je Spalte im Lesebereich (3, 5, 10 oder 20; feed_columns.go). Eigener
	// Schreibweg setOwnFeedRows; 0 = die Vorgabe der Firma.
	FeedRows int `json:"feedrows,omitempty"`
	// RibbonText: Menüband mit Text unter den Symbolen (Vorgabe: nur Symbole; ribbon_text.go).
	RibbonText bool `json:"ribbontext,omitempty"`
	// Start: Seite nach der Anmeldung, "leitstand" oder "" = Startseite (start_page.go).
	Start string `json:"start,omitempty"`
	// Idle: Rücksprung nach Leerlauf, "off" | "dashboard" | "leitstand"; "" = wie die Abteilung (start_page.go).
	Idle string `json:"idle,omitempty"`
	// OpenView: Ansicht des Widgets „Offene Vorgänge“, "tiles" oder "board"; "" = Tabelle
	// (dashboard_view.go).
	OpenView string `json:"vgview,omitempty"`
	// OpenDone: Widget „Offene Vorgänge“ zeigt auch Erledigte (nicht archivierte); Vorgabe aus.
	OpenDone bool `json:"vgdone,omitempty"`
	// SndWelcome / SndFault: eigene Klangwahl (sounds.go): Willkommen "day" | "off" (Vorgabe: jede
	// Anmeldung), Störung "all" | "maint" (Vorgabe: aus).
	SndWelcome string `json:"sndw,omitempty"`
	SndFault   string `json:"sndf,omitempty"`
	// PinDefault: Reiter, die in der Kombinationsansicht aller Detailansichten standardmäßig
	// neben dem gewählten Reiter stehen (pdh-pins.js, Menüband „Ansicht“). Eigener Schreibweg
	// setOwnPinDefault; „Meldungen“ gehört nie dazu (immer sichtbar).
	PinDefault []string `json:"pindef,omitempty"`
	// Saver: eigene Wahl zum Bildschirmschoner, "on" | "off"; "" = Vorgabe der Firma (screensaver_choice.go).
	Saver string `json:"saver,omitempty"`
}

// pinKeyOK: erlaubter Reitername für den Standard (kurz, ohne Sonderzeichen; die festen
// Reiter overview/edit/master/msgs sind nie wählbar).
func pinKeyOK(k string) bool {
	if k == "" || len(k) > 24 || k == "overview" || k == "edit" || k == "master" || k == "msgs" {
		return false
	}
	for _, c := range k {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

func sanitizePinKeys(in []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, k := range in {
		if pinKeyOK(k) && !seen[k] && len(out) < 12 {
			seen[k] = true
			out = append(out, k)
		}
	}
	return out
}

// Home: Ziel des Bereichsknopfs – die erste Unterseite, die nicht in mehreren Bereichen
// steht (Start → Dashboard statt Zeiterfassung).
func (a navArea) Home() navItem {
	if a.start != "" {
		return navItem{Key: "uebersicht", Href: a.start}
	}
	for _, it := range a.Items {
		if !navSharedItems[it.Key] {
			return it
		}
	}
	if len(a.Items) > 0 {
		return a.Items[0]
	}
	return navItem{}
}

// areaView: was der neue Rahmen zeigt (BaseData.Rail).
type areaView struct {
	Areas     []navArea
	Current   string    // Bereich der aktuellen Seite
	Tabs      []navItem // Unterseiten des aktuellen Bereichs
	Favorites []navItem
	// HiddenPage: die Seite steht nur in einem ausgeblendeten Bereich – ihr Band bleibt (ribbon.go).
	HiddenPage bool
}

// sanitizeAreaPrefs: nur bekannte Bereiche (ohne Doppel, höchstens 9) und bekannte
// Menüeinträge als Favoriten (höchstens 12).
func sanitizeAreaPrefs(p uiAreaPrefs) uiAreaPrefs {
	known := map[string]bool{}
	for _, a := range navAreaDefs {
		known[a.Key] = true
	}
	var out uiAreaPrefs
	seen := map[string]bool{}
	for _, k := range p.Order {
		if known[k] && !seen[k] && len(out.Order) < len(navAreaDefs) {
			seen[k] = true
			out.Order = append(out.Order, k)
		}
	}
	seen = map[string]bool{}
	for _, k := range p.Favorites {
		if _, ok := navDefByKey(k); ok && !seen[k] && len(out.Favorites) < maxAreaFavorites {
			seen[k] = true
			out.Favorites = append(out.Favorites, k)
		}
	}
	out.RibbonText = p.RibbonText
	if v := openView(p.OpenView); v != openViewTable {
		out.OpenView = v
	}
	out.OpenDone = p.OpenDone
	if p.SndWelcome == soundWelcomeDay || p.SndWelcome == soundWelcomeOff {
		out.SndWelcome = p.SndWelcome
	}
	if p.SndFault == soundFaultAll || p.SndFault == soundFaultMaint {
		out.SndFault = p.SndFault
	}
	if startChoiceOK(p.Start) {
		out.Start = p.Start
	}
	if idleChoiceOK(p.Idle) {
		out.Idle = p.Idle
	}
	out.Quick = sanitizeQuick(p.Quick)
	if p.Tree == workTreeModeFull || p.Tree == workTreeModePlant {
		out.Tree = p.Tree
	}
	if feedRowsValid(p.FeedRows) {
		out.FeedRows = p.FeedRows
	}
	out.PinDefault = sanitizePinKeys(p.PinDefault)
	if p.Saver == "on" || p.Saver == "off" {
		out.Saver = p.Saver
	}
	return out
}

// buildAreas: Bereiche mit sichtbaren Einträgen in der gewünschten Reihenfolge, der
// Bereich der aktuellen Seite mit seinen Reitern und die sichtbaren Favoriten –
// nach der Vorgabe im Code (navAreaDefs).
func buildAreas(b *BaseData, prefs uiAreaPrefs) areaView {
	return buildAreasAssigned(b, prefs, "", defaultNavAssignment())
}

// buildAreasIn wie buildAreas; want ist der Bereich aus ?bereich= – er gilt nur, wenn er
// die aktuelle Seite enthält, sonst der erste Bereich mit dieser Seite.
func buildAreasIn(b *BaseData, prefs uiAreaPrefs, want string) areaView {
	return buildAreasAssigned(b, prefs, want, defaultNavAssignment())
}

// buildAreasAssigned: wie buildAreas, aber mit der Zuordnung der Firma
// (nav_assignment.go, Entwurf 12.3): welche Seite in welchem Bereich steht, wie
// der Bereich heißt und in welcher Reihenfolge seine Einträge stehen. Sichtbar
// bleibt nur, was navDef.show erlaubt – eine Zuordnung gibt niemandem Zugriff.
func buildAreasAssigned(b *BaseData, prefs uiAreaPrefs, want string, asg navAssignment) areaView {
	prefs = sanitizeAreaPrefs(prefs)
	visible := func(key string) (navItem, bool) {
		d, ok := navDefByKey(key)
		if !ok || !d.show(b) {
			return navItem{}, false
		}
		return navItemFor(b, d), true
	}
	byKey := map[string]navArea{}
	hiddenPage := false
	for _, def := range asg.Areas {
		if b.areaOff[def.Key] { // ohne Bereichsrecht ganz weg (area_rights.go)
			for _, k := range def.Items {
				if it, ok := visible(k); ok && (it.Page != "" && it.Page == b.Page || k == "services" && b.Page == "service") {
					hiddenPage = true
				}
			}
			continue
		}
		label := def.Label
		if label == "" {
			label = navAreaDefaultLabel(def.Key)
		}
		a := navArea{Key: def.Key, Label: tr(b.Lang, label), Icon: navAreaIcon(def.Key)}
		for _, k := range def.Items {
			if it, ok := visible(k); ok {
				if k == "users" && b.NewFrame { // neuer Rahmen: erst die Übersicht (users_widgets.go)
					it.Href = overviewUsersURL
				}
				if navSharedItems[k] && !it.External {
					sep := "?"
					if strings.Contains(it.Href, "?") {
						sep = "&"
					}
					it.Href += sep + "bereich=" + def.Key
				}
				a.Items = append(a.Items, it)
			}
		}
		// Anlagen: der Bereich beginnt mit seiner Übersicht (wie die Benutzerverwaltung); die Liste
		// bleibt unter /infrastructure
		if def.Key == "anlagen" && b.NewFrame && b.CanViewInfra && b.UserName != "" && !b.IsSystemUser && !b.IsBoardVisit {
			a.start = overviewPlantsURL
		}
		// Betriebsmittel: ebenso (equipment_overview.go)
		if def.Key == "betriebsmittel" && b.NewFrame && needsEquipment(b) && b.UserName != "" && !b.IsSystemUser && !b.IsBoardVisit {
			a.start = overviewEquipmentURL
		}
		// Werkzeuge: ebenso (tooling_widgets.go)
		if def.Key == "werkzeuge" && b.NewFrame && needs(permToolingView)(b) && b.UserName != "" && !b.IsSystemUser && !b.IsBoardVisit {
			a.start = overviewToolingURL
		}
		if len(a.Items) > 0 {
			byKey[def.Key] = a
		}
	}
	var v areaView
	placed := map[string]bool{}
	add := func(k string) {
		if a, ok := byKey[k]; ok && !placed[k] {
			placed[k] = true
			v.Areas = append(v.Areas, a)
		}
	}
	for _, k := range prefs.Order {
		add(k)
	}
	for _, def := range asg.Areas {
		add(def.Key)
	}
	for _, a := range v.Areas {
		for _, it := range a.Items {
			if it.Page != "" && it.Page == b.Page && (v.Current == "" || a.Key == want) {
				v.Current, v.Tabs = a.Key, a.Items
			}
		}
	}
	// Protokolle gehören zu jedem Bereich: man bleibt, wo man den Reiter geöffnet hat
	if (b.Page == "protocols" || b.Page == "uebersicht") && v.Current == "" {
		for _, a := range v.Areas {
			if a.Key == want {
				v.Current, v.Tabs = a.Key, a.Items
			}
		}
	}
	v.HiddenPage = hiddenPage && v.Current == ""
	for _, k := range prefs.Favorites {
		if it, ok := visible(k); ok && !b.navOff[k] {
			v.Favorites = append(v.Favorites, it)
		}
	}
	return v
}

func decodeAreaPrefs(raw []byte) (uiAreaPrefs, bool) {
	var p uiAreaPrefs
	if len(raw) == 0 || json.Unmarshal(raw, &p) != nil {
		return uiAreaPrefs{}, false
	}
	return sanitizeAreaPrefs(p), true
}

// firmAreaPrefs: Vorgabe der Firma – nur die Reihenfolge (leer = Reihenfolge im Code).
func (h *Handler) firmAreaPrefs(ctx context.Context) uiAreaPrefs {
	var p uiAreaPrefs
	if h.db == nil { // nur Tests ohne Datenbank
		p, _ = decodeAreaPrefs([]byte(h.getUpdateSetting(ctx, keyDefaultUIAreas, "")))
	} else {
		h.loadDefaults(ctx)
		defaultsCache.RLock()
		p = defaultsCache.uiAreas
		defaultsCache.RUnlock()
	}
	return uiAreaPrefs{Order: p.Order}
}

// areaPrefs: eigene Reihenfolge, sonst die der Firma; Favoriten immer die eigenen.
func (h *Handler) areaPrefs(ctx context.Context, uid string) uiAreaPrefs {
	p := h.ownAreaPrefs(ctx, uid)
	if len(p.Order) == 0 {
		p.Order = h.firmAreaPrefs(ctx).Order
	}
	return p
}

// ownAreaPrefs: gespeicherte eigene Werte, ungefiltert nach Rechten (ausgeblendete
// Favoriten und Bereiche bleiben erhalten, bis das Recht wiederkommt).
func (h *Handler) ownAreaPrefs(ctx context.Context, uid string) uiAreaPrefs {
	var raw []byte
	switch {
	case uid == "":
	case h.db == nil:
		raw = []byte(h.getUpdateSetting(ctx, "users."+uid+".ui_areas", ""))
	default:
		if row := userRowFrom(ctx, uid); row != nil {
			raw = row.uiAreas
		} else {
			_ = h.db.QueryRow(ctx, `SELECT COALESCE(ui_areas::text, '') FROM users WHERE id = $1::uuid`, uid).Scan(&raw)
		}
	}
	p, _ := decodeAreaPrefs(raw) // ungültig oder null = nichts Eigenes
	return p
}

// mergeAreaOrder: neue Reihenfolge der sichtbaren Bereiche; gespeicherte, die nicht
// mitkamen (ohne Recht ausgeblendet), behalten ihren Platz.
func mergeAreaOrder(stored, submitted []string) []string {
	out := append([]string(nil), submitted...)
	in := map[string]bool{}
	for _, k := range submitted {
		in[k] = true
	}
	for i, k := range stored {
		if in[k] {
			continue
		}
		if i > len(out) {
			i = len(out)
		}
		out = append(out[:i], append([]string{k}, out[i:]...)...)
	}
	return out
}

// areaPrefsRequest: {"fav":"<Eintrag>"} heftet an oder löst, {"order":[…]} ordnet,
// {"reset_order":true} folgt wieder der Firma, {"reset":true} löscht alles Eigene,
// {"tree":"full|plant"} merkt den Baum der Vorgangsseiten (Ansicht › Baum).
type areaPrefsRequest struct {
	Order      []string `json:"order"`
	Fav        string   `json:"fav"`
	ResetOrder bool     `json:"reset_order"`
	Reset      bool     `json:"reset"`
	Tree       string   `json:"tree"`
}

// readAreaPrefs: Anfrage lesen (höchstens 8 KB).
func readAreaPrefs(r *http.Request) (areaPrefsRequest, bool) {
	var req areaPrefsRequest
	body, err := io.ReadAll(io.LimitReader(r.Body, 8<<10+1))
	if err != nil || len(body) > 8<<10 || json.Unmarshal(body, &req) != nil {
		return req, false
	}
	return req, true
}

func (h *Handler) setOwnAreaPrefs(ctx context.Context, uid string, p uiAreaPrefs) error {
	p = sanitizeAreaPrefs(p)
	val := ""
	if len(p.Order) > 0 || len(p.Favorites) > 0 || len(p.Quick) > 0 || p.Tree != "" || p.FeedRows != 0 || p.RibbonText || p.Start != "" || p.Idle != "" || p.OpenView != "" || p.OpenDone || p.SndWelcome != "" || p.SndFault != "" || len(p.PinDefault) > 0 || p.Saver != "" {
		b, _ := json.Marshal(p)
		val = string(b)
	}
	if h.db == nil {
		return h.setUpdateSetting(ctx, "users."+uid+".ui_areas", val)
	}
	// Die Schnellstart-Auswahl (Schlüssel quick) und der Baum der Vorgangsseiten
	// (Schlüssel tree) bleiben so, wie sie in der Datenbank stehen – sie haben eigene
	// Schreibwege (updateOwnQuick in quickstart.go, setOwnTreeMode). So überschreibt
	// das Speichern von Favoriten nie eine gleichzeitig gespeicherte Auswahl.
	p.Quick, p.Tree, p.FeedRows, p.RibbonText, p.Start, p.Idle, p.OpenView, p.OpenDone = nil, "", 0, false, "", "", "", false
	p.SndWelcome, p.SndFault, p.PinDefault, p.Saver = "", "", nil, ""
	b, _ := json.Marshal(p)
	_, err := h.db.Exec(ctx, `UPDATE users SET ui_areas = NULLIF(jsonb_strip_nulls($2::jsonb || jsonb_build_object('quick', ui_areas->'quick', 'tree', ui_areas->'tree', 'feedrows', ui_areas->'feedrows', 'ribbontext', ui_areas->'ribbontext', 'start', ui_areas->'start', 'idle', ui_areas->'idle', 'vgview', ui_areas->'vgview', 'vgdone', ui_areas->'vgdone', 'sndw', ui_areas->'sndw', 'sndf', ui_areas->'sndf', 'pindef', ui_areas->'pindef', 'saver', ui_areas->'saver')), '{}'::jsonb)
		WHERE id = $1::uuid`, uid, string(b))
	return err
}

// setOwnPinDefault: merkt nur den Standard der Kombinationsansicht (Schlüssel pindef in
// users.ui_areas); eine leere Liste löscht ihn.
func (h *Handler) setOwnPinDefault(ctx context.Context, uid string, keys []string) error {
	keys = sanitizePinKeys(keys)
	if h.db == nil { // nur Tests ohne Datenbank
		p := h.ownAreaPrefs(ctx, uid)
		p.PinDefault = keys
		return h.setOwnAreaPrefs(ctx, uid, p)
	}
	var err error
	if len(keys) == 0 {
		_, err = h.db.Exec(ctx, `UPDATE users SET ui_areas = NULLIF(COALESCE(ui_areas, '{}'::jsonb) - 'pindef', '{}'::jsonb) WHERE id = $1::uuid`, uid)
	} else {
		b, _ := json.Marshal(keys)
		_, err = h.db.Exec(ctx, `UPDATE users SET ui_areas = jsonb_set(COALESCE(ui_areas, '{}'::jsonb), '{pindef}', $2::jsonb) WHERE id = $1::uuid`, uid, string(b))
	}
	return err
}

// PinDefaultSaveWeb: POST /account/pin-default {"tabs":["docs",...]} – eigener Standard der
// Kombinationsansicht für alle Detailansichten; leere Liste = kein Standard.
func (h *Handler) PinDefaultSaveWeb(w http.ResponseWriter, r *http.Request) {
	u := getUser(r)
	if u == nil || u.ID == "" {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"success": false, "error": "nicht angemeldet"})
		return
	}
	if u.IsSystemUser {
		writeJSON(w, http.StatusForbidden, map[string]any{"success": false, "error": "am Gerät nicht einstellbar"})
		return
	}
	var req struct {
		Tabs []string `json:"tabs"`
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<12+1))
	if err != nil || len(body) > 1<<12 || json.Unmarshal(body, &req) != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"success": false, "error": "ungültige Eingabe"})
		return
	}
	if err := h.setOwnPinDefault(r.Context(), u.ID, req.Tabs); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"success": false, "error": "nicht gespeichert"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}

// setOwnTreeMode: merkt nur den Baum der Vorgangsseiten (Schlüssel tree in
// users.ui_areas); "" löscht ihn. Favoriten, Reihenfolge und Schnellstart bleiben.
func (h *Handler) setOwnTreeMode(ctx context.Context, uid, mode string) error {
	if mode != workTreeModeFull && mode != workTreeModePlant {
		mode = ""
	}
	if h.db == nil { // nur Tests ohne Datenbank
		p := h.ownAreaPrefs(ctx, uid)
		p.Tree = mode
		return h.setOwnAreaPrefs(ctx, uid, p)
	}
	var err error
	if mode == "" {
		_, err = h.db.Exec(ctx, `UPDATE users SET ui_areas = NULLIF(COALESCE(ui_areas, '{}'::jsonb) - 'tree', '{}'::jsonb) WHERE id = $1::uuid`, uid)
	} else {
		_, err = h.db.Exec(ctx, `UPDATE users SET ui_areas = jsonb_set(COALESCE(ui_areas, '{}'::jsonb), '{tree}', to_jsonb($2::text)) WHERE id = $1::uuid`, uid, mode)
	}
	return err
}

// UIAreasSaveWeb: POST /account/ui-areas – eigene Favoriten und Reihenfolge.
func (h *Handler) UIAreasSaveWeb(w http.ResponseWriter, r *http.Request) {
	u := getUser(r)
	uid := u.ID
	if uid == "" {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"success": false, "error": "nicht angemeldet"})
		return
	}
	if u.IsSystemUser { // Terminal: Bereiche gelten für alle (wie der Schalter, ui_frame.go)
		writeJSON(w, http.StatusForbidden, map[string]any{"success": false, "error": "am Terminal gilt die Firmenvorgabe"})
		return
	}
	req, ok := readAreaPrefs(r)
	if !ok {
		writeJSON(w, http.StatusBadRequest, map[string]any{"success": false, "error": "ungültige Anordnung"})
		return
	}
	if req.Tree != "" && !req.Reset {
		// Baum der Vorgangsseiten: eigener Schreibweg, nur die beiden bekannten Werte.
		if req.Tree != workTreeModeFull && req.Tree != workTreeModePlant {
			writeJSON(w, http.StatusBadRequest, map[string]any{"success": false, "error": "unbekannte Baum-Ansicht"})
			return
		}
		if err := h.setOwnTreeMode(r.Context(), uid, req.Tree); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"success": false, "error": "nicht gespeichert"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"success": true})
		return
	}
	p := h.ownAreaPrefs(r.Context(), uid)
	switch {
	case req.Reset:
		p = uiAreaPrefs{}
	case req.ResetOrder:
		p.Order = nil
	case req.Fav != "":
		if _, known := navDefByKey(req.Fav); !known {
			writeJSON(w, http.StatusBadRequest, map[string]any{"success": false, "error": "unbekannter Eintrag"})
			return
		}
		var favs []string
		found := false
		for _, k := range p.Favorites {
			if k == req.Fav {
				found = true
				continue
			}
			favs = append(favs, k)
		}
		if !found {
			favs = append(favs, req.Fav)
			if len(favs) > maxAreaFavorites { // der älteste fällt heraus – auch ein ausgeblendeter, keine Sackgasse
				favs = favs[len(favs)-maxAreaFavorites:]
			}
		}
		p.Favorites = favs
	case len(req.Order) > 0:
		p.Order = mergeAreaOrder(p.Order, sanitizeAreaPrefs(uiAreaPrefs{Order: req.Order}).Order)
	default:
		writeJSON(w, http.StatusBadRequest, map[string]any{"success": false, "error": "ungültige Anordnung"})
		return
	}
	if err := h.setOwnAreaPrefs(r.Context(), uid, p); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"success": false, "error": "nicht gespeichert"})
		return
	}
	if req.Reset && h.db != nil { // „alles Eigene“ – auch der Baum (ohne DB schon mit p geleert)
		if err := h.setOwnTreeMode(r.Context(), uid, ""); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"success": false, "error": "nicht gespeichert"})
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}

// UIAreasDefaultSaveWeb: POST /admin/gestaltung/areas – Vorgabe der Firma (system.ui_defaults).
func (h *Handler) UIAreasDefaultSaveWeb(w http.ResponseWriter, r *http.Request) {
	if !h.hasPerm(r, permUIDefaults) {
		writeJSON(w, http.StatusForbidden, map[string]any{"success": false, "error": "keine berechtigung"})
		return
	}
	req, ok := readAreaPrefs(r)
	if !ok {
		writeJSON(w, http.StatusBadRequest, map[string]any{"success": false, "error": "ungültige Anordnung"})
		return
	}
	val := ""
	if order := sanitizeAreaPrefs(uiAreaPrefs{Order: req.Order}).Order; !req.Reset && len(order) > 0 {
		b, _ := json.Marshal(uiAreaPrefs{Order: order}) // nur die Reihenfolge, keine Favoriten
		val = string(b)
	}
	if err := h.setUpdateSetting(r.Context(), keyDefaultUIAreas, val); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"success": false, "error": "nicht gespeichert"})
		return
	}
	resetDefaultsCache()
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}
