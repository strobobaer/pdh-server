package web

import (
	"net/netip"
	"testing"
)

// TestAuthRangeGlobalV6: globale IPv6-Bereiche des eigenen Anschlusses (2000::/3, höchstens /48 groß)
// sind für „innerhalb“ erlaubt; Provider-Bereiche, Link-Local und fremde Bereiche nicht.
func TestAuthRangeGlobalV6(t *testing.T) {
	cases := []struct {
		in string
		ok bool
	}{
		{"2a02:f90:e128:500::/64", true},
		{"2a02:f90:e128::/48", true},
		{"2001:db8:1:2::/80", true},
		{"2a02:f90::/47", false}, // größer als /48: Provider
		{"2a02:f90::/32", false},
		{"4000::/48", false}, // nicht 2000::/3 (2000–3fff)
		{"fe80::/64", false}, // Link-Local
		{"fd00:20::/64", true},
		{"ff00::/8", false},
		{"8.8.8.0/24", false}, // IPv4 öffentlich bleibt verboten
		{"10.0.0.0/8", true},
	}
	for _, c := range cases {
		got := authRangeWhy(netip.MustParsePrefix(c.in)) < 0
		if got != c.ok {
			t.Errorf("%s: erlaubt=%v, erwartet %v", c.in, got, c.ok)
		}
	}
}
