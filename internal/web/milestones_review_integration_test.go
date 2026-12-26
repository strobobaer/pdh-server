//go:build integration

// Befunde der Prüfung zu Protokollierung Stufe 3 und Meilensteine Paket 3, gegen die Datenbank.
package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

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

// Ohne Sicht und bei gescheitertem Versand bleibt der Merker frei, der nächste Lauf holt nach.
func TestMilestonesReminderMarker(t *testing.T) {
	f := newProjectFixture(t)
	f.dueSoon(f.outsider)
	f.h.remindMilestones(f.ctx, f.noon())
	if f.marked() {
		t.Error("ohne Sicht vorgemerkt")
	}
	f.dueSoon(f.clerk)
	name := "pr3_fail_" + f.sfx
	f.exec(`CREATE FUNCTION ` + name + `() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
		IF NEW.body LIKE 'Meilenstein%' THEN RAISE EXCEPTION 'kein Versand'; END IF; RETURN NEW; END $$`)
	f.exec(`CREATE TRIGGER ` + name + ` BEFORE INSERT ON chat_messages FOR EACH ROW EXECUTE FUNCTION ` + name + `()`)
	drop := func() {
		_, _ = f.pool.Exec(context.Background(), `DROP TRIGGER IF EXISTS `+name+` ON chat_messages`)
		_, _ = f.pool.Exec(context.Background(), `DROP FUNCTION IF EXISTS `+name+`()`)
	}
	t.Cleanup(drop)
	f.h.remindMilestones(f.ctx, f.noon())
	if f.marked() {
		t.Error("gescheiterter Versand bleibt vorgemerkt")
	}
	drop()
	f.h.remindMilestones(f.ctx, f.noon())
	if n := f.reminders(f.clerk); n != 1 || !f.marked() {
		t.Errorf("nach dem Fehler: %d Nachrichten, vorgemerkt %v", n, f.marked())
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
