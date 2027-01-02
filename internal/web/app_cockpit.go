package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/tooling"
	"pdh/internal/core/urgency"
	"pdh/internal/core/users"
)

// Startbildschirm der PDH-App (docs/app-startbildschirm-api.md):
//
//	GET  /api/app/v1/cockpit           Kacheln mit Zahlen in der gewählten Reihenfolge
//	GET  /api/app/v1/work/open?type=   alle sichtbaren offenen Vorgänge einer Art – was die Kachel zählt
//	GET  /app/cockpit                  im PDH: Kacheln auswählen und ordnen
//	POST /app/cockpit                  speichern, zurücksetzen, Vorgabe für alle
//
// Die Zusammenstellung steht je Person in user_widget_layouts (page = appCockpitPage); ohne eigene gilt die
// Firmenvorgabe (app_settings keyDefaultAppCockpit), sonst die Vorgabe im Programm. Am Team-Gerät gilt die Firmenvorgabe.
// Eine Kachel erscheint nur mit dem Recht für ihren Bereich.

const (
	appCockpitURL        = "/app/cockpit"
	appCockpitPage       = "app-cockpit"
	keyDefaultAppCockpit = "defaults.app.cockpit"
)

// appTile: eine Kachel. on = in der Vorgabe im Programm; ohne Icon gilt das Symbol der Vorgangsart.
type appTile struct {
	Key, Label, Icon, Hint string
	on                     bool
}

var appTiles = []appTile{
	{"fault", "Offene Störungen", "", "Alle offenen Störungen, die du sehen darfst", true},
	{"task", "Offene Aufgaben", "", "Alle offenen Aufgaben, die du sehen darfst", true},
	{"maintenance", "Wartungen", "", "Offene Wartungen mit fälligen und überfälligen", true},
	{"assign", "Offene Zuweisungen", "ti-user-plus", "Vorgänge ohne Zuständige, die du verteilen darfst", true},
	{"mine", "Meine Vorgänge", "ti-user-check", "Vorgänge, für die du zuständig bist", true},
	{"tooling", "Werkzeuge", "ti-blade", "Werkzeuge mit Zustand und Ort", true},
	{"equipment", "Betriebsmittel", "ti-forklift", "Geräte und Fahrzeuge mit Prüffristen", true},
	{"stock", "Lager", "ti-package", "Ersatzteile suchen und buchen", true},
	{"time", "Zeiten", "ti-clock", "Deine Stunden in dieser Woche", true},
	{"ticket", "Offene Tickets", "", "Alle offenen Tickets, die du sehen darfst", false},
	{"forms", "Formulare", "ti-forms", "Formulare ausfüllen", false},
	{"shifts", "Schichtplan", "ti-calendar-user", "Wer arbeitet wann", false},
	{"chat", "Chat", "ti-messages", "Nachrichten lesen und schreiben", false},
	{"library", "Infothek", "ti-books", "Anlagen, Dokumente und Wissen nachschlagen", false},
}

func appTileByKey(key string) (appTile, bool) {
	for _, t := range appTiles {
		if t.Key == key {
			if t.Icon == "" {
				t.Icon = recordIcon(key)
			}
			return t, true
		}
	}
	return appTile{}, false
}

func appCockpitBuiltin() []string {
	var out []string
	for _, t := range appTiles {
		if t.on {
			out = append(out, t.Key)
		}
	}
	return out
}

// appCockpitClean: nur bekannte Kacheln, jede einmal.
func appCockpitClean(in []string) []string {
	out := []string{}
	for _, k := range in {
		if _, ok := appTileByKey(k); ok && !slices.Contains(out, k) {
			out = append(out, k)
		}
	}
	return out
}

