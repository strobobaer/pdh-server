package web

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"pdh/internal/core/rbac"
	"pdh/internal/core/users"
)

// Wächter: Jede Art der Abteilungssicht (scopeTables) ist eingeordnet – mit Ansichtsrecht in der
// Abteilung (view_scope.go oder view_rights.go) oder begründet ohne.
func TestScopeTablesHaveViewRule(t *testing.T) {
	without := map[string]string{
		"it_asset":  "eigene Regel it.view je Abteilung (it_perm.go)",
		setupRef:    "Ansichtsrechte-Entwurf Teilpaket 3 (Beteiligte und Liste angleichen)",
		"downtime":  "Ansichtsrechte-Entwurf Teilpaket 3",
		meterRef:    "Messstellen: eigene Rechte",
		esppdhRef:   "ESPPDH-Geräte: eigene Rechte",
		labOrderRef: "Labor: eigene Sicht über dept_ids",
	}
	for kind, st := range scopeTables {
		_, work := workViewPerms[kind]
		_, viewed := viewRights[kind]
		if !work && !viewed && without[kind] == "" {
			t.Errorf("%s (%s): weder Ansichtsrecht noch begründete Ausnahme", kind, st.table)
		}
	}
	for kind, perms := range workViewPerms {
		if len(perms) == 0 || !strings.HasSuffix(perms[0], ".view") {
			t.Errorf("%s: das erste Recht muss das Ansichtsrecht sein: %v", kind, perms)
		}
	}
}

// Die Bedingung trägt nur geprüfte Kennungen als Literale; ohne Recht bleibt nur die Beteiligung,
// eine ungültige Person sieht nichts.
func TestWorkViewCond(t *testing.T) {
	const uid = "01a2b099-6254-74c1-a011-18f664e2628c"
	v := workViews{"fault": {}, "task": {uid, "x') OR true --"}}
	if got := v.cond(uid, "ticket", "r"); got != "" {
		t.Errorf("Art ohne Grenze: %q", got)
	}
	if got := v.cond(uid, "fault", "r"); !strings.Contains(got, "'"+uid+"'") || strings.Contains(got, "infrastructure_department") || strings.Contains(got, "$") {
		t.Errorf("ohne Recht nur Beteiligung: %q", got)
	}
	if got := v.cond(uid, "task", "t"); strings.Contains(got, "OR true") || !strings.Contains(got, "t.assigned_group_id") || strings.Contains(got, "$") {
		t.Errorf("Abteilungen: %q", got)
	}
	if got := v.cond("x' OR '1'='1", "fault", "r"); got != "FALSE" {
		t.Errorf("ungültige Person: %q", got)
	}
}

// Ansichtsrechte für Testaufbauten, deren Prüfung etwas anderes meint als das Ansehen (vor der
// Regel sah jede angemeldete Person die Vorgänge ihrer Abteilung).
var testViewPerms = []string{"faults.view", "tickets.view", "tasks.view", "maintenance.view"}

func grantViewsRole(t *testing.T, pool *pgxpool.Pool, rb *rbac.Service, roleKey string) {
	t.Helper()
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `INSERT INTO role_permissions (role_id, permission_id)
		SELECT r.id, p.id FROM roles r, permissions p WHERE r.key = $1 AND p.key = ANY($2) ON CONFLICT DO NOTHING`, roleKey, testViewPerms); err != nil {
		t.Fatal(err)
	}
	if err := rb.Warm(ctx); err != nil {
		t.Fatal(err)
	}
}

func (e *histEnv) grantViews(u *users.User) {
	e.t.Helper()
	for _, p := range testViewPerms {
		e.grant(u, p, "")
	}
}
