package syslog

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// „password: X“ sieht aus wie Programmname und Text – geschwärzt wird vor dem Zerlegen.
func TestParseRedactsBeforeSplit(t *testing.T) {
	for _, in := range []string{
		"password: Geheim1",
		"<134>Dec 26 10:00:00 sw01 password: Geheim1",
		"<134>secret: Geheim1",
		`<134>1 2026-12-26T10:00:00Z sw01 app 1 id [x password="Geheim1 Geheim2"] token: Geheim3`,
	} {
		m := Parse([]byte(in), time.Now())
		if all := m.Host + " " + m.App + " " + m.Text; strings.Contains(all, "Geheim") {
			t.Errorf("%q -> %+v", in, m)
		}
	}
}

func TestStoreFlushUnderLoad(t *testing.T) {
	s := NewStore(t.TempDir(), StoreOptions{})
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
					s.Add(rec(time.Now(), "a", "info", "x"))
				}
			}
		}()
	}
	time.Sleep(50 * time.Millisecond)
	done := make(chan struct{})
	go func() { s.Flush(context.Background()); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Error("Flush endet unter Dauerlast nicht")
	}
	close(stop)
	wg.Wait()
	s.Close()
}

func TestStoreFlushHonoursContext(t *testing.T) {
	s := &Store{flush: make(chan chan struct{}), done: make(chan struct{})} // Schreib-Lauf hängt
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	done := make(chan struct{})
	go func() { s.Flush(ctx); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Flush beachtet den Kontext nicht")
	}
}

func TestStoreStopsWhenUndeletable(t *testing.T) {
	s := NewStore(t.TempDir(), StoreOptions{MaxBytes: 20_000, SegmentBytes: 4_000,
		Remove: func(string) error { return errors.New("gesperrt") }})
	defer s.Close()
	for i := range 1000 {
		s.Add(rec(time.Now(), "a", "info", strings.Repeat("m", 100)))
		if i%50 == 0 {
			s.Flush(context.Background())
		}
	}
	s.Flush(context.Background())
	if n := s.Size(); n > 20_000 || n == 0 {
		t.Errorf("Größe %d", n)
	}
	if s.Problem() == "" || s.Lost() == 0 {
		t.Errorf("nicht gemeldet: %q, %d", s.Problem(), s.Lost())
	}
}

// Auch die offene Datei verschwindet, wenn sie zu alt ist (Empfang aus, nichts Neues mehr).
func TestStorePrunesOpenOldFile(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir, StoreOptions{PruneEvery: 20 * time.Millisecond})
	defer s.Close()
	old := time.Now().AddDate(0, 0, -40)
	s.Add(rec(old, "a", "info", "alt"))
	s.Flush(context.Background())
	name := filepath.Join(dir, "syslog-"+dayOf(old)+"-001.jsonl")
	for range 200 {
		if _, err := os.Stat(name); os.IsNotExist(err) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Error("alte offene Datei bleibt")
}

// Nach einer Meldung mit Längenangabe zählt ein nachgestelltes Zeilenende nicht als begonnene Meldung.
func TestServerTrailingNewlineNoFrameDeadline(t *testing.T) {
	g := &got{}
	s := testServer(t, ServerConfig{Lookup: known("a"), Sink: g.add, FrameTimeout: 100 * time.Millisecond})
	c, err := net.Dial("tcp", s.TCPAddr())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.Write([]byte("8 <14>eins\r\n\x00"))
	g.wait(t, 1)
	time.Sleep(400 * time.Millisecond)
	c.Write([]byte("<14>zwei\n"))
	g.wait(t, 2)
}

func TestServerDefaultConns(t *testing.T) {
	if s := testServer(t, ServerConfig{}); s.cfg.MaxConns != 256 {
		t.Errorf("MaxConns %d", s.cfg.MaxConns)
	}
}
