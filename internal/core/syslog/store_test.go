package syslog

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func rec(t time.Time, asset, level, msg string) Record {
	return Record{Time: t, Assets: []string{asset}, Sender: "10.0.0.1", Level: level, Msg: msg}
}

func TestStoreQuery(t *testing.T) {
	s := NewStore(t.TempDir(), StoreOptions{})
	defer s.Close()
	now := time.Now()
	s.Add(rec(now.Add(-48*time.Hour), "a", "error", "alt"))
	s.Add(rec(now.Add(-3*time.Minute), "a", "info", "Port Up"))
	s.Add(rec(now.Add(-2*time.Minute), "b", "error", "Netzteil defekt"))
	s.Add(rec(now.Add(-time.Minute), "a", "error", "Lüfter defekt"))
	s.Flush(context.Background())
	q := func(f Filter) string {
		rs, _ := s.Query(context.Background(), f)
		var out []string
		for _, r := range rs {
			out = append(out, r.Msg)
		}
		return strings.Join(out, "|")
	}
	from := now.Add(-time.Hour)
	for want, f := range map[string]Filter{
		"Lüfter defekt|Netzteil defekt|Port Up":     {From: from},
		"Lüfter defekt|Netzteil defekt":             {From: from, MinLevel: "error"},
		"Netzteil defekt":                           {From: from, Text: "netzteil"},
		"Lüfter defekt|Port Up":                     {From: from, Allow: func(a []string) bool { return a[0] == "a" }},
		"Lüfter defekt":                             {From: from, Limit: 1},
		"Lüfter defekt|Netzteil defekt|Port Up|alt": {},
	} {
		if got := q(f); got != want {
			t.Errorf("%+v: %q, erwartet %q", f, got, want)
		}
	}
	if _, more := s.Query(context.Background(), Filter{From: from, Limit: 1}); !more {
		t.Error("abgeschnitten nicht gemeldet")
	}
}

func TestStoreRetentionAndSize(t *testing.T) {
	dir := t.TempDir()
	old := filepath.Join(dir, "syslog-2000-01-01-001.jsonl")
	other := filepath.Join(dir, "fremd.txt")
	os.WriteFile(old, []byte("x\n"), 0o640)
	os.WriteFile(other, []byte("x\n"), 0o640)
	s := NewStore(dir, StoreOptions{MaxBytes: 20_000, SegmentBytes: 4_000})
	defer s.Close()
	for i := range 400 {
		s.Add(rec(time.Now(), "a", "info", strings.Repeat("m", 100)))
		if i%50 == 0 {
			s.Flush(context.Background())
		}
	}
	s.Flush(context.Background())
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Error("alte Datei nicht gelöscht")
	}
	if _, err := os.Stat(other); err != nil {
		t.Error("fremde Datei gelöscht")
	}
	if n := s.Size(); n > 20_000 || n == 0 {
		t.Errorf("Größe %d", n)
	}
}

func TestStoreUnwritable(t *testing.T) {
	// statt eines Ordners eine Datei: Schreiben schlägt fehl, Add blockiert nie
	p := filepath.Join(t.TempDir(), "x")
	os.WriteFile(p, nil, 0o640)
	s := NewStore(p, StoreOptions{Queue: 4})
	done := make(chan struct{})
	go func() {
		for range 5000 {
			s.Add(rec(time.Now(), "a", "info", "x"))
		}
		s.Flush(context.Background())
		s.Close()
		s.Add(rec(time.Now(), "a", "info", "nach Close"))
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("blockiert")
	}
	if s.Lost() == 0 {
		t.Error("verlorene Meldungen nicht gezählt")
	}
}
