//go:build integration

// Projektbudget: Entscheidungen zu 0.82.430 – Werker und Techniker ohne Budget, Stundensätze mit „gültig ab“.
package web

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/masterdata"
	"pdh/pkg/testdb"
)

// Kostenstellen zusammenführen: hat die behaltene eigene Sätze, gelten nur diese; sonst wandern sie mit.
func TestBudgetMergeCostCenterRates(t *testing.T) {
	e := newBudgetEnv(t)
	mk := func(nr, rate string) string {
		id := e.id(`INSERT INTO cost_centers (number, name, created_by) VALUES ($1 || $2::text, 'BUD Merge ' || $1, $3::uuid) RETURNING id::text`, nr, e.sfx, e.admin)
		t.Cleanup(func() {
			_ = testdb.ExecFrozen(context.Background(), e.pool, `UPDATE cost_centers SET merged_into_id = NULL, active = false WHERE id = $1::uuid`, id)
		})
		if rate != "" {
			e.exec(`INSERT INTO cost_center_rates (cost_center_id, valid_from, rate) VALUES ($1::uuid, '2026-01-01', $2::text::numeric)`, id, rate)
		}
		return id
	}
	rates := func(cc string) (s string) {
		e.must(e.pool.QueryRow(e.ctx, `SELECT COALESCE(string_agg(rate::text, ',' ORDER BY rate), '') FROM cost_center_rates
			WHERE cost_center_id = $1::uuid AND removed_at IS NULL`, cc).Scan(&s))
		return
	}
	for _, c := range []struct{ n, src, dst, want string }{{"a", "10", "20", "20.00"}, {"b", "10", "", "10.00"}} {
		src, dst := mk("MS"+c.n, c.src), mk("MD"+c.n, c.dst)
		_, err := masterdata.Merge(e.ctx, e.pool, masterdata.CostCenter, src, dst, "Test", e.admin, "Test")
		e.must(err)
		if got := rates(dst); got != c.want {
			t.Errorf("%+v: %s", c, got)
		}
	}
}

