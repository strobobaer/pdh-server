package web

import (
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const testRoute4 = `Iface	Destination	Gateway 	Flags	RefCnt	Use	Metric	Mask		MTU	Window	IRTT
eth0	00000000	0100A8C0	0003	0	0	100	00000000	0	0	0
eth0	0000A8C0	00000000	0001	0	0	100	00FFFFFF	0	0	0
docker0	000011AC	00000000	0001	0	0	0	0000FFFF	0	0	0
tailscale0	00000000	00000000	0001	0	0	5000	00000000	0	0	0
`

const testRoute6 = `00000000000000000000000000000000 00 00000000000000000000000000000000 00 fe80000000000000a1b2c3fffed4e5f6 00000064 00000001 00000000 00000003 eth0
fe800000000000000000000000000000 40 00000000000000000000000000000000 00 00000000000000000000000000000000 00000100 00000001 00000000 00000001 eth0
00000000000000000000000000000000 00 00000000000000000000000000000000 00 00000000000000000000000000000000 ffffffff 00000001 00000000 00200200 lo
`

func ipnet(s string) *net.IPNet {
	ip, n, _ := net.ParseCIDR(s)
	n.IP = ip
	return n
}

func fakeAddrs(m map[string][]string) func(string) ([]net.Addr, error) {
	return func(name string) ([]net.Addr, error) {
		l, ok := m[name]
		if !ok {
			return nil, errors.New("keine Karte")
		}
		var out []net.Addr
		for _, s := range l {
			out = append(out, ipnet(s))
		}
		return out, nil
	}
}

func TestParseDefaultRouteIfaces(t *testing.T) {
	got := parseDefaultRouteIfaces(testRoute4, testRoute6)
	// tailscale0 (Tunnel) fällt weg, lo (unerreichbar) ebenso; eth0 nur einmal
	if len(got) != 1 || got[0] != "eth0" {
		t.Fatalf("Karten mit Standardroute: %v", got)
	}
	if got := parseDefaultRouteIfaces("", ""); len(got) != 0 {
		t.Errorf("leer: %v", got)
	}
	// Route ohne Merker „aktiv“ zählt nicht
	down := strings.Replace(testRoute4, "0003", "0002", 1)
	if got := parseDefaultRouteIfaces(down, ""); len(got) != 0 {
		t.Errorf("inaktive Route: %v", got)
	}
}

func TestAutoNetsFrom(t *testing.T) {
	addrs := fakeAddrs(map[string][]string{
		"eth0": {
			"192.168.1.10/24",
			"2a02:f90:e128:500::14/64", // Provider-Präfix
			"2a02:f90:e128:500::1/128", // gemeinsame Adresse des Ausfallschutzes: nie
			"fd00:20::5/64",            // ULA
			"fe80::1/64",               // Link-Local: nie
			"192.168.1.99/32",          // mitwandernde Adresse: nie
			"203.0.113.9/24",           // öffentliches IPv4: nie
			"100.101.1.2/32",           // Tailnet: nie
			"2a02:f90:e128:500::77/56", // /56 am Anschluss: nur das /64 der Adresse
		},
		"docker0": {"172.17.0.1/16"},
	})
	got := autoNetsFrom([]string{"eth0", "gibtsnicht"}, addrs)
	var l []string
	for _, np := range got {
		l = append(l, np.P.String())
		if np.Name != autoNetName {
			t.Errorf("Name: %q", np.Name)
		}
	}
	want := []string{"192.168.1.0/24", "2a02:f90:e128:500::/64", "fd00:20::/64"}
	if strings.Join(l, " ") != strings.Join(want, " ") {
		t.Fatalf("Netze: %v, erwartet %v", l, want)
	}
}

func TestAutoNetsDetectFailSafe(t *testing.T) {
	addrs := fakeAddrs(map[string][]string{"eth0": {"192.168.1.10/24"}})
	read := func(f string) ([]byte, error) {
		if strings.HasSuffix(f, "ipv6_route") {
			return []byte(testRoute6), nil
		}
		return []byte(testRoute4), nil
	}
	s := autoNetsSource{readFile: read, addrsOf: addrs, docker: func() bool { return false }}
	if got := s.detect(); len(got) != 1 || got[0].P.String() != "192.168.1.0/24" {
		t.Fatalf("Erkennung: %v", got)
	}
	s.docker = func() bool { return true }
	if got := s.detect(); len(got) != 0 {
		t.Errorf("Docker: %v", got)
	}
	s.docker = nil
	s.readFile = func(string) ([]byte, error) { return nil, os.ErrNotExist }
	if got := s.detect(); len(got) != 0 {
		t.Errorf("nicht lesbar: %v", got)
	}
	s.readFile = read
	s.addrsOf = func(string) ([]net.Addr, error) { return nil, errors.New("x") }
	if got := s.detect(); len(got) != 0 {
		t.Errorf("Karte nicht lesbar: %v", got)
	}
}

func autoCfg() authNetConfig {
	return authNetConfig{Auto: []namedPrefix{
		{netip.MustParsePrefix("192.168.1.0/24"), autoNetName},
		{netip.MustParsePrefix("2a02:f90:e128:500::/64"), autoNetName},
		{netip.MustParsePrefix("fd00:20::/64"), autoNetName},
	}}
}

func TestClassifyOriginAutoNets(t *testing.T) {
	explicit := autoCfg()
	explicit.Inside = []namedPrefix{{netip.MustParsePrefix("10.10.20.0/24"), "Büro"}}
	cases := []struct {
		name   string
		cfg    authNetConfig
		addr   string
		via    originVia
		inside bool
		net    string
	}{
		{"ohne Einstellung: eigenes globales IPv6", autoCfg(), "2a02:f90:e128:500::99", viaDirect, true, autoNetName},
		{"ohne Einstellung: anderes /64 des Providers", autoCfg(), "2a02:f90:e128:501::99", viaDirect, false, ""},
		{"ohne Einstellung: privat wie bisher", autoCfg(), "10.1.2.3", viaDirect, true, ""},
		{"ohne Einstellung: fremdes IPv4", autoCfg(), "203.0.113.7", viaDirect, false, ""},
		{"mit Netzliste: Büro", explicit, "10.10.20.5", viaDirect, true, "Büro"},
		{"mit Netzliste: eigenes IPv4 zusätzlich", explicit, "192.168.1.50", viaDirect, true, autoNetName},
		{"mit Netzliste: eigenes IPv6 zusätzlich", explicit, "2a02:f90:e128:500::5", viaProxy, true, autoNetName},
		{"mit Netzliste: anderes privates Netz bleibt außen", explicit, "10.99.0.1", viaDirect, false, ""},
		{"ULA", explicit, "fd00:20::77", viaDirect, true, autoNetName},
		{"Cloudflare", autoCfg(), "2a02:f90:e128:500::99", viaCloudflare, false, ""},
		{"fremde Kopfzeilen", autoCfg(), "2a02:f90:e128:500::99", viaForeign, false, ""},
		{"unbekannter Weg", autoCfg(), "2a02:f90:e128:500::99", viaUnknown, false, ""},
	}
	for _, c := range cases {
		o := classifyOrigin(netip.MustParseAddr(c.addr), c.via, c.cfg)
		if o.Inside != c.inside || (c.net != "" && o.Net != c.net) {
			t.Errorf("%s: inside=%v net=%q", c.name, o.Inside, o.Net)
		}
		cfg0 := c.cfg
		cfg0.Auto = nil
		if o0 := classifyOrigin(netip.MustParseAddr(c.addr), c.via, cfg0); o.CardNet != o0.CardNet {
			t.Errorf("%s: das eigene Netz darf die Kartennetze nie ändern", c.name)
		}
	}
	// gestörte Einstellung: auch das eigene Netz ist nicht innen
	broken := autoCfg()
	broken.Broken = true
	if o := classifyOrigin(netip.MustParseAddr("192.168.1.50"), viaDirect, broken); o.Inside {
		t.Error("gestörte Einstellung: innen")
	}
	// das Tailnet ist nie das eigene Netz, auch wenn eine Liste es enthielte
	tail := authNetConfig{Auto: []namedPrefix{{netip.MustParsePrefix("100.101.0.0/16"), autoNetName}}}
	if o := classifyOrigin(netip.MustParseAddr("100.101.1.2"), viaDirect, tail); o.Inside || !o.Tailnet {
		t.Errorf("Tailnet: %+v", o)
	}
}

// Wächter: Die automatisch erkannten Netze erweitern nie die Kartennetze – weder in der Einordnung noch in
// der Kartenregel, noch im Quelltext.
func TestAutoNetsNeverCardNets(t *testing.T) {
	for _, cfg := range []authNetConfig{
		autoCfg(),
		{Auto: autoCfg().Auto, Cards: []namedPrefix{{netip.MustParsePrefix("10.10.30.0/24"), "Werkstatt"}}},
		{Auto: autoCfg().Auto, CardsExplicit: true},
	} {
		for _, a := range []string{"2a02:f90:e128:500::99", "fd00:20::77"} {
			o := classifyOrigin(netip.MustParseAddr(a), viaDirect, cfg)
			if !o.Inside {
				t.Errorf("%s: nicht innen", a)
			}
			if a == "2a02:f90:e128:500::99" && o.CardNet {
				t.Errorf("%s: Kartennetz", a)
			}
			cfg0 := cfg
			cfg0.Auto = nil
			o0 := classifyOrigin(netip.MustParseAddr(a), viaDirect, cfg0)
			ok, _ := cardPlaceRule(cfg, o, false)
			ok0, _ := cardPlaceRule(cfg0, o0, false)
			if ok != ok0 {
				t.Errorf("%s: das eigene Netz ändert die Kartenregel", a)
			}
			if a == "2a02:f90:e128:500::99" && ok {
				t.Errorf("%s: Karte über öffentliches IPv6 des eigenen Netzes", a)
			}
		}
	}
	// Quelltext: `.Auto` kommt nur in Dateien vor, die darüber entscheiden (innerhalb), nie in der Kartenregel
	re := regexp.MustCompile(`\bcfg\.Auto\b|\.authNets\([^)]*\)\.Auto\b`)
	files, _ := filepath.Glob("*.go")
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if re.Match(b) && f != "auth_nets.go" && f != "auth_autonets.go" {
			t.Errorf("%s greift auf die automatischen Netze zu – nur auth_nets.go darf das (nie für Karten)", f)
		}
	}
	b, _ := os.ReadFile("auth_card.go")
	if re.Match(b) {
		t.Error("auth_card.go nutzt die automatischen Netze")
	}
}

