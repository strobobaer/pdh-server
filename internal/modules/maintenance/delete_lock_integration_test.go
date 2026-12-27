//go:build integration

// Löschsperre: Wartungsaufträge mit gebuchter Zeit oder offener Arbeit am Terminal bleiben stehen.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run "DeleteLock" ./internal/modules/maintenance/
package maintenance

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"pdh/internal/core/timecheck"
	"pdh/pkg/database"
)

type delLockEnv struct {
	t          *testing.T
	ctx        context.Context
	pool       *pgxpool.Pool
	repo       *Repository
	uid, infra string
}

func newDelLockEnv(t *testing.T) *delLockEnv {
	t.Helper()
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
	if err := database.RunMigrations(ctx, pool, "../../../migrations"); err != nil {
		t.Fatal(err)
	}
	e := &delLockEnv{t: t, ctx: ctx, pool: pool, repo: NewRepository(pool)}
	sfx := strings.ReplaceAll(time.Now().Format("150405.000000"), ".", "")
	e.uid = e.id(`INSERT INTO users (username, email, password_hash, first_name, last_name, department, phone)
		VALUES ($1::text, $1::text || '@x', 'x', 'Lea', 'Loesch', '', '') RETURNING id::text`, "dl"+sfx)
	e.infra = e.id(`INSERT INTO infrastructure (name, type) VALUES ('Sperre '||$1::text, 'plant') RETURNING id::text`, sfx)
	t.Cleanup(func() {
		for _, q := range []string{`DELETE FROM work_sessions WHERE user_id = $1::uuid`, `DELETE FROM time_entries WHERE user_id = $1::uuid`} {
			_, _ = pool.Exec(context.Background(), q, e.uid)
		}
		_, _ = pool.Exec(context.Background(), `DELETE FROM maintenance_tasks WHERE infrastructure_id = $1::uuid`, e.infra)
		_, _ = pool.Exec(context.Background(), `DELETE FROM maintenance_plans WHERE infrastructure_id = $1::uuid`, e.infra)
		_, _ = pool.Exec(context.Background(), `DELETE FROM infrastructure WHERE id = $1::uuid`, e.infra)
		_, _ = pool.Exec(context.Background(), `DELETE FROM users WHERE id = $1::uuid`, e.uid)
	})
	return e
}

func (e *delLockEnv) id(q string, args ...any) string {
	e.t.Helper()
	var v string
	if err := e.pool.QueryRow(e.ctx, q, args...).Scan(&v); err != nil {
		e.t.Fatal(err)
	}
	return v
}

func (e *delLockEnv) exec(q string, args ...any) {
	e.t.Helper()
	if _, err := e.pool.Exec(e.ctx, q, args...); err != nil {
		e.t.Fatal(err)
	}
}

func (e *delLockEnv) task(plan string) string {
	return e.id(`INSERT INTO maintenance_tasks (plan_id, title, type, infrastructure_id, priority, status, due_date, created_by)
		VALUES (NULLIF($1,'')::uuid, 'Sperre', 'preventive', $2::uuid, 'medium', 'open', NOW(), $3::uuid) RETURNING id::text`, plan, e.infra, e.uid)
}

func (e *delLockEnv) plan() string {
	return e.id(`INSERT INTO maintenance_plans (name, type, infrastructure_id, interval_days, next_due_at, created_by)
		VALUES ('Sperrplan', 'preventive', $1::uuid, 7, NOW(), $2::uuid) RETURNING id::text`, e.infra, e.uid)
}

func (e *delLockEnv) exists(task string) bool {
	return e.id(`SELECT count(*)::text FROM maintenance_tasks WHERE id = $1::uuid`, task) == "1"
}

func (e *delLockEnv) book(task string) {
	e.exec(`INSERT INTO time_entries (user_id, ref_type, ref_id, description, started_at, ended_at, duration_min)
		VALUES ($1::uuid, 'maintenance', $2::uuid, 'x', now() - interval '2 hours', now() - interval '1 hour', 60)`, e.uid, task)
}

