package inet

import (
	"bufio"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const testPass = "Geheim!%$ß x"

func TestParseProxyURL(t *testing.T) {
	for in, want := range map[string]string{
		"proxy.firma.local:3128": "http://proxy.firma.local:3128", " HTTP://Proxy:8080/ ": "http://proxy:8080",
		"https://10.1.2.3:443": "https://10.1.2.3:443", "http://[fd00::1]:3128": "http://[fd00::1]:3128",
	} {
		if got, err := ParseProxyURL(in); err != nil || got != want {
			t.Errorf("%q: %q %v", in, got, err)
		}
	}
	for in, want := range map[string]string{"": "Bitte", "http://u:p@proxy:1": "eigenen Felder", "socks5://p:1080": "SOCKS", "http://proxy": "fehlt der Port", "http://proxy:": "fehlt der Port", "proxy:65536": "Port in der Proxy-Adresse ist ungültig",
		"http://proxy:0": "ungültig", "http://proxy:99999": "ungültig", "http://proxy:99999999999999999999": "ungültig", "http://pro xy:1": "unbrauchbar", "http://proxy:1/x": "unbrauchbar", "http://a\"b:1": "unbrauchbar", "http://$(id):1": "unbrauchbar", "http://proxy:1?x=1": "unbrauchbar"} {
		if got, err := ParseProxyURL(in); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %q %v", in, got, err)
		}
	}
}

func TestParseExceptions(t *testing.T) {
	got, err := ParseExceptions("Cloud.Firma.de, *.firma.local;10.5.6.7/16\n192.0.2.4 cloud.firma.de")
	if err != nil || strings.Join(got, " ") != "cloud.firma.de .firma.local 10.5.0.0/16 192.0.2.4" {
		t.Errorf("%v %v", got, err)
	}
	for _, bad := range []string{"*", "0.0.0.0/0", "::/0", "http://x", "a:80", "a\"b", "$(id)", "x/y", ".", strings.Repeat("a ", 1) + strings.Join(manyNames(51), " ")} {
		if got, err := ParseExceptions(bad); err == nil {
			t.Errorf("%q angenommen: %v", bad, got)
		}
	}
}

func manyNames(n int) (out []string) {
	for i := range n {
		out = append(out, fmt.Sprintf("n%d.example", i))
	}
	return out
}

func render(user string) ProxyRender {
	return ProxyRender{Proxy: Proxy{URL: "http://proxy.example:3128", User: user, Direct: []string{"cloud.firma.de"}, Port: 3129, ID: "ab"}, Pass: testPass,
		Fixed: FixedDirect("srv1", []string{"10.0.0.5", "fd00::5"}), Apt: []string{"spiegel.firma.local", "deb.debian.org", "10.9.9.9"}, Mark: "# M"}
}

func TestProxyFiles(t *testing.T) {
	f := render("").Files()
	if f["unit"] != "" || f["login"] != "" || !strings.Contains(f["env"], "\nHTTPS_PROXY=http://proxy.example:3128\n") || !strings.Contains(f["env"], "\nhttp_proxy=") {
		t.Errorf("ohne Anmeldung: %v", f)
	}
	for _, want := range []string{"localhost", "10.0.0.0/8", "cloud.firma.de", "srv1", ".local"} {
		if !strings.Contains(f["env"], want) {
			t.Errorf("Ausnahme %s fehlt", want)
		}
	}
	for h, direct := range map[string]bool{"spiegel.firma.local": true, "10.9.9.9": true, "cloud.firma.de": true, "deb.debian.org": false} {
		if got := strings.Contains(f["apt"], "Acquire::http::Proxy::"+h+` "DIRECT";`); got != direct {
			t.Errorf("apt %s direkt: %v", h, got)
		}
	}
	if !strings.HasPrefix(f["nc"], "proxy.example:3128\nlocalhost\n") || strings.Contains(f["nc"], "/8") {
		t.Errorf("Nextcloud: %q", f["nc"])
	}

	f = render("ada").Files()
	for name, text := range f {
		if name != "login" && (strings.Contains(text, testPass) || strings.Contains(text, base64.StdEncoding.EncodeToString([]byte("ada:"+testPass)))) {
			t.Errorf("Kennwort in %s", name)
		}
		if name != "conf" && (strings.Contains(text, "proxy.example") || strings.Contains(text, "ada")) {
			t.Errorf("echte Adresse oder Benutzer in %s", name)
		}
	}
	if f["login"] != testPass || !strings.Contains(f["env"], "=http://127.0.0.1:3129\n") || !strings.Contains(f["unit"], "LoadCredential=login:") {
		t.Errorf("mit Anmeldung: %v", f)
	}
	p, ok := ReadProxyConf([]byte(f["conf"]))
	if !ok || p.User != "ada" || p.Port != 3129 || p.Host() != "proxy.example:3128" || len(p.Direct) != 1 || p.ID != "ab" {
		t.Errorf("%+v", p)
	}
	if strings.Contains(strings.ToUpper(f["env"]), "ALL_PROXY") {
		t.Error("ALL_PROXY würde die MQTT-Bibliothek auswerten")
	}
}

