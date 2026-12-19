package cache

// Kleiner RESP2-Client für Valkey (und jeden Redis-kompatiblen Dienst).
//
// Warum selbst geschrieben: Das PDH braucht nur sechs Befehle (AUTH, PING, GET, SET, DEL, INCR, INFO). Ein eigener
// Client hält die Abhängigkeiten klein, kennt Zeitgrenzen je Zugriff und kann nirgends versehentlich Befehle wie
// FLUSHALL, KEYS oder CONFIG senden. Nur dieses Paket spricht mit Valkey (Wächter: valkey_guard_test.go).

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	maxBulk     = 1 << 20 // größter Wert, den der Client liest
	maxArray    = 4096
	poolSize    = 4
	dialTimeout = 300 * time.Millisecond
)

// respError: eine Fehlerantwort des Dienstes (die Verbindung bleibt brauchbar).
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
	useTLS           bool
	opTimeout        time.Duration
	pool             chan *conn
	mu               sync.Mutex
	closed           bool
}

func newClient(addr, user, pass string, useTLS bool, opTimeout time.Duration) *client {
	return &client{addr: addr, user: user, pass: pass, useTLS: useTLS, opTimeout: opTimeout, pool: make(chan *conn, poolSize)}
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

func (c *client) dial(ctx context.Context) (*conn, error) {
	d := net.Dialer{Timeout: dialTimeout}
	var nc net.Conn
	var err error
	if c.useTLS {
		host, _, _ := net.SplitHostPort(c.addr)
		td := tls.Dialer{NetDialer: &d, Config: &tls.Config{MinVersion: tls.VersionTLS12, ServerName: host}}
		nc, err = td.DialContext(ctx, "tcp", c.addr)
	} else {
		nc, err = d.DialContext(ctx, "tcp", c.addr)
	}
	if err != nil {
		return nil, err
	}
	cn := &conn{c: nc, br: bufio.NewReaderSize(nc, 4096)}
	if c.pass != "" || c.user != "" {
		args := []string{"AUTH"}
		if c.user != "" {
			args = append(args, c.user)
		}
		args = append(args, c.pass)
		if _, err := c.roundTrip(ctx, cn, args); err != nil {
			_ = nc.Close()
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

// do sendet einen Befehl. Verbindungsfehler und Zeitüberschreitungen kommen als gewöhnlicher Fehler,
// Antworten „-ERR …“ als respError.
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
	return readReply(cn.br)
}

func readLine(br *bufio.Reader) (string, error) {
	line, err := br.ReadString('\n')
	if err != nil {
		return "", err
	}
	return strings.TrimRight(line, "\r\n"), nil
}

// readReply liest eine Antwort: string (einfach), int64, []byte (Bulk), nil (null), []any (Array), sonst Fehler.
func readReply(br *bufio.Reader) (any, error) {
	line, err := readLine(br)
	if err != nil {
		return nil, err
	}
	if line == "" {
		return nil, errors.New("leere Antwort")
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
			return nil, fmt.Errorf("ungültige Zahl %q", rest)
		}
		return n, nil
	case '$':
		n, err := strconv.Atoi(rest)
		if err != nil || n < -1 || n > maxBulk {
			return nil, fmt.Errorf("ungültige Länge %q", rest)
		}
		if n == -1 {
			return nil, nil
		}
		buf := make([]byte, n+2)
		if _, err := io.ReadFull(br, buf); err != nil {
			return nil, err
		}
		return buf[:n], nil
	case '*':
		n, err := strconv.Atoi(rest)
		if err != nil || n < -1 || n > maxArray {
			return nil, fmt.Errorf("ungültige Länge %q", rest)
		}
		if n == -1 {
			return nil, nil
		}
		out := make([]any, 0, n)
		for i := 0; i < n; i++ {
			v, err := readReply(br)
			if err != nil && !IsServerError(err) {
				return nil, err
			}
			out = append(out, v)
		}
		return out, nil
	}
	return nil, fmt.Errorf("unbekannte Antwort %q", line)
}
