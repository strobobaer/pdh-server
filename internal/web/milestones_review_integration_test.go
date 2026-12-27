//go:build integration

// Befunde der Prüfung zu Protokollierung Stufe 3 und Meilensteine Paket 3, gegen die Datenbank.
package web

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"pdh/internal/core/users"
	"pdh/internal/modules/protocol"
)

func (f *projectFixture) noon() time.Time {
	y, m, d := time.Now().In(workLocation).Date()
	return time.Date(y, m, d, 12, 0, 0, 0, workLocation)
}

func (f *projectFixture) reminders(uid string) int {
	return f.count(`SELECT count(*) FROM chat_messages x JOIN chat_members c ON c.conversation_id = x.conversation_id
		WHERE c.user_id = $1::uuid AND x.body LIKE 'Meilenstein%' || $2 || '%'`, uid, f.project)
}

func (f *projectFixture) marked() bool {
	return f.count(`SELECT count(*) FROM project_milestones WHERE id = $1::uuid AND notified_due_at IS NOT NULL`, f.ms) == 1
}

func (f *projectFixture) dueSoon(responsible string) {
	f.exec(`UPDATE projects SET milestone_lead_days = 14 WHERE id = $1::uuid`, f.project)
	f.exec(`UPDATE project_milestones SET responsible_id = $2::uuid WHERE id = $1::uuid`, f.ms, responsible)
}

// failChat: die Direktnachricht an uid scheitert bzw. hängt, bis drop aufgerufen wird.
func (f *projectFixture) failChat(uid, action string) (drop func()) {
	name := "pr3_fail_" + f.sfx
	f.exec(`CREATE FUNCTION ` + name + `() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
		IF NEW.body LIKE 'Meilenstein%' AND EXISTS (SELECT 1 FROM chat_members
			WHERE conversation_id = NEW.conversation_id AND user_id = '` + uid + `') THEN ` + action + `; END IF; RETURN NEW; END $$`)
	f.exec(`CREATE TRIGGER ` + name + ` BEFORE INSERT ON chat_messages FOR EACH ROW EXECUTE FUNCTION ` + name + `()`)
	drop = func() {
		_, _ = f.pool.Exec(context.Background(), `DROP TRIGGER IF EXISTS `+name+` ON chat_messages`)
		_, _ = f.pool.Exec(context.Background(), `DROP FUNCTION IF EXISTS `+name+`()`)
	}
	f.t.Cleanup(drop)
	return drop
}

func (f *projectFixture) overdue(responsible string) {
	f.exec(`UPDATE project_milestones SET responsible_id = $2::uuid, planned_date = CURRENT_DATE - 3 WHERE id = $1::uuid`, f.ms, responsible)
}

// Ohne Sicht wird nichts vorgemerkt. Scheitert die Nachricht, folgt sie kurz darauf, nicht erst nach einer Woche.
func TestMilestonesReminderMarker(t *testing.T) {
	f := newProjectFixture(t)
	f.dueSoon(f.outsider)
	f.h.remindMilestones(f.ctx, f.noon())
	if f.marked() {
		t.Error("ohne Sicht vorgemerkt")
	}
	f.dueSoon(f.clerk)
	drop := f.failChat(f.clerk, "RAISE EXCEPTION 'kein Versand'")
	f.h.remindMilestones(f.ctx, f.noon())
	drop()
	f.h.remindMilestones(f.ctx, f.noon().Add(20*time.Minute))
	f.h.remindMilestones(f.ctx, f.noon().Add(40*time.Minute))
	if n := f.reminders(f.clerk); n != 1 {
		t.Errorf("nach dem Fehler: %d Nachrichten", n)
	}
}

