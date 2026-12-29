package inet

import (
	"bufio"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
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
	for in, want := range map[string]string{"": "Bitte", "http://u:p@proxy:1": "eigenen Felder", "socks5://p:1080": "SOCKS", "http://proxy": "fehlt der Port",
		"http://proxy:0": "Port", "http://proxy:99999": "Port", "http://pro xy:1": "unbrauchbar", "http://proxy:1/x": "unbrauchbar", "http://a\"b:1": "unbrauchbar", "http://$(id):1": "unbrauchbar", "http://proxy:1?x=1": "unbrauchbar"} {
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
		Fixed: FixedDirect("srv1", []string{"10.0.0.5", "fd00::5"}), Apt: []string{"spiegel.firma.local", "deb.debian.org", "10.9.9.9"}, Mark: "# M", Exe: "/usr/local/bin/agent"}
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
	r := &Relay{Upstream: u, Log: func(s string) {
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
	for _, bad := range []string{"ziel.example:22", "10.0.0.1:443", "127.0.0.1:443", "localhost:443", "srv:443", "nas.local:443", "[::1]:443", "[fd00::1]:443", "[::ffff:10.0.0.1]:443", "100.70.0.1:443", "169.254.169.254:80"} {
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
