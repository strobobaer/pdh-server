//go:build integration

package extsync

import (
	"context"
	"testing"

	"pdh/internal/core/assignees"
)

// Die Person aus dem Fremdsystem (Kategorie bzw. Zuordnungsliste) ist die erste; von Hand ergänzte
// Zuständige bleiben beim nächsten Lauf stehen. Die Zeilen der Liste räumt der Auslöser mit dem
// Ticket ab (Aufräumen der Testumgebung).
func TestCategoryAssignKeepsHandAddedPeople(t *testing.T) {
	a := newAssignFix(t)
	ctx := context.Background()
	id := a.ticket("mehrere", nil)
	a.addCategory(id, a.catA)
	_, err := assignees.Save(ctx, a.sf.pool, "ticket", id, []string{a.p, a.x}, a.x)
	must(t, err)
	tx, err := a.sf.pool.Begin(ctx)
	must(t, err)
	defer tx.Rollback(ctx) //nolint:errcheck
	_, err = fillAssignTx(ctx, tx, "ticket", id, assignment{User: a.q}, a.x)
	must(t, err)
	got, err := assignees.List(ctx, tx, "ticket", id)
	must(t, err)
	if len(got) != 2 || got[0] != a.p || got[1] != a.x {
		t.Fatalf("Zuständige %v, erwartet %s und %s", got, a.p, a.x)
	}
}
