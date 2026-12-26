package web

import (
	"errors"
	"os"
	"path/filepath"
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

// Ohne lesbaren Datenordner bzw. bei entfernter Datenbank: keine Prognose, nie „/“ annehmen.
func TestLoadDBDisk(t *testing.T) {
	disks := []sysload.Disk{{Mount: "/", Total: 10}, {Mount: "/var/lib/postgresql", Total: 20}}
	if d, ok := loadDiskOf("/var/lib/postgresql/16/main", true, disks); !ok || d.Mount != "/var/lib/postgresql" {
		t.Fatalf("%v %+v", ok, d)
	}
	for _, c := range []struct {
		dir   string
		local bool
	}{{"", true}, {"/var/lib/postgresql/16/main", false}} {
		if d, ok := loadDiskOf(c.dir, c.local, disks); ok {
			t.Fatalf("%+v: %+v", c, d)
		}
	}
	for addr, want := range map[string]bool{"": true, "127.0.0.1": true, "::1": true, "192.0.2.77": false} {
		if loadLocalAddr(addr) != want {
			t.Errorf("%q lokal: %v", addr, !want)
		}
	}
}

func TestLoadStatementsCommand(t *testing.T) {
	cmd := loadStatementsCommand(`o'x; y`)
	if !strings.Contains(cmd, `-d 'o'\''x; y' -c`) {
		t.Fatal(cmd)
	}
}

// pdh-ha antwortet mit Fehler: nicht als Einzelserver „lokal“ speichern.
func TestLoadNodeID(t *testing.T) {
	if id := loadNodeID(haStatus{Error: "kaputt"}, nil, ""); id != "" {
		t.Fatalf("%q", id)
	}
	if id := loadNodeID(haStatus{Error: "kaputt"}, nil, "a"); id != "a" {
		t.Fatalf("%q", id)
	}
	if id := loadNodeID(haStatus{}, errors.New("weg"), "a"); id != "a" {
		t.Fatalf("%q", id)
	}
	if id := loadNodeID(haStatus{}, nil, ""); id != loadSingleNode {
		t.Fatalf("%q", id)
	}
	if id := loadNodeID(haStatus{Configured: true, Self: haNode{ID: "b"}}, nil, ""); id != "b" {
		t.Fatalf("%q", id)
	}
}

// Beim Herunterfahren wartet das PDH nur begrenzt auf den laufenden Lauf.
func TestStopServerLoadBounded(t *testing.T) {
	old := loadStopWait
	loadStopWait = 20 * time.Millisecond
	t.Cleanup(func() { loadStopWait = old })
	h := &Handler{}
	h.srvLoad.cancel, h.srvLoad.done = func() {}, make(chan struct{})
	start := time.Now()
	h.StopServerLoad()
	if time.Since(start) > time.Second {
		t.Fatal("wartet unbegrenzt")
	}
}

func TestLoadGrantCommand(t *testing.T) {
	if got := loadGrantCommand(`o'x"y`); !strings.Contains(got, `-c 'GRANT pg_monitor TO "o'\''x""y"'`) {
		t.Fatal(got)
	}
}

// Zahlen stehen mit Komma da; die globale Größenangabe wird hier nicht direkt benutzt.
func TestLoadNumbersUseComma(t *testing.T) {
	for got, want := range map[string]string{
		loadFormat(42.7*(1<<20), "B"):  "42,7 MB",
		loadFormat(1.5*(1<<30), "B/s"): "1,5 GB/s",
		loadSize(44774195):             "42,7 MB",
		loadDecimal(98.8, 1):           "98,8",
		loadDecimal(0.254, 2):          "0,25",
	} {
		if got != want {
			t.Errorf("%q, erwartet %q", got, want)
		}
	}
	files, _ := filepath.Glob("serverload*.go")
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil || strings.HasSuffix(f, "_test.go") {
			continue
		}
		if n := strings.Count(string(b), "humanSize("); n > 0 && (f != "serverload_page.go" || n != 1) {
			t.Errorf("%s: humanSize schreibt einen Punkt – loadSize nehmen", f)
		}
	}
}
