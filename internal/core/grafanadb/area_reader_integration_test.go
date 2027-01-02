//go:build integration

package grafanadb

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Die freie Abfrage über „PDH“ liefert keine Bestände, Bewegungen, Bestellungen und Messmittel – auch nicht über eine Sicht.
func TestReaderHasNoAreaDataIntegration(t *testing.T) {
	pool := statPool(t)
	ctx := context.Background()
	const pw = "area-reader-pw-0123456789"
	if err := EnsureReader(ctx, pool, pw); err != nil {
		t.Fatal(err)
	}
	raw := connectAs(t, Role, pw)
	for _, q := range []string{
		`SELECT count(*) FROM spare_part_stock`, `SELECT sum(stock_qty) FROM spare_parts`, `SELECT count(*) FROM stock_movements`,
		`SELECT count(*) FROM stock_consumption`, `SELECT count(*) FROM purchase_orders`, `SELECT count(*) FROM kanban_cards`,
		`SELECT count(*) FROM inventory_session_items`, `SELECT count(*) FROM bm_issues_valid`, `SELECT count(*) FROM gauges`,
		`SELECT count(*) FROM framework_contracts`, `SELECT count(*) FROM framework_contract_items`, `SELECT max(new_value) FROM record_history`,
		`SELECT max(old_value) FROM record_history`, `SELECT max(message) FROM record_history`, `SELECT count(*) FROM task_pending_parts`,
		`SELECT max(price) FROM tooling_items`, `SELECT max(cost) FROM tooling_events`, `SELECT max(before::text) FROM tooling_events`,
		`SELECT max(rate) FROM cost_center_rates`, `SELECT max(labor_plan) FROM project_budgets`, `SELECT count(*) FROM due_shifts`, `SELECT count(*) FROM gauge_department`, `SELECT count(*) FROM tooling_stock_moves`,
		`SELECT count(*) FROM stat_stock.parts`, `SELECT count(*) FROM stat_purchase.purchases`, `SELECT count(*) FROM stat_gauge.calibrations`,
	} {
		if _, err := raw.Exec(ctx, q); err == nil || !strings.Contains(err.Error(), "42501") {
			t.Errorf("„PDH“ liest %s: %v", q, err)
		}
	}
	for _, q := range []string{`SELECT count(name) FROM spare_parts`, `SELECT count(*) FROM storage_nodes`, `SELECT count(*) FROM faults`} {
		if _, err := raw.Exec(ctx, q); err != nil {
			t.Errorf("%s: %v", q, err)
		}
	}
	// Neue Tabellen sind erst nach der Einordnung beim nächsten Start lesbar
	if _, err := pool.Exec(ctx, `CREATE TABLE zz_area_new (a int)`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(ctx, `DROP TABLE IF EXISTS zz_area_new`) })
	if _, err := raw.Exec(ctx, `SELECT a FROM zz_area_new`); err == nil {
		t.Error("neue Tabelle ist ohne Einordnung offen")
	}
	checkAreaViews(t, pool, Role, nil)
	checkAreaRefs(t, pool)
	checkMoneyColumns(t, pool)
}

// moneyOK: für „PDH“ offene Spalten der Werkzeuge, Kostenstellen und Projektbudgets, deren Name nach Geld klingt, samt Grund.
var moneyOK = map[string]string{
	"tooling_events.cost_for":        "Verweis auf den Schritt, kein Betrag",
	"tooling_events.status_before":   "Zustand",
	"tooling_uses.unplanned":         "Kennzeichen",
	"project_budgets.material_plan":  "Budget, keine Arbeitszeit",
	"project_budgets.other_plan":     "Budget, keine Arbeitszeit",
	"project_budget_costs.cost_date": "Datum",
	"project_budget_costs.amount":    "Fremdfirmen und Sonstiges, keine Arbeitszeit",
	"project_budget_firms.plan":      "Budget der Fremdfirma",
}

