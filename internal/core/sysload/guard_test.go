package sysload

import (
	"context"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// Werte eines Partners bzw. vor dem Versand: nur Sinnvolles, begrenzt in Anzahl und Länge.
func TestSanitize(t *testing.T) {
	f := func(v float64) *float64 { return &v }
	u := func(v uint64) *uint64 { return &v }
	long := strings.Repeat("ä", 500)
	s := Sample{Host: long, Cores: -3, CPU: f(150), IOWait: f(-1), Load1: f(math.NaN()), Temp: f(9000), Uptime: f(math.Inf(1)),
		MemTotal: u(10), MemAvail: u(20), SwapTotal: u(10), SwapFree: u(5),
		Disks:    []Disk{{Mount: "/" + long, Device: long, Total: 10, Used: 20, Avail: 5, Read: f(-5)}},
		Nets:     []Net{{Name: long, Rx: f(math.NaN()), Tx: f(3)}},
		Services: []Service{{Name: long, CPU: f(101), Mem: u(1)}}}
	for i := range 100 {
		s.Disks = append(s.Disks, Disk{Mount: fmt.Sprint("/d", i)})
		s.Nets = append(s.Nets, Net{Name: fmt.Sprint("e", i)})
		s.Services = append(s.Services, Service{Name: fmt.Sprint("s", i)})
	}
	got := s.Sanitize()
	if got.CPU != nil || got.IOWait != nil || got.Load1 != nil || got.Temp != nil || got.Uptime != nil || got.Cores != 0 {
		t.Fatalf("unsinnige Werte bleiben: %+v", got)
	}
	if got.MemUsedPct() != nil || got.SwapUsedPct() == nil {
		t.Fatalf("Speicher: %v %v", got.MemUsedPct(), got.SwapUsedPct())
	}
	d := got.Disks[0]
	if d.Total != 0 || d.Read != nil || len(d.Mount) > 160 || len(d.Device) > 100 || !utf8.ValidString(d.Mount) {
		t.Fatalf("Laufwerk: %+v", d)
	}
	if len(got.Disks) != maxDisks || len(got.Nets) != maxNets || len(got.Services) != maxServices || !got.MoreDisks {
		t.Fatalf("Anzahl: %d %d %d", len(got.Disks), len(got.Nets), len(got.Services))
	}
	if got.Nets[0].Rx != nil || *got.Nets[0].Tx != 3 || got.Services[0].CPU != nil || len(got.Host) > 100 {
		t.Fatalf("Netz/Dienst: %+v %+v", got.Nets[0], got.Services[0])
	}
	if s.CPU == nil || len(s.Disks) != 101 || s.Disks[0].Read == nil {
		t.Fatal("die Vorlage wurde verändert")
	}
}

// Container und Dienst gleichen Namens sind verschiedene Reihen.
func TestMetricsServiceKind(t *testing.T) {
	v := 1.0
	s := Sample{Services: []Service{{Name: "nginx", CPU: &v}, {Name: "nginx", CPU: &v, Container: "abc"}}}
	m := s.Metrics()
	if len(m) != 2 || m[0].Key == m[1].Key {
		t.Fatalf("%+v", m)
	}
}

func mountLine(i int, point, fs, source string) string {
	return fmt.Sprintf("%d 1 0:%d / %s rw - %s %s rw\n", 100+i, 100+i, point, fs, source)
}

// Hängende Netzlaufwerke: feste Zahl laufender Aufrufe, lokale werden trotzdem gemessen und
// nicht als „antwortet nicht“ gezeigt.
func TestStatfsLimitAndLocalFirst(t *testing.T) {
	root := fake(t)
	var mi strings.Builder
	for i := range 8 {
		mi.WriteString(mountLine(i, fmt.Sprintf("/a%d", i), "nfs", fmt.Sprintf("nas:/a%d", i)))
	}
	mi.WriteString(mountLine(20, "/z", "ext4", "/dev/sdz"))
	put(t, root, "proc/self/mountinfo", mi.String())
	release := make(chan struct{})
	t.Cleanup(func() {
		close(release)
		for netStatfs.Load() > 0 {
			time.Sleep(time.Millisecond)
		}
	})
	calls := make(chan string, 100)
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	newC := func() *Collector {
		c := newFake(root, &now)
		c.Timeout = 20 * time.Millisecond
		c.Statfs = func(p string) (FSStat, error) {
			calls <- p
			if p != "/z" {
				<-release
			}
			return FSStat{Total: 1000, Free: 300, Avail: 200}, nil
		}
		return c
	}
	for range 2 { // auch ein zweiter Sammler startet keine weiteren
		s, _ := newC().Sample(context.Background())
		var local Disk
		stalled := 0
		for _, d := range s.Disks {
			if d.Mount == "/z" {
				local = d
			} else if d.Stalled {
				stalled++
			}
		}
		if local.Total == 0 || local.Stalled {
			t.Fatalf("lokales Laufwerk: %+v", local)
		}
		if stalled > maxNetStatfs {
			t.Fatalf("%d als hängend gezeigt, erlaubt %d", stalled, maxNetStatfs)
		}
	}
	if first := <-calls; first != "/z" {
		t.Fatalf("lokale zuerst, war %s", first)
	}
	if n := netStatfs.Load(); n > maxNetStatfs {
		t.Fatalf("%d laufende Aufrufe", n)
	}
}

// Ist die Zeit der Messung um, gilt kein Laufwerk als „antwortet nicht“.
func TestStatfsExpiredContext(t *testing.T) {
	root := fake(t)
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s, _ := newFake(root, &now).Sample(ctx)
	if len(s.Disks) == 0 {
		t.Fatal("keine Laufwerke")
	}
	for _, d := range s.Disks {
		if d.Stalled {
			t.Fatalf("%s gilt als hängend", d.Mount)
		}
	}
}

func TestMoreDisks(t *testing.T) {
	root := fake(t)
	var mi strings.Builder
	for i := range maxDisks + 2 {
		mi.WriteString(mountLine(i, fmt.Sprintf("/a%02d", i), "ext4", fmt.Sprintf("/dev/x%d", i)))
	}
	put(t, root, "proc/self/mountinfo", mi.String())
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	s, _ := newFake(root, &now).Sample(context.Background())
	if len(s.Disks) != maxDisks || !s.MoreDisks {
		t.Fatalf("%d %v", len(s.Disks), s.MoreDisks)
	}
}
