//go:build integration

// Nachprüfung zum Unterbrechen, zweiter Teil: Abschluss und Lauf nebeneinander, Sperrreihenfolge, „wartet“ nachholen.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run "TestPauseLate" ./internal/web/
package web

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"pdh/internal/modules/maintenance"
)

func (e *pauseEnv) tick() {
	e.t.Helper()
	if _, err := e.h.maintSessionTick(e.ctx, time.Now()); err != nil {
		e.t.Fatal(err)
	}
}

// waitAdvisory wartet, bis eine Verbindung dieser Datenbank auf eine Beratungssperre wartet.
func waitAdvisory(t *testing.T, ctx context.Context, db *pgxpool.Pool) {
	t.Helper()
	for range 200 {
		var n int
		if err := db.QueryRow(ctx, `SELECT COUNT(*) FROM pg_locks WHERE locktype = 'advisory' AND NOT granted
			AND database = (SELECT oid FROM pg_database WHERE datname = current_database())`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n > 0 {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("niemand wartet auf die Sperre")
}

// Die Maßnahme des Abschlusses steht nur da, wenn er unter der Sperre durchgeht.
func TestPauseLateActionWithCompletion(t *testing.T) {
	e := newPauseEnv(t)
	e.step(e.eva, 0)
	e.allSteps(e.max, 1)
	in := &maintenance.CompleteTaskInput{Notes: "Fertig", Action: "Alles geprüft", RefuseOthers: true}
	actions := func() int {
		return e.num(`SELECT COUNT(*) FROM maintenance_task_actions WHERE task_id = $1::uuid`, e.task)
	}
	if err := e.h.maint.CompleteTaskValidated(e.ctx, e.task, e.max, in, true); !errors.Is(err, maintenance.ErrOthersWorking) || actions() != 0 {
		t.Fatalf("%v, %d Maßnahmen", err, actions())
	}
	in.RefuseOthers = false
	e.must(e.h.maint.CompleteTaskValidated(e.ctx, e.task, e.max, in, true))
	if actions() != 1 {
		t.Fatalf("%d Maßnahmen", actions())
	}
}

// Zwischen Abschluss und Aufräumen hält sich der Lauf heraus: Der eigene Abschnitt zählt bis jetzt.
func TestPauseLateRunLeavesFreshCompletion(t *testing.T) {
	for _, idle := range []time.Duration{20 * time.Minute, 130 * time.Minute} {
		e := newPauseEnv(t)
		e.allSteps(e.max, 0)
		e.session(e.max, 3*time.Hour, idle)
		e.must(e.h.maint.CompleteTaskValidated(e.ctx, e.task, e.max, &maintenance.CompleteTaskInput{Notes: "Fertig", Action: "Alles geprüft"}, true))
		e.tick()
		if s := e.last(e.max); s.EndedAt != nil {
			t.Fatalf("der Lauf war schneller: %+v", s)
		}
		// auch wenn der Lauf den Auftrag noch offen gelesen hatte
		if n, err := e.h.maintCloseIdle(e.ctx, e.task, time.Now()); err != nil || n != 0 {
			t.Fatalf("unter der Sperre: %d %v", n, err)
		}
		_, mine, err := e.h.maintCloseSessions(e.ctx, e.task, e.max, maintOwnTime{}, time.Now())
		e.must(err)
		want := 180
		if idle > maintSessionIdle {
			want = 50
		}
		if s := e.last(e.max); s.EndKind != maintenance.EndFinished || mine.Minutes < want-1 || mine.Minutes > want+1 {
			t.Fatalf("%+v %+v", s, mine)
		}
	}
}

// Auf die Personensperre wartet maintEndOwn, bevor es Zeilen sperrt; erst danach zählt die freie Lücke.
func TestPauseLateEndOwnLockOrder(t *testing.T) {
	e := newPauseEnv(t)
	e.step(e.max, 0)
	e.session(e.max, 60*time.Minute, 0)
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer func() { _ = tx.Rollback(context.Background()) }()
	e.must(timeLockPeople(e.ctx, tx, []string{e.max}))
	done := make(chan error, 1)
	var mine gapProposal
	go func() {
		var err error
		mine, err = e.h.maintEndOwn(e.ctx, e.task, e.max, maintOwnTime{RunStart: time.Now().Add(-10 * time.Minute)}, time.Now())
		done <- err
	}()
	waitAdvisory(t, e.ctx, e.pool)
	if _, err := tx.Exec(e.ctx, `SELECT 1 FROM maintenance_task_sessions WHERE task_id = $1::uuid FOR UPDATE NOWAIT`, e.task); err != nil {
		t.Fatalf("Zeile vor der Person gesperrt: %v", err)
	}
	if _, err := tx.Exec(e.ctx, `INSERT INTO time_entries (user_id, ref_type, ref_id, started_at, ended_at, duration_min)
		VALUES ($1::uuid, 'maintenance', gen_random_uuid(), now() - interval '40 minutes', now() - interval '20 minutes', 20)`, e.max); err != nil {
		t.Fatal(err)
	}
	e.must(tx.Commit(e.ctx))
	e.must(<-done)
	if mine.Minutes < 28 || mine.Minutes > 31 || !mine.Cut {
		t.Fatalf("die inzwischen gebuchte Zeit fehlt: %+v", mine)
	}
}

// Lief beim Unterbrechen nur noch die Uhr oder Arbeit einer anderen Person, holt der Lauf „wartet“ nach.
func TestPauseLatePauseDue(t *testing.T) {
	for _, mode := range []string{"uhr", "arbeit", "lauf"} {
		e := newPauseEnv(t)
		e.step(e.max, 0)
		if mode == "arbeit" {
			e.work(e.eva, e.task, 30*time.Minute)
		} else {
			e.clock(e.eva, e.task, 30*time.Minute)
		}
		if mode == "lauf" {
			e.session(e.max, 4*time.Hour, 3*time.Hour)
		} else if code, out := e.pause(e.max, map[string]any{"minutes": 5, "note": "Kran gesperrt"}); code != 200 || dataOf(out)["waiting"] != false {
			t.Fatalf("%d %v", code, out)
		}
		e.tick()
		if e.taskStatus() != "in_progress" {
			t.Fatalf("%s: Eva arbeitet noch: %s", mode, e.taskStatus())
		}
		e.exec(`UPDATE time_entries SET ended_at = now(), duration_min = 30 WHERE user_id = $1::uuid AND ended_at IS NULL`, e.eva)
		e.exec(`UPDATE work_sessions SET ended_at = now() WHERE user_id = $1::uuid AND ended_at IS NULL`, e.eva)
		e.tick()
		info, err := e.h.maint.Repo().PauseInfos(e.ctx, []string{e.task})
		e.must(err)
		if p := info[e.task]; e.taskStatus() != "pending" || !p.Paused || p.By != "Max Muster" || (mode != "lauf" && p.Note != "Kran gesperrt") {
			t.Fatalf("%s: %s %+v", mode, e.taskStatus(), p)
		}
		// danach von Hand wieder begonnen: bleibt so
		e.exec(`UPDATE maintenance_tasks SET status = 'in_progress' WHERE id = $1::uuid`, e.task)
		e.tick()
		if e.taskStatus() != "in_progress" {
			t.Fatalf("%s: von Hand begonnen: %s", mode, e.taskStatus())
		}
	}
	// ein neuer Abschnitt hebt den Merker auf
	e := newPauseEnv(t)
	e.step(e.max, 0)
	e.clock(e.eva, e.task, 30*time.Minute)
	if code, out := e.pause(e.max, map[string]any{"minutes": 5}); code != 200 {
		t.Fatalf("%d %v", code, out)
	}
	due := `SELECT COUNT(*) FROM maintenance_tasks WHERE id = $1::uuid AND pause_due`
	if e.num(due, e.task) != 1 {
		t.Fatal("Merker fehlt")
	}
	e.step(e.max, 1)
	if e.num(due, e.task) != 0 {
		t.Fatal("Max arbeitet weiter")
	}
}
