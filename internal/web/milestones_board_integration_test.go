//go:build integration

// Meilensteine Paket 3 gegen die Datenbank: Freigabe und Folie für den Infobildschirm, Widget
// und Erinnerungen – jeweils nur für Personen, die das Projekt sehen dürfen.
package web

import (
	"context"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
)

func (f *projectFixture) board(uid, on string) {
	f.t.Helper()
	r := f.req(uid, "POST", "/", url.Values{"on": {on}})
	rc := chi.NewRouteContext()
	rc.URLParams.Add("id", f.project)
	r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rc))
	f.h.MilestoneBoardWeb(httptest.NewRecorder(), r)
}

func TestMilestonesSlideAndWidgetSight(t *testing.T) {
	f := newProjectFixture(t)
	viewer := slideViewer{UserID: f.clerk, Role: "ptest", Saver: true, DeptLimit: []string{f.deptA}}
	slide := terminalSlide{Kind: slideKindMilestones, ProjectID: f.project}
	load := func(v slideViewer) *msSlideData {
		t.Helper()
		d, err := f.h.milestonesSlide(f.ctx, v, slide)
		f.must(err)
		return d
	}
	released := func() int {
		return f.count(`SELECT count(*) FROM projects WHERE id = $1::uuid AND milestone_board`, f.project)
	}
	if load(viewer) != nil {
		t.Fatal("ohne Freigabe darf die Folie nichts zeigen")
	}
	f.board(f.clerk, "1") // darf nur ansehen
	if released() != 0 {
		t.Fatal("Freigabe ohne projects.edit")
	}
	f.board(f.boss, "1")
	if released() != 1 {
		t.Fatal("Freigabe wurde nicht gespeichert")
	}
	d := load(viewer)
	if d == nil || len(d.Items) != 1 || !strings.HasPrefix(d.Items[0].Name, "Fundament") || d.Items[0].Date == "" {
		t.Fatalf("Folie: %+v", d)
	}
	if load(slideViewer{UserID: f.clerk, Role: "ptest", Saver: true}) != nil {
		t.Error("Bildschirmschoner ohne Abteilungsgrenze zeigt Daten")
	}
	if load(slideViewer{UserID: f.outsider, Role: "ptest", Saver: true, DeptLimit: []string{f.deptA}}) != nil {
		t.Error("Folie ohne Projektrecht")
	}
	widget := func(uid string) int {
		t.Helper()
		v, err := loadListMilestones(f.h, f.req(uid, "GET", "/", nil).Context(), uid, WidgetInstance{}, nil)
		f.must(err)
		n := 0
		for _, it := range v.([]listItem) {
			if strings.Contains(it.URL, f.project) {
				n++
			}
		}
		return n
	}
	if widget(f.clerk) != 1 {
		t.Error("Widget zeigt den Meilenstein nicht")
	}
	if widget(f.outsider) != 0 {
		t.Error("Widget zeigt Meilensteine ohne Recht")
	}
}

func TestMilestonesReminders(t *testing.T) {
	f := newProjectFixture(t)
	y, m, d := time.Now().In(workLocation).Date()
	now := time.Date(y, m, d, 12, 0, 0, 0, workLocation)
	got := func(uid string) int {
		return f.count(`SELECT count(*) FROM chat_messages x JOIN chat_members c ON c.conversation_id = x.conversation_id
			WHERE c.user_id = $1::uuid AND x.body LIKE 'Meilenstein%' || $2 || '%'`, uid, f.project)
	}
	check := func(step string, clerk, boss int) {
		t.Helper()
		if a, b := got(f.clerk), got(f.boss); a != clerk || b != boss {
			t.Fatalf("%s: verantwortlich %d (erwartet %d), Projektleitung %d (erwartet %d)", step, a, clerk, b, boss)
		}
	}
	f.exec(`UPDATE projects SET milestone_lead_days = 14 WHERE id = $1::uuid`, f.project)
	f.exec(`UPDATE project_milestones SET responsible_id = $2::uuid WHERE id = $1::uuid`, f.ms, f.clerk)

	f.h.remindMilestones(f.ctx, time.Date(y, m, d, 3, 0, 0, 0, workLocation))
	check("nachts", 0, 0)
	f.h.remindMilestones(f.ctx, now)
	check("bald fällig", 1, 0)
	f.h.remindMilestones(f.ctx, now.Add(time.Hour))
	check("zweiter Lauf", 1, 0)
	f.exec(`UPDATE project_milestones SET planned_date = CURRENT_DATE - 2 WHERE id = $1::uuid`, f.ms)
	f.h.remindMilestones(f.ctx, now)
	check("überfällig", 2, 1)
	f.h.remindMilestones(f.ctx, now.Add(time.Hour))
	check("überfällig, gleicher Tag", 2, 1)
	f.h.remindMilestones(f.ctx, now.Add(8*24*time.Hour))
	check("eine Woche später", 3, 2)

	f.exec(`UPDATE project_milestones SET responsible_id = $2::uuid, notified_missed_at = NULL WHERE id = $1::uuid`, f.ms, f.outsider)
	f.h.remindMilestones(f.ctx, now)
	if n := got(f.outsider); n != 0 {
		t.Fatalf("Erinnerung ohne Sicht auf das Projekt: %d", n)
	}
}
