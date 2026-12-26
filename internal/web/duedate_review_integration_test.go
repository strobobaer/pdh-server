//go:build integration

// Befunde der Prüfung von Paket 1 (Fälligkeiten): je Punkt ein Test über die Handler.
package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"pdh/internal/core/duedate"
	"pdh/internal/core/users"
	"pdh/internal/modules/maintenance"
	"pdh/internal/modules/tasks"
	"pdh/internal/modules/tickets"
)

const (
	dueJS   = "application/json"
	dueForm = "application/x-www-form-urlencoded"
)

// failMarker: der Merker dieses Datensatzes lässt sich nicht schreiben.
func (e *dueEnv) failMarker(id string) {
	e.exec(`CREATE TABLE IF NOT EXISTS zz_due_fail (id uuid)`)
	e.exec(`CREATE OR REPLACE FUNCTION zz_due_fail() RETURNS trigger AS $$
		BEGIN
			IF EXISTS (SELECT 1 FROM zz_due_fail z WHERE z.id = NEW.ref_id) THEN RAISE EXCEPTION 'merker gesperrt'; END IF;
			RETURN NEW;
		END $$ LANGUAGE plpgsql`)
	e.exec(`DROP TRIGGER IF EXISTS zz_due_fail ON due_shifts`)
	e.exec(`CREATE TRIGGER zz_due_fail BEFORE INSERT OR UPDATE ON due_shifts FOR EACH ROW EXECUTE FUNCTION zz_due_fail()`)
	e.exec(`INSERT INTO zz_due_fail VALUES ($1::uuid)`, id)
	e.t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DROP TRIGGER IF EXISTS zz_due_fail ON due_shifts`)
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM zz_due_fail`)
	})
}

// Punkt 2: Datum und Merker gemeinsam – scheitert der Merker, bleibt das Datum, und der Aufrufer erfährt es.
func TestDueDateMarkerAtomic(t *testing.T) {
	e := newDueEnv(t)
	early := dueWorkday(t, e.pool, time.Now().AddDate(0, 0, 40)).Format(dayISO)
	keep := []string{duedate.HeaderAnswer, "keep"}
	check := func(what, table, id string, w *httptest.ResponseRecorder) {
		t.Helper()
		if got := e.due(table, id); got != early {
			t.Errorf("%s: Datum trotz fehlendem Merker geändert: %s", what, got)
		}
		if w.Code == http.StatusOK && !strings.Contains(w.Body.String(), "Fehler") {
			t.Errorf("%s: Erfolg gemeldet: %s", what, w.Body.String())
		}
	}
	body := `{"due_date":"` + dueSaturday + `"}`
	id := e.ticket(e.asset, early)
	e.failMarker(id)
	check("Ticket", "tickets", id, e.call(e.boss, "/t/{id}", "POST", "/t/"+id, dueJS, body, tickets.NewHandler(e.h.tickets).UpdateDueDate, keep...))
	check("Kalender", "tickets", id, e.call(e.boss, "/c", "POST", "/c", dueJS, `{"kind":"ticket","id":"`+id+`","to_date":"`+dueSaturday+`"}`, e.h.CalendarMoveWeb, keep...))
	task := e.task(early)
	e.failMarker(task)
	check("Aufgabe", "tasks", task, e.call(e.boss, "/a/{id}", "PUT", "/a/"+task, dueJS, body, tasks.NewHandler(e.h.tasks).Update, keep...))
	mt := e.wartung(early)
	e.failMarker(mt)
	check("Wartung", "maintenance_tasks", mt, e.call(e.boss, "/m/{id}", "POST", "/m/"+mt, dueJS, body, maintenance.NewHandler(e.h.maint).UpdateDueDate, keep...))
	check("Planer", "maintenance_tasks", mt, e.call(e.boss, "/p/{id}", "POST", "/p/"+mt, dueForm, "due_date="+dueSaturday, e.h.PlannerMaintSaveWeb, keep...))
}

