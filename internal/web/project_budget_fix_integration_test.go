//go:build integration

// Projektbudget: Prüfbefunde zu 0.82.430 (globales Lagerrecht, Widget gebündelt, Rückgaben, Ampel,
// gleichzeitiges Ändern, Firmen zusammenführen).
package web

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"pdh/internal/core/masterdata"
	"pdh/internal/modules/inventory"
)

func (e *budgetEnv) ctxFor(uid string) context.Context {
	return context.WithValue(e.ctx, "user", e.request(uid).Context().Value("user"))
}

func (e *budgetEnv) widget(uid string) map[string]listItem {
	e.t.Helper()
	v, err := loadListBudget(e.h, e.ctxFor(uid), uid, WidgetInstance{}, nil)
	e.must(err)
	out := map[string]listItem{}
	items, _ := v.([]listItem)
	for _, it := range items {
		id, _, _ := strings.Cut(strings.TrimPrefix(it.URL, "/projects/"), "?")
		out[id] = it
	}
	return out
}

// firmRow: Fremdfirma samt Aufräumen.
func (e *budgetEnv) firmRow(name string) string {
	e.t.Helper()
	id := e.id(`INSERT INTO business_partners (name, kind, created_by) VALUES ($1 || $2::text, 'supplier', $3::uuid) RETURNING id::text`, name, e.sfx, e.admin)
	e.t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM project_budget_costs WHERE partner_id = $1::uuid`, id)
		_, _ = e.pool.Exec(bg, `DELETE FROM project_budget_firms WHERE partner_id = $1::uuid`, id)
		_, _ = e.pool.Exec(bg, `DELETE FROM business_partners WHERE id = $1::uuid`, id)
	})
	return id
}

// stand: Fassung des Plans, wie sie das Formular mitschickt.
func (e *budgetEnv) stand() (s string) {
	e.t.Helper()
	e.must(e.pool.QueryRow(e.ctx, `SELECT COALESCE((SELECT (extract(epoch FROM updated_at) * 1000000)::bigint::text
		FROM project_budgets WHERE project_id = $1::uuid), '')`, e.project).Scan(&s))
	return
}

// Befund 1: Administrator und globales „Lager ansehen“.
func TestBudgetAdminAndGlobalStock(t *testing.T) {
	e := newBudgetEnv(t)
	all := e.person("budall", "projects.view", "projects.budget_view", "projects.budget_edit", "maintenance.view",
		"inventory.view", "timetracking.view_all")
	a, b := e.person("Anna"), e.person("Bodo")
	admin := e.user("budadm", "admin", false)
	e.warm()
	e.bookings(a, b)
	e.exec(`INSERT INTO project_budgets (project_id, material_plan) VALUES ($1::uuid, 10)`, e.project)
	for name, uid := range map[string]string{"Administrator": admin, "Lager überall": all} {
		html := e.box(uid)
		if strings.Contains(html, "konnte nicht geladen") || !strings.Contains(html, "27,50 €") || !strings.Contains(html, "BUD-P") {
			t.Errorf("%s: Reiter:\n%s", name, html)
		}
		if code := e.getAs(uid, "/projects/"+e.project+"/budget"); code != http.StatusOK {
			t.Errorf("%s: GET %d", name, code)
		}
		w := e.post(uid, "/projects/"+e.project+"/budget", url.Values{"material": {"10"}, "stand": {e.stand()}})
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Gespeichert") || !strings.Contains(w.Body.String(), "27,50 €") {
			t.Errorf("%s: speichern: %d %s", name, w.Code, w.Body.String())
		}
		if it := e.widget(uid)[e.project]; it.Badge != "1683 %" {
			t.Errorf("%s: Widget Budget: %+v", name, it)
		}
		v, err := loadListOverhauls(e.h, e.ctxFor(uid), uid, WidgetInstance{}, nil)
		e.must(err)
		found := false
		for _, it := range v.([]listItem) {
			if strings.Contains(it.URL, e.project) {
				found = strings.Contains(it.Sub, "Budget rot 1683 %")
			}
		}
		if !found {
			t.Errorf("%s: Widget Generalüberholungen ohne Ampel", name)
		}
	}
}

// Befund 2: die gebündelten Summen sind die des Reiters.
func TestBudgetSumsMatchTab(t *testing.T) {
	e := newBudgetEnv(t)
	boss := e.person("budsum", e.boss(e.dA)...)
	viewer := e.person("budsumv", "projects.view@"+e.dA, "projects.budget_view@"+e.dA)
	admin := e.user("budsuma", "admin", false)
	a, b := e.person("Anna"), e.person("Bodo")
	firm := e.firmRow("BUD Summe ")
	other := e.proj("BUD zweites Projekt", e.plantID)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM time_entries WHERE ref_id = $1::uuid`, other)
	})
	e.warm()
	e.bookings(a, b)
	e.entry(a, "project", other, 45, "")
	e.exec(`INSERT INTO project_budgets (project_id, material_plan, labor_hours) VALUES ($1::uuid, 10, 1)`, e.project)
	e.exec(`INSERT INTO project_budgets (project_id, labor_hours) VALUES ($1::uuid, 1)`, other)
	e.exec(`INSERT INTO project_budget_firms (project_id, partner_id, plan) VALUES ($1::uuid, $2::uuid, 100)`, e.project, firm)
	e.exec(`INSERT INTO project_budget_costs (project_id, kind, partner_id, cost_date, amount) VALUES
		($1::uuid, 'external', $2::uuid, now(), 99.99), ($1::uuid, 'other', NULL, now(), 1.01)`, e.project, firm)
	type sum struct {
		material, labor, external, other int64
		unpriced, min, rated             int
		hidden                           bool
		level                            string
		pct                              int
	}
	of := func(c *budgetCalc) sum {
		level, pct := c.worst()
		return sum{c.Material, c.Labor, c.External, c.Other, c.Unpriced, c.Minutes, c.RatedMin, c.HiddenMaint, level, pct}
	}
	for name, uid := range map[string]string{"Verwalter": boss, "ohne Wartung": viewer, "Administrator": admin} {
		sums := e.h.budgetSums(e.request(uid), []string{e.project, other})
		for _, id := range []string{e.project, other} {
			tab, err := e.h.loadBudget(e.request(uid), id)
			e.must(err)
			got := sums[id]
			if got == nil || of(got) != of(tab) || tab.Minutes == 0 {
				t.Errorf("%s: gebündelt %+v, Reiter %+v", name, got, of(tab))
			}
		}
	}
}

