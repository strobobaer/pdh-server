//go:build integration

// Fälligkeiten nur an Arbeitstagen (Migration 495): Rückfrage auf den Handwegen, Liste und Widget.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run DueDate ./internal/web/
package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/duedate"
	"pdh/internal/core/users"
	"pdh/internal/modules/maintenance"
	"pdh/internal/modules/tasks"
	"pdh/internal/modules/tickets"
	"pdh/pkg/middleware"
)

const (
	dueSaturday = "2027-03-06"
	dueFriday   = "2027-03-05"
)

type dueEnv struct {
	*histEnv
	own, foreign, asset string
	boss                *users.User
}

func newDueEnv(t *testing.T) *dueEnv {
	e := &dueEnv{histEnv: newHistEnv(t)}
	e.h.tickets = tickets.NewService(tickets.NewRepository(e.pool))
	e.h.tasks = tasks.NewService(tasks.NewRepository(e.pool))
	e.h.maint = maintenance.NewService(maintenance.NewRepository(e.pool))
	e.own, e.foreign = e.dept("DueOwn"), e.dept("Duefremd")
	e.asset = e.infra("Due-Anlage ", "", e.own)
	e.boss = e.user("Due", "Chef")
	e.boss.Role = users.Role("admin")
	e.exec(`UPDATE users SET role = 'admin' WHERE id = $1::uuid`, e.boss.ID)
	if err := e.rb.Warm(e.ctx); err != nil {
		t.Fatal(err)
	}
	return e
}

// call ruft einen Handler wie über den Router auf.
func (e *dueEnv) call(u *users.User, pattern, method, path, contentType, body string, h http.HandlerFunc, header ...string) *httptest.ResponseRecorder {
	r := chi.NewRouter()
	r.Method(method, pattern, h)
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", contentType)
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	ctx := context.WithValue(req.Context(), "user", u)
	ctx = context.WithValue(ctx, middleware.UserIDKey, u.ID)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req.WithContext(ctx))
	return w
}

func (e *dueEnv) due(table, id string) string {
	e.t.Helper()
	var t time.Time
	if err := e.pool.QueryRow(e.ctx, `SELECT due_date FROM `+table+` WHERE id = $1::uuid`, id).Scan(&t); err != nil {
		e.t.Fatal(err)
	}
	return duedate.Day(t).Format(dayISO)
}

func (e *dueEnv) ticket(infra, day string) string {
	return e.row("tickets", `INSERT INTO tickets (title, description, infrastructure_id, status, priority, created_by, due_date)
		VALUES ('Due-Ticket', '', NULLIF($1, '')::uuid, 'open', 'medium', $2::uuid, ($3::date + time '12:00')) RETURNING id::text`, infra, e.boss.ID, day)
}

func (e *dueEnv) task(day string) string {
	return e.row("tasks", `INSERT INTO tasks (title, description, priority, status, created_by, due_date, infrastructure_id)
		VALUES ('Due-Aufgabe', '', 'medium', 'open', $1::uuid, $2::date, $3::uuid) RETURNING id::text`, e.boss.ID, day, e.asset)
}

func (e *dueEnv) wartung(day string) string {
	return e.row("maintenance_tasks", `INSERT INTO maintenance_tasks (title, description, type, infrastructure_id, priority, status, created_by, due_date)
		VALUES ('Due-Wartung', '', 'preventive', $1::uuid, 'medium', 'open', $2::uuid, ($3::date + time '12:00')) RETURNING id::text`, e.asset, e.boss.ID, day)
}

func wantAsk(t *testing.T, what string, w *httptest.ResponseRecorder) {
	t.Helper()
	if w.Code != http.StatusConflict || w.Header().Get(duedate.HeaderAsk) == "" {
		t.Errorf("%s: keine Rückfrage (%d %s)", what, w.Code, w.Body.String())
	}
}

