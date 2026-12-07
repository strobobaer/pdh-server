package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Cockpit der Core-Einstellungen (Baum und Detail Paket 3a, Aufgabe 12; Entscheidung des
// Anwenders: „frei aus Widgets“). Im neuen Rahmen zeigen die Core-Einstellungen ohne Auswahl im
// Baum ein Widget-Raster wie die Startseite (widget_board.go). Die Zusammenstellung steht je
// Person in user_widget_layouts (Migration `user_widget_layouts`, page = 'cockpit'); ohne eigene gilt die
// Firmenvorgabe (app_settings keyDefaultCockpit), sonst die Vorgabe im Programm. Jedes Widget
// ist nur sichtbar, wenn die Person seinen Abschnitt öffnen darf (cockpitCan); die Startseite
// (users.dashboard_widgets) bleibt unberührt.

const keyDefaultCockpit = "defaults.widgets.cockpit"

// errCockpitNotSaved: Fehlertext beim Speichern – nie der Wortlaut der Datenbank.
var errCockpitNotSaved = errors.New("nicht gespeichert")

var cockpitBoard = widgetBoard{
	Key:        "cockpit",
	Base:       "/core/settings/cockpit",
	Defs:       cockpitDefs,
	Categories: cockpitCategories,
	Default:    defaultCockpitWidgets,
	Load:       cockpitLoad,
	Store:      cockpitStore,
}

// cockpitLoad: eigene Zusammenstellung → Firmenvorgabe → Vorgabe im Programm. Zum Anzeigen: ein
// Lesefehler steht im Protokoll, die Seite zeigt dann die Vorgabe im Programm.
func cockpitLoad(h *Handler, ctx context.Context, uid string) []WidgetInstance {
	list, err := cockpitLoadErr(h, ctx, uid)
	if err != nil {
		componentLog("system").Warn().Err(err).Msg("cockpit laden")
		return layoutWidgets(defaultCockpitWidgets())
	}
	return list
}

// cockpitLoadErr: wie cockpitLoad, aber ein Lesefehler kommt zurück – für Wege, die das Gelesene
// speichern („Als Standard für alle“): dort darf nie die Vorgabe im Programm still an die Stelle der
// eigenen Zusammenstellung treten.
func cockpitLoadErr(h *Handler, ctx context.Context, uid string) ([]WidgetInstance, error) {
	if h.db != nil && uid != "" {
		var own []byte
		var firm *string
		err := h.db.QueryRow(ctx, `SELECT (SELECT widgets FROM user_widget_layouts WHERE user_id = $1::uuid AND page = 'cockpit'),
			(SELECT value FROM app_settings WHERE key = $2)`, uid, keyDefaultCockpit).Scan(&own, &firm)
		if err == nil && h.cockpitReadHook != nil {
			err = h.cockpitReadHook()
		}
		if err != nil {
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
	return layoutWidgets(defaultCockpitWidgets()), nil
}

// cockpitStore: eigene Zusammenstellung speichern; nil = zurücksetzen (Zeile löschen).
func cockpitStore(h *Handler, ctx context.Context, uid string, list []WidgetInstance) error {
	if h.db == nil {
		return errCockpitNotSaved
	}
	var err error
	if list == nil {
		_, err = h.db.Exec(ctx, `DELETE FROM user_widget_layouts WHERE user_id = $1::uuid AND page = 'cockpit'`, uid)
	} else {
		data, _ := json.Marshal(list)
		_, err = h.db.Exec(ctx, `INSERT INTO user_widget_layouts (user_id, page, widgets) VALUES ($1::uuid, 'cockpit', $2::jsonb)
			ON CONFLICT (user_id, page) DO UPDATE SET widgets = EXCLUDED.widgets, updated_at = now()`, uid, string(data))
	}
	if err != nil {
		componentLog("system").Error().Err(err).Str("user", uid).Msg("cockpit speichern")
		return errCockpitNotSaved
	}
	return nil
}

// cockpitCan: darf die Person ein Widget des Cockpits sehen? Recht = Alternativen mit „|“:
// "leaf:<blatt>" über settingsLeafVisible (dieselbe Prüfung wie Einstellbaum und Seite),
// cockpitPermLE = Reiter Cloudflare-Tunnel und Karte der Zertifikate. Alles andere – auch ""
// und ein unbekanntes Blatt – ist nicht erlaubt. Gäste, Systembenutzer (Terminal) und die
// Kurzsitzung am Leitstand sehen nichts.
func (h *Handler) cockpitCan(r *http.Request, b *BaseData) func(string) bool {
	if !coreOpen(r) || b == nil || b.IsSystemUser || b.IsBoardVisit {
		return func(string) bool { return false }
	}
	c := h.settingsCanFor(r, b)
	return func(perm string) bool {
		for _, alt := range strings.Split(perm, "|") {
			if key, ok := strings.CutPrefix(alt, "leaf:"); ok {
				if key != "" && settingsLeafVisible(key, c) {
					return true
				}
				continue
			}
			if alt == cockpitPermLE && settingsLeafVisible("srv:cloudflare", c) && h.certCanManage(r) {
				return true
			}
		}
		return false
	}
}

// cockpitAccess: eigene Rechteprüfung der Cockpit-Routen – angemeldete Person, die mindestens
// ein Widget des Cockpits sehen darf (wie attachSettingsTree; das Blatt „Kategorien“ sieht
// jede Person, es öffnet das Cockpit nicht). Liefert die Prüfung je Widget.
func (h *Handler) cockpitAccess(r *http.Request) (func(string) bool, bool) {
	if !coreOpen(r) {
		return nil, false
	}
	b := h.cockpitBase(r)
	can := h.cockpitCan(r, &b)
	if !can(cockpitPermWarnings) {
		return nil, false
	}
	return can, true
}

// cockpitBase: schlanke Kopfdaten für die Rechteprüfung der Cockpit-Routen – nur die Teile, die
// cockpitCan liest (Sprache, Systembenutzer, Kurzsitzung am Leitstand, Datensicherung für das
// Blatt nav:backup, Navigationsrecht). Das volle baseData (Firma, Navigation, Bereiche …) kostete
// je Widget-Abruf rund 20 Abfragen; TestCockpitStoreIntegration vergleicht beide.
func (h *Handler) cockpitBase(r *http.Request) BaseData {
	u := getUser(r)
	b := BaseData{Lang: h.requestLang(r), IsSystemUser: u.IsSystemUser, IsBoardVisit: isBoardVisit(r), CanBackup: h.canBackup(r)}
	b.navCan = func(p string) bool { return h.hasPerm(r, p) }
	return b
}

// CockpitWidgetWeb: GET /core/settings/cockpit/w/{id} – Inhalt eines Widgets.
func (h *Handler) CockpitWidgetWeb(w http.ResponseWriter, r *http.Request) {
	can, ok := h.cockpitAccess(r)
	if !ok {
		http.Error(w, tr(h.requestLang(r), "Keine Berechtigung."), http.StatusForbidden)
		return
	}
	h.widgetFragment(w, r, cockpitBoard, can)
}

// CockpitWidgetsSaveWeb: POST /core/settings/cockpit/widgets – eigene Zusammenstellung
// (JSON wie die Startseite; {"reset":true} = wieder die Vorgabe).
func (h *Handler) CockpitWidgetsSaveWeb(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.cockpitAccess(r); !ok {
		http.Error(w, tr(h.requestLang(r), "Keine Berechtigung."), http.StatusForbidden)
		return
	}
	h.widgetsSave(w, r, cockpitBoard)
}

// CockpitDefaultWeb: POST /core/settings/cockpit/default – „Als Standard für alle“ (action=set:
// die eigene Zusammenstellung wird Firmenvorgabe, die eigene Zeile entfällt) bzw. Werksvorgabe
// (action=reset). Nur mit Oberflächen-Vorgaben überall (coreMay; Gate-Regel in perm_gate.go).
func (h *Handler) CockpitDefaultWeb(w http.ResponseWriter, r *http.Request) {
	lang := h.requestLang(r)
	if !h.coreMay(r, permUIDefaults) {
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
		list, err := cockpitLoadErr(h, ctx, u.ID)
		if err != nil { // nie die Vorgabe im Programm als Firmenvorgabe speichern
			componentLog("konfiguration").Error().Err(err).Str("aktion", action).Msg("cockpit-vorgabe lesen")
			http.Error(w, tr(lang, "Nicht gespeichert."), http.StatusInternalServerError)
			return
		}
		data, _ := json.Marshal(list)
		value = string(data)
		info = time.Now().Format("02.01.2006 15:04") + " von " + strings.TrimSpace(u.FirstName+" "+u.LastName)
	}
	if err := h.cockpitSetDefault(ctx, u.ID, value, info, action == "set"); err != nil {
		componentLog("konfiguration").Error().Err(err).Str("aktion", action).Msg("cockpit-vorgabe")
		http.Error(w, tr(lang, "Nicht gespeichert."), http.StatusInternalServerError)
		return
	}
	componentLog("konfiguration").Info().Str("standard", "cockpit").Str("aktion", action).Str("user", u.ID).Msg("standard für alle gesetzt")
	msg := tr(lang, "Cockpit: deine Zusammenstellung ist jetzt Standard für alle")
	if action == "reset" {
		msg = tr(lang, "Cockpit: Werksvorgabe gilt wieder für alle")
	}
	http.Redirect(w, r, coreSettingsBack(r, "/core/settings?notice="+url.QueryEscape(msg)), http.StatusSeeOther)
}

// cockpitSetDefault: Firmenvorgabe, Vermerk „gesetzt von“ und (beim Setzen) die eigene Zeile in
// einem Schritt – die Person folgt danach selbst der Vorgabe.
func (h *Handler) cockpitSetDefault(ctx context.Context, uid, value, info string, dropOwn bool) error {
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	for k, v := range map[string]string{keyDefaultCockpit: value, defaultsInfoKey("cockpit"): info} {
		if _, err := tx.Exec(ctx, `INSERT INTO app_settings (key, value, updated_at) VALUES ($1, $2, NOW())
			ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = NOW()`, k, v); err != nil {
			return err
		}
	}
	if dropOwn {
		if _, err := tx.Exec(ctx, `DELETE FROM user_widget_layouts WHERE user_id = $1::uuid AND page = 'cockpit'`, uid); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}
