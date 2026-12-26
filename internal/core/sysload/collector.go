package sysload

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Grenzen je Messung (auch für die Größe des Lebenszeichens im Verbund).
const (
	maxDisks    = 12
	maxNets     = 8
	maxServices = 30
	maxGap      = 10 * time.Minute // längerer Abstand: Differenzen verwerfen
)

// statTimeout: höchstens so lange wartet eine Messung auf ein Dateisystem.
const statTimeout = 500 * time.Millisecond

// Höchstens so viele statfs-Aufrufe laufen je Prozess gleichzeitig: ein hängender Aufruf lässt
// sich nicht abbrechen. Netzlaufwerke haben eine eigene, kleinere Grenze, damit sie die lokalen
// Laufwerke nie verdrängen.
const (
	maxNetStatfs   = 4
	maxLocalStatfs = 16
)

var netStatfs, localStatfs atomic.Int32

func netFS(t string) bool { return t == "nfs" || t == "nfs4" || t == "cifs" || t == "smb3" }

// FSStat: Ergebnis von statfs in Bytes.
type FSStat struct{ Total, Free, Avail uint64 }

// Unit: ein Dienst und die Muster seiner cgroup unter system.slice (erstes passendes gilt,
// mehrere Treffer eines Musters werden zusammengezählt).
type Unit struct {
	Name     string
	Patterns []string
}

// DefaultUnits: die Dienste, deren Verbrauch gezeigt wird.
var DefaultUnits = []Unit{
	{"PDH", []string{"pdh.service"}},
	{"PostgreSQL", []string{"system-postgresql.slice/postgresql@*.service", "postgresql.service"}},
	{"nginx", []string{"nginx.service"}},
	{"Zwischenspeicher", []string{"valkey-pdh.service", "valkey-server.service"}},
	{"Cloudflare-Tunnel", []string{"cloudflared.service"}},
	{"Update-Agent", []string{"pdh-update-agent.service"}},
	{"Ausfallschutz", []string{"pdh-ha.service"}},
	{"PHP", []string{"php*-fpm.service"}},
	{"Docker", []string{"docker.service"}},
}

// Collector misst wiederholt; Prozessor, Netzwerk, Festplatten und Dienste entstehen aus
// der Differenz zum vorigen Lauf.
type Collector struct {
	Root    string // "" = "/"
	Units   []Unit
	Timeout time.Duration
	Now     func() time.Time
	Statfs  func(mount string) (FSStat, error)

	run  sync.Mutex
	prev *counters
	mu   sync.Mutex
	hung map[string]bool // statfs läuft noch
}

type cpuTimes struct{ total, idle, iowait uint64 }

type pair struct{ a, b uint64 }

type counters struct {
	at     time.Time
	uptime float64
	cpu    *cpuTimes
	net    map[string]pair
	disk   map[string]pair // Sektoren je „major:minor“
	svc    map[string]uint64
}

func (c *Collector) read(name string) string {
	root := c.Root
	if root == "" {
		root = "/"
	}
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(name)))
	if err != nil {
		return ""
	}
	return string(b)
}

func (c *Collector) glob(pattern string) []string {
	root := c.Root
	if root == "" {
		root = "/"
	}
	m, _ := filepath.Glob(filepath.Join(root, filepath.FromSlash(pattern)))
	out := make([]string, 0, len(m))
	for _, p := range m {
		if rel, err := filepath.Rel(root, p); err == nil {
			out = append(out, filepath.ToSlash(rel))
		}
	}
	return out
}

func num(s string) (uint64, bool) {
	v, err := strconv.ParseUint(strings.TrimSpace(s), 10, 64)
	return v, err == nil
}

func float(s string) *float64 {
	v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil {
		return nil
	}
	return &v
}