func (e *delLockEnv) session(task string) {
	e.exec(`INSERT INTO work_sessions (user_id, ref_type, ref_id, title, origin_via, started_at)
		VALUES ($1::uuid, 'maintenance', $2::uuid, 'x', 'pdh', now() - interval '10 minutes')`, e.uid, task)
}

// refused: Ablehnung für die Person (database.Refusal) mit diesem Wortlaut.
func (e *delLockEnv) refused(err error, want string) {
	e.t.Helper()
	var rf *database.Refusal
	if !errors.As(err, &rf) || !strings.Contains(rf.Msg, want) {
		e.t.Errorf("erwartet Ablehnung %q, bekam %v", want, err)
	}
}

func TestDeleteLockTaskIntegration(t *testing.T) {
	e := newDelLockEnv(t)

	booked := e.task("")
	e.book(booked)
	e.refused(e.repo.DeleteTask(e.ctx, booked), "Zeit gebucht")
	if !e.exists(booked) {
		t.Error("Auftrag mit gebuchter Zeit gelöscht")
	}

	running := e.task("")
	e.session(running)
	e.refused(e.repo.DeleteTask(e.ctx, running), "Terminal")
	if !e.exists(running) {
		t.Error("Auftrag mit offener Arbeit gelöscht")
	}
	e.exec(`DELETE FROM work_sessions WHERE ref_id = $1::uuid`, running)

	// es wird gerade gebucht: nichts löschen, nach kurzer Frist ablehnen
	busy := e.task("")
	tx, err := e.pool.Begin(e.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(e.ctx) }()
	if _, err := tx.Exec(e.ctx, `LOCK TABLE time_entries IN ROW EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}
	e.refused(e.repo.DeleteTask(e.ctx, busy), "Gerade wird gebucht – bitte erneut versuchen")
	if !e.exists(busy) {
		t.Error("während einer Buchung gelöscht")
	}
	_ = tx.Rollback(e.ctx)

	free := e.task("")
	if err := e.repo.DeleteTask(e.ctx, free); err != nil || e.exists(free) {
		t.Errorf("ohne Buchung: %v", err)
	}

	// auf den gelöschten Auftrag wird nichts Neues gebucht
	w := timecheck.New(e.pool)
	end := time.Now().Add(-4 * time.Hour)
	err = w.InTx(e.ctx, func(tx pgx.Tx) error {
		_, err := w.Create(e.ctx, tx, timecheck.Entry{UserID: e.uid, RefType: "maintenance", RefID: free,
			StartedAt: end.Add(-time.Hour), EndedAt: &end}, timecheck.Opts{})
		return err
	})
	e.refused(err, "gibt es nicht mehr")
}

// „Plan ruhen lassen“ entfernt nur Aufträge, an denen nichts erfasst ist – gebuchte Zeit und offene Arbeit zählen.
func TestDeleteLockPlanPauseIntegration(t *testing.T) {
	e := newDelLockEnv(t)
	cases := []struct {
		name string
		prep func(string)
		stay bool
	}{
		{"gebuchte Zeit", e.book, true},
		{"offene Arbeit", e.session, true},
		{"nichts erfasst", func(string) {}, false},
	}
	for _, c := range cases {
		plan := e.plan()
		task := e.task(plan)
		c.prep(task)
		if err := e.repo.SetPlanActive(e.ctx, plan, false); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if e.exists(task) != c.stay {
			t.Errorf("%s: Auftrag vorhanden = %v, erwartet %v", c.name, !c.stay, c.stay)
		}
		if a := e.id(`SELECT active::text FROM maintenance_plans WHERE id = $1::uuid`, plan); a != "false" {
			t.Errorf("%s: Plan nicht ruhend", c.name)
		}
		e.exec(`DELETE FROM work_sessions WHERE ref_id = $1::uuid`, task)
	}
}

// Ruhenlassen sperrt die Buchungstabellen nur, wenn wirklich ein Auftrag entfernt würde.
func TestDeleteLockPlanPauseBusyIntegration(t *testing.T) {
	e := newDelLockEnv(t)
	keepPlan, freePlan := e.plan(), e.plan()
	kept, free := e.task(keepPlan), e.task(freePlan)
	e.book(kept)

	tx, err := e.pool.Begin(e.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(e.ctx) }()
	if _, err := tx.Exec(e.ctx, `LOCK TABLE time_entries IN ROW EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}
	if err := e.repo.SetPlanActive(e.ctx, keepPlan, false); err != nil {
		t.Errorf("nichts zu löschen, trotzdem abgelehnt: %v", err)
	}
	e.refused(e.repo.SetPlanActive(e.ctx, freePlan, false), "Gerade wird gebucht – bitte erneut versuchen")
	if !e.exists(kept) || !e.exists(free) {
		t.Error("während einer Buchung gelöscht")
	}
}

