package web

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
	"pdh/pkg/response"
)

// UserPermissionRow beschreibt eine Berechtigung im Kontext eines
// konkreten Benutzers: was die Rolle standardmäßig gewährt, und ob eine
// Einzelberechtigungs-Abweichung (Allow/Deny) gesetzt ist. Override ist
// nil, solange keine Abweichung existiert (dann gilt RoleGranted).
type UserPermissionRow struct {
	ID          string `json:"id"`
	Key         string `json:"key"`
	Label       string `json:"label"`
	Category    string `json:"category"`
	RoleGranted bool   `json:"role_granted"`
	RoleDept    string `json:"role_department"`    // Abteilung des Rollen-Rechts ("" = alle)
	RoleVia     string `json:"role_via,omitempty"` // „‚…‘“: Rolle hat das Recht nur abgeleitet (Rechte-Hierarchie)
	Override    *bool  `json:"override"`
	Department  string `json:"department"` // Abteilung einer Einzel-Erlaubnis ("" = alle)
}

// userPermissionsPayload: Antwort von GET /users/{id}/permissions.
type userPermissionsPayload struct {
	Permissions []UserPermissionRow `json:"permissions"`
	Departments []userPermDept      `json:"departments"`
}

type userPermDept struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// canEditUserPermissions gilt fuer Einzelberechtigungen dieselbe Schranke
// wie fuer die Rollen-Matrix (system.manage_roles), nicht nur
// system.manage_users - wer nur Benutzer anlegen/bearbeiten darf, soll
// keine Berechtigungen ausserhalb der Rollen-Matrix erfinden koennen.
// Zusaetzlich muss die Hierarchie stimmen: nur Benutzer mit echt
// niedrigerem Rollen-Rang duerfen bearbeitet werden.
//
// Systembenutzer (Terminal, Leitstand) ändert nur, wer users.system hat – sonst könnte „Rollen verwalten“
// ihnen Rechte geben.
func (h *Handler) canEditUserPermissions(r *http.Request, target *users.User) bool {
	if target == nil {
		return false
	}
	return h.canManageRoles(r) && h.outranksRole(r, string(target.Role)) && h.mayTouchSystemUser(r, target)
}

// mayTouchSystemUser: Ein Systembenutzer wird nur von Personen mit users.system (oder Administratoren) angefasst.
// Für alle anderen Konten gilt nichts Zusätzliches. Ein Lesefehler ist hier nicht möglich: u ist geladen.
func (h *Handler) mayTouchSystemUser(r *http.Request, u *users.User) bool {
	return u == nil || !u.IsSystemUser || h.mayManageSystemUsers(r)
}

// mayManageUser: „Benutzer verwalten“, Rang über dem Konto und – bei einem Systembenutzer – users.system.
// Das eigene Konto ist ausgenommen (wie mayManageAccount). Für die Wege am Konto mit geladenem Benutzer.
func (h *Handler) mayManageUser(r *http.Request, u *users.User) bool {
	if u == nil || !h.canManageUsers(r) {
		return false
	}
	if getUser(r).ID == u.ID {
		return true
	}
	return h.outranksRole(r, string(u.Role)) && h.mayTouchSystemUser(r, u)
}

