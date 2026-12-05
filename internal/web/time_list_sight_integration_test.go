//go:build integration

// Zeitbuchungen und Anlagen im Bau (Projektmodus B1, Aufgabe 3 Korrekturrunde 1): Liste, Summen,
// Reiter, vergessene Arbeit und Export zeigen fremde Buchungen an einer Anlage im Bau nur
// Mitgliedern; die buchende Person sieht ihre eigenen immer; Buchungen ohne Anlage bleiben.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run TestTimeListConstructionSight ./internal/web/
package web

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"

	"pdh/internal/core/infrastructure"
	"pdh/internal/core/users"
	"pdh/internal/modules/timetracking"
)

func TestTimeListConstructionSight(t *testing.T) {
	e := newATEnv(t)
	deptA := e.dept("TSA")
	role := "tstest" + e.sfx
	owner := e.user("tsow", role, false)
	e.exec(`UPDATE users SET department_id = $2::uuid WHERE id = $1::uuid`, owner, deptA)
	lead := e.user("tsle", role, false) // Teamleitung: Zeiten aller in A, kein Mitglied
	e.grant(lead, "timetracking.view_all", deptA, true)
	boss := e.user("tsbo", role, false) // Zeiten aller überall, kein Mitglied
	e.grant(boss, "timetracking.view_all", "", true)
	member := e.user("tsme", role, false) // Zeiten aller in A, Mitglied des Projekts
	e.grant(member, "timetracking.view_all", deptA, true)
	project := e.id(`INSERT INTO projects (name, created_by) VALUES ($1, $2::uuid) RETURNING id::text`, "TS P "+e.sfx, owner)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM project_members WHERE project_id = $1::uuid`, project)
		_, _ = e.pool.Exec(bg, `DELETE FROM projects WHERE id = $1::uuid`, project)
	})
	linie := e.infra("TS Linie ", deptA, "")
	presse := e.infra("TS Presse ", "", linie)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `UPDATE infrastructure SET construction_project_id = NULL, construction_since = NULL WHERE id = $1::uuid`, linie)
	})
	e.exec(`INSERT INTO project_members (project_id, user_id) VALUES ($1::uuid, $2::uuid)`, project, member)
	e.warm()
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM time_entries WHERE user_id = $1::uuid`, owner)
		_, _ = e.pool.Exec(bg, `DELETE FROM work_sessions WHERE user_id = $1::uuid`, owner)
	})
	mark := "TSX" + e.sfx
	entry := func(infra, ago string, running, pending bool) string {
		return e.id(`INSERT INTO time_entries (user_id, ref_type, ref_id, description, started_at, ended_at, duration_min, infrastructure_id, target_kind, pending)
			VALUES ($1::uuid, 'production', gen_random_uuid(), $6, NOW() - $3::interval,
			        CASE WHEN $4 THEN NULL ELSE NOW() - $3::interval + interval '30 minutes' END, CASE WHEN $4 THEN NULL ELSE 30 END,
			        NULLIF($2,'')::uuid, CASE WHEN $2 = '' THEN 'other' ELSE 'plant' END, $5) RETURNING id::text`, owner, infra, ago, running, pending, mark)
	}
	onPresse := entry(presse, "1 hour", false, false)
	free := entry("", "2 hours", false, false) // ohne Anlage: Person in A
	runP := entry(presse, "3 hours", true, false)
	pendP := entry(presse, "1 hour", false, true)
	e.exec(`INSERT INTO work_sessions (user_id, ref_type, ref_id, title, started_at, ended_at, forgotten, infrastructure_id)
		VALUES ($1::uuid, 'plant', gen_random_uuid(), $2, NOW() - interval '3 hours', NOW() - interval '3 hours', true, $3::uuid)`, owner, mark, presse)
	ours := map[string]bool{onPresse: true, free: true, runP: true, pendP: true}

	newH := func() *Handler {
		return &Handler{db: e.pool, rbac: e.rb, infra: infrastructure.NewService(infrastructure.NewRepository(e.pool)),
			time:  timetracking.NewService(timetracking.NewRepository(e.pool)),
			users: users.NewService(users.NewRepository(e.pool), "test", 1)}
	}
	h := newH()
	today := listToday()
	period := "von=" + today.AddDate(0, 0, -2).Format("2006-01-02") + "&bis=" + today.Format("2006-01-02") + "&person=" + owner
	type view struct {
		ids                                 string // Liste „Alle“
		sum, all, running, pending, forgott int
		forgotten, csv                      int
	}
	look := func(h *Handler, uid string) view {
		t.Helper()
		filter := func(query string) timeFilter {
			t.Helper()
			req := withUser(httptest.NewRequest(http.MethodGet, "/time?"+query, nil), &users.User{ID: uid, Role: users.Role(role)})
			f := timeFilterFrom(req.URL.Query(), h.infraTreeViews(e.ctx))
			if err := h.timeScope(req, &f); err != nil {
				t.Fatal(err)
			}
			return f
		}
		var v view
		rows, err := h.loadTimeList(e.ctx, filter(period), 2000)
		e.must(err)
		var ids []string
		for _, r := range rows {
			if ours[r.e.ID] {
				ids = append(ids, r.e.ID)
			}
		}
		sort.Strings(ids)
		v.ids = strings.Join(ids, ",")
		v.sum, _, err = h.timeSums(e.ctx, filter(period))
		e.must(err)
		v.all, v.running, v.pending, v.forgott = h.timeTabCounts(e.ctx, filter(period))
		fg, err := h.loadTimeForgotten(e.ctx, filter(period+"&tab=vergessen"), 50)
		e.must(err)
		v.forgotten = len(fg)
		rec := httptest.NewRecorder()
		h.TimeTracking(rec, withUser(httptest.NewRequest(http.MethodGet, "/time?export=csv&"+period, nil), &users.User{ID: uid, Role: users.Role(role)}))
		if rec.Code != http.StatusOK {
			t.Fatalf("Export %s: HTTP %d", uid, rec.Code)
		}
		for _, row := range csvRows(t, rec.Body.String()) {
			if strings.Contains(strings.Join(row, ";"), mark) {
				v.csv++
			}
		}
		return v
	}
	join := func(ids ...string) string { sort.Strings(ids); return strings.Join(ids, ",") }
	every := view{ids: join(onPresse, free, runP, pendP), sum: 60, all: 4, running: 1, pending: 1, forgott: 1, forgotten: 1, csv: 4}
	onlyFree := view{ids: join(free), sum: 30, all: 1, csv: 1}
	check := func(name string, got, want view) {
		t.Helper()
		if got != want {
			t.Errorf("%s:\n got %+v\nwant %+v", name, got, want)
		}
	}

	// ohne Anlage im Bau: wie bisher (Regression)
	check("Teamleitung vorher", look(h, lead), every)
	check("überall vorher", look(h, boss), every)
	check("Mitglied vorher", look(h, member), every)
	check("Person selbst vorher", look(h, owner), every)

	e.exec(`UPDATE infrastructure SET construction_project_id = $1::uuid, construction_since = NOW() WHERE id = $2::uuid`, project, linie)
	check("Teamleitung ohne Mitgliedschaft", look(h, lead), onlyFree)
	check("Zeiten aller überall ohne Mitgliedschaft", look(h, boss), onlyFree)
	check("Mitglied", look(h, member), every)
	check("Person selbst", look(h, owner), every)

	// Stand nicht ladbar: nur Buchungen ohne Anlage und die eigenen
	hb := newH()
	hb.construction = &constructionCache{load: func(context.Context) (*constructionSnapshot, error) { return nil, errors.New("kaputt") }}
	check("Ladefehler, Zeiten aller überall", look(hb, boss), onlyFree)
	check("Ladefehler, Person selbst", look(hb, owner), every)
}