func TestDueDateHandWays(t *testing.T) {
	e := newDueEnv(t)
	const js, form = "application/json", "application/x-www-form-urlencoded"
	th := tickets.NewHandler(e.h.tickets)
	kh := tasks.NewHandler(e.h.tasks)
	mh := maintenance.NewHandler(e.h.maint)
	early := time.Now().AddDate(0, 0, 40).Format(dayISO)

	// Ticket: Fälligkeit ändern
	id := e.ticket(e.asset, early)
	path := "/t/" + id
	old := e.due("tickets", id)
	w := e.call(e.boss, "/t/{id}", "POST", path, js, `{"due_date":"`+dueSaturday+`"}`, th.UpdateDueDate)
	wantAsk(t, "Ticket ändern", w)
	if got := e.due("tickets", id); got != old {
		t.Errorf("Rückfrage hat gespeichert: %s", got)
	}
	e.call(e.boss, "/t/{id}", "POST", path, js, `{"due_date":"`+dueSaturday+`"}`, th.UpdateDueDate, duedate.HeaderAnswer, "use="+dueFriday)
	if got := e.due("tickets", id); got != dueFriday {
		t.Errorf("Vorschlag nehmen: %s", got)
	}
	e.call(e.boss, "/t/{id}", "POST", path, js, `{"due_date":"`+dueSaturday+`"}`, th.UpdateDueDate, duedate.HeaderAnswer, "keep")
	duedate.Apply(e.ctx, e.pool, duedate.Ticket, id, false)
	if got := e.due("tickets", id); got != dueSaturday {
		t.Errorf("bestätigter Termin: %s", got)
	}

	// Anlegen
	w = e.call(e.boss, "/t", "POST", "/t", js, `{"title":"Neu","priority":"medium","due_date":"`+dueSaturday+`T00:00:00Z"}`, th.Create)
	wantAsk(t, "Ticket anlegen", w)
	w = e.call(e.boss, "/a", "POST", "/a", js, `{"title":"Due neu","priority":"medium","due_date":"`+dueSaturday+`"}`, kh.Create)
	wantAsk(t, "Aufgabe anlegen", w)
	w = e.call(e.boss, "/m", "POST", "/m", js, `{"title":"Due neu","type":"preventive","infrastructure_id":"`+e.asset+`","due_date":"`+dueSaturday+`"}`, mh.CreateTask)
	wantAsk(t, "Wartung anlegen", w)

	// Aufgabe und Wartung ändern
	task, mt := e.task(early), e.wartung(early)
	wantAsk(t, "Aufgabe ändern", e.call(e.boss, "/a/{id}", "PUT", "/a/"+task, js, `{"due_date":"`+dueSaturday+`"}`, kh.Update))
	wantAsk(t, "Wartung Schnittstelle", e.call(e.boss, "/m/{id}", "POST", "/m/"+mt, js, `{"due_date":"`+dueSaturday+`"}`, mh.UpdateDueDate))
	values := url.Values{"title": {"Due-Wartung"}, "infrastructure_id": {e.asset}, "priority": {"medium"}, "due_date": {dueSaturday}}
	wantAsk(t, "Wartung Formular", e.call(e.boss, "/m/{id}", "POST", "/m/"+mt, form, values.Encode(), e.h.MaintenanceTaskEditWeb))
	wantAsk(t, "Planer", e.call(e.boss, "/p/{id}", "POST", "/p/"+mt, form, "due_date="+dueSaturday, e.h.PlannerMaintSaveWeb))

	// Kalender
	for kind, rec := range map[string]string{"ticket": e.ticket(e.asset, early), "task": task, "maintenance": mt} {
		body := `{"kind":"` + kind + `","id":"` + rec + `","to_date":"` + dueSaturday + `"}`
		wantAsk(t, "Kalender "+kind, e.call(e.boss, "/c", "POST", "/c", js, body, e.h.CalendarMoveWeb))
	}
	fault := e.row("faults", `INSERT INTO faults (title, description, severity, status, created_by, infrastructure_id, due_date)
		VALUES ('Due-Störung', '', 'medium', 'detected', $1::uuid, $2::uuid, ($3::date + time '12:00')) RETURNING id::text`, e.boss.ID, e.asset, early)
	w = e.call(e.boss, "/c", "POST", "/c", js, `{"kind":"fault","id":"`+fault+`","to_date":"`+dueSaturday+`"}`, e.h.CalendarMoveWeb)
	if w.Code != http.StatusOK || e.due("faults", fault) != dueSaturday {
		t.Errorf("Störung im Kalender: %d %s", w.Code, w.Body.String())
	}

	// KI-Zugang
	r := httptest.NewRequest("POST", "/mcp", nil)
	r = r.WithContext(context.WithValue(r.Context(), "user", e.boss))
	for _, kind := range []string{"ticket", "task"} {
		raw, _ := json.Marshal(map[string]any{"type": kind, "title": "Due KI", "due_date": dueSaturday})
		if _, err := e.h.mcpWorkCreate(r, raw); err == nil || !strings.Contains(err.Error(), "confirm_due") {
			t.Errorf("KI anlegen %s: %v", kind, err)
		}
	}
}