// Sample misst einmal. ok = false: ein anderer Lauf ist noch nicht fertig.
func (c *Collector) Sample(ctx context.Context) (s Sample, ok bool) {
	if !c.run.TryLock() {
		return s, false
	}
	defer c.run.Unlock()
	now := time.Now
	if c.Now != nil {
		now = c.Now
	}
	s.At = now()
	s.Host, _ = os.Hostname()
	cur := &counters{at: s.At, net: map[string]pair{}, disk: map[string]pair{}, svc: map[string]uint64{}}

	if f := strings.Fields(c.read("proc/uptime")); len(f) > 0 {
		if v := float(f[0]); v != nil {
			s.Uptime, cur.uptime = v, *v
		}
	}
	// Abstand zum Vorwert: die Laufzeit des Kernels ist gegen Uhrsprünge unempfindlich.
	// 0 = keine Differenzen (erster Lauf, Neustart, Zeitsprung, lange Pause).
	var dt float64
	if p := c.prev; p != nil {
		d := cur.at.Sub(p.at)
		if s.Uptime != nil && p.uptime > 0 {
			d = time.Duration((cur.uptime - p.uptime) * float64(time.Second))
		}
		if d >= time.Second && d <= maxGap && cur.at.Sub(p.at) <= maxGap {
			dt = d.Seconds()
		}
	}
	prev := c.prev
	if dt == 0 {
		prev = &counters{}
	}

	c.cpu(&s, cur, prev)
	c.memory(&s)
	if f := strings.Fields(c.read("proc/loadavg")); len(f) >= 3 {
		s.Load1, s.Load5, s.Load15 = float(f[0]), float(f[1]), float(f[2])
	}
	c.network(&s, cur, prev, dt)
	c.disks(ctx, &s, cur, prev, dt)
	s.Temp = c.temperature()
	c.services(&s, cur, prev, dt)
	c.prev = cur
	return s, true
}

// rate: Zuwachs je Sekunde; nil bei Überlauf bzw. zurückgesetztem Zähler.
func rate(cur, prev uint64, dt, factor float64) *float64 {
	if dt <= 0 || cur < prev {
		return nil
	}
	v := float64(cur-prev) * factor / dt
	return &v
}

func (c *Collector) cpu(s *Sample, cur, prev *counters) {
	for _, line := range strings.Split(c.read("proc/stat"), "\n") {
		f := strings.Fields(line)
		if len(f) == 0 || !strings.HasPrefix(f[0], "cpu") {
			continue
		}
		if f[0] != "cpu" {
			s.Cores++
			continue
		}
		if len(f) < 6 {
			continue
		}
		var t cpuTimes
		for i := 1; i < len(f) && i <= 8; i++ { // guest steckt schon in user
			v, _ := num(f[i])
			t.total += v
			switch i {
			case 4:
				t.idle = v
			case 5:
				t.iowait = v
			}
		}
		cur.cpu = &t
	}
	p, t := prev.cpu, cur.cpu
	if p == nil || t == nil || t.total <= p.total || t.idle < p.idle {
		return
	}
	total := float64(t.total - p.total)
	// iowait darf laut Kernel auch sinken
	var wait float64
	if t.iowait > p.iowait {
		wait = float64(t.iowait - p.iowait)
	}
	busy := min(100, max(0, (total-float64(t.idle-p.idle)-wait)/total*100))
	w := min(100, wait/total*100)
	s.CPU, s.IOWait = &busy, &w
}

func (c *Collector) memory(s *Sample) {
	for _, line := range strings.Split(c.read("proc/meminfo"), "\n") {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		v, ok := num(f[1])
		if !ok {
			continue
		}
		v *= 1024
		switch f[0] {
		case "MemTotal:":
			s.MemTotal = &v
		case "MemAvailable:":
			s.MemAvail = &v
		case "SwapTotal:":
			s.SwapTotal = &v
		case "SwapFree:":
			s.SwapFree = &v
		}
	}
}

// virtualIface: Schleife und von Containern bzw. virtuellen Maschinen angelegte Karten.
func virtualIface(name string) bool {
	for _, p := range []string{"veth", "docker", "br-", "virbr", "vnet", "tap"} {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return name == "lo"
}

func (c *Collector) network(s *Sample, cur, prev *counters, dt float64) {
	for _, line := range strings.Split(c.read("proc/net/dev"), "\n") {
		name, rest, ok := strings.Cut(line, ":")
		name = strings.TrimSpace(name)
		f := strings.Fields(rest)
		if !ok || len(f) < 9 || virtualIface(name) || len(s.Nets) >= maxNets {
			continue
		}
		rx, ok1 := num(f[0])
		tx, ok2 := num(f[8])
		if !ok1 || !ok2 {
			continue
		}
		cur.net[name] = pair{rx, tx}
		n := Net{Name: name}
		if p, had := prev.net[name]; had {
			n.Rx, n.Tx = rate(rx, p.a, dt, 1), rate(tx, p.b, dt, 1)
		}
		s.Nets = append(s.Nets, n)
	}
}

// diskTypes: echte und Netz-Dateisysteme; tmpfs, overlay, squashfs usw. zählen nicht.
var diskTypes = map[string]bool{"ext2": true, "ext3": true, "ext4": true, "xfs": true, "btrfs": true, "zfs": true,
	"f2fs": true, "vfat": true, "exfat": true, "ntfs": true, "ntfs3": true, "fuseblk": true, "nfs": true, "nfs4": true, "cifs": true, "smb3": true}

var mountUnescape = strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)