// Die behaltene Kostenstelle hat erst später eigene Sätze: die früheren der Dublette werden übernommen – außer in
// der Zeit galt für sie schon der Satz ihrer Hauptkostenstelle.
func TestBudgetMergeCostCenterEarlierRates(t *testing.T) {
	e := newBudgetEnv(t)
	n := 0
	mk := func(parent string, rates ...string) string {
		n++
		id := e.id(`INSERT INTO cost_centers (number, name, parent_id, created_by) VALUES ($1 || $2::text, 'BUD Früher ' || $1, NULLIF($4, '')::uuid, $3::uuid) RETURNING id::text`,
			fmt.Sprintf("MF%d", n), e.sfx, e.admin, parent)
		t.Cleanup(func() {
			_ = testdb.ExecFrozen(context.Background(), e.pool, `UPDATE cost_centers SET merged_into_id = NULL, active = false, parent_id = NULL WHERE id = $1::uuid`, id)
		})
		for _, r := range rates {
			from, rate, _ := strings.Cut(r, "=")
			e.exec(`INSERT INTO cost_center_rates (cost_center_id, valid_from, rate) VALUES ($1::uuid, $2::date, $3::text::numeric)`, id, from, rate)
		}
		return id
	}
	// Sätze je Tag, wie die Buchungen sie sehen
	effective := func(cc string) (out []string) {
		for _, day := range []string{"2026-02-01", "2026-03-15", "2026-05-31", "2026-06-15", "2026-07-01", "2026-09-01"} {
			var v string
			e.must(e.pool.QueryRow(e.ctx, `SELECT COALESCE(COALESCE(`+strings.ReplaceAll(budgetRateSQL("cc.id"), "$4", "$2")+`, `+strings.ReplaceAll(budgetRateSQL("cc.parent_id"), "$4", "$2")+`)::text, '')
				FROM cost_centers cc, (SELECT $1::date::timestamp AT TIME ZONE $2::text AS started_at) te WHERE cc.id = $3::uuid`, day, workLocation.String(), cc).Scan(&v))
			out = append(out, v)
		}
		return
	}
	check := func(name, src, dst, want, taken, dropped, inherited string) {
		t.Helper()
		tx, err := e.pool.Begin(e.ctx)
		e.must(err)
		p, err := masterdata.PreviewTx(e.ctx, tx, masterdata.CostCenter, src, dst)
		_ = tx.Rollback(e.ctx)
		e.must(err)
		before := effective(dst)
		if p.Rates == nil || strings.Join(p.Rates.Taken, "; ") != taken || strings.Join(p.Rates.Dropped, "; ") != dropped || p.Rates.InheritedFrom != inherited {
			t.Errorf("%s Vorschau: %+v", name, p.Rates)
		}
		_, err = masterdata.Merge(e.ctx, e.pool, masterdata.CostCenter, src, dst, "Test", e.admin, "Test")
		e.must(err)
		var got string
		e.must(e.pool.QueryRow(e.ctx, `SELECT COALESCE(string_agg(valid_from::text || '=' || COALESCE(rate::text, '-'), ',' ORDER BY valid_from), '') FROM cost_center_rates
			WHERE cost_center_id = $1::uuid AND removed_at IS NULL`, dst).Scan(&got))
		if got != want {
			t.Errorf("%s: %s, erwartet %s", name, got, want)
		}
		for i, v := range effective(dst) { // was vorher bewertet war, bleibt gleich
			if before[i] != "" && before[i] != v {
				t.Errorf("%s: Tag %d umbewertet: %s -> %s", name, i, before[i], v)
			}
		}
	}

	check("früher", mk("", "2026-01-01=10", "2026-07-01=15", "2026-08-01=30"), mk("", "2026-07-01=20"),
		"2026-01-01=10.00,2026-07-01=20.00", "01.01.2026: 10,00 €/h", "01.07.2026: 15,00 €/h; 01.08.2026: 30,00 €/h", "")

	main := mk("", "2026-03-01=50")
	check("geerbt", mk("", "2026-01-01=10", "2026-04-01=12"), mk(main, "2026-07-01=20"),
		"2026-01-01=10.00,2026-03-01=-,2026-07-01=20.00", "01.01.2026: 10,00 €/h", "01.04.2026: 12,00 €/h", "01.03.2026")

	// Beispiel aus der Prüfung: eigener Satz ab Juli, Hauptstelle erst ab Juni, Dublette ab Januar.
	june := mk("", "2026-06-01=50")
	check("Abschnitte", mk("", "2026-01-01=10"), mk(june, "2026-07-01=20"),
		"2026-01-01=10.00,2026-06-01=-,2026-07-01=20.00", "01.01.2026: 10,00 €/h", "", "01.06.2026")

	// Behaltene ohne eigenen Satz, erbt: der geerbte Zeitraum bleibt geerbt.
	heir := mk("", "2026-03-01=50")
	check("nur geerbt", mk("", "2026-01-01=10", "2026-04-01=15"), mk(heir),
		"2026-01-01=10.00,2026-03-01=-", "01.01.2026: 10,00 €/h", "01.04.2026: 15,00 €/h", "01.03.2026")

	// Geerbtes schon vor allen Sätzen der Dublette: nichts übernehmen, kein Merker.
	early := mk("", "2026-01-01=50")
	check("alles geerbt", mk("", "2026-02-01=10"), mk(early, "2026-07-01=20"),
		"2026-07-01=20.00", "", "01.02.2026: 10,00 €/h", "01.01.2026")

	// Hauptstelle erst ab dem eigenen Satz: davor galt nichts Geerbtes.
	late := mk("", "2026-07-01=50")
	check("Hauptstelle später", mk("", "2026-01-01=10"), mk(late, "2026-07-01=20"),
		"2026-01-01=10.00,2026-07-01=20.00", "01.01.2026: 10,00 €/h", "", "")

	// Die Dublette ist selbst die Hauptkostenstelle: ihr Satz war der geerbte, er bleibt für die Zeit davor.
	up := mk("", "2026-01-01=10")
	check("Dublette ist Hauptstelle", up, mk(up, "2026-07-01=20"),
		"2026-01-01=10.00,2026-07-01=20.00", "01.01.2026: 10,00 €/h", "", "")
}

