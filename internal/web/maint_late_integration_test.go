//go:build integration

package web

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"pdh/internal/modules/faults"
	"pdh/internal/modules/tasks"
	"pdh/internal/modules/tickets"
)

// Eine unterbrochene Wartung ist überfällig wie jede andere, wenn ihr Termin vorbei ist (Anwender 01.01.2027). „Warten“ ohne
// Unterbrechung und eine eingetragene Wiedervorlage bleiben wie bisher.
func TestPausedCountsOverdue(t *testing.T) {
	e := newPauseEnv(t)
	e.inRepoRoot()
	e.h.faults, e.h.tickets = faults.NewService(faults.NewRepository(e.pool), nil), tickets.NewService(tickets.NewRepository(e.pool))
	e.h.tasks = tasks.NewService(tasks.NewRepository(e.pool))
	e.exec(`UPDATE users SET ui_frame = 'new' WHERE id = $1::uuid`, e.max)
	e.exec(`UPDATE maintenance_tasks SET due_date = NOW() - interval '3 days', assigned_to = $2::uuid WHERE id = $1::uuid`, e.task, e.max)
	infra := e.id(`SELECT infrastructure_id::text FROM maintenance_tasks WHERE id = $1::uuid`, e.task)
	e.warm()

	type seen struct{ late, list, stat, widget, mine, board, plant, detail, source, plan, cal, tree bool }
	look := func() (s seen) {
		t.Helper()
		r := e.req("GET", "/maintenance", e.max, nil)
		ctx := r.Context()
		s.late = e.h.maintLate(ctx, []string{e.task})[e.task]
		for _, c := range e.h.workCards(r, workKinds["maintenance"], "r.id = '"+e.task+"'::uuid", "r.id", false) {
			s.list = c.Overdue && c.DueNow
		}
		can := func(string) bool { return true }
		v, err := loadStatMaintenance(e.h, ctx, e.max, WidgetInstance{}, can)
		e.must(err)
		s.stat = v.(statData).Alert
		v, err = loadListMaintenance(e.h, ctx, e.max, WidgetInstance{}, can)
		e.must(err)
		for _, it := range v.([]listItem) {
			if it.FeedID == e.task {
				s.widget = it.BadgeClass == "b-red"
			}
		}
		v, err = loadListMine(e.h, ctx, e.max, WidgetInstance{}, can)
		e.must(err)
		for _, it := range v.([]listItem) {
			if it.FeedID == e.task {
				s.mine = it.BadgeClass == "b-red"
			}
		}
		b := e.req("GET", "/data", e.max, nil)
		b.RemoteAddr = boardInside
		var d GlobalDashboardData
		e.must(json.Unmarshal(e.serve("/data", e.h.GlobalDashboardData, b).Body.Bytes(), &d))
		for _, it := range d.Items {
			if it.ID == e.task {
				s.board = it.Late
			}
		}
		for _, g := range d.GanttItems {
			if g.ID == e.task && g.Waiting == s.board {
				t.Error("Leitstand: Liste und Zeitstrahl uneins")
			}
		}
		s.plant = e.h.watchStatsFor(ctx, []string{infra}, e.h.constructionSight(r))[infra].MaintOverdue > 0
		w := e.serve("/maintenance/tasks/{id}", e.h.MaintenanceTaskDetail, e.req("GET", "/maintenance/tasks/"+e.task, e.max, nil))
		s.detail = strings.Contains(w.Body.String(), `<span class="md-red">`)
		src := plantSources["maintenance"]
		s.source = e.count(`SELECT COUNT(*) FROM `+src.table+` `+src.alias+` WHERE id = $1::uuid AND `+
			strings.NewReplacer("{heute}", sqlDayStart(0), "{unterbrochen}", sqlMaintLate(src.alias)).Replace(src.open), e.task) == 1
		// Kalender, Planer, Protokoll: Tag und „wartet“
		day := e.id(`SELECT CASE WHEN `+sqlDueCounts("maintenance", "t")+` THEN to_char(`+sqlPlanDayOf("maintenance", "t", "t.due_date")+`, 'YYYY-MM-DD') ELSE 'wartet' END FROM maintenance_tasks t WHERE id = $1::uuid`, e.task)
		s.plan = day < listToday().Format("2006-01-02")
		v, err = loadMyCalendar(e.h, ctx, e.max, WidgetInstance{}, can)
		e.must(err)
		s.cal = strings.Contains(fmt.Sprintf("%+v", v), "überfällig seit")
		for _, c := range e.h.workCards(r, workKinds["maintenance"], "r.id = '"+e.task+"'::uuid", "r.id", false) {
			s.tree = strings.Contains(workLeafLine2("de", c), "überfällig seit")
		}
		// dieselbe Regel in der Statistik (Migration 800)
		if n := e.count(`SELECT COUNT(*) FROM stat.maintenance_terms s JOIN infrastructure i ON i.name = s.asset_name WHERE i.id = $1::uuid AND s.is_overdue`, infra); (n > 0) != s.list {
			t.Errorf("Statistik: %d überfällig, Liste %v", n, s.list)
		}
		// eine Regel: SQL und Anzeige
		if paused := len(e.h.maintPaused(ctx, []string{e.task})) > 0; s.late && !paused {
			t.Error("maintLate ohne Unterbrechung")
		}
		return s
	}
	all := seen{true, true, true, true, true, true, true, true, true, true, true, true}

	// „Warten“ ohne Unterbrechung: nicht überfällig
	e.exec(`UPDATE maintenance_tasks SET status = 'pending' WHERE id = $1::uuid`, e.task)
	if s := look(); s != (seen{}) {
		t.Errorf("wartet: %+v", s)
	}
	e.exec(`UPDATE maintenance_tasks SET status = 'open' WHERE id = $1::uuid`, e.task)
	e.step(e.max, 0)
	if code, out := e.pause(e.max, map[string]any{"minutes": 5}); code != 200 {
		t.Fatalf("%d %v", code, out)
	}
	if s := look(); s != all {
		t.Errorf("unterbrochen: %+v", s)
	}
	// Termin in der Zukunft
	e.exec(`UPDATE maintenance_tasks SET due_date = NOW() + interval '3 days' WHERE id = $1::uuid`, e.task)
	if s := look(); !s.late || s.list || s.stat || s.widget || s.mine || s.plant || s.detail || s.source || s.plan || s.cal || s.tree {
		t.Errorf("Termin erst in drei Tagen: %+v", s)
	}
	// eingetragene Wiedervorlage
	e.exec(`UPDATE maintenance_tasks SET due_date = NOW() - interval '3 days', wait_until = $2::date WHERE id = $1::uuid`, e.task, time.Now().AddDate(0, 0, 5))
	if s := look(); s != (seen{}) {
		t.Errorf("mit Wiedervorlage: %+v", s)
	}
	// Tag der Wiedervorlage: „Wiedervorlage fällig“, noch nicht überfällig
	e.exec(`UPDATE maintenance_tasks SET wait_until = `+sqlLocalToday()+` WHERE id = $1::uuid`, e.task)
	if s := look(); s != (seen{}) {
		t.Errorf("Wiedervorlage heute: %+v", s)
	}
	// Wiedervorlage vorbei: überfällig wie ohne
	e.exec(`UPDATE maintenance_tasks SET wait_until = `+sqlLocalToday()+` - 1 WHERE id = $1::uuid`, e.task)
	if s := look(); s != all {
		t.Errorf("Wiedervorlage vorbei: %+v", s)
	}
	// Wiedervorlage vorbei, Termin noch nicht
	e.exec(`UPDATE maintenance_tasks SET due_date = NOW() + interval '3 days' WHERE id = $1::uuid`, e.task)
	if s := look(); s != (seen{}) {
		t.Errorf("Wiedervorlage vorbei, Termin in drei Tagen: %+v", s)
	}
}
