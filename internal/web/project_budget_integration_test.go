//go:build integration

// Generalüberholung Teil 2: Projektbudget (project_budget.go, Migrationen 482/483). Alle Beträge sind von
// Hand nachgerechnet; jede Falle der Doppelzählung hat ihre eigene Buchung.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run TestBudget ./internal/web/
package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/modules/inventory"
	"pdh/pkg/testdb"
)

type budgetEnv struct {
	*ovEnv
	plantID, cc, ccSub                  string
	project, maint, task, task2, ticket string
	node, part, noPrice                 string
	day                                 int
}

func newBudgetEnv(t *testing.T) *budgetEnv {
	e := &budgetEnv{ovEnv: newOVEnv(t)}
	r := chi.NewRouter()
	r.Use(NonCanonicalUUIDPathMiddleware, e.h.PermissionGateMiddleware, e.h.ArchivedWriteGuard)
	e.h.budgetRoutes(r.With(e.h.authMiddleware, e.h.DepartmentScopeMiddleware))
	e.web = r
	e.plantID = e.plant("BUD-Anlage ", e.dA)
	e.cc = e.id(`INSERT INTO cost_centers (number, name, created_by) VALUES ('B' || $1::text, 'BUD', $2::uuid) RETURNING id::text`, e.sfx, e.admin)
	e.exec(`INSERT INTO cost_center_rates (cost_center_id, valid_from, rate) VALUES ($1::uuid, '2000-01-01', 65.00)`, e.cc)
	// Unterstelle ohne eigenen Satz: nimmt den der Hauptkostenstelle
	e.ccSub = e.id(`INSERT INTO cost_centers (number, name, parent_id, created_by) VALUES ('BU' || $1::text, 'BUD Unterstelle', $2::uuid, $3::uuid) RETURNING id::text`, e.sfx, e.cc, e.admin)
	e.maint = e.record(matKinds[3], e.plantID, "")
	e.task = e.record(matKinds[2], e.plantID, "")
	e.task2 = e.record(matKinds[2], e.plantID, "")
	e.ticket = e.record(matKinds[1], e.plantID, "")
	e.project = e.proj("BUD Projekt", e.plantID)
	e.exec(`UPDATE projects SET overhaul_task_id = $2::uuid, cost_center_id = $3::uuid WHERE id = $1::uuid`, e.project, e.maint, e.cc)
	e.exec(`UPDATE maintenance_tasks SET cost_center_id = $2::uuid, title = 'Geheime Überholung' WHERE id = $1::uuid`, e.maint, e.ccSub)
	e.exec(`UPDATE tasks SET project_id = $2::uuid, title = 'Lager tauschen' WHERE id = $1::uuid`, e.task, e.project)
	e.exec(`UPDATE tasks SET project_id = $2::uuid WHERE id = $1::uuid`, e.task2, e.project)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM time_entries WHERE ref_id = ANY($1::uuid[])`, []string{e.project, e.maint, e.task, e.task2, e.ticket})
		_, _ = e.pool.Exec(bg, `DELETE FROM project_budget_firms WHERE project_id = $1::uuid`, e.project)
		_, _ = e.pool.Exec(bg, `DELETE FROM project_budget_costs WHERE project_id = $1::uuid`, e.project)
		_, _ = e.pool.Exec(bg, `UPDATE projects SET cost_center_id = NULL WHERE id = $1::uuid`, e.project)
		_, _ = e.pool.Exec(bg, `UPDATE maintenance_tasks SET cost_center_id = NULL WHERE id = $1::uuid`, e.maint)
		_, _ = e.pool.Exec(bg, `DELETE FROM cost_centers WHERE id = ANY($1::uuid[])`, []string{e.ccSub, e.cc})
	})
	e.node = e.stockEnv.node("BUD-Lager ", "lagerort", "", "")
	e.part = e.stockEnv.part("BUD-P ", "")
	e.noPrice = e.stockEnv.part("BUD-N ", "")
	e.exec(`UPDATE spare_parts SET price = 2.50 WHERE id = $1::uuid`, e.part)
	e.stock(e.part, e.node, 100)
	e.stock(e.noPrice, e.node, 10)
	t.Cleanup(func() {
		_ = testdb.PurgeStock(context.Background(), e.pool, testdb.Scope{Parts: e.parts, Nodes: e.nodes})
	})
	return e
}

func (e *budgetEnv) entry(uid, ref, id string, min int, extra string) {
	e.t.Helper()
	q := `INSERT INTO time_entries (user_id, ref_type, ref_id, started_at, ended_at, duration_min) VALUES ($1::uuid, $2::time_ref_type, $3::uuid,
		now() - make_interval(days => $5::int), now() - make_interval(days => $5::int) + make_interval(mins => $4::int), $4::int) RETURNING id::text`
	if ref == "task" { // die Art „task“ steht je nach Stand nicht in der Aufzählung von 040
		q = strings.Replace(q, "$2::time_ref_type", "$2", 1)
	}
	e.day += 2 // jede Buchung an eigenen Tagen, sonst überschneiden sie sich
	te := e.id(q, uid, ref, id, min, e.day)
	switch extra {
	case "pending":
		e.exec(`UPDATE time_entries SET pending = true WHERE id = $1::uuid`, te)
	case "running":
		e.exec(`UPDATE time_entries SET started_at = now() - interval '1 minute', ended_at = NULL, duration_min = NULL WHERE id = $1::uuid`, te)
	}
}

func (e *budgetEnv) book(typ inventory.MovementType, part string, qty float64, maint, task, ticket string) string {
	e.t.Helper()
	m, err := e.h.inv.Book(e.ctx, &inventory.BookMovementInput{PartID: part, Type: typ, Qty: qty, StorageNodeID: e.node,
		Reference: "BUD", MaintenanceTaskID: maint, TaskID: task, TicketID: ticket}, e.admin)
	e.must(err)
	return m.ID
}

// bookings: alle Buchungen der Rechnung. Zeit: 90 + 30 + 10 = 130 min = 97,50 + 32,50 + 10,83 = 140,83 €.
// Material: 10,00 − 2,50 + 5,00 + 2,50 + 7,50 − 7,50 + 12,50 = 27,50 €, dazu eine Buchung ohne Preis.
func (e *budgetEnv) bookings(a, b string) {
	e.entry(a, "project", e.project, 90, "")
	e.entry(b, "maintenance", e.maint, 30, "")
	e.entry(a, "task", e.task, 10, "")
	e.entry(b, "maintenance", e.maint, 1000, "pending")
	e.entry(a, "project", e.project, 500, "running")
	e.entry(a, "ticket", e.ticket, 700, "")

	e.book(inventory.MovementOut, e.part, 4, e.maint, "", "")       // +10,00
	e.book(inventory.MovementIn, e.part, 1, e.maint, "", "")        // Rückgabe −2,50
	e.book(inventory.MovementOut, e.part, 2, "", e.task, "")        // +5,00
	e.book(inventory.MovementOut, e.part, 1, e.maint, e.task, "")   // an beiden, zählt einmal: +2,50
	st := e.book(inventory.MovementOut, e.part, 3, e.maint, "", "") // +7,50 …
	_, err := e.h.inv.Storno(e.ctx, st, "Test Storno", e.admin, inventory.StornoOpts{})
	e.must(err) // … −7,50
	res, err := e.h.inv.Reserve(e.ctx, "maintenance_task", e.maint, e.part, e.node, 5, e.admin)
	e.must(err)
	e.must(e.h.inv.ConsumeReservation(e.ctx, "maintenance_task", e.maint, res)) // +12,50, die Reservierung selbst nicht
	_, err = e.h.inv.Reserve(e.ctx, "task", e.task, e.part, e.node, 2, e.admin) // offen: zählt nicht
	e.must(err)
	e.book(inventory.MovementOut, e.part, 1, "", "", e.ticket)  // fremder Vorgang
	e.book(inventory.MovementOut, e.noPrice, 1, "", e.task, "") // ohne Preis
}

func (e *budgetEnv) calc(uid string) *budgetCalc {
	e.t.Helper()
	c, err := e.h.loadBudget(e.request(uid), e.project)
	e.must(err)
	return c
}

func (e *budgetEnv) box(uid string) string {
	e.t.Helper()
	var b strings.Builder
	tmpl, err := e.h.tmpl.Clone()
	e.must(err)
	e.must(bindLang(tmpl, "de").ExecuteTemplate(&b, "budget-box", e.h.budgetViewFor(e.request(uid), e.project)))
	return b.String()
}

func (e *budgetEnv) boss(dept string) []string {
	return append(e.rights(dept), "projects.budget_view@"+dept, "projects.budget_edit@"+dept, "timetracking.view_all@"+dept, "inventory.view@"+dept)
}

func TestBudgetCountsEveryBookingOnce(t *testing.T) {
	e := newBudgetEnv(t)
	boss := e.person("budboss", e.boss(e.dA)...)
	a, b := e.person("Anna"), e.person("Bodo")
	e.warm()
	e.bookings(a, b)
	c := e.calc(boss)
	if c.Minutes != 130 || c.RatedMin != 130 || c.Labor != 14083 {
		t.Errorf("Zeit: %d min (%d mit Satz), %d Cent, erwartet 130/130/14083", c.Minutes, c.RatedMin, c.Labor)
	}
	if c.Material != 2750 || c.Unpriced != 1 || c.HiddenMaint {
		t.Errorf("Material: %d Cent, %d ohne Preis, verborgen %v; erwartet 2750/1/false", c.Material, c.Unpriced, c.HiddenMaint)
	}
	// Summe und Einzelbuchungen sind dieselben
	var sum int64
	for _, m := range c.Materials {
		if m.Cents != nil {
			sum += *m.Cents
		}
	}
	if len(c.Time) != 3 || sum != c.Material {
		t.Errorf("Zeilen: %d Zeiten, Material %d", len(c.Time), sum)
	}

	// Umbuchen einer Zeit von der Aufgabe auf die Wartung ändert nichts an der Summe
	e.exec(`UPDATE time_entries SET ref_type = 'maintenance', ref_id = $2::uuid WHERE ref_id = $1::uuid`, e.task, e.maint)
	if c = e.calc(boss); c.Minutes != 130 {
		t.Errorf("nach dem Umbuchen %d min", c.Minutes)
	}

	// Verbindung gelöst: die Wartung zählt nicht mehr
	e.exec(`UPDATE projects SET overhaul_task_id = NULL WHERE id = $1::uuid`, e.project)
	// Projekt 90 min = 97,50 €; Material nur über die Aufgabe 5,00 + 2,50
	if c = e.calc(boss); c.Minutes != 90 || c.Labor != 9750 || c.Material != 750 || c.HiddenMaint {
		t.Errorf("gelöst: %d min, %d, %d", c.Minutes, c.Labor, c.Material)
	}
}

func TestBudgetWithoutRate(t *testing.T) {
	e := newBudgetEnv(t)
	boss := e.person("budrate", e.boss(e.dA)...)
	e.warm()
	e.entry(boss, "project", e.project, 90, "")
	e.exec(`DELETE FROM cost_center_rates WHERE cost_center_id = $1::uuid`, e.cc)
	e.exec(`INSERT INTO project_budgets (project_id, labor_plan, labor_hours) VALUES ($1::uuid, 1000, 1)`, e.project)
	c := e.calc(boss)
	if c.Minutes != 90 || c.RatedMin != 0 || c.Labor != 0 {
		t.Fatalf("ohne Satz: %d %d %d", c.Minutes, c.RatedMin, c.Labor)
	}
	// 90 von 60 Minuten = 150 % rot, auch ohne Geldbetrag
	if row := c.laborRow(); row.Level != "over" || row.Pct != 150 {
		t.Errorf("Stunden-Ampel: %s %d", row.Level, row.Pct)
	}
	if html := e.box(boss); !strings.Contains(html, "Ohne Stundensatz") || !strings.Contains(html, "1,50 h") {
		t.Error("Hinweis oder Stunden fehlen")
	}
}

func TestBudgetHiddenMaintenance(t *testing.T) {
	e := newBudgetEnv(t)
	// sieht das Projekt und sein Budget, die Wartung nicht
	viewer := e.person("budv", "projects.view@"+e.dA, "projects.budget_view@"+e.dA)
	a, b := e.person("Anna"), e.person("Bodo")
	e.warm()
	e.bookings(a, b)
	e.exec(`INSERT INTO project_budgets (project_id, material_plan) VALUES ($1::uuid, 100)`, e.project)
	c := e.calc(viewer)
	// Projekt 90 min (97,50) + Aufgabe 10 min (10,83); Material nur an der Aufgabe: 5,00 + 2,50
	if !c.HiddenMaint || c.Minutes != 100 || c.Labor != 10833 || c.Material != 750 {
		t.Errorf("verborgen %v, %d min, %d, %d; erwartet true 100 10833 750", c.HiddenMaint, c.Minutes, c.Labor, c.Material)
	}
	if row := c.materialRow(); row.Level != "open" {
		t.Errorf("7,50 von 100,00 ohne Wartung darf nicht grün sein: %q", row.Level)
	}
	for _, m := range c.Materials {
		if m.Ref == "maintenance" {
			t.Error("Buchung der Wartung sichtbar")
		}
	}
	html := e.box(viewer)
	if strings.Contains(html, "Geheime Überholung") || !strings.Contains(html, "Ohne die verbundene Wartung") {
		t.Error("Inhalt der Wartung oder fehlender Hinweis")
	}
	// ohne Recht „Zeiten aller sehen“ und „Lager ansehen“: keine fremden Einzelbuchungen, aber die Summe
	if strings.Contains(html, "Anna") || strings.Contains(html, "Bodo") || strings.Contains(html, "BUD-P") {
		t.Error("fremde Einzelbuchungen sichtbar")
	}
	if !strings.Contains(html, "108,33 €") || !strings.Contains(html, "7,50 €") || !strings.Contains(html, "1,67 h · 108,33 €") {
		t.Errorf("Summen oder Rest fehlen:\n%s", html)
	}
	// eigene Buchung bleibt sichtbar, der Rest steht darunter: 108,33 − 97,50 (eigene 90 min) …
	own := e.person("budown", "projects.view@"+e.dA, "projects.budget_view@"+e.dA)
	e.warm()
	e.exec(`UPDATE time_entries SET user_id = $3::uuid WHERE ref_id = $1::uuid AND user_id = $2::uuid AND duration_min = 90`, e.project, a, own)
	if html = e.box(own); !strings.Contains(html, "1,50 h") || !strings.Contains(html, "0,17 h · 10,83 €") {
		t.Errorf("eigene Zeile und Rest:\n%s", html)
	}
}

func TestBudgetRightsAndForms(t *testing.T) {
	e := newBudgetEnv(t)
	boss := e.person("budf", e.boss(e.dA)...)
	reader := e.person("budr", "projects.view@"+e.dA, "projects.budget_view@"+e.dA)
	noBudget := e.person("budn", e.rights(e.dA)...)
	foreign := e.person("budx", e.boss(e.dB)...)
	firm := e.id(`INSERT INTO business_partners (name, kind, created_by) VALUES ('BUD Firma ' || $1::text, 'supplier', $2::uuid) RETURNING id::text`, e.sfx, e.admin)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM project_budget_costs WHERE partner_id = $1::uuid`, firm)
		_, _ = e.pool.Exec(bg, `DELETE FROM project_budget_firms WHERE partner_id = $1::uuid`, firm)
		_, _ = e.pool.Exec(bg, `DELETE FROM business_partners WHERE id = $1::uuid`, firm)
	})
	e.warm()
	path := "/projects/" + e.project + "/budget"
	get := func(uid string) int {
		return e.getAs(uid, path)
	}
	if get(boss) != http.StatusOK || get(reader) != http.StatusOK {
		t.Errorf("lesen: %d %d", get(boss), get(reader))
	}
	if get(noBudget) != http.StatusForbidden || get(foreign) != http.StatusForbidden {
		t.Errorf("ohne Recht bzw. fremde Abteilung: %d %d", get(noBudget), get(foreign))
	}
	plan := url.Values{"stand": {""}, "material": {"1.234,50"}, "hours": {"2"}, "new_firm": {firm}, "new_firm_plan": {"1000"}}
	for _, uid := range []string{reader, noBudget, foreign} {
		e.post(uid, path, plan)
	}
	var n int
	count := func(q string) int {
		e.must(e.pool.QueryRow(e.ctx, q, e.project).Scan(&n))
		return n
	}
	if count(`SELECT count(*) FROM project_budgets WHERE project_id = $1::uuid`) != 0 {
		t.Fatal("ohne Recht gespeichert")
	}
	if w := e.post(boss, path, plan); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Gespeichert") {
		t.Fatalf("speichern: %d %s", w.Code, w.Body.String())
	}
	c := e.calc(boss)
	if c.PlanMaterial == nil || *c.PlanMaterial != 123450 || c.PlanHours == nil || *c.PlanHours != 200 || c.PlanLabor != nil ||
		len(c.Firms) != 1 || c.Firms[0].Plan == nil || *c.Firms[0].Plan != 100000 {
		t.Fatalf("Plan: %+v", c)
	}
	if w := e.post(boss, path, url.Values{"material": {"-5"}, "stand": {e.stand()}}); w.Code == http.StatusOK || !strings.Contains(w.Body.String(), `data-act-result="err"`) {
		t.Errorf("negativ angenommen: %d", w.Code)
	}
	// Kosten: 1000,00 + 234,56 Fremdfirma, 50 Sonstiges, 999 gestrichen
	day := time.Now().Format(dayISO)
	cost := func(kind, partner, amount string) url.Values {
		return url.Values{"kind": {kind}, "partner_id": {partner}, "amount": {amount}, "date": {day}, "note": {"Rechnung"}}
	}
	for _, f := range []url.Values{cost("external", firm, "1000"), cost("external", firm, "234,56"), cost("other", "", "50"), cost("other", "", "999")} {
		if w := e.post(boss, path+"/costs", f); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Kosten erfasst") {
			t.Fatalf("Kosten: %d %s", w.Code, w.Body.String())
		}
	}
	if w := e.post(boss, path+"/costs", cost("external", "", "5")); w.Code == http.StatusOK {
		t.Error("Fremdfirma ohne Firma angenommen")
	}
	var wrong string
	e.must(e.pool.QueryRow(e.ctx, `SELECT id::text FROM project_budget_costs WHERE project_id = $1::uuid AND amount = 999`, e.project).Scan(&wrong))
	e.post(reader, path+"/costs/"+wrong+"/remove", url.Values{})
	if count(`SELECT count(*) FROM project_budget_costs WHERE project_id = $1::uuid AND removed_at IS NOT NULL`) != 0 {
		t.Fatal("ohne Recht gestrichen")
	}
	if w := e.post(boss, path+"/costs/"+wrong+"/remove", url.Values{}); w.Code != http.StatusOK {
		t.Fatalf("streichen: %d %s", w.Code, w.Body.String())
	}
	c = e.calc(boss)
	if c.External != 123456 || c.Other != 5000 {
		t.Errorf("Fremdfirmen %d, Sonstiges %d", c.External, c.Other)
	}
	// 1.234,56 von 1.000,00 = 123 % rot
	if level, pct := c.worst(); level != "over" || pct != 123 {
		t.Errorf("Ampel: %s %d", level, pct)
	}
	if count(`SELECT count(*) FROM project_budget_costs WHERE project_id = $1::uuid`) != 4 {
		t.Error("gestrichene Kosten wurden gelöscht")
	}

	// Widgets: nur mit Recht
	ctxFor := func(uid string) context.Context {
		return context.WithValue(e.ctx, "user", e.request(uid).Context().Value("user"))
	}
	load := func(uid string) []listItem {
		v, err := loadListBudget(e.h, ctxFor(uid), uid, WidgetInstance{}, nil)
		e.must(err)
		items, _ := v.([]listItem)
		var own []listItem
		for _, it := range items {
			if strings.Contains(it.URL, e.project) {
				own = append(own, it)
			}
		}
		return own
	}
	if got := load(boss); len(got) != 1 || got[0].BadgeClass != "b-red" || got[0].Badge != "123 %" {
		t.Errorf("Widget: %+v", got)
	}
	for _, uid := range []string{noBudget, foreign} {
		if got := load(uid); len(got) != 0 {
			t.Errorf("Widget ohne Recht: %+v", got)
		}
	}
	over := func(uid string) string {
		v, err := loadListOverhauls(e.h, ctxFor(uid), uid, WidgetInstance{}, nil)
		e.must(err)
		for _, it := range v.([]listItem) {
			if strings.Contains(it.URL, e.project) {
				return it.Sub
			}
		}
		return ""
	}
	if s := over(boss); !strings.Contains(s, "Budget rot 123 %") {
		t.Errorf("Ampel im Widget: %q", s)
	}
	if s := over(noBudget); s == "" || strings.Contains(s, "Budget") {
		t.Errorf("ohne Recht: %q", s)
	}

	// Plan der Firma leeren: die Zeile entfällt, ihre Kosten bleiben
	e.post(boss, path, url.Values{"firm_" + firm: {""}, "stand": {e.stand()}})
	if c = e.calc(boss); len(c.Firms) != 1 || c.Firms[0].Plan != nil || c.External != 123456 || c.PlanMaterial == nil {
		t.Errorf("Firma ohne Plan: %+v", c.Firms)
	}
}