func (h *Handler) UserPermissionsWeb(w http.ResponseWriter, r *http.Request) {
	if !h.canManageRoles(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	id := chi.URLParam(r, "id")
	target, err := h.users.GetByID(r.Context(), id)
	if err != nil {
		http.Error(w, "Benutzer nicht gefunden", http.StatusNotFound)
		return
	}
	if !h.canEditUserPermissions(r, target) {
		http.Error(w, "keine berechtigung für diesen Benutzer", http.StatusForbidden)
		return
	}
	perms, err := h.rbac.ListPermissions(r.Context())
	if err != nil {
		http.Error(w, "Berechtigungen konnten nicht geladen werden", http.StatusInternalServerError)
		return
	}
	overrides, err := h.rbac.UserPermissionOverrides(r.Context(), id)
	if err != nil {
		http.Error(w, "Abweichungen konnten nicht geladen werden", http.StatusInternalServerError)
		return
	}
	overrideDept, _ := h.rbac.UserPermissionDepartments(r.Context(), id)
	out := userPermissionsPayload{Permissions: make([]UserPermissionRow, 0, len(perms))}
	deptName := map[string]string{}
	for _, d := range h.loadDepartments(r.Context()) {
		deptName[d.ID] = d.Name
		out.Departments = append(out.Departments, userPermDept{ID: d.ID, Name: d.Indent() + d.Name})
	}
	labels := permLabelMap(perms)
	for _, p := range perms {
		if isRetiredPerm(p.Key) {
			continue
		}
		row := UserPermissionRow{
			ID: p.ID, Key: p.Key, Label: p.Label, Category: p.Category,
			RoleGranted: h.rbac.HasPermission(string(target.Role), p.Key),
		}
		if direct, via := h.rbac.ImpliedVia("", string(target.Role), p.Key); !direct && len(via) > 0 {
			row.RoleVia = derivedLabel(via, labels)
		}
		if all, depts := h.rbac.Scope("", string(target.Role), p.Key); !all && len(depts) > 0 {
			names := make([]string, 0, len(depts))
			for _, d := range depts {
				names = append(names, deptName[d])
			}
			row.RoleDept = strings.Join(names, ", ")
		}
		if granted, ok := overrides[p.ID]; ok {
			v := granted
			row.Override = &v
			row.Department = overrideDept[p.ID]
		}
		out.Permissions = append(out.Permissions, row)
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	json.NewEncoder(w).Encode(out)
}

func (h *Handler) UserPermissionSetWeb(w http.ResponseWriter, r *http.Request) {
	if !h.canManageRoles(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	id := chi.URLParam(r, "id")
	target, err := h.users.GetByID(r.Context(), id)
	if err != nil {
		http.Error(w, "Benutzer nicht gefunden", http.StatusNotFound)
		return
	}
	if !h.canEditUserPermissions(r, target) {
		http.Error(w, "keine berechtigung für diesen Benutzer", http.StatusForbidden)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Formular konnte nicht gelesen werden", http.StatusBadRequest)
		return
	}
	permissionID := r.FormValue("permission_id")
	if permissionID == "" {
		http.Error(w, "permission_id fehlt", http.StatusBadRequest)
		return
	}
	key, err := h.permKeyByID(r, permissionID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	// erlauben – oder Abweichung löschen, wenn die Rolle das Recht hat
	mode := r.FormValue("mode")
	dept := strings.TrimSpace(r.FormValue("department_id"))
	if dept != "" && !h.departmentExists(r, dept) {
		http.Error(w, "Abteilung nicht gefunden", http.StatusBadRequest)
		return
	}
	// Schoner-Benutzer: nur Ansichtsrechte in der Abteilung des Profils erlauben (Verbieten/Zurücknehmen bleibt möglich)
	if mode == "allow" && h.isSaverUser(r.Context(), id) {
		var profDept string
		if err := h.db.QueryRow(r.Context(), `SELECT COALESCE(department_id::text, '') FROM screensaver_profiles WHERE system_user_id = $1::uuid`, id).Scan(&profDept); err != nil ||
			profDept == "" || !strings.EqualFold(dept, profDept) || !slices.Contains(saverViewPerms, key) {
			response.Fail(w, http.StatusConflict, errSaverUser)
			return
		}
	}
	if mode == "allow" && !h.mayGrantIn(r, key, dept) {
		http.Error(w, "Du kannst nur Rechte vergeben, die du selbst hast – und nur in deinen Abteilungen", http.StatusForbidden)
		return
	}
	if mode == "clear" && h.rbac.HasPermission(string(target.Role), key) && !h.mayGrant(r, key) {
		http.Error(w, "Du kannst nur Rechte vergeben, die du selbst hast", http.StatusForbidden)
		return
	}
	if key == permSSO || key == "system.admin" {
		// „Nur SSO“: nach der Änderung muss mindestens ein anmeldbarer Inhaber bleiben (Sperre bis zum Schreiben)
		mod := ssoMod{}
		lose := mode == "deny" || (mode == "allow" && dept != "") || (mode == "clear" && !h.rbac.HasPermission(string(target.Role), key))
		if lose && key == permSSO {
			mod.UserDropSSO, mod.UserDeny = id, mode == "deny"
		} else if lose {
			mod.UserDropAdm = id
		}
		release, ok := h.ssoHolderGuard(w, r.Context(), mod)
		if !ok {
			return
		}
		defer release()
	}
	var opErr error
	switch mode {
	case "allow":
		opErr = h.rbac.SetUserPermissionDepartment(r.Context(), id, permissionID, true, dept)
	case "deny":
		opErr = h.rbac.SetUserPermission(r.Context(), id, permissionID, false)
	case "clear":
		opErr = h.rbac.ClearUserPermission(r.Context(), id, permissionID)
	default:
		http.Error(w, "ungültiger modus", http.StatusBadRequest)
		return
	}
	if opErr != nil {
		http.Error(w, opErr.Error(), http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusOK)
}
