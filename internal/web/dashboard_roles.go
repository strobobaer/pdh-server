package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Startseite je Rolle (0.82.85, Entwurf 5.4/10.6; Ziel des Anwenders vom 30.11.2026:
// „eine Grundeinstellung, die mit Widgets angepasst werden kann“).
//
// Die Startseite (Dashboard) eines Benutzers ist: seine eigene Anordnung, sonst die
// Vorgabe seiner Rolle, sonst die Vorgabe der Firma (Core-Einstellungen → Standards),
// sonst die Vorgabe im Code. Wer die Gestaltung verwalten darf (system.ui_defaults),
// übernimmt seine jetzige Startseite als Vorgabe einer Rolle oder setzt sie zurück
// (Verwaltung → Gestaltung → Startseite je Rolle). „Auf Vorgabe zurücksetzen“ im Band
// Dashboard führt damit zur Vorgabe der eigenen Rolle.

const keyRoleWidgetsPrefix = "defaults.dashboard_widgets.role."

var roleKeyRe = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,50}$`)

func roleWidgetsKey(role string) string { return keyRoleWidgetsPrefix + role }
func roleWidgetsInfoKey(role string) string {
	return "defaults.dashboard_role." + role + ".info"
}

// roleWidgetsCache: Vorgaben je Rolle, einmal geladen (wie defaultsCache).
var roleWidgetsCache struct {
	sync.RWMutex
	loaded bool
	m      map[string][]WidgetInstance
}

func resetRoleWidgetsCache() {
	roleWidgetsCache.Lock()
	roleWidgetsCache.loaded = false
	roleWidgetsCache.Unlock()
}

// roleWidgets: Vorgabe der Rolle (nil = keine).
func (h *Handler) roleWidgets(ctx context.Context, role string) []WidgetInstance {
	if !roleKeyRe.MatchString(role) {
		return nil
	}
	if h.db == nil { // nur Tests ohne Datenbank
		return decodeRoleWidgets(h.getUpdateSetting(ctx, roleWidgetsKey(role), ""))
	}
	roleWidgetsCache.RLock()
	loaded := roleWidgetsCache.loaded
	roleWidgetsCache.RUnlock()
	if !loaded {
		m := map[string][]WidgetInstance{}
		rows, err := h.db.Query(ctx, `SELECT key, value FROM app_settings WHERE key LIKE $1`, keyRoleWidgetsPrefix+"%")
		if err == nil {
			for rows.Next() {
				var k, v string
				if rows.Scan(&k, &v) == nil {
					if w := decodeRoleWidgets(v); w != nil {
						m[strings.TrimPrefix(k, keyRoleWidgetsPrefix)] = w
					}
				}
			}
			rows.Close()
		}
		if err != nil || rows.Err() != nil {
			return nil // nicht zwischenspeichern; beim nächsten Aufruf neu versuchen
		}
		roleWidgetsCache.Lock()
		roleWidgetsCache.m, roleWidgetsCache.loaded = m, true
		roleWidgetsCache.Unlock()
	}
	roleWidgetsCache.RLock()
	defer roleWidgetsCache.RUnlock()
	if w, ok := roleWidgetsCache.m[role]; ok {
		return append([]WidgetInstance(nil), w...)
	}
	return nil
}

// decodeRoleWidgets: gespeicherte Vorgabe lesen (leer oder ungültig = keine).
func decodeRoleWidgets(raw string) []WidgetInstance {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var w []WidgetInstance
	if json.Unmarshal([]byte(raw), &w) != nil {
		return nil
	}
	if w == nil {
		w = []WidgetInstance{}
	}
	return w
}

// roleDashRow: eine Rolle in der Karte „Startseite je Rolle“.
type roleDashRow struct {
	Key, Label string
	Set        bool
	Info       string // wann und von wem zuletzt gesetzt
	Count      int    // Zahl der Kacheln der Vorgabe
}

// roleDashRows: alle Rollen mit dem Stand ihrer Vorgabe.
func (h *Handler) roleDashRows(ctx context.Context) []roleDashRow {
	if h.db == nil {
		return nil
	}
	rows, err := h.db.Query(ctx, `SELECT key, label FROM roles ORDER BY label, key`)
	if err != nil {
		componentLog("gestaltung").Error().Err(err).Msg("rollen lesen")
		return nil
	}
	var out []roleDashRow
	for rows.Next() {
		var r roleDashRow
		if rows.Scan(&r.Key, &r.Label) == nil && roleKeyRe.MatchString(r.Key) {
			out = append(out, r)
		}
	}
	rows.Close()
	for i := range out {
		w := h.roleWidgets(ctx, out[i].Key)
		out[i].Set, out[i].Count = w != nil, len(w)
		if out[i].Set {
			out[i].Info = h.appSetting(ctx, roleWidgetsInfoKey(out[i].Key), "")
		}
	}
	return out
}

// roleExists: gibt es die Rolle?
func (h *Handler) roleExists(ctx context.Context, role string) bool {
	if h.db == nil {
		return true
	}
	var ok bool
	_ = h.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM roles WHERE key = $1)`, role).Scan(&ok)
	return ok
}

// DashboardRoleDefaultWeb: POST /admin/gestaltung/startseite-rolle – role, action=set
// (die jetzige Startseite der handelnden Person wird die Vorgabe der Rolle) oder reset.
func (h *Handler) DashboardRoleDefaultWeb(w http.ResponseWriter, r *http.Request) {
	if !h.hasPerm(r, permUIDefaults) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Formular konnte nicht gelesen werden", http.StatusBadRequest)
		return
	}
	u := getUser(r)
	ctx := r.Context()
	role := strings.TrimSpace(r.FormValue("role"))
	back := func(msg string) {
		http.Redirect(w, r, "/admin/gestaltung?rolle="+url.QueryEscape(msg)+"#startseite-rollen", http.StatusSeeOther)
	}
	if !roleKeyRe.MatchString(role) || !h.roleExists(ctx, role) {
		back("Unbekannte Rolle")
		return
	}
	var err error
	switch r.FormValue("action") {
	case "set":
		list, serr := sanitizeWidgets(h.userWidgets(ctx, u.ID))
		if serr != nil {
			back("Nicht gespeichert: " + serr.Error())
			return
		}
		b, _ := json.Marshal(layoutWidgets(list))
		if err = h.setUpdateSetting(ctx, roleWidgetsKey(role), string(b)); err == nil {
			info := time.Now().Format("02.01.2006 15:04") + " von " + strings.TrimSpace(u.FirstName+" "+u.LastName)
			err = h.setUpdateSetting(ctx, roleWidgetsInfoKey(role), info)
		}
	case "reset":
		if err = h.setUpdateSetting(ctx, roleWidgetsKey(role), ""); err == nil {
			err = h.setUpdateSetting(ctx, roleWidgetsInfoKey(role), "")
		}
	default:
		back("Unbekannte Aktion")
		return
	}
	resetRoleWidgetsCache()
	if err != nil {
		back("Nicht gespeichert")
		return
	}
	componentLog("gestaltung").Info().Str("rolle", role).Str("aktion", r.FormValue("action")).Str("user", u.ID).Msg("startseite je rolle")
	back("gespeichert")
}
