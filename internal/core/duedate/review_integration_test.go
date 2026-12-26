//go:build integration

// Befunde der Prüfung von Paket 1: je Punkt ein Test.
package duedate

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func (e *env) reconcileAt(refType, id string, now time.Time, initial bool) Change {
	e.t.Helper()
	ch, err := Reconcile(e.ctx, e.db, refType, id, Options{Now: now, Initial: initial})
	if err != nil {
		e.t.Fatal(err)
	}
	return ch
}

// Punkt 1: ein vorwärts verlegter Termin fällt nie auf den vergangenen gerechneten Tag zurück.
func TestForwardShiftNeverFallsBack(t *testing.T) {
	e := newEnv(t)
	u := e.newUser()
	sat := e.workday(8, time.Saturday)
	fri, sun, mon, tue := sat.AddDate(0, 0, -1), sat.AddDate(0, 0, 1), sat.AddDate(0, 0, 2), sat.AddDate(0, 0, 3)
	abs := e.absent(u, fri, fri)
	id := e.ticket(sat, u)
	e.reconcileAt(Ticket, id, fri, false) // davor geht nichts: nach vorn
	moved := e.due("tickets", id)
	if moved < mon.Format(iso) {
		t.Fatalf("nicht vorwärts verlegt: %s", moved)
	}
	for _, now := range []time.Time{sat, sun, mon} {
		e.reconcileAt(Ticket, id, now, false)
		if got := e.due("tickets", id); got != moved {
			t.Fatalf("am %s: %s, erwartet %s", now.Format(iso), got, moved)
		}
	}
	// Grund nach dem gerechneten Tag weggefallen: der gesetzte Tag bleibt
	e.exec(`UPDATE absences SET status = 'rejected' WHERE id = $1`, abs)
	e.reconcileAt(Ticket, id, sun, false)
	if got := e.due("tickets", id); got != moved {
		t.Errorf("Storno nach dem gerechneten Tag: %s", got)
	}
	// der gesetzte Tag geht nicht mehr: ab heute vorwärts
	if moved == mon.Format(iso) {
		e.absent(u, mon, mon)
		e.reconcileAt(Ticket, id, sun, false)
		if got := e.due("tickets", id); got < tue.Format(iso) {
			t.Errorf("neue Abwesenheit: %s", got)
		}
	}
}

