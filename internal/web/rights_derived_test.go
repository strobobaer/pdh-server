package web

import (
	"testing"

	"pdh/internal/core/rbac"
)

func TestDerivedLabel(t *testing.T) {
	labels := map[string]string{"tickets.edit": "Tickets bearbeiten"}
	if got := derivedLabel([]string{"tickets.edit", "tickets.admin"}, labels); got != "‚Tickets bearbeiten‘, ‚tickets.admin‘" {
		t.Fatalf("derivedLabel = %q", got)
	}
}

// Solange die Rechte-Hierarchie nicht wirkt (Vorgabe „nur melden“), zeigt die Rollenmatrix nichts Abgeleitetes –
// der klassische Rahmen bleibt Byte für Byte gleich.
func TestRoleViaLabelsEmptyWithoutHierarchy(t *testing.T) {
	h := &Handler{rbac: rbac.NewService(nil)}
	roles := []*rbac.Role{{ID: "r1", Key: "worker"}}
	perms := []*rbac.Permission{{ID: "p1", Key: "tickets.view", Label: "Tickets ansehen"}}
	if got := h.roleViaLabels(roles, perms, map[string]map[string]bool{}); len(got) != 0 {
		t.Fatalf("roleViaLabels = %v", got)
	}
}