type mount struct{ point, source, fstype, dev string }

func (c *Collector) mounts() (_ []mount, more bool) {
	var all []mount
	for _, line := range strings.Split(c.read("proc/self/mountinfo"), "\n") {
		left, right, ok := strings.Cut(line, " - ")
		l, r := strings.Fields(left), strings.Fields(right)
		if !ok || len(l) < 5 || len(r) < 2 || !diskTypes[r[0]] {
			continue
		}
		m := mount{point: mountUnescape.Replace(l[4]), source: mountUnescape.Replace(r[1]), fstype: r[0], dev: l[2]}
		if strings.HasPrefix(m.point, "/var/lib/docker/") || strings.HasPrefix(m.point, "/snap/") {
			continue
		}
		all = append(all, m)
	}
	// Dubletten (Bind-Mounts, Untervolumes): je Quelle der kürzeste Einhängepunkt. Bekannte Grenze:
	// Btrfs-Untervolumes mit eigener Quote erscheinen nicht einzeln, ihre Grenze bleibt unbeachtet.
	slices.SortFunc(all, func(a, b mount) int {
		if d := len(a.point) - len(b.point); d != 0 {
			return d
		}
		return strings.Compare(a.point, b.point)
	})
	seen := map[string]bool{}
	var out []mount
	for _, m := range all {
		key := m.source
		if !strings.Contains(key, "/") {
			key = m.dev
		}
		if seen[key] || seen[m.dev] {
			continue
		}
		seen[key], seen[m.dev] = true, true
		out = append(out, m)
	}
	// lokale zuerst: sie werden vor den Netzlaufwerken gemessen und fallen nicht aus der Liste
	slices.SortFunc(out, func(a, b mount) int {
		if x, y := netFS(a.fstype), netFS(b.fstype); x != y {
			if x {
				return 1
			}
			return -1
		}
		return strings.Compare(a.point, b.point)
	})
	return out[:min(len(out), maxDisks)], len(out) > maxDisks
}

// statfs mit Zeitgrenze. Solange ein Aufruf auf einem Einhängepunkt hängt, beginnt kein zweiter.
// stalled gilt nur für das Laufwerk selbst, nicht für eine abgelaufene Messung oder eine volle Grenze.
func (c *Collector) statfs(ctx context.Context, point string, net bool) (st FSStat, stalled, ok bool) {
	call := c.Statfs
	if call == nil {
		call = statfsOS
	}
	c.mu.Lock()
	if c.hung == nil {
		c.hung = map[string]bool{}
	}
	if c.hung[point] {
		c.mu.Unlock()
		return st, true, false
	}
	running, limit := &localStatfs, int32(maxLocalStatfs)
	if net {
		running, limit = &netStatfs, maxNetStatfs
	}
	if ctx.Err() != nil {
		c.mu.Unlock()
		return st, false, false
	}
	if running.Add(1) > limit {
		running.Add(-1)
		c.mu.Unlock()
		return st, false, false
	}
	c.hung[point] = true
	c.mu.Unlock()
	type res struct {
		st  FSStat
		err error
	}
	ch := make(chan res, 1)
	go func() {
		var v FSStat
		var err error
		defer func() {
			if p := recover(); p != nil {
				err = fmt.Errorf("statfs: %v", p)
			}
			c.mu.Lock()
			delete(c.hung, point)
			c.mu.Unlock()
			running.Add(-1)
			ch <- res{v, err}
		}()
		v, err = call(point)
	}()
	d := c.Timeout
	if d <= 0 {
		d = statTimeout
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case r := <-ch:
		return r.st, false, r.err == nil
	case <-t.C:
		return st, true, false
	case <-ctx.Done():
		return st, false, false
	}
}