func TestFindProxyHidesLogin(t *testing.T) {
	for _, c := range []struct{ kind, text, want string }{
		{"env", "HTTPS_PROXY=\"http://u:ge@heim/x@proxy:3128/\"\n", "proxy:3128"},
		{"env", "[Service]\nEnvironment=\"http_proxy=http://proxy:1\" \"A=b\"\n", "proxy:1"},
		{"env", "HTTP_PROXY=''\nNO_PROXY=localhost\n# HTTPS_PROXY=http://alt:1\n", "-"},
		{"apt", "Acquire::http::Proxy \"http://u:p@apt:3142\";", "apt:3142"},
		{"apt", "Acquire { http { Proxy \"http://apt:3142\"; }; };", "apt:3142"},
		{"apt", "Acquire::http::Proxy::x \"DIRECT\";\n// Acquire::http::Proxy \"http://alt:1\";", "-"},
		{"docker", `{"proxies":{"https-proxy":"http://u:p@d:1","no-proxy":"x"}}`, "d:1"},
		{"git", "[http]\n\tproxy = http://u:p@g:1\n", "g:1"},
		{"env", "HTTPS_PROXY=\"http://hans:geh@eim teil@proxy:1\"\n", ""}, {"env", "HTTPS_PROXY=http://hans:geh@eim;teil@proxy:1\n", ""},
		{"env", "HTTPS_PROXY='http://hans:geh@eim'teil@proxy:1'\n", ""}, {"env", "HTTPS_PROXY=http://hans:geh@eim\\\nteil@proxy:1\n", ""},
		{"git", "[http]\n\tproxy = \"http://hans:geh@eim teil@g:1\"\n", ""}, {"docker", `{"https-proxy":"http://u:geh@eim\"teil@d:1"}`, ""},
		{"apt", "Acquire::http::Proxy \"http://u:geh@eim\\\"teil@apt:1\";", ""},
		{"env", "https_proxy=http://u:pass wort\n", ""}, {"env", "https_proxy=http://u:12 pass@p:1\n", ""}, // unlesbar: gefunden, aber nichts zeigen
	} {
		addr, ok := FindProxy(c.kind, []byte(c.text))
		if c.want == "-" {
			if ok {
				t.Errorf("%s %q: gefunden %q", c.kind, c.text, addr)
			}
		} else if !ok || addr != c.want {
			t.Errorf("%s %q: %q %v", c.kind, c.text, addr, ok)
		}
	}
}

