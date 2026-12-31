package inet

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"encoding/asn1"
	"encoding/pem"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"software.sslmate.com/src/go-pkcs12"
)

const p12Pass = "Datei-Geheim-7"

func clientCert(t *testing.T, name string, parent *ca, edit func(*x509.Certificate), key any) *ca {
	return mk(t, name, parent, func(c *x509.Certificate) {
		c.IsCA, c.KeyUsage, c.ExtKeyUsage = false, x509.KeyUsageDigitalSignature, []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}
		if edit != nil {
			edit(c)
		}
	}, key)
}

func keyPEM(t *testing.T, c *ca) []byte {
	der, err := x509.MarshalPKCS8PrivateKey(c.key)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
}

func TestParseIdent(t *testing.T) {
	root := mk(t, "Firewall CA", nil, nil, nil)
	mid := mk(t, "Firewall Zwischen-CA", root, nil, nil)
	me := clientCert(t, "pdh.firma.local", mid, nil, nil)
	key := keyPEM(t, me)
	p12, err := pkcs12.Modern.Encode(me.key, me.x, []*x509.Certificate{root.x, mid.x}, p12Pass)
	if err != nil {
		t.Fatal(err)
	}
	old, _ := pkcs12.LegacyDES.Encode(me.key, me.x, []*x509.Certificate{mid.x}, p12Pass)
	open, _ := pkcs12.Passwordless.Encode(me.key, me.x, []*x509.Certificate{mid.x}, "")
	ec, _ := x509.MarshalECPrivateKey(me.key.(*ecdsa.PrivateKey))
	join := func(b ...[]byte) []byte { return bytes.Join(b, nil) }
	for name, c := range map[string]struct {
		files [][]byte
		pass  string
	}{
		"p12":               {[][]byte{p12}, p12Pass},
		"p12 alt":           {[][]byte{old}, p12Pass},
		"p12 ohne":          {[][]byte{open}, ""},
		"eine PEM":          {[][]byte{join(root.pem, mid.pem, me.pem, key)}, ""},
		"zwei PEM":          {[][]byte{join(me.pem, mid.pem), key}, "egal"},
		"SEC1":              {[][]byte{join(me.pem, mid.pem), pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: ec})}, ""},
		"DER und Schlüssel": {[][]byte{me.x.Raw, join(mid.pem, key)}, ""},
	} {
		id, err := ParseIdent(c.files, c.pass, now)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		pair, err := identPair(id.Secret)
		if err != nil || len(pair.Certificate) != 2 || !bytes.Equal(pair.Certificate[0], me.x.Raw) || !bytes.Equal(pair.Certificate[1], mid.x.Raw) {
			t.Errorf("%s: Kette falsch: %v", name, err)
		}
		if id.Name != "pdh.firma.local" || id.Issuer != "Firewall Zwischen-CA" || id.Fingerprint != fingerprint(me.x) || strings.Contains(id.PEM, "KEY") {
			t.Errorf("%s: %+v", name, id.Cert)
		}
		if info, err := IdentInfo([]byte(id.Secret)); err != nil || info != id.Cert {
			t.Errorf("%s: Angaben nach dem Lesen anders: %v", name, err)
		}
	}

	weak, _ := rsa.GenerateKey(rand.Reader, 1024)
	p224, _ := ecdsa.GenerateKey(elliptic.P224(), rand.Reader)
	with := func(c *ca) [][]byte { return [][]byte{c.pem, keyPEM(t, c)} }
	other := clientCert(t, "anderer", mid, nil, nil)
	for name, c := range map[string]struct {
		files [][]byte
		pass  string
		want  string
	}{
		"leer":            {[][]byte{[]byte(" \n")}, "", "ist leer"},
		"ohne Schlüssel":  {[][]byte{me.pem}, "", "Schlüssel fehlt"},
		"nur Schlüssel":   {[][]byte{key}, "", "Zertifikat fehlt"},
		"zwei Schlüssel":  {[][]byte{join(me.pem, key, keyPEM(t, other))}, "", "mehrere Schlüssel"},
		"passt nicht":     {[][]byte{other.pem, key}, "", "gehören nicht zusammen"},
		"p12 falsch":      {[][]byte{p12}, "falsch", "stimmt nicht"},
		"p12 ohne Wort":   {[][]byte{p12}, "", "mit einem Kennwort geschützt"},
		"Unsinn":          {[][]byte{[]byte("hallo")}, "", "nicht lesbar"},
		"geschützt":       {[][]byte{join(me.pem, pem.EncodeToMemory(&pem.Block{Type: "ENCRYPTED PRIVATE KEY", Bytes: []byte("x")}))}, "", ".p12"},
		"geschützt alt":   {[][]byte{join(me.pem, pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Headers: map[string]string{"Proc-Type": "4,ENCRYPTED"}, Bytes: []byte("x")}))}, "", ".p12"},
		"beschädigt":      {[][]byte{join(me.pem[:len(me.pem)-10], key)}, "", "beschädigt"},
		"zu groß":         {[][]byte{make([]byte, MaxIdentFile+1)}, "", "zu groß"},
		"Stammzertifikat": {with(root), "", "Stammzertifikat"},
		"nur Server":      {with(clientCert(t, "s", mid, func(c *x509.Certificate) { c.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth} }, nil)), "", "nicht für eine Anmeldung"},
		"abgelaufen":      {with(clientCert(t, "s", mid, func(c *x509.Certificate) { c.NotAfter = now.Add(-time.Minute) }, nil)), "", "abgelaufen"},
		"zu früh":         {with(clientCert(t, "s", mid, func(c *x509.Certificate) { c.NotBefore = now.Add(time.Hour) }, nil)), "", "gilt erst ab"},
		"kurz":            {with(clientCert(t, "s", mid, nil, weak)), "", "zu kurz"},
		"schwach":         {with(clientCert(t, "s", mid, nil, p224)), "", "zu schwach"},
	} {
		_, err := ParseIdent(c.files, c.pass, now)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, erwartet „%s“", name, err, c.want)
		}
		if err != nil && c.pass != "" && strings.Contains(err.Error(), c.pass) {
			t.Errorf("%s: Kennwort im Fehlertext", name)
		}
	}
}

