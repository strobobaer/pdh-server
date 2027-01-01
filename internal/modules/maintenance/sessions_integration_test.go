//go:build integration

package maintenance

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// person2 legt eine weitere Person an (räumt sich selbst auf).
func (e *syncEnv) person2(name string) string {
	e.t.Helper()
	var id string
	e.must(e.pool.QueryRow(e.ctx, `INSERT INTO users (username, email, password_hash, first_name, last_name, department, phone)
		VALUES ($1::text, $1::text||'@x', 'x', $2, 'Zwei', '', '') RETURNING id::text`, strings.ToLower(name)+e.sfx, name).Scan(&id))
	e.t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM users WHERE id=$1::uuid`, id) })
	return id
}

func (e *syncEnv) inTx(fn func(tx pgx.Tx) error) error {
	e.t.Helper()
	return pgx.BeginFunc(e.ctx, e.pool, fn)
}

// roundTask: Rundgang mit zwei Stationen zu je zwei Abhak-Punkten.
func (e *syncEnv) roundTask() (taskID, st1, st2 string) {
	e.t.Helper()
	tpl, _ := e.list(fmt.Sprintf("Station %d", len(e.tpls)), "Eins", "Zwei")
	st1, st2 = e.station("S1"), e.station("S2")
	_, taskID = e.plan(fmt.Sprintf("Rundgang %d", len(e.tpls)), true, []PlanChecklistInput{{TemplateID: tpl, InfrastructureID: st1}, {TemplateID: tpl, InfrastructureID: st2}})
	e.must(e.repo.EnsureSteps(e.ctx, taskID))
	return
}

func (e *syncEnv) status(taskID string) string {
	e.t.Helper()
	var s string
	e.must(e.pool.QueryRow(e.ctx, `SELECT status::text FROM maintenance_tasks WHERE id=$1::uuid`, taskID).Scan(&s))
	return s
}

func TestSessionOnePerPerson(t *testing.T) {
	e := newSyncEnv(t)
	task, _, _ := e.roundTask()
	eva := e.person2("Eva")
	now := time.Now().Truncate(time.Microsecond)
	e.must(e.inTx(func(tx pgx.Tx) error {
		a, opened, err := TouchSessionTx(e.ctx, tx, task, e.user, "pdh", now.Add(-time.Hour), now)
		e.must(err)
		if !opened || !a.StartedAt.Equal(now.Add(-time.Hour)) {
			t.Fatalf("erster Abschnitt: %v %+v", opened, a)
		}
		b, opened, err := TouchSessionTx(e.ctx, tx, task, e.user, "app", now, now.Add(time.Minute))
		e.must(err)
		if opened || b.ID != a.ID || !b.LastStepAt.Equal(now.Add(time.Minute)) || b.OriginVia != "pdh" {
			t.Fatalf("zweiter Punkt: %v %+v", opened, b)
		}
		c, opened, err := TouchSessionTx(e.ctx, tx, task, eva, "pdh", now, now)
		e.must(err)
		if !opened || c.ID == a.ID {
			t.Fatal("zweite Person braucht einen eigenen Abschnitt")
		}
		list, err := OpenSessionsTx(e.ctx, tx, task)
		e.must(err)
		if len(list) != 2 || list[0].UserID > list[1].UserID {
			t.Fatalf("offene Abschnitte: %d", len(list))
		}
		return nil
	}))
}

func TestSessionEndOnce(t *testing.T) {
	e := newSyncEnv(t)
	task, st1, _ := e.roundTask()
	now := time.Now().Truncate(time.Microsecond)
	e.must(e.inTx(func(tx pgx.Tx) error {
		s, _, err := TouchSessionTx(e.ctx, tx, task, e.user, "pdh", now.Add(-time.Hour), now)
		e.must(err)
		end := SessionEnd{Kind: EndPaused, StationInfraID: st1, StationName: "S1", Note: " x ", At: now}
		e.must(EndSessionTx(e.ctx, tx, s.ID, end))
		if err := EndSessionTx(e.ctx, tx, s.ID, end); !errors.Is(err, ErrSessionClosed) {
			t.Fatalf("zweites Ende: %v", err)
		}
		last, err := LastEndedSession(e.ctx, tx, task, e.user)
		e.must(err)
		if last == nil || last.Note != "x" || last.EndKind != EndPaused || last.StationInfraID != st1 {
			t.Fatalf("letzter: %+v", last)
		}
		// der nächste Abschnitt beginnt nie vor dem Ende des letzten
		n, opened, err := TouchSessionTx(e.ctx, tx, task, e.user, "pdh", now.Add(-30*time.Minute), now.Add(time.Minute))
		e.must(err)
		if !opened || n.StartedAt.Before(now) {
			t.Fatalf("Beginn überlappt: %+v", n)
		}
		return nil
	}))
}

func TestSessionNoteLimit(t *testing.T) {
	e := newSyncEnv(t)
	task, _, _ := e.roundTask()
	now := time.Now()
	e.must(e.inTx(func(tx pgx.Tx) error {
		s, _, err := TouchSessionTx(e.ctx, tx, task, e.user, "pdh", now, now)
		e.must(err)
		if err := EndSessionTx(e.ctx, tx, s.ID, SessionEnd{Kind: EndPaused, Note: strings.Repeat("ä", 501), At: now}); !IsInputError(err) {
			t.Fatalf("501 Zeichen: %v", err)
		}
		return EndSessionTx(e.ctx, tx, s.ID, SessionEnd{Kind: EndPaused, Note: strings.Repeat("ä", 500), At: now})
	}))
	if _, err := e.pool.Exec(e.ctx, `UPDATE maintenance_task_sessions SET note = repeat('x', 501) WHERE task_id = $1::uuid`, task); err == nil {
		t.Fatal("die Datenbank muss 501 Zeichen ablehnen")
	}
}

func TestSessionCascade(t *testing.T) {
	e := newSyncEnv(t)
	task, _, _ := e.roundTask()
	now := time.Now()
	e.must(e.inTx(func(tx pgx.Tx) error {
		_, _, err := TouchSessionTx(e.ctx, tx, task, e.user, "pdh", now, now)
		return err
	}))
	if err := e.repo.DeleteTask(e.ctx, task); !errors.Is(err, ErrWorkOpen) {
		t.Fatalf("Löschen mit offenem Abschnitt: %v", err)
	}
	_, err := e.pool.Exec(e.ctx, `DELETE FROM maintenance_tasks WHERE id=$1::uuid`, task)
	e.must(err)
	var n int
	e.must(e.pool.QueryRow(e.ctx, `SELECT COUNT(*) FROM maintenance_task_sessions WHERE task_id=$1::uuid`, task).Scan(&n))
	if n != 0 {
		t.Fatalf("%d Abschnitte übrig", n)
	}
}

func TestPauseInfos(t *testing.T) {
	e := newSyncEnv(t)
	task, _, st2 := e.roundTask()
	info := func() PauseInfo {
		t.Helper()
		m, err := e.repo.PauseInfos(e.ctx, []string{task})
		e.must(err)
		return m[task]
	}
	set := func(s string) {
		_, err := e.pool.Exec(e.ctx, `UPDATE maintenance_tasks SET status=$2::text::maintenance_status WHERE id=$1::uuid`, task, s)
		e.must(err)
	}
	set("pending")
	if info().Paused {
		t.Fatal("wartet ohne Abschnitt ist nicht unterbrochen")
	}
	now := time.Now()
	var id string
	e.must(e.inTx(func(tx pgx.Tx) error {
		s, _, err := TouchSessionTx(e.ctx, tx, task, e.user, "pdh", now, now)
		id = s.ID
		return err
	}))
	if p := info(); p.Paused || len(p.Working) != 1 || p.Working[0].UserName != "Abby Abgleich" {
		t.Fatalf("offener Abschnitt: %+v", p)
	}
	end := func(kind string) {
		_, err := e.pool.Exec(e.ctx, `UPDATE maintenance_task_sessions SET ended_at=NULL, end_kind=NULL WHERE id=$1::uuid`, id)
		e.must(err)
		e.must(e.inTx(func(tx pgx.Tx) error {
			return EndSessionTx(e.ctx, tx, id, SessionEnd{Kind: kind, StationInfraID: st2, StationName: "S2", Note: "Übergabe", At: now})
		}))
	}
	end(EndFinished)
	if info().Paused {
		t.Fatal("beendet ist nicht unterbrochen")
	}
	end(EndAuto)
	if p := info(); !p.Paused || !p.Auto {
		t.Fatalf("automatisch: %+v", p)
	}
	end(EndPaused)
	if p := info(); !p.Paused || p.Auto || p.StationNo != 2 || p.StationCount != 2 || p.Total != 4 || p.Filled != 0 || p.Note != "Übergabe" || p.By != "Abby Abgleich" {
		t.Fatalf("unterbrochen: %+v", p)
	}
	set("open")
	if info().Paused {
		t.Fatal("offener Auftrag ist nicht unterbrochen")
	}
}

func TestFirstStepOpensSession(t *testing.T) {
	e := newSyncEnv(t)
	task, _, _ := e.roundTask()
	eva := e.person2("Eva")
	rows := e.rows(task)
	save := func(i int, user, via string, opened *time.Time) {
		t.Helper()
		_, err := e.svc.SaveStepWith(e.ctx, StepSave{TaskID: task, StepRef: rows[i].ID, Done: true, UserID: user, Via: via, OpenedAt: opened})
		e.must(err)
	}
	save(0, e.user, "", nil) // ohne Herkunft (KI-Zugang): kein Abschnitt, kein Statuswechsel
	if s, err := e.repo.Sessions(e.ctx, task); err != nil || len(s) != 0 || e.status(task) != "open" {
		t.Fatalf("ohne Herkunft: %v %d %s", err, len(s), e.status(task))
	}
	opened := time.Now().Add(-20 * time.Minute).Truncate(time.Microsecond)
	save(1, e.user, "pdh", &opened)
	if e.status(task) != "in_progress" {
		t.Fatal("erster Punkt setzt „in Arbeit“")
	}
	s, err := e.repo.Sessions(e.ctx, task)
	e.must(err)
	if len(s) != 1 || !s[0].StartedAt.Equal(opened) || s[0].OriginVia != "pdh" {
		t.Fatalf("Abschnitt: %+v", s)
	}
	save(2, e.user, "app", nil)
	n, err := e.repo.Sessions(e.ctx, task)
	e.must(err)
	if len(n) != 1 || n[0].ID != s[0].ID || !n[0].LastStepAt.After(s[0].LastStepAt) {
		t.Fatalf("anderes Gerät, dieselbe Person: %+v", n)
	}
	save(3, eva, "pdh", nil)
	if n, _ = e.repo.Sessions(e.ctx, task); len(n) != 2 {
		t.Fatalf("zweite Person: %d", len(n))
	}
	_, err = e.pool.Exec(e.ctx, `UPDATE maintenance_tasks SET status='pending' WHERE id=$1::uuid`, task)
	e.must(err)
	save(3, eva, "pdh", nil) // Wiederholung ohne Änderung: kein Weitermachen
	if e.status(task) != "pending" {
		t.Fatal("ein unveränderter Punkt holt den Auftrag nicht aus „wartet“")
	}
	_, err = e.svc.SaveStepWith(e.ctx, StepSave{TaskID: task, StepRef: rows[3].ID, Done: false, UserID: eva, Via: "pdh"}) // geändert
	e.must(err)
	if e.status(task) != "in_progress" {
		t.Fatal("aus „wartet“ geht es beim nächsten Punkt auf „in Arbeit“")
	}
	var h int
	e.must(e.pool.QueryRow(e.ctx, `SELECT COUNT(*) FROM record_history WHERE ref_type='maintenance_task' AND ref_id=$1::uuid AND new_value='in_progress'`, task).Scan(&h))
	if h != 2 {
		t.Fatalf("Verlauf: %d", h)
	}
}

func TestOpenedAtClamped(t *testing.T) {
	now := time.Now()
	old, future, ok := now.Add(-13*time.Hour), now.Add(time.Minute), now.Add(-time.Hour)
	for _, c := range []struct {
		in   *time.Time
		want time.Time
	}{{nil, now}, {&old, now}, {&future, now}, {&ok, ok}} {
		if got := SessionStart(c.in, now); !got.Equal(c.want) {
			t.Errorf("%v → %v", c.in, got)
		}
	}
}

// Ein Punkt und „Fertig“ im selben Augenblick: keine gegenseitige Blockade, der Auftrag bleibt erledigt.
func TestFirstStepAgainstDone(t *testing.T) {
	e := newSyncEnv(t)
	for i := 0; i < 5; i++ {
		task, _, _ := e.roundTask()
		rows := e.rows(task)
		for _, r := range rows {
			_, err := e.svc.SaveStepWith(e.ctx, StepSave{TaskID: task, StepRef: r.ID, Done: true, UserID: e.user})
			e.must(err)
		}
		_, err := e.svc.AddAction(e.ctx, task, "Geprüft", e.user)
		e.must(err)
		done := make(chan error, 2)
		go func() {
			_, err := e.svc.SaveStepWith(e.ctx, StepSave{TaskID: task, StepRef: rows[0].ID, Done: true, UserID: e.user, Via: "pdh"})
			done <- err
		}()
		go func() {
			done <- e.svc.CompleteTaskValidated(e.ctx, task, e.user, &CompleteTaskInput{Notes: "Erledigt"}, true)
		}()
		for k := 0; k < 2; k++ {
			if err := <-done; err != nil && strings.Contains(err.Error(), "40P01") {
				t.Fatal(err)
			} else if err != nil {
				t.Log(err)
			}
		}
		if s := e.status(task); s != "done" {
			t.Fatalf("Lauf %d: %s", i, s)
		}
	}
}