// Neue Spalten mit Preisen, Kosten oder Sätzen bei Werkzeugen, Kostenstellen und Budgets sind gesperrt oder hier begründet.
func checkMoneyColumns(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	rows, err := pool.Query(context.Background(), `SELECT table_name, column_name FROM information_schema.columns
		WHERE table_schema = 'public' AND (table_name LIKE 'tooling%' OR table_name LIKE 'cost_center%' OR table_name LIKE 'project_budget%')
		  AND column_name ~ '(price|cost|rate|amount|cents|euro|labor|wage|plan|total|before)' AND column_name NOT IN ('cost_center_id', 'labor_hours')`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	seen := map[string]bool{}
	for rows.Next() {
		var table, col string
		if err := rows.Scan(&table, &col); err != nil {
			t.Fatal(err)
		}
		name := table + "." + col
		if seen[name] = true; !SensitiveColumn(table, col) && moneyOK[name] == "" {
			t.Errorf("%s ist für „PDH“ offen: in areaColumns aufnehmen oder in moneyOK begründen", name)
		}
	}
	for name := range moneyOK {
		if !seen[name] {
			t.Errorf("moneyOK: %s gibt es nicht", name)
		}
	}
}

// Mit Fachrecht überall: dieselben Tabellen wie „PDH“, dazu genau die der Bereiche.
func TestRawReaderAreasIntegration(t *testing.T) {
	pool := statPool(t)
	ctx := context.Background()
	const pw = "raw-reader-pw-0123456789"
	tables := map[Area]string{AreaStock: `SELECT count(*), (SELECT sum(stock_qty) FROM spare_parts) FROM stock_movements`,
		AreaPurchase: `SELECT count(*) FROM purchase_orders, framework_contracts`, AreaGauge: `SELECT count(*) FROM gauges`,
		AreaCost: `SELECT max(i.price), max(e.cost), max(r.rate), max(b.labor_plan) FROM tooling_items i, tooling_events e, cost_center_rates r, project_budgets b`}
	for _, areas := range [][]Area{{AreaStock}, {AreaStock, AreaPurchase}, {AreaGauge}, {AreaStock, AreaGauge}, {AreaStock, AreaPurchase, AreaGauge}, {AreaCost}, allAreas} {
		role, rolePW, err := EnsureRawReader(ctx, pool, areas, pw)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err = EnsureRawReader(ctx, pool, areas, pw); err != nil {
			t.Errorf("%s noch einmal: %v", role, err)
		}
		conn := connectAs(t, role, rolePW)
		try := func(q string, want bool) {
			t.Helper()
			if _, err := conn.Exec(ctx, q); (err == nil) != want || (err != nil && !strings.Contains(err.Error(), "42501")) {
				t.Errorf("%s: %s: %v", role, q, err)
			}
		}
		for a, q := range tables {
			try(q, slices.Contains(areas, a))
		}
		try(`SELECT max(message), max(new_value) FROM record_history`, len(areas) == len(allAreas))
		try(`SELECT max(cost) FROM tooling_part_events`, slices.Contains(areas, AreaStock) && slices.Contains(areas, AreaCost))
		try(`SELECT count(qty) FROM tooling_part_events`, slices.Contains(areas, AreaStock))
		try(`SELECT count(*) FROM faults`, true)
		try(`SELECT max(password_hash) FROM users`, false)
		try(`SELECT max(value) FROM app_settings`, false)
		try(`SELECT count(*) FROM stat_stock.parts`, false)
		if _, err := conn.Exec(ctx, `CREATE TABLE zz_raw (a int)`); err == nil {
			t.Errorf("%s darf schreiben", role)
		}
		checkAreaViews(t, pool, role, areas)
	}
	if _, _, err := EnsureRawReader(ctx, pool, nil, pw); err == nil {
		t.Error("Leserolle ohne Bereich")
	}
}

// areaRefsOK: für „PDH“ offene Tabellen mit Verweis auf Ersatzteile, Bestellungen, Bewegungen oder Messmittel, samt Grund.
// Neue Tabellen hier nur aufnehmen, wenn sie keine Bestände, Mengenbewegungen, Bestellungen, Preise oder Messmitteldaten tragen –
// sonst gehören sie in areaRules.
var areaRefsOK = map[string]string{
	"infra_components":                 "verbautes Teil je Anlage",
	"infra_part_confirmations":         "bestätigte Ersatzteile je Anlage",
	"lab_values":                       "Messwerte des Labors, vom Messmittel nur die Nummer",
	"part_bom_items":                   "Stücklisten",
	"record_part_needs":                "geplanter Bedarf am Vorgang",
	"spare_part_field_set_assignments": "Stammdaten",
	"spare_part_field_values":          "Stammdaten",
	"tooling_items":                    "Werkzeugakte",
	"tooling_uses":                     "Einsätze; die Menge (qty) ist gesperrt",
}

func checkAreaRefs(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	rows, err := pool.Query(context.Background(), `SELECT DISTINCT c.conrelid::regclass::text, c.confrelid::regclass::text FROM pg_constraint c
		WHERE c.contype = 'f' AND c.confrelid = ANY (ARRAY['spare_parts','purchase_orders','purchase_order_items','stock_movements','gauges',
			'framework_contracts','inventory_sessions']::regclass[]) ORDER BY 1, 2`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	seen := map[string]bool{}
	for rows.Next() {
		var table, ref string
		if err := rows.Scan(&table, &ref); err != nil {
			t.Fatal(err)
		}
		if seen[table] = true; !TableBlocked(table) && areaRefsOK[table] == "" {
			t.Errorf("%s verweist auf %s und ist für „PDH“ offen: in areaRules aufnehmen oder in areaRefsOK begründen", table, ref)
		}
	}
	for table := range areaRefsOK {
		if !seen[table] || TableBlocked(table) {
			t.Errorf("areaRefsOK: %s ist überflüssig", table)
		}
	}
}

// checkAreaViews: keine lesbare Sicht steht auf einer gesperrten Tabelle.
func checkAreaViews(t *testing.T, pool *pgxpool.Pool, role string, areas []Area) {
	t.Helper()
	rows, err := pool.Query(context.Background(), `SELECT DISTINCT v.relname, s.relname, COALESCE(a.attname, '')
		FROM pg_depend d JOIN pg_rewrite w ON w.oid = d.objid AND d.classid = 'pg_rewrite'::regclass
		JOIN pg_class v ON v.oid = w.ev_class AND v.relnamespace = 'public'::regnamespace
		JOIN pg_class s ON s.oid = d.refobjid AND d.refclassid = 'pg_class'::regclass AND s.oid <> v.oid AND s.relnamespace = 'public'::regnamespace
		LEFT JOIN pg_attribute a ON a.attrelid = s.oid AND a.attnum = d.refobjsubid AND a.attnum > 0
		WHERE has_any_column_privilege($1, v.oid, 'SELECT')`, role)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var view, src, col string
		if err := rows.Scan(&view, &src, &col); err != nil {
			t.Fatal(err)
		}
		if tableBlocked(src, areas) || blockedColumns[src+"."+col] || !areaIn(areaColumns[src+"."+col], areas) {
			t.Errorf("%s: Sicht %s liest %s.%s und ist offen", role, view, src, col)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
}
