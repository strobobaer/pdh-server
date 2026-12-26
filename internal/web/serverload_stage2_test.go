package web

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"pdh/internal/core/cache"
	"pdh/internal/core/sysload"
	"pdh/internal/integrations/nextcloud"
)

func TestLoadCacheMetrics(t *testing.T) {
	get := func(m []sysload.Metric) map[string]float64 {
		out := map[string]float64{}
		for _, v := range m {
			out[v.Key] = v.Value
		}
		return out
	}
	st := cache.Status{Enabled: true, Healthy: true, UsedBytes: 16 << 20, MaxBytes: 64 << 20, Keys: 2, Evicted: 5, ServerHits: 10, ServerMisses: 10, Latency: 1500 * time.Microsecond}
	m, prev := loadCacheMetrics(st, loadCacheCounters{})
	if v := get(m); v["cache.used_pct"] != 25 || v["cache.latency"] != 1.5 || v["cache.keys"] != 2 {
		t.Fatalf("%v", v)
	} else if _, ok := v["cache.evicted"]; ok {
		t.Fatal("ohne Vorwert keine Differenz")
	}
	st.ServerHits, st.Evicted = 40, 8
	m, prev = loadCacheMetrics(st, prev)
	if v := get(m); v["cache.hit_pct"] != 100 || v["cache.evicted"] != 3 {
		t.Fatalf("%v", v)
	}
	st.ServerHits, st.ServerMisses, st.Evicted = 1, 0, 0 // Dienst neu gestartet
	m, _ = loadCacheMetrics(st, prev)
	if _, ok := get(m)["cache.hit_pct"]; ok {
		t.Fatal("nach Neustart kein Wert")
	}
	st.Healthy = false
	if m, c := loadCacheMetrics(st, prev); m != nil || c.ok {
		t.Fatal("gestört: keine Werte")
	}
}

func TestLoadSuggestCache(t *testing.T) {
	tun := loadTuning{MaxMB: 64, LimitMB: 512}
	calm := cache.Status{Healthy: true, MaxBytes: 64 << 20, UsedBytes: 1 << 20}
	full := cache.Status{Healthy: true, MaxBytes: 64 << 20, UsedBytes: 63 << 20, Evicted: 10}
	if mb, why, pol, _ := loadSuggestCache("de", tun, calm); mb != 64 || pol != "allkeys-lru" || !strings.Contains(why, "reicht") {
		t.Fatal(mb, why)
	}
	if mb, _, _, _ := loadSuggestCache("de", tun, full); mb != 128 {
		t.Fatal(mb)
	}
	tun.LimitMB = 100
	if mb, _, _, _ := loadSuggestCache("de", tun, full); mb != 100 {
		t.Fatal(mb)
	}
	tun.MaxMB = 200
	if mb, _, _, _ := loadSuggestCache("de", tun, calm); mb != 100 {
		t.Fatal("über dem Achtel", mb)
	}
}

func TestLoadDBSuggest(t *testing.T) {
	// 8 GB, 2 GB andere Dienste, 100 Verbindungen: rest = 8192-2048-819 = 5325
	shared, cacheMB, work, rest := loadDBSuggest(8192, 2048, 100)
	if rest != 5325 || shared != 1280 || cacheMB != 3968 || work != 10 {
		t.Fatal(shared, cacheMB, work, rest)
	}
	// kleiner, voller Rechner: nie unter einem Viertel, Untergrenzen
	if shared, cacheMB, work, rest = loadDBSuggest(2048, 4000, 500); rest != 512 || shared != 128 || cacheMB != 384 || work != 4 {
		t.Fatal(shared, cacheMB, work, rest)
	}
	cur := loadDBSettings{Shared: 128 << 20, Cache: 4096 << 20, Work: 4 << 20}
	a := loadDBAdviceFor("de", 8<<30, 2<<30, 100, cur)
	if !a.Restart || len(a.Rows) != 3 || !a.Rows[1].Fits || a.Rows[0].Fits {
		t.Fatalf("%+v", a)
	}
	for _, want := range []string{`ALTER SYSTEM SET shared_buffers = '1280MB'`, `ALTER SYSTEM SET work_mem = '10MB'`, "systemctl restart postgresql"} {
		if !strings.Contains(a.Command, want) {
			t.Errorf("Befehl ohne %q: %s", want, a.Command)
		}
	}
	if strings.Contains(a.Command, "effective_cache_size") || !strings.Contains(a.Undo, "ALTER SYSTEM RESET shared_buffers") {
		t.Fatal(a.Command, a.Undo)
	}
	// nur ohne Neustart änderbare Werte: neu laden
	cur.Shared = 1280 << 20
	if a = loadDBAdviceFor("de", 8<<30, 2<<30, 100, cur); a.Restart || !strings.Contains(a.Command, "pg_reload_conf") {
		t.Fatalf("%+v", a)
	}
	if a = loadDBAdviceFor("de", 0, 0, 100, cur); a.Note == "" || a.Command != "" {
		t.Fatal("ohne Arbeitsspeicher kein Vorschlag")
	}
}