// Fällt ein Empfänger aus, bekommt nur er die Nachricht nachgereicht.
func TestMilestonesReminderPartial(t *testing.T) {
	f := newProjectFixture(t)
	f.overdue(f.clerk)
	drop := f.failChat(f.clerk, "RAISE EXCEPTION 'kein Versand'")
	f.h.remindMilestones(f.ctx, f.noon())
	drop()
	f.h.remindMilestones(f.ctx, f.noon().Add(20*time.Minute))
	f.h.remindMilestones(f.ctx, f.noon().Add(40*time.Minute))
	if c, b := f.reminders(f.clerk), f.reminders(f.boss); c != 1 || b != 1 {
		t.Errorf("verantwortlich %d, Leitung %d, erwartet je 1", c, b)
	}
}

// Ein abgebrochener Lauf lässt den Merker nicht ohne Nachricht stehen.
func TestMilestonesReminderCancel(t *testing.T) {
	f := newProjectFixture(t)
	f.dueSoon(f.clerk)
	drop := f.failChat(f.clerk, "PERFORM pg_sleep(20)")
	ctx, cancel := context.WithTimeout(f.ctx, 4*time.Second)
	defer cancel()
	f.h.remindMilestones(ctx, f.noon())
	drop()
	f.h.remindMilestones(f.ctx, f.noon().Add(20*time.Minute))
	if n := f.reminders(f.clerk); n != 1 {
		t.Errorf("nach dem Abbruch: %d Nachrichten", n)
	}
}

// Sicht und Projektleitung werden nach dem Vormerken, unmittelbar vor dem Versand, erneut geprüft.
func TestMilestonesReminderRecheck(t *testing.T) {
	for name, c := range map[string]struct {
		change  func(f *projectFixture) string
		leadGet int
	}{
		"Sicht entzogen": {func(f *projectFixture) string {
			return `UPDATE users SET active = false WHERE id = '` + f.clerk + `'`
		}, 1},
		"Leitung gewechselt": {func(f *projectFixture) string {
			return `UPDATE projects SET responsible_to = '` + f.outsider + `' WHERE id = '` + f.project + `'`
		}, 0},
	} {
		t.Run(name, func(t *testing.T) {
			f := newProjectFixture(t)
			f.overdue(f.clerk)
			fn := "pr3_claim_" + f.sfx
			f.exec(`CREATE FUNCTION ` + fn + `() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
				IF NEW.id = '` + f.ms + `' THEN ` + c.change(f) + `; END IF; RETURN NEW; END $$`)
			f.exec(`CREATE TRIGGER ` + fn + ` AFTER UPDATE OF notified_missed_at ON project_milestones FOR EACH ROW EXECUTE FUNCTION ` + fn + `()`)
			t.Cleanup(func() {
				_, _ = f.pool.Exec(context.Background(), `DROP TRIGGER IF EXISTS `+fn+` ON project_milestones`)
				_, _ = f.pool.Exec(context.Background(), `DROP FUNCTION IF EXISTS `+fn+`()`)
			})
			f.h.remindMilestones(f.ctx, f.noon())
			if n := f.reminders(f.boss); n != c.leadGet {
				t.Errorf("alte Leitung: %d Nachrichten, erwartet %d", n, c.leadGet)
			}
			if name == "Sicht entzogen" && f.reminders(f.clerk) != 0 {
				t.Error("Nachricht trotz entzogener Sicht")
			}
		})
	}
}

// Scheitert die Direktnachricht, geht die E-Mail trotzdem hinaus.
func TestMilestonesReminderMailDespiteChat(t *testing.T) {
	f := newProjectFixture(t)
	f.dueSoon(f.clerk)
	f.exec(`UPDATE users SET mail_notifications = true WHERE id = $1::uuid`, f.clerk)
	f.failChat(f.clerk, "RAISE EXCEPTION 'kein Versand'")
	f.h.remindMilestones(f.ctx, f.noon())
	sent := func() int {
		f.mu.Lock()
		defer f.mu.Unlock()
		return len(f.to)
	}
	for end := time.Now().Add(10 * time.Second); sent() == 0 && time.Now().Before(end); { // Versand läuft nebenher
		time.Sleep(50 * time.Millisecond)
	}
	if n := sent(); n != 1 {
		t.Errorf("E-Mails: %d, erwartet 1", n)
	}
}

