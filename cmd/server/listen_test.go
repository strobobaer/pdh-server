package main

import (
	"net"
	"testing"
	"time"

	"pdh/internal/core/listenport"
)

type memPort struct{ v int }

func (m *memPort) load() int  { return m.v }
func (m *memPort) save(p int) { m.v = p }

func TestOpenServerPort(t *testing.T) {
	t.Cleanup(func() { listenport.SetActive(listenport.Result{}) })
	dir := t.TempDir()
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	good := probe.Addr().(*net.TCPAddr).Port
	probe.Close()

	st := &memPort{}
	l, err := openServerPort("127.0.0.1", good, false, st, dir, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	l.Close()
	if st.v != good || listenport.Active().Port != good || listenport.Active().Failed != 0 {
		t.Fatalf("merken: %d %+v", st.v, listenport.Active())
	}

	other, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	used := other.Addr().(*net.TCPAddr).Port

	l, err = openServerPort("127.0.0.1", used, false, st, dir, 100*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	r := listenport.Active()
	if r.Port != good || r.Failed != used || st.v != good {
		t.Fatalf("ausweichen: %+v, gemerkt %d", r, st.v)
	}
	if p := listenport.RuntimePort(dir); p == "" || p != portText(good) {
		t.Fatalf("port-datei: %q", p)
	}

	if l2, err := openServerPort("127.0.0.1", used, true, st, dir, 100*time.Millisecond); err == nil {
		l2.Close()
		t.Fatal("Port aus der Umgebung darf nicht ausweichen")
	}
	if p := listenport.RuntimePort(dir); p != "" {
		t.Fatalf("Port-Datei des vorigen Laufs steht noch da: %q", p)
	}

	// Der Port dieses Servers geht dem aus der (gespiegelten) Datenbank vor.
	l.Close()
	if err := listenport.WriteRuntimePort(dir, good); err != nil {
		t.Fatal(err)
	}
	l3, err := openServerPort("127.0.0.1", used, false, &memPort{v: used + 1}, dir, 100*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	defer l3.Close()
	if p := listenport.Active().Port; p != good {
		t.Fatalf("eigener letzter Port %d, genommen %d", good, p)
	}
}