// appCockpitKeys: die Zusammenstellung der Person; own = sie hat eine eigene. uid leer = Firmenvorgabe.
func (h *Handler) appCockpitKeys(ctx context.Context, uid string) (keys []string, own bool, err error) {
	var mine []byte
	var firm *string
	if err := h.db.QueryRow(ctx, `SELECT (SELECT widgets FROM user_widget_layouts WHERE user_id = NULLIF($1, '')::uuid AND page = $2),
		(SELECT value FROM app_settings WHERE key = $3)`, uid, appCockpitPage, keyDefaultAppCockpit).Scan(&mine, &firm); err != nil {
		return nil, false, err
	}
	var list []string
	if len(mine) > 0 && json.Unmarshal(mine, &list) == nil {
		return appCockpitClean(list), true, nil
	}
	list = nil
	if firm != nil && strings.TrimSpace(*firm) != "" && json.Unmarshal([]byte(*firm), &list) == nil {
		return appCockpitClean(list), false, nil
	}
	return appCockpitBuiltin(), false, nil
}

// appTileMay: darf die Person den Bereich der Kachel öffnen? kind = Freigabe der Vorgangsart am Gerät (am PC immer wahr).
func (h *Handler) appTileMay(r *http.Request, key string, kind func(string) bool) bool {
	switch key {
	case "fault", "ticket", "task", "maintenance":
		return kind(key) && h.appSees(r, key)
	case "mine":
		return slices.ContainsFunc(appWorkKinds, func(k string) bool { return kind(k) && h.appSees(r, k) })
	case "assign":
		return slices.ContainsFunc(h.appAssignKinds(r), kind)
	case "tooling":
		return h.toolingMay(r, permToolingView)
	case "equipment":
		return h.canViewEquipment(r)
	case "stock":
		return h.canSeeInventory(r)
	case "time":
		return h.appIsPerson(r)
	case "forms":
		return h.hasPerm(r, permAppForms)
	case "shifts":
		return h.canPlannerView(r)
	case "chat":
		return h.appCanChat(r)
	case "library":
		return h.canViewInfra(r) || h.canMSView(r)
	}
	return false
}

// appTileValue: Zahl und Zusatz der Kachel. Alert = etwas ist überfällig oder knapp.
type appTileValue struct {
	Value, Sub string
	Alert      bool
}

// appWorkKinds: Vorgangsarten der App in der Reihenfolge der Liste.
var appWorkKinds = []string{"fault", "ticket", "task", "maintenance"}

// AppCockpitAPI: GET /api/app/v1/cockpit.
func (h *Handler) AppCockpitAPI(w http.ResponseWriter, r *http.Request) {
	if !h.appLibraryGate(w, r, func(*http.Request) bool { return true }) {
		return
	}
	uid := getUser(r).ID
	if crewOf(r.Context()) != nil {
		uid = ""
	}
	keys, _, err := h.appCockpitKeys(r.Context(), uid)
	if err != nil {
		appUnavailable(w, err, "cockpit", "", "startbildschirm: zusammenstellung")
		return
	}
	lang := h.requestLang(r)
	tiles := []map[string]any{}
	for _, k := range keys {
		if !h.appTileMay(r, k, func(kind string) bool { return appKindOn(r, kind) }) {
			continue
		}
		t, _ := appTileByKey(k)
		it := map[string]any{"key": k, "label": tr(lang, t.Label), "value": "", "sub": "", "alert": false}
		v, err := h.appTileLoad(r, k)
		if err != nil { // eine Kachel ohne Zahl ist besser als kein Startbildschirm
			componentLog("app").Error().Err(err).Str("kachel", k).Msg("startbildschirm: zahl laden")
			it["failed"] = true
		} else {
			it["value"], it["sub"], it["alert"] = v.Value, v.Sub, v.Alert
		}
		tiles = append(tiles, it)
	}
	out := map[string]any{"tiles": tiles, "new_faults": []map[string]any{}}
	if appKindOn(r, "fault") && h.appSees(r, "fault") {
		if list, err := h.appNewFaults(r); err != nil { // die Kacheln gehen vor
			componentLog("app").Error().Err(err).Msg("startbildschirm: neue störungen laden")
		} else {
			items := []map[string]any{}
			for _, f := range list {
				items = append(items, map[string]any{"id": f.ID, "title": f.Title, "priority": f.Priority, "asset": f.Asset, "created_at": f.At.UTC().Format(time.RFC3339)})
			}
			out["new_faults"] = items
		}
	}
	terminalJSON(w, http.StatusOK, out)
}

