package web

// Zusatzrolle (0.82.306, Entwurf docs/superpowers/specs/2026-12-21-zusatzrolle-keyuser-design.md).
//
// Neben der normalen Rolle trägt eine Person eine Zusatzrolle: „Keyuser“ (Bereichsadministrator ihrer Abteilung für die
// gewählten Bereiche) oder „Administrator“ (alle Rechte, aber immer mit Stammabteilung). Die Rechte rechnet
// internal/core/rbac/extra.go; hier stehen die Vergabe (Benutzerstamm, Reiter „Zusatzrolle“) und die Abteilungsgrenze:
//
//   - Der Zusatz-Administrator gehört zur Grenze aus admin_home*.go (gateSubject) – IMMER, unabhängig vom Schalter
//     rights.admin_home (adminHomeModeFor). Außerhalb seiner Abteilung gilt die Kennwortabfrage als Popup
//     (extra_role_popup.go); Bearer-Token, KI-Zugang, App, Karte und Copilot bleiben in der Stammabteilung.
//   - Ernennen und entziehen darf den Zusatz-Administrator nur ein Administrator (Rolle „admin“) ohne Stammabteilung
//     mit dem Recht users.extra_role_admin; den Keyuser außerdem der Vorgesetzte der Abteilung der Person (oder einer
//     übergeordneten Abteilung). Nie die eigene Zusatzrolle; ein Zusatz-Administrator vergibt nie eine Zusatzrolle.
//   - Eine Zusatzrolle verlangt eine Stammabteilung der Person und endet mit einem Abteilungswechsel (Datenbankauslösung
//     aus Migration 430, der Lader prüft es zusätzlich).
//   - Jede Vergabe und jeder Entzug steht im Anmeldeprotokoll und in der Historie der Person; die Administratoren und die
//     betroffene Person bekommen eine Nachricht.

import (
	"context"
	"net/http"
	"net/url"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"pdh/internal/core/rbac"
	"pdh/internal/core/users"
)

// Rechte der Zusatzrolle (Migration 430, nur überall).
const (
	permExtraAdmin   = "users.extra_role_admin"
	permExtraKeyuser = "users.extra_role_keyuser"
)

// Hinweise der Vergabe (über database.UserError/Redirect, nie Datenbanktexte).
const (
	msgExtraDenied    = "Die Zusatzrolle darfst du nicht ändern."
	msgExtraSelf      = "Die eigene Zusatzrolle ändert niemand selbst."
	msgExtraNoDept    = "Die Person hat keine Stammabteilung. Zuerst eine Abteilung eintragen."
	msgExtraTarget    = "Für diese Person gibt es keine Zusatzrolle (Konto stillgelegt, Systembenutzer oder schon Administrator)."
	msgExtraAreas     = "Mindestens einen Bereich auswählen."
	msgExtraAreasOwn  = "Du kannst nur Bereiche vergeben, in denen du selbst Bereichsadministrator dieser Abteilung bist."
	msgExtraKind      = "Unbekannte Zusatzrolle."
	msgExtraSaveError = "Die Zusatzrolle konnte nicht gespeichert werden. Es wurde nichts geändert."
)

// extraRoleLabel: Anzeigetext der Zusatzrollen.
var extraRoleLabel = map[string]string{"": "Keine", rbac.ExtraKeyuser: "Keyuser", rbac.ExtraAdmin: "Administrator"}

// gateSubject: gilt für diese Person die Abteilungsgrenze der Administratoren? Die Rolle „admin“ (mit Stammabteilung, je
// nach Schalter) und die Zusatzrolle „Administrator“ (immer). Keine Abkürzung „Rolle admin = überall“ für den Zusatz-Administrator.
func (h *Handler) gateSubject(uid, role string) bool {
	if rbac.BaseRole(role) == "admin" { // auch ohne zweiten Faktor (markierte Rolle, twofa.go) bleibt es die Rolle „admin“
		return true
	}
	return uid != "" && h.rbac != nil && h.rbac.IsExtraAdmin(uid)
}

