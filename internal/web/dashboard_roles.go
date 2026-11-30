package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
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
//
// Kein Zwischenspeicher: gelesen wird beim Aufbau der Startseite genau ein Schlüssel
// (Hauptschlüssel von app_settings) – so sehen beide Server des Verbunds eine Änderung
// sofort. Die Widgets selbst laden beim Empfänger mit dessen Rechten (dashboard_widgets.go);
// eine Vorgabe ist nur die Anordnung.

const keyRoleWidgetsPrefix = "defaults.dashboard_widgets.role."

// roleKeyRe: Rollenschlüssel (roles.key ist VARCHAR(50)); Punkt, Bindestrich, Unterstrich.
var roleKeyRe = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,50}$`)

func roleWidgetsKey(role string) string { return keyRoleWidgetsPrefix + role }
func roleWidgetsInfoKey(role string) string {
	return "defaults.dashboard_role." + role + ".info"
}

// roleWidgets: Vorgabe der Rolle (nil = keine; eine leere Liste ist eine Vorgabe).
func (h *Handler) roleWidgets(ctx context.Context, role string) []WidgetInstance {
	if !roleKeyRe.MatchString(role) {
		return nil
	}
	return decodeRoleWidgets(h.getUpdateSetting(ctx, roleWidgetsKey(role), ""))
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
	Proposal   bool   // das PDH bringt für diese Rolle einen Vorschlag mit (übernehmbar)
}

// roleDashRows: alle Rollen mit dem Stand ihrer Vorgabe; ok=false bei einem Lesefehler.
func (h *Handler) roleDashRows(ctx context.Context) (out []roleDashRow, ok bool) {
	if h.db == nil {
		return nil, true
	}
	rows, err := h.db.Query(ctx, `SELECT key, label FROM roles ORDER BY label, key`)
	if err != nil {
		componentLog("gestaltung").Error().Err(err).Msg("rollen lesen")
		return nil, false
	}
	for rows.Next() {
		var r roleDashRow
		if err := rows.Scan(&r.Key, &r.Label); err != nil {
			rows.Close()
			componentLog("gestaltung").Error().Err(err).Msg("rollen lesen")
			return nil, false
		}
		if roleKeyRe.MatchString(r.Key) {
			out = append(out, r)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		componentLog("gestaltung").Error().Err(err).Msg("rollen lesen")
		return nil, false
	}
	for i := range out {
		w := h.roleWidgets(ctx, out[i].Key)
		out[i].Set, out[i].Count = w != nil, len(w)
		if out[i].Set {
			out[i].Info = h.getUpdateSetting(ctx, roleWidgetsInfoKey(out[i].Key), "")
		}
		out[i].Proposal = roleProposal(out[i].Key) != nil
	}
	return out, true
}

var errRoleUnknown = errors.New("unbekannte Rolle")

// saveRoleWidgets schreibt Vorgabe und Vermerk zusammen (eine Transaktion, die Rolle
// unter Sperre: wird sie gleichzeitig gelöscht, scheitert eines von beiden ganz).
// value "" löscht beides.
func (h *Handler) saveRoleWidgets(ctx context.Context, role, value, info string) error {
	if h.db == nil { // nur Tests ohne Datenbank
		if err := h.setUpdateSetting(ctx, roleWidgetsKey(role), value); err != nil {
			return err
		}
		return h.setUpdateSetting(ctx, roleWidgetsInfoKey(role), info)
	}
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	var id string
	if err := tx.QueryRow(ctx, `SELECT id::text FROM roles WHERE key = $1 FOR UPDATE`, role).Scan(&id); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return errRoleUnknown
		}
		return err
	}
	for _, kv := range [][2]string{{roleWidgetsKey(role), value}, {roleWidgetsInfoKey(role), info}} {
		if kv[1] == "" {
			_, err = tx.Exec(ctx, `DELETE FROM app_settings WHERE key = $1`, kv[0])
		} else {
			_, err = tx.Exec(ctx, `INSERT INTO app_settings (key, value, updated_at) VALUES ($1, $2, NOW())
				ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = NOW()`, kv[0], kv[1])
		}
		if err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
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
	if !roleKeyRe.MatchString(role) {
		back("Unbekannte Rolle")
		return
	}
	var err error
	action := r.FormValue("action")
	switch action {
	case "set":
		list, serr := sanitizeWidgets(h.userWidgets(ctx, u.ID))
		if serr != nil {
			back("Nicht gespeichert: " + serr.Error())
			return
		}
		if list == nil {
			list = []WidgetInstance{}
		}
		b, _ := json.Marshal(layoutWidgets(list))
		info := time.Now().Format("02.01.2006 15:04") + " von " + strings.TrimSpace(u.FirstName+" "+u.LastName)
		err = h.saveRoleWidgets(ctx, role, string(b), info)
	case "proposal": // Vorschlag des PDH für die Rolle übernehmen
		p := roleProposal(role)
		if p == nil {
			back("Für diese Rolle bringt das PDH keinen Vorschlag mit")
			return
		}
		b, _ := json.Marshal(layoutWidgets(p))
		info := time.Now().Format("02.01.2006 15:04") + " von " + strings.TrimSpace(u.FirstName+" "+u.LastName) + " (Vorschlag des PDH)"
		err = h.saveRoleWidgets(ctx, role, string(b), info)
	case "reset":
		err = h.saveRoleWidgets(ctx, role, "", "")
	default:
		back("Unbekannte Aktion")
		return
	}
	switch {
	case errors.Is(err, errRoleUnknown):
		back("Unbekannte Rolle")
		return
	case err != nil:
		componentLog("gestaltung").Error().Err(err).Str("rolle", role).Msg("startseite je rolle")
		back("Nicht gespeichert")
		return
	}
	componentLog("gestaltung").Info().Str("rolle", role).Str("aktion", action).Str("user", u.ID).Msg("startseite je rolle")
	back("gespeichert")
}

// roleProposals: mitgelieferte Startseiten je Rolle (Entwurf 10.6, 0.82.87). Sie wirken
// nie von selbst – ein Update ändert also keine Startseite. Wer die Gestaltung verwalten
// darf, übernimmt den Vorschlag für eine Rolle mit einem Knopf (action=proposal); danach
// ist er eine gewöhnliche Vorgabe der Rolle und lässt sich ändern oder zurücksetzen.
var roleProposals = map[string][]string{
	"technician":    {"quickstart", "list_mine", "stat_faults", "list_faults", "list_maintenance", "my_shifts", "stat_my_hours"},
	"manager":       {"quickstart", "stat_tickets", "stat_faults", "stat_maintenance", "vg_table", "team_shifts", "chart_trend"},
	"asset_manager": {"quickstart", "stat_faults", "plant_watch", "list_faults", "list_maintenance", "chart_trend"},
	"worker":        {"quickstart", "list_mine", "stat_my_tasks", "my_shifts", "stat_kvp"},
	"viewer":        {"stat_tickets", "stat_faults", "chart_trend", "vg_timeline"},
	"admin":         {"quickstart", "stat_tickets", "stat_faults", "stat_maintenance", "stat_stock", "vg_table", "chart_trend"},
}

// roleProposal: Vorschlag des PDH für die Rolle als Widgets (nil = keiner).
func roleProposal(role string) []WidgetInstance {
	types := roleProposals[role]
	if len(types) == 0 {
		return nil
	}
	out := make([]WidgetInstance, 0, len(types))
	for i, t := range types {
		d, ok := widgetDef(t)
		if !ok {
			continue
		}
		out = append(out, WidgetInstance{ID: "p" + strconv.Itoa(i+1), Type: t, Size: d.Size})
	}
	return out
}
