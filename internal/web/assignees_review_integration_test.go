//go:build integration

// Nachträge aus der Prüfung zu den mehreren Zuständigen: Mit-Zuständige, Archiv, Anlage im
// Bau und „Annehmen“.
package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"pdh/internal/core/assignees"
	"pdh/internal/modules/faults"
	"pdh/internal/modules/tasks"
	"pdh/internal/modules/tickets"
)

// Wer mit-zuständig ist, darf wie die bisher eine zugewiesene Person Zuständige ändern.
func TestAssigneesCoPersonMayChange(t *testing.T) {
	e := newAsgEnv(t)
	tid := e.ticket(e.anna, "", "")
	_, err := assignees.Save(e.ctx, e.pool, "ticket", tid, []string{e.anna, e.bert}, e.other)
	e.must(err)
	if w := e.save(e.bert, tid, people(e.anna, e.bert, e.clara)); w.Code != http.StatusOK {
		t.Fatalf("mit-zuständig: %d %s", w.Code, w.Body)
	}
	if got := e.list(tid); got != e.anna+","+e.bert+","+e.clara {
		t.Fatalf("Liste %q", got)
	}
}

// Archivierte Vorgänge und Anlagen im Bau sperren auch die Zuständigen.
func TestAssigneesArchiveAndConstruction(t *testing.T) {
	e := newAsgEnv(t)
	tid := e.ticket(e.anna, "", "")
	e.exec(`UPDATE tickets SET status = 'closed', archived_at = NOW() WHERE id = $1::uuid`, tid)
	old := e.srv
	e.srv = e.h.ArchivedWriteGuard(old)
	if w := e.save(e.anna, tid, people(e.bert)); w.Code != http.StatusLocked {
		t.Errorf("archiviert: %d %s", w.Code, w.Body)
	}
	e.srv = old
	if got := e.list(tid); got != e.anna {
		t.Errorf("archiviert geändert: %q", got)
	}

	infra := e.infra("AsgBau ", "", "")
	proj := e.id(`INSERT INTO projects (name, created_by) VALUES ($1, $2::uuid) RETURNING id::text`, "Asg Bau "+e.sfx, e.other)
	bau := e.ticket("", "", infra)
	e.grant(e.clara, "tickets.edit", "", true)
	e.exec(`UPDATE infrastructure SET construction_project_id = $1::uuid, construction_since = NOW() WHERE id = $2::uuid`, proj, infra)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `UPDATE infrastructure SET construction_project_id = NULL, construction_since = NULL WHERE id = $1::uuid`, infra)
		_, _ = e.pool.Exec(bg, `DELETE FROM projects WHERE id = $1::uuid`, proj)
	})
	e.warm()
	if w := e.save(e.clara, bau, people(e.bert)); w.Code != http.StatusForbidden && w.Code != http.StatusNotFound {
		t.Errorf("Anlage im Bau: %d %s", w.Code, w.Body)
	}
	if got := e.list(bau); got != "" {
		t.Errorf("im Bau geändert: %q", got)
	}
}

// „Annehmen“: die annehmende Person wird hauptzuständig, die bisherige bleibt und wird
// benachrichtigt.
func TestAssigneesAcceptKeepsFormerMain(t *testing.T) {
	e := newAsgEnv(t)
	tid := e.ticket(e.anna, "", "")
	ok, err := e.h.acceptRecord(e.ctx, "ticket", tid, "tickets", "('open','in_progress','pending')", e.bert, e.bert)
	e.must(err)
	if !ok || e.list(tid) != e.bert+","+e.anna || e.column(tid) != e.bert {
		t.Fatalf("angenommen: %v %q", ok, e.list(tid))
	}
	got := e.id(`SELECT COALESCE(string_agg(m.body, ' | '), '') FROM chat_messages m
		JOIN chat_members p ON p.conversation_id = m.conversation_id AND p.user_id = $1::uuid`, e.anna)
	if !strings.Contains(got, "hauptzuständig ist jetzt") {
		t.Errorf("Hinweis an die bisherige Hauptperson: %q", got)
	}
}

// Wiedervorlage fällig: alle Zuständigen bekommen den Hinweis; an einer Anlage im Bau nur,
// wer den Vorgang sehen darf.
func TestAssigneesWaitReminder(t *testing.T) {
	e := newAsgEnv(t)
	infra := e.infra("AsgWart ", "", "")
	proj := e.id(`INSERT INTO projects (name, created_by) VALUES ($1, $2::uuid) RETURNING id::text`, "Asg Wart "+e.sfx, e.other)
	e.exec(`INSERT INTO project_members (project_id, user_id) VALUES ($1::uuid, $2::uuid)`, proj, e.anna)
	ticket := func(title, infraID string) string {
		id := e.ticket("", "", infraID)
		e.exec(`UPDATE tickets SET title = $2, status = 'pending', wait_until = CURRENT_DATE - 1 WHERE id = $1::uuid`, id, title+" "+e.sfx)
		_, err := assignees.Save(e.ctx, e.pool, assignees.Ticket, id, []string{e.anna, e.bert}, e.other)
		e.must(err)
		return id
	}
	open := ticket("Offen", "")
	got, err := e.h.waitRecipients(e.ctx, "ticket", open)
	e.must(err)
	if len(got) != 2 {
		t.Fatalf("Empfänger: %v", got)
	}
	ticket("Bau", infra)
	e.exec(`UPDATE infrastructure SET construction_project_id = $1::uuid, construction_since = NOW() WHERE id = $2::uuid`, proj, infra)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `UPDATE infrastructure SET construction_project_id = NULL, construction_since = NULL WHERE id = $1::uuid`, infra)
		_, _ = e.pool.Exec(bg, `DELETE FROM project_members WHERE project_id = $1::uuid`, proj)
		_, _ = e.pool.Exec(bg, `DELETE FROM projects WHERE id = $1::uuid`, proj)
	})
	e.warm()
	e.h.waitNotifyDue(e.ctx)
	msgs := func(uid string) string {
		return e.id(`SELECT COALESCE(string_agg(m.body, ' | '), '') FROM chat_messages m
			JOIN chat_members p ON p.conversation_id = m.conversation_id AND p.user_id = $1::uuid
			WHERE m.body LIKE '%Wiedervorlage fällig%'`, uid)
	}
	for _, c := range []struct {
		name, uid, title string
		want             bool
	}{{"anna offen", e.anna, "Offen", true}, {"bert offen", e.bert, "Offen", true},
		{"anna Bau (Mitglied)", e.anna, "Bau", true}, {"bert Bau", e.bert, "Bau", false}} {
		if has := strings.Contains(msgs(c.uid), c.title+" "+e.sfx); has != c.want {
			t.Errorf("%s: Hinweis %v, erwartet %v", c.name, has, c.want)
		}
	}
}

