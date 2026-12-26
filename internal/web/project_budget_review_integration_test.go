//go:build integration

// Projektbudget: Befunde der zweiten Prüfung zu 0.82.430.
package web

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"pdh/internal/core/masterdata"
	"pdh/internal/modules/inventory"
)

// 1: Titel nur von sichtbaren Aufgaben und Wartungen.
func TestBudgetNoHiddenTitles(t *testing.T) {
	e := newBudgetEnv(t)
	boss := e.person("budtit", append(e.boss(e.dA), "tasks.view@"+e.dA)...)
	blind := e.person("budtitb", e.boss(e.dA)...) // ohne „Aufgaben ansehen“
	viewer := e.person("budtitv", "projects.view@"+e.dA, "projects.budget_view@"+e.dA, "inventory.view@"+e.dA, "timetracking.view_all@"+e.dA, "tasks.view@"+e.dA)
	e.warm()
	e.exec(`UPDATE tasks SET title = 'Verborgene Aufgabe', infrastructure_id = $2::uuid WHERE id = $1::uuid`, e.task2, e.plant("BUD-fremd ", e.dB))
	e.book(inventory.MovementOut, e.part, 1, e.maint, e.task2, "")
	e.book(inventory.MovementOut, e.part, 1, e.maint, e.task, "")
	e.entry(e.person("Anna"), "task", e.task2, 10, "")
	if html := e.box(blind); strings.Contains(html, "Verborgene Aufgabe") || strings.Contains(html, "Lager tauschen") {
		t.Errorf("ohne Leserecht:\n%s", html)
	}
	e.entry(e.person("Bodo"), "task", e.task, 10, "")
	if html := e.box(boss); strings.Contains(html, "Verborgene Aufgabe") || !strings.Contains(html, "Lager tauschen") || !strings.Contains(html, "BUD-P") {
		t.Errorf("Titel der verborgenen Aufgabe:\n%s", html)
	}
	if html := e.box(viewer); strings.Contains(html, "Geheime Überholung") || !strings.Contains(html, "Lager tauschen") {
		t.Errorf("Titel der verborgenen Wartung:\n%s", html)
	}
}

// 2: Speichern, während Firmen zusammengeführt werden, überschreibt die addierten Pläne nicht.
func TestBudgetSaveDuringMerge(t *testing.T) {
	e := newBudgetEnv(t)
	boss := e.person("budrace", e.boss(e.dA)...)
	src, dst := e.firmRow("BUD Lauf A "), e.firmRow("BUD Lauf B ")
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM record_history WHERE ref_id = ANY($1::uuid[])`, []string{src, dst})
		_, _ = e.pool.Exec(bg, `UPDATE business_partners SET merged_into_id = NULL WHERE id = $1::uuid`, src)
	})
	e.warm()
	e.exec(`INSERT INTO project_budgets (project_id, material_plan) VALUES ($1::uuid, 1)`, e.project)
	e.exec(`INSERT INTO project_budget_firms (project_id, partner_id, plan) VALUES ($1::uuid, $2::uuid, 100), ($1::uuid, $3::uuid, 200)`, e.project, src, dst)
	stand := e.stand()
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer func() { _ = tx.Rollback(e.ctx) }()
	_, err = masterdata.MergeTx(e.ctx, tx, masterdata.Partner, src, dst, "Test", e.admin, "Test")
	e.must(err)
	done := make(chan int, 1)
	go func() {
		done <- e.post(boss, "/projects/"+e.project+"/budget", url.Values{"firm_" + src: {"100"}, "firm_" + dst: {"200"}, "stand": {stand}}).Code
	}()
	for i := 0; ; i++ { // bis das Speichern an der Sperre der Zusammenführung wartet
		var waiting int
		e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&waiting))
		if waiting > 0 || i > 500 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	e.must(tx.Commit(e.ctx))
	if code := <-done; code != http.StatusConflict {
		t.Errorf("Speichern: %d", code)
	}
	var got string
	e.must(e.pool.QueryRow(e.ctx, `SELECT string_agg(partner_id::text || ' ' || plan::text, ',') FROM project_budget_firms WHERE project_id = $1::uuid`, e.project).Scan(&got))
	if got != dst+" 300.00" {
		t.Errorf("Pläne: %s", got)
	}
}

// 3: Wechselt eine Aufgabe oder die Wartung zwischen Rechteprüfung und Rechnen, zählt sie nicht mit.
func TestBudgetMovedWhileReading(t *testing.T) {
	e := newBudgetEnv(t)
	boss := e.person("budmove", e.boss(e.dA)...)
	other := e.proj("BUD anderes Projekt", e.plantID)
	foreign := e.plant("BUD-fremd ", e.dB)
	a := e.person("Anna")
	e.warm()
	e.entry(a, "project", e.project, 90, "")
	e.entry(a, "task", e.task, 10, "")
	e.entry(a, "maintenance", e.maint, 30, "")
	t.Cleanup(func() { budgetAfterPrepare = func() {} })
	for _, c := range []struct {
		name, change, back, id, arg string
		min                         int
	}{
		{"Projekt", `UPDATE tasks SET project_id = $2::uuid WHERE id = $1::uuid`, e.project, e.task, other, 120},
		{"Abteilung", `UPDATE tasks SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, e.plantID, e.task, foreign, 120},
		{"Wartung Abteilung", `UPDATE maintenance_tasks SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, e.plantID, e.maint, foreign, 100},
	} {
		for _, sums := range []bool{false, true} {
			budgetAfterPrepare = func() { e.exec(c.change, c.id, c.arg) }
			var min int
			if sums {
				min = e.h.budgetSums(e.request(boss), []string{e.project})[e.project].Minutes
			} else {
				min = e.calc(boss).Minutes
			}
			budgetAfterPrepare = func() {}
			e.exec(c.change, c.id, c.back)
			if min != c.min {
				t.Errorf("%s (gebündelt %v): %d min, erwartet %d", c.name, sums, min, c.min)
			}
		}
	}
}

// 5: Stammdaten und Satz werden zusammen gespeichert.
func TestBudgetCostCenterSaveAtomic(t *testing.T) {
	e := newBudgetEnv(t)
	keeper := e.person("budcc", "costcenters.manage")
	e.warm()
	e.exec(`CREATE OR REPLACE FUNCTION bud_fail() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
		IF NEW.rate = 666.66 THEN RAISE EXCEPTION 'Testfehler'; END IF; RETURN NEW; END $$`)
	e.exec(`CREATE TRIGGER bud_fail BEFORE INSERT ON cost_center_rates FOR EACH ROW EXECUTE FUNCTION bud_fail()`)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DROP TRIGGER bud_fail ON cost_center_rates`)
		_, _ = e.pool.Exec(context.Background(), `DROP FUNCTION bud_fail()`)
	})
	var num string
	e.must(e.pool.QueryRow(e.ctx, `SELECT number FROM cost_centers WHERE id = $1::uuid`, e.cc).Scan(&num))
	e.ccPost(keeper, "/core/costcenters/"+e.cc, url.Values{"number": {num}, "name": {"BUD neu"}, "hourly_rate": {"666,66"}, "rate_from": {"2026-01-01"}})
	var name string
	e.must(e.pool.QueryRow(e.ctx, `SELECT name FROM cost_centers WHERE id = $1::uuid`, e.cc).Scan(&name))
	if name != "BUD" {
		t.Errorf("Stammdaten trotz Fehler gespeichert: %s", name)
	}
}

