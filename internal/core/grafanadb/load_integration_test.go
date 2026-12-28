//go:build integration

package grafanadb

import (
	"context"
	"encoding/json"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func connectAs(t *testing.T, role, pw string) *pgx.Conn {
	t.Helper()
	u, _ := url.Parse(os.Getenv("PDH_TEST_DSN"))
	u.User = url.UserPassword(role, pw)
	conn, err := pgx.Connect(context.Background(), u.String())
	if err != nil {
		t.Fatalf("%s: %v", role, err)
	}
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	return conn
}

// Nur pdh_stat_load liest die Sichten der Auslastung – und sonst nichts.
func TestServerLoadRoleIntegration(t *testing.T) {
	pool := statPool(t)
	ctx := context.Background()
	const pw = "s3-test-pw-0123456789"
	exec := func(q string, a ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, q, a...); err != nil {
			t.Fatal(err)
		}
	}
	clean := func() {
		for _, tb := range []string{"server_load_minute", "server_load_hour", "server_load_node"} {
			_, _ = pool.Exec(ctx, `DELETE FROM `+tb+` WHERE node = 's3-test'`)
		}
	}
	clean()
	t.Cleanup(clean)
	exec(`INSERT INTO server_load_node (node, host, at, sample) VALUES ('s3-test', 'rechner-s3', now(), '{"geheim":1}')`)
	exec(`INSERT INTO server_load_minute (node, metric, at, value) SELECT 's3-test', 'cpu', date_trunc('minute', now()) - make_interval(mins => i), i
		FROM generate_series(1, 30) i`)
	exec(`INSERT INTO server_load_hour (node, metric, at, avg, max, n) SELECT 's3-test', 'cpu', date_trunc('hour', now()) - make_interval(days => i), 10, 90, 60
		FROM generate_series(1, 40) i`)

	if err := EnsureReader(ctx, pool, pw); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := EnsureStatReaders(ctx, pool, pw); err != nil {
			t.Fatal(err)
		}
	}
	load := connectAs(t, LoadRole, LoadPassword(pw))
	count := func(c *pgx.Conn, q string, a ...any) (n int, err error) {
		err = c.QueryRow(ctx, q, a...).Scan(&n)
		return
	}
	now := time.Now()
	series := `SELECT count(*) FROM stat_load.series($1, $2) WHERE node = 's3-test' AND metric = 'cpu'`
	if n, err := count(load, series, now.Add(-time.Hour), now); err != nil || n < 25 {
		t.Errorf("letzte Stunde (Minutenwerte): %d %v", n, err)
	}
	if n, err := count(load, series, now.Add(-30*24*time.Hour), now); err != nil || n < 20 || n > 40 {
		t.Errorf("30 Tage (Stundenwerte): %d %v", n, err)
	}
	var peak float64
	if err := load.QueryRow(ctx, `SELECT max(max) FROM stat_load.series($1, $2) WHERE node = 's3-test'`, now.Add(-30*24*time.Hour), now).Scan(&peak); err != nil || peak != 90 {
		t.Errorf("Höchstwert aus den Stundenwerten: %v %v", peak, err)
	}
	// ein kurzer, aber alter Zeitraum hat keine Minutenwerte mehr
	if n, err := count(load, series, now.Add(-21*24*time.Hour), now.Add(-20*24*time.Hour)); err != nil || n == 0 {
		t.Errorf("alter Tag (Stundenwerte): %d %v", n, err)
	}
	var name string
	if err := load.QueryRow(ctx, `SELECT name FROM stat_load.servers WHERE node = 's3-test'`).Scan(&name); err != nil || name != "rechner-s3" {
		t.Errorf("Serverauswahl: %q %v", name, err)
	}
	for _, q := range []string{
		`SELECT count(*) FROM public.server_load_minute`, `SELECT count(*) FROM public.server_load_node`,
		`SELECT count(*) FROM public.server_load_alert`, `SELECT count(*) FROM public.users`, `SELECT count(*) FROM stat.assets`,
		`SELECT count(*) FROM stat_person.time_hours`,
	} {
		if _, err := count(load, q); err == nil {
			t.Errorf("%s darf %q nicht lesen", LoadRole, q)
		}
	}
	var cols string
	if err := pool.QueryRow(ctx, `SELECT string_agg(table_name || '.' || column_name, ',' ORDER BY table_name, ordinal_position)
		FROM information_schema.columns WHERE table_schema = 'stat_load'`).Scan(&cols); err != nil {
		t.Fatal(err)
	}
	if cols != "hour.node,hour.metric,hour.at,hour.avg,hour.max,hour.n,minute.node,minute.metric,minute.at,minute.value,servers.node,servers.name,servers.last_seen" {
		t.Errorf("Spalten der Sichten: %s", cols)
	}

	var dept string
	if err := pool.QueryRow(ctx, `SELECT gen_random_uuid()::text`).Scan(&dept); err != nil {
		t.Fatal(err)
	}
	deptRole, err := EnsureDeptReader(ctx, pool, dept, pw)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { // nur die eben angelegte Testrolle
		_, _ = pool.Exec(ctx, `DROP OWNED BY `+deptRole)
		_, _ = pool.Exec(ctx, `DROP ROLE `+deptRole)
	})
	// Kennwort der übrigen Datenquellen öffnet die Rolle nicht (außer die Testdatenbank vertraut jeder Anmeldung)
	u, _ := url.Parse(os.Getenv("PDH_TEST_DSN"))
	u.User = url.UserPassword(LoadRole, pw)
	var auth string
	_ = pool.QueryRow(ctx, `SELECT COALESCE((SELECT auth_method FROM pg_hba_file_rules WHERE type = 'host' AND error IS NULL ORDER BY line_number DESC LIMIT 1), '')`).Scan(&auth)
	if c, err := pgx.Connect(ctx, u.String()); err == nil {
		_ = c.Close(ctx)
		if auth != "trust" {
			t.Error("Anmeldung mit dem allgemeinen Kennwort möglich")
		}
	}
	for _, role := range []string{Role, StatRole, PersonRole, deptRole} {
		c := connectAs(t, role, pw)
		for _, q := range []string{
			`SELECT count(*) FROM stat_load.minute`, `SELECT count(*) FROM stat_load.hour`, `SELECT count(*) FROM stat_load.servers`,
			`SELECT count(*) FROM stat_load.series(now() - interval '1 hour', now())`,
			`SELECT count(*) FROM public.server_load_minute`, `SELECT count(*) FROM public.server_load_hour`,
			`SELECT count(*) FROM public.server_load_node`, `SELECT count(*) FROM public.server_load_alert`,
		} {
			if _, err := count(c, q); err == nil {
				t.Errorf("%s darf %q nicht lesen", role, q)
			}
		}
	}

	// Jede Abfrage des mitgelieferten Dashboards läuft mit der Leserolle
	b, err := os.ReadFile("../../../grafana/provisioning/dashboards/pdh-serverauslastung.json")
	if err != nil {
		t.Fatal(err)
	}
	var d struct {
		Templating struct{ List []struct{ Query string } }
		Panels     []struct{ Targets []struct{ RawSQL string } }
	}
	if err := json.Unmarshal(b, &d); err != nil {
		t.Fatal(err)
	}
	prep := strings.NewReplacer("$__timeFrom()", "now() - interval '6 hours'", "$__timeTo()", "now()", "${server:sqlstring}", "'s3-test'")
	sqls := []string{d.Templating.List[0].Query}
	for _, p := range d.Panels {
		for _, tg := range p.Targets {
			sqls = append(sqls, tg.RawSQL)
		}
	}
	for _, q := range sqls {
		rows, err := load.Query(ctx, prep.Replace(q))
		if err == nil {
			for rows.Next() {
			}
			err = rows.Err()
		}
		if err != nil {
			t.Errorf("%v\n%s", err, q)
		}
	}
}

