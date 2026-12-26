package syslog

import (
	"bufio"
	"errors"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"pdh/pkg/redact"
)

// limiter: Vorrat je Absender (Token Bucket). Es kommen nur bekannte Absender hinein, die Liste bleibt klein.
type limiter struct {
	mu          sync.Mutex
	rate, burst float64
	m           map[netip.Addr]*bucket
}

type bucket struct {
	tokens float64
	at     time.Time
}

func newLimiter(rate float64, burst int) *limiter {
	return &limiter{rate: rate, burst: float64(burst), m: map[netip.Addr]*bucket{}}
}

func (l *limiter) allow(a netip.Addr, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	b := l.m[a]
	if b == nil {
		if len(l.m) >= 10000 {
			clear(l.m)
		}
		b = &bucket{tokens: l.burst, at: now}
		l.m[a] = b
	}
	b.tokens = min(l.burst, b.tokens+now.Sub(b.at).Seconds()*l.rate)
	b.at = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

// ServerConfig: Lookup liefert die IT-Assets zu einer Absenderadresse (leer = unbekannt, wird verworfen).
type ServerConfig struct {
	Addr              string
	Lookup            func(netip.Addr) []string
	Sink              func(Record)
	Rate              float64       // Meldungen je Sekunde und Absender (Vorgabe 50)
	Burst             int           // kurzzeitig mehr (Vorgabe 500)
	MaxConns          int           // TCP-Verbindungen zugleich (Vorgabe 256)
	MaxConnsPerSender int           // davon je Absender (Vorgabe 4)
	Idle              time.Duration // Lesefrist zwischen zwei Meldungen (Vorgabe 10 min)
	FrameTimeout      time.Duration // eine begonnene TCP-Meldung muss in dieser Zeit vollständig sein (Vorgabe 30 s)
}

// Stats: nur Zähler – von verworfenen Meldungen wird nichts aufgehoben.
type Stats struct {
	Accepted, Unknown, Limited, Refused int64
	Last                                time.Time
}

type Server struct {
	cfg                                 ServerConfig
	udp                                 *net.UDPConn
	tcp                                 net.Listener
	lim                                 *limiter
	accepted, unknown, limited, refused atomic.Int64
	last                                atomic.Int64

	mu     sync.Mutex
	conns  map[net.Conn]netip.Addr
	closed bool
	wg     sync.WaitGroup
}

// Listen öffnet UDP und TCP. Geht eines von beiden nicht, wird nichts offen gelassen.
func Listen(cfg ServerConfig) (*Server, error) {
	if cfg.Rate <= 0 {
		cfg.Rate = 50
	}
	if cfg.Burst <= 0 {
		cfg.Burst = 500
	}
	if cfg.MaxConns <= 0 {
		cfg.MaxConns = 256
	}
	if cfg.MaxConnsPerSender <= 0 {
		cfg.MaxConnsPerSender = 4
	}
	if cfg.Idle <= 0 {
		cfg.Idle = 10 * time.Minute
	}
	if cfg.FrameTimeout <= 0 {
		cfg.FrameTimeout = 30 * time.Second
	}
	ua, err := net.ResolveUDPAddr("udp", cfg.Addr)
	if err != nil {
		return nil, err
	}
	u, err := net.ListenUDP("udp", ua)
	if err != nil {
		return nil, err
	}
	t, err := net.Listen("tcp", cfg.Addr)
	if err != nil {
		u.Close()
		return nil, err
	}
	_ = u.SetReadBuffer(4 << 20)
	s := &Server{cfg: cfg, udp: u, tcp: t, lim: newLimiter(cfg.Rate, cfg.Burst), conns: map[net.Conn]netip.Addr{}}
	s.wg.Add(2)
	go s.serveUDP()
	go s.serveTCP()
	return s, nil
}

func (s *Server) UDPAddr() string { return s.udp.LocalAddr().String() }
func (s *Server) TCPAddr() string { return s.tcp.Addr().String() }

func (s *Server) Stats() Stats {
	st := Stats{Accepted: s.accepted.Load(), Unknown: s.unknown.Load(), Limited: s.limited.Load(), Refused: s.refused.Load()}
	if n := s.last.Load(); n != 0 {
		st.Last = time.Unix(0, n)
	}
	return st
}

// Close beendet den Empfang und wartet auf die laufenden Verbindungen.
func (s *Server) Close() {
	s.mu.Lock()
	s.closed = true
	for c := range s.conns {
		c.Close()
	}
	s.mu.Unlock()
	s.udp.Close()
	s.tcp.Close()
	s.wg.Wait()
}

func (s *Server) lookup(a netip.Addr) []string {
	if s.cfg.Lookup == nil {
		return nil
	}
	return s.cfg.Lookup(a)
}

func (s *Server) accept(a netip.Addr, assets []string, raw []byte) {
	now := time.Now()
	if !s.lim.allow(a, now) {
		s.limited.Add(1)
		return
	}
	m := Parse(raw, now)
	if m.Text == "" && m.App == "" {
		return
	}
	s.accepted.Add(1)
	s.last.Store(now.UnixNano())
	if s.cfg.Sink != nil {
		s.cfg.Sink(Record{Time: now, Assets: assets, Sender: a.String(), Level: Level(m.Severity),
			Host: redact.Device(m.Host), App: redact.Device(m.App), Msg: redact.Device(m.Text), DeviceTime: m.DeviceTime})
	}
}

// guard: ein Fehler beim Verarbeiten darf das PDH nie mitreißen.
func guard() { _ = recover() }

func (s *Server) serveUDP() {
	defer s.wg.Done()
	buf := make([]byte, 65536)
	for {
		n, from, err := s.udp.ReadFromUDPAddrPort(buf)
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			time.Sleep(50 * time.Millisecond)
			continue
		}
		a := from.Addr().Unmap().WithZone("")
		assets := s.lookup(a)
		if len(assets) == 0 {
			s.unknown.Add(1)
			continue
		}
		func() {
			defer guard()
			s.accept(a, assets, buf[:n])
		}()
	}
}

