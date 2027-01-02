//go:build integration

package grafanadb

import (
	"context"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"pdh/pkg/database"
)

const migrationsDir = "../../../migrations"

func statPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("PDH_TEST_DSN")
	if dsn == "" {
		t.Skip("PDH_TEST_DSN nicht gesetzt")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if err := database.RunMigrations(ctx, pool, migrationsDir); err != nil {
		t.Fatal(err)
	}
	return pool
}

// Die Statistik-Migrationen lassen sich beliebig oft ausführen (wiederholbar), in ihrer Reihenfolge –
// danach gilt wieder der Stand mit Abteilungsgrenze (458, Zeiten: 471); 461 (Produktionszeit) verträgt sich mit dem Wiederholen.
func TestStatMigrationTwice(t *testing.T) {
	pool := statPool(t)
	ctx := context.Background()
	for i := 1; i <= 2; i++ {
		for _, f := range []string{"453_statistics_views", "457_statistics_time_daily", "458_statistics_department_sight",
			"461_production_calendar", "461_production_calendar", "468_planned_stop", "469_statistics_planned_records",
			"471_statistics_time_construction", "567_statistics_energy_consumption", "570_time_entries_gone_records", "800_statistics_maintenance_stock"} {
			b, err := os.ReadFile(migrationsDir + "/" + f + ".up.sql")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := pool.Exec(ctx, string(b)); err != nil {
				t.Fatalf("%s, Lauf %d: %v", f, i, err)
			}
		}
	}
}