func TestMilestonesReminderConcurrent(t *testing.T) {
	f := newProjectFixture(t)
	f.dueSoon(f.clerk)
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			f.h.remindMilestones(f.ctx, f.noon())
		}()
	}
	wg.Wait()
	if n := f.reminders(f.clerk); n != 1 {
		t.Errorf("parallele Läufe: %d Nachrichten", n)
	}
}

// insertBeforeWrite: legt zwischen Prüfung und Festsetzen einen weiteren Meilenstein an.
type insertBeforeWrite struct {
	pgx.Tx
	insert func()
}

func (x insertBeforeWrite) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	x.insert()
	return x.Tx.Exec(ctx, sql, args...)
}

func TestMilestonesFixOnlyChecked(t *testing.T) {
	f := newProjectFixture(t)
	snap, err := msSnapshot(f.ctx, f.pool, f.project, false)
	f.must(err)
	p := &protocol.Protocol{Kind: protocol.KindProject, SubjectID: f.project,
		Data: protocol.Data{Fields: map[string]string{"ms_snapshot": msSnapshotText(snap)}}}
	tx, err := f.pool.Begin(f.ctx)
	f.must(err)
	defer tx.Rollback(f.ctx)
	var late string
	_, err = msFix(f.ctx, insertBeforeWrite{Tx: tx, insert: func() {
		late = f.id(`INSERT INTO project_milestones (project_id, name, planned_date, created_by)
			VALUES ($1::uuid, 'Nachzügler', CURRENT_DATE + 20, $2::uuid) RETURNING id::text`, f.project, f.boss)
	}}, p, "PP-TEST")
	f.must(err)
	f.must(tx.Commit(f.ctx))
	if f.count(`SELECT count(*) FROM project_milestones WHERE id = $1::uuid AND baseline_date IS NOT NULL`, late) != 0 {
		t.Error("ein Meilenstein, der nicht im Protokoll steht, wurde festgesetzt")
	}
}

// Wird der Termin festgesetzt, während jemand verschiebt, braucht die Verschiebung einen Grund.
func TestMilestonesShiftReasonOnLockedState(t *testing.T) {
	for name, form := range map[string]url.Values{
		"Status": {"act": {"forecast"}},
		"Ändern": {},
	} {
		t.Run(name, func(t *testing.T) {
			f := newProjectFixture(t)
			moved := time.Now().AddDate(0, 0, 30).Format("2006-01-02")
			form.Set("forecast_date", moved)
			form.Set("name", "Fundament "+f.sfx)
			form.Set("planned_date", f.text(`SELECT to_char(planned_date, 'YYYY-MM-DD') FROM project_milestones WHERE id = $1::uuid`))
			handler := f.h.MilestoneStatusWeb
			if name == "Ändern" {
				handler = f.h.MilestoneUpdateWeb
			}
			r := f.req(f.boss, "POST", "/", form)
			rc := chi.NewRouteContext()
			rc.URLParams.Add("id", f.project)
			rc.URLParams.Add("mid", f.ms)
			r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rc))
			tx, err := f.pool.Begin(f.ctx)
			f.must(err)
			defer tx.Rollback(f.ctx)
			_, err = tx.Exec(f.ctx, `UPDATE project_milestones SET baseline_date = planned_date WHERE id = $1::uuid`, f.ms)
			f.must(err)
			done := make(chan struct{})
			go func() {
				defer close(done)
				handler(httptest.NewRecorder(), r)
			}()
			time.Sleep(time.Second)
			f.must(tx.Commit(f.ctx))
			select {
			case <-done:
			case <-time.After(20 * time.Second):
				t.Fatal("Aufruf hängt")
			}
			if f.text(`SELECT COALESCE(to_char(forecast_date, 'YYYY-MM-DD'), '') FROM project_milestones WHERE id = $1::uuid`) == moved {
				t.Error("festgesetzter Termin ohne Grund verschoben")
			}
		})
	}
}

