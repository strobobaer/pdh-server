//go:build integration

package grafanadb

import (
	"context"
	"strings"
	"testing"
)

// Sichten der Dashboards „Wartung & Termine“ und „Material & Lager“ (Migration 800): Zahlen, Abteilungsgrenze und die
// Trennung der Fachbereiche. Alles in einer Transaktion mit Rollback; die Leserollen werden mit SET LOCAL ROLE nachgestellt.
func TestStatThemeViewsIntegration(t *testing.T) {
	pool := statPool(t)
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	must := func(sql string, args ...any) {
		t.Helper()
		if _, err := tx.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	one := func(sql string, args ...any) (id string) {
		t.Helper()
		if err := tx.QueryRow(ctx, sql, args...).Scan(&id); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		return id
	}
	own := one(`INSERT INTO departments (name) VALUES ('T800-eigene') RETURNING id::text`)
	other := one(`INSERT INTO departments (name) VALUES ('T800-fremd') RETURNING id::text`)
	usr := one(`INSERT INTO users (username, password_hash, first_name, last_name) VALUES ('t800', 'x', 'T', 'T') RETURNING id::text`)
	asset := func(name string, dept any) string {
		return one(`INSERT INTO infrastructure (name, type, department_id) VALUES ($1, 'device', $2::uuid) RETURNING id::text`, name, dept)
	}
	a, f := asset("T800-A", own), asset("T800-F", other)
	none := asset("T800-ohne", nil) // ohne Abteilung
	hidden := asset("T800-versteckt", own)
	must(`UPDATE infrastructure SET hidden_at = now() WHERE id = $1::uuid`, hidden)

	// ── Wartung ──
	const today = `(now() AT TIME ZONE 'Europe/Berlin')::date`
	// due: Ortstag 23:30 Uhr, damit ein Vergleich nach Uhrzeit statt nach Tag auffällt
	task := func(infra, status string, due int, done any, extra string) string {
		id := one(`INSERT INTO maintenance_tasks (title, created_by, infrastructure_id, due_date, status, type, priority, completed_at)
			VALUES ('t800', $1::uuid, $2::uuid, ((`+today+` + $3::int) + time '23:30') AT TIME ZONE 'Europe/Berlin', $4::text::maintenance_status, 'preventive', 'medium',
			        ((`+today+` + $5::int) + time '23:45') AT TIME ZONE 'Europe/Berlin') RETURNING id::text`, usr, infra, due, status, done)
		if extra != "" {
			must(`UPDATE maintenance_tasks SET `+extra+` WHERE id = $1::uuid`, id)
		}
		return id
	}
	task(a, "done", -5, -5, "")                               // am Tag der Fälligkeit, nach der Uhrzeit: pünktlich
	task(a, "done", -9, -6, "")                               // 3 Tage zu spät
	task(a, "skipped", -4, nil, "")                           // zählt nirgends
	task(a, "open", -2, nil, "")                              // überfällig
	task(a, "open", -2, nil, "archived_at = now()")           // archiviert
	task(a, "open", 0, nil, "")                               // heute: noch nicht überfällig
	task(a, "pending", -2, nil, "")                           // wartet ohne Unterbrechung
	task(a, "pending", -2, nil, "wait_until = "+today+" + 5") // Wiedervorlage in 5 Tagen
	paused := task(a, "pending", -3, nil, "")                 // unterbrochen: überfällig
	must(`INSERT INTO maintenance_task_sessions (task_id, user_id, started_at, last_step_at, ended_at, end_kind)
		VALUES ($1::uuid, $2::uuid, now() - interval '3 days', now() - interval '3 days', now() - interval '2 days', 'paused')`, paused, usr)
	task(f, "open", -2, nil, "")
	task(hidden, "open", -2, nil, "")

	// ── Termine ──
	plan := one(`INSERT INTO maintenance_plans (name, infrastructure_id, created_by, active, next_due_at) VALUES ('t800', $1::uuid, $2::uuid, true, now() + interval '20 days') RETURNING id::text`, a, usr)
	task(a, "open", 1, nil, "plan_id = '"+plan+"'::uuid") // der Plan hat einen offenen Auftrag: kein zweiter Termin
	one(`INSERT INTO maintenance_plans (name, infrastructure_id, created_by, active, next_due_at) VALUES ('t800b', $1::uuid, $2::uuid, true, now() + interval '20 days') RETURNING id::text`, a, usr)
	year := one(`INSERT INTO maintenance_plans (name, infrastructure_id, created_by, active, next_due_at, year_plan_at) VALUES ('t800c', $1::uuid, $2::uuid, true, now() + interval '20 days', now()) RETURNING id::text`, a, usr)
	for _, d := range []int{-3, 10, 40} { // vergangener geplanter Termin ohne Auftrag zählt nicht
		must(`INSERT INTO maintenance_visits (plan_id, calc_day, day, state) VALUES ($1::uuid, `+today+` + $2::int, `+today+` + $2::int, 'planned')`, year, d)
	}
	must(`INSERT INTO infra_obligations (infrastructure_id, kind, title, next_due) VALUES
		($1::uuid, 'inspection', 't800', `+today+` - 1), ($1::uuid, 'cybersecurity', 't800', `+today+` - 1), ($2::uuid, 'inspection', 't800', `+today+` - 1)`, a, f)
	withOrder := one(`INSERT INTO infra_obligations (infrastructure_id, kind, title, next_due) VALUES ($1::uuid, 'replacement', 't800', `+today+` - 1) RETURNING id::text`, a)
	task(a, "open", -1, nil, "obligation_id = '"+withOrder+"'::uuid") // Wechselfrist: nur der Auftrag zählt
	must(`INSERT INTO gauges (name, next_due, department_id, infrastructure_id) VALUES ('t800', `+today+` - 1, $1::uuid, $2::uuid)`, own, f)
	must(`INSERT INTO gauges (name, next_due, department_id) VALUES ('t800', `+today+` - 1, $1::uuid)`, other)
	// ohne eigene Abteilung zählen Anlage und Lagerort: beide Abteilungen sehen es (gauge_department)
	gaugeNode := one(`INSERT INTO storage_nodes (name, type, created_by, department_id) VALUES ('T800-Messraum', (enum_range(NULL::storage_node_type))[1], $1::uuid, $2::uuid) RETURNING id::text`, usr, own)
	must(`INSERT INTO gauges (name, next_due, infrastructure_id, storage_node_id) VALUES ('t800', `+today+` + 3, $1::uuid, $2::uuid)`, f, gaugeNode)

	// ── Lager ── (Auslöser aus: es geht um die Sicht, nicht um das Buchen)
	must(`SET LOCAL session_replication_role = replica`)
	node := func(name, dept string) string {
		return one(`INSERT INTO storage_nodes (name, type, created_by, department_id) VALUES ($1, (enum_range(NULL::storage_node_type))[1], $2::uuid, $3::uuid) RETURNING id::text`, name, usr, dept)
	}
	n, nf := node("T800-Lager", own), node("T800-Lager-fremd", other)
	part := func(nr string, stock, min, crit float64, nodes ...string) string {
		id := one(`INSERT INTO spare_parts (part_number, name, unit, stock_qty, min_qty, critical_qty, created_by) VALUES ($1, $1, 'Stk', $2, $3, $4, $5::uuid) RETURNING id::text`, nr, stock, min, crit, usr)
		for _, x := range nodes {
			must(`INSERT INTO spare_part_stock (part_id, storage_node_id, qty) VALUES ($1::uuid, $2::uuid, 1)`, id, x)
		}
		return id
	}
	p := part("T800-1", 2, 5, 2, n, nf) // niedrig und kritisch, in beiden Abteilungen
	p2 := part("T800-2", 5, 5, 2, n)    // niedrig, bestellt
	part("T800-3", 6, 5, 2, n)          // genug
	part("T800-4", 0, 0, 0, n)          // ohne Mindestbestand
	part("T800-5", 1, 5, 0, nf)         // nur fremd
	part("T800-6", 1, 5, 0)             // ohne Abteilung
	// Bestellungen: eine überfällig mit Restmenge (p2), eine Teillieferung ohne Rest (p), ein Angebot, eine fremde
	order := func(nr, status, dept string, due int) string {
		return one(`INSERT INTO purchase_orders (number, status, department_id, wanted_date) VALUES ($1, $2, $3::uuid, `+today+` + $4::int) RETURNING id::text`, nr, status, dept, due)
	}
	o1, o2 := order("T800-B1", "ordered", own, -2), order("T800-B2", "partial", own, 3)
	order("T800-B3", "quote", own, -2)
	order("T800-B4", "closed", own, -2)
	foreign := order("T800-B5", "ordered", other, -2)
	must(`INSERT INTO purchase_order_items (order_id, part_id, qty_ordered) SELECT $1::uuid, id, 3 FROM spare_parts WHERE part_number = 'T800-1'`, foreign)
	must(`INSERT INTO purchase_order_items (order_id, part_id, qty_ordered) VALUES ($1::uuid, $2::uuid, 3)`, o1, p2)
	item := one(`INSERT INTO purchase_order_items (order_id, part_id, qty_ordered) VALUES ($1::uuid, $2::uuid, 3) RETURNING id::text`, o2, p)
	del := one(`INSERT INTO purchase_deliveries (order_id) VALUES ($1::uuid) RETURNING id::text`, o2)
	must(`INSERT INTO purchase_delivery_items (delivery_id, item_id, qty) VALUES ($1::uuid, $2::uuid, 3)`, del, item)

	// Kanban: die Karte zu T800-1 (liegt in beiden Abteilungen) hat die fremde Abteilung bestellt
	must(`INSERT INTO kanban_loops (part_id, card_count, card_qty, storage_node_id) VALUES ($1::uuid, 1, 1, $2::uuid)`, p, nf)
	must(`INSERT INTO kanban_cards (part_id, card_no, status) VALUES ($1::uuid, 1, 'ordered')`, p)

	move := func(typ string, before, after float64, node string, infra, cancels, transfer any) string {
		return one(`INSERT INTO stock_movements (part_id, type, qty, qty_before, qty_after, storage_node_id, infrastructure_id, cancels_id, transfer_id, created_by)
			VALUES ($1::uuid, $2::text::stock_movement_type, abs($3::numeric - $4::numeric), $3, $4, $5::uuid, $6::uuid, $7::uuid, $8::uuid, $9::uuid) RETURNING id::text`,
			p, typ, before, after, node, infra, cancels, transfer, usr)
	}
	move("in", 0, 10, n, nil, nil, nil)      // Zugang
	move("out", 10, 6, n, a, nil, nil)       // Entnahme 4
	move("in", 6, 7, n, a, nil, nil)         // Rückgabe 1
	move("out", 7, 5, n, f, nil, nil)        // Entnahme 2 für die fremde Anlage aus dem eigenen Lager
	move("out", 9, 8, nf, a, nil, nil)       // Entnahme 1 für die eigene Anlage aus dem fremden Lager
	move("out", 8, 7, nf, f, nil, nil)       // ganz fremd
	bad := move("out", 5, 1, n, a, nil, nil) // wird storniert
	move("storno", 1, 5, n, a, bad, nil)
	tr := one(`SELECT gen_random_uuid()::text`)
	move("transfer", 5, 3, n, nil, nil, tr)
	move("transfer", 0, 2, nf, nil, nil, tr)
	move("reserve", 3, 3, n, a, nil, nil)
	move("inventory", 3, 3, n, nil, nil, nil) // Zählung ohne Abweichung
	move("correction", 3, 3, n, nil, nil, nil)
	move("inventory", 3, 2, n, nil, nil, nil)    // Zählung mit Abweichung
	tr2 := one(`SELECT gen_random_uuid()::text`) // Umlagerung aus der fremden in die eigene Abteilung
	move("transfer", 9, 8, nf, nil, nil, tr2)
	move("transfer", 2, 3, n, nil, nil, tr2)
	move("out", 7, 6, nf, none, nil, nil) // fremdes Lager, Anlage ohne Abteilung
	move("out", 6, 5, nf, f, nil, nil)
	// letzte Entnahme von T800-2: in Berlin schon der 02.01.
	one(`INSERT INTO stock_movements (part_id, type, qty, qty_before, qty_after, storage_node_id, created_by, created_at)
		SELECT id, 'out', 1, 2, 1, $1::uuid, $2::uuid, '2027-01-01 23:30+00' FROM spare_parts WHERE part_number = 'T800-2' RETURNING id::text`, n, usr)
	must(`SET LOCAL session_replication_role = origin`)

	type want struct {
		name, sql  string
		mine, full float64
	}
	// Jede Prüfung läuft einmal mit der Leserolle für alles und einmal mit der der Abteilung.
	check := func(schema, all, dept string, list []want) {
		t.Helper()
		for _, role := range []string{all, dept} {
			must(`DO $$ BEGIN IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = '` + role + `') THEN CREATE ROLE ` + role + `; END IF; END $$`)
			must(`GRANT USAGE ON SCHEMA ` + schema + ` TO ` + role)
			must(`GRANT SELECT ON ALL TABLES IN SCHEMA ` + schema + ` TO ` + role)
			must(`SET LOCAL ROLE ` + role)
			for _, c := range list {
				w := c.mine
				if role == all {
					w = c.full
				}
				var got float64
				if err := tx.QueryRow(ctx, `SELECT COALESCE((`+c.sql+`), 0)::float8`).Scan(&got); err != nil {
					t.Fatalf("%s, %s: %v", role, c.name, err)
				}
				if got != w {
					t.Errorf("%s, %s: %v statt %v", role, c.name, got, w)
				}
			}
			for _, x := range []string{"stat_base.asset_sight", "stat_base.area_parts", "stat.assets", "stat_stock.parts", "stat_purchase.purchases", "stat_gauge.calibrations"} {
				if strings.HasPrefix(x, schema+".") {
					continue
				}
				must(`SAVEPOINT x`)
				if _, err := tx.Exec(ctx, `SELECT 1 FROM `+x); err == nil {
					t.Errorf("%s darf %s lesen", role, x)
				}
				must(`ROLLBACK TO SAVEPOINT x`)
			}
			must(`RESET ROLE`)
		}
	}
	has := func(dept string) string {
		return ` AND EXISTS (SELECT 1 FROM unnest(department_names) d WHERE d = '` + dept + `')`
	}
	check(StatSchema, StatRole, DeptRole(own), []want{
		{"Wartung pünktlich", `SELECT count(*) FROM stat.maintenance_terms WHERE on_time AND asset_name LIKE 'T800-%'`, 1, 1},
		{"Wartung verspätet", `SELECT count(*) FROM stat.maintenance_terms WHERE NOT on_time AND asset_name LIKE 'T800-%'`, 1, 1},
		{"Tage verspätet", `SELECT sum(days_late) FROM stat.maintenance_terms WHERE asset_name LIKE 'T800-%'`, 3, 3},
		{"Wartung überfällig", `SELECT count(*) FROM stat.maintenance_terms WHERE is_overdue AND asset_name LIKE 'T800-%'`, 3, 4}, // offen, unterbrochen, Auftrag der Wechselfrist
		{"Wiedervorlage", `SELECT count(*) FROM stat.maintenance_terms WHERE plan_day = ` + today + ` + 5 AND asset_name = 'T800-A'`, 1, 1},
		{"wartet ohne Wiedervorlage: kein Tag", `SELECT count(*) FROM stat.maintenance_terms WHERE status = 'pending' AND NOT is_overdue AND plan_day < ` + today + ` AND asset_name = 'T800-A'`, 0, 0},
		// wie die Tabelle „Termine nach Art“ bis 0.82.551: nicht überfällig und bis in 7 Tagen
		{"wartet ohne Wiedervorlage: nicht in 7 Tagen", `SELECT count(*) FROM stat.appointments WHERE term_kind = 'Wartung' AND NOT is_overdue AND due_day < ` + today + ` AND asset_name LIKE 'T800-%'`, 0, 0},
		{"Termin Wartung überfällig", `SELECT count(*) FROM stat.appointments WHERE is_overdue AND term_kind = 'Wartung' AND asset_name LIKE 'T800-%'`, 2, 3},
		{"Termin geplant", `SELECT count(*) FROM stat.appointments WHERE term_kind = 'Wartung geplant' AND asset_name LIKE 'T800-%'`, 3, 3},
		{"Prüfpflicht", `SELECT count(*) FROM stat.appointments WHERE term_kind = 'Prüfpflicht' AND is_overdue AND asset_name LIKE 'T800-%'`, 1, 2},
		{"Wechselfrist nur einmal", `SELECT count(*) FROM stat.appointments WHERE term_kind = 'Wechselfrist' AND asset_name LIKE 'T800-%'`, 1, 1},
		{"Cybersecurity", `SELECT count(*) FROM stat.appointments WHERE term_kind = 'Sonstige Pflicht' AND asset_name LIKE 'T800-%'`, 0, 0},
		{"Kalibrierung nur mit eigenem Recht", `SELECT count(*) FROM stat.appointments WHERE term_kind = 'Kalibrierung'`, 0, 0},
		{"Auswahl Abteilung", `SELECT count(*) FROM stat.departments WHERE department_name LIKE 'T800-%'`, 1, 2},
	})
	const gauges = `SELECT count(*) FROM stat_gauge.calibrations WHERE department_names::text LIKE '%T800-%'`
	check(AreaGauge.Schema(), AreaRole(AreaGauge, ""), AreaRole(AreaGauge, own), []want{
		{"Kalibrierungen", gauges, 2, 3},
		{"überfällig", gauges + ` AND is_overdue`, 1, 2},
		{"Name der fremden Anlage", gauges + ` AND asset_name = 'T800-F'`, 0, 2},
		{"an fremder Anlage, eigene Abteilung gewählt", gauges + has("T800-eigene"), 2, 2},
		{"fremde Abteilung genannt", gauges + has("T800-fremd"), 0, 2},
	})
	const parts, moves = `SELECT count(*) FROM stat_stock.parts WHERE part_number LIKE 'T800-%'`, `SELECT count(*) FROM stat_stock.stock_moves WHERE part_number = 'T800-1'`
	check(AreaStock.Schema(), AreaRole(AreaStock, ""), AreaRole(AreaStock, own), []want{
		{"Teile niedrig", parts + ` AND is_low`, 2, 4},
		{"Teile kritisch", parts + ` AND is_critical`, 1, 1},
		{"Abteilungen eines Teils", `SELECT cardinality(department_names) FROM stat_stock.parts WHERE part_number = 'T800-1'`, 1, 2},
		{"Gesamtbestand wie auf der Seite des Teils", `SELECT stock_qty FROM stat_stock.parts WHERE part_number = 'T800-1'`, 2, 2},
		{"letzte Entnahme als Ortstag", `SELECT count(*) FROM stat_stock.parts WHERE part_number = 'T800-2' AND last_used_day = DATE '2027-01-02'`, 1, 1},
		{"Zugang", moves + ` AND direction = 'Zugang'`, 1, 1},
		{"Entnahme", moves + ` AND direction = 'Entnahme'`, 3, 6},
		{"Rückgabe", moves + ` AND direction = 'Rückgabe'`, 1, 1},
		{"Umlagerungen in beide Richtungen, je einmal", moves + ` AND direction = 'Umlagerung'`, 2, 2},
		{"Umlagerungen, eigene Abteilung gewählt", moves + ` AND direction = 'Umlagerung'` + has("T800-eigene"), 2, 2},
		{"Umlagerungen, fremde Abteilung gewählt", moves + ` AND direction = 'Umlagerung'` + has("T800-fremd"), 0, 2},
		{"Korrektur nur mit Abweichung", moves + ` AND direction = 'Korrektur'`, 1, 1},
		{"Buchungen", moves, 8, 11},
		{"Auswahl der Abteilung zählt wie ihre Leserolle", moves + has("T800-eigene"), 8, 8},
		{"Verbrauch", `SELECT sum(consumed) FROM stat_stock.stock_moves WHERE part_number = 'T800-1'`, 6, 9},
		{"Name der fremden Anlage", moves + ` AND asset_name = 'T800-F'`, 0, 3},
		{"Name der fremden Abteilung", moves + has("T800-fremd"), 0, 7},
		{"Anlage ohne Abteilung, fremdes Lager", moves + ` AND asset_name = 'T800-ohne'`, 0, 1},
	})
	check(AreaPurchase.Schema(), AreaRole(AreaPurchase, ""), AreaRole(AreaPurchase, own), []want{
		{"erwartet", `SELECT count(*) FROM stat_purchase.purchases WHERE is_awaited AND order_number LIKE 'T800-%'`, 2, 3},
		{"überfällig", `SELECT count(*) FROM stat_purchase.purchases WHERE is_late AND order_number LIKE 'T800-%'`, 1, 2},
		{"offen", `SELECT count(*) FROM stat_purchase.purchases WHERE is_open AND order_number LIKE 'T800-%'`, 3, 4},
		{"niedrig", `SELECT count(*) FROM stat_purchase.low_parts WHERE part_number LIKE 'T800-%'`, 2, 4},
		{"niedrig und bestellt", `SELECT count(*) FROM stat_purchase.low_parts WHERE is_ordered AND part_number LIKE 'T800-%'`, 1, 2}, // T800-1 hat die fremde Abteilung bestellt
	})
	kanban := func(name string, node any, count float64) {
		must(`UPDATE kanban_loops SET storage_node_id = $2::uuid WHERE part_id = $1::uuid`, p, node)
		check(AreaPurchase.Schema(), AreaRole(AreaPurchase, ""), AreaRole(AreaPurchase, own), []want{
			{"Kanban-Karte, Regelkreis " + name, `SELECT count(*) FROM stat_purchase.low_parts WHERE is_ordered AND part_number = 'T800-1'`, count, 1}})
	}
	kanban("der eigenen Abteilung", n, 1)
	kanban("ohne Lagerort", nil, 0)
	// Ohne passende Leserolle (auch der Eigentümer) bleiben die Fachsichten leer
	if n := one(`SELECT ((SELECT count(*) FROM stat_stock.parts) + (SELECT count(*) FROM stat_stock.stock_moves)
		+ (SELECT count(*) FROM stat_purchase.purchases) + (SELECT count(*) FROM stat_gauge.calibrations))::text`); n != "0" {
		t.Errorf("ohne Leserolle: %s Zeilen", n)
	}
}
