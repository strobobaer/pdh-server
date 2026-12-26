package syslog

import (
	"net"
	"testing"
	"time"
)

// Zeilenenden allein halten eine Verbindung nicht offen.
func TestServerSeparatorsKeepNoConnectionAlive(t *testing.T) {
	s := testServer(t, ServerConfig{Lookup: known("a"), Idle: 300 * time.Millisecond})
	c, err := net.Dial("tcp", s.TCPAddr())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	closed := make(chan struct{})
	go func() {
		_, _ = c.Read(make([]byte, 1))
		close(closed)
	}()
	for range 20 {
		_, _ = c.Write([]byte("\n"))
		select {
		case <-closed:
			return
		case <-time.After(100 * time.Millisecond):
		}
	}
	t.Error("Verbindung blieb offen")
}
