//go:build integration

// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration ./internal/core/duedate/
package duedate

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"pdh/pkg/database"
)

type env struct {
	t    *testing.T
	ctx  context.Context
	db   *pgxpool.Pool
	user string
}

func newEnv(t *testing.T) *env {
	dsn := os.Getenv("PDH_TEST_DSN")
	if dsn == "" {
		t.Skip("PDH_TEST_DSN nicht gesetzt")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if err := database.RunMigrations(ctx, pool, "../../../migrations"); err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, ctx: ctx, db: pool}
	e.user = e.newUser()
	// die Datenbank teilen sich andere Pakete (z. B. die Statistik-Zählungen): angelegte Vorgänge wieder entfernen
	t.Cleanup(func() {
		for _, table := range []string{"faults", "tickets", "tasks", "maintenance_tasks"} {
			if _, err := pool.Exec(ctx, `DELETE FROM `+table+` WHERE created_by = $1`, e.user); err != nil {
				t.Errorf("aufräumen %s: %v", table, err)
			}
		}
	})
	return e
}

var seq int

func (e *env) val(sql string, args ...any) string {
	e.t.Helper()
	var v string
	if err := e.db.QueryRow(e.ctx, sql, args...).Scan(&v); err != nil {
		e.t.Fatalf("%v: %s", err, sql)
	}
	return v
}

func (e *env) exec(sql string, args ...any) {
	e.t.Helper()
	if _, err := e.db.Exec(e.ctx, sql, args...); err != nil {
		e.t.Fatalf("%v: %s", err, sql)
	}
}

func (e *env) newUser() string {
	seq++
	n := fmt.Sprintf("due%d_%d", time.Now().UnixNano(), seq)
	return e.val(`INSERT INTO users (email, username, password_hash, first_name, last_name, role)
		VALUES ($1 || '@x.invalid', $1, '!', 'D', $1, 'technician') RETURNING id::text`, n)
}

// future: der n-te Montag ab übernächster Woche (ohne Feiertage in der Nähe nicht garantiert – die Tests
// vergleichen deshalb gegen den Kalender).
func (e *env) workday(weeks int, wd time.Weekday) time.Time {
	day := Day(time.Now()).AddDate(0, 0, 7*weeks)
	for day.Weekday() != wd {
		day = day.AddDate(0, 0, 1)
	}
	return day
}

func (e *env) resolve(day time.Time, people []string) time.Time {
	e.t.Helper()
	r, err := Resolve(e.ctx, e.db, day, people, time.Now())
	if err != nil {
		e.t.Fatal(err)
	}
	return r.Day
}

func (e *env) ticket(due time.Time, people ...string) string {
	var first any
	if len(people) > 0 {
		first = people[0]
	}
	id := e.val(`INSERT INTO tickets (title, priority, status, created_by, due_date, assigned_to)
		VALUES ('Due', 'medium', 'open', $1, $2, $3) RETURNING id::text`, e.user, OnDay(time.Date(2000, 1, 1, 15, 30, 0, 0, time.Local), due), first)
	for i, p := range people {
		e.exec(`INSERT INTO record_assignees (ref_type, ref_id, user_id, position) VALUES ('ticket', $1, $2, $3)
			ON CONFLICT DO NOTHING`, id, p, i+1)
	}
	return id
}

func (e *env) due(table, id string) string {
	col := `to_char(due_date, 'YYYY-MM-DD')`
	return e.val(`SELECT `+col+` FROM `+table+` WHERE id = $1`, id)
}

func (e *env) reconcile(refType, id string) Change {
	e.t.Helper()
	ch, err := Reconcile(e.ctx, e.db, refType, id, Options{})
	if err != nil {
		e.t.Fatal(err)
	}
	return ch
}

func (e *env) absent(user string, from, to time.Time) string {
	id := e.val(`INSERT INTO absences (user_id, type, status, start_date, end_date, days)
		VALUES ($1, 'vacation', 'approved', $2::date, $3::date, 1) RETURNING id::text`, user, from.Format(iso), to.Format(iso))
	// die Datenbank teilen sich andere Pakete (z. B. die Terminal-Folie „Abwesend“): nichts liegen lassen
	e.t.Cleanup(func() { _, _ = e.db.Exec(context.Background(), `DELETE FROM absences WHERE id = $1`, id) })
	return id
}

func eq(t *testing.T, what, got string, want time.Time) {
	t.Helper()
	if got != want.Format(iso) {
		t.Errorf("%s: %s, erwartet %s", what, got, want.Format(iso))
	}
}

