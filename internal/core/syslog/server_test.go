package syslog

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestReadFrame(t *testing.T) {
	long := strings.Repeat("x", MaxLine+500)
	in := "<11>a\n<12>b\x00" + "5 <13>c" + "<14>d\r\n" + long + "\n" + fmt.Sprintf("%d <1>%s", len(long)+3, long) + "2026-12-26 Zeile\n\n<15>ende"
	br := bufio.NewReader(strings.NewReader(in))
	var got []string
	for {
		b, err := readFrame(br)
		if len(b) > 0 {
			got = append(got, string(b))
		}
		if err != nil {
			if err != io.EOF {
				t.Fatal(err)
			}
			break
		}
	}
	want := []string{"<11>a", "<12>b", "<13>c", "<14>d", long[:MaxLine], ("<1>" + long)[:MaxLine], "2026-12-26 Zeile", "<15>ende"}
	if len(got) != len(want) {
		t.Fatalf("%d Meldungen: %.60q", len(got), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("%d: %.40q statt %.40q", i, got[i], want[i])
		}
	}
	// absurde Längenangabe: Verbindung beenden
	if _, err := readFrame(bufio.NewReader(strings.NewReader("9999999 <1>x"))); err == nil {
		t.Error("Längenangabe nicht abgelehnt")
	}
}

func TestLimiter(t *testing.T) {
	l := newLimiter(10, 3)
	now := time.Unix(1000, 0)
	a, b := netip.MustParseAddr("10.0.0.1"), netip.MustParseAddr("10.0.0.2")
	n := 0
	for range 10 {
		if l.allow(a, now) {
			n++
		}
	}
	if n != 3 || !l.allow(b, now) {
		t.Fatalf("Vorrat: %d", n)
	}
	if !l.allow(a, now.Add(150*time.Millisecond)) || l.allow(a, now.Add(160*time.Millisecond)) {
		t.Fatal("Nachfüllen")
	}
}

type got struct {
	mu sync.Mutex
	m  []Record
}

func (g *got) add(r Record) { g.mu.Lock(); g.m = append(g.m, r); g.mu.Unlock() }
func (g *got) wait(t *testing.T, n int) []Record {
	t.Helper()
	for range 300 {
		g.mu.Lock()
		if len(g.m) >= n {
			out := append([]Record(nil), g.m...)
			g.mu.Unlock()
			return out
		}
		g.mu.Unlock()
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("keine %d Meldungen", n)
	return nil
}

func testServer(t *testing.T, cfg ServerConfig) *Server {
	t.Helper()
	cfg.Addr = "127.0.0.1:0"
	s, err := Listen(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s
}

func known(ids ...string) func(netip.Addr) []string {
	return func(a netip.Addr) []string {
		if a.String() == "127.0.0.1" {
			return ids
		}
		return nil
	}
}

func TestServerUDPAndTCP(t *testing.T) {
	g := &got{}
	s := testServer(t, ServerConfig{Lookup: known("asset-1"), Sink: g.add})
	u, err := net.Dial("udp", s.UDPAddr())
	if err != nil {
		t.Fatal(err)
	}
	defer u.Close()
	u.Write([]byte("<11>Dec 26 09:59:58 sw01 sshd: udp password=geheim123"))
	r := g.wait(t, 1)[0]
	if r.Level != "error" || r.Host != "sw01" || r.Sender != "127.0.0.1" || len(r.Assets) != 1 || r.Assets[0] != "asset-1" {
		t.Fatalf("%+v", r)
	}
	if strings.Contains(r.Msg, "geheim123") {
		t.Fatal("Kennwort im Klartext gespeichert")
	}
	c, err := net.Dial("tcp", s.TCPAddr())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.Write([]byte("<14>tcp eins\n11 <14>tcp zwei"))
	rs := g.wait(t, 3)
	if rs[1].Msg != "tcp eins" || rs[2].Msg != "tcp zw" && rs[2].Msg != "tcp zwe" {
		t.Fatalf("%q %q", rs[1].Msg, rs[2].Msg)
	}
}

func TestServerDropsUnknown(t *testing.T) {
	g := &got{}
	s := testServer(t, ServerConfig{Lookup: func(netip.Addr) []string { return nil }, Sink: g.add})
	u, _ := net.Dial("udp", s.UDPAddr())
	defer u.Close()
	u.Write([]byte("<11>fremd"))
	c, _ := net.Dial("tcp", s.TCPAddr())
	defer c.Close()
	c.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, err := c.Read(make([]byte, 1)); err == nil {
		t.Fatal("unbekannte TCP-Verbindung nicht geschlossen")
	}
	for range 300 {
		if s.Stats().Unknown >= 2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if st := s.Stats(); st.Unknown != 2 || st.Accepted != 0 || len(g.m) != 0 {
		t.Fatalf("%+v %v", st, g.m)
	}
}

func TestServerLimits(t *testing.T) {
	g := &got{}
	s := testServer(t, ServerConfig{Lookup: known("a"), Sink: g.add, Rate: 0.001, Burst: 2, MaxConnsPerSender: 1, Idle: 300 * time.Millisecond})
	c, _ := net.Dial("tcp", s.TCPAddr())
	defer c.Close()
	c.Write([]byte("<14>1\n<14>2\n<14>3\n<14>4\n"))
	g.wait(t, 2)
	// zweite Verbindung desselben Absenders wird abgewiesen
	c2, _ := net.Dial("tcp", s.TCPAddr())
	defer c2.Close()
	c2.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := c2.Read(make([]byte, 1)); err == nil {
		t.Fatal("zweite Verbindung nicht geschlossen")
	} else if ne, ok := err.(net.Error); ok && ne.Timeout() {
		t.Fatal("zweite Verbindung blieb offen")
	}
	// Lesefrist: stille Verbindung wird beendet
	c.SetReadDeadline(time.Now().Add(3 * time.Second))
	_, err := c.Read(make([]byte, 1))
	if ne, ok := err.(net.Error); err == nil || ok && ne.Timeout() {
		t.Fatalf("Lesefrist: %v", err)
	}
	if st := s.Stats(); st.Accepted != 2 || st.Limited != 2 {
		t.Fatalf("%+v", st)
	}
}

func TestListenBusyPort(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if s, err := Listen(ServerConfig{Addr: l.Addr().String()}); err == nil {
		s.Close()
		t.Fatal("belegter Port ohne Fehler")
	}
}
