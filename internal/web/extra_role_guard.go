package web

// Grenzen des Zusatz-Administrators (0.82.306, Prüfbefunde K1, K3, W1, W2).
//
// Der Zusatz-Administrator hat die Abteilungsarbeit einer Stammabteilung, aber keinen Schlüssel zum Abteilungsbaum:
//   - Abteilungen legt er nur unterhalb der eigenen Stammabteilung an, hängt sie nur dort um und löscht sie nur dort.
//     Die eigene Stammabteilung (und alles darüber) ändert er nie. Vorgesetzte und „global“ setzt er nicht.
//   - Personen ändert er nur in seinem Abteilungsbaum (oder in einer mit Kennwort freigegebenen Abteilung); Administratoren
//     und Personen ohne Abteilung nie. Dazu der Rang über das Recht „Benutzer verwalten“ (mayManageAccount).
//   - Rollen und deren Rechte, Einzelrechte und alle Systemfunktionen liegen außerhalb (rbac/extra.go, extraAdminDenied).

import (
	"context"
	"net/http"
	"regexp"
	"strings"

	"pdh/internal/core/users"
)

const (
	msgExtraTree       = "Als Administrator mit Zusatzrolle änderst du den Abteilungsbaum nur unterhalb deiner Stammabteilung; die eigene Stammabteilung, übergeordnete Abteilungen, Vorgesetzte und „global“ ändert ein Administrator ohne Stammabteilung. Es wurde nichts geändert."
	msgExtraUserNoDept = "Diese Person gehört zu keiner Abteilung. Sie ändert ein Administrator ohne Stammabteilung."
	msgExtraUserAdmin  = "Administratoren ändert nur ein Administrator ohne Stammabteilung."
)

var extraUserPathRe = regexp.MustCompile(`(?i)^/users/([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})(?:/.*)?$`)

// extraActor: die handelnde Person, wenn sie die Zusatzrolle „Administrator“ trägt (Rolle nicht „admin“); sonst nil.
func (h *Handler) extraActor(r *http.Request) *users.User {
	u := getUser(r)
	if u == nil || u.ID == "" || u.Role == users.RoleAdmin || h.rbac == nil || !h.rbac.IsExtraAdmin(u.ID) {
		return nil
	}
	return u
}

// extraHome: die Stammabteilung der Person aus der Datenbank (nie aus dem Zwischenspeicher); "" ohne.
func (h *Handler) extraHome(ctx context.Context, uid string) (string, error) {
	var home string
	err := h.db.QueryRow(ctx, `SELECT COALESCE(department_id::text, '') FROM users WHERE id = $1::uuid`, uid).Scan(&home)
	return strings.ToLower(home), err
}

// extraRefresh: Rechte und Grenze neu laden (nach jeder Änderung an Abteilungen oder Zusatzrollen, erst nach dem Commit).
func (h *Handler) extraRefresh(ctx context.Context) {
	if h.rbac == nil {
		return
	}
	if err := h.rbac.RefreshCache(ctx); err != nil {
		componentLog("rechte").Error().Err(err).Msg("zusatzrolle: rechte neu laden")
	}
	adminHomeCacheClear()
}

// extraTreeCheck: darf der Zusatz-Administrator diese Änderung am Abteilungsbaum machen? "" = ja, sonst die Ablehnung
// (nie mit Kennwort). Für andere Personen immer "". kind: create | save | revive | delete. target: die geänderte
// Abteilung ("" bei create), newParent: die neue übergeordnete (Formular), isGlobal/manager: die neuen Werte.
func (h *Handler) extraTreeCheck(r *http.Request, kind, target, newParent string, isGlobal bool, manager string) string {
	actor := h.extraActor(r)
	if actor == nil {
		return ""
	}
	ctx := r.Context()
	deny := func() string { return tr(h.requestLang(r), msgExtraTree) }
	home, err := h.extraHome(ctx, actor.ID)
	if err != nil || home == "" {
		return deny() // Fail-closed
	}
	subList, err := h.adminHomeSubtree(ctx, []string{home})
	if err != nil || len(subList) == 0 {
		return deny()
	}
	sub := map[string]bool{}
	for _, d := range subList {
		sub[strings.ToLower(d)] = true
	}
	target, newParent = strings.ToLower(strings.TrimSpace(target)), strings.ToLower(strings.TrimSpace(newParent))
	inSub := func(id string) bool { return id != "" && sub[id] }
	below := func(id string) bool { return inSub(id) && id != home } // echt darunter: nie die Stammabteilung selbst
	switch kind {
	case "create":
		if !inSub(newParent) {
			return deny()
		}
	case "save", "revive":
		if !below(target) || !inSub(newParent) {
			return deny()
		}
	case "delete":
		if !below(target) {
			return deny()
		}
		return ""
	default:
		return deny()
	}
	// „global“ und Vorgesetzte bleiben, wie sie sind (bei neuen: leer)
	curGlobal, curManager := false, ""
	if target != "" {
		if err := h.db.QueryRow(ctx, `SELECT is_global, COALESCE(manager_id::text, '') FROM departments WHERE id = $1::uuid`, target).Scan(&curGlobal, &curManager); err != nil {
			return deny()
		}
	}
	if isGlobal != curGlobal || !strings.EqualFold(strings.TrimSpace(manager), curManager) {
		return deny()
	}
	return ""
}

