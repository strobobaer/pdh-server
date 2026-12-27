//go:build integration

package web

// Rückfrage „freier Tag“ am Meilenstein: sie läuft vor der Zeilensperre. Ändert sich der Stand dazwischen oder
// scheitert das Lesen, darf nichts ohne Rückfrage geschrieben werden.

import (
	"context"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// failFirstRead lässt das erste ungesperrte Lesen eines Meilensteins scheitern.
type failFirstRead struct{ fired atomic.Bool }

func (f *failFirstRead) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	if strings.HasPrefix(d.SQL, milestoneSelect) && f.fired.CompareAndSwap(false, true) {
		c, cancel := context.WithCancel(ctx)
		cancel()
		return c
	}
	return ctx
}

func (f *failFirstRead) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func TestMilestoneFreeDayCheckHoldsUnderLock(t *testing.T) {
	e := newDueEnv(t)
	project := e.project()
	e.t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM project_milestones WHERE project_id = $1::uuid`, project)
	})
	send := func(mid, way string, v url.Values) {
		base, pattern, h := "/projects/"+project+"/milestones/"+mid, "/projects/{id}/milestones/{mid}", e.h.MilestoneUpdateWeb
		if way == "status" {
			base, pattern, h = base+"/status", pattern+"/status", e.h.MilestoneStatusWeb
		}
		e.call(e.boss, pattern, "POST", base, "application/x-www-form-urlencoded", v.Encode(), h)
	}
	ways := []struct {
		way, column string
		form        url.Values
	}{
		{"status", "forecast_date", url.Values{"act": {"forecast"}, "forecast_date": {dueSaturday}}},
		{"update", "planned_date", url.Values{"name": {"Abnahme"}, "planned_date": {dueSaturday}}},
	}
	for _, w := range ways {
		read := `SELECT ` + w.column + ` FROM project_milestones WHERE id = $1::uuid`
		write := `UPDATE project_milestones SET ` + w.column + ` = $2::date WHERE id = $1::uuid`

		// Der freie Tag steht schon da, das Formular schickt ihn unverändert (keine Rückfrage). Währenddessen
		// verlegt jemand den Termin: er darf nicht ohne Rückfrage zurückgeschrieben werden.
		mid := e.milestone(project, dueSaturday)
		e.exec(write, mid, dueSaturday)
		other, err := e.pool.Begin(e.ctx)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = other.Rollback(context.Background()) })
		if _, err := other.Exec(e.ctx, write, mid, dueFriday); err != nil {
			t.Fatal(err)
		}
		done := make(chan struct{})
		go func() { defer close(done); send(mid, w.way, w.form) }()
		waiting := false
		for i := 0; i < 500 && !waiting; i++ {
			time.Sleep(10 * time.Millisecond)
			waiting = e.id(`SELECT COUNT(*)::text FROM pg_stat_activity WHERE datname = current_database()
				AND wait_event_type = 'Lock' AND query LIKE '%project_milestones%FOR UPDATE%'`) != "0"
		}
		if err := other.Commit(e.ctx); err != nil {
			t.Fatal(err)
		}
		<-done
		if !waiting {
			t.Fatalf("%s: die Anfrage hat nicht auf die Sperre gewartet", w.way)
		}
		if got := e.date(read, mid); got != dueFriday {
			t.Errorf("%s: parallele Änderung überschrieben: %s", w.way, got)
		}

		// Lesefehler vor der Sperre: nichts schreiben.
		mid = e.milestone(project, dueFriday)
		before := e.date(read, mid)
		cfg := e.pool.Config()
		tracer := &failFirstRead{}
		cfg.ConnConfig.Tracer = tracer
		traced, err := pgxpool.NewWithConfig(e.ctx, cfg)
		if err != nil {
			t.Fatal(err)
		}
		e.h.db = traced
		send(mid, w.way, w.form)
		e.h.db = e.pool
		traced.Close()
		if !tracer.fired.Load() {
			t.Fatalf("%s: Lesefehler nicht ausgelöst", w.way)
		}
		if got := e.date(read, mid); got != before {
			t.Errorf("%s: trotz Lesefehler gespeichert: %s", w.way, got)
		}
	}
}
