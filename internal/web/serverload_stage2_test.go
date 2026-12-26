package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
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

func loadDBCase() loadDBInput {
	return loadDBInput{Total: 8 << 30, Others: 2 << 30, OthersKnown: true, MaxConn: 100, Parallel: 2, HashMult: 2, Port: 5433, Cluster: "17/main",
		Cur:    loadDBSettings{Shared: 128 << 20, Cache: 4096 << 20, Work: 1 << 20},
		Origin: map[string]loadDBOrigin{"shared_buffers": {Source: "configuration file", File: "/etc/postgresql/17/main/postgresql.conf"}, "work_mem": {Source: "default"}}}
}

func TestLoadDBSuggest(t *testing.T) {
	// 8 GB, 2 GB andere Dienste: rest = 8192-2048-819 = 5325; je Verbindung 12 Blöcke
	if loadDBOps(2, 2) != 12 {
		t.Fatal(loadDBOps(2, 2))
	}
	shared, cacheMB, work, rest := loadDBSuggest(8192, 2048, 0, 100, 12)
	if rest != 5325 || shared != 1280 || cacheMB != 3968 || work != 1 {
		t.Fatal(shared, cacheMB, work, rest)
	}
	// Summe aller work_mem und shared_buffers bleibt unter dem Budget
	for _, c := range [][3]int64{{65536, 4096, 100}, {8192, 2048, 20}, {4096, 1024, 500}} {
		shared, _, work, rest = loadDBSuggest(c[0], c[1], 0, int(c[2]), 12)
		if shared+work*c[2]*12 > rest {
			t.Fatal("Summe über dem Budget", c, shared, work, rest)
		}
	}
	// Grenze des Dienstes
	if _, _, _, rest = loadDBSuggest(8192, 2048, 2048, 100, 12); rest != 1792 {
		t.Fatal(rest)
	}
	// voller Rechner: nichts erfinden
	if _, _, _, rest = loadDBSuggest(2048, 4000, 0, 100, 12); rest != 0 {
		t.Fatal(rest)
	}
}

func TestLoadDBAdvice(t *testing.T) {
	a := loadDBAdviceFor("de", loadDBCase())
	if !a.Restart || len(a.Rows) != 3 || !a.Rows[1].Fits || a.Rows[0].Fits || !a.Rows[2].Fits {
		t.Fatalf("%+v", a)
	}
	for _, want := range []string{`sudo -u postgres psql -p 5433 -c "ALTER SYSTEM SET shared_buffers = '1280MB'"`, "sudo systemctl restart postgresql@17-main"} {
		if !strings.Contains(a.Command, want) {
			t.Errorf("Befehl ohne %q: %s", want, a.Command)
		}
	}
	if !strings.Contains(a.Undo, "ALTER SYSTEM RESET shared_buffers") {
		t.Fatal(a.Undo)
	}
	// stand der alte Wert in postgresql.auto.conf (oder ist die Herkunft nicht lesbar), wird genau er wiederhergestellt
	for _, o := range []loadDBOrigin{{Source: "configuration file", File: "/var/lib/postgresql/17/main/postgresql.auto.conf"}, {Source: "configuration file"}} {
		in := loadDBCase()
		in.Origin["shared_buffers"] = o
		if a = loadDBAdviceFor("de", in); !strings.Contains(a.Undo, "ALTER SYSTEM SET shared_buffers = '131072kB'") || strings.Contains(a.Undo, "RESET") {
			t.Fatal(o, a.Undo)
		}
	}
	// nur ohne Neustart änderbare Werte: neu laden, am richtigen Port
	in := loadDBCase()
	in.Cur.Shared, in.Cur.Cache = 1280<<20, 128<<20
	if a = loadDBAdviceFor("de", in); a.Restart || !strings.Contains(a.Command, `psql -p 5433 -c "SELECT pg_reload_conf()"`) {
		t.Fatalf("%+v", a)
	}
	// wenige Verbindungen: work_mem wird vorgeschlagen; je Rolle festgelegt: kein Befehl dafür
	in = loadDBCase()
	in.MaxConn, in.Cur.Work = 10, 4<<20
	if a = loadDBAdviceFor("de", in); !strings.Contains(a.Command, "work_mem = '16MB'") {
		t.Fatal(a.Command)
	}
	in.Origin["work_mem"] = loadDBOrigin{Source: "user"}
	if a = loadDBAdviceFor("de", in); strings.Contains(a.Command, "work_mem") {
		t.Fatal(a.Command)
	}
	// ohne sichere Grundlage nur ein Hinweis
	for name, change := range map[string]func(*loadDBInput){
		"Speicher unbekannt": func(in *loadDBInput) { in.Total = 0 },
		"Dienste unbekannt":  func(in *loadDBInput) { in.OthersKnown = false },
		"zu wenig Rest":      func(in *loadDBInput) { in.Others = 7 << 30 },
		"Grenze zu klein":    func(in *loadDBInput) { in.Limit = 512 << 20 },
		"Neustart steht aus": func(in *loadDBInput) { in.Origin["shared_buffers"] = loadDBOrigin{Pending: true} },
	} {
		in = loadDBCase()
		change(&in)
		if a = loadDBAdviceFor("de", in); a.Note == "" || a.Command != "" || a.Undo != "" {
			t.Errorf("%s: %+v", name, a)
		}
	}
}

