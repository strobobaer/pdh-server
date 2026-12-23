package web

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Startseite nach der Anmeldung und Rücksprung nach Leerlauf (0.82.363).
//
// Zwei getrennte Wahlen, je „Startseite“ (start) und „Rücksprung nach Leerlauf“ (idle):
//
//	Abteilung  departments.start_page / idle_target (Verwaltung → Abteilungen & Gruppen). 'default' erbt von der
//	           Oberabteilung (Stammabteilung der Person zuerst, dann nach oben), sonst gilt das bisherige Verhalten.
//	Person     users.ui_areas, Schlüssel start und idle (Mein Konto) – nur mit dem Recht profile.start_choice. Ohne das
//	           Recht wird eine gespeicherte eigene Wahl ignoriert, die Abteilung gilt.
//
// Vorrang: eigene Wahl (mit Recht) > Abteilung > bisheriges Verhalten. Wer eine bestimmte Seite aufgerufen hat (next),
// landet immer dort. Beide Ziele (Dashboard „/“, Leitstand „/leitstand“) sieht jede angemeldete Person (Menüeinträge
// „immer“, nav.go); für Systembenutzer (Terminals) gilt nichts davon.
const (
	permStartChoice = "profile.start_choice"

	startPageLeitstand  = "leitstand"
	startPageDashboard  = "dashboard"
	startChoiceInherit  = "default" // Abteilung: wie die Oberabteilung, sonst wie bisher
	idleChoiceOff       = "off"     // kein Rücksprung (auch nicht von der Oberabteilung geerbt)
	startChoiceCacheTTL = 20 * time.Second
)

// startChoiceOK: erlaubte Werte der Startseite (Person: zusätzlich "" = wie die Abteilung).
func startChoiceOK(v string) bool { return v == startPageDashboard || v == startPageLeitstand }

// idleChoiceOK: erlaubte Werte des Rücksprungs (Person: zusätzlich "" = wie die Abteilung).
func idleChoiceOK(v string) bool { return v == idleChoiceOff || startChoiceOK(v) }

// pickChoice: eigene Wahl (nur mit Recht) vor Abteilung. "" = bisheriges Verhalten. Die Abteilungswerte 'default'
// und "" erben bereits beim Lesen (deptStartIdle) und kommen hier nur noch als "" an.
func pickChoice(personal string, may bool, dept string) string {
	if may && personal != "" {
		return personal
	}
	return dept
}

// choiceTarget: Adresse einer Wahl ("" = keine). Das Dashboard liegt auf „/“.
func choiceTarget(v string) string {
	switch v {
	case startPageLeitstand:
		return "/leitstand"
	case startPageDashboard:
		return "/"
	}
	return ""
}

// startChoices: die wirksame Wahl einer Person (Start und Rücksprung als Schlüssel, "" = wie bisher).
type startChoices struct{ Start, Idle string }

// effectiveChoices wendet den Vorrang an. own = Wahl der Person, may = Recht dazu, dStart/dIdle = Abteilung (geerbt).
func effectiveChoices(own uiAreaPrefs, may bool, dStart, dIdle string) startChoices {
	c := startChoices{Start: pickChoice(own.Start, may, dStart), Idle: pickChoice(own.Idle, may, dIdle)}
	if !startChoiceOK(c.Start) {
		c.Start = ""
	}
	if c.Idle == idleChoiceOff || !idleChoiceOK(c.Idle) {
		c.Idle = ""
	}
	return c
}

// ── Abteilung: geerbte Werte ──────────────────────────────────

type deptChoiceEntry struct {
	start, idle string
	exp         time.Time
}

var deptChoiceCache = struct {
	sync.Mutex
	m map[string]deptChoiceEntry
}{m: map[string]deptChoiceEntry{}}

// startChoiceRefresh: Zwischenspeicher leeren (nach dem Speichern einer Abteilung).
func startChoiceRefresh() {
	deptChoiceCache.Lock()
	deptChoiceCache.m = map[string]deptChoiceEntry{}
	deptChoiceCache.Unlock()
}