func TestDueDateListAndWidgetSight(t *testing.T) {
	e := newDueEnv(t)
	far := e.infra("Due-Fremd ", "", e.foreign)
	mine, other := e.ticket(e.asset, dueFriday), e.ticket(far, dueFriday)
	for _, id := range []string{mine, other} {
		e.exec(`INSERT INTO due_shifts (ref_type, ref_id, planned_day, set_day, reason) VALUES ('ticket', $1::uuid, $2::date, $3::date, 'weekend')
			ON CONFLICT (ref_type, ref_id) DO UPDATE SET planned_day = excluded.planned_day, set_day = excluded.set_day, protected = false, confirmed_at = NULL`,
			id, dueSaturday, dueFriday)
	}
	seer := e.user("Due", "Seher")
	e.grant(seer, "due.view", e.own)
	e.grant(seer, "tickets.view", e.own)

	rows := func(u *users.User) map[string]dueRow {
		t.Helper()
		req := httptest.NewRequest("GET", "/faelligkeiten", nil)
		req = req.WithContext(context.WithValue(req.Context(), "user", u))
		l, err := e.h.dueShiftLists(req, "", "")
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]dueRow{}
		for _, row := range append(l.Shifted, l.Ask...) {
			out[row.ID] = row
		}
		return out
	}
	got := rows(seer)
	if _, ok := got[mine]; !ok {
		t.Fatalf("eigener Vorgang fehlt: %v", got)
	}
	if _, ok := got[other]; ok {
		t.Error("fremde Abteilung sichtbar")
	}
	if got[mine].CanEdit {
		t.Error("ohne Bearbeiten-Recht änderbar")
	}
	if n := len(rows(e.user("Due", "Ohne"))); n != 0 {
		t.Errorf("ohne Recht: %d Einträge", n)
	}
	w := e.call(seer, "/tickets/{id}/due-shift/{action}", "POST", "/tickets/"+mine+"/due-shift/reset", "application/x-www-form-urlencoded", "set="+dueFriday+"&planned="+dueSaturday, e.h.dueShiftAction(duedate.Ticket))
	if w.Code != http.StatusForbidden || e.due("tickets", mine) != dueFriday {
		t.Errorf("Zurücksetzen ohne Recht: %d", w.Code)
	}
	w = e.call(e.boss, "/tickets/{id}/due-shift/{action}", "POST", "/tickets/"+mine+"/due-shift/reset", "application/x-www-form-urlencoded", "set="+dueFriday+"&planned="+dueSaturday, e.h.dueShiftAction(duedate.Ticket))
	if w.Code != http.StatusSeeOther || e.due("tickets", mine) != dueSaturday {
		t.Errorf("Zurücksetzen: %d %s", w.Code, w.Body.String())
	}
	duedate.Apply(e.ctx, e.pool, duedate.Ticket, mine, false)
	if e.due("tickets", mine) != dueSaturday {
		t.Error("zurückgesetzter Termin wurde wieder verlegt")
	}
	if _, ok := rows(e.boss)[mine]; ok {
		t.Error("bestätigter Termin steht noch in der Liste")
	}

	// Seite zeichnet
	req := httptest.NewRequest("GET", "/faelligkeiten", nil)
	req = req.WithContext(context.WithValue(req.Context(), "user", e.boss))
	page := httptest.NewRecorder()
	t.Chdir("../..") // die Seitenvorlage wird beim Zeichnen gelesen
	e.h.DueShiftsWeb(page, req)
	if page.Code != http.StatusOK || !strings.Contains(page.Body.String(), "Verlegte Termine") || !strings.Contains(page.Body.String(), other) {
		t.Errorf("Seite: %d %.600s", page.Code, page.Body.String())
	}
}

// dueWorkday: day oder der nächste Arbeitstag danach – für Tests, die ohne Rückfrage speichern wollen.
func dueWorkday(t *testing.T, q duedate.Querier, day time.Time) time.Time {
	t.Helper()
	for i := 0; i < 20; i++ {
		fe, err := duedate.Check(context.Background(), q, day, nil, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		if fe == nil {
			break
		}
		day = day.AddDate(0, 0, 1)
	}
	return day
}