func (h *Handler) appTileLoad(r *http.Request, key string) (appTileValue, error) {
	ctx, lang := r.Context(), h.requestLang(r)
	join := func(parts ...string) string {
		return strings.Join(slices.DeleteFunc(parts, func(s string) bool { return s == "" }), " · ")
	}
	some := func(n int, text string) string {
		if n == 0 {
			return ""
		}
		return tr(lang, text, n)
	}
	switch key {
	case "fault", "ticket", "task", "maintenance":
		c, err := h.appOpenCount(r, key)
		if err != nil {
			return appTileValue{}, err
		}
		v := appTileValue{Value: strconv.Itoa(c.open), Alert: c.late > 0}
		if key == "maintenance" {
			v.Sub = join(some(c.due, "%d heute fällig"), some(c.late, "%d überfällig"))
		} else {
			v.Sub = join(some(c.fresh, "%d neu"), some(c.late, "%d überfällig"))
		}
		return v, nil
	case "mine":
		rows, err := h.appOpenWork(r, getUser(r).ID, h.appWorkKindsOf(r))
		n := strconv.Itoa(len(rows))
		if len(rows) >= appWorkLimit {
			n += "+"
		}
		return appTileValue{Value: n}, err
	case "assign":
		n, faults, err := 0, 0, error(nil)
		for _, g := range h.appUnassigned(r) {
			n += len(g.Items) + g.More
			if g.Kind == "fault" {
				faults = len(g.Items) + g.More
			}
		}
		return appTileValue{Value: strconv.Itoa(n), Sub: some(faults, "davon %d Störungen"), Alert: n > 0}, err
	case "tooling":
		all, places, err := h.toolingAll(r)
		if err != nil {
			return appTileValue{}, err
		}
		due, err := h.toolingDuePlaces(ctx, places, all)
		if err != nil {
			return appTileValue{}, err
		}
		total, wait := 0, 0
		for _, t := range all {
			if t.Status == tooling.Retired {
				continue
			}
			total++
			if t.ToSharpen() {
				wait++
			}
		}
		late := slices.ContainsFunc(due, func(p toolingPlaceRow) bool { return p.Due.Level == tooling.LevelDue })
		return appTileValue{Value: strconv.Itoa(total), Sub: join(some(wait, "%d zum Schärfen"), some(len(due), "%d Wechsel fällig")), Alert: late}, nil
	case "equipment":
		o, err := h.equipmentOverviewFor(r)
		return appTileValue{Value: strconv.Itoa(o.Total), Sub: join(some(o.Overdue, "%d Prüfungen überfällig"), some(o.Soon, "%d bald fällig")), Alert: o.Overdue > 0}, err
	case "stock":
		sc, err := h.stockScopeFor(r)
		if err != nil {
			return appTileValue{}, err
		}
		var total, low, crit int
		err = h.db.QueryRow(ctx, `WITH `+stockPartDeptCTE+` SELECT COUNT(*), COUNT(*) FILTER (WHERE min_qty > 0 AND stock_qty <= min_qty),
				COUNT(*) FILTER (WHERE min_qty > 0 AND critical_qty > 0 AND stock_qty <= critical_qty)
			FROM spare_parts sp WHERE active AND hidden_at IS NULL AND `+stockPartVisibleSQL("sp", 1), sc.Arg()).Scan(&total, &low, &crit)
		return appTileValue{Value: strconv.Itoa(total), Sub: join(some(low, "%d knapp"), some(crit, "%d kritisch")), Alert: crit > 0}, err
	case "time":
		if crewOf(ctx) != nil { // die Stunden gehören einer Person, nicht dem Team
			return appTileValue{}, nil
		}
		d, err := loadStatMyHours(h, ctx, getUser(r).ID, WidgetInstance{}, nil)
		s, _ := d.(statData)
		return appTileValue{Value: s.Value, Sub: s.Sub}, err
	}
	return appTileValue{}, nil
}

