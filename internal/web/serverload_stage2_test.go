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
	return loadDBInput{Total: 8 << 30, Others: 2 << 30, OthersKnown: true, MaxConn: 100, Parallel: 2, HashMult: 2, Port: 5433, Cluster: "17/main", Unit: "postgresql@17-main.service",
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

// Grenze nur vom Dienst, in dem der Prozess der eigenen Verbindung läuft, samt Eltern; ohne diesen Nachweis keine Aussage.
func TestLoadDBLimit(t *testing.T) {
	root := t.TempDir()
	const pid = 4711
	const started = 1_000_000 + 500 // btime 1000000, 50000 Ticks
	if _, _, ok := loadDBLimit(root, "17/main", pid, started); ok {
		t.Fatal("ohne Dienst keine Zuordnung")
	}
	write := func(p, name, v string) {
		f := filepath.Join(root, "sys/fs/cgroup/system.slice", p, name)
		if os.MkdirAll(filepath.Dir(f), 0o755) != nil || os.WriteFile(f, []byte(v), 0o644) != nil {
			t.Fatal(p)
		}
	}
	const unit, other = "system-postgresql.slice/postgresql@17-main.service", "system-postgresql.slice/postgresql@15-alt.service"
	write("", "memory.max", "max")
	write("system-postgresql.slice", "memory.max", "max")
	proc := func(p, v string) {
		f := filepath.Join(root, "proc", p, "stat")
		if os.MkdirAll(filepath.Dir(f), 0o755) != nil || os.WriteFile(f, []byte(v), 0o644) != nil {
			t.Fatal(p)
		}
	}
	proc("", "cpu 1 2 3\nbtime 1000000\n")
	proc("4711", "4711 (postgres: a) b) S 1 1 1 0 -1 0 0 0 0 0 0 0 0 0 20 0 1 0 50000 1 1\n")
	write(unit, "memory.max", "2147483648\n")
	write(unit, "cgroup.procs", "100\n4711\n")
	write(other, "memory.max", "1048576\n")
	write(other, "cgroup.procs", "200\n47110\n")
	for _, cluster := range []string{"17/main", ""} {
		if n, name, ok := loadDBLimit(root, cluster, pid, started+2); !ok || n != 2<<30 || name != "postgresql@17-main.service" {
			t.Fatal("fremder Cluster zählt mit", cluster, n, ok)
		}
	}
	write("system-postgresql.slice", "memory.max", "1073741824")
	if n, _, ok := loadDBLimit(root, "17/main", pid, started); !ok || n != 1<<30 {
		t.Fatal("Grenze der Eltern", n, ok)
	}
	// entfernte Datenbank (auch hinter einem Tunnel) mit gleichem oder ohne Clusternamen: kein lokaler Dienst passt
	for _, c := range []struct {
		cluster string
		pid     int
	}{{"17/main", 999}, {"", 999}, {"", 0}, {"16/main", pid}, {"15/alt", pid}} {
		if _, _, ok := loadDBLimit(root, c.cluster, c.pid, started); ok {
			t.Fatal("nicht nachgewiesen", c)
		}
	}
	// gleiche PID und gleicher Clustername auf einem fremden Rechner, aber zu anderer Zeit gestartet
	for _, other := range []float64{0, started - 60, started + 60} {
		if _, _, ok := loadDBLimit(root, "17/main", pid, other); ok {
			t.Fatal("fremder Prozess", other)
		}
	}
	write(unit, "memory.max", "kaputt")
	if _, _, ok := loadDBLimit(root, "17/main", pid, started); ok {
		t.Fatal("unlesbare Grenze")
	}
	// ohne bekannten Dienst nur der Hinweis; mit Dienst genau dieser im Befehl
	in := loadDBCase()
	in.Cluster, in.Unit = "", ""
	if a := loadDBAdviceFor("de", in); a.Command != "" || a.Note == "" {
		t.Fatalf("%+v", a)
	}
	in.Unit = "postgresql-16.service"
	if a := loadDBAdviceFor("de", in); !strings.Contains(a.Command, "systemctl restart postgresql-16.service") {
		t.Fatal(a.Command)
	}
	in = loadDBCase()
	in.LimitUnknown = true
	if a := loadDBAdviceFor("de", in); a.Command != "" || a.Note == "" {
		t.Fatalf("%+v", a)
	}
}

// Kein Zwischenstand über dem Budget: ein höheres work_mem kommt erst, nachdem die Datenbank mit dem neuen
// shared_buffers neu gestartet ist – auch wenn jemand vorher die Einstellungen neu lädt.
func TestLoadDBAdviceWorkAfterRestart(t *testing.T) {
	order := func(cmd string, parts ...string) {
		t.Helper()
		last := -1
		for _, p := range parts {
			i := strings.Index(cmd, p)
			if i <= last {
				t.Fatalf("Reihenfolge %q:\n%s", parts, cmd)
			}
			last = i
		}
	}
	const restart, reload = "systemctl restart", "pg_reload_conf"
	in := loadDBCase()
	in.MaxConn, in.Cur.Shared, in.Cur.Work = 20, 4096<<20, 4<<20
	a := loadDBAdviceFor("de", in)
	order(a.Command, "SET shared_buffers", restart, "SET work_mem = '8MB'", reload)
	order(a.Undo, "work_mem", restart)
	if strings.Contains(a.Undo, reload) {
		t.Fatal(a.Undo)
	}
	// umgekehrt beim Zurücknehmen
	in.Cur.Shared, in.Cur.Work = 128<<20, 64<<20
	a = loadDBAdviceFor("de", in)
	order(a.Command, "SET work_mem", restart)
	order(a.Undo, "shared_buffers", restart, "work_mem", reload)
}

// Nur PostgreSQL gemessen sagt nichts über die anderen Dienste.
func TestLoadDBServices(t *testing.T) {
	mem := uint64(100)
	pg := sysload.Service{Name: "PostgreSQL", Mem: &mem}
	if _, known := loadDBServices([]sysload.Service{pg, {Name: "PDH"}}); known {
		t.Fatal("nur die Datenbank gemessen")
	}
	others, known := loadDBServices([]sysload.Service{pg, {Name: "PDH", Mem: &mem}, {Name: "PHP", Mem: &mem}})
	if !known || others != 200 {
		t.Fatal(others, known)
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
	// nur die Abfrage der Hintergrundaufgaben lief in die Zeitgrenze: der Grund, nicht „noch kein Lauf“
	local.Agent.Partial, local.Agent.LastCron = true, 0
	v = loadNCViewOf("de", local, nil, now)
	if x := find(v, "Letzter Lauf der Hintergrundaufgaben"); !strings.Contains(x.Note, "nicht rechtzeitig") {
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

// Geprüft wird der Stand, der nach den Befehlen wirklich entsteht – mit den Werten, die unverändert bleiben.
func TestLoadDBAdviceEndState(t *testing.T) {
	// rest 5325 MB, 100 Verbindungen, 12 Blöcke je Verbindung
	total := func(shared, work int64) int64 { return shared + work*100*12 }
	// Vorgabe work_mem 4 MB bleibt: shared_buffers nur so weit, dass es passt
	in := loadDBCase()
	in.Cur.Work = 4 << 20
	a := loadDBAdviceFor("de", in)
	if !strings.Contains(a.Command, "shared_buffers = '512MB'") || total(512, 4) > 5325 {
		t.Fatalf("shared_buffers über dem Rest: %s %+v", a.Command, a.Rows)
	}
	// bestehende Werte zusammen zu hoch: wirksame Senkung, nichts „passt“
	for _, shared := range []int64{1280, 4096} {
		in.Cur.Shared = shared << 20
		a = loadDBAdviceFor("de", in)
		if a.Rows[0].Fits || !strings.Contains(a.Command, "shared_buffers = '512MB'") {
			t.Fatalf("%d MB: %s %+v", shared, a.Command, a.Rows)
		}
	}
	// keine Senkung reicht: nur Hinweis
	for name, change := range map[string]func(*loadDBInput){
		"viele Verbindungen": func(in *loadDBInput) { in.MaxConn = 500 },
		"nicht änderbar": func(in *loadDBInput) {
			in.Cur.Shared, in.Origin["shared_buffers"] = 4<<30, loadDBOrigin{Source: "command line"}
		},
		"work_mem je Rolle": func(in *loadDBInput) { in.Cur.Work, in.Origin["work_mem"] = 64<<20, loadDBOrigin{Source: "user"} },
	} {
		in = loadDBCase()
		in.Cur.Work = 4 << 20
		change(&in)
		a = loadDBAdviceFor("de", in)
		if a.Command != "" || a.Note == "" {
			t.Errorf("%s: %q / %q", name, a.Command, a.Note)
		}
		// die harmlose Zeile bleibt sichtbar, auch wenn es keinen Befehl gibt
		if len(a.Rows) != 3 || a.Rows[2].Name != "effective_cache_size" {
			t.Errorf("%s: %+v", name, a.Rows)
		}
		for _, r := range a.Rows {
			if r.Name != "effective_cache_size" && r.Fits {
				t.Errorf("%s: %s gilt als passend", name, r.Name)
			}
		}
	}
}

// Ohne Antwort der Schnittstelle wird nicht nach dem Namen zusammengeführt; eine andere Anbindung hat ihren eigenen Verlauf.
func TestLoadNCSameNeedsServerInfo(t *testing.T) {
	t.Setenv("PDH_NEXTCLOUD_BASEURL", "https://cloud.firma.local")
	s := loadNCSnapshot{At: time.Now(), Connected: true, InfoErr: "Die Schnittstelle der Nextcloud antwortet nicht",
		Agent: loadNCAgent{Local: true, Version: "30.0.4.1", Hosts: []string{"cloud.firma.local"}, DataBytes: 1, DataAt: time.Now()}}
	if loadNCSame(s) || !loadNCViewOf("de", s, nil, time.Now()).Split {
		t.Fatal("allein nach dem Namen zusammengeführt")
	}
}

// Schema und Host der Anbindung zählen ohne Groß-/Kleinschreibung, der Pfad nicht.
func TestLoadNCNode(t *testing.T) {
	node := func(u string) string {
		t.Setenv("PDH_NEXTCLOUD_BASEURL", u)
		return loadNCNode()
	}
	if node("HTTPS://Cloud.Firma.local/nc/") != node("https://cloud.firma.local/nc") {
		t.Error("Schema und Host")
	}
	if node("https://cloud.firma.local/NC") == node("https://cloud.firma.local/nc") {
		t.Error("zwei Pfade, ein Verlauf")
	}
}

// Die Befehle hängen aneinander: scheitert einer (etwa der Neustart), läuft danach nichts mehr – auch beim Zurücknehmen.
func TestLoadDBCommandsChained(t *testing.T) {
	in := loadDBCase()
	in.MaxConn, in.Cur.Shared, in.Cur.Work = 20, 4096<<20, 4<<20
	a := loadDBAdviceFor("de", in)
	for _, cmd := range []string{a.Command, a.Undo} {
		lines := strings.Split(cmd, "\n")
		for i, l := range lines {
			if last := i == len(lines)-1; strings.HasSuffix(l, ` && \`) == last {
				t.Fatalf("Zeile %d nicht verkettet:\n%s", i+1, cmd)
			}
		}
	}
}
