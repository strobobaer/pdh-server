//go:build integration

// Aufgabe endgültig löschen (tasks/delete.go): Schnittstelle, Restfenster „Buchung wartet, Aufgabe ist
// schon weg“.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run "TaskDelete" ./internal/web/
package web

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"pdh/internal/core/timecheck"
	"pdh/internal/modules/tasks"
	"pdh/internal/modules/timetracking"
	"pdh/pkg/database"
)

// apiDelete: DELETE /api/v1/tasks/{id}, wie das Modul ihn anbietet (Rechte prüft das Tor davor).
func (e *mcpDelEnv) apiDelete(task string) (int, string) {
	rc := chi.NewRouteContext()
	rc.URLParams.Add("id", task)
	req := httptest.NewRequest("DELETE", "/api/v1/tasks/"+task, nil)
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rc))
	rec := httptest.NewRecorder()
	tasks.NewHandler(e.h.tasks).Delete(rec, req)
	return rec.Code, rec.Body.String()
}

func (e *mcpDelEnv) book(task, uid string) {
	e.exec(`INSERT INTO time_entries (user_id, ref_type, ref_id, description, started_at, ended_at, duration_min)
		VALUES ($1::uuid, 'task', $2::uuid, 'x', now() - interval '2 hours', now() - interval '1 hour', 60)`, uid, task)
}

func (e *mcpDelEnv) session(task, uid string) {
	e.exec(`INSERT INTO work_sessions (user_id, ref_type, ref_id, title, origin_via, started_at)
		VALUES ($1::uuid, 'task', $2::uuid, 'x', 'pdh', now() - interval '10 minutes')`, uid, task)
	e.t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM work_sessions WHERE ref_id = $1::uuid`, task)
	})
}

func TestTaskDeleteAPIBlockedIntegration(t *testing.T) {
	e := newMCPDelEnv(t)
	boss := e.user("del-api", "admin", false)

	booked := e.task("mit Zeit", boss, "")
	e.book(booked, boss)
	if code, body := e.apiDelete(booked); code != http.StatusConflict || !strings.Contains(body, "Zeit gebucht") || !e.exists(booked) {
		t.Errorf("gebuchte Zeit: %d %s", code, body)
	}
	running := e.task("läuft", boss, "")
	e.session(running, boss)
	if code, body := e.apiDelete(running); code != http.StatusConflict || !strings.Contains(body, "Terminal") || !e.exists(running) {
		t.Errorf("laufende Arbeit: %d %s", code, body)
	}
	free := e.task("frei", boss, "")
	if code, body := e.apiDelete(free); code != http.StatusOK || e.exists(free) {
		t.Errorf("ohne Buchung: %d %s", code, body)
	}
	// Buchung läuft gerade: nicht hängen bleiben, sondern nach kurzer Frist 409.
	busy := e.task("gerade", boss, "")
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer func() { _ = tx.Rollback(e.ctx) }()
	_, err = tx.Exec(e.ctx, `LOCK TABLE time_entries IN ROW EXCLUSIVE MODE`)
	e.must(err)
	if code, body := e.apiDelete(busy); code != http.StatusConflict || !strings.Contains(body, "gebucht") || !e.exists(busy) {
		t.Errorf("Sperre: %d %s", code, body)
	}
}

// Die Buchung wartet auf das Löschen und darf danach nicht ins Leere schreiben.
func TestTaskDeleteWaitingBookingIntegration(t *testing.T) {
	e := newMCPDelEnv(t)
	boss := e.user("del-wait", "admin", false)
	w := timecheck.New(e.pool)
	svc := timetracking.NewService(timetracking.NewRepository(e.pool))

	// during löscht die Aufgabe, startet book und schreibt das Löschen erst fest, wenn book wartet.
	during := func(task string, book func() error) error {
		t.Helper()
		tx, err := e.pool.Begin(e.ctx)
		e.must(err)
		defer func() { _ = tx.Rollback(e.ctx) }()
		_, err = e.h.tasks.DeleteIn(e.ctx, tx, task)
		e.must(err)
		done := make(chan error, 1)
		go func() { done <- book() }()
		select {
		case err := <-done:
			t.Errorf("Buchung wartet nicht auf das Löschen: %v", err)
			return err
		case <-time.After(700 * time.Millisecond):
		}
		e.must(tx.Commit(e.ctx))
		return <-done
	}
	refused := func(name, task string, err error) {
		t.Helper()
		var rf *database.Refusal
		if !errors.As(err, &rf) || !strings.Contains(rf.Msg, "gibt es nicht mehr") {
			t.Errorf("%s: %v", name, err)
		}
		if n := e.id(`SELECT ((SELECT count(*) FROM time_entries WHERE ref_id = $1::uuid)
			+ (SELECT count(*) FROM work_sessions WHERE ref_id = $1::uuid))::text`, task); n != "0" {
			t.Errorf("%s: %s verwaiste Zeilen", name, n)
		}
	}
	end := time.Now().Add(-time.Hour)

	task := e.task("wartet 1", boss, "")
	refused("Schreibstelle", task, during(task, func() error {
		return w.InTx(context.Background(), func(tx pgx.Tx) error {
			_, err := w.Create(context.Background(), tx, timecheck.Entry{UserID: boss, RefType: "task", RefID: task,
				StartedAt: end.Add(-time.Hour), EndedAt: &end}, timecheck.Opts{})
			return err
		})
	}))

	// Start mit laufender Zeit: gewartet wird schon beim Beenden, also vor dem Anlegen.
	other := e.task("läuft weiter", boss, "")
	_, err := svc.Start(e.ctx, &timetracking.CreateEntryInput{RefType: "task", RefID: other}, boss)
	e.must(err)
	task = e.task("wartet 2", boss, "")
	refused("Zeit starten", task, during(task, func() error {
		_, err := svc.Start(context.Background(), &timetracking.CreateEntryInput{RefType: "task", RefID: task}, boss)
		return err
	}))
	if n := e.id(`SELECT count(*)::text FROM time_entries WHERE ref_id = $1::uuid AND ended_at IS NULL`, other); n != "1" {
		t.Errorf("laufende Zeit muss weiterlaufen: %s", n)
	}

	// Arbeit am Terminal beginnen.
	task = e.task("wartet 3", boss, "")
	c := &zeitCtx{Act: vorgActor{TermUID: boss}}
	during(task, func() error {
		_, ze := e.h.zeitWorkStart(context.Background(), c, terminalPerson{ID: boss}, zeitStart{RefType: "task", RefID: task, Title: "x"}, time.Now())
		if ze == nil || !strings.Contains(ze.Msg, "gibt es nicht mehr") {
			t.Errorf("Terminal: %+v", ze)
		}
		return nil
	})
	if n := e.id(`SELECT count(*)::text FROM work_sessions WHERE ref_id = $1::uuid`, task); n != "0" {
		t.Errorf("Terminal: %s verwaiste Zeilen", n)
	}

	// War die Aufgabe schon vorher weg (verwaiste Arbeit, nachgereichte Buchung), wird weiter gebucht.
	gone := e.task("schon weg", boss, "")
	e.exec(`DELETE FROM tasks WHERE id = $1::uuid`, gone)
	e.must(w.InTx(e.ctx, func(tx pgx.Tx) error {
		_, err := w.Create(e.ctx, tx, timecheck.Entry{UserID: boss, RefType: "task", RefID: gone,
			StartedAt: end.Add(-3 * time.Hour), EndedAt: &end}, timecheck.Opts{Mode: timecheck.FitGap})
		return err
	}))
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM time_entries WHERE user_id = $1::uuid`, boss)
	})
}