// tlsProxy: https-Proxy, der CONNECT zu dest und http beantwortet. auth bestimmt, ob er ein Zertifikat verlangt.
func tlsProxy(t *testing.T, cert tls.Certificate, auth tls.ClientAuthType, clients *x509.CertPool, max uint16, dest string) string {
	s := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect {
			w.WriteHeader(200)
			return
		}
		up, err := net.Dial("tcp", dest)
		if err != nil {
			w.WriteHeader(502)
			return
		}
		c, _, _ := w.(http.Hijacker).Hijack()
		_, _ = io.WriteString(c, "HTTP/1.1 200 OK\r\n\r\n")
		go func() { _, _ = io.Copy(up, c); _ = up.(*net.TCPConn).CloseWrite() }()
		_, _ = io.Copy(c, up)
		c.Close()
	}))
	s.TLS = &tls.Config{Certificates: []tls.Certificate{cert}, ClientAuth: auth, ClientCAs: clients, MaxVersion: max}
	s.Config.ErrorLog = log.New(io.Discard, "", 0)
	s.StartTLS()
	t.Cleanup(s.Close)
	return "https://" + s.Listener.Addr().String()
}

func TestProxyClientCert(t *testing.T) {
	probeLookup = testDNS
	defer func() { probeLookup = nil }()
	server, firewall, stranger := mk(t, "Server-CA", nil, nil, nil), mk(t, "Firewall CA", nil, nil, nil), mk(t, "Fremde CA", nil, nil, nil)
	pool, clients := x509.NewCertPool(), x509.NewCertPool()
	pool.AddCert(server.x)
	clients.AddCert(firewall.x)
	loop := func(c *x509.Certificate) { c.DNSNames, c.IPAddresses = nil, []net.IP{net.IPv4(127, 0, 0, 1)} }

	// Das Ziel fragt selbst nach einem Zertifikat: Es darf das des PDH nie bekommen
	leaked := false
	dest := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		leaked = leaked || len(r.TLS.PeerCertificates) > 0
	}))
	dest.TLS = &tls.Config{Certificates: []tls.Certificate{leaf(t, server, nil)}, ClientAuth: tls.RequestClientCert}
	dest.StartTLS()
	defer dest.Close()

	ident := func(parent *ca) string {
		c := clientCert(t, "pdh", parent, nil, nil)
		id, err := ParseIdent([][]byte{c.pem, keyPEM(t, c)}, "", now)
		if err != nil {
			t.Fatal(err)
		}
		return id.Secret
	}
	good, bad := ident(firewall), ident(stranger)
	for _, ver := range []uint16{tls.VersionTLS12, tls.VersionTLS13} {
		own := leaf(t, server, loop)
		must := tlsProxy(t, own, tls.RequireAndVerifyClientCert, clients, ver, dest.Listener.Addr().String())
		free := tlsProxy(t, own, tls.NoClientCert, nil, ver, dest.Listener.Addr().String())
		alien := tlsProxy(t, leaf(t, stranger, loop), tls.RequireAndVerifyClientCert, clients, ver, dest.Listener.Addr().String())
		dated := tlsProxy(t, leaf(t, server, func(c *x509.Certificate) { loop(c); c.NotAfter = time.Now().Add(-time.Hour) }), tls.RequireAndVerifyClientCert, clients, ver, dest.Listener.Addr().String())
		for _, c := range []struct {
			name, url, ident string
			want             State
			asked            bool
		}{
			{"angenommen", must, good, StateOK, true},
			{"fehlt", must, "", StateProxyNeed, true},
			{"fremd", must, bad, StateProxyCert, true},
			{"nicht gefragt", free, good, StateOK, false},
			{"Proxy unbekannt", alien, good, StateProxyTrust, false},
			{"Proxy abgelaufen", dated, good, StateProxyDate, false},
		} {
			for _, probe := range []string{"https://ziel.example/", "http://ziel.example/"} {
				ctx, cancel := context.WithCancel(context.Background())
				via, asked, err := Proxy{URL: c.url}.ProbeVia(ctx, "", c.ident, nil, pool)
				if err != nil {
					t.Fatal(err)
				}
				r := Probe(context.Background(), Options{Proxy: via, Roots: pool, Timeout: 5 * time.Second}, Target{Key: "x", Probe: probe})
				if r.State != c.want || c.want != StateProxyTrust && c.want != StateProxyDate && asked() != c.asked {
					t.Errorf("TLS %x, %s, %s: %s (gefragt %v), erwartet %s", ver, c.name, probe, r.State, asked(), c.want)
				}
				cancel()
			}
		}
	}
	if leaked {
		t.Error("Das Ziel hat das Zertifikat des PDH bekommen")
	}
}

