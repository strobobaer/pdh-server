package web

import (
	"strings"
	"testing"
)

// N1 (Nachtrag 4d): in der Folgezeile nach einem leeren token: gilt nur ein Token-Schlüssel als Schlüssel.
func TestCfdWebRedact4d(t *testing.T) {
	for _, c := range []struct {
		name, in, gone string
	}{
		{"N1 --Wert", "token:\n  --geheim123", "geheim123"},
		{"N1 Base64 mit =", "token:\nabc123=", "abc123"},
		{"N1 Base64 mit ==", "token:\nQWJjZGVm==", "QWJjZGVm"},
		{"N1 Wert mit Doppelpunkt", "token:\nabc:def", "abc"},
		{"N1 secret=x", "token:\nsecret=x", "secret"},
		{"N1 --token in Folgezeile", "token=\n--token xyz", "xyz"},
	} {
		if out := cfdWebRedact(c.in); strings.Contains(out, c.gone) || !strings.Contains(out, "***") {
			t.Errorf("%s: %q", c.name, out)
		}
	}
	if got, want := cfdWebRedact("token:\nTUNNEL_TOKEN: \"abc geheim123\""), "token:\nTUNNEL_TOKEN: ***"; got != want {
		t.Errorf("TUNNEL_TOKEN: %q, erwartet %q", got, want)
	}
	if got := cfdWebRedact("token=\n--token xyz"); !strings.Contains(got, "--token") {
		t.Errorf("--token muss stehen bleiben: %q", got)
	}
}

// O1 (Nachtrag 4d): hinter --token wird das Zeichen als ganzes UTF-8-Zeichen gelesen, ungueltige Bytes trennen.
func TestCfdWebRedact4dO1(t *testing.T) {
	for _, in := range []string{
		"token:\n--token geheim",
		"token:\n--token\u0085geheim",
		"token:\n--token\x85geheim",
		"--token\u0085geheim",
		"--token\x85geheim",
	} {
		if out := cfdWebRedact(in); strings.Contains(out, "geheim") {
			t.Errorf("%q: %q", in, out)
		}
	}
}