func (c *Collector) disks(ctx context.Context, s *Sample, cur, prev *counters, dt float64) {
	for _, line := range strings.Split(c.read("proc/diskstats"), "\n") {
		f := strings.Fields(line)
		if len(f) < 10 {
			continue
		}
		rd, ok1 := num(f[5])
		wr, ok2 := num(f[9])
		if ok1 && ok2 {
			cur.disk[f[0]+":"+f[1]] = pair{rd, wr}
		}
	}
	mounts, more := c.mounts()
	s.MoreDisks = more
	for _, m := range mounts {
		d := Disk{Mount: m.point, Device: m.source, FSType: m.fstype}
		st, stalled, ok := c.statfs(ctx, m.point, netFS(m.fstype))
		d.Stalled = stalled
		if ok && st.Total > 0 && st.Free <= st.Total {
			d.Total, d.Used, d.Avail = st.Total, st.Total-st.Free, st.Avail
		}
		now, has := cur.disk[m.dev]
		if p, had := prev.disk[m.dev]; has && had {
			d.Read, d.Write = rate(now.a, p.a, dt, 512), rate(now.b, p.b, dt, 512)
		}
		s.Disks = append(s.Disks, d)
	}
	slices.SortFunc(s.Disks, func(a, b Disk) int { return strings.Compare(a.Mount, b.Mount) })
}

// temperature: höchste plausible Temperatur, bevorzugt vom Prozessorfühler.
func (c *Collector) temperature() *float64 {
	best := func(files []string) *float64 {
		var out *float64
		for _, f := range files {
			v := float(c.read(f))
			if v == nil {
				continue
			}
			t := *v / 1000
			if t > 0 && t < 150 && (out == nil || t > *out) {
				out = &t
			}
		}
		return out
	}
	var cpu []string
	for _, dir := range c.glob("sys/class/hwmon/hwmon*") {
		switch strings.TrimSpace(c.read(dir + "/name")) {
		case "coretemp", "k10temp", "zenpower", "cpu_thermal":
			cpu = append(cpu, c.glob(dir+"/temp*_input")...)
		}
	}
	if t := best(cpu); t != nil {
		return t
	}
	return best(c.glob("sys/class/thermal/thermal_zone*/temp"))
}

// group liest CPU-Zeit (µs) und Speicher einer cgroup.
func (c *Collector) group(dir string) (usec uint64, hasCPU bool, mem uint64, hasMem bool) {
	for _, line := range strings.Split(c.read(dir+"/cpu.stat"), "\n") {
		if f := strings.Fields(line); len(f) == 2 && f[0] == "usage_usec" {
			usec, hasCPU = num(f[1])
		}
	}
	mem, hasMem = num(c.read(dir + "/memory.current"))
	for _, line := range strings.Split(c.read(dir+"/memory.stat"), "\n") {
		if f := strings.Fields(line); len(f) == 2 && f[0] == "inactive_file" {
			if v, ok := num(f[1]); ok && v < mem {
				mem -= v
			}
		}
	}
	return
}

func (c *Collector) services(s *Sample, cur, prev *counters, dt float64) {
	const base = "sys/fs/cgroup/system.slice/"
	add := func(name, container string, dirs []string) {
		var usec, mem uint64
		var hasCPU, hasMem bool
		for _, dir := range dirs {
			u, okC, m, okM := c.group(dir)
			usec, mem = usec+u, mem+m
			hasCPU, hasMem = hasCPU || okC, hasMem || okM
		}
		if (!hasCPU && !hasMem) || len(s.Services) >= maxServices {
			return
		}
		v := Service{Name: name, Container: container}
		if hasMem {
			v.Mem = &mem
		}
		if hasCPU {
			key := container + "|" + name
			cur.svc[key] = usec
			if p, had := prev.svc[key]; had && s.Cores > 0 {
				if r := rate(usec, p, dt, 100/1e6/float64(s.Cores)); r != nil {
					*r = min(100, *r)
					v.CPU = r
				}
			}
		}
		s.Services = append(s.Services, v)
	}
	for _, u := range c.Units {
		for _, p := range u.Patterns {
			if dirs := c.glob(base + p); len(dirs) > 0 {
				add(u.Name, "", dirs)
				break
			}
		}
	}
	if len(c.Units) == 0 {
		return
	}
	for _, dir := range c.glob(base + "docker-*.scope") {
		id := strings.TrimSuffix(dir[strings.LastIndex(dir, "docker-")+len("docker-"):], ".scope")
		id = id[:min(len(id), 12)]
		add(id, id, []string{dir})
	}
}