// fakeProxy: ein Proxy mit oder ohne Anmeldung, der jedes Ziel zu dest führt.
func fakeProxy(t *testing.T, login, dest string, seen *atomic.Int32) *httptest.Server {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen.Add(1)
		if login != "" && r.Header.Get("Proxy-Authorization") != "Basic "+base64.StdEncoding.EncodeToString([]byte(login)) {
			w.Header().Set("Proxy-Authenticate", `Basic realm="x"`)
			w.WriteHeader(407)
			return
		}
		if r.Method != http.MethodConnect {
			fmt.Fprintf(w, "http %s %s", r.URL, r.Header.Get("Proxy-Authorization")[:0])
			return
		}
		up, err := net.Dial("tcp", dest)
		if err != nil {
			w.WriteHeader(502)
			return
		}
		c, _, _ := w.(http.Hijacker).Hijack()
		fmt.Fprint(c, "HTTP/1.1 200 OK\r\n\r\n")
		go func() { _, _ = io.Copy(up, c); _ = up.(*net.TCPConn).CloseWrite() }()
		_, _ = io.Copy(c, up)
		c.Close()
	}))
	t.Cleanup(s.Close)
	return s
}

// testDNS: „.haus.example“ zeigt ins Haus, „fehlt.example“ gibt es nicht, alles andere steht im Internet.
func testDNS(_ context.Context, h string) ([]netip.Addr, error) {
	switch {
	case strings.HasSuffix(h, ".haus.example"):
		return []netip.Addr{netip.MustParseAddr("93.184.215.14"), netip.MustParseAddr("10.1.2.3")}, nil
	case h == "fehlt.example":
		return nil, &net.DNSError{IsNotFound: true}
	case h == "nat64.example":
		return []netip.Addr{netip.MustParseAddr("64:ff9b::5db8:d70e")}, nil
	case h == "nat64-haus.example":
		return []netip.Addr{netip.MustParseAddr("64:ff9b::a00:1")}, nil
	}
	return []netip.Addr{netip.MustParseAddr("93.184.215.14")}, nil
}

func startRelay(t *testing.T, up string, user, pass string) *url.URL {
	u, err := Proxy{URL: up, User: user}.Upstream(pass)
	if err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	r := &Relay{Upstream: u, targets: outside{lookup: testDNS}, Log: func(s string) {
		if strings.Contains(s, pass) && pass != "" {
			t.Errorf("Kennwort im Protokoll: %s", s)
		}
	}}
	go func() { _ = r.Serve(ctx, l) }()
	return &url.URL{Scheme: "http", Host: l.Addr().String()}
}

func TestRelay(t *testing.T) {
	// Ziel: ein Echo, das erst nach dem Ende der Anfrage antwortet (halb geschlossene Verbindung)
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	defer l.Close()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() { b, _ := io.ReadAll(c); fmt.Fprintf(c, "echo:%s", b); c.Close() }()
		}
	}()
	var seen atomic.Int32
	up := fakeProxy(t, "ada:"+testPass, l.Addr().String(), &seen)
	relay := startRelay(t, up.URL, "ada", testPass)

	connect := func(target string) (string, net.Conn, *bufio.Reader) {
		c, err := net.Dial("tcp", relay.Host)
		if err != nil {
			t.Fatal(err)
		}
		_ = c.SetDeadline(time.Now().Add(10 * time.Second))
		fmt.Fprintf(c, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", target, target)
		br := bufio.NewReader(c)
		resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
		if err != nil {
			t.Fatal(err)
		}
		return resp.Status, c, br
	}
	st, c, br := connect("ziel.example:443")
	if !strings.HasPrefix(st, "200") {
		t.Fatal(st)
	}
	fmt.Fprint(c, "hallo")
	_ = c.(*net.TCPConn).CloseWrite()
	if b, _ := io.ReadAll(br); string(b) != "echo:hallo" {
		t.Errorf("Tunnel: %q", b)
	}
	c.Close()

	before := seen.Load()
	for _, bad := range []string{"ziel.example:22", "10.0.0.1:443", "127.0.0.1:443", "localhost:443", "srv:443", "nas.local:443", "[::1]:443", "[fd00::1]:443", "[::ffff:10.0.0.1]:443", "100.70.0.1:443", "169.254.169.254:80",
		"127.1:80", "0177.0.0.1:80", "0x7f.0.0.1:80", "10.1:80", "172.31.19716:80", "192.168.257:80", "a.0x7f:80", "0.0.0.1:80", "198.18.0.1:443", "240.0.0.1:443",
		"[fec0::1]:443", "[64:ff9b::a00:1]:443", "[2002:a00:1::1]:443", "[::7f00:1]:443", "nas.lan:443", "fritz.box:443", "FRITZ.BOX.:443", "nas.home.arpa:443", "nas.fritz.box:80",
		"nas.haus.example:443", "nas.haus.example:80", "nat64-haus.example:443"} {
		if st, c, _ := connect(bad); !strings.HasPrefix(st, "403") {
			t.Errorf("%s: %s", bad, st)
		} else {
			c.Close()
		}
	}
	if seen.Load() != before {
		t.Error("ein Ziel im Haus kam beim Proxy an")
	}

	cl := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(relay)}, Timeout: 10 * time.Second}
	resp, err := cl.Get("http://pakete.example/liste")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(b) != "http http://pakete.example/liste " {
		t.Errorf("%q", b)
	}
	if resp, err := cl.Get("http://nas.haus.example/"); err != nil || resp.StatusCode != 403 {
		t.Errorf("Name im Haus über http: %v %v", resp, err)
	}
	for _, ok := range []string{"nat64.example:443", "8.8.8.8:443", "[2606:2800:21f::1]:443"} {
		if st, c, _ := connect(ok); !strings.HasPrefix(st, "200") {
			t.Errorf("%s: %s", ok, st)
		} else {
			c.Close()
		}
	}
	if st, c, _ := connect("fehlt.example:443"); !strings.HasPrefix(st, "502") {
		t.Errorf("Name ohne Adresse: %s", st)
	} else {
		c.Close()
	}
	if resp, err := http.Get(relay.String() + "/"); err != nil || resp.StatusCode != 400 {
		t.Errorf("Aufruf ohne Ziel: %v %v", resp, err)
	}
}

