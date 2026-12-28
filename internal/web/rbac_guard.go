package web

import (
	"errors"
	"net/http"
	"sort"

	"pdh/internal/core/rbac"
)

// Rechte nur weitergeben, die man selbst hat: Wer Rollen verwalten darf, aber
// kein Administrator ist, kann einer Rolle oder einer Person nur Rechte
// geben, die er selbst besitzt. Wegnehmen geht immer (im Rahmen des Rangs).

var errPermUnknown = errors.New("unbekannte Berechtigung")

// permKeyByID: Schlüssel einer Berechtigung zur ID.
func (h *Handler) permKeyByID(r *http.Request, id string) (string, error) {
	perms, err := h.rbac.ListPermissions(r.Context())
	if err != nil {
		return "", err
	}
	for _, p := range perms {
		if p.ID == id {
			if isRetiredPerm(p.Key) {
				return "", errPermRetired
			}
			return p.Key, nil
		}
	}
	return "", errPermUnknown
}

// mayGrant: darf die handelnde Person dieses Recht vergeben?
func (h *Handler) mayGrant(r *http.Request, key string) bool {
	// Zusatz-Administrator (extra_role.go): gibt nie „überall“ weiter, nur in seiner Abteilung (mayGrantIn).
	if u := getUser(r); u != nil && h.rbac != nil && h.rbac.IsExtraAdmin(u.ID) {
		return false
	}
	return h.actorIsAdmin(r) || h.hasPerm(r, key)
}

// mayGrantIn: darf die handelnde Person dieses Recht für die Abteilung
// vergeben ("" = alle Abteilungen)? Wer das Recht selbst nur in einer
// Abteilung hat, gibt es auch nur dort (oder darunter) weiter.
func (h *Handler) mayGrantIn(r *http.Request, key, dept string) bool {
	if h.actorIsAdmin(r) {
		return true
	}
	u := getUser(r)
	all, depts := h.scopeHome(r, key) // Zusatz-Administrator und Administrator mit Stammabteilung: nur innerhalb der Grenze
	if all {
		return true
	}
	if dept == "" || len(depts) == 0 {
		return false
	}
	if lim := h.adminHomeLimit(r); len(lim) > 0 && adminHomeMissing(lim, []string{dept}) != "" {
		return false
	}
	return h.rbac.HasPermissionInDepartment(u.ID, string(u.Role), key, []string{dept})
}

// hasPermIn: hat die angemeldete Person das Recht für einen Datensatz dieser
// Abteilungen (Rechte auf Abteilungsebene, rbac/scope.go)?
func (h *Handler) hasPermIn(r *http.Request, perm string, depts []string) bool {
	if perm == "" {
		return true
	}
	u := getUser(r)
	// Abteilungsgrenze eines Administrators mit Stammabteilung (Modus „on“): ein Recht an Datensätzen fremder Abteilungen
	// gilt nicht, auch wenn die Rolle es überall hat (Abteilungsdokumente, Formulare u. a.; 0.82.284).
	if len(depts) > 0 {
		if lim := h.adminHomeLimit(r); len(lim) > 0 && adminHomeMissing(lim, depts) != "" {
			return false
		}
	}
	return h.rbac.HasPermissionInDepartment(u.ID, string(u.Role), perm, depts)
}

// adminHomeCut: schneidet die Abteilungen eines Rechts (rbac.Scope: überall oder Wurzeln samt Unterabteilungen) mit der
// Stammabteilung samt Freigaben der handelnden Person. Ohne Grenze unverändert. „Überall“ wird zur Stammabteilung;
// Wurzeln bleiben nur, soweit sie innerhalb der Grenze liegen (Abteilung für Abteilung gegen das Recht geprüft, damit
// Unterabteilungen der Wurzeln mitzählen). Leere Menge ohne Überall = kein Recht in der Grenze.
func (h *Handler) adminHomeCut(r *http.Request, perm string, all bool, roots []string) (bool, []string) {
	lim := h.adminHomeLimit(r)
	if len(lim) == 0 {
		return all, roots
	}
	if all {
		return false, lim
	}
	if len(roots) == 0 {
		return false, roots
	}
	u := getUser(r)
	var out []string
	for _, d := range lim {
		if h.rbac.HasPermissionInDepartment(u.ID, string(u.Role), perm, []string{d}) {
			out = append(out, d)
		}
	}
	return false, out
}

// departmentExists: gibt es die (aktive) Abteilung?
func (h *Handler) departmentExists(r *http.Request, id string) bool {
	var ok bool
	_ = h.db.QueryRow(r.Context(), `SELECT EXISTS (SELECT 1 FROM departments WHERE id::text = $1)`, id).Scan(&ok)
	return ok
}

// permCategoryOrder: Reihenfolge der Gruppen in der Matrix – erst die
// tägliche Arbeit, dann Material, Personal, Daten, zuletzt die Verwaltung.
// Unbekannte Kategorien folgen alphabetisch dahinter.
var permCategoryOrder = []string{
	areaPermCategory,
	"Vorgänge", "Störungen", "Tickets", "Wartung", "Protokollierung", "Formulare", "Design", "Aufgaben & Projekte", "KVP", "Leitstand & Dashboards",
	"Infrastruktur & Anlagen", "IT", "Lager", "Betriebsmittelausgabe", "Werkzeuge", "Messmittel", "Labor", "Beschaffung", "Drucker", "Hersteller & Lieferanten",
	"Schichten & Abwesenheit", "Zeiterfassung", "Personal", "Chat", "Messenger", "Managementsysteme",
	"App", "Daten & Schnittstellen", "VPN", "Datennetz", "Dienste", "KI-Zugang", "Stammdaten", "System & Sicherheit",
}

// groupPermissions: Rechte nach Kategorie in fester Reihenfolge, innerhalb
// einer Gruppe nach Anzeigename.
func groupPermissions(perms []*rbac.Permission) []PermissionGroup {
	rank := map[string]int{}
	for i, c := range permCategoryOrder {
		rank[c] = i
	}
	byCat := map[string][]*rbac.Permission{}
	var cats []string
	for _, p := range perms {
		if isRetiredPerm(p.Key) {
			continue
		}
		if _, ok := byCat[p.Category]; !ok {
			cats = append(cats, p.Category)
		}
		byCat[p.Category] = append(byCat[p.Category], p)
	}
	sort.SliceStable(cats, func(i, j int) bool {
		ri, iok := rank[cats[i]]
		rj, jok := rank[cats[j]]
		if iok != jok {
			return iok
		}
		if iok {
			return ri < rj
		}
		return cats[i] < cats[j]
	})
	out := make([]PermissionGroup, 0, len(cats))
	for _, c := range cats {
		ps := byCat[c]
		sort.SliceStable(ps, func(i, j int) bool { return ps[i].Label < ps[j].Label })
		out = append(out, PermissionGroup{Category: c, Permissions: ps})
	}
	return out
}