// appKindOn: Art am Gerät freigegeben? Ohne App-Gerät (PDH im Browser, cockpit_start.go) gelten nur die Rechte der Person.
func appKindOn(r *http.Request, kind string) bool {
	dev := appDevice(r)
	return dev == nil || appKindAllowed(dev, kind)
}

// appWorkKindsOf: Vorgangsarten, die Gerät und Person sehen.
func (h *Handler) appWorkKindsOf(r *http.Request) []string {
	var out []string
	for _, k := range appWorkKinds {
		if appKindOn(r, k) && h.appSees(r, k) {
			out = append(out, k)
		}
	}
	return out
}

// ── Alle offenen Vorgänge einer Art ─────────────────────────────────────────

// appOpenFrom: FROM und WHERE der offenen Vorgänge einer Art in der Sicht der Person.
func (h *Handler) appOpenFrom(r *http.Request, kind string) (ck copilotKind, from string, args []any) {
	ck, _ = copilotKindByKey(kind)
	cond, args := sightSQL(h.requestScope(r), ck.ScopeRef, "r", 0)
	return ck, ` FROM ` + ck.Table + ` r LEFT JOIN infrastructure i ON i.id = r.infrastructure_id WHERE ` + copilotOpenCond + ` AND r.archived_at IS NULL` + cond, args
}

type appOpenCounts struct{ open, fresh, due, late int }

// appOpenCount: wie viele Vorgänge die Liste (AppWorkOpenAPI) hat; fresh = noch nicht begonnen, late wie appAddWait.
func (h *Handler) appOpenCount(r *http.Request, kind string) (c appOpenCounts, err error) {
	_, from, args := h.appOpenFrom(r, kind)
	day := "'" + listToday().Format("2006-01-02") + "'::date"
	err = h.db.QueryRow(r.Context(), `SELECT COUNT(*), COUNT(*) FILTER (WHERE r.status::text IN ('open', 'detected')),
		COUNT(*) FILTER (WHERE r.due_date::date = `+day+`), COUNT(*) FILTER (WHERE r.due_date::date < `+day+` AND `+sqlDueCounts(kind, "r")+`)`+from, args...).
		Scan(&c.open, &c.fresh, &c.due, &c.late)
	return c, err
}

type appNewFault struct {
	ID, Title, Priority, Asset string
	At                         time.Time
}