// Jede Abfrage der mitgelieferten Dashboards läuft, und gekennzeichnete Störungen, Tickets und Aufgaben zählen getrennt
// als „geplant“ statt als offen (gemessen als Zuwachs, die Datenbank darf schon Daten haben; Rollback am Ende).
func TestStatDashboardsPlannedIntegration(t *testing.T) {
	pool := statPool(t)
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)

	queries := map[string][]string{} // „Dashboard/Panel“ → Abfragen
	macros := strings.NewReplacer("$__timeFilter(created_at)", "created_at > now() - interval '30 days'",
		"$__timeFilter(resolved_at)", "resolved_at > now() - interval '30 days'",
		"$__timeFilter(started_at)", "started_at > now() - interval '30 days'",
		"$__timeFilter(week)", "week > now() - interval '30 days'", "$__timeFilter(day)", "day > now() - interval '30 days'",
		"$__timeFilter(hour)", "hour > now() - interval '30 days'",
		"$__timeFilter(completed_at)", "completed_at > now() - interval '30 days'", "$__timeFilter(booked_at)", "booked_at > now() - interval '30 days'",
		"IN ($dept)", "IN ('P469-Abteilung')", "IN ($asset)", "IN ('P469-Presse')")
	group := regexp.MustCompile(`\$__timeGroupAlias\((\w+), '1\w'\)`)
	files, _ := filepath.Glob("../../../grafana/provisioning/dashboards/*.json")
	for _, f := range files {
		if filepath.Base(f) == "pdh-serverauslastung.json" { // eigene Leserolle: load_integration_test.go
			continue
		}
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var d struct {
			UID    string
			Panels []struct {
				ID      int
				Targets []struct{ RawSQL string }
				Panels  []struct { // eingeklappte Zeile
					ID      int
					Targets []struct{ RawSQL string }
				}
			}
		}
		if err := json.Unmarshal(raw, &d); err != nil {
			t.Fatal(err)
		}
		for _, row := range d.Panels {
			for _, p := range row.Panels {
				for _, tg := range p.Targets {
					key := d.UID + "/" + strconv.Itoa(p.ID)
					queries[key] = append(queries[key], group.ReplaceAllString(macros.Replace(tg.RawSQL), `date_trunc('week', $1) AS "time"`))
				}
			}
			p := row
			for _, tg := range p.Targets {
				key := d.UID + "/" + strconv.Itoa(p.ID)
				queries[key] = append(queries[key], group.ReplaceAllString(macros.Replace(tg.RawSQL), `date_trunc('week', $1) AS "time"`))
			}
		}
	}
	// Summe je Spaltenname über alle Zeilen und Abfragen eines Panels
	sums := func(key string) map[string]float64 {
		t.Helper()
		out := map[string]float64{}
		if len(queries[key]) == 0 {
			t.Fatalf("Panel %s fehlt", key)
		}
		for _, q := range queries[key] {
			rows, err := tx.Query(ctx, q)
			if err != nil {
				t.Fatalf("%s: %v\n%s", key, err, q)
			}
			for rows.Next() {
				vals, err := rows.Values()
				if err != nil {
					t.Fatal(err)
				}
				for i, v := range vals {
					name := rows.FieldDescriptions()[i].Name
					switch n := v.(type) {
					case int64:
						out[name] += float64(n)
					case float64:
						out[name] += n
					}
				}
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				t.Fatalf("%s: %v\n%s", key, err, q)
			}
		}
		return out
	}
	before := map[string]map[string]float64{}
	for key := range queries {
		before[key] = sums(key)
	}

	one := func(sql string, args ...any) (id string) {
		t.Helper()
		if err := tx.QueryRow(ctx, sql, args...).Scan(&id); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		return id
	}
	dept := one(`INSERT INTO departments (name) VALUES ('P469-Abteilung') RETURNING id::text`)
	usr := one(`INSERT INTO users (username, password_hash, first_name, last_name) VALUES ('p469-user', 'x', 'P', 'Test') RETURNING id::text`)
	a := one(`INSERT INTO infrastructure (name, type, department_id) VALUES ('P469-Presse', 'device', $1::uuid) RETURNING id::text`, dept)
	// je Art: ein offener Vorgang und zwei offene gekennzeichnete, alle überfällig
	for _, planned := range []bool{false, true, true} {
		one(`INSERT INTO faults (title, created_by, infrastructure_id, severity, status, due_date, planned_offhours)
			VALUES ('p469', $1::uuid, $2::uuid, 'low', 'detected', now() - interval '1 day', $3) RETURNING id::text`, usr, a, planned)
		one(`INSERT INTO tickets (title, created_by, infrastructure_id, priority, status, due_date, planned_offhours)
			VALUES ('p469', $1::uuid, $2::uuid, 'low', 'open', now() - interval '1 day', $3) RETURNING id::text`, usr, a, planned)
		one(`INSERT INTO tasks (title, created_by, infrastructure_id, priority, status, due_date, planned_offhours)
			VALUES ('p469', $1::uuid, $2::uuid, 'low', 'open', current_date - 1, $3) RETURNING id::text`, usr, a, planned)
	}

	// Verbrauch: Zähler mit Zuwachs statt Stand, auch über die Stunde hinweg und nach einem Sprung zurück; der Rohstand
	// unter einer berechneten Messstelle zählt nicht noch einmal
	meter := func(key, kind, formula string, vals ...float64) {
		id := one(`INSERT INTO energy_meters (meter_key, name, infrastructure_id, kind, unit, formula) VALUES ($1, $1, $2::uuid, $3, 'kWh', $4) RETURNING id::text`, key, a, kind, formula)
		for i, v := range vals {
			if _, err := tx.Exec(ctx, `INSERT INTO energy_values (meter_id, ts, value) VALUES ($1::uuid, date_trunc('hour', now()) - interval '3 hours' + $2 * interval '25 minutes', $3)`, id, i, v); err != nil {
				t.Fatal(err)
			}
		}
	}
	meter("P567-ROH", "counter", "", 100, 101, 103, 0, 1)
	meter("P567", "counter", "[P567-ROH]", 10, 11, 13, 13, 14)     // 4
	meter("P567-EIGEN", "counter", "", 500, 502, 502, 504, 2, 2.5) // 4,5
	meter("P567-VERBRAUCH", "consumption", "", 1.5, 2.5)           // 4
	meter("P567-ZWEIT", "counter", "[P567-ROH]", 0, 1, 3, 3, 4)    // zweite berechnete über demselben Rohstand: zählt nicht noch einmal
	if _, err := tx.Exec(ctx, `UPDATE energy_meters SET created_at = created_at + interval '1 minute' WHERE meter_key = 'P567-ZWEIT'`); err != nil {
		t.Fatal(err)
	}
	// zwei Zähler gleichen Namens an derselben Anlage bleiben zwei
	if _, err := tx.Exec(ctx, `UPDATE energy_meters SET name = 'P567-gleich' WHERE meter_key IN ('P567', 'P567-EIGEN')`); err != nil {
		t.Fatal(err)
	}
	var same, bars int
	if err := tx.QueryRow(ctx, `SELECT count(DISTINCT meter_key) FROM stat.energy_consumption_hourly WHERE meter_name = 'P567-gleich'`).Scan(&same); err != nil || same != 2 {
		t.Errorf("gleichnamige Zähler in der Sicht: %d (2) %v", same, err)
	}
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM (`+queries["pdh-anlagen-energie/12"][0]+`) q WHERE "Messstelle" LIKE 'P567-gleich%'`).Scan(&bars); err != nil || bars != 2 {
		t.Errorf("gleichnamige Zähler im Dashboard: %d Balken (2) %v", bars, err)
	}

	for _, c := range []struct {
		panel, column string
		want          float64
	}{
		{"pdh-betrieb/1", "Störungen", 1}, {"pdh-betrieb/1", "geplant", 2},
		{"pdh-betrieb/2", "Tickets", 1}, {"pdh-betrieb/2", "geplant", 2},
		{"pdh-betrieb/3", "Aufgaben", 1}, {"pdh-betrieb/3", "geplant", 2},
		{"pdh-betrieb/5", "Überfällig", 3}, {"pdh-betrieb/5", "geplant", 6},
		{"pdh-betrieb/9", "Störungen", 1}, {"pdh-betrieb/9", "Tickets", 1}, {"pdh-betrieb/9", "Aufgaben", 1}, {"pdh-betrieb/9", "geplant", 6},
		{"pdh-betrieb/10", "Offen", 3}, {"pdh-betrieb/10", "geplant", 6},
		{"pdh-overview/1", "Störungen", 1}, {"pdh-overview/1", "geplant", 2},
		{"pdh-overview/2", "Tickets", 1}, {"pdh-overview/2", "geplant", 2},
		{"pdh-overview/3", "Störungen", 1}, {"pdh-overview/3", "geplant", 2},
		{"pdh-overview/5", "Störungen", 1}, {"pdh-overview/5", "Tickets", 1}, {"pdh-overview/5", "Störungen geplant", 2}, {"pdh-overview/5", "Tickets geplant", 2},
		{"pdh-overview/7", "Störungen", 1}, {"pdh-overview/7", "geplant", 2},
		{"pdh-vorgaenge/1", "Störungen", 1}, {"pdh-vorgaenge/1", "geplant", 2},
		{"pdh-vorgaenge/2", "Tickets", 1}, {"pdh-vorgaenge/2", "geplant", 2},
		{"pdh-vorgaenge/3", "Aufgaben", 1}, {"pdh-vorgaenge/3", "geplant", 2},
		{"pdh-vorgaenge/5", "Überfällig", 3}, {"pdh-vorgaenge/5", "geplant", 6},
		{"pdh-vorgaenge/7", "Anzahl", 1}, {"pdh-vorgaenge/8", "Anzahl", 1},
		{"pdh-vorgaenge/9", "Anzahl", 3}, {"pdh-vorgaenge/9", "geplant", 6},
		{"pdh-vorgaenge/10", "Offen", 3}, {"pdh-vorgaenge/10", "Überfällig", 3}, {"pdh-vorgaenge/10", "Geplant offen", 6},
		{"pdh-vorgaenge/12", "Neu", 1}, {"pdh-vorgaenge/12", "Neu geplant", 2},
		{"pdh-vorgaenge/13", "Neu", 1}, {"pdh-vorgaenge/13", "Neu geplant", 2},
		{"pdh-anlagen-energie/3", "Störungen", 1}, {"pdh-anlagen-energie/3", "geplant", 2},
		{"pdh-anlagen-energie/8", "Störungen", 1}, {"pdh-anlagen-energie/8", "geplant", 2},
		{"pdh-stoerungen-stillstand/1", "Störungen", 1}, {"pdh-stoerungen-stillstand/1", "geplant", 2},
		{"pdh-stoerungen-stillstand/3", "Störungen", 1}, {"pdh-stoerungen-stillstand/3", "geplant", 2},
		{"pdh-stoerungen-stillstand/7", "Anlage läuft", 1}, {"pdh-stoerungen-stillstand/10", "Störungen", 1}, {"pdh-stoerungen-stillstand/13", "Anzahl", 1},
		{"pdh-anlagen-energie/10", "Verbrauch", 12.5}, {"pdh-anlagen-energie/11", "Verbrauch", 12.5}, {"pdh-anlagen-energie/12", "Verbrauch", 12.5},
	} {
		if got := sums(c.panel)[c.column] - before[c.panel][c.column]; got != c.want {
			t.Errorf("%s „%s“: Zuwachs %v (%v)", c.panel, c.column, got, c.want)
		}
	}

	// Überfällig wie im PDH: wartende Vorgänge zählen nicht, unterbrochene Wartungen schon, heute Fälliges noch nicht
	late := map[string]float64{}
	for _, k := range []string{"pdh-betrieb/5", "pdh-vorgaenge/5", "pdh-vorgaenge/10"} {
		late[k] = sums(k)["Überfällig"]
	}
	for _, q := range []string{
		`INSERT INTO faults (title, created_by, infrastructure_id, severity, status, due_date) VALUES ('p469w', $1::uuid, $2::uuid, 'low', 'pending', now() - interval '2 days') RETURNING id::text`,
		`INSERT INTO tickets (title, created_by, infrastructure_id, priority, status, due_date) VALUES ('p469w', $1::uuid, $2::uuid, 'low', 'pending', now() - interval '2 days') RETURNING id::text`,
		`INSERT INTO tasks (title, created_by, infrastructure_id, priority, status, due_date) VALUES ('p469w', $1::uuid, $2::uuid, 'low', 'pending', current_date - 2) RETURNING id::text`,
		`INSERT INTO maintenance_tasks (title, created_by, infrastructure_id, due_date, status, type, priority) VALUES ('p469w', $1::uuid, $2::uuid, now() - interval '2 days', 'pending', 'preventive', 'low') RETURNING id::text`,
		`INSERT INTO tickets (title, created_by, infrastructure_id, priority, status, due_date) VALUES ('p469h', $1::uuid, $2::uuid, 'low', 'open', (now() AT TIME ZONE 'Europe/Berlin')::date::timestamp AT TIME ZONE 'Europe/Berlin') RETURNING id::text`,
	} {
		one(q, usr, a)
	}
	paused := one(`INSERT INTO maintenance_tasks (title, created_by, infrastructure_id, due_date, status, type, priority) VALUES ('p469u', $1::uuid, $2::uuid, now() - interval '2 days', 'pending', 'preventive', 'low') RETURNING id::text`, usr, a)
	if _, err := tx.Exec(ctx, `INSERT INTO maintenance_task_sessions (task_id, user_id, started_at, last_step_at, ended_at, end_kind)
		VALUES ($1::uuid, $2::uuid, now() - interval '3 days', now() - interval '3 days', now() - interval '2 days', 'paused')`, paused, usr); err != nil {
		t.Fatal(err)
	}
	for k, old := range late {
		if got := sums(k)["Überfällig"] - old; got != 1 {
			t.Errorf("%s: überfällig Zuwachs %v (1: nur die unterbrochene Wartung)", k, got)
		}
	}
}

// In den Sichten stehen keine Personen, keine Freitexte, keine Kennungen.
var forbiddenStatColumn = regexp.MustCompile(`(?i)(^|_)(user|username|email|password|title|description|note|created_by|assigned|first_name|last_name|id)(_|$)`)

func TestStatViewsContent(t *testing.T) {
	pool := statPool(t)
	ctx := context.Background()

	rows, err := pool.Query(ctx, `SELECT table_schema, table_name, column_name FROM information_schema.columns WHERE table_schema IN ('stat', 'stat_stock', 'stat_purchase', 'stat_gauge')`)
	if err != nil {
		t.Fatal(err)
	}
	var cols int
	for rows.Next() {
		var s, tbl, c string
		if err := rows.Scan(&s, &tbl, &c); err != nil {
			t.Fatal(err)
		}
		cols++
		if forbiddenStatColumn.MatchString(c) {
			t.Errorf("%s.%s.%s: Spalte mit Personenbezug oder Freitext in einer Sicht für alle", s, tbl, c)
		}
	}
	rows.Close()
	if cols == 0 {
		t.Fatal("Schema stat ist leer")
	}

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
	var dept, root, aID, cID, hiddenID, proj, usr string
	one := func(dst *string, sql string, args ...any) {
		t.Helper()
		if err := tx.QueryRow(ctx, sql, args...).Scan(dst); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	one(&dept, `INSERT INTO departments (name) VALUES ('G1-Abteilung') RETURNING id::text`)
	one(&usr, `INSERT INTO users (username, password_hash, first_name, last_name) VALUES ('g1-user', 'x', 'Erika', 'Muster') RETURNING id::text`)
	one(&root, `INSERT INTO infrastructure (name, type, department_id) VALUES ('G1-Halle', 'building', $1::uuid) RETURNING id::text`, dept)
	one(&aID, `INSERT INTO infrastructure (name, type, parent_id) VALUES ('G1-Presse', 'device', $1::uuid) RETURNING id::text`, root)
	one(&proj, `INSERT INTO projects (name, created_by) VALUES ('G1-Bau', $1::uuid) RETURNING id::text`, usr)
	one(&cID, `INSERT INTO infrastructure (name, type, parent_id, construction_project_id, construction_since, construction_by) VALUES ('G1-Neubau', 'device', $1::uuid, $2::uuid, now(), $3::uuid) RETURNING id::text`, root, proj, usr)
	one(&hiddenID, `INSERT INTO infrastructure (name, type, parent_id, hidden_at) VALUES ('G1-Versteckt', 'device', $1::uuid, now()) RETURNING id::text`, root)

	// Störungen: zwei an der Presse (eine offen, eine gelöst), eine ohne Anlage, je eine im Bau und an der versteckten Anlage
	must(`INSERT INTO faults (title, created_by, infrastructure_id, severity, status) VALUES ('g1-a', $1::uuid, $2::uuid, 'high', 'in_progress')`, usr, aID)
	must(`INSERT INTO faults (title, created_by, infrastructure_id, severity, status, resolved_at) VALUES ('g1-b', $1::uuid, $2::uuid, 'low', 'resolved', now())`, usr, aID)
	must(`INSERT INTO faults (title, created_by, severity, status) VALUES ('g1-c', $1::uuid, 'medium', 'detected')`, usr)
	must(`INSERT INTO faults (title, created_by, infrastructure_id, severity, status) VALUES ('g1-bau', $1::uuid, $2::uuid, 'high', 'detected')`, usr, cID)
	must(`INSERT INTO faults (title, created_by, infrastructure_id, severity, status) VALUES ('g1-hidden', $1::uuid, $2::uuid, 'high', 'detected')`, usr, hiddenID)

	var all, open, fromPress, bau int
	if err := tx.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE is_open),
		count(*) FILTER (WHERE asset_name = 'G1-Presse' AND department_name = 'G1-Abteilung'),
		count(*) FILTER (WHERE asset_name IN ('G1-Neubau', 'G1-Versteckt'))
		FROM stat.faults WHERE created_at >= now() - interval '1 minute'`).Scan(&all, &open, &fromPress, &bau); err != nil {
		t.Fatal(err)
	}
	if all != 3 || open != 2 || fromPress != 2 || bau != 0 {
		t.Errorf("stat.faults: alle %d (3), offen %d (2), Presse %d (2), Bau/versteckt %d (0)", all, open, fromPress, bau)
	}
	var ohne string
	if err := tx.QueryRow(ctx, `SELECT department_name FROM stat.faults WHERE asset_name = 'ohne Anlage' AND created_at >= now() - interval '1 minute'`).Scan(&ohne); err != nil || ohne != "ohne Abteilung" {
		t.Errorf("Störung ohne Anlage: %q %v", ohne, err)
	}
	// Anlage im Bau und versteckte Anlage fehlen auch im Verzeichnis, die Presse erbt die Abteilung der Halle
	var presse, neu int
	if err := tx.QueryRow(ctx, `SELECT count(*) FILTER (WHERE asset_name = 'G1-Presse' AND department_name = 'G1-Abteilung'),
		count(*) FILTER (WHERE asset_name IN ('G1-Neubau', 'G1-Versteckt')) FROM stat.assets`).Scan(&presse, &neu); err != nil || presse != 1 || neu != 0 {
		t.Errorf("stat.assets: Presse %d (1), Bau/versteckt %d (0) %v", presse, neu, err)
	}

	must(`INSERT INTO tickets (title, created_by, infrastructure_id, priority, status) VALUES ('g1-t', $1::uuid, $2::uuid, 'critical', 'open')`, usr, aID)
	must(`INSERT INTO tasks (title, created_by, infrastructure_id, status, priority, due_date) VALUES ('g1-task', $1::uuid, $2::uuid, 'open', 'high', current_date - 3)`, usr, aID)
	must(`INSERT INTO maintenance_tasks (title, created_by, infrastructure_id, due_date, status, type, priority) VALUES ('g1-w', $1::uuid, $2::uuid, now() - interval '2 days', 'open', 'preventive', 'medium')`, usr, aID)
	for _, q := range []struct{ name, sql string }{
		{"Tickets", `SELECT count(*) FROM stat.tickets WHERE is_open AND priority = 'critical' AND asset_name = 'G1-Presse'`},
		{"Aufgaben", `SELECT count(*) FROM stat.tasks WHERE is_open AND due_date < now() AND asset_name = 'G1-Presse'`},
		{"Wartung", `SELECT count(*) FROM stat.maintenance WHERE is_open AND due_date < now() AND kind = 'preventive' AND asset_name = 'G1-Presse'`},
	} {
		var n int
		if err := tx.QueryRow(ctx, q.sql).Scan(&n); err != nil || n != 1 {
			t.Errorf("%s: %d (1) %v", q.name, n, err)
		}
	}

	// Stillstand: ein laufender und ein beendeter von 60 Minuten
	must(`INSERT INTO downtimes (infrastructure_id, started_at, ended_at, reason_name) VALUES ($1::uuid, now() - interval '3 hours', now() - interval '2 hours', 'Werkzeugwechsel')`, aID)
	must(`INSERT INTO downtimes (infrastructure_id, started_at) VALUES ($1::uuid, now() - interval '30 minutes')`, aID)
	var running int
	var mins float64
	if err := tx.QueryRow(ctx, `SELECT count(*) FILTER (WHERE is_running), COALESCE(sum(duration_min) FILTER (WHERE NOT is_running), 0) FROM stat.downtimes WHERE asset_name = 'G1-Presse'`).Scan(&running, &mins); err != nil || running != 1 || mins < 59.9 || mins > 60.1 {
		t.Errorf("stat.downtimes: laufend %d (1), Minuten %.1f (60) %v", running, mins, err)
	}

	// Energie: zwei Minutenwerte einer Messstelle ergeben eine Stunde
	var meter string
	one(&meter, `INSERT INTO energy_meters (meter_key, name, infrastructure_id, kind, unit) VALUES ('g1-m', 'G1-Strom', $1::uuid, 'consumption', 'kWh') RETURNING id::text`, aID)
	must(`INSERT INTO energy_values (meter_id, ts, value) VALUES ($1::uuid, date_trunc('hour', now()) + interval '1 minute', 1.5), ($1::uuid, date_trunc('hour', now()) + interval '2 minutes', 2.5)`, meter)
	var total float64
	if err := tx.QueryRow(ctx, `SELECT total FROM stat.energy_hourly WHERE meter_name = 'G1-Strom' AND unit = 'kWh'`).Scan(&total); err != nil || total != 4 {
		t.Errorf("stat.energy_hourly: %v (4) %v", total, err)
	}

	// Zeit: 90 Minuten Störungszeit ergeben 1,5 Stunden in der Wochensumme ohne Person
	var fault string
	one(&fault, `SELECT id::text FROM faults WHERE title = 'g1-a'`)
	must(`INSERT INTO time_entries (user_id, ref_type, ref_id, started_at, ended_at, duration_min) VALUES ($1::uuid, 'fault', $2::uuid, now() - interval '2 hours', now() - interval '30 minutes', 90)`, usr, fault)
	var hours float64
	if err := tx.QueryRow(ctx, `SELECT COALESCE(sum(hours), 0) FROM stat.time_weekly WHERE kind = 'Störung' AND week >= date_trunc('week', now() - interval '1 day')`).Scan(&hours); err != nil || hours < 1.49 {
		t.Errorf("stat.time_weekly: %v Stunden (1,5) %v", hours, err)
	}

	// Personenbezug: erst ab 5 Personen in einer Abteilung
	must(`UPDATE users SET department_id = $1::uuid WHERE id = $2::uuid`, dept, usr)
	var visible int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM stat_person.time_by_person WHERE person = 'Erika Muster'`).Scan(&visible); err != nil || visible != 0 {
		t.Errorf("eine Person allein in der Abteilung darf nicht erscheinen: %d %v", visible, err)
	}
	for i := 0; i < 4; i++ {
		must(`INSERT INTO users (username, password_hash, first_name, last_name, department_id) VALUES ($1, 'x', 'Fünf', 'Gruppe', $2::uuid)`, "g1-gruppe-"+string(rune('a'+i)), dept)
	}
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM stat_person.time_by_person WHERE person = 'Erika Muster' AND hours >= 1.49`).Scan(&visible); err != nil || visible != 1 {
		t.Errorf("ab 5 Personen: %d (1) %v", visible, err)
	}
}