// deptStartIdle liefert die Abteilungswerte der Person: ab der Stammabteilung nach oben der erste Wert, der nicht
// 'default' ist (je Feld getrennt). Ergebnis "" = nichts eingestellt. Lesefehler: nichts (bisheriges Verhalten).
func (h *Handler) deptStartIdle(ctx context.Context, uid string) (start, idle string) {
	if h.db == nil || uid == "" {
		return "", ""
	}
	deptChoiceCache.Lock()
	if e, ok := deptChoiceCache.m[uid]; ok && time.Now().Before(e.exp) {
		deptChoiceCache.Unlock()
		return e.start, e.idle
	}
	deptChoiceCache.Unlock()
	var s, i string
	err := h.db.QueryRow(ctx, `
		WITH RECURSIVE up AS (
			SELECT d.id, d.parent_id, d.start_page, d.idle_target, 0 AS depth
			  FROM users u JOIN departments d ON d.id = u.department_id AND d.active WHERE u.id = $1::uuid
			UNION ALL
			SELECT d.id, d.parent_id, d.start_page, d.idle_target, up.depth + 1
			  FROM up JOIN departments d ON d.id = up.parent_id AND d.active WHERE up.depth < 50)
		SELECT COALESCE((SELECT start_page  FROM up WHERE start_page  <> 'default' ORDER BY depth LIMIT 1), ''),
		       COALESCE((SELECT idle_target FROM up WHERE idle_target <> 'default' ORDER BY depth LIMIT 1), '')`, uid).Scan(&s, &i)
	if err != nil {
		componentLog("start").Error().Err(err).Msg("startseite der abteilung")
		return "", ""
	}
	deptChoiceCache.Lock()
	deptChoiceCache.m[uid] = deptChoiceEntry{s, i, time.Now().Add(startChoiceCacheTTL)}
	deptChoiceCache.Unlock()
	return s, i
}

// mayChooseStart: darf die Person Startseite und Rücksprung selbst wählen? role "" = Rolle nachschlagen.
func (h *Handler) mayChooseStart(ctx context.Context, uid, role string) bool {
	if h.rbac == nil || uid == "" {
		return false
	}
	if role == "" {
		if h.db == nil {
			return false
		}
		u, err := h.userByID(ctx, uid)
		if err != nil || u == nil || u.IsSystemUser {
			return false
		}
		role = string(u.Role)
	}
	return h.rbac.HasPermissionForUser(uid, role, permStartChoice)
}

// startChoicesFor: die wirksame Wahl der Person uid. role "" = nur bei Bedarf nachschlagen.
func (h *Handler) startChoicesFor(ctx context.Context, uid, role string) startChoices {
	own := h.ownAreaPrefs(ctx, uid)
	may := false
	if own.Start != "" || own.Idle != "" { // das Recht nur prüfen, wenn es überhaupt eine eigene Wahl gibt
		may = h.mayChooseStart(ctx, uid, role)
	}
	ds, di := h.deptStartIdle(ctx, uid)
	return effectiveChoices(own, may, ds, di)
}

// afterLogin: Ziel nach der Anmeldung für die Person uid; next kommt aus loginNext.
func (h *Handler) afterLogin(ctx context.Context, uid, next string) string {
	if next != "/" {
		return next
	}
	if t := choiceTarget(h.startChoicesFor(ctx, uid, "").Start); t != "" {
		return t
	}
	return next
}

// ── Eigene Wahl (Mein Konto) ──────────────────────────────────

// setOwnStartChoice: merkt nur die Schlüssel start und idle; alles andere in ui_areas bleibt. "" löscht die Wahl.
func (h *Handler) setOwnStartChoice(ctx context.Context, uid, start, idle string) error {
	if !startChoiceOK(start) {
		start = ""
	}
	if !idleChoiceOK(idle) {
		idle = ""
	}
	if h.db == nil { // nur Tests ohne Datenbank
		p := h.ownAreaPrefs(ctx, uid)
		p.Start, p.Idle = start, idle
		return h.setOwnAreaPrefs(ctx, uid, p)
	}
	_, err := h.db.Exec(ctx, `UPDATE users SET ui_areas = NULLIF(
			(COALESCE(ui_areas, '{}'::jsonb) - 'start' - 'idle')
			|| jsonb_strip_nulls(jsonb_build_object('start', NULLIF($2::text, ''), 'idle', NULLIF($3::text, ''))), '{}'::jsonb)
		WHERE id = $1::uuid`, uid, start, idle)
	return err
}

// StartPageSaveWeb: POST /account/start-page (start=dashboard|leitstand|"", idle=off|dashboard|leitstand|""). Nur mit
// dem Recht profile.start_choice (gateRules); die Wahl gilt für die eigene Person.
func (h *Handler) StartPageSaveWeb(w http.ResponseWriter, r *http.Request) {
	u := getUser(r)
	if u.ID == "" || u.IsSystemUser {
		http.Error(w, "nicht möglich", http.StatusForbidden)
		return
	}
	if !h.hasPerm(r, permStartChoice) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	if err := h.setOwnStartChoice(r.Context(), u.ID, strings.TrimSpace(r.FormValue("start")), strings.TrimSpace(r.FormValue("idle"))); err != nil {
		http.Error(w, friendlyDBError(err), http.StatusInternalServerError)
		return
	}
	startChoiceRefresh()
	http.Redirect(w, r, "/account#account-start", http.StatusSeeOther)
}
