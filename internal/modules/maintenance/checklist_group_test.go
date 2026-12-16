package maintenance

import (
	"strings"
	"testing"
)

func TestCleanGroupPath(t *testing.T) {
	for in, want := range map[string]string{
		"":                  "",
		" / ":               "",
		"Antrieb":           "Antrieb",
		"Antrieb/Motor":     "Antrieb / Motor",
		" Antrieb //Motor/": "Antrieb / Motor",
	} {
		got, err := cleanGroupPath(in)
		if err != nil || got != want {
			t.Errorf("cleanGroupPath(%q) = %q, %v; erwartet %q", in, got, err, want)
		}
	}
	for _, in := range []string{"a/b/c/d/e/f", strings.Repeat("x", maxGroupName+1)} {
		if _, err := cleanGroupPath(in); err == nil {
			t.Errorf("cleanGroupPath(%q) ohne Fehler", in)
		}
	}
}