// Die Leserollen sehen nur ihr Schema, nie public, und können nichts schreiben.
func TestStatRolesIntegration(t *testing.T) {
	pool := statPool(t)
	ctx := context.Background()
	const pw = "g1-test-pw-0123456789"
	if err := EnsureStatReaders(ctx, pool, pw); err != nil {
		t.Fatal(err)
	}
	if err := EnsureStatReaders(ctx, pool, pw); err != nil { // zweimal
		t.Fatalf("zweiter Lauf: %v", err)
	}
	if err := EnsureStatReaders(ctx, pool, ""); err != nil {
		t.Fatal(err)
	}
	connect := func(role string) *pgx.Conn {
		u, err := url.Parse(os.Getenv("PDH_TEST_DSN"))
		if err != nil {
			t.Fatal(err)
		}
		u.User = url.UserPassword(role, pw)
		c, err := pgx.Connect(ctx, u.String())
		if err != nil {
			t.Fatalf("%s: %v", role, err)
		}
		t.Cleanup(func() { c.Close(ctx) })
		return c
	}
	denied := func(c *pgx.Conn, sql string) {
		t.Helper()
		rows, err := c.Query(ctx, sql)
		if err == nil {
			rows.Close()
			err = rows.Err()
		}
		if err == nil {
			t.Errorf("%q hätte abgelehnt werden müssen", sql)
		}
	}
	allowed := func(c *pgx.Conn, sql string) {
		t.Helper()
		rows, err := c.Query(ctx, sql)
		if err == nil {
			rows.Close()
			err = rows.Err()
		}
		if err != nil {
			t.Errorf("%q: %v", sql, err)
		}
	}

	st := connect(StatRole)
	allowed(st, `SELECT count(*) FROM stat.faults`)
	allowed(st, `SELECT count(*) FROM faults`) // search_path = stat
	for _, q := range []string{
		`SELECT count(*) FROM public.users`, `SELECT count(*) FROM public.faults`, `SELECT * FROM public.app_settings`,
		`SELECT count(*) FROM stat_base.asset_dim`, `SELECT count(*) FROM stat_person.time_by_person`,
		`INSERT INTO stat.assets VALUES ('x','y','z')`, `DELETE FROM public.faults`, `CREATE TABLE stat.x (a int)`, `CREATE TABLE public.x (a int)`,
		`COPY public.users TO STDOUT`,
	} {
		denied(st, q)
	}
	// SET ROLE und search_path-Tricks öffnen nichts
	denied(st, `SET ROLE pdh_grafana`)
	denied(st, `SET ROLE postgres`)
	if _, err := st.Exec(ctx, `SET search_path = public, stat`); err == nil {
		denied(st, `SELECT count(*) FROM users`)
	}

	pe := connect(PersonRole)
	allowed(pe, `SELECT count(*) FROM stat_person.time_by_person`)
	for _, q := range []string{`SELECT count(*) FROM stat.faults`, `SELECT count(*) FROM public.users`, `SELECT count(*) FROM users`, `DELETE FROM stat_person.time_by_person`} {
		denied(pe, q)
	}
	var ro string
	if err := st.QueryRow(ctx, `SHOW default_transaction_read_only`).Scan(&ro); err != nil || !strings.EqualFold(ro, "on") {
		t.Errorf("default_transaction_read_only = %q %v", ro, err)
	}
	var to string
	if err := st.QueryRow(ctx, `SHOW statement_timeout`).Scan(&to); err != nil || to != "15s" {
		t.Errorf("statement_timeout = %q %v", to, err)
	}
}

