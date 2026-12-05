//go:build integration

package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"pdh/internal/core/infrastructure"
	"pdh/internal/core/users"
	"pdh/internal/modules/timetracking"
)

// Zeitmessung /time mit aktiver Bau-Sperre (nur mit PDH_TIME_SPEED=1): 20 000 Buchungen ohne
// eigene Anlage an 2 000 Störungen, die Hälfte an einer Anlage im Bau; Person mit „Zeiten aller“
// überall, nicht Mitglied. Gemessen: Liste (2 000), Summen, Reiterzahlen – Median aus 5 Läufen.
// Mit PDH_TIME_SPEED=explain zusätzlich der Abfrageplan der Liste.
func TestTimeListSightSpeed(t *testing.T) {
	if os.Getenv("PDH_TIME_SPEED") == "" {
		t.Skip("nur mit PDH_TIME_SPEED=1")
	}
	e := newATEnv(t)
	role := "tsspeed" + e.sfx
	worker := e.user("tssw", role, false)
	boss := e.user("tssb", role, false)
	e.grant(boss, "timetracking.view_all", "", true)
	project := e.id(`INSERT INTO projects (name, created_by) VALUES ($1, $2::uuid) RETURNING id::text`, "TSS P "+e.sfx, worker)
	bau := e.infra("TSS Bau ", "", "")
	frei := e.infra("TSS Frei ", "", "")
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM time_entries WHERE user_id = $1::uuid`, worker)
		_, _ = e.pool.Exec(bg, `DELETE FROM faults WHERE created_by = $1::uuid`, worker)
		_, _ = e.pool.Exec(bg, `UPDATE infrastructure SET construction_project_id = NULL, construction_since = NULL WHERE id = $1::uuid`, bau)
		_, _ = e.pool.Exec(bg, `DELETE FROM projects WHERE id = $1::uuid`, project)
	})
	share := 2 // jede share-te Störung liegt im Bau (PDH_TIME_SPEED_SHARE, Vorgabe die Hälfte)
	if v, err := strconv.Atoi(os.Getenv("PDH_TIME_SPEED_SHARE")); err == nil && v > 0 {
		share = v
	}
	e.exec(`INSERT INTO faults (title, description, severity, status, infrastructure_id, created_by)
		SELECT 'TSS ' || g, '', 'low', 'detected', CASE WHEN g % $4 = 0 THEN $1::uuid ELSE $2::uuid END, $3::uuid
		  FROM generate_series(1, 2000) g`, bau, frei, worker, share)
	e.exec(`WITH f AS (SELECT array_agg(id ORDER BY id) ids, array_agg(title ORDER BY id) ts FROM faults WHERE created_by = $1::uuid)
		INSERT INTO time_entries (user_id, ref_type, ref_id, description, started_at, ended_at, duration_min, pending)
		SELECT $1::uuid, 'fault', f.ids[1 + g % 2000], 'Störung: ' || f.ts[1 + g % 2000], NOW() - (g % 2000) * interval '1 minute' - interval '1 hour',
		       NOW() - (g % 2000) * interval '1 minute' - interval '30 minutes', 30, false
		  FROM generate_series(1, 20000) g, f`, worker)
	e.exec(`UPDATE infrastructure SET construction_project_id = $1::uuid, construction_since = NOW() WHERE id = $2::uuid`, project, bau)
	e.exec(`ANALYZE time_entries`)
	e.exec(`ANALYZE faults`)
	e.warm()

	h := &Handler{db: e.pool, rbac: e.rb, infra: infrastructure.NewService(infrastructure.NewRepository(e.pool)),
		time:  timetracking.NewService(timetracking.NewRepository(e.pool)),
		users: users.NewService(users.NewRepository(e.pool), "test", 1)}
	today := listToday()
	period := "von=" + today.AddDate(0, 0, -2).Format("2006-01-02") + "&bis=" + today.Format("2006-01-02")
	filter := func() timeFilter {
		req := withUser(httptest.NewRequest(http.MethodGet, "/time?"+period, nil), &users.User{ID: boss, Role: users.Role(role)})
		f := timeFilterFrom(req.URL.Query(), h.infraTreeViews(e.ctx))
		if err := h.timeScope(req, &f); err != nil {
			t.Fatal(err)
		}
		return f
	}
	measure := func(name string, run func()) {
		var d []time.Duration
		for i := 0; i < 5; i++ {
			s := time.Now()
			run()
			d = append(d, time.Since(s))
		}
		sort.Slice(d, func(i, j int) bool { return d[i] < d[j] })
		t.Logf("%-12s Median %v (min %v, max %v)", name, d[2].Round(time.Millisecond), d[0].Round(time.Millisecond), d[4].Round(time.Millisecond))
	}
	var n, sum, all int
	measure("Liste", func() {
		rows, err := h.loadTimeList(e.ctx, filter(), 2000)
		e.must(err)
		n = len(rows)
	})
	measure("Summen", func() {
		var err error
		sum, _, err = h.timeSums(e.ctx, filter())
		e.must(err)
	})
	measure("Reiterzahlen", func() { all, _, _, _ = h.timeTabCounts(e.ctx, filter()) })
	t.Logf("sichtbar: Liste %d Zeilen, Summe %d min, Reiter Alle %d", n, sum, all)
	if os.Getenv("PDH_TIME_SPEED") == "explain" { // Abfrageplan der Liste wie loadTimeList
		f := filter()
		args := []any{f.from, f.to.AddDate(0, 0, 1)}
		where := f.listWhere(&args)
		edit := f.editExpr(&args)
		args = append(args, 2000)
		sel := strings.Replace(timeListSelect, "COALESCE(TRIM(a.number || ' ' || a.name), '')",
			"COALESCE(TRIM(a.number || ' ' || a.name), ''), "+edit, 1)
		rows, err := e.pool.Query(e.ctx, "EXPLAIN (ANALYZE, BUFFERS) "+sel+" WHERE "+strings.Join(where, " AND ")+
			" ORDER BY te.started_at DESC, te.id DESC LIMIT $"+strconv.Itoa(len(args)), args...)
		e.must(err)
		defer rows.Close()
		for rows.Next() {
			var l string
			e.must(rows.Scan(&l))
			t.Log(l)
		}
	}
}
