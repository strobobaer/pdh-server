package cache

// Kleiner RESP2-Client für Valkey (und jeden Redis-kompatiblen Dienst).
//
// Warum selbst geschrieben: Das PDH braucht nur wenige Befehle (AUTH, PING, GET, SET, DEL, INFO). Ein eigener Client hält die
// Abhängigkeiten klein, kennt ein Zeitbudget je Aufruf und kann nirgends versehentlich Befehle wie FLUSHALL, KEYS oder
// CONFIG senden. Nur dieses Paket spricht mit Valkey (Wächter: TestOnlyCachePackageTalksToValkey).
//
// Zielrichtlinie bei JEDEM Verbindungsaufbau: Der Name wird aufgelöst, jede Adresse geprüft, und es wird genau die
// geprüfte Adresse verbunden (kein Rebinding zwischen Prüfung und Verbindung). Nicht erlaubt sind unbestimmte, Multicast-,
// Link-local- (169.254.0.0/16 samt Metadaten-Adresse, fe80::/10) und – außer im lokalen Modus – Loopback-Adressen. Klartext
// nur im lokalen Modus und nur zu Loopback; sonst ist TLS Pflicht.

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	maxBulk     = 1 << 20 // größter Wert, den der Client liest
	maxLine     = 512     // längste Textzeile einer Antwort
	maxArray    = 256     // Elemente je Array
	maxDepth    = 3       // Verschachtelung
	maxTotal    = 4 << 20 // Gesamtgröße einer Antwort
	poolSize    = 4
	dialTimeout = 300 * time.Millisecond
)

// Feste Fehler (nie rohe Texte des Dienstes in Oberfläche oder Protokoll).
var (
	ErrTarget   = errors.New("Ziel nicht zulässig")
	ErrPlain    = errors.New("Klartext nur zu 127.0.0.1 im lokalen Modus – sonst ist TLS Pflicht")
	ErrAuth     = errors.New("Anmeldung am Zwischenspeicher abgewiesen")
	ErrProtocol = errors.New("Unerwartete Antwort des Zwischenspeichers")
)

// respError: eine Fehlerantwort des Dienstes (die Verbindung bleibt brauchbar). Der Text bleibt intern.
type respError string

func (e respError) Error() string { return string(e) }

// IsServerError: Antwort des Dienstes mit „-ERR …“ (nicht: Verbindungsfehler).
func IsServerError(err error) bool {
	var re respError
	return errors.As(err, &re)
}

type conn struct {
	c  net.Conn
	br *bufio.Reader
}

type client struct {
	addr, user, pass string
	socket           string // lokaler Modus: Unix-Socket statt TCP
	useTLS           bool
	allowLoopback    bool
	opTimeout        time.Duration
	pool             chan *conn
	mu               sync.Mutex // schützt nur closed – nie während Netzzugriffen gehalten
	closed           bool
}

func newClient(cfg Config) *client {
	return &client{socket: cfg.Socket, addr: cfg.Addr, user: cfg.User, pass: cfg.Password, useTLS: cfg.TLS, allowLoopback: cfg.AllowLoopback,
		opTimeout: cfg.OpTimeout, pool: make(chan *conn, poolSize)}
}

func (c *client) close() {
	c.mu.Lock()
	c.closed = true
	c.mu.Unlock()
	for {
		select {
		case cn := <-c.pool:
			_ = cn.c.Close()
		default:
			return
		}
	}
}

// targetAllowed prüft eine aufgelöste Adresse gegen die Zielrichtlinie.
func targetAllowed(a netip.Addr, allowLoopback bool) bool {
	a = a.Unmap()
	switch {
	case !a.IsValid(), a.IsUnspecified(), a.IsMulticast(), a.IsLinkLocalUnicast(), a.IsLinkLocalMulticast(), a.IsInterfaceLocalMulticast():
		return false
	case allowLoopback:
		return a.IsLoopback() // lokaler Modus: nur der eigene Rechner
	}
	return !a.IsLoopback()
}