// adminHomeModeFor: der Modus der Abteilungsgrenze für diese Person – für den Zusatz-Administrator immer „on“ (auch bei
// „aus“ und „nur melden“), sonst der Schalter rights.admin_home.
func (h *Handler) adminHomeModeFor(ctx context.Context, uid string) string {
	if uid != "" && h.rbac != nil && h.rbac.IsExtraAdmin(uid) {
		return "on"
	}
	return h.adminHomeMode(ctx)
}

// extraTarget: die Person, deren Zusatzrolle geändert werden soll (unter Sperre in der Transaktion gelesen).
type extraTarget struct {
	ID, Role, Dept, Kind, Name string
	Areas                      []string
	Active, System, Bot        bool
}

func loadExtraTarget(ctx context.Context, q interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}, id string, lock bool) (extraTarget, error) {
	t := extraTarget{ID: id}
	sql := `SELECT role::text, COALESCE(department_id::text, ''), COALESCE(extra_role, ''), COALESCE(extra_role_areas, '{}'),
	               active, COALESCE(is_system_user, false), COALESCE(is_bot, false),
	               COALESCE(NULLIF(trim(first_name || ' ' || last_name), ''), username)
	          FROM users WHERE id = $1::uuid`
	if lock {
		sql += ` FOR UPDATE`
	}
	err := q.QueryRow(ctx, sql, id).Scan(&t.Role, &t.Dept, &t.Kind, &t.Areas, &t.Active, &t.System, &t.Bot, &t.Name)
	return t, err
}

// extraActorFull: Administrator (Rolle „admin“) ohne Stammabteilung – nur er vergibt und entzieht den Zusatz-Administrator.
// Lesefehler: nein (Fail-closed).
func (h *Handler) extraActorFull(ctx context.Context, actor *users.User) bool {
	if actor == nil || actor.ID == "" || actor.Role != users.RoleAdmin || h.db == nil {
		return false
	}
	if h.rbac != nil && h.rbac.IsExtraAdmin(actor.ID) {
		return false
	}
	var home string
	if err := h.db.QueryRow(ctx, `SELECT COALESCE(department_id::text, '') FROM users WHERE id = $1::uuid`, actor.ID).Scan(&home); err != nil {
		componentLog("rechte").Error().Err(err).Msg("zusatzrolle: stammabteilung des handelnden lesen")
		return false
	}
	return home == ""
}

// extraPermGranted: hat die Person das Recht wirklich vergeben bekommen, überall? Die Abkürzung „Administrator = überall“
// gilt bewusst nicht (wie adminHomeSwitchGranted).
func (h *Handler) extraPermGranted(r *http.Request, perm string) bool {
	if h.hasPermHook != nil {
		return h.hasPermHook(r, perm)
	}
	u := getUser(r)
	if h.rbac == nil || u == nil || u.ID == "" || !h.rbac.HasPermissionForUser(u.ID, string(u.Role), perm) {
		return false
	}
	all, _ := h.rbac.Scope(u.ID, string(u.Role), perm)
	return all
}

// extraIsSupervisor: ist die Person Vorgesetzter (departments.manager_id) der Abteilung oder einer übergeordneten?
func (h *Handler) extraIsSupervisor(ctx context.Context, q interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}, uid, dept string) bool {
	if uid == "" || dept == "" {
		return false
	}
	var ok bool
	err := q.QueryRow(ctx, `
		WITH RECURSIVE up(id, parent_id, depth) AS (
			SELECT d.id, d.parent_id, 0 FROM departments d WHERE d.id = $1::uuid
			UNION ALL SELECT p.id, p.parent_id, up.depth + 1 FROM departments p JOIN up ON p.id = up.parent_id WHERE up.depth < 50)
		SELECT EXISTS (SELECT 1 FROM departments d JOIN up ON up.id = d.id WHERE d.manager_id = $2::uuid AND d.active)`, dept, uid).Scan(&ok)
	if err != nil {
		componentLog("rechte").Error().Err(err).Msg("zusatzrolle: vorgesetzte lesen")
		return false
	}
	return ok
}

