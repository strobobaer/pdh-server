package web

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestGrafanaStatOnly(t *testing.T) {
	for _, c := range []struct {
		sql  string
		want bool
	}{
		{`SELECT 1 FROM stat.faults`, true},
		{`select f.id from "stat"."faults" f join stat.tickets t on t.id = f.id where f.id = 1 order by 1, 2;`, true},
		{`SELECT a.x, b.y FROM stat.a a, stat.b AS b, generate_series(1, 3) g(n) WHERE a.x IN (1, 2)`, true},
		{`SELECT extract(epoch FROM a.t), trim(both ' ' from a.n), a.x IS NOT DISTINCT FROM a.y FROM stat.a a`, true},
		{`WITH x AS (SELECT 1 FROM stat.a), y (n) AS MATERIALIZED (SELECT * FROM x) SELECT * FROM y LEFT JOIN LATERAL (SELECT 1 FROM stat.b) z ON true`, true},
		{`WITH RECURSIVE x AS (SELECT 1 n FROM stat.a UNION ALL SELECT n + 1 FROM x) SELECT n FROM x`, true},
		{`SELECT (SELECT max(t) FROM stat.b) FROM (stat.a JOIN stat.c USING (id, n)) UNION (SELECT 1 FROM stat.d)`, true},
		{"SELECT 'it''s', E'a\\'b' -- spare_parts\n FROM /* x /* y */ z */ stat.a", true},
		{`SELECT "time", max AS value FROM stat_load.series($__timeFrom(), $__timeTo()) WHERE node = 'db'`, true},
		{`SELECT count(*) FILTER (WHERE a.x), sum(a.n) OVER (PARTITION BY (a.y)), CAST(a.z AS numeric(10, 2)), a.q::varchar(3) FROM stat.a a`, true},
		{`SELECT x.v FROM stat.a a, unnest(ARRAY['1', '2']) AS x(v)`, true},
		// Funktionen, die nicht auf der Liste stehen, können selbst Tabellen lesen
		{`SELECT q.* FROM stat.faults CROSS JOIN query_to_xml('SELECT stock_qty FROM spare_parts', false, false, '') AS q`, false},
		{`SELECT query_to_xml('SELECT stock_qty FROM spare_parts', false, false, '') FROM stat.faults`, false},
		{`SELECT DISTINCT ON (f.id) query_to_xml('SELECT 1', false, false, '') FROM stat.faults f`, false},
		{`SELECT pg_catalog.query_to_xml('SELECT 1', false, false, '') FROM stat.faults`, false},
		{`SELECT "query_to_xml"('SELECT 1', false, false, '') FROM stat.faults`, false},
		{`SELECT query_to_xml /* x */ ('SELECT 1', false, false, '') FROM stat.faults`, false},
		{`SELECT 1 FROM stat.faults, unnest(xpath('//a', table_to_xml('spare_parts', false, false, '')))`, false},
		{`SELECT coalesce(eigene_funktion(1), 2) FROM stat.faults`, false},
		{`SELECT 1 FROM stat.faults JOIN LATERAL eigene_funktion(1) f ON true`, false},
		{`SELECT 1 FROM stat.faults WHERE id IN (SELECT eigene_funktion(2))`, false},
		{`SELECT 1 FROM stat.faults, stat.irgendwas(1)`, false},
		{`SELECT 1 FROM stat.faults, count(1)`, false},
		{`WITH x AS (SELECT query_to_xml('SELECT 1', false, false, '') FROM stat.a) SELECT * FROM x`, false},
		// „stat.“ nur im Kommentar, im Text, als Kürzel oder als Name
		{`SELECT stock_qty FROM spare_parts -- stat.faults`, false},
		{`SELECT stock_qty /* FROM stat.faults */ FROM spare_parts`, false},
		{`SELECT stock_qty, 'FROM stat.faults' FROM spare_parts`, false},
		{`SELECT stock_qty, $$ FROM stat.faults $$ FROM spare_parts`, false},
		{`SELECT stat.stock_qty FROM spare_parts stat`, false},
		{`SELECT stat.stock_qty FROM spare_parts AS "stat" WHERE stat.stock_qty > 0`, false},
		{`WITH stat AS (SELECT * FROM spare_parts) SELECT stat.stock_qty FROM stat`, false},
		{`SELECT E'\' FROM stat.a -- ' FROM spare_parts`, false},
		// zusammen mit Tabellen
		{`SELECT p.stock_qty FROM stat.faults f JOIN spare_parts p ON true`, false},
		{`SELECT 1 FROM stat.faults f, spare_parts p`, false},
		{`SELECT 1 FROM stat.faults f, LATERAL (SELECT * FROM public.spare_parts) p`, false},
		{`SELECT (SELECT sum(stock_qty) FROM spare_parts) FROM stat.faults`, false},
		{`SELECT 1 FROM stat.faults WHERE EXISTS (SELECT 1 FROM stock_movements)`, false},
		{`SELECT 1 FROM stat.faults UNION SELECT stock_qty FROM spare_parts`, false},
		{`SELECT 1 FROM stat.faults UNION TABLE spare_parts`, false},
		{`WITH spare_parts AS (SELECT * FROM spare_parts) SELECT * FROM spare_parts, stat.faults`, false},
		{`(WITH x AS (SELECT 1 FROM stat.a) SELECT 1 FROM x) UNION SELECT 1 FROM x`, false},
		{`SELECT 1 FROM stat_stock.parts`, false},
		{`SELECT 1 FROM other.stat.faults`, false},
		{`SELECT 1 FROM stat.faults; SELECT 1 FROM spare_parts`, false},
		{`SELECT 1 FROM "Stat".faults`, false},
		{`SELECT 1`, false}, {``, false}, {`SELECT 1 FROM`, false}, {`SELECT 1 FROM stat.a /*`, false}, {`SELECT 'x FROM stat.a`, false},
	} {
		if got := grafanaStatOnly(c.sql); got != c.want {
			t.Errorf("%v statt %v: %s", got, c.want, c.sql)
		}
	}
}

// Die mitgelieferten Dashboards bleiben nachweisbar: Ihre Momentaufnahmen brauchen kein Fachrecht.
func TestGrafanaStatOnlyShipped(t *testing.T) {
	area := regexp.MustCompile(`\bstat_(stock|purchase|gauge)\b`)
	files, _ := filepath.Glob("../../grafana/provisioning/dashboards*/*.json")
	n := 0
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var v any
		if err := json.Unmarshal(b, &v); err != nil {
			t.Fatal(err)
		}
		var walk func(x any)
		walk = func(x any) {
			switch x := x.(type) {
			case map[string]any:
				for k, e := range x {
					if s, ok := e.(string); ok && k == "rawSql" && strings.Contains(s, "stat") && !area.MatchString(s) {
						if n++; !grafanaStatOnly(s) {
							t.Errorf("%s: nicht nachweisbar: %s", filepath.Base(f), s)
						}
					}
					walk(e)
				}
			case []any:
				for _, e := range x {
					walk(e)
				}
			}
		}
		walk(v)
	}
	if n < 50 {
		t.Errorf("nur %d Abfragen gefunden", n)
	}
}
