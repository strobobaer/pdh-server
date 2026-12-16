//go:build integration

// Zeit 1 (Aufgabe 8a): Umwandeln eines Vorgangs (internal/core/recmove) und Korrektur einer Arbeit in PDH
// (attWorkChange) sperren in derselben Reihenfolge – erst die Person, dann Sitzung und Zeitbuchung.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run TestRecmoveLockOrder ./internal/web/
package web

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"pdh/internal/core/recmove"
)

// Sperrreihenfolge: Die Korrektur einer beendeten Arbeit (Sitzung, dann ihre Zeitbuchung) und das Umwandeln
// desselben Vorgangs laufen gleichzeitig. Der Test hält die Zeile der Sitzung, bis beide warten: Die Korrektur
// hat dann die Sperre der Person und wartet auf die Sitzung, das Umwandeln wartet auf die Person. Ohne diese
// Sperre hätte das Umwandeln die Zeitbuchung schon gesperrt und wartete auf die Sitzung – gegenläufig zur
// Korrektur, PostgreSQL bricht eine Seite mit 40P01 ab.
func TestRecmoveLockOrder(t *testing.T) {
	z := newZeitEnv(t, true)
	admin := z.e.user("rmorder", "admin", false)
	z.e.warm()
	c := z.pdhCookie(admin, "admin")
	ctx := z.e.ctx
	var faults, tickets []string
	t.Cleanup(func() {
		bg := context.Background()
		ids := append(append([]string{}, faults...), tickets...)
		_, _ = z.e.pool.Exec(bg, `DELETE FROM work_sessions WHERE user_id = $1::uuid`, z.anna)
		_, _ = z.e.pool.Exec(bg, `DELETE FROM time_entries WHERE user_id = $1::uuid`, z.anna)
		_, _ = z.e.pool.Exec(bg, `DELETE FROM record_history WHERE ref_id = ANY($1::uuid[])`, ids)
		_, _ = z.e.pool.Exec(bg, `DELETE FROM record_moved WHERE old_id = ANY($1::uuid[])`, faults)
		_, _ = z.e.pool.Exec(bg, `DELETE FROM tickets WHERE id = ANY($1::uuid[])`, tickets)
		_, _ = z.e.pool.Exec(bg, `DELETE FROM faults WHERE id = ANY($1::uuid[])`, faults)
	})
	// wartende Anfragen: Zeile der Sitzung (FOR UPDATE, UPDATE) oder Sperre der Person (Advisory-Lock)
	waiting := func() int {
		var n int
		z.e.must(z.e.pool.QueryRow(ctx, `SELECT COUNT(*)::int FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock' AND pid <> pg_backend_pid()
			  AND (query LIKE '%work_sessions%' OR query LIKE '%pg_advisory_xact_lock%')`).Scan(&n))
		return n
	}
	waitFor := func(what string, n int) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for waiting() < n {
			if time.Now().After(deadline) {
				t.Fatalf("%s wartet nicht", what)
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	for i := 0; i < 20; i++ {
		fid := z.e.id(`INSERT INTO faults (title, description, status, infrastructure_id, created_by)
			VALUES ($1, '', 'detected'::fault_status, $2::uuid, $3::uuid) RETURNING id::text`, fmt.Sprintf("RM-Reihenfolge %d", i), z.plant, z.person)
		faults = append(faults, fid)
		// beendete Arbeit am Vorgang mit ihrer Zeitbuchung – je Runde ein eigener Tag
		day := time.Date(2026, 2, 1+i, 0, 0, 0, 0, workLocation)
		eid := z.e.id(`INSERT INTO time_entries (user_id, ref_type, ref_id, description, started_at, ended_at, duration_min)
			VALUES ($1::uuid, 'fault', $2::uuid, 'Arbeit am Terminal', $3::timestamptz, $3::timestamptz + interval '1 hour', 60) RETURNING id::text`, z.anna, fid, day.Add(7*time.Hour))
		wid := z.e.id(`INSERT INTO work_sessions (user_id, ref_type, ref_id, title, started_at, ended_at, time_entry_id)
			VALUES ($1::uuid, 'fault', $2::uuid, 'RM-Reihenfolge', $3::timestamptz, $3::timestamptz + interval '1 hour', $4::uuid) RETURNING id::text`, z.anna, fid, day.Add(7*time.Hour), eid)

		hold, err := z.e.pool.Begin(ctx)
		z.e.must(err)
		defer hold.Rollback(ctx) //nolint:errcheck // ein Abbruch lässt keine Sperre stehen (nach Commit wirkungslos)
		if _, err := hold.Exec(ctx, `SELECT 1 FROM work_sessions WHERE id = $1::uuid FOR UPDATE`, wid); err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		var a *httptest.ResponseRecorder
		var res recmove.Result
		var convErr error
		wg.Add(2)
		go func() {
			defer wg.Done()
			a = z.pdhReq("POST", "/attendance/work/"+wid+"/edit", url.Values{
				"start": {day.Add(9 * time.Hour).Format("2006-01-02T15:04")}, "end": {day.Add(10 * time.Hour).Format("2006-01-02T15:04")}, "reason": {"x"}}, c)
		}()
		waitFor("Korrektur", 1)
		go func() {
			defer wg.Done()
			tx, err := z.e.pool.Begin(ctx)
			if err != nil {
				convErr = err
				return
			}
			defer tx.Rollback(ctx) //nolint:errcheck
			res, convErr = recmove.Convert(ctx, tx, recmove.Request{FromKind: recmove.KindFault, FromID: fid, ToKind: recmove.KindTicket, ActorID: admin})
			if convErr == nil {
				convErr = tx.Commit(ctx)
			}
		}()
		waitFor("Umwandeln", 2)
		z.e.must(hold.Commit(ctx))
		done := make(chan struct{})
		go func() { wg.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(30 * time.Second):
			t.Fatalf("%d: hängt", i)
		}
		if res.NewID != "" {
			tickets = append(tickets, res.NewID)
		}
		if convErr != nil || res.Blocked != "" || res.NewID == "" {
			t.Fatalf("%d Umwandeln: %+v %v", i, res, convErr)
		}
		if a.Code != http.StatusSeeOther || !strings.Contains(a.Header().Get("Location"), "n=ok") {
			t.Fatalf("%d Korrektur: %d %q %s", i, a.Code, a.Header().Get("Location"), a.Body.String())
		}
		// Korrektur und Umwandeln sind beide angekommen: neue Zeit, beides am Ticket
		if got := z.count(`time_entries WHERE id = $1::uuid AND ref_type = 'ticket' AND ref_id = $2::uuid AND started_at = $3`, eid, res.NewID, day.Add(9*time.Hour)); got != "1" {
			t.Fatalf("%d: Zeitbuchung nicht korrigiert oder nicht am Ticket", i)
		}
		if got := z.count(`work_sessions WHERE id = $1::uuid AND ref_type = 'ticket' AND ref_id = $2::uuid AND started_at = $3`, wid, res.NewID, day.Add(9*time.Hour)); got != "1" {
			t.Fatalf("%d: Sitzung nicht korrigiert oder nicht am Ticket", i)
		}
	}
}
