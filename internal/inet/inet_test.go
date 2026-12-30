package inet

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

var now = time.Now()

type ca struct {
	x   *x509.Certificate
	key any
	pem []byte
}

// mk stellt ein Zertifikat aus; parent nil = selbst unterschrieben.
func mk(t *testing.T, name string, parent *ca, edit func(*x509.Certificate), key any) *ca {
	t.Helper()
	if key == nil {
		key, _ = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	}
	sn, _ := rand.Int(rand.Reader, big.NewInt(1<<62))
	c := &x509.Certificate{SerialNumber: sn, Subject: pkix.Name{CommonName: name}, NotBefore: now.Add(-time.Hour),
		NotAfter: now.Add(48 * time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	if edit != nil {
		edit(c)
	}
	p := &ca{x: c, key: key}
	if parent != nil {
		p = parent
	}
	der, err := x509.CreateCertificate(rand.Reader, c, p.x, public(key), p.key)
	if err != nil {
		t.Fatal(err)
	}
	x, _ := x509.ParseCertificate(der)
	return &ca{x: x, key: key, pem: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})}
}

func public(k any) any {
	switch v := k.(type) {
	case *ecdsa.PrivateKey:
		return &v.PublicKey
	case *rsa.PrivateKey:
		return &v.PublicKey
	}
	return nil
}

func leaf(t *testing.T, parent *ca, edit func(*x509.Certificate)) tls.Certificate {
	l := mk(t, "ziel", parent, func(c *x509.Certificate) {
		c.IsCA, c.KeyUsage = false, x509.KeyUsageDigitalSignature
		c.DNSNames = []string{"ziel.example"}
		if edit != nil {
			edit(c)
		}
	}, nil)
	return tls.Certificate{Certificate: [][]byte{l.x.Raw}, PrivateKey: l.key}
}

func TestParseCerts(t *testing.T) {
	root := mk(t, "Firewall CA", nil, nil, nil)
	two := mk(t, "Firewall CA neu", nil, nil, nil)
	weak, _ := rsa.GenerateKey(rand.Reader, 1024)
	good := map[string]struct {
		raw []byte
		n   int
	}{
		"pem":      {root.pem, 1},
		"der":      {root.x.Raw, 1},
		"zwei":     {append(append([]byte("Text davor\n"), root.pem...), two.pem...), 2},
		"doppelt":  {append(append([]byte{}, root.pem...), root.pem...), 1},
		"bom crlf": {append([]byte("\xef\xbb\xbf"), []byte(strings.ReplaceAll(string(root.pem), "\n", "\r\n"))...), 1},
	}
	for name, c := range good {
		got, err := ParseCerts(c.raw, now)
		if err != nil || len(got) != c.n {
			t.Errorf("%s: %d Zertifikate, %v", name, len(got), err)
			continue
		}
		if got[0].Name != "Firewall CA" || !got[0].SelfSigned || got[0].Fingerprint != fingerprint(root.x) {
			t.Errorf("%s: %+v", name, got[0])
		}
	}
	key := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: []byte("x")})
	bad := map[string]struct {
		raw  []byte
		want string
	}{
		"leer":           {[]byte("  \n"), "leer"},
		"schlüssel":      {append(append([]byte{}, root.pem...), key...), "privaten Schlüssel"},
		"kaputt":         {[]byte(strings.Replace(string(root.pem), "A", "!", 1)), "beschädigt"},
		"abgeschnitten":  {root.pem[:len(root.pem)-40], "beschädigt"},
		"unsinn":         {[]byte("hallo"), "kein lesbares Zertifikat"},
		"server":         {mk(t, "www", root, func(c *x509.Certificate) { c.IsCA, c.KeyUsage = false, 0 }, nil).pem, "kein Stammzertifikat"},
		"abgelaufen":     {mk(t, "alt", nil, func(c *x509.Certificate) { c.NotAfter = now.Add(-time.Minute) }, nil).pem, "abgelaufen"},
		"künftig":        {mk(t, "neu", nil, func(c *x509.Certificate) { c.NotBefore = now.Add(time.Hour) }, nil).pem, "gilt erst ab"},
		"kurz":           {mk(t, "kurz", nil, nil, weak).pem, "zu kurz"},
		"nicht stellen":  {mk(t, "x", nil, func(c *x509.Certificate) { c.KeyUsage = x509.KeyUsageDigitalSignature }, root.key).pem, "ausstellen"},
		"eins schlecht":  {append(append([]byte{}, root.pem...), mk(t, "alt", nil, func(c *x509.Certificate) { c.NotAfter = now.Add(-time.Minute) }, nil).pem...), "abgelaufen"},
		"falscher block": {pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: []byte("x")}), "statt eines Zertifikats"},
		"zu groß":        {make([]byte, MaxCertFile+1), "zu groß"},
	}
	for name, c := range bad {
		if name == "zu groß" {
			for i := range c.raw {
				c.raw[i] = 'a'
			}
		}
		if _, err := ParseCerts(c.raw, now); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, erwartet %q", name, err, c.want)
		}
	}
}

func TestCleanName(t *testing.T) {
	if got := clean("a\x1b[31mb\u202ec\n"); got != "a[31mbc" {
		t.Errorf("%q", got)
	}
}

