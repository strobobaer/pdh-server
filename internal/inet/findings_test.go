package inet

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// Eine DER-Datei darf auf ein Byte enden, das wie Leerraum aussieht.
func TestParseCertsDEREndsLikeSpace(t *testing.T) {
	for range 5000 {
		c := mk(t, "Firewall CA", nil, nil, nil)
		if len(bytes.TrimSpace(c.x.Raw)) == len(c.x.Raw) {
			continue
		}
		if _, err := ParseCerts(c.x.Raw, now); err != nil {
			t.Fatalf("Ende %x: %v", c.x.Raw[len(c.x.Raw)-1], err)
		}
		if _, err := ParseCerts(append(bytes.Clone(c.x.Raw), '\n'), now); err != nil {
			t.Fatalf("mit Zeilenende dahinter: %v", err)
		}
		return
	}
	t.Skip("kein passendes Zertifikat gewürfelt")
}

func tlsServer(t *testing.T, c tls.Certificate, h http.HandlerFunc) string {
	s := httptest.NewUnstartedServer(h)
	s.TLS = &tls.Config{Certificates: []tls.Certificate{c}}
	s.Config.ErrorLog = log.New(io.Discard, "", 0)
	s.StartTLS()
	t.Cleanup(s.Close)
	return s.Listener.Addr().String()
}

// Auch bei einer Adresse ohne Namen muss das Zertifikat zu ihr gehören – beim Ziel und beim https-Proxy.
func TestProbeChecksAddress(t *testing.T) {
	root := mk(t, "Öffentliche CA", nil, nil, nil)
	pool := x509.NewCertPool()
	pool.AddCert(root.x)
	h := func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(404) }
	own := func(c *x509.Certificate) { c.DNSNames, c.IPAddresses = nil, []net.IP{net.IPv4(127, 0, 0, 1)} }
	foreign, right := tlsServer(t, leaf(t, root, nil), h), tlsServer(t, leaf(t, root, own), h)
	for _, c := range []struct {
		name, addr, proxy string
		want              State
	}{
		{"fremdes Zertifikat", foreign, "", StateCertOther},
		{"eigenes Zertifikat", right, "", StateOK},
		{"Proxy mit fremdem Zertifikat", right, foreign, StateCertOther},
	} {
		o := Options{Roots: pool, Timeout: 5 * time.Second}
		if c.proxy != "" {
			o.Proxy = http.ProxyURL(&url.URL{Scheme: "https", Host: c.proxy})
		}
		if r := Probe(context.Background(), o, Target{Key: "k", Probe: "https://" + c.addr + "/"}); r.State != c.want {
			t.Errorf("%s: %s, erwartet %s", c.name, r.State, c.want)
		}
	}
}

// Eine Sperrseite über http ist keine erreichbare Paketquelle.
func TestProbeHTTPDenied(t *testing.T) {
	for code, good := range map[int]bool{200: true, 404: true, 301: true, 401: false, 403: false, 451: false, 511: false} {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(code) }))
		if r := Probe(context.Background(), Options{Timeout: 5 * time.Second}, Target{Key: "k", Probe: s.URL + "/"}); r.State.Good() != good {
			t.Errorf("%d: %s", code, r.State)
		}
		s.Close()
	}
}

func TestAptTargetsOnlyActive(t *testing.T) {
	got := AptTargets("deb http://an.example/ubuntu noble main # früher http://kommentar.example/ubuntu\n",
		"Types: deb\nURIs: https://aus.example/repo\nEnabled: no\n\nTypes: deb\nURIs: https://zwei.example/repo\nEnabled: yes\n",
		"Enabled: No\r\nTypes: deb\r\nURIs: https://auch-aus.example/repo\r\n")
	var hosts []string
	for _, x := range got {
		hosts = append(hosts, x.Host)
	}
	if s := strings.Join(hosts, " "); s != "an.example zwei.example" {
		t.Error(s)
	}
}

func TestTargetsNameEveryAddress(t *testing.T) {
	hosts := map[string]bool{}
	for _, x := range Targets() {
		hosts[x.Host] = true
	}
	for _, h := range []string{"www.gesetze-im-internet.de", "duckduckgo.com", "html.duckduckgo.com", "api.openverse.org", "docker.n8n.io", "ollama.com"} {
		if !hosts[h] {
			t.Errorf("%s fehlt", h)
		}
	}
}
