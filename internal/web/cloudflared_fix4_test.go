package web

import (
	"strings"
	"testing"
)

// I1: eine Schwärzung für alle Schreibweisen (Anführungszeichen mit Leerzeichen, \f, \"…\").
func TestCfdWebRedactKeyForms(t *testing.T) {
	for _, c := range []struct {
		in         string
		gone, keep []string
	}{
		{`TUNNEL_TOKEN="abc geheim123"`, []string{"abc", "geheim123"}, []string{"TUNNEL_TOKEN"}},
		{`token: 'x y' ok`, []string{"x", "y'"}, []string{"ok", "token"}},
		{"run --token\fabc --a", []string{"abc"}, []string{"--a"}},
		{"run --token\vabc", []string{"abc"}, nil},
		{`run --token \"ab cd\" --a`, []string{"ab", "cd"}, []string{"--a"}},
		{`{"token":"ab cd","x":1}`, []string{"ab", "cd"}, []string{`"x":1`}},
		{`TUNNEL_TOKEN: "p q r"`, []string{"p q", " r"}, nil},
		{"Token = 'a b'\nnext line", []string{"a b"}, []string{"next line"}},
		{`TOKEN="offen geheim123`, []string{"geheim123", "offen"}, nil},
		{`tokens are fine, mytoken: keep`, nil, []string{"tokens are fine", "mytoken: keep"}},
	} {
		got := cfdWebRedact(c.in)
		for _, g := range c.gone {
			if strings.Contains(got, g) {
				t.Errorf("%q -> %q enthält noch %q", c.in, got, g)
			}
		}
		for _, k := range c.keep {
			if !strings.Contains(got, k) {
				t.Errorf("%q -> %q verliert %q", c.in, got, k)
			}
		}
	}
}