func TestTargets(t *testing.T) {
	seen := map[string]bool{}
	for _, x := range Targets() {
		if seen[x.Key] || x.Key == "" || x.Host == "" || x.Port == "" || x.Purpose == "" {
			t.Errorf("Ziel %+v", x)
		}
		seen[x.Key] = true
		if x.Probe != "" {
			u, err := url.Parse(x.Probe)
			if err != nil || u.Scheme != "https" || x.Direct {
				t.Errorf("Probe %+v", x)
			} else if h, ok := strings.CutPrefix(x.Host, "*"); ok && !strings.HasSuffix(u.Host, h) || !ok && u.Host != x.Host {
				t.Errorf("Blatt nennt %s, geprüft wird %s", x.Host, u.Host)
			}
		}
	}
	got := AptTargets("deb http://de.archive.ubuntu.com/ubuntu noble main\n# deb http://alt.example/ x\n",
		"Types: deb\nURIs: https://apt.postgresql.org/pub/repos/apt http://de.archive.ubuntu.com/ubuntu\nSuites: a\n", "deb cdrom:[x]/ y\ndeb http://$(id)/ z")
	if len(got) != 2 || got[0].Host != "de.archive.ubuntu.com" || got[0].Port != "80 TCP" || got[1].Probe != "https://apt.postgresql.org:443/pub/repos/apt/dists/a/InRelease" {
		t.Errorf("%+v", got)
	}
}

// proxyServer: CONNECT-Proxy, der mit status antwortet und bei 200 zu addr verbindet.
func proxyServer(t *testing.T, status int, addr string) *url.URL {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if status != 200 {
			w.WriteHeader(status)
			return
		}
		c, _, _ := w.(http.Hijacker).Hijack()
		defer c.Close()
		up, err := net.Dial("tcp", addr)
		if err != nil {
			return
		}
		defer up.Close()
		fmt.Fprint(c, "HTTP/1.1 200 OK\r\n\r\n")
		go func() { _, _ = bufio.NewReader(c).WriteTo(up) }()
		buf := make([]byte, 32<<10)
		for {
			n, err := up.Read(buf)
			_, _ = c.Write(buf[:n])
			if err != nil {
				return
			}
		}
	}))
	t.Cleanup(s.Close)
	u, _ := url.Parse(s.URL)
	return u
}

func TestProbe(t *testing.T) {
	public, firewall := mk(t, "Öffentliche CA", nil, nil, nil), mk(t, "Firewall CA", nil, nil, nil)
	serve := func(c tls.Certificate) string {
		s := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(404) }))
		s.TLS = &tls.Config{Certificates: []tls.Certificate{c}}
		s.Config.ErrorLog = nil
		s.StartTLS()
		t.Cleanup(s.Close)
		return s.Listener.Addr().String()
	}
	pool := func(cs ...*ca) *x509.CertPool {
		p := x509.NewCertPool()
		for _, c := range cs {
			p.AddCert(c.x)
		}
		return p
	}
	okAddr := serve(leaf(t, public, nil))
	broken := serve(leaf(t, firewall, nil))
	oldAddr := serve(leaf(t, public, func(c *x509.Certificate) { c.NotAfter = now.Add(-time.Minute) }))
	other := serve(leaf(t, public, func(c *x509.Certificate) { c.DNSNames = []string{"anders.example"} }))
	local := map[string]bool{fingerprint(firewall.x): true}
	dead, _ := url.Parse("http://127.0.0.1:1")
	for _, c := range []struct {
		name   string
		addr   string
		roots  *x509.CertPool
		proxy  *url.URL
		want   State
		issuer string
	}{
		{"ok", okAddr, pool(public), nil, StateOK, "Öffentliche CA"},
		{"aufgebrochen unbekannt", broken, pool(public), nil, StateBroken, "Firewall CA"},
		{"aufgebrochen vertraut", broken, pool(public, firewall), nil, StateBrokenOK, "Firewall CA"},
		{"abgelaufen", oldAddr, pool(public), nil, StateCertDate, ""},
		{"anderer Name", other, pool(public), nil, StateCertOther, ""},
		{"tot", "127.0.0.1:1", pool(public), nil, StateDown, ""},
		{"dns", "", pool(public), nil, StateDNS, ""},
		{"proxy tot", okAddr, pool(public), dead, StateProxyDown, ""},
		{"proxy 407", okAddr, pool(public), proxyServer(t, 407, okAddr), StateProxyAuth, ""},
		{"proxy 403", okAddr, pool(public), proxyServer(t, 403, okAddr), StateProxyDeny, ""},
		{"proxy ok", okAddr, pool(public), proxyServer(t, 200, okAddr), StateOK, ""},
		{"proxy bricht auf", okAddr, pool(public), proxyServer(t, 200, broken), StateBroken, "Firewall CA"},
	} {
		o := Options{Roots: c.roots, Local: local, Timeout: 5 * time.Second}
		if c.proxy != nil {
			o.Proxy = http.ProxyURL(c.proxy)
		} else {
			o.Dial = func(ctx context.Context, network, _ string) (net.Conn, error) {
				if c.addr == "" {
					return nil, &net.OpError{Op: "dial", Err: &net.DNSError{Err: "no such host", IsNotFound: true}}
				}
				return (&net.Dialer{}).DialContext(ctx, network, c.addr)
			}
		}
		r := Probe(context.Background(), o, Target{Key: "k", Probe: "https://ziel.example/"})
		if r.State != c.want || c.issuer != "" && r.Issuer != c.issuer || r.Proxy != (c.proxy != nil) {
			t.Errorf("%s: %+v, erwartet %s", c.name, r, c.want)
		}
	}
}

func TestWorse(t *testing.T) {
	b := []Result{{Key: "a", State: StateOK}, {Key: "b", State: StateDown}, {Key: "c", State: StateOK}, {Key: "d", State: StateOK}}
	a := []Result{{Key: "a", State: StateBroken}, {Key: "b", State: StateDown}, {Key: "c", State: StateBrokenOK}}
	if got := Worse(b, a, map[string]bool{"a": true, "b": true, "c": true}); len(got) != 1 || got[0] != "a" {
		t.Errorf("%v", got)
	}
}
