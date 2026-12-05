//go:build integration

package maintenance

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// syncEnv: Benutzer, Anlage und Hilfen für die Abgleich-Tests; räumt alles selbst auf.
type syncEnv struct {
	t     *testing.T
	ctx   context.Context
	pool  *pgxpool.Pool
	repo  *Repository
	svc   *Service
	must  func(error)
	sfx   string
	user  string
	infra string
	tpls  []string
}

func newSyncEnv(t *testing.T) *syncEnv {
	pool := testPool(t)
	e := &syncEnv{t: t, ctx: context.Background(), pool: pool, repo: NewRepository(pool), must: mustT(t),
		sfx: strings.ReplaceAll(time.Now().Format("150405.000000"), ".", "")}
	e.svc = NewService(e.repo)
	e.must(pool.QueryRow(e.ctx, `INSERT INTO users (username, email, password_hash, first_name, last_name, department, phone)
		VALUES ($1::text, $1::text||'@x', 'x', 'Abby', 'Abgleich', '', '') RETURNING id::text`, "ab"+e.sfx).Scan(&e.user))
	e.must(pool.QueryRow(e.ctx, `INSERT INTO infrastructure (name, type) VALUES ('Abgleich '||$1::text, 'building') RETURNING id::text`, e.sfx).Scan(&e.infra))
	t.Cleanup(func() {
		c := context.Background()
		_, _ = pool.Exec(c, `DELETE FROM attachments WHERE ref_type = $1 AND created_by = $2::uuid`, RefChecklistResultImage, e.user)
		_, _ = pool.Exec(c, `DELETE FROM maintenance_tasks WHERE infrastructure_id IN (SELECT id FROM infrastructure WHERE id = $1::uuid OR parent_id = $1::uuid)`, e.infra)
		_, _ = pool.Exec(c, `DELETE FROM maintenance_plans WHERE infrastructure_id = $1::uuid`, e.infra)
		_, _ = pool.Exec(c, `DELETE FROM maintenance_checklist_templates WHERE id = ANY($1::uuid[])`, e.tpls)
		_, _ = pool.Exec(c, `DELETE FROM infrastructure WHERE parent_id = $1::uuid`, e.infra)
		_, _ = pool.Exec(c, `DELETE FROM infrastructure WHERE id = $1::uuid`, e.infra)
		_, _ = pool.Exec(c, `DELETE FROM users WHERE id = $1::uuid`, e.user)
	})
	return e
}

// list legt eine Checkliste mit Abhak-Punkten an und liefert Vorlage und Punkt-Kennungen.
func (e *syncEnv) list(name string, items ...string) (string, []string) {
	e.t.Helper()
	tpl, err := e.repo.CreateTemplate(e.ctx, name+" "+e.sfx, "", e.user)
	e.must(err)
	e.tpls = append(e.tpls, tpl.ID)
	ids := []string{}
	for _, l := range items {
		id, err := e.repo.AddTemplateItem(e.ctx, tpl.ID, &ChecklistItemInput{Label: l, ItemType: "checkbox", Required: true})
		e.must(err)
		ids = append(ids, id)
	}
	return tpl.ID, ids
}

func (e *syncEnv) station(name string) string {
	e.t.Helper()
	var id string
	e.must(e.pool.QueryRow(e.ctx, `INSERT INTO infrastructure (name, type, parent_id) VALUES ($1, 'device', $2::uuid) RETURNING id::text`,
		name+" "+e.sfx, e.infra).Scan(&id))
	return id
}

func (e *syncEnv) plan(name string, round bool, lists []PlanChecklistInput) (string, string) {
	e.t.Helper()
	id, err := e.svc.CreatePlan(e.ctx, &PlanInput{Name: name + " " + e.sfx, InfrastructureID: e.infra, IsRound: round,
		IntervalUnit: UnitWeek, IntervalCount: 1, NextDueAt: time.Now().Format("2006-01-02"), Checklists: lists}, e.user)
	e.must(err)
	p, err := e.repo.GetPlan(e.ctx, id)
	e.must(err)
	if p.OpenTaskID == "" {
		e.t.Fatal("Plan ohne offenen Auftrag")
	}
	return id, p.OpenTaskID
}