func TestTicketShiftAbsenceAndBack(t *testing.T) {
	e := newEnv(t)
	sat := e.workday(3, time.Saturday)
	id := e.ticket(sat)
	e.reconcile(Ticket, id)
	eq(t, "Samstag", e.due("tickets", id), e.resolve(sat, nil))
	var at time.Time
	if err := e.db.QueryRow(e.ctx, `SELECT due_date FROM tickets WHERE id = $1`, id).Scan(&at); err != nil || at.Local().Format("15:04") != "15:30" {
		t.Errorf("Uhrzeit %s %v", at, err)
	}
	if n := e.val(`SELECT count(*)::text FROM record_change_queue WHERE record_id = $1 AND kind = 'update'`, id); n != "0" {
		t.Errorf("Änderungshinweise: %s", n)
	}
	if n := e.val(`SELECT count(*)::text FROM record_history WHERE ref_id = $1 AND field_name = 'due_date'`, id); n != "1" {
		t.Errorf("Verlauf: %s", n)
	}
	if ch := e.reconcile(Ticket, id); ch.Changed {
		t.Error("zweiter Lauf ändert")
	}

	// Urlaub vorverlegt, Storno bringt zurück
	u := e.newUser()
	tue := e.workday(4, time.Tuesday)
	id = e.ticket(tue, u)
	e.reconcile(Ticket, id)
	abs := e.absent(u, tue, tue)
	e.reconcile(Ticket, id)
	eq(t, "Urlaub", e.due("tickets", id), e.resolve(tue, []string{u}))
	e.exec(`UPDATE absences SET status = 'rejected' WHERE id = $1`, abs)
	e.reconcile(Ticket, id)
	eq(t, "Storno", e.due("tickets", id), e.resolve(tue, []string{u}))

	// Zuständigenwechsel bringt zurück; mehrere Zuständige: nur wenn alle fehlen
	e.exec(`UPDATE absences SET status = 'approved' WHERE id = $1`, abs)
	e.reconcile(Ticket, id)
	other := e.newUser()
	e.exec(`INSERT INTO record_assignees (ref_type, ref_id, user_id, position) VALUES ('ticket', $1, $2, 2)`, id, other)
	e.reconcile(Ticket, id)
	eq(t, "zweite Person da", e.due("tickets", id), e.resolve(tue, nil))
}

func TestExemptions(t *testing.T) {
	e := newEnv(t)
	sat := e.workday(3, time.Saturday)
	shifted := e.resolve(sat, nil)

	// Ticket „Anlage steht“: nicht verschieben; gesetzt nach dem Verschieben geht zurück, weg gilt wieder die Regel
	id := e.ticket(sat)
	e.exec(`UPDATE tickets SET plant_stopped = true WHERE id = $1`, id)
	e.reconcile(Ticket, id)
	eq(t, "Anlage steht", e.due("tickets", id), sat)
	e.exec(`UPDATE tickets SET plant_stopped = false WHERE id = $1`, id)
	e.reconcile(Ticket, id)
	eq(t, "läuft wieder", e.due("tickets", id), shifted)
	e.exec(`UPDATE tickets SET plant_stopped = true WHERE id = $1`, id)
	e.reconcile(Ticket, id)
	eq(t, "steht: zurück", e.due("tickets", id), sat)

	// Aufgabe und Wartung mit geplantem Stillstand
	infra := e.val(`SELECT COALESCE((SELECT id::text FROM infrastructure LIMIT 1), '')`)
	if infra == "" {
		infra = e.val(`INSERT INTO infrastructure (name, type) VALUES ('Due-Anlage', 'plant') RETURNING id::text`)
	}
	task := e.val(`INSERT INTO tasks (title, priority, created_by, due_date, stop_from, stop_to)
		VALUES ('Due', 'medium', $1, $2::date, $2::date + time '08:00', $2::date + time '12:00') RETURNING id::text`, e.user, sat.Format(iso))
	mt := e.val(`INSERT INTO maintenance_tasks (title, type, infrastructure_id, priority, status, due_date, created_by, stop_from, stop_to)
		VALUES ('Due', 'preventive', $3, 'medium', 'open', $2::date::timestamptz, $1, $2::date + time '08:00', $2::date + time '12:00') RETURNING id::text`,
		e.user, sat.Format(iso), infra)
	e.reconcile(Task, task)
	e.reconcile(Maintenance, mt)
	eq(t, "Aufgabe im Stillstand", e.due("tasks", task), sat)
	eq(t, "Wartung im Stillstand", e.due("maintenance_tasks", mt), sat)
	e.exec(`UPDATE tasks SET stop_from = NULL, stop_to = NULL WHERE id = $1`, task)
	e.exec(`UPDATE maintenance_tasks SET stop_from = NULL, stop_to = NULL WHERE id = $1`, mt)
	e.reconcile(Task, task)
	e.reconcile(Maintenance, mt)
	eq(t, "Aufgabe ohne Stillstand", e.due("tasks", task), shifted)
	eq(t, "Wartung ohne Stillstand", e.due("maintenance_tasks", mt), shifted)
	// laufender Stillstand zum Vorgang
	e.exec(`INSERT INTO downtimes (infrastructure_id, started_at, origin, planned_kind, planned_id)
		VALUES ($1, now(), 'manual', 'task', $2)`, infra, task)
	e.reconcile(Task, task)
	eq(t, "laufender Stillstand", e.due("tasks", task), sat)
	e.exec(`UPDATE downtimes SET ended_at = now() + interval '1 second' WHERE planned_id = $1`, task)
	e.reconcile(Task, task)
	eq(t, "Stillstand beendet", e.due("tasks", task), shifted)

	// Störung: nie
	f := e.val(`INSERT INTO faults (title, severity, status, created_by, detected_at, due_date)
		VALUES ('Due', 'medium', 'detected', $1, now(), $2::date + time '10:00') RETURNING id::text`, e.user, sat.Format(iso))
	if ch := e.reconcile("fault", f); ch.Changed {
		t.Error("Störung verschoben")
	}
	res, err := Hand(e.ctx, e.db, HandInput{RefType: "fault", ID: f, Day: sat.AddDate(0, 0, 1)}, Answer{})
	if err != nil || res.Confirmed {
		t.Errorf("Störung fragt: %v", err)
	}
}