// Punkt 3: Zurücksetzen/Bestätigen mit altem Stand überschreibt keine neue Handeingabe.
func TestDueDateStaleShiftAction(t *testing.T) {
	e := newDueEnv(t)
	id := e.ticket(e.asset, dueFriday)
	e.exec(`INSERT INTO due_shifts (ref_type, ref_id, planned_day, set_day, reason) VALUES ('ticket', $1::uuid, $2::date, $3::date, 'weekend')
		ON CONFLICT (ref_type, ref_id) DO UPDATE SET planned_day = excluded.planned_day, set_day = excluded.set_day, confirmed_at = NULL`,
		id, dueSaturday, dueFriday)
	for _, action := range []string{"reset", "confirm"} {
		// angezeigt war ein anderer Tag als inzwischen gesetzt
		w := e.call(e.boss, "/tickets/{id}/due-shift/{action}", "POST", "/tickets/"+id+"/due-shift/"+action, dueForm, "set=2027-03-04&planned="+dueSaturday,
			e.h.dueShiftAction(duedate.Ticket))
		if w.Code != http.StatusSeeOther || !strings.Contains(w.Header().Get("Location"), "stale=1") {
			t.Errorf("%s: %d %s", action, w.Code, w.Header().Get("Location"))
		}
		if e.due("tickets", id) != dueFriday {
			t.Errorf("%s hat überschrieben: %s", action, e.due("tickets", id))
		}
	}
	var confirmed bool
	if err := e.pool.QueryRow(e.ctx, `SELECT confirmed_at IS NOT NULL FROM due_shifts WHERE ref_id = $1::uuid`, id).Scan(&confirmed); err != nil || confirmed {
		t.Errorf("trotz altem Stand bestätigt: %v", err)
	}
}

// Punkt 4: Die Bestätigung am Plan gilt schon für den ersten Auftrag; scheitert eine Änderung, bleibt der alte Merker.
func TestDueDatePlanMarker(t *testing.T) {
	e := newDueEnv(t)
	mh := maintenance.NewHandler(e.h.maint)
	sat := time.Now().AddDate(0, 0, 1)
	for sat.Weekday() != time.Saturday {
		sat = sat.AddDate(0, 0, 1)
	}
	day := sat.Format(dayISO)
	in := `{"name":"Due-Plan` + e.sfx + `","type":"preventive","infrastructure_id":"` + e.asset + `","interval_unit":"month","interval_count":1,` +
		`"schedule_mode":"fixed","priority":"medium","lead_workdays":30,"next_due_at":"` + day + `"}`
	w := e.call(e.boss, "/plans", "POST", "/plans?confirm_due=1", dueJS, in, mh.CreatePlan)
	if w.Code != http.StatusCreated {
		t.Fatalf("Plan: %d %s", w.Code, w.Body.String())
	}
	var plan, task string
	if err := e.pool.QueryRow(e.ctx, `SELECT id::text FROM maintenance_plans WHERE name = $1`, "Due-Plan"+e.sfx).Scan(&plan); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM maintenance_tasks WHERE plan_id = $1::uuid`, plan)
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM maintenance_plans WHERE id = $1::uuid`, plan)
	})
	if err := e.pool.QueryRow(e.ctx, `SELECT id::text FROM maintenance_tasks WHERE plan_id = $1::uuid`, plan).Scan(&task); err != nil {
		t.Fatal(err)
	}
	if got := e.due("maintenance_tasks", task); got != day {
		t.Errorf("erster Auftrag still verlegt: %s statt %s", got, day)
	}
	e.failMarker(plan)
	other := sat.AddDate(0, 0, 7).Format(dayISO)
	upd := strings.Replace(in, day, other, 1)
	w = e.call(e.boss, "/plans/{id}", "PUT", "/plans/"+plan, dueJS, strings.Replace(upd, "{", `{"confirm_due":true,`, 1), mh.UpdatePlan)
	var next, set string
	if err := e.pool.QueryRow(e.ctx, `SELECT pdh_local_day(next_due_at)::text, (SELECT set_day::text FROM due_shifts WHERE ref_id = p.id)
		FROM maintenance_plans p WHERE id = $1::uuid`, plan).Scan(&next, &set); err != nil {
		t.Fatal(err)
	}
	if w.Code == http.StatusOK || next != day || set != day {
		t.Errorf("Änderung ohne Merker: %d next=%s merker=%s", w.Code, next, set)
	}
}

