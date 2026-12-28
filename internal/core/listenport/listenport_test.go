package listenport

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// busy belegt einen freien Port auf 127.0.0.1 wirklich.
func busy(t *testing.T) (net.Listener, int) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	return l, l.Addr().(*net.TCPAddr).Port
}

func free(t *testing.T) int {
	t.Helper()
	l, p := busy(t)
	l.Close()
	return p
}

func TestCheck(t *testing.T) {
	_, used := busy(t)
	if err := Check("127.0.0.1", used, Result{}); !errors.Is(err, ErrInUse) {
		t.Fatalf("belegter Port: %v", err)
	}
	if err := Check("127.0.0.1", free(t), Result{}); err != nil {
		t.Fatalf("freier Port: %v", err)
	}
	// der eigene laufende Port gilt als frei, obwohl er belegt ist
	if err := Check("127.0.0.1", used, Result{Host: "127.0.0.1", Port: used}); err != nil {
		t.Fatalf("eigener Port: %v", err)
	}
	// fremde Adresse (TEST-NET-1) – auch beim eigenen Port
	for _, cur := range []Result{{}, {Host: "127.0.0.1", Port: used}} {
		if err := Check("192.0.2.1", used, cur); !errors.Is(err, ErrBadHost) {
			t.Fatalf("fremde Adresse (laufend %d): %v", cur.Port, err)
		}
	}
	for _, p := range []int{0, -1, 65536} {
		if err := Check("127.0.0.1", p, Result{}); !errors.Is(err, ErrRange) {
			t.Fatalf("Port %d: %v", p, err)
		}
	}
}

func TestClassifyDenied(t *testing.T) {
	for _, e := range []error{syscall.EACCES, syscall.Errno(10013)} {
		err := classify(&net.OpError{Op: "listen", Err: os.NewSyscallError("bind", e)})
		if !errors.Is(err, ErrDenied) {
			t.Fatalf("%v: %v", e, err)
		}
	}
}

func opts(port, lastOK int) Options {
	return Options{Host: "127.0.0.1", Port: port, LastOK: lastOK, Fallback: free0, Wait: 200 * time.Millisecond, Step: 20 * time.Millisecond}
}

const free0 = 0 // 0 = im Test kein fester Ersatzport

func TestOpen(t *testing.T) {
	p := free(t)
	l, res, err := Open(opts(p, 0))
	if err != nil || res.Port != p || res.Failed != 0 {
		t.Fatalf("frei: %+v %v", res, err)
	}
	l.Close()

	_, used := busy(t)
	last := free(t)
	l, res, err = Open(opts(used, last))
	if err != nil || res.Port != last || res.Failed != used || res.Reason == nil {
		t.Fatalf("letzter Port: %+v %v", res, err)
	}
	l.Close()

	// letzter Port ebenfalls belegt: Ersatzport
	_, used2 := busy(t)
	def := free(t)
	o := opts(used, used2)
	o.Fallback = def
	l, res, err = Open(o)
	if err != nil || res.Port != def || res.Failed != used {
		t.Fatalf("Ersatzport: %+v %v", res, err)
	}
	l.Close()

	// fest vorgegeben: nie ausweichen
	o = opts(used, last)
	o.Fixed = true
	o.Fallback = def
	if l, _, err = Open(o); err == nil {
		l.Close()
		t.Fatal("fester Port darf nicht ausweichen")
	} else if !errors.Is(err, ErrInUse) {
		t.Fatalf("fester Port: %v", err)
	}
}

// Unsinn in der Einstellung („abc“ wird zu 0) darf keinen Zufallsport ergeben.
func TestOpenInvalidPort(t *testing.T) {
	last := free(t)
	l, res, err := Open(opts(0, last))
	if err != nil || res.Port != last {
		t.Fatalf("%+v %v", res, err)
	}
	l.Close()
}

// Der alte Prozess hält den Port noch kurz: warten statt ausweichen.
func TestOpenWaits(t *testing.T) {
	old, used := busy(t)
	go func() { time.Sleep(150 * time.Millisecond); old.Close() }()
	o := opts(used, free(t))
	o.Wait = 3 * time.Second
	l, res, err := Open(o)
	if err != nil || res.Port != used || res.Failed != 0 {
		t.Fatalf("%+v %v", res, err)
	}
	l.Close()
}

func TestRuntimePort(t *testing.T) {
	dir := t.TempDir()
	if p := RuntimePort(dir); p != "" {
		t.Fatalf("ohne Datei: %q", p)
	}
	if err := WriteRuntimePort(dir, 9123); err != nil {
		t.Fatal(err)
	}
	if p := RuntimePort(dir); p != "9123" {
		t.Fatalf("gelesen: %q", p)
	}
	f := filepath.Join(dir, "logs", "listen-port")
	for _, bad := range []string{"", "abc", "0", "70000", "80 80", "123456789012345678"} {
		os.WriteFile(f, []byte(bad), 0o644)
		if p := RuntimePort(dir); p != "" {
			t.Fatalf("%q ergab %q", bad, p)
		}
	}
	os.Remove(f)
	os.Mkdir(f, 0o755)
	if p := RuntimePort(dir); p != "" {
		t.Fatalf("Ordner: %q", p)
	}
}

func TestCandidates(t *testing.T) {
	dir := t.TempDir()
	if c := Candidates("", dir); len(c) != 1 || c[0] != "8090" {
		t.Fatal(c)
	}
	WriteRuntimePort(dir, 9000)
	if c := Candidates("443", dir); len(c) != 2 || c[0] != "443" || c[1] != "9000" {
		t.Fatal(c)
	}
	if c := Candidates("9000", dir); len(c) != 1 {
		t.Fatal(c)
	}
}

// Gleicher Port, andere Adresse: Dort kann schon ein anderes Programm lauschen.
func TestCheckOtherAddressSamePort(t *testing.T) {
	_, p := busy(t)
	own := Result{Host: "127.0.0.1", Port: p}
	if err := Check("0.0.0.0", p, own); err != nil {
		t.Fatalf("alle Adressen, nichts belegt: %v", err)
	}
	var ip string
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil && !n.IP.IsLoopback() && !n.IP.IsLinkLocalUnicast() {
			ip = n.IP.String()
			break
		}
	}
	if ip == "" {
		t.Skip("nur Loopback vorhanden")
	}
	other, err := net.Listen("tcp", Addr(ip, p))
	if err != nil {
		t.Skipf("Port auf %s nicht frei: %v", ip, err)
	}
	defer other.Close()
	for _, next := range []string{ip, "0.0.0.0", ""} {
		if err := Check(next, p, own); !errors.Is(err, ErrInUse) {
			t.Errorf("%q: %v", next, err)
		}
	}
	if err := Check("127.0.0.1", p, Result{Host: "0.0.0.0", Port: p}); err != nil {
		t.Errorf("von allen Adressen auf eine: %v", err)
	}
}
