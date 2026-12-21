package web

// Schalter der Abteilungsgrenze in der Oberfläche (0.82.303): Verwaltung → Security, Karte „Abteilungsgrenze“.
//
// Zeigt den Modus von rights.admin_home (aus / nur melden / an), die Administratoren mit Stammabteilung und die Zahl der
// Meldungen des Probelaufs. Umschalten geht nur
//   - mit dem Recht system.admin_home_switch (überall; Migration 428: Rollen mit „Rollen verwalten“ überall),
//   - mit dem Kennwort der handelnden Person (immer, auch wenn die Sitzung frisch ist – eine Karte, PIN oder SSO ersetzt es
//     nicht): die Grenze darf nicht still umgangen werden,
//   - am aktiven Server (am Spiegel nur lesbar).
//
// Jedes Umschalten steht im Anmeldeprotokoll (Verfahren „stammabteilung“) und im Server-Protokoll; alle aktiven
// Administratoren bekommen eine Nachricht. Die Notbremse per Datenbank bleibt:
// UPDATE app_settings SET value='off' WHERE key='rights.admin_home'; (wirkt nach höchstens 10 s).

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"time"

	"pdh/internal/core/users"
)

// permAdminHomeSwitch: Recht, den Schalter der Abteilungsgrenze umzulegen (nur überall).
const permAdminHomeSwitch = "system.admin_home_switch"

// adminHomeModeLabel: Anzeigetext der Modi.
var adminHomeModeLabel = map[string]string{
	"off":    "Aus",
	"report": "Nur melden",
	"on":     "An",
}

// AdminHomeAdmin: ein Administrator mit Stammabteilung auf der Karte.
type AdminHomeAdmin struct{ Name, Dept string }

// AdminHomeCard: Daten der Karte „Abteilungsgrenze“ auf der Seite Security.
type AdminHomeCard struct {
	Mode      string // off | report | on
	CanSwitch bool
	HomeAdmin bool // die Person ist Administrator mit Stammabteilung: die Karte ist für sie nur lesbar
	Admins    []AdminHomeAdmin // Administratoren mit Stammabteilung
	NoHome    int              // aktive Administratoren ohne Stammabteilung (für sie ändert sich nichts)
	Reports   int64            // Meldungen des Probelaufs seit dem Start dieses Servers
}

func (h *Handler) adminHomeCard(r *http.Request) AdminHomeCard {
	c := AdminHomeCard{Mode: h.adminHomeMode(r.Context()), Reports: adminHomeReports.Load()}
	c.HomeAdmin = h.db != nil && h.adminHomeHasHome(r.Context(), getUser(r))
	c.CanSwitch = h.adminHomeSwitchGranted(r) && !h.Mirror().On && !c.HomeAdmin
	if h.db == nil {
		return c
	}
	rows, err := h.db.Query(r.Context(), `
		SELECT COALESCE(NULLIF(trim(u.first_name || ' ' || u.last_name), ''), u.username), COALESCE(d.name, '')
		  FROM users u LEFT JOIN departments d ON d.id = u.department_id
		 WHERE u.role = 'admin' AND u.active AND NOT COALESCE(u.is_system_user, false)
		 ORDER BY 1`)
	if err != nil {
		componentLog("rechte").Error().Err(err).Msg("abteilungsgrenze: administratoren lesen")
		return c
	}
	defer rows.Close()
	for rows.Next() {
		var a AdminHomeAdmin
		if rows.Scan(&a.Name, &a.Dept) != nil {
			continue
		}
		if a.Dept == "" {
			c.NoHome++
			continue
		}
		c.Admins = append(c.Admins, a)
	}
	return c
}

// adminHomeSwitchGranted: hat die Person das Recht wirklich vergeben bekommen, überall? Die Abkürzung „Administrator =
// überall“ (hasPermEverywhere) gilt hier bewusst nicht.
func (h *Handler) adminHomeSwitchGranted(r *http.Request) bool {
	if h.hasPermHook != nil {
		return h.hasPermHook(r, permAdminHomeSwitch)
	}
	u := getUser(r)
	if h.rbac == nil || u == nil || u.ID == "" || !h.rbac.HasPermissionForUser(u.ID, string(u.Role), permAdminHomeSwitch) {
		return false
	}
	all, _ := h.rbac.Scope(u.ID, string(u.Role), permAdminHomeSwitch)
	return all
}

// adminHomeHasHome: hat ein Administrator eine Stammabteilung? Lesefehler gelten als „ja“ (Fail-closed).
func (h *Handler) adminHomeHasHome(ctx context.Context, u *users.User) bool {
	if u == nil || string(u.Role) != "admin" {
		return false
	}
	var home string
	if err := h.db.QueryRow(ctx, `SELECT COALESCE(department_id::text, '') FROM users WHERE id = $1::uuid`, u.ID).Scan(&home); err != nil {
		componentLog("rechte").Error().Err(err).Msg("abteilungsgrenze: stammabteilung des handelnden lesen")
		return true
	}
	return home != ""
}