// ownAddrs: alle Adressen der Netzwerkkarten dieses Servers (Variable, damit Tests sie ersetzen können).
var ownAddrs = func() map[netip.Addr]bool {
	out := map[netip.Addr]bool{}
	as, err := net.InterfaceAddrs()
	if err != nil {
		return out
	}
	for _, a := range as {
		if ipn, ok := a.(*net.IPNet); ok {
			if ip, ok := netip.AddrFromSlice(ipn.IP); ok {
				out[ip.Unmap()] = true
			}
		}
	}
	return out
}

// resolveChecked löst den Namen auf und liefert eine geprüfte Adresse. Alle Adressen müssen zulässig sein.
func resolveChecked(ctx context.Context, host string, allowLoopback bool) (netip.Addr, error) {
	var addrs []netip.Addr
	if a, err := netip.ParseAddr(host); err == nil {
		addrs = []netip.Addr{a}
	} else {
		ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		if err != nil || len(ips) == 0 {
			return netip.Addr{}, errors.New("Name nicht auflösbar")
		}
		addrs = ips
	}
	var own map[netip.Addr]bool
	if !allowLoopback {
		own = ownAddrs()
	}
	for _, a := range addrs {
		if !targetAllowed(a, allowLoopback) || own[a.Unmap()] {
			return netip.Addr{}, ErrTarget // auch die eigenen Adressen dieses Servers sind kein zulässiges Ziel
		}
	}
	return addrs[0].Unmap(), nil
}

func (c *client) dial(ctx context.Context) (*conn, error) {
	if c.socket != "" { // lokaler Modus: Unix-Socket, kein Netz, keine Namensauflösung
		d := net.Dialer{Timeout: dialTimeout}
		nc, err := d.DialContext(ctx, "unix", c.socket)
		if err != nil {
			return nil, err
		}
		return c.handshake(ctx, nc)
	}
	host, port, err := net.SplitHostPort(c.addr)
	if err != nil || host == "" {
		return nil, ErrTarget
	}
	ip, err := resolveChecked(ctx, host, c.allowLoopback)
	if err != nil {
		return nil, err
	}
	if !c.useTLS && !(c.allowLoopback && ip.IsLoopback()) {
		return nil, ErrPlain
	}
	d := net.Dialer{Timeout: dialTimeout}
	nc, err := d.DialContext(ctx, "tcp", net.JoinHostPort(ip.String(), port)) // genau die geprüfte Adresse
	if err != nil {
		return nil, err
	}
	if c.useTLS {
		tc := tls.Client(nc, &tls.Config{MinVersion: tls.VersionTLS12, ServerName: host})
		if dl, ok := ctx.Deadline(); ok {
			_ = nc.SetDeadline(dl)
		}
		if err := tc.HandshakeContext(ctx); err != nil {
			_ = nc.Close()
			return nil, err
		}
		nc = tc
	}
	return c.handshake(ctx, nc)
}

// handshake meldet sich (falls nötig) an der frisch aufgebauten Verbindung an.
func (c *client) handshake(ctx context.Context, nc net.Conn) (*conn, error) {
	cn := &conn{c: nc, br: bufio.NewReaderSize(nc, 4096)}
	if c.pass != "" || c.user != "" {
		args := []string{"AUTH"}
		if c.user != "" {
			args = append(args, c.user)
		}
		args = append(args, c.pass)
		if _, err := c.roundTrip(ctx, cn, args); err != nil {
			_ = nc.Close()
			if IsServerError(err) {
				return nil, ErrAuth
			}
			return nil, err
		}
	}
	return cn, nil
}

func (c *client) get(ctx context.Context) (*conn, error) {
	select {
	case cn := <-c.pool:
		return cn, nil
	default:
	}
	return c.dial(ctx)
}

