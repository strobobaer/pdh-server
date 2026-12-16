//go:build integration

package maintenance

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// roService: Dienst über einen Pool, der nur lesen darf (wie am Spiegel).
func (e *syncEnv) roService() *Service {
	e.t.Helper()
	cfg, err := pgxpool.ParseConfig(os.Getenv("PDH_TEST_DSN"))
	e.must(err)
	cfg.ConnConfig.RuntimeParams["default_transaction_read_only"] = "on"
	ro, err := pgxpool.NewWithConfig(e.ctx, cfg)
	e.must(err)
	e.t.Cleanup(ro.Close)
	return NewService(NewRepository(ro))
}

// rowCount: gespeicherte Punkte des Auftrags.
func (e *syncEnv) rowCount(taskID string) int {
	e.t.Helper()
	var n int
	e.must(e.pool.QueryRow(e.ctx, `SELECT COUNT(*) FROM maintenance_task_steps WHERE task_id=$1::uuid`, taskID).Scan(&n))
	return n
}

// addPlanChecklist hängt eine Checkliste am Plan an, ohne die Aufträge abzugleichen (wie ein Stand, den
// der nächste Abgleich erst nachzieht).
func (e *syncEnv) addPlanChecklist(planID, tpl string, sort int) {
	e.t.Helper()
	_, err := e.pool.Exec(e.ctx, `INSERT INTO maintenance_plan_checklists (plan_id, template_id, sort_order, rhythm_unit, rhythm_count)
		VALUES ($1::uuid, $2::uuid, $3, 'always', 1)`, planID, tpl, sort)
	e.must(err)
}

