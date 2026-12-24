package web

import (
	"net/http/httptest"
	"net/netip"
	"testing"
)

// Der Windows-Bildschirmschoner geht aus dem Firmennetz und aus dem Tailnet, nie von außerhalb.
func TestSaverAllowedFromTailnet(t *testing.T) {
	cases := []struct {
		name string
		addr string
		via  originVia
		cfg  authNetConfig
		want bool
	}{
		{"Firmennetz", "10.10.0.20", viaDirect, authNetConfig{}, true},
		{"Tailnet direkt", "100.101.2.3", viaDirect, authNetConfig{}, true},
		{"Tailnet über tailscale serve", "fd7a:115c:a1e0::5", viaProxy, authNetConfig{}, true},
		{"Tailnet trotz eingestellter Netze", "100.101.2.3", viaProxy,
			authNetConfig{Inside: []namedPrefix{{netip.MustParsePrefix("10.10.0.0/16"), "Haus"}}}, true},
		{"außerhalb", "203.0.113.7", viaProxy, authNetConfig{}, false},
		{"Cloudflare mit Tailnet-Adresse", "100.101.2.3", viaCloudflare, authNetConfig{}, false},
		{"fremde Kopfzeilen", "100.101.2.3", viaForeign, authNetConfig{}, false},
		{"Netze nicht lesbar", "100.101.2.3", viaProxy, authNetConfig{Broken: true}, false},
	}
	for _, c := range cases {
		if got := saverInside(classifyOrigin(netip.MustParseAddr(c.addr), c.via, c.cfg)); got != c.want {
			t.Errorf("%s: %v, erwartet %v", c.name, got, c.want)
		}
	}
}

// Auch die Folienauswahl zählt das Tailnet wie das Firmennetz.
func TestSaverPassZoneTailnet(t *testing.T) {
	h := &Handler{}
	for addr, want := range map[string]string{"100.101.2.3:4000": "innen", "203.0.113.7:4000": "aussen", "10.10.0.20:4000": "innen"} {
		r := httptest.NewRequest("GET", "/schoner", nil)
		r.RemoteAddr = addr
		if got := h.saverPassZone(r, saverPass{}); got != want {
			t.Errorf("%s: %q, erwartet %q", addr, got, want)
		}
	}
}
