//go:build integration

// „überfällig“ rechnet nach dem Ortstag wie die Liste, nicht nach CURRENT_DATE der Datenbank.
// Aufruf: PDH_TEST_DSN=postgres://...&timezone=UTC go test -tags integration -run 'OverdueLocalDay' ./internal/web/
package web

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestOverdueLocalDay(t *testing.T) {
	e := newPOEnv(t)
	press := e.node("OD-Presse ", "plant", "", e.own)
	full := e.user("Od", "Voll")
	e.grant(full, "infrastructure.view", e.own)
	e.grant(full, "maintenance.view", "")
	e.grant(full, "bereich.anlagen", "")

	overdueSub := func() string {
		t.Helper()
		d, err := loadStatMaintenance(e.h, context.Background(), full.ID, WidgetInstance{}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return d.(statData).Sub
	}
	before := overdueSub()
	// heute 00:30 Ortszeit: in UTC noch gestern – fällig heute, nicht überfällig
	id := e.row("maintenance_tasks", `INSERT INTO maintenance_tasks (title, infrastructure_id, status, due_date, created_by)
		VALUES ('OD-heute', $1::uuid, 'open', $2, $3::uuid) RETURNING id::text`, press, listToday().Add(30*time.Minute), e.by.ID)
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM maintenance_tasks WHERE id = $1::uuid`, id) })
	if got := overdueSub(); got != before {
		t.Errorf("Widget „Wartung fällig“: heute fällig zählt als überfällig (%q → %q)", before, got)
	}
	for _, u := range e.overview(full).Units {
		if u.ID == press && u.MaintOverdue != 0 {
			t.Errorf("Übersicht Anlagen: heute fällig zählt als überfällig (%d)", u.MaintOverdue)
		}
	}
	// gestern 23:30 Ortszeit ist überfällig
	e.exec(`UPDATE maintenance_tasks SET due_date = $2 WHERE id = $1::uuid`, id, listToday().Add(-30*time.Minute))
	if got := overdueSub(); got == before || !strings.Contains(got, "überfällig") {
		t.Errorf("Widget: gestern fällig zählt nicht als überfällig (%q)", got)
	}
	found := false
	for _, u := range e.overview(full).Units {
		found = found || (u.ID == press && u.MaintOverdue == 1)
	}
	if !found {
		t.Error("Übersicht Anlagen: gestern fällig zählt nicht als überfällig")
	}
}
