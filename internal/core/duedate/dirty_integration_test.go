//go:build integration

package duedate

import (
	"context"
	"testing"
	"time"
)

// quietRun: keine Umstellung, kein voller Lauf – nur die Vormerkungen.
func (e *env) quietRun() {
	today := Day(time.Now()).Format(iso)
	e.exec(`INSERT INTO app_settings (key, value) VALUES ('duedate.initial_done', $1), ('duedate.last_full', $1)
		ON CONFLICT (key) DO UPDATE SET value = excluded.value`, today)
	e.exec(`DELETE FROM due_dirty`)
}

func (e *env) dirty(id string) string {
	return e.val(`SELECT count(*)::text FROM due_dirty WHERE ref_id = $1::uuid`, id)
}

// Bricht der Lauf ab, bleiben die Vormerkungen der nicht bearbeiteten Vorgänge erhalten.
func TestRunAbortKeepsDirty(t *testing.T) {
	e := newEnv(t)
	sat := e.workday(14, time.Saturday)
	slow, next := e.ticket(sat), e.ticket(sat)
	e.quietRun()
	e.exec(`CREATE OR REPLACE FUNCTION zz_due_slow() RETURNS trigger AS $$ BEGIN PERFORM pg_sleep(5); RETURN NEW; END $$ LANGUAGE plpgsql`)
	e.exec(`CREATE TRIGGER zz_due_slow BEFORE UPDATE OF due_date ON tickets FOR EACH ROW WHEN (OLD.id = '` + slow + `') EXECUTE FUNCTION zz_due_slow()`)
	t.Cleanup(func() { _, _ = e.db.Exec(context.Background(), `DROP TRIGGER IF EXISTS zz_due_slow ON tickets`) })
	e.exec(`INSERT INTO due_dirty (ref_type, ref_id) VALUES ('ticket', $1), ('ticket', $2)`, slow, next)
	ctx, cancel := context.WithTimeout(e.ctx, 1500*time.Millisecond)
	defer cancel()
	if _, _, err := Run(ctx, e.db, time.Now(), 0); err == nil {
		t.Fatal("Abbruch erwartet")
	}
	if e.dirty(slow) != "1" || e.dirty(next) != "1" {
		t.Errorf("Vormerkungen verloren: %s %s", e.dirty(slow), e.dirty(next))
	}
}

// Scheitert das Wiedereinreihen, bleibt die Vormerkung.
func TestRunRequeueFailureKeepsDirty(t *testing.T) {
	e := newEnv(t)
	sat := e.workday(15, time.Saturday)
	bad := e.ticket(sat)
	e.quietRun()
	e.exec(`INSERT INTO due_dirty (ref_type, ref_id) VALUES ('ticket', $1)`, bad)
	e.exec(`CREATE OR REPLACE FUNCTION zz_due_boom2() RETURNS trigger AS $$ BEGIN RAISE EXCEPTION 'boom'; END $$ LANGUAGE plpgsql`)
	e.exec(`CREATE TRIGGER zz_due_boom2 BEFORE UPDATE OF due_date ON tickets FOR EACH ROW WHEN (OLD.id = '` + bad + `') EXECUTE FUNCTION zz_due_boom2()`)
	e.exec(`CREATE TRIGGER zz_due_boom3 BEFORE INSERT ON due_dirty FOR EACH ROW WHEN (NEW.ref_id = '` + bad + `') EXECUTE FUNCTION zz_due_boom2()`)
	t.Cleanup(func() {
		_, _ = e.db.Exec(context.Background(), `DROP TRIGGER IF EXISTS zz_due_boom2 ON tickets`)
		_, _ = e.db.Exec(context.Background(), `DROP TRIGGER IF EXISTS zz_due_boom3 ON due_dirty`)
		_, _ = e.db.Exec(context.Background(), `DELETE FROM tickets WHERE id = $1`, bad)
	})
	if _, _, err := Run(e.ctx, e.db, time.Now(), 0); err == nil {
		t.Fatal("Fehler erwartet")
	}
	if e.dirty(bad) != "1" {
		t.Errorf("Vormerkung verloren: %s", e.dirty(bad))
	}
}

// Bleibt beim vollen Abgleich etwas weder erledigt noch vorgemerkt, bleibt „alles prüfen“ stehen.
func TestRunLostKeepsFullMarker(t *testing.T) {
	e := newEnv(t)
	sat := e.workday(16, time.Saturday)
	bad := e.ticket(sat)
	e.quietRun()
	e.exec(`CREATE OR REPLACE FUNCTION zz_due_boom2() RETURNS trigger AS $$ BEGIN RAISE EXCEPTION 'boom'; END $$ LANGUAGE plpgsql`)
	e.exec(`UPDATE tickets SET due_date = due_date + interval '7 days' WHERE id = $1`, bad)
	e.exec(`DELETE FROM due_dirty`)
	e.exec(`CREATE TRIGGER zz_due_boom2 BEFORE UPDATE OF due_date ON tickets FOR EACH ROW WHEN (OLD.id = '` + bad + `') EXECUTE FUNCTION zz_due_boom2()`)
	e.exec(`CREATE TRIGGER zz_due_boom3 BEFORE INSERT ON due_dirty FOR EACH ROW WHEN (NEW.ref_id = '` + bad + `') EXECUTE FUNCTION zz_due_boom2()`)
	t.Cleanup(func() {
		_, _ = e.db.Exec(context.Background(), `DROP TRIGGER IF EXISTS zz_due_boom2 ON tickets`)
		_, _ = e.db.Exec(context.Background(), `DROP TRIGGER IF EXISTS zz_due_boom3 ON due_dirty`)
		_, _ = e.db.Exec(context.Background(), `DELETE FROM tickets WHERE id = $1`, bad)
	})
	e.exec(`INSERT INTO due_dirty (ref_type) VALUES ('')`)
	if _, _, err := Run(e.ctx, e.db, time.Now(), 0); err == nil {
		t.Fatal("Fehler erwartet")
	}
	if n := e.val(`SELECT count(*)::text FROM due_dirty WHERE ref_id IS NULL`); n != "1" {
		t.Errorf("„alles prüfen“ verloren: %s", n)
	}
}