// Befund 2: ein Projekt, das sich nicht rechnen lässt, leert das Widget nicht.
func TestBudgetWidgetKeepsOtherProjects(t *testing.T) {
	e := newBudgetEnv(t)
	boss := e.person("buderr", e.boss(e.dA)...)
	bad := e.proj("BUD kaputt", e.plantID)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM project_budget_costs WHERE project_id = $1::uuid`, bad)
	})
	e.warm()
	e.exec(`INSERT INTO project_budgets (project_id, other_plan) VALUES ($1::uuid, 10)`, e.project)
	e.exec(`INSERT INTO project_budget_costs (project_id, kind, cost_date, amount) VALUES ($1::uuid, 'other', now(), 20)`, e.project)
	e.exec(`INSERT INTO project_budgets (project_id, other_plan) VALUES ($1::uuid, 10)`, bad)
	// Summe in Cent passt nicht mehr in bigint: die Rechnung dieses Projekts scheitert
	e.exec(`INSERT INTO project_budget_costs (project_id, kind, cost_date, amount)
		SELECT $1::uuid, 'other', now(), 999999999999.99 FROM generate_series(1, 100000)`, bad)
	items := e.widget(boss)
	if items[e.project].Badge != "200 %" {
		t.Errorf("gutes Projekt fehlt: %+v", items[e.project])
	}
	if it := items[bad]; !strings.Contains(it.Sub, "konnte nicht berechnet werden") {
		t.Errorf("kaputtes Projekt nicht gekennzeichnet: %+v", it)
	}
}

// Befund 3: Rückgaben zum mittleren Entnahmepreis desselben Teils im Projekt.
func TestBudgetReturnsAtWithdrawalPrice(t *testing.T) {
	e := newBudgetEnv(t)
	boss := e.person("budret", e.boss(e.dA)...)
	e.warm()
	want := func(step string, cents int64) {
		t.Helper()
		if c := e.calc(boss); c.Material != cents {
			t.Errorf("%s: %d Cent, erwartet %d", step, c.Material, cents)
		}
		if got := e.h.budgetSums(e.request(boss), []string{e.project})[e.project]; got == nil || got.Material != cents {
			t.Errorf("%s gebündelt: %+v", step, got)
		}
	}
	price := func(p string) { e.exec(`UPDATE spare_parts SET price = $2::numeric WHERE id = $1::uuid`, e.part, p) }
	e.book(inventory.MovementOut, e.part, 4, "", e.task, "")
	price("5.00")
	all := e.book(inventory.MovementIn, e.part, 4, "", e.task, "")
	want("alles zurück nach Preisänderung", 0)
	_, err := e.h.inv.Storno(e.ctx, all, "Test", e.admin, inventory.StornoOpts{})
	e.must(err)
	want("Storno der Rückgabe", 1000)
	// 4 × 2,50 + 4 × 5,00 = 30,00, im Mittel 3,75; eine stornierte Entnahme zählt nicht ins Mittel
	e.book(inventory.MovementOut, e.part, 4, e.maint, "", "")
	price("40.00")
	gone := e.book(inventory.MovementOut, e.part, 2, "", e.task, "")
	_, err = e.h.inv.Storno(e.ctx, gone, "Test", e.admin, inventory.StornoOpts{})
	e.must(err)
	back := e.book(inventory.MovementIn, e.part, 2, "", e.task, "")
	want("Mittel", 2250)
	var unit string
	e.must(e.pool.QueryRow(e.ctx, `SELECT unit_price::numeric(10,2)::text FROM stock_movements WHERE id = $1::uuid`, back).Scan(&unit))
	if unit != "40.00" {
		t.Errorf("Lagerbuchung verändert: %s", unit)
	}
}

// Befund 4: Kopf-Ampel wie im Widget.
func TestBudgetHeadUsesWorst(t *testing.T) {
	e := newBudgetEnv(t)
	boss := e.person("budhead", e.boss(e.dA)...)
	e.warm()
	e.book(inventory.MovementOut, e.part, 4, "", e.task, "")
	e.exec(`INSERT INTO project_budgets (project_id, material_plan, other_plan) VALUES ($1::uuid, 5, 1000)`, e.project)
	head, _, _ := strings.Cut(e.box(boss), "<table")
	if !strings.Contains(head, "200 %") || !strings.Contains(head, "ab 100 %") {
		t.Errorf("Kopf-Ampel:\n%s", head)
	}
}

// Befund 6: gleichzeitiges Ändern überschreibt nicht still.
func TestBudgetStaleSaveRejected(t *testing.T) {
	e := newBudgetEnv(t)
	boss := e.person("budstale", e.boss(e.dA)...)
	firm := e.firmRow("BUD Stand ")
	e.warm()
	path := "/projects/" + e.project + "/budget"
	save := func(stand, material, plan string) (int, string, string) {
		f := url.Values{"material": {material}, "stand": {stand}, "new_firm": {firm}, "new_firm_plan": {plan}}
		w := e.post(boss, path, f)
		return w.Code, w.Body.String(), w.Header().Get("HX-Retarget")
	}
	old := e.stand()
	if code, body, _ := save(old, "100", "1"); code != http.StatusOK {
		t.Fatalf("erstes Speichern: %d %s", code, body)
	}
	if !strings.Contains(e.box(boss), `name="stand" value="`+e.stand()+`"`) {
		t.Error("Formular ohne Stand")
	}
	for _, stale := range []string{old, ""} {
		code, body, target := save(stale, "200", "2")
		if code != http.StatusConflict || target != "#budget-msg" || !strings.Contains(body, "inzwischen") {
			t.Errorf("alter Stand %q: %d %s %s", stale, code, target, body)
		}
	}
	w := e.post(boss, path, url.Values{"firm_" + firm: {""}, "stand": {old}})
	c := e.calc(boss)
	if w.Code != http.StatusConflict || *c.PlanMaterial != 10000 || len(c.Firms) != 1 || c.Firms[0].Plan == nil || *c.Firms[0].Plan != 100 {
		t.Errorf("überschrieben: %d %+v", w.Code, c)
	}
	if code, body, _ := save(e.stand(), "200", "2"); code != http.StatusOK {
		t.Errorf("aktueller Stand: %d %s", code, body)
	}
}

// Befund 7: Firmen mit Plan im selben Projekt zusammenführen: die Pläne werden addiert.
func TestBudgetMergePartnersAddsPlans(t *testing.T) {
	e := newBudgetEnv(t)
	src, dst := e.firmRow("BUD Dublette "), e.firmRow("BUD Behalten ")
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM record_history WHERE ref_id = ANY($1::uuid[])`, []string{src, dst})
		_, _ = e.pool.Exec(bg, `UPDATE business_partners SET merged_into_id = NULL WHERE id = $1::uuid`, src)
	})
	e.exec(`INSERT INTO project_budget_firms (project_id, partner_id, plan) VALUES ($1::uuid, $2::uuid, 100.50), ($1::uuid, $3::uuid, 200)`, e.project, src, dst)
	_, err := masterdata.Merge(e.ctx, e.pool, masterdata.Partner, src, dst, "Test", e.admin, "Test")
	e.must(err)
	var got string
	e.must(e.pool.QueryRow(e.ctx, `SELECT string_agg(partner_id::text || ' ' || plan::text, ',') FROM project_budget_firms WHERE project_id = $1::uuid`, e.project).Scan(&got))
	if got != dst+" 300.50" {
		t.Errorf("Pläne: %s", got)
	}
}