// Der Merker „ab hier wieder Hauptkostenstelle“ steht im Verlauf, lässt sich ersetzen und entfernen.
func TestBudgetRateInheritMarker(t *testing.T) {
	e := newBudgetEnv(t)
	keeper := e.person("budcc", "costcenters.manage")
	e.warm()
	e.exec(`INSERT INTO cost_center_rates (cost_center_id, valid_from, rate) VALUES ($1::uuid, '2026-03-01', NULL), ($1::uuid, '2026-05-01', NULL)`, e.ccSub)
	rows := []ccRow{{ID: e.cc}, {ID: e.ccSub, ParentID: e.cc}}
	e.must(e.h.loadCostRates(e.ctx, rows))
	if len(rows[1].Rates) != 2 || rows[1].Rates[0].Rate != "" ||
		costRateDefaultDay(rows[1].Rates, false) != time.Now().In(workLocation).Format("2006")+"-01-01" {
		t.Errorf("Verlauf: %+v", rows[1].Rates)
	}
	var num, name, id string
	e.must(e.pool.QueryRow(e.ctx, `SELECT number, name FROM cost_centers WHERE id = $1::uuid`, e.ccSub).Scan(&num, &name))
	e.ccPost(keeper, "/core/costcenters/"+e.ccSub, url.Values{"number": {num}, "name": {name}, "parent_id": {e.cc}, "hourly_rate": {"70"}, "rate_from": {"2026-03-01"}})
	var got string
	e.must(e.pool.QueryRow(e.ctx, `SELECT COALESCE(rate::text, '-') FROM cost_center_rates WHERE cost_center_id = $1::uuid AND valid_from = '2026-03-01' AND removed_at IS NULL`, e.ccSub).Scan(&got))
	if got != "70.00" {
		t.Errorf("Merker nicht ersetzt: %s", got)
	}
	e.must(e.pool.QueryRow(e.ctx, `SELECT id::text FROM cost_center_rates WHERE cost_center_id = $1::uuid AND valid_from = '2026-05-01' AND removed_at IS NULL`, e.ccSub).Scan(&id))
	if w := e.ccPost(keeper, "/core/costcenters/"+e.ccSub+"/rates/"+id+"/remove", url.Values{}); w.Code != http.StatusSeeOther || strings.Contains(w.Header().Get("Location"), "err=") {
		t.Errorf("Merker entfernen: %d %s", w.Code, w.Header().Get("Location"))
	}
}

// Erster eigener Satz einer Unterstelle, deren Hauptstelle schon Sätze hat: heute vorbelegen.
func TestBudgetRateDefaultDaySub(t *testing.T) {
	e := newBudgetEnv(t)
	e.exec(`DELETE FROM cost_center_rates WHERE cost_center_id = ANY($1::uuid[])`, []string{e.cc, e.ccSub})
	now := time.Now().In(workLocation)
	def := func() string {
		rows := []ccRow{{ID: e.cc}, {ID: e.ccSub, ParentID: e.cc}}
		e.must(e.h.loadCostRates(e.ctx, rows))
		return costRateDefaultDay(rows[1].Rates, rows[1].ParentRated)
	}
	if got, want := def(), now.Format("2006")+"-01-01"; got != want {
		t.Errorf("ohne Sätze: %s, erwartet %s", got, want)
	}
	e.exec(`INSERT INTO cost_center_rates (cost_center_id, valid_from, rate) VALUES ($1::uuid, '2026-01-01', 60)`, e.cc)
	if got := def(); got != now.Format(dayISO) {
		t.Errorf("Hauptstelle mit Satz: %s", got)
	}
}

