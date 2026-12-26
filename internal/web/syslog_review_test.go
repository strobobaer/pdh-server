package web

import (
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// Lässt sich die Geräteliste länger nicht laden, gilt die alte nicht ewig weiter.
func TestSyslogStaleSenders(t *testing.T) {
	h := &Handler{}
	a := netip.MustParseAddr("10.0.0.1")
	now := time.Now()
	h.syslogSendersLoaded(map[netip.Addr][]string{a: {"x"}}, now)
	h.syslogSendersFailed(now.Add(5 * time.Minute))
	if len(h.syslogLookup(a)) != 1 {
		t.Fatal("kurzer Ausfall: Liste muss bleiben")
	}
	h.syslogSendersFailed(now.Add(11 * time.Minute))
	if len(h.syslogLookup(a)) != 0 {
		t.Fatal("alte Liste gilt weiter")
	}
}

// Die Zusatzdatei für Port 514 hat an allen drei Stellen denselben Inhalt.
func TestSyslogDropInIdentical(t *testing.T) {
	read := func(name string) string {
		b, err := os.ReadFile(filepath.Join("..", "..", name))
		if err != nil {
			t.Fatal(err)
		}
		return strings.ReplaceAll(string(b), "\r", "")
	}
	script := regexp.MustCompile(`(?s)content='([^']*)'`).FindStringSubmatch(read("scripts/pdh-syslog-port.sh"))
	if script == nil {
		t.Fatal("Inhalt im Skript nicht gefunden")
	}
	for _, name := range []string{"install-update-agent.sh", "scripts/install-pdh-program.sh"} {
		m := regexp.MustCompile(`printf '(\[Service\][^']*)'`).FindStringSubmatch(read(name))
		if m == nil || strings.ReplaceAll(m[1], `\n`, "\n") != script[1]+"\n" {
			t.Errorf("%s: Inhalt weicht ab: %q", name, m)
		}
	}
}