func TestLoadDBLimit(t *testing.T) {
	root := t.TempDir()
	if loadDBLimit(root) != 0 {
		t.Fatal("ohne cgroup keine Grenze")
	}
	for p, v := range map[string]string{"system-postgresql.slice/memory.max": "max", "system-postgresql.slice/postgresql@17-main.service/memory.max": "2147483648\n"} {
		f := filepath.Join(root, "sys/fs/cgroup/system.slice", p)
		if os.MkdirAll(filepath.Dir(f), 0o755) != nil || os.WriteFile(f, []byte(v), 0o644) != nil {
			t.Fatal(p)
		}
	}
	if n := loadDBLimit(root); n != 2<<30 {
		t.Fatal(n)
	}
}

func TestLoadNCViewReasons(t *testing.T) {
	t.Setenv("PDH_NEXTCLOUD_BASEURL", "https://cloud.firma.local")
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
		Agent: loadNCAgent{Local: true, Version: "30.0.4", Hosts: []string{"cloud.firma.local:443"}, LastCron: now.Add(-20 * time.Minute).Unix(), CronMode: "cron", DataNote: "Der Datenordner wird nachts gezählt"}}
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

func TestLoadNCSameInstance(t *testing.T) {
	t.Setenv("PDH_NEXTCLOUD_BASEURL", "https://Cloud.firma.local:8443/nc")
	now := time.Now()
	n := func(v int64) *int64 { return &v }
	s := loadNCSnapshot{At: now, Connected: true, Info: nextcloud.ServerInfo{Version: "30.0.4.1", FreeSpace: n(7)},
		Agent: loadNCAgent{Local: true, Version: "30.0.4.1", Hosts: []string{"localhost", "cloud.firma.local"}, FreeBytes: n(0), DataBytes: 100, DataAt: now, LastCron: now.Unix(), CronMode: "cron"}}
	keys := func() map[string]float64 {
		m := map[string]float64{}
		for _, x := range loadNCMetrics(s, now) {
			m[x.Key] = x.Value
		}
		return m
	}
	if k := keys(); !loadNCSame(s) || k["nc.data"] != 100 || len(k) != 3 {
		t.Fatal(loadNCSame(s), k)
	} else if v, ok := k["nc.free"]; !ok || v != 0 {
		t.Fatal("0 frei ist ein Messwert", k)
	}
	if v := loadNCViewOf("de", s, nil, now); v.Split {
		t.Fatal("zusammengehörig, aber getrennt")
	}
	for name, change := range map[string]func(){
		"andere Version": func() { s.Agent.Version = "29.0.0.1" },
		"andere Adresse": func() { s.Agent.Version, s.Agent.Hosts = "30.0.4.1", []string{"localhost"} },
	} {
		change()
		k := keys()
		if loadNCSame(s) || k["nc.free"] != 7 {
			t.Fatal(name, k)
		}
		if _, ok := k["nc.data"]; ok {
			t.Fatal(name, "Ordnergröße der fremden Installation gespeichert")
		}
		v := loadNCViewOf("de", s, nil, now)
		free := map[string]string{}
		for _, i := range v.Items {
			if i.Label == "Freier Platz" {
				free[i.Source] = i.Value
			}
		}
		if !v.Split || free["Nextcloud auf diesem Server"] != "0 B" || free["Angebundene Nextcloud"] != "7 B" {
			t.Fatal(name, v.Split, free)
		}
	}
}

// Gleichzeitige Anfragen teilen sich einen Abruf mit eigener Zeitgrenze.
func TestLoadNCSharedFetch(t *testing.T) {
	var calls atomic.Int32
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		<-release
		_, _ = w.Write([]byte(`{"ocs":{"data":{"nextcloud":{"system":{"version":"30.0.4.1"}}}}}`))
	}))
	defer srv.Close()
	t.Setenv("PDH_NEXTCLOUD_BASEURL", srv.URL)
	t.Setenv("PDH_NEXTCLOUD_USERNAME", "u")
	t.Setenv("PDH_NEXTCLOUD_PASSWORD", "p")
	h := &Handler{}
	// die erste Anfrage bricht ab: der Abruf läuft weiter
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if s := h.loadNC(ctx, time.Minute); s.InfoErr == "" || s.Info.Version != "" {
		t.Fatalf("Wartender: %+v", s)
	}
	got := make(chan loadNCSnapshot)
	go func() { got <- h.loadNC(context.Background(), time.Minute) }()
	time.Sleep(50 * time.Millisecond)
	close(release)
	if s := <-got; s.Info.Version != "30.0.4.1" || calls.Load() != 1 {
		t.Fatalf("geteilter Abruf: %+v (%d Aufrufe)", s.Info, calls.Load())
	}
	// Ende des Servers: abgebrochene Läufe werden nicht gemerkt
	dead, stop := context.WithCancel(context.Background())
	stop()
	h.srvLoad.nc.base, h.srvLoad.nc.snap = dead, loadNCSnapshot{}
	h.loadNC(context.Background(), time.Minute)
	if s := h.loadNCLast(); !s.At.IsZero() {
		t.Fatalf("abgebrochener Lauf gemerkt: %+v", s)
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