// extraUserGuard: Änderungen an einer Person durch den Zusatz-Administrator. targetID: die Person ("" = Neuanlage),
// newDeptName: die neue Abteilung (Name, "" = nicht angegeben). true = die Antwort ist schon gesendet (Popup oder 403).
// Für andere Personen immer false.
func (h *Handler) extraUserGuard(w http.ResponseWriter, r *http.Request, targetID, newDeptName string) bool {
	actor := h.extraActor(r)
	if actor == nil || h.db == nil {
		return false
	}
	ctx := r.Context()
	allowed, err := h.adminHomeAllowed(ctx, actor.ID, sessionFingerprint(ctx))
	if err != nil || len(allowed) == 0 {
		h.adminHomeRefuse(w, r, http.StatusForbidden, msgAdminHomeUnread) // Fail-closed
		return true
	}
	fp := sessionFingerprint(ctx)
	popup := func(dept string) bool {
		if fp == "" { // Bearer, Karte, App: keine Freigabe möglich
			h.adminHomeRefuse(w, r, http.StatusForbidden, msgAdminHomeBearer)
			return true
		}
		h.extraUnlockPopup(w, r, dept)
		return true
	}
	if targetID != "" && !strings.EqualFold(targetID, actor.ID) {
		var dept, role string
		if err := h.db.QueryRow(ctx, `SELECT COALESCE(department_id::text, ''), role::text FROM users WHERE id = $1::uuid`, targetID).Scan(&dept, &role); err != nil {
			h.adminHomeRefuse(w, r, http.StatusForbidden, msgAdminHomeDeptErr)
			return true
		}
		if role == string(users.RoleAdmin) {
			h.adminHomeRefuse(w, r, http.StatusForbidden, msgExtraUserAdmin)
			return true
		}
		if dept == "" {
			h.adminHomeRefuse(w, r, http.StatusForbidden, msgExtraUserNoDept)
			return true
		}
		if m := adminHomeMissing(allowed, []string{strings.ToLower(dept)}); m != "" {
			return popup(m)
		}
	}
	if newDeptName = strings.TrimSpace(newDeptName); newDeptName != "" {
		var id string
		if err := h.db.QueryRow(ctx, `SELECT id::text FROM departments WHERE lower(name) = lower($1) AND active`, newDeptName).Scan(&id); err != nil {
			if isNoRows(err) {
				return false // unbekannte Abteilung lehnt die Speicherung selbst ab
			}
			h.adminHomeRefuse(w, r, http.StatusForbidden, msgAdminHomeDeptErr)
			return true
		}
		if m := adminHomeMissing(allowed, []string{strings.ToLower(id)}); m != "" {
			return popup(m)
		}
	}
	return false
}

// extraUserRouteGuard: Wege unter /users/{id}/… , die eine Person ändern (alles außer Lesen), für den Zusatz-Administrator.
func (h *Handler) extraUserRouteGuard(w http.ResponseWriter, r *http.Request) bool {
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		return false
	}
	m := extraUserPathRe.FindStringSubmatch(r.URL.Path)
	if m == nil {
		return false
	}
	return h.extraUserGuard(w, r, strings.ToLower(m[1]), "")
}