// Die Probe sagt, woran es liegt – auch hinter dem Vermittler.
func TestProbeThroughRelay(t *testing.T) {
	var seen atomic.Int32
	up := fakeProxy(t, "ada:"+testPass, "127.0.0.1:1", &seen)
	dead, _ := net.Listen("tcp", "127.0.0.1:0")
	deadURL := "http://" + dead.Addr().String()
	dead.Close()
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Proxy-Authenticate", "NTLM")
		w.WriteHeader(407)
	}))
	defer other.Close()
	for _, c := range []struct {
		name string
		via  *url.URL
		want State
	}{
		{"falsches Kennwort", startRelay(t, up.URL, "ada", "falsch"), StateProxyAuth},
		{"Proxy weg", startRelay(t, deadURL, "ada", "geheim-x"), StateProxyDown},
		{"andere Anmeldeart", func() *url.URL { u, _ := url.Parse(other.URL); return u }(), StateProxyKind},
	} {
		for _, probe := range []string{"https://ziel.example/", "http://ziel.example/"} {
			if r := Probe(context.Background(), Options{Proxy: http.ProxyURL(c.via)}, Target{Key: "x", Probe: probe}); r.State != c.want || !r.Proxy {
				t.Errorf("%s %s: %+v", c.name, probe, r)
			}
		}
	}
	if r := Probe(context.Background(), Options{Proxy: http.ProxyURL(startRelay(t, up.URL, "ada", testPass))}, Target{Key: "x", Probe: "http://ziel.example/"}); r.State != StateOK {
		t.Errorf("richtiges Kennwort: %+v", r)
	}
	f, err := Proxy{URL: up.URL, User: "ada", Direct: []string{"cloud.firma.de"}}.ProbeFunc(testPass, FixedDirect("srv", nil))
	if err != nil {
		t.Fatal(err)
	}
	for u, direct := range map[string]bool{"https://github.com/": false, "https://cloud.firma.de/": true, "https://10.1.1.1/": true, "http://nas.local/": true} {
		req, _ := http.NewRequest("GET", u, nil)
		if got, err := f(req); err != nil || (got == nil) != direct {
			t.Errorf("%s: %v %v", u, got, err)
		}
	}
}