// Verbinden mit einem Projekt und Entfernen der neuen Wartung schließen sich aus: Die Fremdschlüsselprüfung der
// Verbindung und die Zeilensperre des Löschens warten aufeinander.
func TestDeleteLockDropNewLinkIntegration(t *testing.T) {
	e := newDelLockEnv(t)
	project := func() string {
		id := e.id(`INSERT INTO projects (name, created_by, infrastructure_id) VALUES ('Sperre', $1::uuid, $2::uuid) RETURNING id::text`, e.uid, e.infra)
		t.Cleanup(func() {
			_, _ = e.pool.Exec(context.Background(), `DELETE FROM projects WHERE id = $1::uuid`, id)
		})
		return id
	}
	const connect = `UPDATE projects SET overhaul_task_id = $2::uuid WHERE id = $1::uuid`
	waiting := func(done chan error, what string) {
		t.Helper()
		select {
		case err := <-done:
			t.Fatalf("%s wartet nicht: %v", what, err)
		case <-time.After(700 * time.Millisecond):
		}
	}

	// erst die Verbindung (noch nicht festgeschrieben), dann das Entfernen: die Wartung bleibt
	task, p := e.task(""), project()
	tx, err := e.pool.Begin(e.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(e.ctx) }()
	if _, err := tx.Exec(e.ctx, connect, p, task); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- e.repo.DropNewTask(context.Background(), task) }()
	waiting(done, "Entfernen")
	if err := tx.Commit(e.ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Errorf("Entfernen: %v", err)
	}
	if !e.exists(task) || e.id(`SELECT COALESCE(overhaul_task_id::text, '') FROM projects WHERE id = $1::uuid`, p) != task {
		t.Error("verbundene Wartung entfernt")
	}

	// erst das Entfernen (hält die Auftragssperre, wartet noch auf die Buchungstabelle), dann die Verbindung:
	// sie wartet und scheitert
	task, p = e.task(""), project()
	busy, err := e.pool.Begin(e.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = busy.Rollback(e.ctx) }()
	if _, err := busy.Exec(e.ctx, `LOCK TABLE time_entries IN ROW EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}
	dropped := make(chan error, 1)
	go func() { dropped <- e.repo.DropNewTask(context.Background(), task) }()
	waiting(dropped, "Entfernen")
	connected := make(chan error, 1)
	go func() {
		_, err := e.pool.Exec(context.Background(), connect, p, task)
		connected <- err
	}()
	waiting(connected, "Verbinden")
	if err := busy.Rollback(e.ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-dropped; err != nil {
		t.Errorf("Entfernen: %v", err)
	}
	if err := <-connected; err == nil {
		t.Error("Verbindung zur entfernten Wartung gelungen")
	}
	if e.exists(task) {
		t.Error("neue Wartung nicht entfernt")
	}
}