func (e *syncEnv) updatePlan(planID string, lists []PlanChecklistInput) error {
	p, err := e.repo.GetPlan(e.ctx, planID)
	e.must(err)
	return e.repo.UpdatePlan(e.ctx, planID, &PlanInput{Name: p.Name, InfrastructureID: e.infra, IsRound: p.IsRound,
		IntervalUnit: p.IntervalUnit, IntervalCount: p.IntervalCount, Checklists: lists})
}

// stepRow: gespeicherte Zeile eines Punkts.
type stepRow struct {
	ID, PlanChecklistID, TemplateID, ItemID, Label string
	Sort, Version                                  int
}

func (e *syncEnv) rows(taskID string) []stepRow {
	e.t.Helper()
	rs, err := e.pool.Query(e.ctx, `SELECT id::text, COALESCE(plan_checklist_id::text,''), COALESCE(template_id::text,''),
			COALESCE(template_item_id::text,''), label, sort_order, version
		FROM maintenance_task_steps WHERE task_id=$1::uuid ORDER BY sort_order, label`, taskID)
	e.must(err)
	defer rs.Close()
	var out []stepRow
	for rs.Next() {
		var s stepRow
		e.must(rs.Scan(&s.ID, &s.PlanChecklistID, &s.TemplateID, &s.ItemID, &s.Label, &s.Sort, &s.Version))
		out = append(out, s)
	}
	e.must(rs.Err())
	return out
}

// byItem: Kennung je (Plan-Checkliste bzw. Vorlage, Vorlagenpunkt).
func byItem(rows []stepRow) map[string]string {
	m := map[string]string{}
	for _, r := range rows {
		k := r.PlanChecklistID
		if k == "" {
			k = "zusatz:" + r.TemplateID
		}
		m[k+"/"+r.ItemID] = r.ID
	}
	return m
}

// is23505: Verletzung eines eindeutigen Index (darf nie an die Oberfläche).
func is23505(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && pe.Code == "23505"
}

// Zwei Geräte öffnen denselben frischen Rundgang gleichzeitig: jeder Punkt genau einmal.
func TestEnsureStepsConcurrent(t *testing.T) {
	e := newSyncEnv(t)
	tpl, _ := e.list("Sicht", "Leckagen", "Schutz", "Ordnung")
	press, saw := e.station("Presse"), e.station("Säge")
	_, task := e.plan("Rundgang", true, []PlanChecklistInput{{TemplateID: tpl, InfrastructureID: press}, {TemplateID: tpl, InfrastructureID: saw}})

	for run := 0; run < 10; run++ {
		_, err := e.pool.Exec(e.ctx, `DELETE FROM maintenance_task_steps WHERE task_id=$1::uuid`, task)
		e.must(err)
		start := make(chan struct{})
		errs := make([]error, 2)
		var wg sync.WaitGroup
		for g := 0; g < 2; g++ {
			wg.Add(1)
			go func(g int) {
				defer wg.Done()
				<-start
				errs[g] = e.repo.EnsureSteps(e.ctx, task)
			}(g)
		}
		close(start)
		wg.Wait()
		for g, err := range errs {
			if err != nil {
				t.Fatalf("Durchlauf %d, Gerät %d: %v", run, g, err)
			}
		}
		var total, distinct int
		e.must(e.pool.QueryRow(e.ctx, `SELECT COUNT(*), COUNT(DISTINCT (plan_checklist_id, template_item_id))
			FROM maintenance_task_steps WHERE task_id=$1::uuid`, task).Scan(&total, &distinct))
		if total != 6 || distinct != 6 {
			t.Fatalf("Durchlauf %d: %d Punkte, %d verschiedene – erwartet je 6", run, total, distinct)
		}
	}
}