// Ein Datenbankfehler verweigert die Sicht.
func TestProtocolProjectSightOnDBError(t *testing.T) {
	f := newProjectFixture(t)
	p := &protocol.Protocol{Kind: protocol.KindProject, SubjectType: scopeProject, SubjectID: f.project}
	ctx, cancel := context.WithCancel(f.req(f.outsider, "GET", "/", nil).Context())
	cancel()
	r, _ := http.NewRequestWithContext(ctx, http.MethodGet, "/", nil)
	if f.h.protoSight(r, p) {
		t.Error("Sicht trotz Datenbankfehler")
	}
}

func TestProtocolProjectTriggerDeptNoInfra(t *testing.T) {
	f := newProjectFixture(t)
	infra := f.id(`SELECT infrastructure_id::text FROM projects WHERE id = $1::uuid`, f.project)
	with := protocol.Record{RefType: "task", ID: f.taskA, InfraID: infra}
	without := protocol.Record{RefType: "task", ID: f.taskB}
	for name, c := range map[string]struct {
		records []protocol.Record
		match   bool
	}{
		"nur mit Anlage": {[]protocol.Record{with}, true},
		"ohne Anlage":    {[]protocol.Record{with, without}, false},
	} {
		p := &protocol.Protocol{Kind: protocol.KindProject, SubjectType: scopeProject, SubjectID: f.project,
			DeptGroups: [][]string{{f.deptA}}, Records: c.records}
		got, err := f.h.protoTriggerMatches(f.ctx, protoTrigger{DeptID: f.deptA}, protoEvent{CreatedAt: time.Now()}, p)
		f.must(err)
		if got != c.match {
			t.Errorf("%s: %v", name, got)
		}
	}
}

// Ein Sperr- oder Datenbankfehler ist kein „gibt es nicht mehr“.
func TestMilestonesLoadError(t *testing.T) {
	f := newProjectFixture(t)
	lock, err := f.pool.Begin(f.ctx)
	f.must(err)
	defer lock.Rollback(f.ctx)
	_, err = lock.Exec(f.ctx, `SELECT 1 FROM project_milestones WHERE id = $1::uuid FOR UPDATE`, f.ms)
	f.must(err)
	tx, err := f.pool.Begin(f.ctx)
	f.must(err)
	defer tx.Rollback(f.ctx)
	_, err = tx.Exec(f.ctx, `SET LOCAL lock_timeout = '200ms'`)
	f.must(err)
	if _, err := msLoadLocked(f.ctx, tx, f.project, f.ms); err == nil || errors.Is(err, pgx.ErrNoRows) {
		t.Errorf("Sperrfehler gemeldet als %v", err)
	}
}

// onInsert: führt action aus, sobald when für eine neue Zeile gilt.
func (f *projectFixture) onInsert(table, when, action string) (drop func()) {
	name := "pr3_hook_" + f.sfx
	f.exec(`CREATE FUNCTION ` + name + `() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
		IF ` + when + ` THEN ` + action + `; END IF; RETURN NEW; END $$`)
	f.exec(`CREATE TRIGGER ` + name + ` BEFORE INSERT ON ` + table + ` FOR EACH ROW EXECUTE FUNCTION ` + name + `()`)
	drop = func() {
		_, _ = f.pool.Exec(context.Background(), `DROP TRIGGER IF EXISTS `+name+` ON `+table)
		_, _ = f.pool.Exec(context.Background(), `DROP FUNCTION IF EXISTS `+name+`()`)
	}
	f.t.Cleanup(drop)
	return drop
}

func (f *projectFixture) outbox() int {
	return f.count(`SELECT count(*) FROM milestone_reminder_retry WHERE milestone_id = $1::uuid`, f.ms)
}