// Passt die Schlüsselart nicht zu dem, was der Proxy verlangt, bricht schon dieser Server ab: Es liegt am Zertifikat, nicht am Netz.
func TestProxyClientCertMisfit(t *testing.T) {
	c := clientCert(t, "pdh", mk(t, "Firewall CA", nil, nil, nil), nil, nil)
	id, err := ParseIdent([][]byte{c.pem, keyPEM(t, c)}, "", now)
	if err != nil {
		t.Fatal(err)
	}
	own, _ := identPair(id.Secret)
	for _, algs := range [][]tls.SignatureScheme{{tls.PSSWithSHA256}, {tls.ECDSAWithP256AndSHA256}} {
		ask := &tls.CertificateRequestInfo{Version: tls.VersionTLS13, SignatureSchemes: algs, AcceptableCAs: [][]byte{[]byte("fremd")}}
		p := &proxyConn{}
		p.offer(ask, own)
		err := p.why(errors.New("tls: peer doesn't support any of the certificate's signature algorithms"))
		if fits := algs[0] == tls.ECDSAWithP256AndSHA256; !p.asked || errors.Is(err, errCert) == fits {
			t.Errorf("%v: %v", algs, err)
		}
	}
}

func TestP12Rounds(t *testing.T) {
	me := clientCert(t, "pdh", mk(t, "Firewall CA", nil, nil, nil), nil, nil)
	for name, c := range map[string]struct {
		enc  *pkcs12.Encoder
		n    int
		most bool
	}{
		"üblich": {pkcs12.Modern, 2048, false}, "alt": {pkcs12.LegacyDES, 2048, false}, "stark": {pkcs12.Modern, 100_000, false},
	} {
		raw, err := c.enc.WithIterations(c.n).Encode(me.key, me.x, nil, p12Pass)
		if err != nil {
			t.Fatal(err)
		}
		// Schlüssel, Zertifikat und Prüfsumme
		if got, whole := p12Rounds(raw, 0); !whole || got < int64(2*c.n) || got > int64(3*c.n) {
			t.Errorf("%s: %d Runden gezählt", name, got)
		}
		if _, err := ParseIdent([][]byte{raw}, p12Pass, now); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		// dieselbe Datei mit übertriebener Zahl: gleich abgelehnt, ohne zu rechnen
		num := func(n int) []byte { b, _ := asn1.Marshal(n); return b }
		if c.n == 2048 {
			raw, _ = c.enc.WithIterations(70_000).Encode(me.key, me.x, nil, p12Pass) // drei Byte wie die Ersatzzahl
			raw = bytes.ReplaceAll(raw, num(70_000), num(7_000_000))
			start := time.Now()
			if _, err := ParseIdent([][]byte{raw}, p12Pass, now); err == nil || !strings.Contains(err.Error(), "Rundenzahl") || time.Since(start) > 2*time.Second {
				t.Errorf("%s: %v nach %v", name, err, time.Since(start))
			}
		}
	}
}