// extraAccess: was die handelnde Person an der Zusatzrolle dieser Person darf (für Anzeige und Prüfung).
type extraAccess struct {
	Keyuser bool // Keyuser ernennen und entziehen
	Admin   bool // Zusatz-Administrator ernennen und entziehen
}

func (h *Handler) extraAccessFor(r *http.Request, q interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}, actor *users.User, t extraTarget) extraAccess {
	ctx := r.Context()
	var a extraAccess
	if actor == nil || actor.ID == "" || actor.ID == t.ID { // nie die eigene
		return a
	}
	if h.rbac != nil && h.rbac.IsExtraAdmin(actor.ID) { // ein Zusatz-Administrator vergibt nie eine Zusatzrolle
		return a
	}
	full := h.extraActorFull(ctx, actor)
	a.Admin = full && h.extraPermGranted(r, permExtraAdmin)
	a.Keyuser = (full && h.extraPermGranted(r, permExtraKeyuser)) || h.extraIsSupervisor(ctx, q, actor.ID, t.Dept)
	return a
}

// extraTargetOK: Person, die eine Zusatzrolle tragen darf.
func extraTargetOK(t extraTarget) bool {
	return t.Active && !t.System && !t.Bot && t.Role != string(users.RoleAdmin)
}

// UserExtraRoleSave: POST /users/{id}/extra-role (kind=none|keyuser|admin, areas, areas_sent).
func (h *Handler) UserExtraRoleSave(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	actor := getUser(r)
	id := chi.URLParam(r, "id")
	back := func(tab, msg string, err string) {
		target := "/users/" + url.PathEscape(id) + "?tab=" + url.QueryEscape(tab)
		if err != "" {
			target += "&err=" + url.QueryEscape(tr(h.requestLang(r), err))
		} else if msg != "" {
			target += "&msg=" + url.QueryEscape(tr(h.requestLang(r), msg))
		}
		http.Redirect(w, r, target, http.StatusSeeOther)
	}
	if actor == nil || h.db == nil || h.rbac == nil || foreignSite(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	_ = r.ParseForm()
	kind := strings.TrimSpace(r.FormValue("kind"))
	if kind == "none" {
		kind = ""
	}
	if kind != "" && kind != rbac.ExtraKeyuser && kind != rbac.ExtraAdmin {
		back("extrarole", "", msgExtraKind)
		return
	}
	tx, err := h.db.Begin(ctx)
	if err != nil {
		componentLog("rechte").Error().Err(err).Msg("zusatzrolle: transaktion")
		back("extrarole", "", msgExtraSaveError)
		return
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if err := adminHomeLockTx(ctx, tx); err != nil { // gleiche Ordnung wie Abteilungsbaum und Stammabteilungen
		componentLog("rechte").Error().Err(err).Msg("zusatzrolle: sperre")
		back("extrarole", "", msgExtraSaveError)
		return
	}
	t, err := loadExtraTarget(ctx, tx, id, true)
	if err != nil {
		if !isNoRows(err) {
			componentLog("rechte").Error().Err(err).Msg("zusatzrolle: person lesen")
		}
		back("extrarole", "", msgExtraTarget)
		return
	}
	acc := h.extraAccessFor(r, tx, actor, t)
	if actor.ID == t.ID {
		h.extraAudit(r, actor, t, "abgelehnt", "Zusatzrolle: eigene Zusatzrolle abgelehnt")
		back("extrarole", "", msgExtraSelf)
		return
	}
	// Was dürfte die Person? Entzug: je nach bisheriger Art; Vergabe: je nach neuer Art; Wechsel: beides.
	allowed := func(k string) bool {
		switch k {
		case rbac.ExtraAdmin:
			return acc.Admin
		case rbac.ExtraKeyuser:
			return acc.Keyuser
		}
		return true
	}
	if !allowed(t.Kind) || !allowed(kind) || (kind == "" && t.Kind == "") {
		if kind == "" && t.Kind == "" {
			back("extrarole", "Es gibt keine Zusatzrolle zu entziehen.", "")
			return
		}
		h.extraAudit(r, actor, t, "abgelehnt", "Zusatzrolle: Änderung abgelehnt (keine Berechtigung)")
		http.Error(w, tr(h.requestLang(r), msgExtraDenied), http.StatusForbidden)
		return
	}
	var areas []string
	if kind != "" {
		if !extraTargetOK(t) {
			back("extrarole", "", msgExtraTarget)
			return
		}
		if t.Dept == "" {
			back("extrarole", "", msgExtraNoDept)
			return
		}
	}
	if kind == rbac.ExtraKeyuser {
		choices, err := h.rbac.ExtraAreaChoices(ctx)
		if err != nil {
			componentLog("rechte").Error().Err(err).Msg("zusatzrolle: bereiche lesen")
			back("extrarole", "", msgExtraSaveError)
			return
		}
		valid := map[string]bool{}
		for _, c := range choices {
			valid[c.Area] = true
		}
		if r.FormValue("areas_sent") == "1" {
			for _, a := range r.Form["areas"] {
				if valid[a] && rbac.ValidExtraArea(a) {
					areas = append(areas, a)
				}
			}
			if len(areas) == 0 {
				back("extrarole", "", msgExtraAreas)
				return
			}
		} else { // Vorgabe: alle Bereiche
			for _, c := range choices {
				areas = append(areas, c.Area)
			}
		}
	}
	// Vorgesetzte (ohne Administrator ohne Stammabteilung) vergeben nur Bereiche, deren Bereichsadministrator-Recht sie
	// in dieser Abteilung selbst haben – wie überall: nur weitergeben, was man selbst hat (mayGrantIn).
	if kind == rbac.ExtraKeyuser && !h.extraActorFull(ctx, actor) {
		explicit := r.FormValue("areas_sent") == "1"
		var own []string
		for _, a := range areas {
			if h.mayGrantIn(r, a+".admin", t.Dept) {
				own = append(own, a)
			}
		}
		if len(own) == 0 || (explicit && len(own) != len(areas)) {
			back("extrarole", "", msgExtraAreasOwn)
			return
		}
		areas = own
	}
	if kind == t.Kind && kind != rbac.ExtraKeyuser { // unverändert
		back("extrarole", "Die Zusatzrolle ist unverändert.", "")
		return
	}
	if kind == "" {
		_, err = tx.Exec(ctx, `UPDATE users SET extra_role = NULL, extra_role_dept_id = NULL, extra_role_areas = '{}', extra_role_by = NULL,
			extra_role_at = NULL, updated_at = NOW() WHERE id = $1::uuid`, id)
	} else {
		_, err = tx.Exec(ctx, `UPDATE users SET extra_role = $2, extra_role_dept_id = department_id, extra_role_areas = COALESCE($3::text[], '{}'),
			extra_role_by = $4::uuid, extra_role_at = NOW(), updated_at = NOW() WHERE id = $1::uuid`, id, kind, areas, actor.ID)
	}
	if err != nil {
		componentLog("rechte").Error().Err(err).Msg("zusatzrolle: speichern")
		back("extrarole", "", msgExtraSaveError)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		componentLog("rechte").Error().Err(err).Msg("zusatzrolle: speichern (Commit)")
		back("extrarole", "", msgExtraSaveError)
		return
	}
	// Erst nach dem Commit: Zwischenspeicher der Rechte und der Abteilungsgrenze erneuern.
	if err := h.rbac.RefreshCache(ctx); err != nil {
		componentLog("rechte").Error().Err(err).Msg("zusatzrolle: rechte neu laden")
	}
	adminHomeCacheClear()
	h.extraAnnounce(r, actor, t, kind, areas)
	back("extrarole", "Zusatzrolle gespeichert.", "")
}

// extraAudit: Eintrag im Anmeldeprotokoll (Verfahren „zusatzrolle“).
func (h *Handler) extraAudit(r *http.Request, actor *users.User, t extraTarget, status, note string) {
	ok := status != "abgelehnt"
	authLog(r, ok, "zusatzrolle", "", actor.ID, strings.TrimSpace(actor.FirstName+" "+actor.LastName), note+" – "+t.Name)
}

// extraAnnounce: Protokoll, Historie der Person und Nachricht an die Administratoren und die betroffene Person.
func (h *Handler) extraAnnounce(r *http.Request, actor *users.User, t extraTarget, kind string, areas []string) {
	ctx := r.Context()
	actorName := strings.TrimSpace(actor.FirstName + " " + actor.LastName)
	if actorName == "" {
		actorName = actor.Username
	}
	old, now := extraRoleLabel[t.Kind], extraRoleLabel[kind]
	what := "Zusatzrolle von " + t.Name + ": " + old + " → " + now
	if kind == rbac.ExtraKeyuser {
		what += " (Bereiche: " + strings.Join(areas, ", ") + ")"
	}
	h.extraAudit(r, actor, t, "ok", what)
	componentLog("rechte").Warn().Str("person", actor.ID).Str("ziel", t.ID).Str("vorher", old).Str("nachher", now).Msg("Zusatzrolle geändert")
	h.addHistory(ctx, "user", t.ID, "update", "Zusatzrolle", old, now, what, actor.ID)
	body := actorName + " hat die Zusatzrolle von " + t.Name + " geändert: " + old + " → " + now + "."
	notified := map[string]bool{}
	if rows, err := h.db.Query(ctx, `SELECT id::text FROM users WHERE role = 'admin' AND active AND NOT COALESCE(is_system_user, false)`); err == nil {
		for rows.Next() {
			var id string
			if rows.Scan(&id) == nil && !notified[id] {
				notified[id] = true
				h.ssoNotifyPerson(ctx, id, body)
			}
		}
		rows.Close()
	} else {
		componentLog("rechte").Error().Err(err).Msg("zusatzrolle: administratoren benachrichtigen")
	}
	if !notified[t.ID] {
		h.ssoNotifyPerson(ctx, t.ID, "Deine Zusatzrolle wurde geändert: "+old+" → "+now+".")
	}
}

// extraKindOf: die gespeicherte Zusatzrolle der Person ("" = keine; auch bei Lesefehlern).
func (h *Handler) extraKindOf(ctx context.Context, id string) string {
	if h.db == nil || id == "" {
		return ""
	}
	var k string
	_ = h.db.QueryRow(ctx, `SELECT COALESCE(extra_role, '') FROM users WHERE id = $1::uuid`, id).Scan(&k)
	return k
}

// extraAfterSave: nach dem Speichern eines Benutzers – hat ein Abteilungswechsel die Zusatzrolle entzogen (Auslösung aus
// Migration 430), werden Rechte und Grenze neu geladen und die Administratoren benachrichtigt (die Historie schreibt die
// Auslösung selbst).
func (h *Handler) extraAfterSave(r *http.Request, id, before string) {
	if before == "" || h.extraKindOf(r.Context(), id) != "" {
		return
	}
	ctx := r.Context()
	if h.rbac != nil {
		if err := h.rbac.RefreshCache(ctx); err != nil {
			componentLog("rechte").Error().Err(err).Msg("zusatzrolle: rechte neu laden")
		}
	}
	adminHomeCacheClear()
	name := ""
	_ = h.db.QueryRow(ctx, `SELECT COALESCE(NULLIF(trim(first_name || ' ' || last_name), ''), username) FROM users WHERE id = $1::uuid`, id).Scan(&name)
	if actor := getUser(r); actor != nil {
		authLog(r, true, "zusatzrolle", "", actor.ID, strings.TrimSpace(actor.FirstName+" "+actor.LastName),
			"Zusatzrolle von "+name+" entzogen: "+extraRoleLabel[before]+" → Keine (Abteilungswechsel)")
	}
	componentLog("rechte").Warn().Str("ziel", id).Str("vorher", extraRoleLabel[before]).Msg("Zusatzrolle durch Abteilungswechsel entzogen")
	body := "Die Zusatzrolle von " + name + " (" + extraRoleLabel[before] + ") wurde entzogen, weil die Abteilung gewechselt hat."
	if rows, err := h.db.Query(ctx, `SELECT id::text FROM users WHERE role = 'admin' AND active AND NOT COALESCE(is_system_user, false)`); err == nil {
		defer rows.Close()
		for rows.Next() {
			var uid string
			if rows.Scan(&uid) == nil {
				h.ssoNotifyPerson(ctx, uid, body)
			}
		}
	}
}

// ExtraCard: Daten des Reiters „Zusatzrolle“ am Benutzerstamm.
type ExtraCard struct {
	Show                 bool
	Kind                 string // aktuelle Zusatzrolle: "", keyuser, admin
	KindLabel            string
	DeptName             string
	CanKeyuser, CanAdmin bool
	Locked               string // Grund, warum die Person keine Zusatzrolle tragen kann (leer = möglich)
	Choices              []ExtraAreaOption
	By, At               string
}

// ExtraAreaOption: ein wählbarer Bereich des Keyusers.
type ExtraAreaOption struct {
	Area, Label string
	Checked     bool
}

// extraCard stellt den Reiter zusammen. Sichtbar nur, wenn die handelnde Person die Zusatzrolle dieser Person ändern darf
// oder (lesend) die Person selbst eine trägt und die Person Verwaltung sieht.
func (h *Handler) extraCard(r *http.Request, targetID string) ExtraCard {
	var c ExtraCard
	actor := getUser(r)
	if actor == nil || h.db == nil || h.rbac == nil {
		return c
	}
	ctx := r.Context()
	t, err := loadExtraTarget(ctx, h.db, targetID, false)
	if err != nil {
		return c
	}
	acc := h.extraAccessFor(r, h.db, actor, t)
	c.Kind, c.KindLabel = t.Kind, extraRoleLabel[t.Kind]
	c.CanKeyuser, c.CanAdmin = acc.Keyuser, acc.Admin
	if !acc.Keyuser && !acc.Admin {
		return c // nur Anzeige für Berechtigte
	}
	c.Show = true
	_ = h.db.QueryRow(ctx, `SELECT COALESCE(d.name, ''), COALESCE(NULLIF(trim(b.first_name || ' ' || b.last_name), ''), ''),
		COALESCE(to_char(u.extra_role_at, 'DD.MM.YYYY HH24:MI'), '')
		FROM users u LEFT JOIN departments d ON d.id = u.department_id LEFT JOIN users b ON b.id = u.extra_role_by
		WHERE u.id = $1::uuid`, targetID).Scan(&c.DeptName, &c.By, &c.At)
	switch {
	case !extraTargetOK(t) && t.Kind == "":
		c.Locked = msgExtraTarget
	case t.Dept == "" && t.Kind == "":
		c.Locked = msgExtraNoDept
	}
	chosen := map[string]bool{}
	for _, a := range t.Areas {
		chosen[a] = true
	}
	if choices, err := h.rbac.ExtraAreaChoices(ctx); err == nil {
		for _, ch := range choices {
			c.Choices = append(c.Choices, ExtraAreaOption{Area: ch.Area, Label: ch.Label, Checked: t.Kind != rbac.ExtraKeyuser || chosen[ch.Area]})
		}
	}
	return c
}