func TestHandAndImport(t *testing.T) {
	e := newEnv(t)
	sat := e.workday(5, time.Saturday)
	id := e.ticket(e.workday(5, time.Wednesday))
	in := HandInput{RefType: Ticket, ID: id, Day: sat}
	_, err := Hand(e.ctx, e.db, in, Answer{})
	var fe *FreeDayError
	if fe, _ = err.(*FreeDayError); fe == nil {
		t.Fatalf("keine Rückfrage: %v", err)
	}
	res, err := Hand(e.ctx, e.db, in, Answer{Use: fe.Suggest.Format(iso)})
	if err != nil || !res.Day.Equal(fe.Suggest) || res.Confirmed {
		t.Fatalf("Vorschlag: %+v %v", res, err)
	}
	res, err = Hand(e.ctx, e.db, in, Answer{Keep: true})
	if err != nil || !res.Confirmed {
		t.Fatalf("trotzdem: %+v %v", res, err)
	}
	e.exec(`UPDATE tickets SET due_date = $2::date + time '12:00' WHERE id = $1`, id, sat.Format(iso))
	if err := Remember(e.ctx, e.db, Ticket, id, res, e.user); err != nil {
		t.Fatal(err)
	}
	e.reconcile(Ticket, id)
	eq(t, "bestätigt bleibt", e.due("tickets", id), sat)
	if res, err = Hand(e.ctx, e.db, in, Answer{}); err != nil || res.Changed {
		t.Errorf("unveränderter Tag fragt: %v", err)
	}

	// Umstellung: erkannter Handtermin bleibt und steht in „Bitte bestätigen“
	hand := e.ticket(sat)
	e.exec(`INSERT INTO record_history (ref_type, ref_id, action, field_name, created_by, message)
		VALUES ('ticket', $1, 'update', 'due_date', $2, 'Fälligkeit im Kalender verschoben')`, hand, e.user)
	if _, err := Reconcile(e.ctx, e.db, Ticket, hand, Options{Initial: true}); err != nil {
		t.Fatal(err)
	}
	eq(t, "Handtermin", e.due("tickets", hand), sat)
	if e.val(`SELECT confirm_open::text FROM due_shifts WHERE ref_id = $1`, hand) != "true" {
		t.Error("nicht zum Bestätigen")
	}

	// Import aus dem Abgleich: unberührt
	imp := e.ticket(sat)
	conn := e.val(`INSERT INTO import_export_connections (direction, kind, name) VALUES ('import', 'mssql', 'due-' || pdh_uuid_v7()) RETURNING id::text`)
	profile := e.val(`INSERT INTO sync_profiles (name, connection_id, target_type, source_schema, source_table, key_columns)
		VALUES ('due-' || pdh_uuid_v7(), $1, 'ticket', 'dbo', 'M', ARRAY['Id']) RETURNING id::text`, conn)
	e.exec(`INSERT INTO sync_links (profile_id, foreign_key, ref_type, ref_id) VALUES ($1, $2::text, 'ticket', $2::uuid)`, profile, imp)
	e.reconcile(Ticket, imp)
	eq(t, "Import unberührt", e.due("tickets", imp), sat)
}

func TestRunIsRepeatable(t *testing.T) {
	e := newEnv(t)
	e.exec(`DELETE FROM app_settings WHERE key IN ('duedate.initial_done', 'duedate.last_full')`)
	sat := e.workday(6, time.Saturday)
	id := e.ticket(sat)
	past := e.ticket(Day(time.Now()).AddDate(0, 0, -7))
	if _, ran, err := Run(e.ctx, e.db, time.Now(), 0); err != nil || !ran {
		t.Fatal(ran, err)
	}
	eq(t, "Lauf", e.due("tickets", id), e.resolve(sat, nil))
	eq(t, "überfällig unberührt", e.due("tickets", past), Day(time.Now()).AddDate(0, 0, -7))
	if n, _, err := Run(e.ctx, e.db, time.Now(), 0); err != nil || n != 0 {
		t.Fatal("zweiter Lauf", n, err)
	}
}