// Stürzt die Bibliothek an einer kaputten Datei ab, heißt es „nicht lesbar“, und die nächste Datei geht wieder.
func TestP12Crash(t *testing.T) {
	old := p12Decode
	defer func() { p12Decode = old }()
	p12Decode = func([]byte, string) (any, *x509.Certificate, []*x509.Certificate, error) { panic("kaputt") }
	for range 2 {
		if _, err := ParseIdent([][]byte{{0x30, 3, 2, 1, 3}}, p12Pass, now); err == nil || strings.Contains(err.Error(), "Absturz") || errors.Is(err, errP12Slow) {
			t.Errorf("%v", err)
		}
	}
}

// Wechselt der Stand beim Lesen, kommt alles aus dem neuen – nie ein altes Kennwort mit einer neuen Adresse.
func TestReadProxyStandOneState(t *testing.T) {
	root := t.TempDir()
	write := func(dir, url, pass string) {
		files := ProxyRender{Proxy: Proxy{URL: url, User: "ada", ID: pass, Port: 3129}, Pass: pass, Mark: "#"}.Files()
		for n, s := range files {
			putFile(t, root, dir+"/"+n, s)
		}
	}
	write(ProxyDir, "http://alt.example:1", "alt")
	write(ProxyDir+".neu", "http://neu.example:1", "neu")
	swapped := false
	standRead = func() {
		if !swapped {
			swapped = true
			// wie das Skript; unter Windows lässt sich ein geöffneter Ordner nur umbenennen, wenn er freigegeben ist
			if err := os.Rename(rooted(root, ProxyDir), rooted(root, ProxyDir+".weg")); err != nil {
				t.Skip(err)
			}
			_ = os.Rename(rooted(root, ProxyDir+".neu"), rooted(root, ProxyDir))
		}
	}
	defer func() { standRead = nil }()
	s, err := ReadProxyStand(root)
	if err != nil || s.URL != "http://neu.example:1" || s.Pass != "neu" || s.Whole() != nil {
		t.Errorf("%v %s %s", err, s.URL, s.Pass)
	}
}

