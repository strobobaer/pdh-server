//go:build integration

package maintenance

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// waitsOnTaskLock: f läuft erst, nachdem holder (hält LockTask des Auftrags) fertig ist – vorher wartet f
// nachweislich (wartende Advisory-Sperre mit genau diesem Schlüssel). before läuft, während f wartet.
func (e *syncEnv) waitsOnTaskLock(task string, f func() error, before func()) error {
	e.t.Helper()
	holder, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer holder.Rollback(e.ctx)
	e.must(LockTask(e.ctx, holder, task))
	done := make(chan error, 1)
	go func() { done <- f() }()
	waiting := false
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline) && !waiting; {
		select {
		case err := <-done:
			e.t.Fatalf("lief trotz gehaltener Sperre des Auftrags durch: %v", err)
		default:
		}
		var n int
		e.must(e.pool.QueryRow(e.ctx, `SELECT COUNT(*) FROM pg_locks l
			WHERE l.locktype = 'advisory' AND NOT l.granted
			  AND l.database = (SELECT oid FROM pg_database WHERE datname = current_database())
			  AND ((l.classid::bigint << 32) | l.objid::bigint) = hashtextextended($1::text || $2::uuid::text, 0)`,
			TaskLockPrefix, task).Scan(&n))
		waiting = n > 0
		if !waiting {
			time.Sleep(20 * time.Millisecond)
		}
	}
	if !waiting {
		e.t.Fatal("wartet nicht auf die Sperre des Auftrags")
	}
	if before != nil {
		before()
	}
	e.must(holder.Commit(e.ctx))
	select {
	case err := <-done:
		return err
	case <-time.After(10 * time.Second):
		e.t.Fatal("nach dem Commit nicht fertig")
	}
	return nil
}

// Zusatz-Checkliste entfernen: unter der Sperre des Auftrags; ein Punkt, an dem nur ein Foto hängt (kein
// Wert, kein Haken), bleibt mit seinem Foto – wie im Abgleich.
func TestRemoveTemplateStepsKeepsPhoto(t *testing.T) {
	e := newSyncEnv(t)
	tplA, _ := e.list("Presse", "Öl")
	tplZ, itemsZ := e.list("Zusatz", "Foto", "Leer")
	_, task := e.plan("Zusatz", false, []PlanChecklistInput{{TemplateID: tplA}})
	if _, err := e.repo.AddTemplateSteps(e.ctx, task, tplZ); err != nil {
		t.Fatal(err)
	}
	withPhoto := rowOfItem(e.rows(task), itemsZ[0]).ID
	if _, err := e.photoTx(task, withPhoto); err != nil {
		t.Fatal(err)
	}
	err := e.waitsOnTaskLock(task, func() error { return e.repo.RemoveTemplateSteps(e.ctx, task, tplZ) }, nil)
	e.must(err)
	rows := e.rows(task)
	if rowOfItem(rows, itemsZ[0]).ID != withPhoto || rowOfItem(rows, itemsZ[1]).ID != "" {
		t.Fatalf("nach dem Entfernen: %v – erwartet: Punkt mit Foto bleibt, leerer Punkt geht", rows)
	}
	var photos int
	e.must(e.pool.QueryRow(e.ctx, `SELECT COUNT(*) FROM attachments a WHERE a.ref_type = $1 AND a.ref_id = $2::uuid
		AND EXISTS (SELECT 1 FROM maintenance_task_steps s WHERE s.id = a.ref_id)`, RefChecklistResultImage, withPhoto).Scan(&photos))
	if photos != 1 {
		t.Fatalf("Foto hängt an keinem Punkt mehr (%d)", photos)
	}
}

