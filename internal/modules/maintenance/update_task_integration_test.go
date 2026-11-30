//go:build integration

package maintenance

import (
	"context"
	"strings"
	"testing"
	"time"

	"pdh/pkg/database"
)

// UpdateTask: Die Kostenstelle bleibt, wenn das Formular das Feld nicht sendet
// (vorher wurde sie bei jedem Speichern geleert); gesendet wird sie gesetzt bzw.
// mit "" geleert. Eine geänderte Anlage wird übernommen, eine leere abgewiesen.
func TestUpdateTaskKeepsCostCenterAndInfra(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	must := mustT(t)
	must(database.RunMigrations(ctx, pool, "../../../migrations"))
	repo := NewRepository(pool)
	svc := &Service{repo: repo}
	sfx := strings.ReplaceAll(time.Now().Format("150405.000000"), ".", "")
	var user, infra, infra2, cc, task string
	must(pool.QueryRow(ctx, `INSERT INTO users (username, email, password_hash, first_name, last_name, department, phone)
		VALUES ($1::text, $1::text||'@x', 'x', 'Udo', 'Upd', '', '') RETURNING id::text`, "ut"+sfx).Scan(&user))
	must(pool.QueryRow(ctx, `INSERT INTO infrastructure (name, type) VALUES ('Upd A '||$1::text, 'plant') RETURNING id::text`, sfx).Scan(&infra))
	must(pool.QueryRow(ctx, `INSERT INTO infrastructure (name, type) VALUES ('Upd B '||$1::text, 'plant') RETURNING id::text`, sfx).Scan(&infra2))
	must(pool.QueryRow(ctx, `INSERT INTO cost_centers (number, name, created_by) VALUES ('UT'||$1::text, 'Upd', $2::uuid) RETURNING id::text`, sfx, user).Scan(&cc))
	t.Cleanup(func() {
		c := context.Background()
		_, _ = pool.Exec(c, `DELETE FROM maintenance_tasks WHERE id = $1::uuid`, task)
		_, _ = pool.Exec(c, `DELETE FROM cost_centers WHERE id = $1::uuid`, cc)
		_, _ = pool.Exec(c, `DELETE FROM infrastructure WHERE id = ANY($1::uuid[])`, []string{infra, infra2})
		_, _ = pool.Exec(c, `DELETE FROM users WHERE id = $1::uuid`, user)
	})
	must(pool.QueryRow(ctx, `INSERT INTO maintenance_tasks (title, type, infrastructure_id, priority, status, due_date, created_by, cost_center_id)
		VALUES ('Upd', 'inspection', $1::uuid, 'medium', 'open', '2026-11-30', $2::uuid, $3::uuid) RETURNING id::text`, infra, user, cc).Scan(&task))

	state := func() (string, *string) {
		var inf string
		var c *string
		must(pool.QueryRow(ctx, `SELECT infrastructure_id::text, cost_center_id::text FROM maintenance_tasks WHERE id = $1::uuid`, task).Scan(&inf, &c))
		return inf, c
	}
	// Formular ohne Kostenstelle, neue Anlage: Anlage wechselt, Kostenstelle bleibt
	must(svc.UpdateTask(ctx, task, &UpdateTaskInput{Title: "Upd", InfrastructureID: infra2, DueDate: "2026-11-30"}))
	if inf, c := state(); inf != infra2 || c == nil || *c != cc {
		t.Fatalf("ohne Feld: Anlage %s (erwartet %s), Kostenstelle %v (erwartet %s)", inf, infra2, c, cc)
	}
	// leere Anlage: abgewiesen, nichts geändert
	if err := svc.UpdateTask(ctx, task, &UpdateTaskInput{Title: "Upd", InfrastructureID: " "}); err == nil || !IsInputError(err) {
		t.Fatalf("leere Anlage: erwartet Eingabefehler, bekam %v", err)
	}
	if inf, _ := state(); inf != infra2 {
		t.Errorf("leere Anlage hat die Anlage geändert: %s", inf)
	}
	// Feld gesendet und leer: Kostenstelle wird geleert
	empty := ""
	must(svc.UpdateTask(ctx, task, &UpdateTaskInput{Title: "Upd", InfrastructureID: infra2, CostCenterID: &empty}))
	if _, c := state(); c != nil {
		t.Errorf("leeres Feld: Kostenstelle %v, erwartet leer", *c)
	}
	// Feld gesendet mit Wert: Kostenstelle wird gesetzt
	must(svc.UpdateTask(ctx, task, &UpdateTaskInput{Title: "Upd", InfrastructureID: infra2, CostCenterID: &cc}))
	if _, c := state(); c == nil || *c != cc {
		t.Errorf("Feld mit Wert: Kostenstelle %v, erwartet %s", c, cc)
	}
}