// Kennt der DNS des Servers das Internet nicht, entscheidet der Proxy über Namen, die hier niemand auflöst.
func TestRelayWithoutOutsideDNS(t *testing.T) {
	o := outside{lookup: func(_ context.Context, h string) ([]netip.Addr, error) {
		if h == "nas.firma.example" {
			return []netip.Addr{netip.MustParseAddr("192.168.1.9")}, nil
		}
		return nil, &net.DNSError{IsNotFound: true}
	}}
	for h, want := range map[string]string{"github.com": "", "ziel.example": "", "nas.firma.example": refuseInside, "nas.lan": refuseInside, "127.1": refuseInside} {
		if got := o.refuse(context.Background(), h, "443"); got != want {
			t.Errorf("%s: %q", h, got)
		}
	}
	// ein Name der eigenen Domäne, den gerade niemand auflöst, bleibt im Haus
	// je Fall ein eigenes Objekt: Die Prüfung „löst der Server das Internet auf?“ läuft im Hintergrund weiter
	// und schriebe sonst ihr Ergebnis in den nächsten Fall
	p := outside{lookup: o.lookup}
	p.own = func() []string {
		return ownDomains("# x\nnameserver 10.0.0.1\nsearch Firma.example. .\ndomain werk.example\n")
	}
	for h, want := range map[string]string{"neu.firma.example": refuseInside, "firma.example": refuseInside, "a.b.werk.example": refuseInside, "meinefirma.example": "", "github.com": ""} {
		if got := p.refuse(context.Background(), h, "443"); got != want {
			t.Errorf("eigene Domäne, %s: %q", h, got)
		}
	}
	q := outside{lookup: testDNS}
	if got := q.refuse(context.Background(), "fehlt.example", "443"); got != refuseDNS {
		t.Errorf("mit Internet-DNS: %q", got)
	}
}

// Nur nötige Methoden; Fehlerseiten des Proxys gehen nicht im Wortlaut weiter.
func TestRelayMethodsAndErrorPages(t *testing.T) {
	var seen atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen.Add(1)
		w.Header().Set("X-Cache-Info", r.Header.Get("Proxy-Authorization"))
		w.Header().Set("Retry-After", "7")
		if r.Header.Get("Max-Forwards") != "" {
			t.Error("Max-Forwards kam an")
		}
		w.WriteHeader(503)
		fmt.Fprintf(w, "Anfrage: %v", r.Header)
	}))
	defer up.Close()
	relay := startRelay(t, up.URL, "ada", testPass)
	cl := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(relay)}, Timeout: 10 * time.Second}
	do := func(m string) *http.Response {
		req, _ := http.NewRequest(m, "http://ziel.example/", nil)
		req.Header.Set("Max-Forwards", "0")
		resp, err := cl.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	for _, m := range []string{"TRACE", "TRACK", "OPTIONS", "PUT", "DELETE", "PROPFIND", "trace"} {
		if resp := do(m); resp.StatusCode != 405 {
			t.Errorf("%s: %d", m, resp.StatusCode)
		}
	}
	if seen.Load() != 0 {
		t.Error("eine unnötige Methode kam beim Proxy an")
	}
	for _, m := range []string{"GET", "HEAD", "POST"} {
		resp := do(m)
		b, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != 503 || resp.Header.Get("Retry-After") != "7" || resp.Header.Get("X-Cache-Info") != "" || strings.Contains(string(b), "Basic") {
			t.Errorf("%s: %d %v %q", m, resp.StatusCode, resp.Header, b)
		}
	}
}

// Auch ein Proxy-Rechner, der gar nicht antwortet, heißt „Proxy antwortet nicht“ und nicht „Ziel nicht erreichbar“.
func TestProbeSilentProxy(t *testing.T) {
	silent, err := net.Listen("tcp", "127.0.0.1:0") // nimmt an, spricht aber kein TLS
	if err != nil {
		t.Fatal(err)
	}
	defer silent.Close()
	relay := startRelay(t, "https://"+silent.Addr().String(), "ada", "geheim-x")
	for _, probe := range []string{"https://ziel.example/", "http://ziel.example/"} {
		start := time.Now()
		if r := Probe(context.Background(), Options{Proxy: http.ProxyURL(relay)}, Target{Key: "x", Probe: probe}); r.State != StateProxyDown {
			t.Errorf("%s: %+v nach %v", probe, r, time.Since(start))
		}
	}
	// ohne Vermittler: der Verbindungsaufbau hängt
	u, _ := url.Parse("http://proxy.example:3128")
	hang := func(ctx context.Context, _, _ string) (net.Conn, error) {
		<-ctx.Done()
		return nil, &net.OpError{Op: "dial", Err: ctx.Err()}
	}
	o := Options{Proxy: http.ProxyURL(u), Timeout: time.Second, Dial: hang}
	if r := Probe(context.Background(), o, Target{Key: "x", Probe: "https://ziel.example/"}); r.State != StateProxyDown {
		t.Errorf("ohne Vermittler: %+v", r)
	}
}