// appNewFaults: Störungen, die noch niemand begonnen hat, aus den letzten 24 Stunden, die neueste zuerst; eigene Meldungen
// nicht. Welche davon die Person schon gesehen hat, merkt sich die App.
func (h *Handler) appNewFaults(r *http.Request) ([]appNewFault, error) {
	_, from, args := h.appOpenFrom(r, "fault")
	args = append(args, getUser(r).ID)
	rows, err := h.db.Query(r.Context(), `SELECT r.id::text, r.title, r.severity::text, COALESCE(i.name, ''), r.created_at`+from+
		` AND r.status::text = 'detected' AND r.created_at > now() - interval '24 hours' AND r.created_by IS DISTINCT FROM $`+strconv.Itoa(len(args))+`::uuid
		ORDER BY r.created_at DESC, r.id DESC LIMIT 20`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []appNewFault
	for rows.Next() {
		var x appNewFault
		if err := rows.Scan(&x.ID, &x.Title, &x.Priority, &x.Asset, &x.At); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// AppWorkOpenAPI: GET /api/app/v1/work/open?type=fault – die dringendsten appWorkLimit, „total“ zählt alle.
func (h *Handler) AppWorkOpenAPI(w http.ResponseWriter, r *http.Request) {
	kind := r.URL.Query().Get("type")
	if !slices.Contains(appWorkKinds, kind) {
		appJSONErr(w, http.StatusUnprocessableEntity, "app_invalid_input", "app_invalid_input")
		return
	}
	if !h.appLibraryGate(w, r, func(r *http.Request) bool { return slices.Contains(h.appWorkKindsOf(r), kind) }) {
		return
	}
	fail := func(err error) { appUnavailable(w, err, kind, "", "offene vorgänge") }
	c, err := h.appOpenCount(r, kind)
	if err != nil {
		fail(err)
		return
	}
	ck, from, args := h.appOpenFrom(r, kind)
	prio := "''"
	if ck.PrioCol != "" {
		prio = "COALESCE(r." + ck.PrioCol + "::text, '')"
	}
	rows, err := h.db.Query(r.Context(), `SELECT r.id::text, r.`+ck.TitleCol+`::text, r.status::text, `+prio+`, COALESCE(i.id::text, ''), COALESCE(i.name, ''), r.due_date::date, r.updated_at`+
		from+` ORDER BY `+urgency.OrderBy(prio, "r.due_date", "r.created_at", "r.id")+` LIMIT `+fmt.Sprint(appWorkLimit), args...)
	if err != nil {
		fail(err)
		return
	}
	defer rows.Close()
	var list []myWorkRow
	for rows.Next() {
		x := myWorkRow{Type: kind}
		if err := rows.Scan(&x.ID, &x.Title, &x.Status, &x.Priority, &x.AssetID, &x.AssetName, &x.Due, &x.UpdatedAt); err != nil {
			fail(err)
			return
		}
		list = append(list, x)
	}
	if err := rows.Err(); err != nil {
		fail(err)
		return
	}
	items := appWorkItems(list)
	h.appAddWait(r.Context(), items)
	h.appAddAssignees(r.Context(), items)
	terminalJSON(w, http.StatusOK, map[string]any{"items": items, "total": c.open})
}

// ── Gestalten im PDH ────────────────────────────────────────────────────────

type appCockpitTile struct {
	appTile
	On bool
}

type appCockpitPageData struct {
	BaseData
	Tiles            []appCockpitTile // gewählte in ihrer Reihenfolge, danach die übrigen
	Own, Firm        bool             // eigene Zusammenstellung; darf die Vorgabe für alle setzen
	FirmInfo, Notice string
}

// AppCockpitPage: GET /app/cockpit.
func (h *Handler) AppCockpitPage(w http.ResponseWriter, r *http.Request) {
	lang := h.requestLang(r)
	if !h.appIsPerson(r) {
		http.Error(w, tr(lang, "Keine Berechtigung."), http.StatusForbidden)
		return
	}
	ctx := r.Context()
	keys, own, err := h.appCockpitKeys(ctx, getUser(r).ID)
	if err != nil {
		componentLog("app").Error().Err(err).Msg("startbildschirm der app laden")
		http.Error(w, tr(lang, "Die Daten konnten nicht geladen werden."), http.StatusInternalServerError)
		return
	}
	d := &appCockpitPageData{BaseData: h.baseData(r, "app_cockpit", "Startbildschirm der App", ""), Own: own, Firm: h.coreMay(r, permUIDefaults)}
	if d.Firm {
		d.FirmInfo = h.appSetting(ctx, defaultsInfoKey(appCockpitPage), "")
	}
	switch r.URL.Query().Get("ok") {
	case "save":
		d.Notice = tr(lang, "Dein Startbildschirm ist gespeichert. Die App zeigt ihn beim nächsten Öffnen.")
	case "reset":
		d.Notice = tr(lang, "Für dich gilt wieder die Vorgabe.")
	case "firm":
		d.Notice = tr(lang, "Diese Zusammenstellung ist jetzt die Vorgabe für alle.")
	case "firm_reset":
		d.Notice = tr(lang, "Für alle gilt wieder die Vorgabe ab Werk.")
	}
	always := func(string) bool { return true }
	for _, k := range keys {
		if t, ok := appTileByKey(k); ok && (d.Firm || h.appTileMay(r, k, always)) {
			d.Tiles = append(d.Tiles, appCockpitTile{t, true})
		}
	}
	for _, x := range appTiles {
		if t, _ := appTileByKey(x.Key); !slices.Contains(keys, t.Key) && (d.Firm || h.appTileMay(r, t.Key, always)) {
			d.Tiles = append(d.Tiles, appCockpitTile{t, false})
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	h.render(w, "app_cockpit", d)
}

// AppCockpitSaveWeb: POST /app/cockpit (tile=… in der gewählten Reihenfolge, action=save|reset|firm|firm_reset).
// Die Vorgabe für alle nur mit permUIDefaults überall.
func (h *Handler) AppCockpitSaveWeb(w http.ResponseWriter, r *http.Request) {
	lang := h.requestLang(r)
	_ = r.ParseForm()
	action := r.PostForm.Get("action")
	firm := action == "firm" || action == "firm_reset"
	if !h.appIsPerson(r) || (firm && !h.coreMay(r, permUIDefaults)) {
		http.Error(w, tr(lang, "Keine Berechtigung."), http.StatusForbidden)
		return
	}
	if !slices.Contains([]string{"save", "reset", "firm", "firm_reset"}, action) {
		http.Error(w, tr(lang, "Ungültige Anfrage."), http.StatusBadRequest)
		return
	}
	keys := appCockpitClean(r.PostForm["tile"])
	if len(keys) == 0 && (action == "save" || action == "firm") {
		http.Error(w, tr(lang, "Bitte mindestens eine Kachel auswählen."), http.StatusUnprocessableEntity)
		return
	}
	if err := h.appCockpitStore(r.Context(), getUser(r), action, keys); err != nil {
		componentLog("app").Error().Err(err).Str("aktion", action).Msg("startbildschirm der app speichern")
		http.Error(w, tr(lang, "Nicht gespeichert."), http.StatusInternalServerError)
		return
	}
	if firm {
		componentLog("konfiguration").Info().Str("standard", "app-startbildschirm").Str("aktion", action).Str("user", getUser(r).ID).Msg("standard für alle gesetzt")
	}
	http.Redirect(w, r, appCockpitURL+"?ok="+url.QueryEscape(action), http.StatusSeeOther)
}

// appCockpitStore: die eigene Zeile oder die Firmenvorgabe. Wer die Vorgabe setzt, folgt ihr danach selbst.
func (h *Handler) appCockpitStore(ctx context.Context, u *users.User, action string, keys []string) error {
	data, err := json.Marshal(keys)
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, h.db, func(tx pgx.Tx) error {
		if action == "save" {
			_, err := tx.Exec(ctx, `INSERT INTO user_widget_layouts (user_id, page, widgets) VALUES ($1::uuid, $2, $3::jsonb)
				ON CONFLICT (user_id, page) DO UPDATE SET widgets = EXCLUDED.widgets, updated_at = now()`, u.ID, appCockpitPage, string(data))
			return err
		}
		if action != "firm_reset" {
			if _, err := tx.Exec(ctx, `DELETE FROM user_widget_layouts WHERE user_id = $1::uuid AND page = $2`, u.ID, appCockpitPage); err != nil {
				return err
			}
		}
		if action == "reset" {
			return nil
		}
		value, info := "", ""
		if action == "firm" {
			value, info = string(data), time.Now().Format("02.01.2006 15:04")+" von "+strings.TrimSpace(u.FirstName+" "+u.LastName)
		}
		for k, v := range map[string]string{keyDefaultAppCockpit: value, defaultsInfoKey(appCockpitPage): info} {
			if _, err := tx.Exec(ctx, `INSERT INTO app_settings (key, value, updated_at) VALUES ($1, $2, NOW())
				ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = NOW()`, k, v); err != nil {
				return err
			}
		}
		return nil
	})
}
