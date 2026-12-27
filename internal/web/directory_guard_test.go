package web

import (
	"crypto/tls"
	"net/http/httptest"
	"strings"
	"testing"
)

// Herkunft der Schnittstelle domainctl: eigenes Netz oder Tailscale, nie das Internet – auch nicht mit
// gefälschten Kopfzeilen. Im Zweifel nein.
func TestDirectoryOriginOK(t *testing.T) {
	cases := []struct {
		name, remote string
		tls          bool
		header       []string // Name, Wert, Name, Wert …
		want         bool
	}{
		{name: "eigenes Netz direkt mit HTTPS", remote: "192.168.1.20:5000", tls: true, want: true},
		{name: "Tailscale IPv4 direkt mit HTTPS", remote: "100.101.102.103:5000", tls: true, want: true},
		{name: "Tailscale IPv6 direkt mit HTTPS", remote: "[fd7a:115c:a1e0::1234]:5000", tls: true, want: true},
		{name: "eigenes Netz ohne HTTPS", remote: "192.168.1.20:5000"},
		{name: "Internet direkt", remote: "203.0.113.9:5000", tls: true},
		{name: "Internet fälscht X-Forwarded-For", remote: "203.0.113.9:5000", tls: true, header: []string{"X-Forwarded-For", "192.168.1.20"}},
		{name: "eigenes Netz mit fremder Weiterleitung", remote: "192.168.1.20:5000", tls: true, header: []string{"X-Forwarded-For", "192.168.1.21"}},
		{name: "eigener Proxy, Absender im Netz", remote: "127.0.0.1:5000", header: []string{"X-Forwarded-For", "192.168.1.20", "X-Real-IP", "192.168.1.20", "X-Forwarded-Proto", "https"}, want: true},
		{name: "eigener Proxy, Absender über Tailscale", remote: "[::1]:5000", header: []string{"X-Forwarded-For", "100.64.0.7", "X-Forwarded-Proto", "https"}, want: true},
		{name: "Proxy ohne HTTPS", remote: "127.0.0.1:5000", header: []string{"X-Forwarded-For", "192.168.1.20", "X-Forwarded-Proto", "http"}},
		{name: "Proxy ohne Angabe zu HTTPS", remote: "127.0.0.1:5000", header: []string{"X-Forwarded-For", "192.168.1.20"}},
		{name: "Proxy, Absender aus dem Internet", remote: "127.0.0.1:5000", header: []string{"X-Forwarded-For", "203.0.113.9", "X-Forwarded-Proto", "https"}},
		{name: "Proxy, Internet schiebt eine private Adresse davor", remote: "127.0.0.1:5000", header: []string{"X-Forwarded-For", "192.168.1.20, 203.0.113.9", "X-Forwarded-Proto", "https"}},
		{name: "Proxy, private Adresse hinten angehängt", remote: "127.0.0.1:5000", header: []string{"X-Forwarded-For", "203.0.113.9, 192.168.1.20", "X-Forwarded-Proto", "https"}},
		{name: "zwei X-Forwarded-For-Zeilen", remote: "127.0.0.1:5000", header: []string{"X-Forwarded-For", "192.168.1.20", "X-Forwarded-For", "192.168.1.21", "X-Forwarded-Proto", "https"}},
		{name: "X-Real-IP widerspricht", remote: "127.0.0.1:5000", header: []string{"X-Forwarded-For", "192.168.1.20", "X-Real-IP", "203.0.113.9", "X-Forwarded-Proto", "https"}},
		{name: "unlesbarer Eintrag", remote: "127.0.0.1:5000", header: []string{"X-Forwarded-For", "unbekannt", "X-Forwarded-Proto", "https"}},
		{name: "Loopback als Absender hinter Proxy", remote: "127.0.0.1:5000", header: []string{"X-Forwarded-For", "127.0.0.1", "X-Forwarded-Proto", "https"}},
		{name: "Loopback ohne Kopfzeilen (Tunnel im TCP-Betrieb)", remote: "127.0.0.1:5000", tls: true},
		{name: "Cloudflare-Tunnel", remote: "127.0.0.1:5000", header: []string{"X-Forwarded-For", "192.168.1.20", "X-Forwarded-Proto", "https", "CF-Connecting-IP", "203.0.113.9"}},
		{name: "Cloudflare-Merkmal Cf-Ray", remote: "127.0.0.1:5000", header: []string{"X-Forwarded-For", "192.168.1.20", "X-Forwarded-Proto", "https", "Cf-Ray", "abc"}},
		{name: "Cloudflare-Merkmal Cdn-Loop", remote: "192.168.1.20:5000", tls: true, header: []string{"Cdn-Loop", "cloudflare"}},
		{name: "Tailscale Funnel (Internet)", remote: "127.0.0.1:5000", header: []string{"X-Forwarded-For", "100.64.0.7", "X-Forwarded-Proto", "https", "Tailscale-Funnel-Request", "?1"}},
		{name: "fremder Proxy (Via)", remote: "127.0.0.1:5000", header: []string{"X-Forwarded-For", "192.168.1.20", "X-Forwarded-Proto", "https", "Via", "1.1 x"}},
		{name: "unlesbare Gegenstelle", remote: "irgendwas", tls: true},
	}
	for _, c := range cases {
		r := httptest.NewRequest("GET", "/api/directory/v1/stand", nil)
		r.RemoteAddr = c.remote
		r.TLS = nil
		if c.tls {
			r.TLS = &tls.ConnectionState{}
		}
		for i := 0; i+1 < len(c.header); i += 2 {
			r.Header.Add(c.header[i], c.header[i+1])
		}
		if got := directoryOriginOK(r, authNetConfig{}); got != c.want {
			t.Errorf("%s: %v, erwartet %v", c.name, got, c.want)
		}
		if got := directoryOriginOK(r, authNetConfig{Broken: true}); got {
			t.Errorf("%s: gestörte Netz-Einstellungen müssen nein ergeben", c.name)
		}
	}
}

func TestDirectoryKey(t *testing.T) {
	key, err := newDirectoryKey()
	if err != nil {
		t.Fatal(err)
	}
	other, _ := newDirectoryKey()
	if !strings.HasPrefix(key, "pdhd_") || len(key) < len("pdhd_")+43 || key == other {
		t.Fatalf("Schlüssel zu kurz oder nicht zufällig: Länge %d", len(key))
	}
	hash := directoryKeyHash(key)
	if len(hash) != 64 || strings.Contains(hash, key[5:]) {
		t.Fatal("nur die SHA-256-Summe wird gespeichert")
	}
	if !directoryKeyMatches(hash, key) || directoryKeyMatches(hash, other) || directoryKeyMatches(hash, "") ||
		directoryKeyMatches("", key) || directoryKeyMatches("", "") || directoryKeyMatches(hash, hash) {
		t.Fatal("Schlüsselvergleich")
	}
}