// 6: Fehlender Stundensatz steht neben der Ampel, im Kopf und in den Widgets.
func TestBudgetUnratedHint(t *testing.T) {
	e := newBudgetEnv(t)
	boss := e.person("budhint", e.boss(e.dA)...)
	e.warm()
	e.exec(`UPDATE cost_center_rates SET removed_at = now() WHERE cost_center_id = $1::uuid`, e.cc)
	e.entry(e.person("Anna"), "project", e.project, 90, "")
	e.exec(`INSERT INTO project_budgets (project_id, labor_hours) VALUES ($1::uuid, 10)`, e.project)
	head := func() string {
		h, _, _ := strings.Cut(e.box(boss), "<table")
		return h
	}
	if h := head(); !strings.Contains(h, "im Rahmen") || !strings.Contains(h, "Stundensatz fehlt") {
		t.Errorf("Kopf:\n%s", h)
	}
	e.exec(`UPDATE project_budgets SET labor_hours = 1 WHERE project_id = $1::uuid`, e.project)
	if it := e.widget(boss)[e.project]; !strings.Contains(it.Sub, "Stundensatz fehlt") {
		t.Errorf("Widget: %+v", it)
	}
	if s := e.h.budgetLights(e.request(boss), "de", []string{e.project})[e.project]; !strings.Contains(s, "Stundensatz fehlt") {
		t.Errorf("Generalüberholungen: %q", s)
	}
}

// 7 und 8: Obergrenze je Betrag; Stundenplan unter einer Minute wird abgelehnt.
func TestBudgetInputLimits(t *testing.T) {
	e := newBudgetEnv(t)
	boss := e.person("budlim", e.boss(e.dA)...)
	e.warm()
	for _, c := range []struct {
		field, value string
		ok           bool
	}{{"material", "999.999.999,99", true}, {"material", "1.000.000.000,00", false}, {"hours", "0,01", false}, {"hours", "0,02", true}, {"hours", "0", true}} {
		code := e.post(boss, "/projects/"+e.project+"/budget", url.Values{c.field: {c.value}, "stand": {e.stand()}}).Code
		if (code == http.StatusOK) != c.ok {
			t.Errorf("%s %s: %d", c.field, c.value, code)
		}
	}
}
