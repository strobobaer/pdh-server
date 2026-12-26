//go:build integration

package maintenance

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"pdh/internal/core/duedate"
)

// Ein monatlicher Plan, dessen erster Termin ein Samstag ist, wandert über zwölf Aufträge nicht nach vorn:
// der gerechnete Tag bleibt im Raster, fällig wird jeweils an einem Arbeitstag davor.
func TestDueDateNoDriftOverYear(t *testing.T) {
	dsn := os.Getenv("PDH_TEST_DSN")
	if dsn == "" {
		t.Skip("PDH_TEST_DSN nicht gesetzt")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	sfx := strings.ReplaceAll(time.Now().Format("150405.000000"), ".", "")
	id := func(q string, args ...any) string {
		t.Helper()
		var v string
		if err := pool.QueryRow(ctx, q, args...).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	uid := id(`INSERT INTO users (username, email, password_hash, first_name, last_name, department, phone)
		VALUES ($1::text, $1::text || '@x', 'x', 'Due', 'Plan', '', '') RETURNING id::text`, "due"+sfx)
	infra := id(`INSERT INTO infrastructure (name, type) VALUES ('Due '||$1::text, 'plant') RETURNING id::text`, sfx)
	svc := NewService(NewRepository(pool))
	first := time.Date(2027, 3, 6, 0, 0, 0, 0, time.Local) // Samstag
	plan, err := svc.CreatePlan(ctx, &PlanInput{Name: "Due " + sfx, Type: "preventive", InfrastructureID: infra, IntervalUnit: "month",
		IntervalCount: 1, ScheduleMode: "fixed", Priority: "medium", FirstDueAt: first.Format("2006-01-02")}, uid)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = pool.Exec(bg, `DELETE FROM maintenance_tasks WHERE plan_id = $1::uuid`, plan)
		_, _ = pool.Exec(bg, `DELETE FROM maintenance_plans WHERE id = $1::uuid`, plan)
		_, _ = pool.Exec(bg, `DELETE FROM infrastructure WHERE id = $1::uuid`, infra)
		_, _ = pool.Exec(bg, `DELETE FROM users WHERE id = $1::uuid`, uid)
	})
	for i := 0; i < 12; i++ {
		want := first.AddDate(0, i, 0)
		// im Vorlauf des Termins anlegen (so wie der Zeitgeber an diesem Tag)
		if _, err := svc.repo.ensureTaskForPlan(ctx, plan, uid, want.AddDate(0, 0, -2)); err != nil {
			t.Fatal(err)
		}
		var task string
		var planned, due time.Time
		if err := pool.QueryRow(ctx, `SELECT id::text, COALESCE(planned_for, due_date::date), due_date FROM maintenance_tasks
			WHERE plan_id = $1::uuid AND status = 'open'`, plan).Scan(&task, &planned, &due); err != nil {
			t.Fatalf("Auftrag %d: %v", i, err)
		}
		if planned.Format("2006-01-02") != want.Format("2006-01-02") {
			t.Errorf("Auftrag %d: gerechnet %s statt %s", i, planned.Format("2006-01-02"), want.Format("2006-01-02"))
		}
		day := duedate.Day(due.Local())
		if wd := day.Weekday(); wd == time.Saturday || wd == time.Sunday || day.After(duedate.Day(want)) || duedate.Day(want).Sub(day) > 6*24*time.Hour {
			t.Errorf("Auftrag %d: fällig %s (gerechnet %s)", i, day.Format("2006-01-02"), want.Format("2006-01-02"))
		}
		if _, err := svc.AddAction(ctx, task, "geprüft", uid); err != nil {
			t.Fatal(err)
		}
		if err := svc.Complete(ctx, task, uid, &CompleteTaskInput{NoPartsNeeded: true}); err != nil {
			t.Fatalf("Abschluss %d: %v", i, err)
		}
	}
}

// workdayDue: der Tag, an dem ein gerechneter Termin nach der Arbeitstags-Regel fällig wird (ohne Person).
func workdayDue(t *testing.T, q duedate.Querier, day time.Time) time.Time {
	t.Helper()
	res, err := duedate.Resolve(context.Background(), q, day, nil, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return time.Date(res.Day.Year(), res.Day.Month(), res.Day.Day(), 0, 0, 0, 0, time.Local)
}