// Punkt 5: Datum und Person zusammen geändert – gefragt wird für die neue Person.
func TestDueDatePlannerVisitNewPerson(t *testing.T) {
	f := newCVFx(t)
	pa := f.mk("PN", f.infraA, time.Now().AddDate(0, 1, 0), &f.person, nil, nil)
	v := f.visits(pa)[1]
	to := dueWorkday(t, f.pool, v.Day.AddDate(0, 0, 2))
	other := f.user("vf_pvn", f.role("vf_pvnr", nil))
	f.exec(`INSERT INTO absences (user_id, type, status, start_date, end_date, days) VALUES ($1::uuid, 'vacation', 'approved', $2::date, $2::date, 1)`,
		other, to.Format(dayISO))
	form := url.Values{"due_date": {to.Format(dayISO)}, "assigned_to": {other}, "month": {"2027-01"}}
	r := httptest.NewRequest(http.MethodPost, "/planner/maintenance-visits/"+v.ID, strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", dueForm)
	r = r.WithContext(context.WithValue(r.Context(), "user", &users.User{ID: f.editA, Role: users.Role(f.roleEditA)}))
	r = withChiParam(r, "id", v.ID)
	w := httptest.NewRecorder()
	f.h.PlannerVisitSaveWeb(w, r)
	wantAsk(t, "neue Person abwesend", w)
}

// Punkt 6: Bearbeiten zählt als Sicht; due.view ist nur das Seitenrecht.
func TestDueDateListSightByEditRight(t *testing.T) {
	e := newDueEnv(t)
	id := e.ticket(e.asset, dueFriday)
	e.exec(`INSERT INTO due_shifts (ref_type, ref_id, planned_day, set_day, reason) VALUES ('ticket', $1::uuid, $2::date, $3::date, 'weekend')
		ON CONFLICT (ref_type, ref_id) DO UPDATE SET planned_day = excluded.planned_day, set_day = excluded.set_day, confirmed_at = NULL`,
		id, dueSaturday, dueFriday)
	editor := e.user("Due", "Bearbeiter")
	e.grant(editor, "due.view", e.foreign) // Seitenrecht, Abteilung ohne Belang
	e.grant(editor, "tickets.edit", e.own)
	req := httptest.NewRequest("GET", "/faelligkeiten", nil)
	req = req.WithContext(context.WithValue(req.Context(), "user", editor))
	l, err := e.h.dueShiftLists(req, "ticket", id)
	if err != nil || len(l.Shifted) != 1 || !l.Shifted[0].CanEdit || l.ShiftedTotal != 1 {
		t.Errorf("Liste: %+v %v", l, err)
	}
}

// Punkt 7: erst filtern, dann kappen; die Zahl stimmt.
func TestDueDateListCapAndCount(t *testing.T) {
	e := newDueEnv(t)
	dept := e.dept("DueKapp")
	asset := e.infra("Due-Kappung ", "", dept)
	mk := func(n int, due, set, planned string) {
		e.exec(`WITH t AS (INSERT INTO tickets (title, description, infrastructure_id, status, priority, created_by, due_date)
			SELECT 'Due-Kappe', '', $1::uuid, 'open', 'medium', $2::uuid, ($3::date + time '12:00') FROM generate_series(1, $4) RETURNING id)
			INSERT INTO due_shifts (ref_type, ref_id, planned_day, set_day) SELECT 'ticket', id, $6::date, $5::date FROM t
			ON CONFLICT (ref_type, ref_id) DO UPDATE SET planned_day = excluded.planned_day, set_day = excluded.set_day, confirmed_at = NULL, protected = false`,
			asset, e.boss.ID, due, n, set, planned)
	}
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM due_shifts WHERE ref_id IN (SELECT id FROM tickets WHERE infrastructure_id = $1::uuid)`, asset)
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM tickets WHERE infrastructure_id = $1::uuid`, asset)
	})
	seer := e.user("Due", "Kapp")
	e.grant(seer, "due.view", dept)
	e.grant(seer, "tickets.view", dept)
	list := func() dueLists {
		req := httptest.NewRequest("GET", "/faelligkeiten", nil)
		req = req.WithContext(context.WithValue(req.Context(), "user", seer))
		l, err := e.h.dueShiftLists(req, "ticket", "")
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	base := list()                                    // abteilungslose Reste anderer Tests sind mit sichtbar
	mk(500, "2027-03-02", "2027-03-01", "2027-03-06") // überholt: Datum passt nicht zum Merker, liegt früher
	mk(1, dueFriday, dueFriday, dueSaturday)
	if l := list(); len(l.Shifted) != len(base.Shifted)+1 || l.ShiftedTotal != base.ShiftedTotal+1 {
		t.Errorf("überholte verdrängen gültige: %d/%d", len(l.Shifted), l.ShiftedTotal)
	}
	mk(504, dueFriday, dueFriday, dueSaturday)
	if l := list(); len(l.Shifted)+len(l.Ask) != dueListLimit || l.ShiftedTotal != base.ShiftedTotal+505 {
		t.Errorf("Kappung: %d/%d", len(l.Shifted), l.ShiftedTotal)
	}
}