// Planänderungen an einem unberührten Auftrag: vorhandene Punkte behalten ihre Kennung,
// neue kommen dazu, entfernte gehen; Zusatz-Checklisten bleiben stehen.
func TestEnsureStepsKeepsIDs(t *testing.T) {
	e := newSyncEnv(t)
	tplA, itemsA := e.list("Presse", "Öl", "Filter", "Riemen")
	tplZ, _ := e.list("Zusatz", "Foto Typenschild", "Notiz")
	planID, task := e.plan("Wartung", false, []PlanChecklistInput{{TemplateID: tplA}})

	e.must(e.repo.EnsureSteps(e.ctx, task))
	first := e.rows(task)
	if len(first) != 3 {
		t.Fatalf("erster Abgleich: %d Punkte, erwartet 3", len(first))
	}
	if n, err := e.repo.AddTemplateSteps(e.ctx, task, tplZ); err != nil || n != 2 {
		t.Fatalf("Zusatz-Checkliste: %d / %v", n, err)
	}
	withExtra := byItem(e.rows(task))
	before := byItem(first)

	// Punkt dazu, ein anderer entfernt, einer umbenannt
	newItem, err := e.repo.AddTemplateItem(e.ctx, tplA, &ChecklistItemInput{Label: "Kette", ItemType: "checkbox"})
	e.must(err)
	e.must(e.repo.DeleteTemplateItem(e.ctx, itemsA[1]))
	e.must(e.repo.UpdateTemplateItem(e.ctx, itemsA[2], &ChecklistItemInput{Label: "Keilriemen", ItemType: "checkbox", Required: true}))
	e.must(e.repo.EnsureSteps(e.ctx, task))
	after := e.rows(task)
	got := byItem(after)
	pcl := first[0].PlanChecklistID
	for _, it := range []string{itemsA[0], itemsA[2]} {
		if got[pcl+"/"+it] != before[pcl+"/"+it] {
			t.Fatalf("Punkt %s: Kennung %q → %q", it, before[pcl+"/"+it], got[pcl+"/"+it])
		}
	}
	if _, ok := got[pcl+"/"+itemsA[1]]; ok {
		t.Fatal("entfernter Punkt noch am Auftrag")
	}
	if got[pcl+"/"+newItem] == "" {
		t.Fatal("neuer Punkt fehlt")
	}
	for k, id := range withExtra {
		if strings.HasPrefix(k, "zusatz:") && got[k] != id {
			t.Fatalf("Zusatz-Checkliste verändert: %s %q → %q", k, id, got[k])
		}
	}
	if len(after) != 5 {
		t.Fatalf("nach Abgleich %d Punkte, erwartet 5 (3 Plan, 2 Zusatz)", len(after))
	}
	for _, s := range after {
		if s.ItemID == itemsA[2] && s.Label != "Keilriemen" {
			t.Fatalf("Beschriftung nicht nachgezogen: %q", s.Label)
		}
		if s.Version != 0 {
			t.Fatalf("Abgleich hat die Version erhöht: %+v", s)
		}
	}
	// zweiter Abgleich ohne Änderung: alles gleich
	e.must(e.repo.EnsureSteps(e.ctx, task))
	if again := e.rows(task); fmt.Sprint(again) != fmt.Sprint(after) {
		t.Fatalf("zweiter Abgleich ändert:\n%v\n%v", after, again)
	}

	// Checkliste ganz aus dem Plan: ihre Punkte gehen, die Zusatz-Checkliste bleibt
	tplB, _ := e.list("Kontrolle", "Sicht")
	e.must(e.updatePlan(planID, []PlanChecklistInput{{TemplateID: tplB}}))
	rest := e.rows(task)
	if len(rest) != 3 {
		t.Fatalf("nach Tausch der Checkliste %d Punkte, erwartet 3 (1 Plan, 2 Zusatz): %v", len(rest), rest)
	}
	for _, s := range rest {
		if s.TemplateID == tplA {
			t.Fatalf("Punkt der entfernten Checkliste noch da: %+v", s)
		}
		if s.TemplateID == tplZ && got["zusatz:"+tplZ+"/"+s.ItemID] != s.ID {
			t.Fatalf("Zusatz-Checkliste verändert: %+v", s)
		}
	}
	if rest[0].TemplateID != tplB {
		t.Fatalf("Plan-Punkt steht nicht vor der Zusatz-Checkliste: %v", rest)
	}
}

