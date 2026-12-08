package web

import (
	"net/http/httptest"
	"testing"
)

// Hinter „tailscale serve“ (Reverse-Proxy auf Loopback) gilt die Tailnet-Adresse aus X-Forwarded-For
// als Herkunft; ohne Kopfzeile bleibt es der Server selbst, nie das Tailnet (Entwurf Term 3, Abschnitt 3).
func TestOriginBehindServe(t *testing.T) {
	cases := []struct {
		name    string
		hdr     map[string]string
		addr    string
		via     originVia
		tailnet bool
	}{
		{"serve mit Tailnet-Adresse", map[string]string{"X-Forwarded-For": "100.64.1.2"}, "100.64.1.2", viaProxy, true},
		{"serve mit IPv6-Tailnet", map[string]string{"X-Forwarded-For": "fd7a:115c:a1e0::1"}, "fd7a:115c:a1e0::1", viaProxy, true},
		{"ohne Kopfzeile", nil, "127.0.0.1", viaServer, false},
		{"Firmennetz-Adresse", map[string]string{"X-Forwarded-For": "192.0.2.5"}, "192.0.2.5", viaProxy, false},
		{"Tailnet-Adresse vorn, Firmennetz rechts", map[string]string{"X-Forwarded-For": "100.64.1.2, 192.0.2.5"}, "192.0.2.5", viaProxy, false},
	}
	for _, c := range cases {
		r := httptest.NewRequest("GET", "/api/terminal/v1/device", nil)
		r.RemoteAddr = "127.0.0.1:1"
		for k, v := range c.hdr {
			r.Header.Set(k, v)
		}
		got, via := originAddr(r)
		if got.String() != c.addr || via != c.via || isTailnetAddr(got) != c.tailnet {
			t.Errorf("%s: (%s, %s, tailnet=%v), erwartet (%s, %s, %v)", c.name, got, via, isTailnetAddr(got), c.addr, c.via, c.tailnet)
		}
	}
}