// Punkt 8: ein Pool mit einer Verbindung genügt; ein dauerhaft fehlerhafter Vorgang hält nichts offen.
func TestRunSmallPoolAndFailingRecord(t *testing.T) {
	e := newEnv(t)
	cfg, err := pgxpool.ParseConfig(os.Getenv("PDH_TEST_DSN"))
	if err != nil {
		t.Fatal(err)
	}
	cfg.MaxConns = 1
	one, err := pgxpool.NewWithConfig(e.ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer one.Close()
	e.exec(`CREATE OR REPLACE FUNCTION zz_due_boom() RETURNS trigger AS $$ BEGIN RAISE EXCEPTION 'boom'; END $$ LANGUAGE plpgsql`)
	sat := e.workday(9, time.Saturday)
	bad, good := e.ticket(sat), e.ticket(sat)
	e.exec(`CREATE TRIGGER zz_due_boom BEFORE UPDATE OF due_date ON tickets FOR EACH ROW WHEN (OLD.id = '` + bad + `') EXECUTE FUNCTION zz_due_boom()`)
	t.Cleanup(func() {
		_, _ = e.db.Exec(context.Background(), `DROP TRIGGER IF EXISTS zz_due_boom ON tickets`)
		_, _ = e.db.Exec(context.Background(), `DELETE FROM tickets WHERE id = $1`, bad)
	})
	e.exec(`DELETE FROM app_settings WHERE key IN ('duedate.initial_done', 'duedate.last_full')`)
	ctx, cancel := context.WithTimeout(e.ctx, 2*time.Minute)
	defer cancel()
	_, _, err = Run(ctx, one, time.Now(), 0)
	if ctx.Err() != nil {
		t.Fatal("Lauf blockiert bei einer Verbindung")
	}
	if err == nil || !strings.Contains(err.Error(), bad) {
		t.Fatalf("Fehler erwartet: %v", err)
	}
	eq(t, "der andere läuft", e.due("tickets", good), e.resolve(sat, nil))
	if v := e.val(`SELECT count(*)::text FROM app_settings WHERE key = 'duedate.initial_done'`); v != "1" {
		t.Error("Erstlauf bleibt offen")
	}
	if v := e.val(`SELECT count(*)::text FROM due_dirty WHERE ref_id = $1 AND initial AND at > now() + interval '5 minutes'`, bad); v != "1" {
		t.Errorf("fehlerhafter Vorgang nicht mit Abstand vorgemerkt: %s", v)
	}
	// nächste Minute: nichts Volles, der Fehlerhafte wartet
	e.exec(`DELETE FROM due_dirty WHERE ref_id IS DISTINCT FROM $1::uuid`, bad)
	if n, _, err := Run(ctx, one, time.Now(), 0); err != nil || n != 0 {
		t.Errorf("sofort erneut bearbeitet: %d %v", n, err)
	}
}

// Punkt 10: der Tag richtet sich nach der Ortszeit, nicht nach der Zone der Datenbanksitzung.
func TestDayInLocalZone(t *testing.T) {
	e := newEnv(t)
	cfg, err := pgxpool.ParseConfig(os.Getenv("PDH_TEST_DSN"))
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.RuntimeParams["timezone"] = "UTC"
	utc, err := pgxpool.NewWithConfig(e.ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer utc.Close()
	sun := e.workday(10, time.Sunday)
	id := e.ticket(sun)
	e.exec(`UPDATE tickets SET due_date = $2 WHERE id = $1`, id, time.Date(sun.Year(), sun.Month(), sun.Day(), 0, 30, 0, 0, time.Local))
	if _, err := Reconcile(e.ctx, utc, Ticket, id, Options{}); err != nil {
		t.Fatal(err)
	}
	var at time.Time
	if err := e.db.QueryRow(e.ctx, `SELECT due_date FROM tickets WHERE id = $1`, id).Scan(&at); err != nil {
		t.Fatal(err)
	}
	if got, want := at.Local().Format(iso+" 15:04"), e.resolve(sun, nil).Format(iso)+" 00:30"; got != want {
		t.Errorf("Termin %s, erwartet %s", got, want)
	}
}

// Punkt 12: lange weg und Termin heute – Rückfrage und Hinweis zum Umverteilen.
func TestLongAwayToday(t *testing.T) {
	e := newEnv(t)
	u := e.newUser()
	day := e.workday(1, time.Tuesday)
	e.absent(u, day, day.AddDate(0, 0, 40))
	fe, err := Check(e.ctx, e.db, day, []string{u}, day)
	if err != nil || fe == nil {
		t.Fatalf("keine Rückfrage: %v %v", fe, err)
	}
	id := e.ticket(day, u)
	e.reconcileAt(Ticket, id, day, false)
	eq(t, "bleibt heute", e.due("tickets", id), day)
	if v := e.val(`SELECT count(*)::text FROM due_shifts WHERE ref_id = $1 AND away`, id); v != "1" {
		t.Error("kein Vermerk zum Umverteilen")
	}
}

// Punkt 13: nur die letzte Änderung der Fälligkeit zählt, und nur wenn sie von einer Person stammt.
func TestHandInHistoryLastEntry(t *testing.T) {
	e := newEnv(t)
	sat := e.workday(11, time.Saturday)
	id := e.ticket(sat)
	e.exec(`INSERT INTO record_history (ref_type, ref_id, action, field_name, created_by, message, created_at)
		VALUES ('ticket', $1, 'update', 'due_date', $2, 'von Hand', now() - interval '2 days')`, id, e.user)
	e.exec(`INSERT INTO record_history (ref_type, ref_id, action, field_name, message)
		VALUES ('ticket', $1, 'update', 'due_date', 'vom System')`, id)
	e.reconcileAt(Ticket, id, time.Now(), true)
	eq(t, "zuletzt System: verlegen", e.due("tickets", id), e.resolve(sat, nil))
}

// Punkt 10: auch der gemerkte Rhythmus-Tag (planned_for) eines Wartungsauftrags ist der Ortstag.
func TestPlannedForInLocalZone(t *testing.T) {
	e := newEnv(t)
	cfg, err := pgxpool.ParseConfig(os.Getenv("PDH_TEST_DSN"))
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.RuntimeParams["timezone"] = "UTC"
	utc, err := pgxpool.NewWithConfig(e.ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer utc.Close()
	sun := e.workday(13, time.Sunday)
	infra := e.val(`INSERT INTO infrastructure (name, type) VALUES ('Due-Anlage 10', 'plant') RETURNING id::text`)
	plan := e.val(`INSERT INTO maintenance_plans (name, infrastructure_id, created_by) VALUES ('Due-Plan 10', $1, $2) RETURNING id::text`, infra, e.user)
	mt := e.val(`INSERT INTO maintenance_tasks (plan_id, title, type, infrastructure_id, priority, status, due_date, created_by)
		VALUES ($1, 'Due', 'preventive', $2, 'medium', 'open', $3, $4) RETURNING id::text`, plan, infra,
		time.Date(sun.Year(), sun.Month(), sun.Day(), 0, 30, 0, 0, time.Local), e.user)
	if _, err := Reconcile(e.ctx, utc, Maintenance, mt, Options{}); err != nil {
		t.Fatal(err)
	}
	eq(t, "gerechneter Tag", e.val(`SELECT planned_for::text FROM maintenance_tasks WHERE id = $1`, mt), sun)
}
