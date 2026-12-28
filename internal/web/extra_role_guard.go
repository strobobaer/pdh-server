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

	msgExtraUserDeptNone    = "Bitte eine Abteilung angeben: Als Administrator mit Zusatzrolle legst du Personen nur in bestehenden Abteilungen an."
	msgExtraUserDeptUnknown = "Diese Abteilung gibt es nicht oder sie ist stillgelegt. Als Administrator mit Zusatzrolle legst du keine Abteilung über den Personennamen an."
	msgExtraRights          = "Diese Person oder Rolle hat Rechte, die du selbst nicht hast. Als Administrator mit Zusatzrolle änderst du sie nicht – das macht ein Administrator ohne Stammabteilung."
	msgExtraGroup           ="Als Administrator mit Zusatzrolle änderst du Gruppen nur mit Personen und Abteilungen deines Abteilungsbaums."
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
	return h.extraUserGuardDept(w, r, targetID, &newDeptName)
}

// extraUserGuardDept: wie extraUserGuard; newDept == nil: die Abteilung wird nicht geändert (Kennwort, Rolle …).
// Bei der Neuanlage und beim Speichern der Stammdaten (newDept gesetzt) muss die Abteilung eine bestehende, aktive
// sein: ein unbekannter Name legt keine neue an (Auslöser Migration 084), eine stillgelegte und eine leere gelten nicht.
func (h *Handler) extraUserGuardDept(w http.ResponseWriter, r *http.Request, targetID string, newDept *string) bool {
	return h.extraUserGuardRole(w, r, targetID, newDept, "")
}

// extraUserGuardRole: wie extraUserGuardDept, dazu die neue Rolle (leer = keine Rollenvergabe).
func (h *Handler) extraUserGuardRole(w http.ResponseWriter, r *http.Request, targetID string, newDept *string, newRole string) bool {
	actor := h.extraActor(r)
	if actor == nil || h.db == nil {
		return false
	}
	ctx := r.Context()
	fp := sessionFingerprint(ctx)
	status, msg, unlock := h.extraUserDecide(ctx, actor.ID, fp, targetID, newDept, newRole)
	switch {
	case unlock != "":
		if fp == "" { // Bearer, Karte, App: keine Freigabe möglich
			h.adminHomeRefuse(w, r, http.StatusForbidden, msgAdminHomeBearer)
			return true
		}
		h.extraUnlockPopup(w, r, unlock)
		return true
	case status != 0:
		h.adminHomeRefuse(w, r, status, tr(h.requestLang(r), msg))
		return true
	}
	return false
}