// Migration 483: als Einzelrecht bekommt die neuen Rechte nur die Bereichsverwaltung – in derselben Abteilung.
func TestBudgetRightsMigration(t *testing.T) {
	e := newBudgetEnv(t)
	manager := e.person("budm", "projects.admin@"+e.dA)
	viewer := e.person("budw", "projects.edit@"+e.dA)
	sql, err := os.ReadFile("../../migrations/483_project_budget_rights.up.sql")
	e.must(err)
	for range 2 {
		_, err = e.pool.Exec(e.ctx, string(sql))
		e.must(err)
	}
	got := func(uid string) (n int) {
		e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM user_permissions up JOIN permissions p ON p.id = up.permission_id
			WHERE up.user_id = $1::uuid AND p.key LIKE 'projects.budget%' AND up.department_id = $2::uuid AND up.granted`, uid, e.dA).Scan(&n))
		return
	}
	if got(manager) != 2 || got(viewer) != 0 {
		t.Errorf("Bereichsverwaltung %d, nur Bearbeiten %d", got(manager), got(viewer))
	}
}

func (e *budgetEnv) getAs(uid, path string) int {
	e.t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.AddCookie(e.cookie(uid))
	w := httptest.NewRecorder()
	e.web.ServeHTTP(w, req)
	return w.Code
}
