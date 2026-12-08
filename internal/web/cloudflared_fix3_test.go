package web

import (
	"strings"
	"testing"
)

// E1: --token mit Anführungszeichen, ein " --" im Wert beendet die Schwärzung nicht.
func TestCfdWebRedactTokenFlagForms(t *testing.T) {
	for _, c := range []struct {
		in         string
		gone, keep []string
	}{
		{`run --token "ab\"cd --rest geheim123" --no-autoupdate`, []string{"rest", "geheim123", "ab"}, []string{"--no-autoupdate", "run --token"}},
		{`run --token 'x y z' --a`, []string{"x y", " z'"}, []string{"--a"}},
		{`run --token=abc def`, []string{"abc"}, []string{"def"}},
		{"run --token", nil, []string{"run --token"}},
		{"run --token \n--other", nil, []string{"--other"}},
		{"run --token --other", nil, []string{"--other"}},
		{`run --token "offen --rest geheim123`, []string{"geheim123", "rest"}, nil},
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
	if got := cfdWebRedact("run --token --other"); strings.Contains(got, "***") {
		t.Errorf("folgendes Flag mitgeschwärzt: %q", got)
	}
}