// Nach dem Rücksetzen auf ein älteres Programm liest „PDH“ die Messwerte wieder; der nächste Start des neuen entzieht sie.
func TestServerLoadAfterRollbackIntegration(t *testing.T) {
	pool := statPool(t)
	ctx := context.Background()
	const pw = "s3-test-pw-0123456789"
	if err := EnsureReader(ctx, pool, pw); err != nil {
		t.Fatal(err)
	}
	can := func(q string) bool {
		t.Helper()
		var ok bool
		if err := pool.QueryRow(ctx, q).Scan(&ok); err != nil {
			t.Fatal(err)
		}
		return ok
	}
	const table = `SELECT has_table_privilege('pdh_grafana', 'public.server_load_minute', 'SELECT')`
	const column = `SELECT has_any_column_privilege('pdh_grafana', 'public.server_load_minute', 'SELECT')`
	// so vergab es das alte Programm, samt einem Recht auf einzelne Spalten
	for _, q := range []string{
		`GRANT SELECT ON ALL TABLES IN SCHEMA public TO pdh_grafana`,
		`GRANT SELECT (node, value) ON public.server_load_minute TO pdh_grafana`,
	} {
		if _, err := pool.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if !can(table) {
		t.Fatal("Vorbereitung: altes Recht fehlt")
	}
	if err := EnsureReader(ctx, pool, pw); err != nil {
		t.Fatal(err)
	}
	if can(table) || can(column) { // REVOKE an der Tabelle nimmt auch Spaltenrechte
		t.Error("„PDH“ liest die Messwerte nach dem erneuten Update weiter")
	}
	if !can(`SELECT has_table_privilege('pdh_grafana', 'public.infrastructure', 'SELECT')`) {
		t.Error("übrige Tabellen nicht mehr lesbar")
	}
}

// Nextcloud-Felder: nur die Anbindung des letzten Tages, ohne die ganze Minutentabelle zu lesen.
func TestServerLoadNextcloudRecent(t *testing.T) {
	b, err := os.ReadFile("../../../grafana/provisioning/dashboards/pdh-serverauslastung.json")
	if err != nil {
		t.Fatal(err)
	}
	if n, m := strings.Count(string(b), "LIKE 'nc:%'"), strings.Count(string(b), "LIKE 'nc:%' AND at > now() - interval '1 day'"); n == 0 || n != m {
		t.Errorf("%d von %d Unterabfragen sind auf einen Tag begrenzt", m, n)
	}
}
