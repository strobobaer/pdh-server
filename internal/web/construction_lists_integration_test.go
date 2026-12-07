//go:build integration

// Prüfpflichten, Kalender, Planer und Startseite ohne Anlagen im Bau (Projektmodus B1, Aufgabe 7):
// Ein Nicht-Mitglied mit Rechten überall findet Prüfpflicht, Wartungsauftrag, Ticket, Aufgabe und
// Wartungstermin an einer Unteranlage im Bau nirgends – weder Titel noch Anlagenname noch als Zahl;
// ein Mitglied sieht alles.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration ./internal/web -run TestConstructionLists
package web

import (
	"context"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"pdh/internal/core/users"
	"pdh/internal/modules/maintenance"
)

func TestConstructionLists(t *testing.T) {
	e := newB5Env(t)
	perms := []string{"infrastructure.view", "maintenance.view", "tickets.view", "faults.view", "tasks.view"}
	outsider := e.user("cl-out", "viewer", false)
	member := e.user("cl-mem", "viewer", false)
	for _, uid := range []string{outsider, member} {
		for _, p := range perms {
			e.grant(uid, p, "", true) // Rechte überall
		}
	}
	e.warm()
	e.member(member)

	mark := "CL" + e.sfx // Kennzeichen aller Titel dieses Laufs
	ob := e.id(`INSERT INTO infra_obligations (infrastructure_id, kind, title, status, next_due, remind_days)
		VALUES ($1::uuid, 'inspection', $2, '', CURRENT_DATE, 30) RETURNING id::text`, e.presse, "Prüfpflicht "+mark)
	mt := e.id(`INSERT INTO maintenance_tasks (title, infrastructure_id, priority, status, due_date, created_by)
		VALUES ($1, $2::uuid, 'low', 'open', date_trunc('day', now()) + interval '12 hours', $3::uuid) RETURNING id::text`, "Wartung "+mark, e.presse, e.creator)
	tk := e.id(`INSERT INTO tickets (title, description, priority, status, created_by, infrastructure_id, due_date)
		VALUES ($1, '', 'medium', 'open', $2::uuid, $3::uuid, date_trunc('day', now()) + interval '12 hours') RETURNING id::text`, "Ticket "+mark, e.creator, e.presse)
	ta := e.id(`INSERT INTO tasks (title, status, infrastructure_id, created_by, due_date)
		VALUES ($1, 'open', $2::uuid, $3::uuid, date_trunc('day', now()) + interval '12 hours') RETURNING id::text`, "Aufgabe "+mark, e.presse, e.creator)
	plan := e.id(`INSERT INTO maintenance_plans (name, infrastructure_id, created_by) VALUES ($1, $2::uuid, $3::uuid) RETURNING id::text`, "Plan "+mark, e.presse, e.creator)
	e.exec(`INSERT INTO maintenance_visits (plan_id, calc_day, day, state) VALUES ($1::uuid, CURRENT_DATE, CURRENT_DATE, 'planned')`, plan)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM infra_obligations WHERE id = $1::uuid`, ob)
		_, _ = e.pool.Exec(bg, `DELETE FROM record_history WHERE ref_id = ANY($1::text[])`, []string{mt, tk, ta, plan, e.presse})
		_, _ = e.pool.Exec(bg, `DELETE FROM maintenance_tasks WHERE id = $1::uuid`, mt)
		_, _ = e.pool.Exec(bg, `DELETE FROM tickets WHERE id = $1::uuid`, tk)
		_, _ = e.pool.Exec(bg, `DELETE FROM tasks WHERE id = $1::uuid`, ta)
		_, _ = e.pool.Exec(bg, `DELETE FROM maintenance_visits WHERE plan_id = $1::uuid`, plan)
		_, _ = e.pool.Exec(bg, `DELETE FROM maintenance_plans WHERE id = $1::uuid`, plan)
	})
	// alles der Person zuweisen, die gerade schaut („Mein Kalender“, „Meine Aufgaben“, Personenzeilen)
	assign := func(uid string) {
		e.exec(`UPDATE infra_obligations SET responsible_to = $1::uuid WHERE id = $2::uuid`, uid, ob)
		e.exec(`UPDATE maintenance_tasks SET assigned_to = $1::uuid WHERE id = $2::uuid`, uid, mt)
		e.exec(`UPDATE tickets SET assigned_to = $1::uuid WHERE id = $2::uuid`, uid, tk)
		e.exec(`DELETE FROM task_assignees WHERE task_id = $1::uuid`, ta)
		e.exec(`INSERT INTO task_assignees (task_id, user_id) VALUES ($1::uuid, $2::uuid)`, ta, uid)
		e.exec(`UPDATE maintenance_visits SET assigned_to = $1::uuid WHERE plan_id = $2::uuid`, uid, plan)
	}

	h := &Handler{db: e.pool, rbac: e.rb, users: users.NewService(users.NewRepository(e.pool), "test-secret", 1),
		maint: maintenance.NewService(maintenance.NewRepository(e.pool)), jwtSecret: "test-geheim"}
	pressName := "B5 Presse " + e.sfx

	// Texte einer Fläche (Titel und Hinweise), in denen das Kennzeichen oder der Name der Presse vorkommen kann
	type surface struct {
		name  string
		texts func(u *users.User) []string
		want  []string // Titel, die ein Mitglied sieht
	}
	ctxOf := func(u *users.User) context.Context { return context.WithValue(context.Background(), "user", u) }
	surfaces := []surface{
		{"Überblick „fällig“", func(u *users.User) []string {
			var out []string
			for _, o := range h.dueObligationsFor(withUser(httptest.NewRequest("GET", "/infrastructure", nil), u)) {
				out = append(out, o.Title, o.InfraName)
			}
			return out
		}, []string{"Prüfpflicht"}},
		{"Kalender", func(u *users.User) []string {
			q := "/calendar?show=obligation&show=maintenance&show=ticket&show=task&show=maintenance_planned&busy=0"
			d := h.buildCalendar(withUser(httptest.NewRequest("GET", q, nil), u), nil)
			var out []string
			for _, row := range d.Rows {
				for _, c := range row.Cells {
					for _, it := range c.Items {
						out = append(out, it.Title, it.Tip)
					}
				}
			}
			return out
		}, []string{"Prüfpflicht", "Wartung", "Ticket", "Aufgabe", "Plan"}},
		{"Planer", func(u *users.User) []string {
			d := h.maintTab(withUser(httptest.NewRequest("GET", "/planner?tab=maintenance", nil), u))
			var out []string
			add := func(it maintItem) { out = append(out, it.Title, it.Infra) }
			for _, it := range d.Overdue {
				add(it)
			}
			for _, wk := range d.Weeks {
				for _, day := range wk {
					for _, it := range day.Items {
						add(it)
					}
				}
			}
			return out
		}, []string{"Prüfpflicht", "Wartung", "Plan"}},
		{"Mein Kalender", func(u *users.User) []string {
			v, err := loadMyCalendar(h, ctxOf(u), u.ID, WidgetInstance{}, func(string) bool { return true })
			e.must(err)
			var out []string
			for _, day := range v.([]calWidgetDay) {
				for _, it := range day.Items {
					out = append(out, it.Title, it.Tip)
				}
			}
			return out
		}, []string{"Prüfpflicht", "Wartung", "Ticket", "Aufgabe", "Plan"}},
		{"Liste „Wartung“", func(u *users.User) []string {
			v, err := loadListMaintenance(h, ctxOf(u), u.ID, WidgetInstance{}, func(string) bool { return true })
			e.must(err)
			var out []string
			for _, it := range v.([]listItem) {
				out = append(out, it.Title, it.Sub)
			}
			return out
		}, []string{"Wartung"}},
	}
	// Zähler „Meine Aufgaben“ (nur eigene) und „Wartung fällig“ (alle fälligen, Vergleich mit dem Mitglied)
	myTasks := func(u *users.User) int {
		v, err := loadStatMyTasks(h, ctxOf(u), u.ID, WidgetInstance{}, nil)
		e.must(err)
		n, _ := strconv.Atoi(v.(statData).Value)
		return n
	}
	dueMaint := func(u *users.User) int {
		v, err := loadStatMaintenance(h, ctxOf(u), u.ID, WidgetInstance{}, nil)
		e.must(err)
		n, _ := strconv.Atoi(v.(statData).Value)
		return n
	}

	check := func(phase string, u *users.User, sees bool) {
		t.Helper()
		assign(u.ID)
		for _, s := range surfaces {
			texts := s.texts(u)
			all := strings.Join(texts, "\n")
			for _, w := range s.want {
				got := strings.Contains(all, w+" "+mark)
				if got != sees {
					t.Errorf("%s, %s: „%s“ sichtbar = %v, erwartet %v", phase, s.name, w, got, sees)
				}
			}
			if !sees && strings.Contains(all, pressName) {
				t.Errorf("%s, %s: nennt die Presse", phase, s.name)
			}
		}
		want := 0
		if sees {
			want = 1
		}
		if n := myTasks(u); n != want {
			t.Errorf("%s: Zähler „Meine Aufgaben“ = %d, erwartet %d", phase, n, want)
		}
	}

	out := &users.User{ID: outsider, Role: "viewer"}
	mem := &users.User{ID: member, Role: "viewer"}
	// vor dem Projektmodus sehen beide alles
	check("vorher, Nicht-Mitglied", out, true)
	check("vorher, Mitglied", mem, true)

	e.build()
	check("im Bau, Nicht-Mitglied", out, false)
	check("im Bau, Mitglied", mem, true)

	// „Wartung fällig“ zählt den Auftrag an der Presse nur für das Mitglied (alle übrigen Aufträge
	// zählen für beide gleich – beide haben Rechte überall)
	if a, b := dueMaint(mem), dueMaint(out); a-b < 1 {
		t.Errorf("Zähler „Wartung fällig“: Mitglied %d, Nicht-Mitglied %d – der Auftrag im Bau zählt für das Nicht-Mitglied mit", a, b)
	}
}
