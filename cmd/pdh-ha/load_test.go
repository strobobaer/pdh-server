package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"pdh/internal/core/sysload"
	"pdh/internal/ha"
)

// Der passive Server kann nicht in die Datenbank schreiben: seine Messung reist im Lebenszeichen.
func TestHeartbeatLoadField(t *testing.T) {
	cpu := 12.5
	own := &sysload.Sample{At: time.Now(), Host: "a", CPU: &cpu}
	peer := &sysload.Sample{At: own.At, Host: "b"}
	fn := newFakeNet()
	fn.setView("b", seenView(message{Role: "passiv", Term: 1, Ver: "test", Load: peer}))
	d := fakeDaemon(t, nodeConfig{ID: "a", Kind: "node"}, duoCluster(), ha.Persisted{Role: ha.Active, Term: 1}, fn)
	d.ownLoad.Store(own)
	d.mu.Lock()
	d.views = fn.peers(0)
	m := d.heartbeatLocked(false, nil, time.Now())
	d.mu.Unlock()
	if m.Load == nil || m.Load.Host != "a" || *m.Load.CPU != cpu {
		t.Fatalf("Heartbeat load %+v", m.Load)
	}
	st := d.statusNow()
	if st.Self.Load == nil || st.Self.Load.Host != "a" || len(st.Peers) != 1 || st.Peers[0].Load == nil || st.Peers[0].Load.Host != "b" {
		t.Fatalf("self %+v, peers %+v", st.Self.Load, st.Peers)
	}
	d.ownLoad.Store(nil)
	d.mu.Lock()
	m = d.heartbeatLocked(false, nil, time.Now())
	d.mu.Unlock()
	if b, _ := json.Marshal(m); strings.Contains(string(b), `"load"`) {
		t.Fatalf("JSON ohne Messwert enthält load: %s", b)
	}
}

func TestLoadLoopCollects(t *testing.T) {
	d := fakeDaemon(t, nodeConfig{ID: "a", Kind: "node"}, duoCluster(), ha.Persisted{Role: ha.Active, Term: 1}, newFakeNet())
	d.loadCollect = func(context.Context) (sysload.Sample, bool) { return sysload.Sample{Host: "a"}, true }
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { d.loadLoop(ctx); close(done) }()
	deadline := time.Now().Add(2 * time.Second)
	for d.ownLoad.Load() == nil && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if s := d.ownLoad.Load(); s == nil || s.Host != "a" {
		t.Fatalf("nicht gelesen: %+v", s)
	}
	cancel()
	<-done
}

// Ein Absturz oder unbrauchbare Werte in der Messung dürfen das Lebenszeichen nicht berühren.
func TestLoadLoopSurvivesPanicAndNaN(t *testing.T) {
	old := loadEvery
	loadEvery = 2 * time.Millisecond
	t.Cleanup(func() { loadEvery = old })
	d := fakeDaemon(t, nodeConfig{ID: "a", Kind: "node"}, duoCluster(), ha.Persisted{Role: ha.Active, Term: 1}, newFakeNet())
	var n atomic.Int32
	nan := math.NaN()
	d.loadCollect = func(context.Context) (sysload.Sample, bool) {
		switch n.Add(1) {
		case 1:
			return sysload.Sample{Host: "gut", At: time.Now()}, true
		case 2:
			panic("Messung kaputt")
		case 3:
			return sysload.Sample{Host: "nan", At: time.Now(), CPU: &nan}, true
		}
		return sysload.Sample{}, false
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { d.loadLoop(ctx); close(done) }()
	deadline := time.Now().Add(2 * time.Second)
	for n.Load() < 5 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	cancel()
	<-done
	if n.Load() < 5 {
		t.Fatalf("Schleife steht nach %d Läufen", n.Load())
	}
	if s := d.ownLoad.Load(); s != nil {
		t.Fatalf("unbrauchbare Messung gespeichert: %+v", s)
	}
}

func TestPackLoad(t *testing.T) {
	big := sysload.Sample{At: time.Now()}
	for i := range 12 {
		big.Disks = append(big.Disks, sysload.Disk{Mount: "/" + strings.Repeat("m", 4000) + fmt.Sprint(i), Device: strings.Repeat("d", 4000)})
	}
	got := packLoad(big)
	if got == nil {
		t.Fatal("lange Pfade werden gekürzt, nicht verworfen")
	}
	if b, _ := json.Marshal(got); len(b) > loadMaxBytes {
		t.Fatalf("%d Byte", len(b))
	}
	huge := sysload.Sample{At: time.Now()}
	for i := range 3000 {
		huge.Services = append(huge.Services, sysload.Service{Name: fmt.Sprint("dienst", i)})
	}
	if packLoad(huge) != nil {
		t.Fatal("über 16 KiB: nichts speichern")
	}
}

// Alte Messungen reisen nicht mit; das Alter geht als Sekunden mit (Uhren der Server weichen ab).
func TestHeartbeatLoadAge(t *testing.T) {
	d := fakeDaemon(t, nodeConfig{ID: "a", Kind: "node"}, duoCluster(), ha.Persisted{Role: ha.Active, Term: 1}, newFakeNet())
	d.ownLoad.Store(&sysload.Sample{At: time.Now().Add(-4 * time.Minute)})
	if got := d.freshLoad(); got != nil {
		t.Fatalf("veraltet: %+v", got)
	}
	own := &sysload.Sample{At: time.Now().Add(-90 * time.Second)}
	d.ownLoad.Store(own)
	got := d.freshLoad()
	if got == nil || got.Age < 89 || got.Age > 100 || own.Age != 0 {
		t.Fatalf("Alter: %+v", got)
	}
}