func TestBudgetWorkersSeeNothing(t *testing.T) {
	e := newBudgetEnv(t)
	roles := map[string]string{}
	for _, role := range []string{"worker", "technician", "manager"} {
		roles[role] = e.user("budrole"+role, role, false)
	}
	e.warm()
	e.entry(e.person("Anna"), "project", e.project, 60, "")
	e.exec(`INSERT INTO project_budgets (project_id, labor_plan) VALUES ($1::uuid, 1)`, e.project)
	e.exec(`INSERT INTO project_budget_costs (project_id, kind, cost_date, amount) VALUES ($1::uuid, 'other', now(), 7)`, e.project)
	var cost string
	e.must(e.pool.QueryRow(e.ctx, `SELECT id::text FROM project_budget_costs WHERE project_id = $1::uuid`, e.project).Scan(&cost))
	path := "/projects/" + e.project + "/budget"
	overhaul := func(uid string) string {
		v, err := loadListOverhauls(e.h, e.ctxFor(uid), uid, WidgetInstance{}, nil)
		e.must(err)
		for _, it := range v.([]listItem) {
			if strings.Contains(it.URL, e.project) {
				return it.Sub
			}
		}
		return ""
	}
	for _, role := range []string{"worker", "technician"} {
		uid := roles[role]
		if e.h.budgetSees(e.request(uid), e.project) { // auch der Reiter hängt daran
			t.Errorf("%s: sieht das Budget", role)
		}
		if code := e.getAs(uid, path); code != http.StatusForbidden {
			t.Errorf("%s: GET %d", role, code)
		}
		day := "2026-01-15"
		for p, f := range map[string]url.Values{
			path:                                {"material": {"5"}, "stand": {e.stand()}},
			path + "/costs":                     {"kind": {"other"}, "amount": {"5"}, "date": {day}},
			path + "/costs/" + cost + "/remove": {},
		} {
			if w := e.post(uid, p, f); w.Code == http.StatusOK {
				t.Errorf("%s: POST %s angenommen: %s", role, p, w.Body.String())
			}
		}
		if it, ok := e.widget(uid)[e.project]; ok {
			t.Errorf("%s: Widget %+v", role, it)
		}
		if s := overhaul(uid); strings.Contains(s, "Budget") {
			t.Errorf("%s: Ampel im Widget %q", role, s)
		}
	}
	var n int
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM project_budget_costs WHERE project_id = $1::uuid AND removed_at IS NULL`, e.project).Scan(&n))
	if n != 1 {
		t.Errorf("%d Kosten", n)
	}
	if m := roles["manager"]; !e.h.budgetMay(e.request(m), e.project) || e.getAs(m, path) != http.StatusOK {
		t.Error("Leitung (manager) kommt nicht an das Budget")
	}
}

// at: bestätigte Buchung mit festem Beginn.
func (e *budgetEnv) at(uid, ref, id, start string, min int) {
	e.t.Helper()
	q := `INSERT INTO time_entries (user_id, ref_type, ref_id, started_at, ended_at, duration_min) VALUES ($1::uuid, $2::time_ref_type, $3::uuid,
		$4::timestamptz, $4::timestamptz + make_interval(mins => $5::int), $5::int)`
	_, err := e.pool.Exec(e.ctx, q, uid, ref, id, start, min)
	e.must(err)
}

// ccPost: Formular der Seite Kostenstellen.
func (e *budgetEnv) ccPost(uid, path string, form url.Values) *httptest.ResponseRecorder {
	e.t.Helper()
	r := chi.NewRouter()
	r.Post("/core/costcenters/{id}", e.h.CostCenterSaveWeb)
	r.Post("/core/costcenters/{id}/rates/{rate}/remove", e.h.CostCenterRateRemoveWeb)
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req = req.WithContext(context.WithValue(req.Context(), "user", e.request(uid).Context().Value("user")))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestBudgetRateValidFrom(t *testing.T) {
	e := newBudgetEnv(t)
	boss := e.person("budrate2", e.boss(e.dA)...)
	keeper := e.person("budcc", "costcenters.manage")
	a, b := e.person("Anna"), e.person("Bodo")
	e.warm()
	e.exec(`DELETE FROM cost_center_rates WHERE cost_center_id = $1::uuid`, e.cc)
	set := func(uid, cc, rate, from string) *httptest.ResponseRecorder {
		var num, name, parent string
		e.must(e.pool.QueryRow(e.ctx, `SELECT number, name, COALESCE(parent_id::text, '') FROM cost_centers WHERE id = $1::uuid`, cc).Scan(&num, &name, &parent))
		return e.ccPost(uid, "/core/costcenters/"+cc, url.Values{"number": {num}, "name": {name}, "parent_id": {parent},
			"hourly_rate": {rate}, "rate_from": {from}})
	}
	set(keeper, e.cc, "60", "2026-03-01")
	set(keeper, e.cc, "100", "2026-04-01")
	set(keeper, e.cc, "120", "2026-04-01") // gleiches Datum ersetzt
	var active, all int
	count := func() {
		e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FILTER (WHERE removed_at IS NULL), count(*) FROM cost_center_rates WHERE cost_center_id = $1::uuid`, e.cc).Scan(&active, &all))
	}
	if count(); active != 2 || all != 3 {
		t.Fatalf("Sätze: %d gültig von %d", active, all)
	}
	e.at(a, "project", e.project, "2026-02-28 10:00+01", 60) // vor dem ersten Satz
	e.at(a, "project", e.project, "2026-03-31 12:00+02", 60) // 60
	e.at(a, "project", e.project, "2026-03-31 23:30+02", 60) // über Mitternacht: Tag des Beginns, 60
	e.at(b, "project", e.project, "2026-04-01 00:30+02", 60) // Ortstag 1.4. (UTC noch 31.3.): 120
	e.at(a, "project", e.project, "2026-04-01 12:00+02", 60) // Stichtag: 120
	want := func(step string, min, rated int, cents int64) {
		t.Helper()
		c := e.calc(boss)
		if c.Minutes != min || c.RatedMin != rated || c.Labor != cents {
			t.Errorf("%s: %d/%d min, %d Cent; erwartet %d/%d, %d", step, c.Minutes, c.RatedMin, c.Labor, min, rated, cents)
		}
		s := e.h.budgetSums(e.request(boss), []string{e.project})[e.project]
		if s == nil || s.Minutes != min || s.RatedMin != rated || s.Labor != cents {
			t.Errorf("%s gebündelt: %+v", step, s)
		}
	}
	want("Wechsel", 300, 240, 36000)

	// Unterstelle: ohne eigenen Satz der der Hauptstelle am Buchungstag, danach der eigene
	e.at(a, "maintenance", e.maint, "2026-03-15 08:00+01", 60) // 60
	set(keeper, e.ccSub, "90", "2026-05-01")
	e.at(a, "maintenance", e.maint, "2026-04-15 08:00+02", 60) // noch Hauptstelle: 120
	e.at(a, "maintenance", e.maint, "2026-05-02 08:00+02", 60) // eigener: 90
	want("Unterstelle", 480, 420, 63000)

	// Entfernen nur mit Recht; danach gilt wieder der Satz davor
	var rate string
	e.must(e.pool.QueryRow(e.ctx, `SELECT id::text FROM cost_center_rates WHERE cost_center_id = $1::uuid AND valid_from = '2026-04-01' AND removed_at IS NULL`, e.cc).Scan(&rate))
	path := "/core/costcenters/" + e.cc + "/rates/" + rate + "/remove"
	if w := e.ccPost(boss, path, url.Values{}); w.Code != http.StatusForbidden {
		t.Errorf("ohne Recht entfernt: %d", w.Code)
	}
	if w := e.ccPost(keeper, path, url.Values{}); w.Code != http.StatusSeeOther {
		t.Errorf("entfernen: %d", w.Code)
	}
	// 1.4. 00:30 und 12:00 sowie 15.4. zählen jetzt mit 60
	want("entfernt", 480, 420, 45000)

	// falsche Eingaben ändern nichts
	for _, in := range [][2]string{{"-5", "2026-06-01"}, {"5", "morgen"}, {"5", ""}} {
		if w := set(keeper, e.cc, in[0], in[1]); !strings.Contains(w.Header().Get("Location"), "err=") {
			t.Errorf("%v angenommen", in)
		}
	}
	set(keeper, e.cc, "", "2026-06-01") // leer: kein neuer Satz
	if count(); active != 1 {
		t.Errorf("%d gültige Sätze", active)
	}
	var hist int
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM record_history WHERE ref_type = 'cost_center' AND ref_id = $1::uuid`, e.cc).Scan(&hist))
	if hist != 4 { // drei gespeicherte Sätze, ein entfernter
		t.Errorf("Änderungsverlauf: %d Einträge", hist)
	}
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM record_history WHERE ref_id = ANY($1::uuid[])`, []string{e.cc, e.ccSub})
	})
}