// Ist am Auftrag etwas erfasst (Wert, Haken oder Foto), bleibt die Liste wie sie ist.
func TestEnsureStepsTouchedStable(t *testing.T) {
	for _, how := range []string{"Haken", "Foto"} {
		t.Run(how, func(t *testing.T) {
			e := newSyncEnv(t)
			tplA, itemsA := e.list("Presse "+how, "Öl", "Filter")
			tplB, _ := e.list("Neu "+how, "Sicht")
			planID, task := e.plan("Wartung "+how, false, []PlanChecklistInput{{TemplateID: tplA}})
			e.must(e.repo.EnsureSteps(e.ctx, task))
			first := e.rows(task)
			if how == "Haken" {
				_, err := e.repo.SaveStep(e.ctx, task, first[0].ID, "", true, e.user)
				e.must(err)
			} else {
				_, err := e.pool.Exec(e.ctx, `INSERT INTO attachments (ref_type, ref_id, filename, filepath, mimetype, created_by)
					VALUES ($1, $2::uuid, 'f.jpg', 'maint_check_result/x/f.jpg', 'image/jpeg', $3::uuid)`, RefChecklistResultImage, first[0].ID, e.user)
				e.must(err)
			}
			_, err := e.repo.AddTemplateItem(e.ctx, tplA, &ChecklistItemInput{Label: "Kette", ItemType: "checkbox"})
			e.must(err)
			e.must(e.repo.DeleteTemplateItem(e.ctx, itemsA[1]))
			e.must(e.updatePlan(planID, []PlanChecklistInput{{TemplateID: tplA}, {TemplateID: tplB}}))
			e.must(e.repo.EnsureSteps(e.ctx, task))
			if after := e.rows(task); fmt.Sprint(after) != fmt.Sprint(first) {
				t.Fatalf("Liste nach Erfassen verändert:\nvorher %v\nnachher %v", first, after)
			}
		})
	}
}

// Fälligkeit verschoben, unberührt: Station mit Monatstakt kommt dazu bzw. geht wieder.
func TestEnsureStepsDueChange(t *testing.T) {
	e := newSyncEnv(t)
	always, _ := e.list("Immer", "Sicht", "Ordnung")
	monthly, _ := e.list("Monatlich", "Seil")
	press, crane := e.station("Presse"), e.station("Kran")
	planID, task := e.plan("Rundgang", true, []PlanChecklistInput{
		{TemplateID: always, InfrastructureID: press},
		{TemplateID: monthly, InfrastructureID: crane, RhythmUnit: UnitMonth, RhythmCount: 1}})
	// Kran vor einer Woche geprüft: heute nicht fällig
	_, err := e.pool.Exec(e.ctx, `UPDATE maintenance_plan_checklists SET last_done_at = NOW() - interval '7 days'
		WHERE plan_id=$1::uuid AND template_id=$2::uuid`, planID, monthly)
	e.must(err)

	e.must(e.repo.EnsureSteps(e.ctx, task))
	first := e.rows(task)
	if len(first) != 2 {
		t.Fatalf("heute fällig: %d Punkte, erwartet 2 (ohne Kran)", len(first))
	}
	e.must(e.svc.UpdateDueDate(e.ctx, task, time.Now().AddDate(0, 0, 40)))
	e.must(e.repo.EnsureSteps(e.ctx, task))
	later := e.rows(task)
	if len(later) != 3 || later[2].TemplateID != monthly {
		t.Fatalf("in 40 Tagen: %v, erwartet 3 mit Kran am Ende", later)
	}
	if later[0].ID != first[0].ID || later[1].ID != first[1].ID {
		t.Fatal("Punkte der täglichen Station haben neue Kennungen")
	}
	e.must(e.svc.UpdateDueDate(e.ctx, task, time.Now()))
	e.must(e.repo.EnsureSteps(e.ctx, task))
	if back := e.rows(task); fmt.Sprint(back) != fmt.Sprint(first) {
		t.Fatalf("zurück auf heute: %v, erwartet %v", back, first)
	}
}

