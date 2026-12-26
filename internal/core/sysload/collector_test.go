package sysload

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func put(t *testing.T, root, name, text string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// fake: ein Beispielrechner mit zwei Kernen.
func fake(t *testing.T) string {
	root := t.TempDir()
	put(t, root, "proc/stat", "cpu  100 0 100 700 100 0 0 0 0 0\ncpu0 1 0 0 0 0 0 0 0 0 0\ncpu1 1 0 0 0 0 0 0 0 0 0\nbtime 1\n")
	put(t, root, "proc/loadavg", "0.50 0.40 0.30 1/100 200\n")
	put(t, root, "proc/meminfo", "MemTotal: 1000 kB\nMemFree: 10 kB\nMemAvailable: 250 kB\nSwapTotal: 100 kB\nSwapFree: 75 kB\n")
	put(t, root, "proc/uptime", "1000.00 900.00\n")
	put(t, root, "proc/net/dev", netDev(1000, 2000))
	put(t, root, "proc/diskstats", diskStats(100, 200))
	put(t, root, "proc/self/mountinfo", `22 1 8:2 / / rw - ext4 /dev/sda2 rw
23 22 0:20 / /run rw - tmpfs tmpfs rw
24 22 8:2 /var/x /mnt/bind rw - ext4 /dev/sda2 rw
25 22 0:41 / /var/lib/docker/overlay2/x/merged rw - overlay overlay rw
26 22 0:50 / /mnt/nas\040daten rw - cifs //nas/daten rw
`)
	put(t, root, "sys/fs/cgroup/system.slice/pdh.service/cpu.stat", "usage_usec 1000000\nuser_usec 1\n")
	put(t, root, "sys/fs/cgroup/system.slice/pdh.service/memory.current", "5000\n")
	put(t, root, "sys/fs/cgroup/system.slice/pdh.service/memory.stat", "anon 1\ninactive_file 1000\n")
	put(t, root, "sys/fs/cgroup/system.slice/system-postgresql.slice/postgresql@16-main.service/cpu.stat", "usage_usec 0\n")
	put(t, root, "sys/fs/cgroup/system.slice/system-postgresql.slice/postgresql@16-main.service/memory.current", "7000\n")
	put(t, root, "sys/fs/cgroup/system.slice/docker-abc123.scope/cpu.stat", "usage_usec 0\n")
	put(t, root, "sys/fs/cgroup/system.slice/docker-abc123.scope/memory.current", "900\n")
	return root
}

func netDev(rx, tx int) string {
	n := func(v int) string { return itoa(v) }
	return "Inter-|   Receive\n face |bytes\n    lo: 5 0 0 0 0 0 0 0 5 0 0 0 0 0 0 0\n  eth0: " + n(rx) + " 0 0 0 0 0 0 0 " + n(tx) + " 0 0 0 0 0 0 0\n veth12: 9 0 0 0 0 0 0 0 9 0 0 0 0 0 0 0\n"
}

func diskStats(rd, wr int) string {
	return "   8       2 sda2 1 0 " + itoa(rd) + " 0 1 0 " + itoa(wr) + " 0 0 0 0\n"
}

func newFake(root string, now *time.Time) *Collector {
	return &Collector{
		Root: root, Units: DefaultUnits, Now: func() time.Time { return *now },
		Statfs: func(path string) (FSStat, error) {
			if path == "/mnt/nas daten" {
				return FSStat{Total: 1000, Free: 500, Avail: 500}, nil
			}
			return FSStat{Total: 1000, Free: 300, Avail: 200}, nil
		},
	}
}

func near(t *testing.T, name string, got *float64, want float64) {
	t.Helper()
	if got == nil {
		t.Fatalf("%s: nicht verfügbar, erwartet %v", name, want)
	}
	if d := *got - want; d > 0.01 || d < -0.01 {
		t.Fatalf("%s: %v, erwartet %v", name, *got, want)
	}
}

func TestSampleValuesAndDifferences(t *testing.T) {
	root := fake(t)
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	c := newFake(root, &now)
	first, ok := c.Sample(context.Background())
	if !ok {
		t.Fatal("erster Lauf abgelehnt")
	}
	if first.CPU != nil {
		t.Fatal("ohne Vorwert darf es keine Prozessorauslastung geben")
	}
	if first.Cores != 2 || first.Temp != nil {
		t.Fatalf("Kerne %d, Temperatur %v", first.Cores, first.Temp)
	}
	near(t, "Speicher", first.MemUsedPct(), 75)
	near(t, "Swap", first.SwapUsedPct(), 25)
	near(t, "Last", first.Load1, 0.5)
	near(t, "Laufzeit", first.Uptime, 1000)

	// 60 s später: 100 Takte beschäftigt, 100 Leerlauf, 0 Warten
	now = now.Add(time.Minute)
	put(t, root, "proc/stat", "cpu  150 0 150 800 100 0 0 0 0 0\ncpu0 1\ncpu1 1\n")
	put(t, root, "proc/uptime", "1060.00 900.00\n")
	put(t, root, "proc/net/dev", netDev(7000, 2600))
	put(t, root, "proc/diskstats", diskStats(220, 200))
	put(t, root, "sys/fs/cgroup/system.slice/pdh.service/cpu.stat", "usage_usec 13000000\n")
	s, _ := c.Sample(context.Background())
	near(t, "Prozessor", s.CPU, 50)
	near(t, "Warten", s.IOWait, 0)
	if len(s.Nets) != 1 || s.Nets[0].Name != "eth0" {
		t.Fatalf("Netzwerk: %+v", s.Nets)
	}
	near(t, "Empfang", s.Nets[0].Rx, 100)
	near(t, "Senden", s.Nets[0].Tx, 10)

	if len(s.Disks) != 2 {
		t.Fatalf("Laufwerke ohne tmpfs/overlay/Dubletten: %+v", s.Disks)
	}
	d := s.Disks[0]
	if d.Mount != "/" {
		t.Fatalf("Einhängepunkt %q", d.Mount)
	}
	// wie df: belegt / (belegt + verfügbar) = 700/900
	near(t, "Belegung", d.UsedPct(), 77.78)
	near(t, "Lesen", d.Read, 120*512/60)
	near(t, "Schreiben", d.Write, 0)
	if s.Disks[1].Mount != "/mnt/nas daten" || s.Disks[1].Read != nil {
		t.Fatalf("Netzlaufwerk: %+v", s.Disks[1])
	}

	byName := map[string]Service{}
	for _, v := range s.Services {
		byName[v.Name] = v
	}
	// 12 s Rechenzeit in 60 s auf 2 Kernen = 10 %
	near(t, "PDH CPU", byName["PDH"].CPU, 10)
	if m := byName["PDH"].Mem; m == nil || *m != 4000 {
		t.Fatalf("PDH Speicher ohne Dateizwischenspeicher: %v", m)
	}
	if m := byName["PostgreSQL"].Mem; m == nil || *m != 7000 {
		t.Fatalf("PostgreSQL: %v", m)
	}
	if v := byName["abc123"]; v.Container != "abc123" {
		t.Fatalf("Container: %+v", s.Services)
	}
	if _, ok := byName["nginx"]; ok {
		t.Fatal("nicht vorhandener Dienst darf nicht erscheinen")
	}
}

func TestSampleCounterResetAndTimeJump(t *testing.T) {
	for _, tc := range []struct {
		name, uptime string
		step         time.Duration
	}{
		{"Neustart", "5.00 1\n", time.Minute},
		{"Zeitsprung", "9000.00 1\n", 2 * time.Hour},
		{"gleicher Zeitpunkt", "1000.00 1\n", 0},
	} {
		root := fake(t)
		now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
		c := newFake(root, &now)
		c.Sample(context.Background())
		now = now.Add(tc.step)
		put(t, root, "proc/uptime", tc.uptime)
		put(t, root, "proc/stat", "cpu  150 0 150 800 100 0 0 0 0 0\n")
		put(t, root, "proc/net/dev", netDev(9000, 9000))
		s, _ := c.Sample(context.Background())
		if s.CPU != nil || s.Nets[0].Rx != nil {
			t.Fatalf("%s: Differenzen müssen ausfallen: %v %v", tc.name, s.CPU, s.Nets[0].Rx)
		}
	}
	// Zählerüberlauf: nur der betroffene Wert fällt aus
	root := fake(t)
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	c := newFake(root, &now)
	c.Sample(context.Background())
	now = now.Add(time.Minute)
	put(t, root, "proc/uptime", "1060.00 1\n")
	put(t, root, "proc/net/dev", netDev(10, 2600))
	put(t, root, "proc/stat", "cpu  50 0 50 100 0 0 0 0 0 0\n")
	s, _ := c.Sample(context.Background())
	if s.Nets[0].Rx != nil || s.Nets[0].Tx == nil || s.CPU != nil {
		t.Fatalf("Überlauf: rx=%v tx=%v cpu=%v", s.Nets[0].Rx, s.Nets[0].Tx, s.CPU)
	}
}

func TestSampleNothingAvailable(t *testing.T) {
	c := &Collector{Root: t.TempDir(), Units: DefaultUnits}
	s, ok := c.Sample(context.Background())
	if !ok || s.CPU != nil || s.MemUsedPct() != nil || s.Uptime != nil || s.Temp != nil || len(s.Disks) != 0 || len(s.Services) != 0 {
		t.Fatalf("leerer Rechner: %+v", s)
	}
	if len(s.Metrics()) != 0 {
		t.Fatalf("fehlende Werte dürfen nie 0 heißen: %v", s.Metrics())
	}
}

func TestSampleTemperature(t *testing.T) {
	root := fake(t)
	put(t, root, "sys/class/thermal/thermal_zone0/temp", "41000\n")
	put(t, root, "sys/class/hwmon/hwmon0/name", "nvme\n")
	put(t, root, "sys/class/hwmon/hwmon0/temp1_input", "70000\n")
	put(t, root, "sys/class/hwmon/hwmon1/name", "coretemp\n")
	put(t, root, "sys/class/hwmon/hwmon1/temp1_input", "55000\n")
	put(t, root, "sys/class/hwmon/hwmon1/temp2_input", "-5000\n")
	now := time.Now()
	s, _ := newFake(root, &now).Sample(context.Background())
	near(t, "Prozessortemperatur", s.Temp, 55)
}

// Ein hängendes Netzlaufwerk blockiert die Messung nicht und bekommt keinen zweiten Aufruf.
func TestSampleHangingFilesystem(t *testing.T) {
	root := fake(t)
	now := time.Now()
	c := newFake(root, &now)
	c.Timeout = 50 * time.Millisecond
	release := make(chan struct{})
	defer close(release)
	calls := make(chan struct{}, 10)
	c.Statfs = func(path string) (FSStat, error) {
		if path != "/" {
			calls <- struct{}{}
			<-release
			return FSStat{}, errors.New("weg")
		}
		return FSStat{Total: 10, Free: 5, Avail: 5}, nil
	}
	start := time.Now()
	for range 3 {
		s, _ := c.Sample(context.Background())
		if len(s.Disks) != 2 || !s.Disks[1].Stalled || s.Disks[1].UsedPct() != nil {
			t.Fatalf("hängend: %+v", s.Disks)
		}
	}
	if time.Since(start) > 2*time.Second {
		t.Fatal("Messung hat gewartet")
	}
	if len(calls) != 1 {
		t.Fatalf("%d Aufrufe auf dem hängenden Laufwerk", len(calls))
	}
}

func TestSampleNeverTwice(t *testing.T) {
	root := fake(t)
	now := time.Now()
	c := newFake(root, &now)
	in, release := make(chan struct{}, 4), make(chan struct{})
	c.Statfs = func(string) (FSStat, error) { in <- struct{}{}; <-release; return FSStat{}, errors.New("x") }
	c.Timeout = time.Second
	done := make(chan struct{})
	go func() { c.Sample(context.Background()); close(done) }()
	<-in
	if _, ok := c.Sample(context.Background()); ok {
		t.Fatal("zweiter Lauf gleichzeitig angenommen")
	}
	close(release)
	<-done
}

func itoa(v int) string { return strconv.Itoa(v) }
