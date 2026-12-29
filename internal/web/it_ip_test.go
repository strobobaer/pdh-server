package web

import "testing"

func TestITIPInput(t *testing.T) {
	for _, c := range []struct{ in, old, want string }{
		{"", "", ""}, {"  ", "192.0.2.1", ""}, {" 192.0.2.10 ", "", "192.0.2.10"}, {"2001:db8::10", "", "2001:db8::10"},
		{"999.1.1", "999.1.1", "999.1.1"}, // Altwert unverändert: das übrige Formular lässt sich speichern
	} {
		if got, err := itIPInput(c.in, c.old); err != nil || got != c.want {
			t.Errorf("%q (bisher %q): %q, %v", c.in, c.old, got, err)
		}
	}
	for _, bad := range []string{"999.1.1", "192.0.2.256", "192.0.2.1/24", "server01", "2001:db8:::1", "fe80::1%eth0", "fe80::1%25eth0"} {
		if _, err := itIPInput(bad, "999.1.2"); err == nil || errField(err) != "ip_address" {
			t.Errorf("%q angenommen: %v (Feld %q)", bad, err, errField(err))
		}
	}
}