// Plan deaktivieren entfernt nur einen Auftrag, an dem wirklich nichts erfasst ist – ein Foto zählt, und ein
// gerade gespeicherter erster Wert (unter der Sperre des Auftrags) auch.
func TestSetPlanActiveKeepsTouchedTask(t *testing.T) {
	e := newSyncEnv(t)
	tpl, _ := e.numberList("Ruht", "bar")
	taskExists := func(id string) bool {
		var n int
		e.must(e.pool.QueryRow(e.ctx, `SELECT COUNT(*) FROM maintenance_tasks WHERE id = $1::uuid`, id).Scan(&n))
		return n == 1
	}

	t.Run("nur Foto", func(t *testing.T) {
		planID, task := e.plan("Ruht Foto", false, []PlanChecklistInput{{TemplateID: tpl}})
		e.must(e.repo.EnsureSteps(e.ctx, task))
		if _, err := e.photoTx(task, e.rows(task)[0].ID); err != nil {
			t.Fatal(err)
		}
		e.must(e.repo.SetPlanActive(e.ctx, planID, false))
		if !taskExists(task) {
			t.Fatal("Auftrag mit Foto beim Deaktivieren gelöscht")
		}
	})

	t.Run("erster Wert gleichzeitig", func(t *testing.T) {
		planID, task := e.plan("Ruht Wert", false, []PlanChecklistInput{{TemplateID: tpl}})
		view, err := e.svc.Steps(e.ctx, task)
		e.must(err)
		// Der erste Wert wird gespeichert, während SetPlanActive schon wartet: SaveStepTx hält LockTask bis zum
		// Commit, SetPlanActive muss danach sehen, dass der Auftrag begonnen ist.
		saver, err := e.pool.Begin(e.ctx)
		e.must(err)
		defer saver.Rollback(e.ctx)
		_, err = e.repo.SaveStepTx(e.ctx, saver, StepSave{TaskID: task, StepRef: view[0].ID, Value: "4", UserID: e.user, Version: intp(0)})
		e.must(err)
		done := make(chan error, 1)
		go func() { done <- e.repo.SetPlanActive(e.ctx, planID, false) }()
		time.Sleep(300 * time.Millisecond)
		e.must(saver.Commit(e.ctx))
		select {
		case err := <-done:
			e.must(err)
		case <-time.After(10 * time.Second):
			t.Fatal("SetPlanActive nicht fertig")
		}
		if !taskExists(task) {
			t.Fatal("Auftrag mit gerade gespeichertem Wert beim Deaktivieren gelöscht")
		}
		var v string
		e.must(e.pool.QueryRow(e.ctx, `SELECT value FROM maintenance_task_steps WHERE task_id = $1::uuid`, task).Scan(&v))
		if v != "4" {
			t.Fatalf("Wert %q", v)
		}
	})

	t.Run("unberührt", func(t *testing.T) {
		planID, task := e.plan("Ruht leer", false, []PlanChecklistInput{{TemplateID: tpl}})
		e.must(e.repo.EnsureSteps(e.ctx, task))
		err := e.waitsOnTaskLock(task, func() error { return e.repo.SetPlanActive(e.ctx, planID, false) }, nil)
		e.must(err)
		if taskExists(task) {
			t.Fatal("unberührter Auftrag beim Deaktivieren nicht entfernt")
		}
	})
}

// Planänderung in einer Transaktion: Scheitern die Checklisten (Altbestand doppelt), bleibt auch die übrige
// Änderung (Name, Beschreibung, Auftragsdaten) ungespeichert.
func TestUpdatePlanAllOrNothing(t *testing.T) {
	e := newSyncEnv(t)
	tplA, _ := e.list("Presse", "Öl")
	tplT, itemsT := e.list("Typenschild", "Lesbar")
	planID, task := e.plan("Ganz", false, []PlanChecklistInput{{TemplateID: tplA}, {TemplateID: tplT}})
	e.must(e.repo.EnsureSteps(e.ctx, task))
	_, err := e.pool.Exec(e.ctx, `INSERT INTO maintenance_task_steps (task_id, template_id, template_item_id, checklist_name,
			sort_order, label, item_type, value, done) VALUES ($1::uuid, $2::uuid, $3::uuid, 'alt', 3001, 'Lesbar', 'checkbox', 'erledigt', true)`,
		task, tplT, itemsT[0])
	e.must(err)
	_, err = e.pool.Exec(e.ctx, `UPDATE maintenance_task_steps SET value='erledigt', done=true WHERE task_id=$1::uuid`, task)
	e.must(err)
	before, err := e.repo.GetPlan(e.ctx, planID)
	e.must(err)
	var title string
	e.must(e.pool.QueryRow(e.ctx, `SELECT title FROM maintenance_tasks WHERE id = $1::uuid`, task).Scan(&title))

	err = e.repo.UpdatePlan(e.ctx, planID, &PlanInput{Name: "Umbenannt " + e.sfx, Description: "neu", InfrastructureID: e.infra,
		IntervalUnit: before.IntervalUnit, IntervalCount: before.IntervalCount, Checklists: []PlanChecklistInput{{TemplateID: tplA}}})
	if !IsInputError(err) || !strings.Contains(err.Error(), "doppelt") {
		t.Fatalf("Planänderung: %v", err)
	}
	after, err := e.repo.GetPlan(e.ctx, planID)
	e.must(err)
	if after.Name != before.Name || after.Description != before.Description || len(after.Checklists) != 2 {
		t.Fatalf("abgelehnte Planänderung teilweise gespeichert: Name %q, Beschreibung %q, %d Checklisten",
			after.Name, after.Description, len(after.Checklists))
	}
	var title2 string
	e.must(e.pool.QueryRow(context.Background(), `SELECT title FROM maintenance_tasks WHERE id = $1::uuid`, task).Scan(&title2))
	if title2 != title {
		t.Fatalf("Auftrag trotz abgelehnter Planänderung umbenannt: %q → %q", title, title2)
	}
}

