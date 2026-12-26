//go:build integration

package web

import (
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"pdh/internal/modules/maintenance"
	"pdh/internal/modules/tasks"
	"pdh/internal/modules/tickets"
)

// Eine deaktivierte Person, die schon zuständig ist, verhindert das Speichern nicht.
func TestDueDateTaskKeepsInactiveAssignee(t *testing.T) {
	e := newDueEnv(t)
	gone := e.user("Due", "Alt")
	task := e.task(time.Now().AddDate(0, 0, 40).Format(dayISO))
	e.exec(`INSERT INTO record_assignees (ref_type, ref_id, user_id, position) VALUES ('task', $1::uuid, $2::uuid, 1)`, task, gone.ID)
	e.exec(`UPDATE users SET active = false WHERE id = $1::uuid`, gone.ID)
	day := dueWorkday(t, e.pool, time.Now().AddDate(0, 0, 50)).Format(dayISO)
	w := e.call(e.boss, "/a/{id}", "PUT", "/a/"+task, dueJS, `{"title":"Neu","due_date":"`+day+`","assignees":["`+gone.ID+`"]}`,
		tasks.NewHandler(e.h.tasks).Update)
	if w.Code != http.StatusOK || e.due("tasks", task) != day {
		t.Errorf("%d %s", w.Code, w.Body.String())
	}
}

// Deaktivierte Hauptperson beim Anlegen: an einem freien Tag wird trotzdem gefragt.
func TestDueDateTicketInactiveAssignedToStillAsks(t *testing.T) {
	e := newDueEnv(t)
	gone := e.user("Due", "Weg2")
	e.exec(`UPDATE users SET active = false WHERE id = $1::uuid`, gone.ID)
	wantAsk(t, "Ticket anlegen", e.call(e.boss, "/t", "POST", "/t", dueJS,
		`{"title":"Due inaktiv","priority":"medium","assigned_to":"`+gone.ID+`","due_date":"`+dueSaturday+`T00:00:00Z"}`, tickets.NewHandler(e.h.tickets).Create))
}

// „Verlegt“ steht nur im Hinweis, wenn wirklich verschoben wurde.
func TestDueDateAwayNoticeWording(t *testing.T) {
	e := newDueEnv(t)
	boss, person := e.user("Due", "Leitung"), e.user("Due", "Lange")
	dept := e.dept("DueLang")
	e.exec(`UPDATE departments SET manager_id = $2::uuid WHERE id = $1::uuid`, dept, boss.ID)
	e.exec(`UPDATE users SET department_id = $2::uuid WHERE id = $1::uuid`, person.ID, dept)
	id := e.ticket(e.asset, dueFriday)
	e.exec(`UPDATE tickets SET assigned_to = $2::uuid WHERE id = $1::uuid`, id, person.ID)
	e.exec(`INSERT INTO due_shifts (ref_type, ref_id, planned_day, set_day, away) VALUES ('ticket', $1::uuid, $2::date, $2::date, true)
		ON CONFLICT (ref_type, ref_id) DO UPDATE SET planned_day = excluded.planned_day, set_day = excluded.set_day, away = true,
		away_notified_at = NULL, confirmed_at = NULL`, id, dueFriday)
	e.h.notifyDueAway(e.ctx)
	var body string
	if err := e.pool.QueryRow(e.ctx, `SELECT COALESCE(string_agg(m.body, ' | '), '') FROM chat_messages m
		JOIN chat_members c ON c.conversation_id = m.conversation_id WHERE c.user_id = $1::uuid`, boss.ID).Scan(&body); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(body, id) || strings.Contains(body, "verlegt") {
		t.Errorf("Hinweis: %q", body)
	}
}

// Die Filter der Wartungsaufträge rechnen mit dem Ortstag, nicht mit der Zone der Datenbanksitzung.
func TestDueDateMaintenanceDayInLocalZone(t *testing.T) {
	e := newDueEnv(t)
	cfg, err := pgxpool.ParseConfig(os.Getenv("PDH_TEST_DSN"))
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.RuntimeParams["timezone"] = "UTC"
	utc, err := pgxpool.NewWithConfig(e.ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(utc.Close)
	day := time.Date(2027, 3, 9, 0, 30, 0, 0, time.Local)
	mt := e.wartung(day.Format(dayISO))
	e.exec(`UPDATE maintenance_tasks SET due_date = $2 WHERE id = $1::uuid`, mt, day)
	until := day.AddDate(0, 0, -1)
	list, err := maintenance.NewRepository(utc).FindTasks(e.ctx, maintenance.TaskFilter{Open: true, DueUntil: &until})
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range list {
		if x.ID == mt {
			t.Errorf("am %s fällig, erscheint schon bis %s", day.Format(dayISO), until.Format(dayISO))
		}
	}
}