// Dieselbe Checkliste zweimal gleichzeitig anhängen: einmal am Auftrag, der zweite Aufruf
// bekommt den Satz für Anwender, nie die Verletzung des eindeutigen Index.
func TestAddTemplateStepsTwice(t *testing.T) {
	e := newSyncEnv(t)
	tpl, _ := e.list("Zusatz", "Typenschild", "Notiz", "Foto")
	adhoc, err := e.svc.CreateTask(e.ctx, &CreateTaskInput{Title: "Sonder " + e.sfx, InfrastructureID: e.infra}, e.user)
	e.must(err)
	for run := 0; run < 10; run++ {
		_, err := e.pool.Exec(e.ctx, `DELETE FROM maintenance_task_steps WHERE task_id=$1::uuid`, adhoc.ID)
		e.must(err)
		start := make(chan struct{})
		errs := make([]error, 2)
		var wg sync.WaitGroup
		for g := 0; g < 2; g++ {
			wg.Add(1)
			go func(g int) {
				defer wg.Done()
				<-start
				_, errs[g] = e.repo.AddTemplateSteps(e.ctx, adhoc.ID, tpl)
			}(g)
		}
		close(start)
		wg.Wait()
		ok, refused := 0, 0
		for _, err := range errs {
			switch {
			case err == nil:
				ok++
			case is23505(err):
				t.Fatalf("Durchlauf %d: Index-Verletzung an der Oberfläche: %v", run, err)
			case IsInputError(err) && strings.Contains(err.Error(), "Diese Checkliste ist schon am Auftrag"):
				refused++
			default:
				t.Fatalf("Durchlauf %d: %v", run, err)
			}
		}
		if ok != 1 || refused != 1 {
			t.Fatalf("Durchlauf %d: %d gelungen, %d abgelehnt – erwartet je 1", run, ok, refused)
		}
		if n := len(e.rows(adhoc.ID)); n != 3 {
			t.Fatalf("Durchlauf %d: %d Punkte, erwartet 3", run, n)
		}
	}
}

// Dieselbe Checkliste als Zusatz und später auch am Plan (Befund M4): Der Abgleich bricht nie ab,
// beide Fassungen stehen nebeneinander; entfällt sie am Plan wieder, bleibt der Zusatz.
func TestEnsureStepsPlanAndExtra(t *testing.T) {
	e := newSyncEnv(t)
	tplA, _ := e.list("Presse", "Öl")
	tplT, _ := e.list("Typenschild", "Lesbar", "Fest")
	planID, task := e.plan("Wartung", false, []PlanChecklistInput{{TemplateID: tplA}})
	e.must(e.repo.EnsureSteps(e.ctx, task))
	_, err := e.repo.AddTemplateSteps(e.ctx, task, tplT)
	e.must(err)
	extra := map[string]string{}
	for _, s := range e.rows(task) {
		if s.PlanChecklistID == "" {
			extra[s.ItemID] = s.ID
		}
	}

	if err := e.updatePlan(planID, []PlanChecklistInput{{TemplateID: tplA}, {TemplateID: tplT}}); err != nil {
		t.Fatalf("Checkliste am Plan dazu: %v (23505: %v)", err, is23505(err))
	}
	e.must(e.repo.EnsureSteps(e.ctx, task))
	both := e.rows(task)
	if len(both) != 5 {
		t.Fatalf("Plan und Zusatz: %d Punkte, erwartet 5: %v", len(both), both)
	}
	// Reihenfolge: Plan A, Plan T, dann der Zusatz
	if both[0].TemplateID != tplA || both[1].PlanChecklistID == "" || both[3].PlanChecklistID != "" || both[4].PlanChecklistID != "" {
		t.Fatalf("Reihenfolge: %v", both)
	}

	if err := e.updatePlan(planID, []PlanChecklistInput{{TemplateID: tplA}}); err != nil {
		t.Fatalf("Checkliste am Plan wieder weg: %v (23505: %v)", err, is23505(err))
	}
	e.must(e.repo.EnsureSteps(e.ctx, task))
	rest := e.rows(task)
	if len(rest) != 3 {
		t.Fatalf("nach Entfernen: %d Punkte, erwartet 3: %v", len(rest), rest)
	}
	for _, s := range rest[1:] {
		if s.PlanChecklistID != "" || extra[s.ItemID] != s.ID {
			t.Fatalf("Zusatz verändert: %+v", s)
		}
	}
}