// aliasCleanup: Aliase, die auf Punkte dieses Auftrags zeigen, nach dem Test entfernen.
func (e *syncEnv) aliasCleanup(taskID string, extra ...string) {
	e.t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM app_id_aliases WHERE target_type = 'maintenance_step'
			AND (target_id IN (SELECT id FROM maintenance_task_steps WHERE task_id = $1::uuid) OR id = ANY($2::uuid[]))`, taskID, extra)
	})
}

// stepKey: alles, was die Ansicht von einem Punkt zeigt (ohne Kennung).
func stepKey(s *TaskStep) string {
	f := func(p *float64) string {
		if p == nil {
			return "-"
		}
		return fmt.Sprint(*p)
	}
	return fmt.Sprintf("%s|%s|%s|%s|%s|%s|%d|%s|%s|%s|%v|%s|%s|%s|%s|%s|%v",
		s.PlanChecklistID, s.TemplateID, s.TemplateItemID, s.StationInfraID, s.StationName, s.ChecklistName, s.SortOrder,
		s.Label, s.Description, s.ItemType, s.Required, s.Unit, f(s.TargetValue), f(s.MinValue), f(s.MaxValue), s.Value, s.Done)
}

// viewMatchesEnsure: Die Vorschau schreibt nichts und zeigt genau das, was der Abgleich danach speichert –
// gleiche Punkte, gleiche Reihenfolge, gleiche Stationen; vorhandene Punkte mit ihrer Kennung, fehlende
// mit der Vorschau-Kennung ihres Plan-Punkts.
func (e *syncEnv) viewMatchesEnsure(taskID string) []*TaskStep {
	e.t.Helper()
	before := fmt.Sprint(e.rows(taskID))
	view, err := e.svc.Steps(e.ctx, taskID)
	e.must(err)
	if now := fmt.Sprint(e.rows(taskID)); now != before {
		e.t.Fatalf("Ansehen hat geschrieben:\nvorher  %s\nnachher %s", before, now)
	}
	e.must(e.repo.EnsureSteps(e.ctx, taskID))
	after, err := e.repo.Steps(e.ctx, taskID)
	e.must(err)
	if len(view) != len(after) {
		e.t.Fatalf("Vorschau %d Punkte, nach dem Abgleich %d:\n%s\n%s", len(view), len(after), dumpSteps(view), dumpSteps(after))
	}
	for i := range view {
		v, a := view[i], after[i]
		if stepKey(v) != stepKey(a) {
			e.t.Fatalf("Punkt %d weicht ab:\nVorschau %s\nAbgleich %s\n\n%s\n%s", i, stepKey(v), stepKey(a), dumpSteps(view), dumpSteps(after))
		}
		if pcl, item, ok := ParseStepRef(v.ID); ok {
			if pcl != a.PlanChecklistID || item != a.TemplateItemID || isStepRef(a.ID) {
				e.t.Fatalf("Punkt %d: Vorschau-Kennung %s passt nicht zu %+v", i, v.ID, *a)
			}
		} else if v.ID != a.ID {
			e.t.Fatalf("Punkt %d: Kennung %s, nach dem Abgleich %s", i, v.ID, a.ID)
		}
		if v.TaskID != taskID || len(v.RefImages) != len(a.RefImages) {
			e.t.Fatalf("Punkt %d: Auftrag %q, Bilder %d/%d", i, v.TaskID, len(v.RefImages), len(a.RefImages))
		}
	}
	// danach zeigt die Ansicht die gespeicherten Punkte
	again, err := e.svc.Steps(e.ctx, taskID)
	e.must(err)
	if dumpSteps(again) != dumpSteps(after) {
		e.t.Fatalf("Ansicht nach dem Abgleich:\n%s\n%s", dumpSteps(again), dumpSteps(after))
	}
	return view
}

// isStepRef: ist die Kennung eine Vorschau-Kennung?
func isStepRef(id string) bool { _, _, ok := ParseStepRef(id); return ok }

func dumpSteps(ss []*TaskStep) string {
	var b strings.Builder
	for _, s := range ss {
		fmt.Fprintf(&b, "  %s %s\n", s.ID, stepKey(s))
	}
	return b.String()
}

// Am Spiegel (Pool nur lesen): Ein frischer Plan-Auftrag zeigt alle Punkte mit Vorschau-Kennung, ohne Fehler
// und ohne eine Zeile anzulegen.
func TestStepsViewReadOnly(t *testing.T) {
	e := newSyncEnv(t)
	tpl, items := e.list("Sicht", "Leckagen", "Schutz")
	press, saw := e.station("Presse"), e.station("Säge")
	_, task := e.plan("Rundgang", true, []PlanChecklistInput{{TemplateID: tpl, InfrastructureID: press}, {TemplateID: tpl, InfrastructureID: saw}})
	if n := e.rowCount(task); n != 0 {
		t.Fatalf("vorher %d Zeilen", n)
	}
	steps, err := e.roService().Steps(e.ctx, task)
	if err != nil {
		t.Fatalf("Ansehen am Spiegel: %v", err)
	}
	if len(steps) != 4 {
		t.Fatalf("%d Punkte, erwartet 4", len(steps))
	}
	stations := map[string]int{}
	for _, s := range steps {
		pcl, item, ok := ParseStepRef(s.ID)
		if !ok || pcl != s.PlanChecklistID || item != s.TemplateItemID || s.ID != StepRef(s.PlanChecklistID, s.TemplateItemID) {
			t.Fatalf("keine Vorschau-Kennung: %+v", *s)
		}
		if s.TaskID != task || (item != items[0] && item != items[1]) {
			t.Fatalf("Punkt: %+v", *s)
		}
		stations[s.StationInfraID]++
	}
	if stations[press] != 2 || stations[saw] != 2 {
		t.Fatalf("Stationen: %v", stations)
	}
	if n := e.rowCount(task); n != 0 {
		t.Fatalf("nachher %d Zeilen", n)
	}
}

// Vorschau und Abgleich rechnen gleich – in allen Lagen, die der Abgleich kennt.
func TestStepsViewMatchesEnsure(t *testing.T) {
	t.Run("frisch, Rundgang", func(t *testing.T) {
		e := newSyncEnv(t)
		tpl, _ := e.list("Sicht", "Leckagen", "Schutz", "Ordnung")
		press, saw := e.station("Presse"), e.station("Säge")
		_, task := e.plan("Rundgang", true, []PlanChecklistInput{{TemplateID: tpl, InfrastructureID: press}, {TemplateID: tpl, InfrastructureID: saw}})
		view := e.viewMatchesEnsure(task)
		for _, s := range view {
			if !isStepRef(s.ID) {
				t.Fatalf("frischer Auftrag mit gespeicherter Kennung: %+v", *s)
			}
		}
	})
	t.Run("Vorlage geändert, Zusatz rückt nach hinten", func(t *testing.T) {
		e := newSyncEnv(t)
		tplA, itemsA := e.list("Presse", "Öl", "Filter", "Kette")
		tplB, _ := e.list("Hydraulik", "Druck", "Schläuche")
		tplZ, _ := e.list("Zusatz", "Notiz", "Foto")
		planID, task := e.plan("Wartung", false, []PlanChecklistInput{{TemplateID: tplA}})
		e.must(e.repo.EnsureSteps(e.ctx, task))
		_, err := e.repo.AddTemplateSteps(e.ctx, task, tplZ)
		e.must(err)
		_, err = e.repo.AddTemplateItem(e.ctx, tplA, &ChecklistItemInput{Label: "Neu", ItemType: "number", Unit: "bar", MinValue: ptrF(1), MaxValue: ptrF(5)})
		e.must(err)
		e.must(e.repo.UpdateTemplateItem(e.ctx, itemsA[0], &ChecklistItemInput{Label: "Ölstand", ItemType: "checkbox", Required: true}))
		e.must(e.repo.DeleteTemplateItem(e.ctx, itemsA[1]))
		e.addPlanChecklist(planID, tplB, 20)
		view := e.viewMatchesEnsure(task)
		refs := 0
		for _, s := range view {
			if isStepRef(s.ID) {
				refs++
			}
		}
		if refs != 3 { // Neu, Druck, Schläuche
			t.Fatalf("%d Vorschau-Kennungen, erwartet 3:\n%s", refs, dumpSteps(view))
		}
	})
	t.Run("Zusatz geht im Plan auf, unberührt", func(t *testing.T) {
		e := newSyncEnv(t)
		tplA, _ := e.list("Presse", "Öl")
		tplT, _ := e.list("Typenschild", "Lesbar", "Fest")
		planID, task := e.plan("Wartung", false, []PlanChecklistInput{{TemplateID: tplA}})
		e.must(e.repo.EnsureSteps(e.ctx, task))
		_, err := e.repo.AddTemplateSteps(e.ctx, task, tplT)
		e.must(err)
		e.addPlanChecklist(planID, tplT, 20)
		e.viewMatchesEnsure(task)
	})
	t.Run("Zusatz geht im Plan auf, berührt", func(t *testing.T) {
		e := newSyncEnv(t)
		tplA, _ := e.list("Presse", "Öl")
		tplT, itemsT := e.list("Typenschild", "Lesbar", "Fest")
		planID, task := e.plan("Wartung", false, []PlanChecklistInput{{TemplateID: tplA}})
		e.must(e.repo.EnsureSteps(e.ctx, task))
		_, err := e.repo.AddTemplateSteps(e.ctx, task, tplT)
		e.must(err)
		_, err = e.repo.SaveStep(e.ctx, task, rowOfItem(e.rows(task), itemsT[1]).ID, "", true, e.user)
		e.must(err)
		e.addPlanChecklist(planID, tplT, 20)
		_, err = e.repo.AddTemplateItem(e.ctx, tplA, &ChecklistItemInput{Label: "Neu (berührt: kommt nicht dazu)", ItemType: "checkbox"})
		e.must(err)
		e.viewMatchesEnsure(task)
	})
	t.Run("Altbestand doppelt, Zusatz ausgefüllt", func(t *testing.T) {
		e := newSyncEnv(t)
		tplA, _ := e.list("Presse", "Öl")
		tplT, itemsT := e.list("Typenschild", "Lesbar", "Fest")
		_, task := e.plan("Wartung", false, []PlanChecklistInput{{TemplateID: tplA}, {TemplateID: tplT}})
		e.must(e.repo.EnsureSteps(e.ctx, task))
		e.aliasCleanup(task)
		_, err := e.pool.Exec(e.ctx, `INSERT INTO maintenance_task_steps (task_id, template_id, template_item_id, checklist_name,
				sort_order, label, item_type, value, done) VALUES ($1::uuid, $2::uuid, $3::uuid, 'alt', 3001, 'Lesbar', 'checkbox', 'erledigt', true)`,
			task, tplT, itemsT[0])
		e.must(err)
		e.viewMatchesEnsure(task)
	})
	t.Run("Altbestand doppelt, Plan ausgefüllt", func(t *testing.T) {
		e := newSyncEnv(t)
		tplA, _ := e.list("Presse", "Öl")
		tplT, itemsT := e.list("Typenschild", "Lesbar", "Fest")
		_, task := e.plan("Wartung", false, []PlanChecklistInput{{TemplateID: tplA}, {TemplateID: tplT}})
		e.must(e.repo.EnsureSteps(e.ctx, task))
		e.aliasCleanup(task)
		_, err := e.repo.SaveStep(e.ctx, task, rowOfItem(e.rows(task), itemsT[0]).ID, "", true, e.user)
		e.must(err)
		_, err = e.pool.Exec(e.ctx, `INSERT INTO maintenance_task_steps (task_id, template_id, template_item_id, checklist_name,
				sort_order, label, item_type) VALUES ($1::uuid, $2::uuid, $3::uuid, 'alt', 3001, 'Lesbar', 'checkbox')`,
			task, tplT, itemsT[0])
		e.must(err)
		e.viewMatchesEnsure(task)
	})
}

func ptrF(f float64) *float64 { return &f }

// Vorschau-Kennungen beim Speichern: Der erste Punkt legt die Liste an, die Antwort trägt die echte
// Kennung; ein zweites Gerät mit derselben Vorschau-Kennung trifft dieselbe Zeile. Entfernte Punkte,
// fremde und kaputte Kennungen werden abgewiesen, ohne an einem anderen Auftrag etwas anzulegen.
func TestStepRefResolve(t *testing.T) {
	e := newSyncEnv(t)
	tpl, items := e.list("Presse", "Öl", "Filter", "Kette")
	_, task := e.plan("Wartung", false, []PlanChecklistInput{{TemplateID: tpl}})
	tplO, itemsO := e.list("Andere", "Riemen")
	_, taskO := e.plan("Andere", false, []PlanChecklistInput{{TemplateID: tplO}})

	view, err := e.svc.Steps(e.ctx, task)
	e.must(err)
	ref := map[string]string{}
	for _, s := range view {
		ref[s.TemplateItemID] = s.ID
	}
	if len(ref) != 3 || !isStepRef(ref[items[0]]) {
		t.Fatalf("Vorschau: %s", dumpSteps(view))
	}
	viewO, err := e.svc.Steps(e.ctx, taskO)
	e.must(err)
	if len(viewO) != 1 {
		t.Fatalf("anderer Auftrag: %s", dumpSteps(viewO))
	}
	e.must(e.repo.DeleteTemplateItem(e.ctx, items[1])) // „Filter“ entfällt, bevor jemand speichert

	s, err := e.svc.SaveStep(e.ctx, task, ref[items[0]], "", true, e.user)
	e.must(err)
	if isStepRef(s.ID) || !s.Done {
		t.Fatalf("Antwort: %+v", *s)
	}
	rows := e.rows(task)
	if len(rows) != 2 || rowOfItem(rows, items[0]).ID != s.ID {
		t.Fatalf("angelegt: %v (Antwort %s)", rows, s.ID)
	}
	// zweites Gerät, dieselbe Vorschau-Kennung: dieselbe Zeile – derselbe Wert gilt; ein anderer Wert einer
	// anderen Person ist ein Konflikt (ohne Version, Schlusskorrektur W1: die eigene Berichtigung ginge durch)
	s2, err := e.svc.SaveStep(e.ctx, task, ref[items[0]], "", true, e.user)
	e.must(err)
	if s2.ID != s.ID || !s2.Done || len(e.rows(task)) != 2 {
		t.Fatalf("zweites Gerät: %+v, %v", *s2, e.rows(task))
	}
	other := e.person("Otto", "Zweitgerät")
	var conflict *StepConflict
	if _, err := e.svc.SaveStep(e.ctx, task, ref[items[0]], "", false, other); !errors.As(err, &conflict) || conflict.Current.ID != s.ID {
		t.Fatalf("zweites Gerät, anderer Wert: %v", err)
	}
	s3, err := e.svc.SaveStep(e.ctx, task, ref[items[2]], "", true, e.user)
	e.must(err)
	if s3.ID != rowOfItem(e.rows(task), items[2]).ID {
		t.Fatalf("Kette: %+v", *s3)
	}
	// entfernter Punkt
	if _, err := e.svc.SaveStep(e.ctx, task, ref[items[1]], "", true, e.user); !errors.Is(err, ErrStepGone) {
		t.Fatalf("entfernter Punkt: %v", err)
	}
	beforeO := e.rowCount(taskO)
	notFound := map[string]string{
		"fremde Kennung":                     "0190f5a3-0000-7000-8000-000000000001",
		"Vorschau eines anderen Plans":       viewO[0].ID,
		"Plan-Checkliste mit fremdem Punkt":  StepRef(s.PlanChecklistID, itemsO[0]),
		"Plan-Checkliste unbekannt":          StepRef("0190f5a3-0000-7000-8000-000000000002", items[0]),
		"kaputt":                             "kaputt",
		"kaputte Vorschau":                   s.PlanChecklistID + ".x",
		"leer nach Punkt":                    s.PlanChecklistID + ".",
		"drei Teile":                         StepRef(s.PlanChecklistID, items[0]) + "." + items[0],
		"Punkt des anderen Auftrags (echte)": "",
	}
	e.must(e.repo.EnsureSteps(e.ctx, taskO))
	notFound["Punkt des anderen Auftrags (echte)"] = e.rows(taskO)[0].ID
	beforeO = e.rowCount(taskO)
	for name, id := range notFound {
		if _, err := e.svc.SaveStep(e.ctx, task, id, "", true, e.user); !errors.Is(err, ErrStepNotFound) {
			t.Errorf("%s (%s): %v", name, id, err)
		}
	}
	if n := e.rowCount(taskO); n != beforeO {
		t.Fatalf("am anderen Auftrag angelegt: %d → %d", beforeO, n)
	}
	if n := len(e.rows(task)); n != 2 {
		t.Fatalf("Punkte am Auftrag: %d", n)
	}
	// ein Alias auf einen Punkt eines anderen Auftrags führt nicht dorthin
	alias := "0190f5a3-0000-7000-8000-0000000000a1"
	e.aliasCleanup(task, alias)
	_, err = e.pool.Exec(e.ctx, `INSERT INTO app_id_aliases (id, target_type, target_id) VALUES ($1::uuid, 'maintenance_step', $2::uuid)`,
		alias, e.rows(taskO)[0].ID)
	e.must(err)
	if _, err := e.repo.ResolveStep(e.ctx, task, alias); !errors.Is(err, ErrStepNotFound) {
		t.Fatalf("Alias auf fremden Auftrag: %v", err)
	}
}

// Fällt beim Aufgehen einer Zusatz-Checkliste ein doppelter leerer Punkt weg, bleibt seine Kennung über
// einen Alias auflösbar (wie in Migration 256) – auch ein älterer Alias auf ihn zeigt danach auf den
// verbleibenden Punkt.
func TestAdoptAliasResolves(t *testing.T) {
	for _, filled := range []string{"Zusatz", "Plan"} {
		t.Run(filled+" ausgefüllt", func(t *testing.T) {
			e := newSyncEnv(t)
			tplA, _ := e.list("Presse", "Öl")
			tplT, itemsT := e.list("Typenschild", "Lesbar", "Fest")
			_, task := e.plan("Wartung", false, []PlanChecklistInput{{TemplateID: tplA}, {TemplateID: tplT}})
			e.must(e.repo.EnsureSteps(e.ctx, task))
			plan := rowOfItem(e.rows(task), itemsT[0]).ID
			if filled == "Plan" {
				_, err := e.repo.SaveStep(e.ctx, task, plan, "", true, e.user)
				e.must(err)
			}
			var extra string
			e.must(e.pool.QueryRow(e.ctx, `INSERT INTO maintenance_task_steps (task_id, template_id, template_item_id, checklist_name,
					sort_order, label, item_type, value, done) VALUES ($1::uuid, $2::uuid, $3::uuid, 'alt', 3001, 'Lesbar', 'checkbox', $4, $5)
					RETURNING id::text`, task, tplT, itemsT[0], map[bool]string{true: "erledigt"}[filled == "Zusatz"], filled == "Zusatz").Scan(&extra))
			loser, winner := plan, extra
			if filled == "Plan" {
				loser, winner = extra, plan
			}
			older := "0190f5a3-0000-7000-8000-0000000000b1" // Alias aus Migration 256 auf den späteren Verlierer
			e.aliasCleanup(task, older, loser)
			_, err := e.pool.Exec(e.ctx, `INSERT INTO app_id_aliases (id, target_type, target_id) VALUES ($1::uuid, 'maintenance_step', $2::uuid)`, older, loser)
			e.must(err)
			e.must(e.repo.EnsureSteps(e.ctx, task))
			if rowOfItem(e.rows(task), itemsT[0]).ID != winner || templateCount(e.rows(task), tplT) != 2 {
				t.Fatalf("nach dem Abgleich: %v", e.rows(task))
			}
			for _, id := range []string{loser, older} {
				got, err := e.repo.ResolveStep(e.ctx, task, id)
				if err != nil || got != winner {
					t.Fatalf("Kennung %s → %q (%v), erwartet %s", id, got, err, winner)
				}
			}
			s, err := e.svc.SaveStep(e.ctx, task, loser, "", true, e.user)
			e.must(err)
			if s.ID != winner {
				t.Fatalf("Speichern über die alte Kennung traf %s", s.ID)
			}
		})
	}
}

// Eine vor Ort angehängte Checkliste, die zum Plan gehört, gleicht erst ab: Steht sie schon (fällig) im
// Plan, ist sie „schon am Auftrag“ – auch wenn der Auftrag noch nie geöffnet wurde.
func TestAddTemplateStepsEnsuresFirst(t *testing.T) {
	e := newSyncEnv(t)
	tplA, _ := e.list("Presse", "Öl", "Filter")
	_, task := e.plan("Wartung", false, []PlanChecklistInput{{TemplateID: tplA}})
	if _, err := e.repo.AddTemplateSteps(e.ctx, task, tplA); !IsInputError(err) || !strings.Contains(err.Error(), "Diese Checkliste ist schon am Auftrag") {
		t.Fatalf("Checkliste des Plans als Zusatz: %v", err)
	}
	rows := e.rows(task)
	if len(rows) != 2 {
		t.Fatalf("Punkte: %v", rows)
	}
	for _, r := range rows {
		if r.PlanChecklistID == "" {
			t.Fatalf("Zusatzzeile angelegt: %+v", r)
		}
	}
}
