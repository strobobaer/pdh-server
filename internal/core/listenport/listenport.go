// Package listenport schützt den Port des PDH: vor dem Speichern prüfen, beim Start notfalls
// ausweichen und den tatsächlich benutzten Port für Update-Agent und pdh-ha hinterlegen.
package listenport

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Default: Port des PDH ohne eigene Einstellung.
const Default = 8090

var (
	ErrRange   = errors.New("port außerhalb von 1 bis 65535")
	ErrInUse   = errors.New("port ist schon belegt")
	ErrDenied  = errors.New("port darf nicht geöffnet werden")
	ErrBadHost = errors.New("adresse gehört nicht zu diesem server")
)

// classify ordnet die Fehler von net.Listen ein (Unix- und Windows-Nummern).
func classify(err error) error {
	if err == nil {
		return nil
	}
	var dns *net.DNSError
	if errors.As(err, &dns) {
		return fmt.Errorf("%w: %v", ErrBadHost, err)
	}
	var n syscall.Errno
	if errors.As(err, &n) {
		switch {
		case errors.Is(n, syscall.EADDRINUSE) || n == 10048:
			return fmt.Errorf("%w: %v", ErrInUse, err)
		case errors.Is(n, syscall.EACCES) || n == 10013:
			return fmt.Errorf("%w: %v", ErrDenied, err)
		case errors.Is(n, syscall.EADDRNOTAVAIL) || n == 10049:
			return fmt.Errorf("%w: %v", ErrBadHost, err)
		}
	}
	return err
}

// Addr: Adresse zum Lauschen; „[::1]“ und „::1“ sind gleich.
func Addr(host string, port int) string {
	return net.JoinHostPort(clean(host), strconv.Itoa(port))
}

func listen(host string, port int) (net.Listener, error) {
	l, err := net.Listen("tcp", Addr(host, port))
	return l, classify(err)
}

// Check: Kann das PDH hier lauschen? current ist, worauf es gerade selbst lauscht (Port 0 = nichts);
// das gilt als frei. Kommen mit einer anderen Adresse weitere dazu, müssen sie auf dem Port frei sein.
func Check(host string, port int, current Result) error {
	if port < 1 || port > 65535 {
		return ErrRange
	}
	if port != current.Port {
		return try(host, port)
	}
	if err := try(host, 0); err != nil { // irgendein freier Port: prüft nur die Adresse
		return err
	}
	own, next := strings.Replace(clean(current.Host), "localhost", "127.0.0.1", 1), clean(host)
	if own == next || wildcard(own) {
		return nil
	}
	if !wildcard(next) {
		return try(next, port)
	}
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return err
	}
	for _, a := range addrs {
		n, ok := a.(*net.IPNet)
		if !ok || n.IP.IsLinkLocalUnicast() || n.IP.String() == own || (next == "0.0.0.0" && n.IP.To4() == nil) {
			continue
		}
		if err := try(n.IP.String(), port); errors.Is(err, ErrInUse) {
			return err
		}
	}
	return nil
}

func try(host string, port int) error {
	l, err := listen(host, port)
	if err != nil {
		return err
	}
	return l.Close()
}

func clean(host string) string { return strings.Trim(strings.TrimSpace(host), "[]") }

func wildcard(host string) bool { return host == "" || host == "0.0.0.0" || host == "::" }

// Options für Open.
type Options struct {
	Host       string
	Port       int           // eingestellter Port
	Fixed      bool          // von außen vorgegeben (Umgebung): nie ausweichen
	LastOK     int           // zuletzt funktionierender Port (0 = unbekannt)
	Fallback   int           // letzter Ersatz (0 = keiner)
	Wait, Step time.Duration // so lange wird ein belegter Port erneut versucht
}

// Result: Failed ist der eingestellte Port, wenn ausgewichen wurde (sonst 0).
type Result struct {
	Host   string
	Port   int
	Failed int
	Reason error
}

// openWait versucht es bei „belegt“ erneut – nach einem Neustart hält der alte Prozess den Port
// noch kurz. Andere Fehler ändern sich nicht durch Warten.
func openWait(host string, port int, wait, step time.Duration) (net.Listener, error) {
	end := time.Now().Add(wait)
	for {
		l, err := listen(host, port)
		if err == nil || !errors.Is(err, ErrInUse) || !time.Now().Before(end) {
			return l, err
		}
		time.Sleep(step)
	}
}

// Open öffnet den eingestellten Port, sonst den zuletzt funktionierenden, sonst den Ersatzport.
func Open(o Options) (net.Listener, Result, error) {
	var l net.Listener
	err := ErrRange // 0 hieße sonst „irgendein Port“
	if o.Port >= 1 && o.Port <= 65535 {
		l, err = openWait(o.Host, o.Port, o.Wait, o.Step)
	}
	if err == nil {
		return l, Result{Host: o.Host, Port: o.Port}, nil
	}
	if o.Fixed || errors.Is(err, ErrBadHost) {
		return nil, Result{}, err
	}
	for _, p := range []int{o.LastOK, o.Fallback} {
		if p < 1 || p > 65535 || p == o.Port {
			continue
		}
		if l, e := openWait(o.Host, p, o.Wait/5, o.Step); e == nil {
			return l, Result{Host: o.Host, Port: p, Failed: o.Port, Reason: err}, nil
		}
	}
	return nil, Result{}, err
}

var (
	mu     sync.RWMutex
	active Result
)

// SetActive merkt sich, worauf dieser Prozess lauscht.
func SetActive(r Result) {
	mu.Lock()
	defer mu.Unlock()
	active = r
}

// Active: laufender Port und ggf. Ausweichen (Port 0 = noch nicht bekannt, z. B. in Tests).
func Active() Result {
	mu.RLock()
	defer mu.RUnlock()
	return active
}

// runtimeFile liegt unter dem Arbeitsordner des PDH; logs/ ist in Git ausgenommen.
func runtimeFile(dir string) string { return filepath.Join(dir, "logs", "listen-port") }

// WriteRuntimePort hinterlegt den tatsächlich benutzten Port für Update-Agent und pdh-ha.
func WriteRuntimePort(dir string, port int) error {
	f := runtimeFile(dir)
	if err := os.MkdirAll(filepath.Dir(f), 0o750); err != nil {
		return err
	}
	return os.WriteFile(f, []byte(strconv.Itoa(port)+"\n"), 0o644)
}

// ClearRuntimePort entfernt die Angabe des vorigen Laufs: Solange das PDH startet, gilt nur der eingestellte Port.
func ClearRuntimePort(dir string) { _ = os.Remove(runtimeFile(dir)) }

// RuntimePort liest die Datei ("" = fehlt oder unbrauchbar). Der Agent läuft als root, die Datei
// gehört dem Dienstbenutzer: nur eine kleine normale Datei, nur eine Portnummer.
func RuntimePort(dir string) string {
	f := runtimeFile(dir)
	if st, err := os.Lstat(f); err != nil || !st.Mode().IsRegular() || st.Size() > 16 {
		return ""
	}
	b, err := os.ReadFile(f)
	if err != nil {
		return ""
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || n < 1 || n > 65535 {
		return ""
	}
	return strconv.Itoa(n)
}

// Candidates: Ports, unter denen ein Prüfer /health sucht – zuerst der eingestellte, dann der
// zuletzt hinterlegte.
func Candidates(configured, dir string) []string {
	if configured == "" {
		configured = strconv.Itoa(Default)
	}
	out := []string{configured}
	if p := RuntimePort(dir); p != "" && p != configured {
		out = append(out, p)
	}
	return out
}
