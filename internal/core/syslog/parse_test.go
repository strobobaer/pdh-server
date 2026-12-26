package syslog

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestParse(t *testing.T) {
	now := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		name, in, host, app, msg string
		sev                      int
	}{
		{"3164", "<11>Dec 26 09:59:58 sw01 sshd[42]: Failed login", "sw01", "sshd", "Failed login", 3},
		{"3164 einstelliger Tag", "<14>Dec  6 09:59:58 sw01 kernel: link up", "sw01", "kernel", "link up", 6},
		{"3164 ohne Programm", "<12>Dec 26 09:59:58 sw01 Port 3 down", "sw01", "", "Port 3 down", 4},
		{"5424", "<165>1 2026-12-26T09:59:58.003Z fw.local firewalld 812 ID47 - blockiert", "fw.local", "firewalld", "blockiert", 5},
		{"5424 mit Daten", `<131>1 2026-12-26T09:59:58+01:00 h app - - [x@1 a="b\]c"][y@2] Text`, "h", "app", "Text", 3},
		{"5424 alles leer", "<134>1 - - - - - - nur Text", "", "", "nur Text", 6},
		{"nur Priorität", "<10>irgendwas kaputt", "", "", "irgendwas kaputt", 2},
		{"ohne alles", "einfach eine Zeile", "", "", "einfach eine Zeile", 6},
		{"unsinnige Priorität", "<999>x", "", "", "<999>x", 6},
		{"abgeschnitten", "<13>Dec 26", "", "", "Dec 26", 5},
		{"leer nach Priorität", "<13>", "", "", "", 5},
	} {
		m := Parse([]byte(c.in), now)
		if m.Severity != c.sev || m.Host != c.host || m.App != c.app || m.Text != c.msg {
			t.Errorf("%s: %+v", c.name, m)
		}
	}
}

func TestParseSanitizes(t *testing.T) {
	m := Parse([]byte("<11>a\x00b\x1b[31mc\r\nd‮e\xff\xfe\tf"), time.Now())
	if !utf8.ValidString(m.Text) || strings.ContainsAny(m.Text, "\x00\x1b\r\n\t‮") {
		t.Fatalf("%q", m.Text)
	}
	long := Parse([]byte("<11>"+strings.Repeat("ä", 20000)), time.Now())
	if len(long.Text) > MaxLine+8 || !utf8.ValidString(long.Text) {
		t.Fatalf("zu lang: %d", len(long.Text))
	}
}

func TestLevel(t *testing.T) {
	for sev, want := range []string{"error", "error", "error", "error", "warn", "info", "info", "debug"} {
		if got := Level(sev); got != want {
			t.Errorf("%d: %s", sev, got)
		}
	}
}

func FuzzParse(f *testing.F) {
	f.Add([]byte("<11>Dec 26 09:59:58 sw01 sshd[42]: x"))
	f.Add([]byte(`<131>1 - - - - - [a b="`))
	f.Fuzz(func(t *testing.T, b []byte) {
		if m := Parse(b, time.Now()); !utf8.ValidString(m.Text + m.Host + m.App) {
			t.Fatal("ungültiges UTF-8")
		}
	})
}