func TestProbeInsideTarget(t *testing.T) {
	var seen atomic.Int32
	up := fakeProxy(t, "ada:"+testPass, "127.0.0.1:1", &seen)
	relay := startRelay(t, up.URL, "ada", testPass)
	for u, want := range map[string]State{"https://nas.haus.example/": StateInside, "http://nas.haus.example/": StateInside, "https://fehlt.example/": StateDNS, "http://fehlt.example/": StateDNS} {
		if r := Probe(context.Background(), Options{Proxy: http.ProxyURL(relay)}, Target{Key: "x", Probe: u}); r.State != want {
			t.Errorf("%s: %+v", u, r)
		}
	}
	if seen.Load() != 0 {
		t.Error("beim Proxy angekommen")
	}
	// schon beim Prüfen neuer Angaben, also vor dem Eintragen
	f, _ := Proxy{URL: up.URL, User: "ada"}.ProbeFunc(testPass, nil)
	if r := Probe(context.Background(), Options{Proxy: f}, Target{Key: "x", Probe: "https://nas.lan/"}); r.State != StateInside {
		t.Errorf("%+v", r)
	}
}

// Ein Tunnel ohne Daten endet von selbst und gibt seinen Platz frei; einer mit Daten bleibt.
func TestRelayTunnelIdle(t *testing.T) {
	up, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer up.Close()
	go func() {
		for {
			c, err := up.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				br := bufio.NewReader(c)
				if _, err := http.ReadRequest(br); err == nil {
					_, _ = io.WriteString(c, "HTTP/1.1 200 OK\r\n\r\n")
					_, _ = io.Copy(c, br)
				}
			}()
		}
	}()
	r := &Relay{Upstream: &url.URL{Scheme: "http", Host: up.Addr().String()}, targets: outside{lookup: testDNS}, idle: 600 * time.Millisecond}
	s := httptest.NewServer(r)
	defer s.Close()
	c, err := net.Dial("tcp", s.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(20 * time.Second))
	_, _ = io.WriteString(c, "CONNECT ziel.example:443 HTTP/1.1\r\nHost: ziel.example:443\r\n\r\n")
	br := bufio.NewReader(c)
	if resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect}); err != nil || resp.StatusCode != 200 {
		t.Fatal(resp, err)
	}
	for i := range 8 { // zusammen länger als die Ruhezeit
		time.Sleep(150 * time.Millisecond)
		_, _ = io.WriteString(c, "x")
		if _, err := br.ReadByte(); err != nil {
			t.Fatalf("mit Daten beendet (%d): %v", i, err)
		}
	}
	if _, err := br.ReadByte(); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("ohne Daten nicht beendet: %v", err)
	}
	for i := 0; r.tunnels.Load() != 0; i++ {
		if i > 100 {
			t.Fatal("Platz nicht frei")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestRelayTunnelLimit(t *testing.T) {
	r := &Relay{Upstream: &url.URL{Scheme: "http", Host: "127.0.0.1:1"}, targets: outside{lookup: testDNS}}
	r.tunnels.Store(relayTunnels)
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodConnect, "ziel.example:443", nil)
	req.Host = "ziel.example:443"
	r.ServeHTTP(w, req)
	if w.Code != 503 || r.tunnels.Load() != relayTunnels {
		t.Errorf("%d %d", w.Code, r.tunnels.Load())
	}
}
