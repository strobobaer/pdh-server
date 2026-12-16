package web

import (
	"strings"
	"testing"
)

// K1 bis K3 (Nachtrag 4b): Schwärzen.
func TestCfdWebRedact4b(t *testing.T) {
	for _, c := range []struct {
		name, in string
		gone     []string
	}{
		{"K1 Leerraum als Zeichen nach --token", "run --token\u00a0abc123 --a", []string{"abc123"}},
		{"K1 Leerraum um den Trenner", "token\u2003:\u2003abc123", []string{"abc123"}},
		{"K1 Leerraum", "run --token abc123", []string{"abc123"}},
		{"K1 Trenner mit Leerraum", "token : abc123", []string{"abc123"}},
		{"K2 tunnelToken=", "tunnelToken=abc123", []string{"abc123"}},
		{"K2 accessToken:", "accessToken: abc123", []string{"abc123"}},
		{"K2 apiToken=", "apiToken=abc123", []string{"abc123"}},
		{"K2 mytoken=", "mytoken=abc123", []string{"abc123"}},
		{"K3 Wert in der nächsten Zeile", "token:\n  abc123", []string{"abc123"}},
		{"K3 Gleichheitszeichen und Zeilenumbruch", "token=\r\n abc123", []string{"abc123"}},
	} {
		if got := cfdWebRedact(c.in); strings.Contains(got, "abc123") || !strings.Contains(got, "***") {
			t.Errorf("%s: %q -> %q", c.name, c.in, got)
		}
	}
	// --token \n--other: kein Flag wird geschwärzt
	if got := cfdWebRedact("run --token \n--other x"); !strings.Contains(got, "--other") {
		t.Errorf("--other verloren: %q", got)
	}
}