// AdminHomeSwitch: POST /admin/security/admin-home (mode=off|report|on, password). Nur mit dem ausdrücklich vergebenen
// Recht (überall), nie als Administrator mit Stammabteilung, und immer mit dem Kennwort der handelnden Person.
func (h *Handler) AdminHomeSwitch(w http.ResponseWriter, r *http.Request) {
	if foreignSite(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	if !h.securityAllowed(w, r) {
		return
	}
	u := getUser(r)
	if u == nil || u.ID == "" || !h.adminHomeSwitchGranted(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	name := strings.TrimSpace(u.FirstName + " " + u.LastName)
	if h.db != nil && h.adminHomeHasHome(r.Context(), u) {
		// Die Grenze löst niemand selbst: ein Administrator mit Stammabteilung sieht die Karte nur lesend.
		authLog(r, false, "stammabteilung-fehler", "", u.ID, name, "Abteilungsgrenze: Umschalten als Administrator mit Stammabteilung abgelehnt")
		http.Error(w, tr(h.requestLang(r), "Ein Administrator mit Stammabteilung kann die Abteilungsgrenze nicht umschalten."), http.StatusForbidden)
		return
	}
	back := func(code string) {
		http.Redirect(w, r, "/admin/security?msg="+url.QueryEscape(code)+"#admin-home", http.StatusSeeOther)
	}
	if h.Mirror().On || h.db == nil {
		back("mirror")
		return
	}
	_ = r.ParseForm()
	mode := strings.TrimSpace(r.FormValue("mode"))
	if _, ok := adminHomeModeLabel[mode]; !ok {
		back("invalid")
		return
	}
	// Das Kennwort der handelnden Person, immer: auch eine frische Sitzung ersetzt es nicht.
	pw := r.FormValue("password")
	if pw == "" || !h.checkPersonPassword(r, u, pw, "abteilung-freigeben", nil).OK {
		authLog(r, false, "stammabteilung-fehler", "", u.ID, name, "Abteilungsgrenze: Kennwort zur Bestätigung falsch")
		back("admin_home_pw")
		return
	}
	// Der alte Wert kommt aus derselben Anweisung, die den neuen schreibt (keine Lücke zwischen Lesen und Schreiben).
	var oldRaw *string
	if err := h.db.QueryRow(r.Context(), `
		WITH old AS (SELECT value FROM app_settings WHERE key = $1)
		INSERT INTO app_settings (key, value, updated_at) VALUES ($1, $2, NOW())
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = NOW()
		RETURNING (SELECT value FROM old)`, adminHomeSetting, mode).Scan(&oldRaw); err != nil {
		componentLog("rechte").Error().Err(err).Msg("abteilungsgrenze: schalter speichern")
		back("error")
		return
	}
	adminHomeModeCache.Lock()
	adminHomeModeCache.val = "" // sofort neu lesen
	adminHomeModeCache.Unlock()
	adminHomeCacheClear()
	old := "off"
	if oldRaw != nil {
		if v := strings.ToLower(strings.TrimSpace(*oldRaw)); v == "on" || v == "report" {
			old = v
		}
	}
	if old == mode {
		back("admin_home_same")
		return
	}
	note := "Abteilungsgrenze umgeschaltet: " + adminHomeModeLabel[old] + " → " + adminHomeModeLabel[mode]
	authLog(r, true, "stammabteilung", "", u.ID, name, note)
	componentLog("rechte").Warn().Str("person", u.ID).Str("vorher", old).Str("nachher", mode).Msg("Abteilungsgrenze umgeschaltet")
	h.adminHomeNotifyAdmins(r.Context(), u, name, old, mode)
	back("admin_home_" + mode)
}
// adminHomeNotifyAdmins: alle aktiven Administratoren erfahren, wer die Abteilungsgrenze wann wohin umgeschaltet hat.
func (h *Handler) adminHomeNotifyAdmins(ctx context.Context, actor *users.User, name, old, mode string) {
	if name == "" {
		name = actor.Username
	}
	body := "Abteilungsgrenze der Administratoren: " + name + " hat sie am " + time.Now().Format("02.01.2006 15:04") +
		" von „" + adminHomeModeLabel[old] + "“ auf „" + adminHomeModeLabel[mode] + "“ gestellt."
	rows, err := h.db.Query(ctx, `SELECT id::text FROM users WHERE role = 'admin' AND active AND NOT COALESCE(is_system_user, false)`)
	if err != nil {
		componentLog("rechte").Error().Err(err).Msg("abteilungsgrenze: administratoren benachrichtigen")
		return
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			h.ssoNotifyPerson(ctx, id, body)
		}
	}
}