func TestProxyIdentFiles(t *testing.T) {
	c := clientCert(t, "pdh", mk(t, "Firewall CA", nil, nil, nil), nil, nil)
	id, err := ParseIdent([][]byte{c.pem, keyPEM(t, c)}, "", now)
	if err != nil {
		t.Fatal(err)
	}
	p := Proxy{URL: "https://proxy.example:3129", Port: 3129, ID: "a1", Cert: id.Fingerprint}
	files := ProxyRender{Proxy: p, Ident: id.Secret, Mark: "#"}.Files()
	if confIdent(files["conf"]) != id.Secret || files["ident"] != "" || strings.Contains(files["unit"], "ident") {
		t.Error("Das Zertifikat gehört in „conf“")
	}
	// Rückgang auf eine Fassung davor: Sie ersetzt nur „vermittler“, und dieses Programm wiese sich nicht aus
	if !strings.Contains(files["unit"], "\nExecStart=/usr/local/lib/pdh-internet/ausweis internet-vermittler\n") {
		t.Error("Ein älterer Vermittler liefe ohne Ausweis")
	}
	for n, text := range files {
		if n != "conf" && strings.Contains(text, "PRIVATE KEY") {
			t.Errorf("Schlüssel in „%s“", n)
		}
		if !strings.Contains(" "+strings.Join(ProxyFiles, " ")+" ", " "+n+" ") {
			t.Errorf("„%s“ fehlt in ProxyFiles", n)
		}
	}
	if back, ok := ReadProxyConf([]byte(files["conf"])); !ok || back.Cert != id.Fingerprint || back.Port != 3129 {
		t.Errorf("conf: %+v", back)
	}
	if plain := (ProxyRender{Proxy: Proxy{URL: "https://p:1"}}).Files(); strings.Contains(plain["conf"], "cert=") || strings.Contains(plain["conf"], "ident=") {
		t.Error("ohne Zertifikat ändert sich die Fassung")
	}

	root := t.TempDir()
	dir := filepath.Join(root, "etc", "pdh-internet")
	_ = os.MkdirAll(dir, 0o700)
	put := func(n, s string) { _ = os.WriteFile(filepath.Join(dir, n), []byte(s), 0o600) }
	put("unit", files["unit"])
	noKey := strings.Split(files["conf"], "|-----BEGIN PRIVATE KEY")[0]
	other := clientCert(t, "anderer", mk(t, "Andere CA", nil, nil, nil), nil, nil)
	for name, conf := range map[string]string{
		"ohne Zertifikat":         strings.Split(files["conf"], "ident=")[0],
		"vor cert= abgeschnitten": strings.Split(files["conf"], "cert=")[0],
		"ohne Schlüssel":          noKey + "\n",
		"halber":                  files["conf"][:len(files["conf"])-60] + "\n",
		"fremder":                 noKey + "|" + strings.ReplaceAll(string(keyPEM(t, other)), "\n", "|") + "\n",
		"riesig":                  files["conf"] + "x=" + strings.Repeat("A", maxStandFile) + "\n",
	} {
		put("conf", conf)
		if _, err := ReadBundle(root); err == nil {
			t.Errorf("%s: gilt als vollständig", name)
		}
		if n := ReadNode(root, now); n.Key != "" {
			t.Errorf("%s: Lebenszeichen meldet einen lesbaren Stand", name)
		}
		if s, _ := ReadProxyStand(root); s.URL != p.URL { // sonst ließe er sich nicht entfernen
			t.Errorf("%s: Proxy nicht mehr erkannt", name)
		}
	}
	put("conf", files["conf"])
	b, err := ReadBundle(root)
	if err != nil || b.Ident != id.Secret {
		t.Fatalf("Stand nicht gelesen: %v", err)
	}
	if n := ReadNode(root, now); !n.Ident || n.Key != b.Key() {
		t.Errorf("Lebenszeichen: %+v", n)
	}
	if without := (Bundle{Proxy: &Proxy{URL: p.URL, ID: p.ID}}); without.Key() == b.Key() {
		t.Error("Die Kennung unterscheidet das Zertifikat nicht")
	}
	if err := p.Check("", id.Secret); err != nil {
		t.Error(err)
	}
	for name, q := range map[string]struct {
		p     Proxy
		ident string
	}{
		"fehlt":        {p, ""},
		"http":         {Proxy{URL: "http://proxy.example:3129", Cert: p.Cert}, id.Secret},
		"ohne Abdruck": {Proxy{URL: p.URL}, id.Secret},
		"anderer":      {Proxy{URL: p.URL, Cert: strings.Repeat("0", 64)}, id.Secret},
		"nur Zert":     {p, id.PEM},
		"zu groß":      {p, id.Secret + strings.Repeat("\n", maxIdent)},
	} {
		if q.p.Check("", q.ident) == nil {
			t.Errorf("%s: angenommen", name)
		}
	}
}