// Ein Angreifer von außen darf nie ins eigene Netz fallen: gefälschte Weiterleitungs-Kopfzeilen und
// Cloudflare ergeben nie innen; nur die echte Verbindungsadresse zählt.
func TestAutoNetsSpoofing(t *testing.T) {
	cfg := autoCfg()
	own := "2a02:f90:e128:500::99"
	mk := func(remote string, hdr map[string]string) requestOrigin {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = remote
		for k, v := range hdr {
			r.Header.Set(k, v)
		}
		a, via := originAddr(r)
		return classifyOrigin(a, via, cfg)
	}
	// echte Verbindung aus dem eigenen Netz
	if o := mk("["+own+"]:5555", nil); !o.Inside {
		t.Errorf("direkt: %+v", o)
	}
	// fremder Absender schickt eine gefälschte Kopfzeile mit einer Adresse aus dem eigenen Netz
	if o := mk("[2001:db8::7]:5555", map[string]string{"X-Forwarded-For": own}); o.Inside {
		t.Errorf("gefälschte Kopfzeile von außen: %+v", o)
	}
	if o := mk("203.0.113.7:5555", map[string]string{"X-Forwarded-For": own, "CF-Connecting-IP": own}); o.Inside {
		t.Errorf("gefälschte Kopfzeile: %+v", o)
	}
	// Cloudflare-Tunnel (Loopback + CF-Merkmal): nie innen, auch wenn die Adresse im eigenen Netz läge
	if o := mk("127.0.0.1:5555", map[string]string{"X-Forwarded-For": own, "CF-Connecting-IP": own, "Cf-Ray": "x"}); o.Inside {
		t.Errorf("Cloudflare: %+v", o)
	}
	// einziger Weg „innen“ über Proxy: nginx auf diesem Rechner mit der echten Adresse
	if o := mk("127.0.0.1:5555", map[string]string{"X-Forwarded-For": own}); !o.Inside {
		t.Errorf("Proxy mit echter Adresse: %+v", o)
	}
	// ein Absender setzt eigene Adressen links an: es zählt der rechteste Eintrag (die von nginx gesehene Adresse)
	if o := mk("127.0.0.1:5555", map[string]string{"X-Forwarded-For": own + ", 2001:db8::7"}); o.Inside {
		t.Errorf("links angehängte Adresse: %+v", o)
	}
}

// Die Hinweiszeile nennt das eigene Netz des Servers.
func TestOriginLabelAutoNet(t *testing.T) {
	o := classifyOrigin(netip.MustParseAddr("2a02:f90:e128:500::99"), viaDirect, autoCfg())
	if got := o.Label("de"); !strings.Contains(got, "eigenes Netz des Servers") || !strings.Contains(got, "2a02:f90:e128:500::99") {
		t.Errorf("Label: %q", got)
	}
}