// Merker und Postausgang entstehen gemeinsam, vor dem ersten Versand: ein Absturz verliert nichts.
func TestMilestonesReminderOutboxFirst(t *testing.T) {
	t.Run("Zeile vor dem Versand", func(t *testing.T) {
		f := newProjectFixture(t)
		f.dueSoon(f.clerk)
		f.failChat(f.clerk, "IF NOT EXISTS (SELECT 1 FROM milestone_reminder_retry WHERE milestone_id = '"+f.ms+"') THEN RAISE EXCEPTION 'ohne Zeile'; END IF")
		f.h.remindMilestones(f.ctx, f.noon())
		if n := f.reminders(f.clerk); n != 1 {
			t.Errorf("%d Nachrichten", n)
		}
	})
	t.Run("ohne Zeile kein Merker", func(t *testing.T) {
		f := newProjectFixture(t)
		f.dueSoon(f.clerk)
		f.onInsert("milestone_reminder_retry", "NEW.milestone_id = '"+f.ms+"'", "RAISE EXCEPTION 'kein Postausgang'")
		f.h.remindMilestones(f.ctx, f.noon())
		if f.marked() || f.reminders(f.clerk) != 0 {
			t.Errorf("vorgemerkt %v, %d Nachrichten", f.marked(), f.reminders(f.clerk))
		}
	})
}

// Wer eine Zeile zugestellt hat, löscht nur seine eigene, nicht eine inzwischen neu angelegte.
func TestMilestonesReminderForeignRow(t *testing.T) {
	f := newProjectFixture(t)
	f.dueSoon(f.clerk)
	drop := f.failChat(f.clerk, "RAISE EXCEPTION 'kein Versand'")
	f.h.remindMilestones(f.ctx, f.noon())
	drop()
	f.failChat(f.clerk, "DELETE FROM milestone_reminder_retry WHERE milestone_id = '"+f.ms+"'; "+
		"INSERT INTO milestone_reminder_retry (milestone_id, user_id, missed, due, created_at, not_before) VALUES ('"+
		f.ms+"', '"+f.clerk+"', false, CURRENT_DATE + 30, now(), now() + interval '2 days')")
	f.h.remindMilestones(f.ctx, f.noon().Add(20*time.Minute))
	if n := f.outbox(); n != 1 {
		t.Errorf("neue Zeile: %d, erwartet 1", n)
	}
}

// Rolle und Sicht gelten im Augenblick jeder einzelnen Zustellung.
func TestMilestonesReminderPerDelivery(t *testing.T) {
	f := newProjectFixture(t)
	f.overdue(f.clerk)
	// wer zuerst drankommt, nimmt dem anderen die Rolle
	f.onInsert("chat_messages", "NEW.body LIKE 'Meilenstein%"+f.project+"%'",
		"IF EXISTS (SELECT 1 FROM chat_members WHERE conversation_id = NEW.conversation_id AND user_id = '"+f.clerk+"') THEN "+
			"UPDATE projects SET responsible_to = '"+f.outsider+"' WHERE id = '"+f.project+"'; ELSE "+
			"UPDATE project_milestones SET responsible_id = '"+f.outsider+"' WHERE id = '"+f.ms+"'; END IF")
	f.h.remindMilestones(f.ctx, f.noon())
	if n := f.reminders(f.clerk) + f.reminders(f.boss); n != 1 {
		t.Errorf("%d Nachrichten, erwartet 1", n)
	}
}

// Scheitert die Prüfung an der Datenbank, bleibt die Zeile für später.
func TestMilestonesReminderCheckError(t *testing.T) {
	f := newProjectFixture(t)
	f.dueSoon(f.clerk)
	drop := f.failChat(f.clerk, "RAISE EXCEPTION 'kein Versand'")
	f.h.remindMilestones(f.ctx, f.noon())
	drop()
	f.h.userByIDFn = func(context.Context, string) (*users.User, error) { return nil, errors.New("Datenbank weg") }
	f.h.remindMilestones(f.ctx, f.noon().Add(20*time.Minute))
	f.h.userByIDFn = nil
	f.h.remindMilestones(f.ctx, f.noon().Add(40*time.Minute))
	if n := f.reminders(f.clerk); n != 1 {
		t.Errorf("nach dem Fehler: %d Nachrichten", n)
	}
}