// extraUserDecide: darf der Zusatz-Administrator diese Änderung an einer Person machen? status 0 = ja; sonst Ablehnung
// (status, Text) oder unlock = die Abteilung, die ein Kennwort-Fenster braucht (nur im Browser; über die Schnittstelle 403).
func (h *Handler) extraUserDecide(ctx context.Context, actorID, fp, targetID string, newDept *string, newRole string) (status int, msg, unlock string) {
	allowed, err := h.adminHomeAllowed(ctx, actorID, fp)
	if err != nil || len(allowed) == 0 {
		return http.StatusForbidden, msgAdminHomeUnread, "" // Fail-closed
	}
	var actorRole string
	if err := h.db.QueryRow(ctx, `SELECT role::text FROM users WHERE id = $1::uuid`, actorID).Scan(&actorRole); err != nil || h.rbac == nil {
		return http.StatusForbidden, msgAdminHomeDeptErr, ""
	}
	actorRole = h.limitRole(ctx, actorID, actorRole)
	// Eine neue oder geänderte Rolle darf nichts enthalten, was der Handelnde nicht selbst hat (Kontoübernahme)
	if newRole = strings.TrimSpace(newRole); newRole != "" {
		if newRole == string(users.RoleAdmin) || !h.rbac.RightsWithin(actorID, actorRole, "", newRole) {
			return http.StatusForbidden, msgExtraRights, ""
		}
	}
	if targetID != "" && !strings.EqualFold(targetID, actorID) {
		var dept, role string
		if err := h.db.QueryRow(ctx, `SELECT COALESCE(department_id::text, ''), role::text FROM users WHERE id = $1::uuid`, targetID).Scan(&dept, &role); err != nil {
			return http.StatusForbidden, msgAdminHomeDeptErr, ""
		}
		if role == string(users.RoleAdmin) {
			return http.StatusForbidden, msgExtraUserAdmin, ""
		}
		// Kontoübernahme: Kennwort, E-Mail, Rolle … einer Person mit mehr Rechten (Rolle oder Einzelrecht), als der Handelnde hat, nie
		if !h.rbac.RightsWithin(actorID, actorRole, targetID, role) {
			return http.StatusForbidden, msgExtraRights, ""
		}
		if dept == "" {
			return http.StatusForbidden, msgExtraUserNoDept, ""
		}
		if m := adminHomeMissing(allowed, []string{strings.ToLower(dept)}); m != "" {
			return http.StatusForbidden, msgAdminHomeDeptErr, m
		}
	}
	if newDept != nil {
		name := strings.TrimSpace(*newDept)
		if name == "" {
			return http.StatusForbidden, msgExtraUserDeptNone, ""
		}
		var id string
		if err := h.db.QueryRow(ctx, `SELECT id::text FROM departments WHERE lower(name) = lower($1) AND active`, name).Scan(&id); err != nil {
			if isNoRows(err) {
				return http.StatusForbidden, msgExtraUserDeptUnknown, "" // unbekannt oder stillgelegt: nie neu anlegen
			}
			return http.StatusForbidden, msgAdminHomeDeptErr, ""
		}
		if m := adminHomeMissing(allowed, []string{strings.ToLower(id)}); m != "" {
			return http.StatusForbidden, msgAdminHomeDeptErr, m
		}
	}
	return 0, "", ""
}

// extraTreeIDs: Stammabteilung und alle Unterabteilungen des Zusatz-Administrators (Kleinschreibung); leer = nichts.
func (h *Handler) extraTreeIDs(ctx context.Context, actorID string) map[string]bool {
	out := map[string]bool{}
	home, err := h.extraHome(ctx, actorID)
	if err != nil || home == "" {
		return out
	}
	list, err := h.adminHomeSubtree(ctx, []string{home})
	if err != nil {
		return out
	}
	for _, d := range list {
		out[strings.ToLower(d)] = true
	}
	return out
}

// extraGroupGuard: Gruppen und deren Mitglieder ändert der Zusatz-Administrator nur im eigenen Abteilungsbaum
// (kein Kennwort-Fenster, nur 403). groupID: bestehende Gruppe ("" = neu), deptID: neue Abteilung der Gruppe
// (nil = unverändert), persons: Leiter und Mitglieder. true = abgelehnt, Antwort gesendet.
func (h *Handler) extraGroupGuard(w http.ResponseWriter, r *http.Request, groupID string, deptID *string, persons []string) bool {
	actor := h.extraActor(r)
	if actor == nil || h.db == nil {
		return false
	}
	ctx := r.Context()
	tree := h.extraTreeIDs(ctx, actor.ID)
	deny := func() bool {
		h.adminHomeRefuse(w, r, http.StatusForbidden, tr(h.requestLang(r), msgExtraGroup))
		return true
	}
	if len(tree) == 0 {
		return deny()
	}
	if groupID != "" {
		var d string
		if err := h.db.QueryRow(ctx, `SELECT COALESCE(department_id::text, '') FROM user_groups WHERE id = $1::uuid`, groupID).Scan(&d); err != nil || !tree[strings.ToLower(d)] {
			return deny()
		}
	}
	if deptID != nil && !tree[strings.ToLower(strings.TrimSpace(*deptID))] {
		return deny()
	}
	for _, p := range persons {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		var d string
		if err := h.db.QueryRow(ctx, `SELECT COALESCE(department_id::text, '') FROM users WHERE id = $1::uuid`, p).Scan(&d); err != nil || !tree[strings.ToLower(d)] {
			return deny()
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
	return h.extraUserGuardRole(w, r, strings.ToLower(m[1]), nil, r.FormValue("role"))
}
