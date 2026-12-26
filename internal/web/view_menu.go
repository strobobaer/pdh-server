package web

import (
	"context"
	"net/http"
)

// Menü, Kacheln, Widgets, App, Messenger und Copilot folgen derselben Sicht wie die Vorgangslisten
// (view_scope.go): Eine Art gehört zur Person, wenn sie eines ihrer Rechte irgendwo hat oder einzelne
// Vorgänge davon sieht (beteiligt, Verantwortliche, Projektmitglied, Broker). Rechte zum Anlegen oder
// Ändern folgen daraus nicht – die prüfen die Wege selbst.

// viewPermKinds: Ansichtsrecht → Art. Nur diese Rechte stehen an den Übersichten für die Sicht.
var viewPermKinds = map[string]string{
	"faults.view":      "fault",
	"tickets.view":     "ticket",
	"tasks.view":       "task",
	"maintenance.view": "maintenance_task",
	permSetupView:      setupRef,
	permDowntimeView:   "downtime",
}

// seesKind: gehört die Art zu dem, was die angemeldete Person sieht?
func (h *Handler) seesKind(r *http.Request, kind string) bool {
	if h.hasAnyPerm(r, workViewPerms[kind]...) {
		return true
	}
	u := getUser(r)
	return u != nil && h.seesOwn(r.Context(), h.requestScope(r), kind)
}

// seesKindFor: seesKind für eine bekannte Person ohne Anfrage (Messenger).
func (h *Handler) seesKindFor(ctx context.Context, userID, role, kind string) bool {
	if h.rbac == nil {
		return false
	}
	for _, p := range workViewPerms[kind] {
		if h.rbac.HasPermissionForUser(userID, role, p) {
			return true
		}
	}
	return h.seesOwn(ctx, h.deptScopeFor(ctx, userID, role), kind)
}

// seesOwn: sieht die Person trotz fehlenden Rechts mindestens einen Vorgang der Art? Ein Fehler ist nein.
func (h *Handler) seesOwn(ctx context.Context, s *deptScope, kind string) bool {
	if h.db == nil || s == nil {
		return false
	}
	if _, limited := s.Views[kind]; !limited {
		return false
	}
	cond, args := sightCond(s, kind, "r", 0)
	if cond == "" {
		return false
	}
	var found bool
	if err := h.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM `+scopeTables[kind].table+` r WHERE `+cond+`)`, args...).Scan(&found); err != nil {
		componentLog("rechte").Error().Err(err).Str("art", kind).Msg("eigene vorgänge suchen")
		return false
	}
	return found
}

// viewCan: Recht für eine Übersicht – bei Ansichtsrechten von Vorgängen die Sicht (seesKind).
func (h *Handler) viewCan(r *http.Request, perm string) bool {
	if kind := viewPermKinds[perm]; kind != "" {
		return h.seesKind(r, kind)
	}
	return h.hasPerm(r, perm)
}

// seesArea: darf die Person die Seite bzw. den Reiter der Art öffnen (Rüstzeiten, Stillstände)?
func (h *Handler) seesArea(r *http.Request, kind string) bool {
	if h.hasPermHook != nil || h.db == nil || h.rbac == nil {
		// ohne Datenbank nur die Rechte prüfen; das Ansichtsrecht zuletzt
		perms := workViewPerms[kind]
		for i := len(perms) - 1; i >= 0; i-- {
			if h.setupCan(r, perms[i], "") {
				return true
			}
		}
		return false
	}
	return h.seesKind(r, kind)
}

// downtimeEntryPlants: Anlagen mit Stillständen, die die Person sieht (auch nur beteiligt).
func (h *Handler) downtimeEntryPlants(ctx context.Context, s *deptScope) map[string]bool {
	out := map[string]bool{}
	cond, args := sightSQL(s, "downtime", "t", 0)
	if h.db == nil || cond == "" {
		return out
	}
	rows, err := h.db.Query(ctx, `SELECT DISTINCT t.infrastructure_id::text FROM downtimes t WHERE TRUE`+cond, args...)
	if err != nil {
		componentLog("rechte").Error().Err(err).Msg("anlagen mit eigenen stillständen suchen")
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			out[id] = true
		}
	}
	return out
}

// appSees: Vorgangsart in App und KI-Zugang (appViewPerm; Aufgaben stehen dort jedem offen – die
// Liste selbst folgt der Sicht).
func (h *Handler) appSees(r *http.Request, appKind string) bool {
	p := appViewPerm[appKind]
	return p == "" || h.viewCan(r, p)
}

// mayViewRecord: darf die Person diesen Vorgang ansehen (Rüstzeit, Stillstand: Seite und Kurzansicht)?
// Ohne Datenbank (Tests der Seiten) entscheidet das Recht.
func (h *Handler) mayViewRecord(r *http.Request, perm, kind, id string) bool {
	if h.hasPermHook != nil || h.db == nil || h.rbac == nil {
		return h.setupCan(r, perm, id)
	}
	if u := getUser(r); u == nil || u.ID == "" { // canViewRec lässt Vorgänge ohne Person durch
		return false
	}
	return h.canViewRec(r, kind, id)
}