// Wartungssperre: nichts vormerken, nichts senden. Vorlauf 0: offene Vorwarnungen entfallen.
// Nach der Höchstzahl der Versuche ist Schluss.
func TestMilestonesReminderStops(t *testing.T) {
	t.Run("Wartungssperre", func(t *testing.T) {
		f := newProjectFixture(t)
		f.dueSoon(f.clerk)
		f.h.mlock.locked = true
		f.h.remindMilestones(f.ctx, f.noon())
		if f.marked() || f.reminders(f.clerk) != 0 {
			t.Error("trotz Wartungssperre")
		}
	})
	for name, stop := range map[string]string{
		"Vorlauf 0":      `UPDATE projects SET milestone_lead_days = 0 WHERE id = (SELECT project_id FROM project_milestones WHERE id = $1::uuid)`,
		"Höchstversuche": `UPDATE milestone_reminder_retry SET attempts = 1000 WHERE milestone_id = $1::uuid`,
	} {
		t.Run(name, func(t *testing.T) {
			f := newProjectFixture(t)
			f.dueSoon(f.clerk)
			drop := f.failChat(f.clerk, "RAISE EXCEPTION 'kein Versand'")
			f.h.remindMilestones(f.ctx, f.noon())
			drop()
			f.exec(stop, f.ms)
			f.h.remindMilestones(f.ctx, f.noon().Add(20*time.Minute))
			if f.reminders(f.clerk) != 0 || f.outbox() != 0 {
				t.Errorf("%d Nachrichten, %d Zeilen", f.reminders(f.clerk), f.outbox())
			}
		})
	}
}

// Die Sicht wird zwischen E-Mail und Direktnachricht noch einmal geprüft.
func TestMilestonesReminderSightAfterMail(t *testing.T) {
	f := newProjectFixture(t)
	f.dueSoon(f.clerk)
	name := "pr3_mail_" + f.sfx
	f.exec(`CREATE FUNCTION ` + name + `() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
		IF NEW.milestone_id = '` + f.ms + `' AND NEW.mail_done AND NOT OLD.mail_done THEN
			UPDATE users SET active = false WHERE id = '` + f.clerk + `'; END IF; RETURN NEW; END $$`)
	f.exec(`CREATE TRIGGER ` + name + ` BEFORE UPDATE ON milestone_reminder_retry FOR EACH ROW EXECUTE FUNCTION ` + name + `()`)
	t.Cleanup(func() {
		_, _ = f.pool.Exec(context.Background(), `DROP TRIGGER IF EXISTS `+name+` ON milestone_reminder_retry`)
		_, _ = f.pool.Exec(context.Background(), `DROP FUNCTION IF EXISTS `+name+`()`)
	})
	f.h.remindMilestones(f.ctx, f.noon())
	if n := f.reminders(f.clerk); n != 0 {
		t.Errorf("%d Nachrichten trotz entzogener Sicht", n)
	}
}

// Ein hängender Versand endet weit vor dem Ende des Anspruchs auf die Zeile.
func TestMilestonesReminderSendTimeout(t *testing.T) {
	f := newProjectFixture(t)
	f.dueSoon(f.clerk)
	f.failChat(f.clerk, "PERFORM pg_sleep(20)")
	old := msSendTimeout
	msSendTimeout = time.Second
	t.Cleanup(func() { msSendTimeout = old })
	start := time.Now()
	f.h.remindMilestones(f.ctx, f.noon())
	if d := time.Since(start); d > 10*time.Second {
		t.Errorf("Versand hing %v", d)
	}
	if f.outbox() != 1 {
		t.Error("Zeile zum Nachreichen fehlt")
	}
	for _, call := range []string{"h.mailSystemNotify(mctx,", "h.systemChat(cctx,"} {
		if !strings.Contains(funcBody(t, filepath.Join(f.cwd, "milestones_board.go"), "deliverMilestoneReminder"), call) {
			t.Errorf("Versand ohne eigene Zeitgrenze: %s", call)
		}
	}
}
