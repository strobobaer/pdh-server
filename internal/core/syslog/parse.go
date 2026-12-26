// Package syslog nimmt die Meldungen der Geräte im Netz an (UDP und TCP), zerlegt sie und speichert sie in
// eigenen Tagesdateien. Absender sind bei UDP fälschbar: Die Meldungen sind reine Anzeige und dienen
// nirgends als Grundlage für eine Entscheidung.
package syslog

import (
	"bytes"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"pdh/pkg/redact"
)

// MaxLine: längere Meldungen werden gekürzt (Bytes).
const MaxLine = 8 << 10

// Message: eine zerlegte Meldung. Severity nach RFC 5424 (0 Notfall … 7 Debug), ohne Angabe 6.
type Message struct {
	Severity   int
	Host, App  string
	Text       string
	DeviceTime string // Zeit nach Angabe des Geräts (nur zur Anzeige – maßgeblich ist der Empfang)
}

// Level: Stufe wie im Server-Protokoll.
func Level(severity int) string {
	switch {
	case severity <= 3:
		return "error"
	case severity == 4:
		return "warn"
	case severity >= 7:
		return "debug"
	}
	return "info"
}

var (
	priRe = regexp.MustCompile(`^<(\d{1,3})>`)
	tagRe = regexp.MustCompile(`^([A-Za-z0-9_./-]{1,48})(\[[^\]]{0,16}\])?:(?: |$)`)
)

// clean: gültiges UTF-8 ohne Steuer- und Richtungszeichen, höchstens MaxLine Bytes.
func clean(b []byte) string {
	cut := func(s string) string {
		if len(s) <= MaxLine {
			return s
		}
		n := MaxLine
		for n > 0 && !utf8.RuneStart(s[n]) {
			n--
		}
		return s[:n]
	}
	if len(b) > MaxLine {
		b = b[:MaxLine]
		// angeschnittenes letztes Zeichen weg
		for i := 0; i < utf8.UTFMax-1 && len(b) > 0; i++ {
			if r, size := utf8.DecodeLastRune(b); r != utf8.RuneError || size != 1 {
				break
			}
			b = b[:len(b)-1]
		}
	}
	s := strings.ToValidUTF8(string(bytes.TrimRight(b, "\r\n\x00")), "�")
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == '\u2028' || r == '\u2029' {
			return ' '
		}
		return r
	}, s)
	return cut(strings.TrimSpace(s))
}

// Parse zerlegt eine Meldung nach RFC 5424 oder RFC 3164; unvollständige Zeilen bleiben als Text erhalten.
func Parse(raw []byte, now time.Time) Message {
	m := Message{Severity: 6}
	s := clean(raw)
	pri := priRe.FindStringSubmatch(s)
	if pri != nil {
		if n, err := strconv.Atoi(pri[1]); err == nil && n <= 191 {
			m.Severity, s = n%8, s[len(pri[0]):]
		} else {
			pri = nil
		}
	}
	// die ganze Zeile schwärzen, bevor sie zerlegt wird: aus „password: X“ würde sonst Programm und Text
	s = redact.Device(s)
	if pri != nil && strings.HasPrefix(s, "1 ") && parse5424(&m, s[2:]) {
		return m
	}
	parse3164(&m, s)
	return m
}

func nil5424(s string) string {
	if s == "-" {
		return ""
	}
	return s
}

func parse5424(m *Message, s string) bool {
	f := strings.SplitN(s, " ", 6) // Zeit, Host, Programm, Prozess, Kennung, Rest
	if len(f) < 6 {
		return false
	}
	if f[0] != "-" {
		if _, err := time.Parse(time.RFC3339Nano, f[0]); err != nil {
			return false
		}
	}
	rest := f[5]
	switch {
	case strings.HasPrefix(rest, "-"):
		rest = rest[1:]
	case strings.HasPrefix(rest, "["):
		rest = skipStructured(rest)
	}
	m.DeviceTime, m.Host, m.App = nil5424(f[0]), nil5424(f[1]), nil5424(f[2])
	m.Text = strings.TrimSpace(rest)
	return true
}

// skipStructured überspringt die [..]-Blöcke (Structured Data) mit maskierten Zeichen.
func skipStructured(s string) string {
	quoted, depth := false, 0
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case quoted && c == '\\':
			i++
		case c == '"' && depth > 0:
			quoted = !quoted
		case quoted:
		case c == '[':
			depth++
		case c == ']':
			depth--
		case depth == 0:
			return s[i:]
		}
	}
	return ""
}

func parse3164(m *Message, s string) {
	stamped := false
	if len(s) >= 15 {
		if _, err := time.Parse(time.Stamp, s[:15]); err == nil {
			m.DeviceTime, s, stamped = s[:15], strings.TrimLeft(s[15:], " "), true
		}
	}
	if first, rest, ok := strings.Cut(s, " "); !stamped && ok {
		if _, err := time.Parse(time.RFC3339Nano, first); err == nil {
			m.DeviceTime, s, stamped = first, rest, true
		}
	}
	if stamped {
		if host, rest, ok := strings.Cut(s, " "); ok && !tagRe.MatchString(host) {
			m.Host, s = host, rest
		}
	}
	if t := tagRe.FindStringSubmatch(s); t != nil {
		m.App, s = t[1], s[len(t[0]):]
	}
	m.Text = strings.TrimSpace(s)
}