func (s *Server) serveTCP() {
	defer s.wg.Done()
	for {
		c, err := s.tcp.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			time.Sleep(50 * time.Millisecond)
			continue
		}
		ap, err := netip.ParseAddrPort(c.RemoteAddr().String())
		a := ap.Addr().Unmap().WithZone("")
		if err != nil || len(s.lookup(a)) == 0 {
			s.unknown.Add(1)
			c.Close()
			continue
		}
		if !s.track(c, a) {
			s.refused.Add(1)
			c.Close()
			continue
		}
		go s.serveConn(c, a)
	}
}

func (s *Server) track(c net.Conn, a netip.Addr) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, x := range s.conns {
		if x == a {
			n++
		}
	}
	if s.closed || len(s.conns) >= s.cfg.MaxConns || n >= s.cfg.MaxConnsPerSender {
		return false
	}
	s.conns[c] = a
	s.wg.Add(1)
	return true
}

func (s *Server) serveConn(c net.Conn, a netip.Addr) {
	defer s.wg.Done()
	defer func() {
		s.mu.Lock()
		delete(s.conns, c)
		s.mu.Unlock()
		c.Close()
	}()
	defer guard()
	br := bufio.NewReaderSize(c, 4096)
	// die Leerlauffrist beginnt nur nach einer vollständigen Meldung neu, nicht bei Trennzeichen
	idle := time.Now().Add(s.cfg.Idle)
	for {
		_ = c.SetReadDeadline(idle)
		b, err := br.Peek(1)
		if err != nil {
			return
		}
		// Zeilenende oder Nullbyte nach einer Meldung mit Längenangabe: noch keine neue Meldung
		if b[0] == '\r' || b[0] == '\n' || b[0] == 0 {
			_, _ = br.Discard(1)
			continue
		}
		_ = c.SetReadDeadline(time.Now().Add(min(s.cfg.Idle, s.cfg.FrameTimeout)))
		raw, err := readFrame(br)
		if len(raw) > 0 {
			assets := s.lookup(a) // ein gelöschtes oder außer Dienst gestelltes Gerät verliert auch die offene Verbindung
			if len(assets) == 0 {
				s.unknown.Add(1)
				return
			}
			s.accept(a, assets, raw)
			idle = time.Now().Add(s.cfg.Idle)
		}
		if err != nil {
			return
		}
	}
}
