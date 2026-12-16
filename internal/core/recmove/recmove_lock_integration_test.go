//go:build integration

package recmove

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"pdh/internal/core/timecheck"
)

// lockTestUser legt eine Person für die Sperr-Tests an; Aufräumen samt Zeitbuchungen und Sitzungen.
func lockTestUser(t *testing.T, pool *pgxpool.Pool, name string) string {
	t.Helper()
	var id string
	must(t, pool.QueryRow(context.Background(), `INSERT INTO users (username, email, password_hash, first_name, last_name, role, department, phone)
		VALUES ($1::text, $1::text || '@x', 'x', 'Sperre', 'Umwandeln', 'technician', '', '') RETURNING id::text`, name).Scan(&id))
	t.Cleanup(func() {
		ctx := context.Background()
		_, _ = pool.Exec(ctx, `DELETE FROM work_sessions WHERE user_id = $1::uuid`, id)
		_, _ = pool.Exec(ctx, `DELETE FROM time_entries WHERE user_id = $1::uuid`, id)
		_, _ = pool.Exec(ctx, `DELETE FROM users WHERE id = $1::uuid`, id)
	})
	return id
}

// Zeit 1: Das Umwandeln hängt Zeitbuchungen und Arbeitssitzungen erst um, wenn es die Personen dieser Zeilen
// gesperrt hat (timecheck.Lock). Hält eine andere Transaktion die Sperre einer der Personen, wartet es, bis sie
// endet – und übernimmt dann auch die Zeitbuchung, die dort mit der alten Kennung entstanden ist (Prüfbefund K5).
// Ohne die Sperre wäre das Umwandeln sofort fertig und die neue Zeitbuchung bliebe am alten Vorgang.
func TestRecmoveLocksPeople(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	s := suffix()
	infra := newInfra(t, pool)
	p1 := lockTestUser(t, pool, "rmlock1-"+s)
	p2 := lockTestUser(t, pool, "rmlock2-"+s)

	for round, held := range []string{p1, p2} {
		fid := newFault(t, pool, infra, "Sperre "+s, "detected")
		t.Cleanup(func() { // vor dem Umwandeln, damit auch ein Abbruch aufräumt (das Ticket entfernt newInfra)
			bg := context.Background()
			_, _ = pool.Exec(bg, `DELETE FROM record_history WHERE ref_id = $1::uuid OR ref_id IN (SELECT new_id FROM record_moved WHERE old_id = $1::uuid)`, fid)
			_, _ = pool.Exec(bg, `DELETE FROM record_moved WHERE old_id = $1::uuid`, fid)
		})
		day := time.Date(2026, 1, 5+round, 0, 0, 0, 0, time.UTC)
		for _, p := range []string{p1, p2} {
			_, err := pool.Exec(ctx, `INSERT INTO time_entries (user_id, ref_type, ref_id, started_at, ended_at, duration_min)
				VALUES ($1::uuid, 'fault', $2::uuid, $3::timestamptz, $3::timestamptz + interval '1 hour', 60)`, p, fid, day.Add(7*time.Hour))
			must(t, err)
		}
		// laufende Arbeit der ersten Person am Vorgang
		_, err := pool.Exec(ctx, `INSERT INTO work_sessions (user_id, ref_type, ref_id, title, started_at) VALUES ($1::uuid, 'fault', $2::uuid, 'Sperre', now() - interval '10 minutes')`, p1, fid)
		must(t, err)

		// zweite Transaktion: hält die Sperre der Person und bucht dabei eine Zeit mit der alten Kennung
		hold, err := pool.Begin(ctx)
		must(t, err)
		defer hold.Rollback(ctx) //nolint:errcheck // ein Abbruch lässt keine Sperre stehen (nach Commit wirkungslos)
		must(t, timecheck.Lock(ctx, hold, held))
		_, err = hold.Exec(ctx, `INSERT INTO time_entries (user_id, ref_type, ref_id, started_at, ended_at, duration_min)
			VALUES ($1::uuid, 'fault', $2::uuid, $3::timestamptz, $3::timestamptz + interval '30 minutes', 30)`, held, fid, day.Add(10*time.Hour))
		if err != nil {
			_ = hold.Rollback(ctx)
			t.Fatal(err)
		}

		type out struct {
			res Result
			err error
		}
		done := make(chan out, 1)
		go func() {
			tx, err := pool.Begin(ctx)
			if err != nil {
				done <- out{err: err}
				return
			}
			defer tx.Rollback(ctx) //nolint:errcheck
			res, err := Convert(ctx, tx, Request{FromKind: KindFault, FromID: fid, ToKind: KindTicket, ActorID: systemUser})
			if err == nil {
				err = tx.Commit(ctx)
			}
			done <- out{res, err}
		}()
		select {
		case o := <-done:
			_ = hold.Rollback(ctx)
			t.Fatalf("Runde %d: Umwandeln wartet nicht auf die Sperre der Person (%+v, %v)", round, o.res, o.err)
		case <-time.After(700 * time.Millisecond):
		}
		must(t, hold.Commit(ctx))
		var o out
		select {
		case o = <-done:
		case <-time.After(15 * time.Second):
			t.Fatalf("Runde %d: Umwandeln endet nach der Sperre nicht", round)
		}
		must(t, o.err)
		if o.res.Blocked != "" || o.res.NewID == "" {
			t.Fatalf("Runde %d: Ergebnis %+v", round, o.res)
		}
		tid := o.res.NewID
		// alles hängt am neuen Ticket, auch die während der Sperre entstandene Zeitbuchung
		if n := count(t, pool, `SELECT count(*) FROM time_entries WHERE ref_type = 'ticket' AND ref_id = $1::uuid`, tid); n != 3 {
			t.Errorf("Runde %d: %d Zeitbuchungen am Ticket, erwartet 3", round, n)
		}
		if n := count(t, pool, `SELECT count(*) FROM work_sessions WHERE ref_type = 'ticket' AND ref_id = $1::uuid AND user_id = $2::uuid AND ended_at IS NULL`, tid, p1); n != 1 {
			t.Errorf("Runde %d: laufende Arbeit nicht am Ticket", round)
		}
		left, err := Leftovers(ctx, pool, fid)
		must(t, err)
		if len(left) != 0 {
			t.Errorf("Runde %d: Zeilen mit alter Kennung: %v", round, left)
		}
		// nächste Runde ohne laufende Arbeit (eine je Person)
		_, err = pool.Exec(ctx, `DELETE FROM work_sessions WHERE user_id = $1::uuid`, p1)
		must(t, err)
	}
}
