// Package cachetest enthält einen Valkey aus dem Speicher für Tests (AUTH, PING, GET, SET PX/NX, DEL, INFO).
// Nur für Tests: Es gibt Hebel, um Ausfall, Langsamkeit und Fehler nachzustellen.
package cachetest

import (
	"bufio"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Fake ist ein kleiner Valkey-Ersatz auf 127.0.0.1.
type Fake struct {
	ln       net.Listener
	mu       sync.Mutex
	data     map[string]string
	exp      map[string]time.Time
	Password string
	Down     atomic.Bool  // trennt jede Verbindung sofort
	Delay    atomic.Int64 // Verzögerung je Antwort in ns
	Cmds     atomic.Int64 // Zahl der empfangenen Befehle
	DenyDel  atomic.Bool  // DEL antwortet mit Fehler
}

// New startet den Ersatz; er endet mit dem Test.
func New(t testing.TB) *Fake {
	t.Helper()
	return NewOn(t, "tcp", "127.0.0.1:0")
}

// NewOn startet den Ersatz auf einem frei wählbaren Netz (tcp oder unix mit Dateipfad).
func NewOn(t testing.TB, network, addr string) *Fake {
	t.Helper()
	ln, err := net.Listen(network, addr)
	if err != nil {
		t.Fatal(err)
	}
	f := &Fake{ln: ln, data: map[string]string{}, exp: map[string]time.Time{}}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go f.serve(c)
		}
	}()
	t.Cleanup(func() { _ = ln.Close() })
	return f
}

// Addr: host:port.
func (f *Fake) Addr() string { return f.ln.Addr().String() }

// Get liest direkt aus dem Speicher des Ersatzes.
func (f *Fake) Get(k string) (string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if e, ok := f.exp[k]; ok && time.Now().After(e) {
		delete(f.data, k)
		delete(f.exp, k)
	}
	v, ok := f.data[k]
	return v, ok
}

// Keys: alle Schlüssel (für Prüfungen der Schlüsselnamen).
func (f *Fake) Keys() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, 0, len(f.data))
	for k := range f.data {
		out = append(out, k)
	}
	return out
}

// Flush leert den Speicher (wie ein Neustart von Valkey ohne Speichern).
func (f *Fake) Flush() {
	f.mu.Lock()
	f.data, f.exp = map[string]string{}, map[string]time.Time{}
	f.mu.Unlock()
}

func (f *Fake) serve(c net.Conn) {
	defer c.Close()
	br := bufio.NewReader(c)
	authed := f.Password == ""
	for {
		args, err := readCmd(br)
		if err != nil {
			return
		}
		if f.Down.Load() {
			return
		}
		f.Cmds.Add(1)
		if d := f.Delay.Load(); d > 0 {
			time.Sleep(time.Duration(d))
		}
		cmd := strings.ToUpper(args[0])
		if cmd == "AUTH" {
			if args[len(args)-1] == f.Password {
				authed = true
				_, _ = c.Write([]byte("+OK\r\n"))
			} else {
				_, _ = c.Write([]byte("-WRONGPASS invalid\r\n"))
			}
			continue
		}
		if !authed {
			_, _ = c.Write([]byte("-NOAUTH Authentication required.\r\n"))
			continue
		}
		switch cmd {
		case "PING":
			_, _ = c.Write([]byte("+PONG\r\n"))
		case "GET":
			if v, ok := f.Get(args[1]); ok {
				_, _ = c.Write([]byte("$" + strconv.Itoa(len(v)) + "\r\n" + v + "\r\n"))
			} else {
				_, _ = c.Write([]byte("$-1\r\n"))
			}
		case "SET":
			f.mu.Lock()
			nx := false
			var life time.Duration
			for i := 3; i < len(args); i++ {
				switch strings.ToUpper(args[i]) {
				case "NX":
					nx = true
				case "PX", "EX":
					if i+1 < len(args) {
						n, _ := strconv.Atoi(args[i+1])
						if strings.ToUpper(args[i]) == "EX" {
							life = time.Duration(n) * time.Second
						} else {
							life = time.Duration(n) * time.Millisecond
						}
						i++
					}
				}
			}
			if nx {
				if _, had := f.data[args[1]]; had {
					f.mu.Unlock()
					_, _ = c.Write([]byte("$-1\r\n"))
					continue
				}
			}
			f.data[args[1]] = args[2]
			delete(f.exp, args[1])
			if life > 0 {
				f.exp[args[1]] = time.Now().Add(life)
			}
			f.mu.Unlock()
			_, _ = c.Write([]byte("+OK\r\n"))
		case "DEL":
			if f.DenyDel.Load() {
				_, _ = c.Write([]byte("-ERR no\r\n"))
				continue
			}
			f.mu.Lock()
			_, had := f.data[args[1]]
			delete(f.data, args[1])
			f.mu.Unlock()
			if had {
				_, _ = c.Write([]byte(":1\r\n"))
			} else {
				_, _ = c.Write([]byte(":0\r\n"))
			}
		case "INFO":
			body := "# Server\r\nvalkey_version:8.0.1\r\nrole:master\r\nused_memory:1048576\r\nmaxmemory:67108864\r\nmaxmemory_policy:allkeys-lru\r\nevicted_keys:7\r\nkeyspace_hits:30\r\nkeyspace_misses:10\r\n# Keyspace\r\ndb0:keys=3,expires=3\r\n"
			_, _ = c.Write([]byte("$" + strconv.Itoa(len(body)) + "\r\n" + body + "\r\n"))
		default:
			_, _ = c.Write([]byte("-ERR unknown command\r\n"))
		}
	}
}

func readLine(br *bufio.Reader) (string, error) {
	line, err := br.ReadString('\n')
	if err != nil {
		return "", err
	}
	return strings.TrimRight(line, "\r\n"), nil
}

func readCmd(br *bufio.Reader) ([]string, error) {
	line, err := readLine(br)
	if err != nil {
		return nil, err
	}
	n, _ := strconv.Atoi(line[1:])
	out := make([]string, 0, n)
	for i := 0; i < n; i++ {
		l, err := readLine(br)
		if err != nil {
			return nil, err
		}
		sz, _ := strconv.Atoi(l[1:])
		buf := make([]byte, sz+2)
		for read := 0; read < len(buf); {
			m, err := br.Read(buf[read:])
			read += m
			if err != nil {
				return nil, err
			}
		}
		out = append(out, string(buf[:sz]))
	}
	return out, nil
}

// Evict entfernt einen Schlüssel (wie eine Verdrängung durch allkeys-lru).
func (f *Fake) Evict(k string) {
	f.mu.Lock()
	delete(f.data, k)
	delete(f.exp, k)
	f.mu.Unlock()
}

// HasExpiry: hat irgendein Schluessel mit dem Namensende eine Ablaufzeit?
func (f *Fake) HasExpiry(suffix string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for k := range f.data {
		if strings.HasSuffix(k, suffix) {
			if _, ok := f.exp[k]; ok {
				return true
			}
		}
	}
	return false
}
