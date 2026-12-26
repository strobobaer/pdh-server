package web

import (
	"strings"
	"testing"
	"time"

	"pdh/internal/core/sysload"
)

// Abfrageformen aus pg_stat_statements: nie Werte zeigen (Personendaten, Kennwörter).
func TestLoadNormalizeQuery(t *testing.T) {
	got := loadNormalizeQuery("SELECT * FROM users WHERE name = 'Erika ''M'' Muster' AND id = 4711 /* von Max */ -- Huber\nAND x = $1 AND y = $tag$geheim$tag$ AND e = E'a\\'b'")
	for _, bad := range []string{"Erika", "Muster", "4711", "Max", "Huber", "geheim"} {
		if strings.Contains(got, bad) {
			t.Errorf("%q noch in %q", bad, got)
		}
	}
	if !strings.Contains(got, "$1") || !strings.HasPrefix(got, "SELECT * FROM users WHERE name = ?") {
		t.Errorf("%q", got)
	}
	for _, q := range []string{"ALTER ROLE x PASSWORD 'y'", "CREATE USER z PASSWORD 'y'", "SET password_encryption = 'x'"} {
		if loadShowQuery(q) {
			t.Errorf("Verwaltungsbefehl gezeigt: %s", q)
		}
	}
}

func TestLoadChartGapsAndLabels(t *testing.T) {
	to := time.Date(2026, 10, 25, 3, 0, 0, 0, time.UTC) // Tag der Zeitumstellung
	rg := loadRangeFor("1h")
	var p []loadPoint
	for _, m := range []int{50, 49, 48, 10, 9} {
		p = append(p, loadPoint{At: to.Add(-time.Duration(m) * time.Minute), Avg: 10, Max: 20})
	}
	c := loadChart("Prozessor", "%", 100, rg, to, loadSeries{Name: "Mittel", Points: p}, loadSeries{Name: "Höchstwert", Points: p, UseMax: true, Dashed: true})
	if len(c.Lines) != 4 {
		t.Fatalf("Messlücken werden nicht überbrückt: %d Linien", len(c.Lines))
	}
	// 02:00 UTC = 03:00 Ortszeit (Winter), 03:00 UTC = 04:00
	if c.From != "03:00" || c.To != "04:00" {
		t.Fatalf("Ortszeit: %s – %s", c.From, c.To)
	}
	if e := loadChart("x", "%", 100, rg, to, loadSeries{}); !e.Empty {
		t.Fatal("ohne Werte leer")
	}
}

func TestLoadRulesFromSetting(t *testing.T) {
	r := loadMergeRules(`[{"key":"cpu","warn":50,"crit":60,"minutes":1,"margin":2,"on":false},{"key":"neu","warn":1}]`)
	if len(r) != len(sysload.DefaultRules()) {
		t.Fatalf("%+v", r)
	}
	for _, x := range r {
		if x.Key == "cpu" && (x.Warn != 50 || x.On) {
			t.Fatalf("%+v", x)
		}
		if x.Key == "mem" && x.Crit != 95 {
			t.Fatalf("Vorgabe fehlt: %+v", x)
		}
	}
	if len(loadMergeRules("kaputt")) != len(sysload.DefaultRules()) {
		t.Fatal("kaputte Einstellung: Vorgaben")
	}
}