// „Annehmen“ am Leitstand bei Aufgaben: wie bei Ticket und Störung hauptzuständig, mit
// Verlauf; die bisherige Person bleibt.
func TestAssigneesBoardAcceptTask(t *testing.T) {
	e := newAsgEnv(t)
	task := e.id(`INSERT INTO tasks (title, created_by) VALUES ($1, $2::uuid) RETURNING id::text`, "Zuständige "+e.sfx, e.other)
	_, err := assignees.Save(e.ctx, e.pool, assignees.Task, task, []string{e.anna}, e.other)
	e.must(err)
	r := httptest.NewRequest("POST", "/", nil)
	e.must(e.h.applyGlobalBoardAction(r, GlobalBoardActionInput{Action: "accept", Type: "task", ID: task, AssignedTo: e.bert}, e.bert, nil))
	ids, err := assignees.List(e.ctx, e.pool, assignees.Task, task)
	e.must(err)
	if got := strings.Join(ids, ","); got != e.bert+","+e.anna {
		t.Fatalf("Liste %q", got)
	}
	if st := e.id(`SELECT status::text FROM tasks WHERE id = $1::uuid`, task); st != "in_progress" {
		t.Errorf("Status %s", st)
	}
	if n := e.id(`SELECT COUNT(*)::text FROM record_history WHERE ref_type = 'task' AND ref_id = $1::uuid AND field_name = 'assignees' AND created_by = $2::uuid`, task, e.bert); n != "1" {
		t.Errorf("Verlauf: %s", n)
	}
}

// Anlegen und Ändern über die Dienste der Schnittstelle (Ticket, Störung, Aufgabe): alle
// Zuständigen in Reihenfolge; über der Höchstzahl entsteht nichts.
func TestAssigneesModuleCreate(t *testing.T) {
	e := newAsgEnv(t)
	want := e.anna + "," + e.bert
	list := func(refType, id string) string {
		ids, err := assignees.List(e.ctx, e.pool, refType, id)
		e.must(err)
		return strings.Join(ids, ",")
	}
	title := "Zuständige " + e.sfx

	ts := tickets.NewService(tickets.NewRepository(e.pool))
	tk, err := ts.Create(e.ctx, &tickets.CreateInput{Title: title, Priority: "medium", Assignees: []string{e.anna, e.bert}}, e.other)
	e.must(err)
	if got := list(assignees.Ticket, tk.ID); got != want || e.column(tk.ID) != e.anna {
		t.Errorf("Ticket: %q", got)
	}
	fs := faults.NewService(faults.NewRepository(e.pool), nil)
	f, err := fs.Create(e.ctx, &faults.CreateFaultInput{Title: title, Severity: "medium", Assignees: []string{e.anna, e.bert}}, e.other)
	e.must(err)
	if got := list(assignees.Fault, f.ID); got != want {
		t.Errorf("Störung: %q", got)
	}
	ks := tasks.NewService(tasks.NewRepository(e.pool))
	task, err := ks.Create(e.ctx, &tasks.CreateTaskInput{Title: title, Assignees: []string{e.anna, e.bert}}, e.other)
	e.must(err)
	if got := list(assignees.Task, task.ID); got != want {
		t.Errorf("Aufgabe: %q", got)
	}
	e.must(ks.Update(e.ctx, task.ID, &tasks.UpdateTaskInput{Assignees: []string{e.clara}}))
	if got := list(assignees.Task, task.ID); got != e.clara {
		t.Errorf("Aufgabe geändert: %q", got)
	}

	before := e.id(`SELECT COUNT(*)::text FROM tickets WHERE title = $1`, title)
	var many []string
	for i := 0; i <= assignees.Max; i++ {
		many = append(many, e.user(fmt.Sprintf("asgm%d", i), "viewer", false))
	}
	if _, err := ts.Create(e.ctx, &tickets.CreateInput{Title: title, Priority: "medium", Assignees: many}, e.other); !errors.Is(err, assignees.ErrTooMany) {
		t.Errorf("über der Höchstzahl: %v", err)
	}
	if after := e.id(`SELECT COUNT(*)::text FROM tickets WHERE title = $1`, title); after != before {
		t.Errorf("trotz Ablehnung angelegt: %s -> %s", before, after)
	}
}
