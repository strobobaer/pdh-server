package web

import (
	"strings"

	"pdh/internal/core/rbac"
)

// Anzeige der Rechte-Hierarchie (internal/core/rbac/hierarchy.go): In der Rollenmatrix und bei den
// Einzelrechten erscheinen abgeleitete Rechte ausgegraut mit „durch ‚…‘“. Es wird nichts gespeichert;
// solange die Hierarchie nicht wirkt (Schalter rights.hierarchy), ist alles leer.

// derivedLabel: „‚Tickets bearbeiten‘, ‚Tickets verwalten‘“ aus den Schlüsseln der auslösenden Rechte.
func derivedLabel(via []string, labels map[string]string) string {
	names := make([]string, 0, len(via))
	for _, k := range via {
		l := labels[k]
		if l == "" {
			l = k
		}
		names = append(names, "‚"+l+"‘")
	}
	return strings.Join(names, ", ")
}

func permLabelMap(perms []*rbac.Permission) map[string]string {
	m := make(map[string]string, len(perms))
	for _, p := range perms {
		m[p.Key] = p.Label
	}
	return m
}

// roleViaLabels: Rolle -> Recht -> „durch …“ für Rechte, die eine Rolle nicht gespeichert hat, aber
// über die Hierarchie bekommt.
func (h *Handler) roleViaLabels(roles []*rbac.Role, perms []*rbac.Permission, matrix map[string]map[string]bool) map[string]map[string]string {
	out := map[string]map[string]string{}
	if h.rbac == nil || h.rbac.HierarchyMode() != rbac.HierarchyOn {
		return out
	}
	labels := permLabelMap(perms)
	for _, ro := range roles {
		for _, p := range perms {
			if matrix[ro.ID][p.ID] {
				continue
			}
			if _, via := h.rbac.ImpliedVia("", ro.Key, p.Key); len(via) > 0 {
				if out[ro.ID] == nil {
					out[ro.ID] = map[string]string{}
				}
				out[ro.ID][p.ID] = derivedLabel(via, labels)
			}
		}
	}
	return out
}
