//go:build integration

package maintenance

import "testing"

// Der Dienst-Verweis eines Punkts kommt am Auftrag an und fällt mit dem Dienst weg.
func TestChecklistItemService(t *testing.T) {
	e := newSyncEnv(t)
	var svc string
	e.must(e.pool.QueryRow(e.ctx, `INSERT INTO ui_services (name, url, icon, embed, roles, sort)
		VALUES ('Dashboard '||$1, 'https://grafana.example', 'ti-apps', false, '{}', 0) RETURNING id::text`, e.sfx).Scan(&svc))
	t.Cleanup(func() { _, _ = e.pool.Exec(e.ctx, `DELETE FROM ui_services WHERE id = $1::uuid`, svc) })
	tpl, item := e.numberList("Dienst", "bar")
	e.must(e.repo.UpdateTemplateItem(e.ctx, item, &ChecklistItemInput{Label: "Druck", ItemType: "number", ServiceID: svc}))
	items, err := e.repo.TemplateItems(e.ctx, tpl)
	e.must(err)
	if len(items) != 1 || items[0].ServiceID != svc {
		t.Fatalf("Punkt ohne Dienst: %+v", items)
	}
	if err := e.repo.UpdateTemplateItem(e.ctx, item, &ChecklistItemInput{Label: "Druck", ServiceID: "kein-dienst"}); err == nil {
		t.Error("ungültige Dienst-Kennung angenommen")
	}
	steps := []*TaskStep{{TemplateItemID: item}, {}}
	e.must(stepServicesQ(e.ctx, e.pool, steps))
	if steps[0].ServiceID != svc || steps[1].ServiceID != "" {
		t.Errorf("Schritte: %q %q", steps[0].ServiceID, steps[1].ServiceID)
	}
	_, err = e.pool.Exec(e.ctx, `DELETE FROM ui_services WHERE id = $1::uuid`, svc)
	e.must(err)
	items, err = e.repo.TemplateItems(e.ctx, tpl)
	e.must(err)
	if len(items) != 1 || items[0].ServiceID != "" {
		t.Errorf("nach dem Löschen des Dienstes: %+v", items)
	}
}
