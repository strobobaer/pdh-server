package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"pdh/internal/core/sysload"
	"pdh/internal/ha"
)

// Der passive Server kann nicht in die Datenbank schreiben: seine Messung reist im Lebenszeichen.
func TestHeartbeatLoadField(t *testing.T) {
	cpu := 12.5
	own := &sysload.Sample{At: time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC), Host: "a", CPU: &cpu}
	peer := &sysload.Sample{At: own.At, Host: "b"}
	fn := newFakeNet()
	fn.setView("b", seenView(message{Role: "passiv", Term: 1, Ver: "test", Load: peer}))
	d := fakeDaemon(t, nodeConfig{ID: "a", Kind: "node"}, duoCluster(), ha.Persisted{Role: ha.Active, Term: 1}, fn)
	d.ownLoad.Store(own)
	d.mu.Lock()
	d.views = fn.peers(0)
	m := d.heartbeatLocked(false, nil, time.Now())
	d.mu.Unlock()
	if m.Load != own {
		t.Fatalf("Heartbeat load %+v", m.Load)
	}
	st := d.statusNow()
	if st.Self.Load != own || len(st.Peers) != 1 || st.Peers[0].Load == nil || st.Peers[0].Load.Host != "b" {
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