func TestLoadNCViewReasons(t *testing.T) {
	now := time.Now()
	n := func(v int64) *int64 { return &v }
	find := func(v loadNCView, label string) loadNCItem {
		for _, i := range v.Items {
			if i.Label == label {
				return i
			}
		}
		t.Fatalf("%q fehlt", label)
		return loadNCItem{}
	}
	// anderer Rechner: nur die Werte der Schnittstelle
	remote := loadNCSnapshot{At: now, Connected: true, Info: nextcloud.ServerInfo{Version: "30.0.4.1", FreeSpace: n(1 << 30), Active5m: n(3)}}
	v := loadNCViewOf("de", remote, nil, now)
	if x := find(v, "Version"); x.Value != "30.0.4.1" {
		t.Fatal(x)
	}
	for _, label := range []string{"PHP: Prozessor", "Größe des Datenordners", "Letzter Lauf der Hintergrundaufgaben"} {
		if x := find(v, label); x.Value != "nicht verfügbar" || !strings.Contains(x.Note, "nicht auf diesem Server") {
			t.Fatal(label, x)
		}
	}
	// auf diesem Server, Schnittstelle gestört
	local := loadNCSnapshot{At: now, Connected: true, InfoErr: "Die Schnittstelle der Nextcloud antwortet nicht",
		Agent: loadNCAgent{Local: true, Version: "30.0.4", LastCron: now.Add(-20 * time.Minute).Unix(), CronMode: "cron", DataNote: "Der Datenordner wird nachts gezählt"}}
	cpu, mem := 3.0, uint64(100<<20)
	v = loadNCViewOf("de", local, &sysload.Service{Name: "PHP", CPU: &cpu, Mem: &mem}, now)
	if x := find(v, "Letzter Lauf der Hintergrundaufgaben"); x.Level != "warn" {
		t.Fatal(x)
	}
	if x := find(v, "PHP: Prozessor"); x.Value != "3 %" {
		t.Fatal(x)
	}
	if x := find(v, "Größe des Datenordners"); !strings.Contains(x.Note, "nachts") {
		t.Fatal(x)
	}
	if x := find(v, "Aktive Benutzer (24 Stunden)"); !strings.Contains(x.Note, "antwortet nicht") {
		t.Fatal(x)
	}
	if loadNCViewOf("de", loadNCSnapshot{}, nil, now).Connected {
		t.Fatal("nicht angebunden")
	}
}

// Die Seite sagt, dass das PDH im Zwischenspeicher nichts ablegt. Kommt ein Verbraucher dazu, muss der Text weg.
func TestLoadCacheHasNoConsumerYet(t *testing.T) {
	files, _ := filepath.Glob("*.go")
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, call := range []string{"cache.Default().Set(", "cache.Default().SetAt(", "cache.Default().Get("} {
			if strings.Contains(string(b), call) {
				t.Errorf("%s nutzt den Zwischenspeicher – den Hinweis in server_load.gohtml, im Handbuch und im Vorschlag anpassen", f)
			}
		}
	}
}