// Punkt 9: Migration 495 gibt die Seite auch für Bearbeiten-Recht, über Abteilungen hinweg und für Einzelrechte.
func TestDueViewMigrationGrants(t *testing.T) {
	e := newDueEnv(t)
	sql, err := os.ReadFile("../../migrations/495_due_dates_workdays.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	a, b := e.dept("DueM-A"), e.dept("DueM-B")
	role := func(name string, perms map[string]string) string {
		key := name + e.sfx
		id := e.row("roles", `INSERT INTO roles (key, label) VALUES ($1, $1) RETURNING id::text`, key)
		for p, d := range perms {
			e.exec(`INSERT INTO role_permissions (role_id, permission_id, department_id) SELECT $1::uuid, id, NULLIF($3, '')::uuid FROM permissions WHERE key = $2`, id, p, d)
		}
		return id
	}
	mixed := role("duem_mix", map[string]string{"tickets.view": a, "tasks.edit": b})
	global := role("duem_all", map[string]string{"tickets.view": a, "maintenance.complete": ""})
	editor := role("duem_edit", map[string]string{"maintenance.edit": b})
	u := e.user("Due", "Einzel")
	e.grant(u, "tickets.resolve", a)
	e.exec(string(sql))
	dept := func(table, col, id string) string {
		t.Helper()
		var v string
		if err := e.pool.QueryRow(e.ctx, `SELECT COALESCE(x.department_id::text, 'ohne') FROM `+table+` x
			JOIN permissions p ON p.id = x.permission_id AND p.key = 'due.view' WHERE x.`+col+` = $1::uuid`, id).Scan(&v); err != nil {
			return "fehlt"
		}
		return v
	}
	for what, c := range map[string][2]string{
		"zwei Abteilungen": {dept("role_permissions", "role_id", mixed), "ohne"},
		"ohne Abteilung":   {dept("role_permissions", "role_id", global), "ohne"},
		"nur Bearbeiten":   {dept("role_permissions", "role_id", editor), b},
		"Einzelrecht":      {dept("user_permissions", "user_id", u.ID), a},
	} {
		if c[0] != c[1] {
			t.Errorf("%s: %s, erwartet %s", what, c[0], c[1])
		}
	}
}

// Punkt 10: Verschieben von Hand rechnet in Ortszeit, auch wenn die Datenbanksitzung eine andere Zone hat.
func TestDueDateMoveForeignSessionZone(t *testing.T) {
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
	from := dueWorkday(t, e.pool, time.Now().AddDate(0, 0, 40))
	to := dueWorkday(t, e.pool, from.AddDate(0, 0, 1))
	id := e.ticket(e.asset, from.Format(dayISO))
	e.exec(`UPDATE tickets SET due_date = $2 WHERE id = $1::uuid`, id, time.Date(from.Year(), from.Month(), from.Day(), 0, 30, 0, 0, time.Local))
	e.h.db = utc
	w := e.call(e.boss, "/c", "POST", "/c", dueJS, `{"kind":"ticket","id":"`+id+`","to_date":"`+to.Format(dayISO)+`"}`, e.h.CalendarMoveWeb)
	if w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	var at time.Time
	if err := e.pool.QueryRow(e.ctx, `SELECT due_date FROM tickets WHERE id = $1::uuid`, id).Scan(&at); err != nil {
		t.Fatal(err)
	}
	if got, want := at.Local().Format(dayISO+" 15:04"), to.Format(dayISO)+" 00:30"; got != want {
		t.Errorf("Termin %s, erwartet %s", got, want)
	}
}

// Punkt 14: erst die Zuständigen prüfen, dann den Kalender.
func TestDueDateCreateNoAbsenceProbe(t *testing.T) {
	e := newDueEnv(t)
	gone := e.user("Due", "Weg")
	day := dueWorkday(t, e.pool, time.Now().AddDate(0, 0, 30)).Format(dayISO)
	e.exec(`UPDATE users SET active = false WHERE id = $1::uuid`, gone.ID)
	e.exec(`INSERT INTO absences (user_id, type, status, start_date, end_date, days) VALUES ($1::uuid, 'vacation', 'approved', $2::date, $2::date, 1)`, gone.ID, day)
	for what, w := range map[string]*httptest.ResponseRecorder{
		"Ticket": e.call(e.boss, "/t", "POST", "/t", dueJS, `{"title":"Probe","priority":"medium","assignees":["`+gone.ID+`"],"due_date":"`+day+`T00:00:00Z"}`,
			tickets.NewHandler(e.h.tickets).Create),
		"Aufgabe": e.call(e.boss, "/a", "POST", "/a", dueJS, `{"title":"Probe","priority":"medium","assignees":["`+gone.ID+`"],"due_date":"`+day+`"}`,
			tasks.NewHandler(e.h.tasks).Create),
	} {
		if w.Code != http.StatusBadRequest || w.Header().Get(duedate.HeaderAsk) != "" {
			t.Errorf("%s: %d %s", what, w.Code, w.Body.String())
		}
	}
}
