//go:build integration

package grafanadb

import (
	"context"
	"net/url"
	"os"
	"testing"

	"github.com/jackc/pgx/v5"
)

// Ein Abteilungsbenutzer sieht in den Statistik-Sichten nur seine Abteilung samt Unterabteilungen, nichts ohne
// Abteilung; pdh_stat sieht weiter alles.
func TestDeptReaderSeesOwnDepartment(t *testing.T) {
	pool := statPool(t)
	ctx := context.Background()
	const pw = "abt-test-pw-0123456789"
	must := func(q string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	one := func(q string, args ...any) string {
		t.Helper()
		var s string
		if err := pool.QueryRow(ctx, q, args...).Scan(&s); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		return s
	}
	own := one(`INSERT INTO departments (name) VALUES ('abt-eigene') RETURNING id::text`)
	child := one(`INSERT INTO departments (name, parent_id) VALUES ('abt-unter', $1::uuid) RETURNING id::text`, own)
	other := one(`INSERT INTO departments (name) VALUES ('abt-fremd') RETURNING id::text`)
	usr := one(`INSERT INTO users (username, password_hash, first_name, last_name, department_id) VALUES ('abt-a', 'x', 'A', 'A', $1::uuid) RETURNING id::text`, own)
	foreign := one(`INSERT INTO users (username, password_hash, first_name, last_name, department_id) VALUES ('abt-b', 'x', 'B', 'B', $1::uuid) RETURNING id::text`, other)
	for name, dept := range map[string]any{"abt-1": own, "abt-2": child, "abt-3": other, "abt-4": nil} {
		a := one(`INSERT INTO infrastructure (name, type, department_id) VALUES ($1, 'device', $2::uuid) RETURNING id::text`, name, dept)
		must(`INSERT INTO faults (title, created_by, infrastructure_id, severity, status) VALUES ($1, $2::uuid, $3::uuid, 'low', 'detected')`, name, usr, a)
		must(`INSERT INTO downtimes (infrastructure_id, started_at) VALUES ($1::uuid, now() - interval '1 hour')`, a)
		must(`INSERT INTO tickets (title, created_by, infrastructure_id, priority, status) VALUES ($1, $2::uuid, $3::uuid, 'low', 'open')`, name, usr, a)
		must(`INSERT INTO tasks (title, created_by, infrastructure_id, priority, status) VALUES ($1, $2::uuid, $3::uuid, 'low', 'open')`, name, usr, a)
	}
	// Die Testdaten wieder wegräumen: andere Tests zählen alle Zeilen der Sichten
	t.Cleanup(func() {
		must(`DELETE FROM time_entries WHERE user_id IN ($1::uuid, $2::uuid)`, usr, foreign)
		must(`DELETE FROM faults WHERE created_by = $1::uuid`, usr)
		must(`DELETE FROM tickets WHERE created_by = $1::uuid`, usr)
		must(`DELETE FROM tasks WHERE created_by = $1::uuid`, usr)
		must(`DELETE FROM downtimes WHERE infrastructure_id IN (SELECT id FROM infrastructure WHERE name IN ('abt-1', 'abt-2', 'abt-3', 'abt-4'))`)
		must(`DELETE FROM energy_meters WHERE meter_key LIKE 'ABT567-%'`)
		must(`DELETE FROM infrastructure WHERE name IN ('abt-1', 'abt-2', 'abt-3', 'abt-4')`)
		must(`DELETE FROM users WHERE id IN ($1::uuid, $2::uuid)`, usr, foreign)
		must(`DELETE FROM departments WHERE id IN ($1::uuid, $2::uuid, $3::uuid)`, child, own, other)
	})
	// je Anlage ein Zähler mit einem Zuwachs von 1
	must(`INSERT INTO energy_meters (meter_key, name, infrastructure_id, kind, unit) SELECT 'ABT567-' || name, name, id, 'counter', 'kWh' FROM infrastructure WHERE name IN ('abt-1', 'abt-2', 'abt-3', 'abt-4')`)
	must(`INSERT INTO energy_values (meter_id, ts, value) SELECT id, date_trunc('minute', now()) - n * interval '1 minute', 10 - n FROM energy_meters, generate_series(1, 2) n WHERE meter_key LIKE 'ABT567-%'`)
	// Produktionskalender: die Vorgabe deckt die letzten Stunden ganz ab, je Stillstand 60 Minuten
	must(`INSERT INTO production_calendar_state (covered_from, covered_to, built_day) VALUES (now() - interval '2 days', now() + interval '2 days', current_date)
		ON CONFLICT (only_row) DO UPDATE SET covered_from = EXCLUDED.covered_from, covered_to = EXCLUDED.covered_to`)
	must(`DELETE FROM production_calendar WHERE calendar_id = '00000000-0000-0000-0000-000000000000'`)
	must(`INSERT INTO production_calendar (calendar_id, started_at, ended_at) VALUES ('00000000-0000-0000-0000-000000000000', now() - interval '12 hours', now() + interval '11 hours')`)
	t.Cleanup(func() {
		must(`DELETE FROM production_calendar WHERE calendar_id = '00000000-0000-0000-0000-000000000000'`)
		must(`DELETE FROM production_calendar_state`)
	})
	ref := one(`SELECT id::text FROM faults WHERE title = 'abt-1'`)
	for who, mins := range map[string]int{usr: 60, foreign: 600} {
		must(`INSERT INTO time_entries (user_id, ref_type, ref_id, started_at, ended_at, duration_min) VALUES ($1::uuid, 'fault', $2::uuid, now() - interval '12 hours', now() - interval '1 hour', $3)`, who, ref, mins)
	}

	if err := EnsureStatReaders(ctx, pool, pw); err != nil {
		t.Fatal(err)
	}
	var role string
	for i := 0; i < 2; i++ { // zweimal
		var err error
		if role, err = EnsureDeptReader(ctx, pool, own, pw); err != nil {
			t.Fatal(err)
		}
	}
	connect := func(role string) *pgx.Conn {
		u, _ := url.Parse(os.Getenv("PDH_TEST_DSN"))
		u.User = url.UserPassword(role, pw)
		c, err := pgx.Connect(ctx, u.String())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.Close(ctx) })
		return c
	}
	mine, all := connect(role), connect(StatRole)
	count := func(c *pgx.Conn, q string) float64 {
		t.Helper()
		var n float64
		if err := c.QueryRow(ctx, q).Scan(&n); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		return n
	}
	for _, c := range []struct {
		sql        string
		mine, full float64
	}{
		{`SELECT count(*) FROM stat.assets WHERE asset_name LIKE 'abt-%'`, 2, 4},
		{`SELECT count(*) FROM stat.faults WHERE asset_name LIKE 'abt-%'`, 2, 4},
		{`SELECT count(*) FROM stat.downtimes WHERE asset_name LIKE 'abt-%'`, 2, 4},
		{`SELECT round(sum(production_min)) FROM stat.downtimes_production WHERE asset_name LIKE 'abt-%'`, 120, 240},
		{`SELECT round(sum(production_min)) FROM stat.downtimes_planned WHERE asset_name LIKE 'abt-%'`, 120, 240},
		{`SELECT count(*) FROM stat.faults_production WHERE asset_name LIKE 'abt-%'`, 2, 4},
		{`SELECT count(*) FROM stat.tickets_production WHERE asset_name LIKE 'abt-%'`, 2, 4},
		{`SELECT count(*) FROM stat.faults_planned WHERE asset_name LIKE 'abt-%'`, 2, 4},
		{`SELECT count(*) FROM stat.tickets_planned WHERE asset_name LIKE 'abt-%'`, 2, 4},
		{`SELECT count(*) FROM stat.tasks_planned WHERE asset_name LIKE 'abt-%'`, 2, 4},
		{`SELECT sum(consumption) FROM stat.energy_consumption_hourly WHERE asset_name LIKE 'abt-%'`, 2, 4},
		{`SELECT count(*) FROM stat.faults WHERE department_name IN ('abt-fremd', 'ohne Abteilung')`, 0, -1},
		{`SELECT COALESCE(sum(hours), 0) FROM stat.time_daily WHERE day > now() - interval '3 days'`, 1, -1},
		{`SELECT COALESCE(sum(hours), 0) FROM stat.time_weekly WHERE week > now() - interval '10 days'`, 1, -1},
	} {
		if got := count(mine, c.sql); got != c.mine {
			t.Errorf("Abteilung: %v statt %v: %s", got, c.mine, c.sql)
		}
		if c.full >= 0 {
			if got := count(all, c.sql); got != c.full {
				t.Errorf("alle: %v statt %v: %s", got, c.full, c.sql)
			}
		}
	}
	// Sichten aus einem späteren Update sind für beide Rollen sofort lesbar (Vorgabe-Rechte), ohne neuen Aufruf
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	sql, err := os.ReadFile(migrationsDir + "/567_statistics_energy_consumption.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{`DROP VIEW stat.energy_consumption_hourly`, string(sql)} {
		if _, err := tx.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	for _, who := range []string{role, StatRole} {
		var ok bool
		if err := tx.QueryRow(ctx, `SELECT has_table_privilege($1, 'stat.energy_consumption_hourly', 'SELECT')`, who).Scan(&ok); err != nil || !ok {
			t.Errorf("%s darf die neu angelegte Sicht nicht lesen: %v", who, err)
		}
	}
	for _, q := range []string{`SELECT 1 FROM public.faults`, `SELECT 1 FROM public.users`, `SELECT 1 FROM stat_base.asset_dim`,
		`SELECT 1 FROM public.production_calendar`, `SELECT 1 FROM public.production_calendar_state`,
		`SELECT 1 FROM stat_base.my_departments`, `SELECT 1 FROM stat_person.time_by_person`, `SET ROLE ` + StatRole} {
		if _, err := mine.Exec(ctx, q); err == nil {
			t.Errorf("Abteilungsbenutzer darf nicht: %s", q)
		}
	}
}
