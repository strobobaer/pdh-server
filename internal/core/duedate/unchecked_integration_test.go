//go:build integration

package duedate

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// noCalendar: die Abwesenheiten sind nicht lesbar.
type noCalendar struct{ Execer }

func (n noCalendar) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	if strings.Contains(sql, "absences") {
		return nil, errors.New("nicht lesbar")
	}
	return n.Execer.Query(ctx, sql, args...)
}

// Punkt 16: ungeprüft gespeichert heißt nicht bestätigt – der Nachlauf prüft, auch bei Wartung „von Hand“.
func TestUncheckedHandIsCheckedLater(t *testing.T) {
	e := newEnv(t)
	sat := e.workday(12, time.Saturday)
	infra := e.val(`INSERT INTO infrastructure (name, type) VALUES ('Due-Anlage 16', 'plant') RETURNING id::text`)
	mt := e.val(`INSERT INTO maintenance_tasks (title, type, infrastructure_id, priority, status, due_date, created_by, assigned_to)
		VALUES ('Due', 'preventive', $2, 'medium', 'open', $3::date + time '12:00', $1, $1) RETURNING id::text`, e.user, infra, e.workday(12, time.Wednesday).Format(iso))
	res, err := Hand(e.ctx, noCalendar{e.db}, HandInput{RefType: Maintenance, ID: mt, Day: sat}, Answer{})
	if err != nil || res.Confirmed || !res.Unchecked {
		t.Fatalf("%+v %v", res, err)
	}
	e.exec(`UPDATE maintenance_tasks SET due_date = $2::date + time '12:00', due_manual = true WHERE id = $1`, mt, sat.Format(iso))
	if err := Remember(e.ctx, e.db, Maintenance, mt, res, e.user); err != nil {
		t.Fatal(err)
	}
	e.reconcile(Maintenance, mt)
	eq(t, "nachgeprüft", e.due("maintenance_tasks", mt), e.resolve(sat, []string{e.user}))
}