// Alle Abfragen der mitgelieferten Dashboards laufen mit der jeweiligen Leserolle gegen die Sichten
// (Grafana-Makros werden durch gleichwertigen SQL-Text ersetzt).
func TestStatDashboardsRunIntegration(t *testing.T) {
	pool := statPool(t)
	ctx := context.Background()
	const pw = "g1-test-pw-0123456789"
	if err := EnsureStatReaders(ctx, pool, pw); err != nil {
		t.Fatal(err)
	}
	timeFilter := regexp.MustCompile(`\$__timeFilter\(([^)]+)\)`)
	timeGroup := regexp.MustCompile(`\$__timeGroupAlias\(([^,]+),\s*'1([wdh])'\)`)
	units := map[string]string{"w": "week", "d": "day", "h": "hour"}
	prep := func(sql string) string {
		sql = timeFilter.ReplaceAllString(sql, "$1 BETWEEN now() - interval '90 days' AND now()")
		sql = timeGroup.ReplaceAllStringFunc(sql, func(m string) string {
			g := timeGroup.FindStringSubmatch(m)
			return "date_trunc('" + units[g[2]] + "', " + g[1] + ") AS \"time\""
		})
		return strings.NewReplacer("$dept", "'ohne Abteilung'", "$asset", "'ohne Anlage'").Replace(sql)
	}
	areas := map[Area]*pgx.Conn{}
	for _, a := range []Area{AreaStock, AreaPurchase, AreaGauge} {
		for i := 0; i < 2; i++ {
			role, rolePW, err := EnsureAreaReader(ctx, pool, a, "", pw)
			if err != nil {
				t.Fatal(err)
			}
			if i == 1 {
				areas[a] = connectAs(t, role, rolePW)
			}
		}
	}
	for _, d := range []struct{ glob, role string }{
		{"../../../grafana/provisioning/dashboards/pdh-*.json", StatRole},
		{"../../../grafana/provisioning/dashboards-personen/*.json", PersonRole},
	} {
		files, _ := filepath.Glob(d.glob)
		u, _ := url.Parse(os.Getenv("PDH_TEST_DSN"))
		u.User = url.UserPassword(d.role, pw)
		conn, err := pgx.Connect(ctx, u.String())
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close(ctx)
		for _, f := range files {
			if filepath.Base(f) == "pdh-serverauslastung.json" { // eigene Leserolle: load_integration_test.go
				continue
			}
			b, _ := os.ReadFile(f)
			var dash struct {
				Templating struct{ List []struct{ Query string } }
				Panels     []struct {
					Title   string
					Targets []struct{ RawSQL string `json:"rawSql"` }
					Panels  []struct { // eingeklappte Zeile
						Targets []struct{ RawSQL string `json:"rawSql"` }
					}
				}
			}
			if err := json.Unmarshal(b, &dash); err != nil {
				t.Fatalf("%s: %v", f, err)
			}
			var sqls []string
			for _, v := range dash.Templating.List {
				sqls = append(sqls, v.Query)
			}
			for _, p := range dash.Panels {
				for _, tg := range p.Targets {
					sqls = append(sqls, tg.RawSQL)
				}
				for _, in := range p.Panels {
					for _, tg := range in.Targets {
						sqls = append(sqls, tg.RawSQL)
					}
				}
			}
			if len(sqls) == 0 {
				t.Errorf("%s: keine Abfragen", f)
			}
			for _, q := range sqls {
				conn := conn
				for a, c := range areas { // Fachbereiche: nur ihre eigene Leserolle, nie „PDH Statistik“
					if strings.Contains(q, a.Schema()+".") {
						if _, err := conn.Exec(ctx, prep(q)); err == nil {
							t.Errorf("%s liest %s: %s", d.role, a.Schema(), q)
						}
						conn = c
					}
				}
				rows, err := conn.Query(ctx, prep(q))
				if err == nil {
					for rows.Next() {
					}
					err = rows.Err()
				}
				if err != nil {
					t.Errorf("%s: %v\n%s", filepath.Base(f), err, prep(q))
				}
			}
		}
	}
}