// Planänderung mit neuer Fälligkeit (Vorlauf, Feiertage, Jahresplan) nimmt keine zweite Verbindung: Mit einem
// Pool aus genau einer Verbindung läuft sie zügig durch. Eine zweite Verbindung unter den gehaltenen Sperren
// könnte warten, bis eine Anfrage fertig ist, die selbst auf diese Sperren wartet.
func TestUpdatePlanSingleConnection(t *testing.T) {
	e := newSyncEnv(t)
	tpl, _ := e.list("Eine Verbindung", "Öl")
	tpl2, _ := e.list("Eine Verbindung neu", "Filter")
	planID, task := e.plan("Eine Verbindung", false, []PlanChecklistInput{{TemplateID: tpl}})
	if _, err := e.repo.GenerateYearPlan(e.ctx, planID, "", time.Now()); err != nil {
		t.Fatal(err)
	}
	cfg, err := pgxpool.ParseConfig(os.Getenv("PDH_TEST_DSN"))
	e.must(err)
	cfg.MaxConns = 1
	one, err := pgxpool.NewWithConfig(e.ctx, cfg)
	e.must(err)
	t.Cleanup(one.Close)
	p, err := e.repo.GetPlan(e.ctx, planID)
	e.must(err)
	next := time.Now().AddDate(0, 0, 14).Format("2006-01-02")
	// ein freier Tag wird auf den Arbeitstag davor gelegt (ohne Bestätigung am Plan)
	wantDue := workdayDue(t, e.pool, time.Now().AddDate(0, 0, 14)).Format("2006-01-02")
	ctx, cancel := context.WithTimeout(e.ctx, 10*time.Second)
	defer cancel()
	start := time.Now()
	err = NewRepository(one).UpdatePlan(ctx, planID, &PlanInput{Name: p.Name, InfrastructureID: e.infra,
		IntervalUnit: p.IntervalUnit, IntervalCount: p.IntervalCount, NextDueAt: next,
		Checklists: []PlanChecklistInput{{TemplateID: tpl}, {TemplateID: tpl2}}})
	if err != nil || time.Since(start) > 5*time.Second {
		t.Fatalf("Planänderung mit einer Verbindung: %v nach %s", err, time.Since(start).Round(time.Millisecond))
	}
	var dueAt time.Time
	var upcoming string
	e.must(e.pool.QueryRow(e.ctx, `SELECT due_date, COALESCE(upcoming_from::text, '') FROM maintenance_tasks WHERE id = $1::uuid`,
		task).Scan(&dueAt, &upcoming))
	// Kalendertag in Ortszeit (due_date::date rechnete in der Zone der Datenbank-Sitzung)
	if due := dueAt.Local().Format("2006-01-02"); due != wantDue || upcoming == "" || upcoming > wantDue {
		t.Fatalf("Auftrag: fällig %s (erwartet %s), anstehend ab %q", due, wantDue, upcoming)
	}
}

// Kennung des Auftrags mit Leerzeichen am Rand: die Ansicht nimmt die bereinigte Kennung durchgängig; die
// Schreibwege lehnen sie als unbekannten Auftrag ab – nie ein Datenbankfehler.
func TestTaskIDPadded(t *testing.T) {
	e := newSyncEnv(t)
	tpl, _ := e.list("Rand", "Öl")
	_, task := e.plan("Rand", false, []PlanChecklistInput{{TemplateID: tpl}})
	view, err := e.svc.Steps(e.ctx, " "+task+" ")
	if err != nil || len(view) != 1 {
		t.Fatalf("Ansicht mit Leerzeichen: %v (%d Punkte)", err, len(view))
	}
	_, err = e.svc.SaveStepWith(e.ctx, StepSave{TaskID: " " + task, StepRef: view[0].ID, Done: true, UserID: e.user})
	if !errors.Is(err, ErrTaskNotFound) {
		t.Fatalf("Speichern mit Leerzeichen: %v", err)
	}
	if err := e.repo.RemoveTemplateSteps(e.ctx, task+" ", tpl); !errors.Is(err, ErrTaskNotFound) {
		t.Fatalf("Checkliste entfernen mit Leerzeichen: %v", err)
	}
}
