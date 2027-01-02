//go:build integration

package grafanadb

import (
	"context"
	"strings"
	"testing"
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
		`SELECT count(*) FROM gauge_department`, `SELECT count(*) FROM tooling_stock_moves`,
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
	// keine lesbare Sicht steht auf einer gesperrten Tabelle
	rows, err := pool.Query(ctx, `SELECT DISTINCT v.relname, s.relname, COALESCE(a.attname, '')
		FROM pg_depend d JOIN pg_rewrite w ON w.oid = d.objid AND d.classid = 'pg_rewrite'::regclass
		JOIN pg_class v ON v.oid = w.ev_class AND v.relnamespace = 'public'::regnamespace
		JOIN pg_class s ON s.oid = d.refobjid AND d.refclassid = 'pg_class'::regclass AND s.oid <> v.oid AND s.relnamespace = 'public'::regnamespace
		LEFT JOIN pg_attribute a ON a.attrelid = s.oid AND a.attnum = d.refobjsubid AND a.attnum > 0
		WHERE has_any_column_privilege($1, v.oid, 'SELECT')`, Role)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var view, src, col string
		if err := rows.Scan(&view, &src, &col); err != nil {
			t.Fatal(err)
		}
		if TableBlocked(src) || blockedColumns[src+"."+col] {
			t.Errorf("Sicht %s liest %s.%s und ist für „PDH“ offen", view, src, col)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
}