func (c *client) put(cn *conn) {
	c.mu.Lock()
	closed := c.closed
	c.mu.Unlock()
	if closed {
		_ = cn.c.Close()
		return
	}
	select {
	case c.pool <- cn:
	default:
		_ = cn.c.Close()
	}
}

// do sendet einen Befehl. Die Frist des Kontexts ist das Gesamtbudget (Aufbau, Anmeldung, Austausch).
func (c *client) do(ctx context.Context, args ...string) (any, error) {
	cn, err := c.get(ctx)
	if err != nil {
		return nil, err
	}
	v, err := c.roundTrip(ctx, cn, args)
	if err != nil {
		if IsServerError(err) {
			c.put(cn)
		} else {
			_ = cn.c.Close()
		}
		return nil, err
	}
	c.put(cn)
	return v, nil
}

func (c *client) roundTrip(ctx context.Context, cn *conn, args []string) (any, error) {
	dl := time.Now().Add(c.opTimeout)
	if d, ok := ctx.Deadline(); ok && d.Before(dl) {
		dl = d
	}
	_ = cn.c.SetDeadline(dl)
	var b strings.Builder
	b.WriteString("*" + strconv.Itoa(len(args)) + "\r\n")
	for _, a := range args {
		b.WriteString("$" + strconv.Itoa(len(a)) + "\r\n" + a + "\r\n")
	}
	if _, err := io.WriteString(cn.c, b.String()); err != nil {
		return nil, err
	}
	return readReply(cn.br, 0)
}

// readReply liest eine Antwort mit Grenzen für Zeile, Bulk, Array, Tiefe und Gesamtgröße (4 MiB).
func readReply(br *bufio.Reader, depth int) (any, error) {
	total := 0
	return readReplyB(br, depth, &total)
}

// readLine liest eine Zeile mit Längengrenze.
func readLine(br *bufio.Reader, total *int) (string, error) {
	var sb strings.Builder
	for {
		frag, err := br.ReadSlice('\n')
		sb.Write(frag)
		if sb.Len() > maxLine || *total+sb.Len() > maxTotal {
			return "", ErrProtocol
		}
		if err == nil {
			break
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			return "", err
		}
	}
	*total += sb.Len()
	return strings.TrimRight(sb.String(), "\r\n"), nil
}

// readReplyB liest eine Antwort: string (einfach), int64, []byte (Bulk), nil (null), []any (Array), sonst Fehler.
func readReplyB(br *bufio.Reader, depth int, total *int) (any, error) {
	if depth > maxDepth {
		return nil, ErrProtocol
	}
	line, err := readLine(br, total)
	if err != nil {
		return nil, err
	}
	if line == "" {
		return nil, ErrProtocol
	}
	rest := line[1:]
	switch line[0] {
	case '+':
		return rest, nil
	case '-':
		return nil, respError(rest)
	case ':':
		n, err := strconv.ParseInt(rest, 10, 64)
		if err != nil {
			return nil, ErrProtocol
		}
		return n, nil
	case '$':
		n, err := strconv.Atoi(rest)
		if err != nil || n < -1 || n > maxBulk || *total+n > maxTotal {
			return nil, ErrProtocol
		}
		if n == -1 {
			return nil, nil
		}
		*total += n
		buf := make([]byte, n+2)
		if _, err := io.ReadFull(br, buf); err != nil {
			return nil, err
		}
		return buf[:n], nil
	case '*':
		n, err := strconv.Atoi(rest)
		if err != nil || n < -1 || n > maxArray {
			return nil, ErrProtocol
		}
		if n == -1 {
			return nil, nil
		}
		*total += n * 16 // Platz für die Elemente zählt zum gemeinsamen Byte-Budget
		if *total > maxTotal {
			return nil, ErrProtocol
		}
		out := make([]any, 0, n)
		for i := 0; i < n; i++ {
			v, err := readReplyB(br, depth+1, total)
			if err != nil && !IsServerError(err) {
				return nil, err
			}
			out = append(out, v)
		}
		return out, nil
	}
	return nil, ErrProtocol
}
