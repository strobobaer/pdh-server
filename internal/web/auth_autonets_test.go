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

// fakeSys: ein Abbild von /sys/class/net. files: Pfad → Inhalt (leer erlaubt), links: Pfad → Linkziel.
func fakeSys(files map[string]string, links map[string]string) sysNet {
	return sysNet{
		exists: func(p string) bool { _, ok := files[p]; return ok },
		read:   func(p string) (string, bool) { s, ok := files[p]; return s, ok },
		link:   func(p string) (string, bool) { s, ok := links[p]; return s, ok },
	}
}

// ethSys: eth0 ist eine echte Karte (Ethernet, nicht virtuell).
func ethSys() sysNet {
	return fakeSys(map[string]string{
		"/sys/class/net/eth0/type":   "1",
		"/sys/class/net/eth0/uevent": "INTERFACE=eth0",
	}, map[string]string{"/sys/class/net/eth0": "../../devices/pci0000:00/0000:00:1f.6/net/eth0"})
}

func TestParseDefaultRoute(t *testing.T) {
	// tailscale0 (Tunnel) fällt weg, lo (unerreichbar) ebenso; eth0 nur einmal
	if got := parseDefaultRoute4(testRoute4); len(got) != 1 || got[0] != "eth0" {
		t.Fatalf("IPv4-Karten mit Standardroute: %v", got)
	}
	if got := parseDefaultRoute6(testRoute6); len(got) != 1 || got[0] != "eth0" {
		t.Fatalf("IPv6-Karten mit Standardroute: %v", got)
	}
	if got := parseDefaultRoute4(""); len(got) != 0 {
		t.Errorf("leer: %v", got)
	}
	if got := parseDefaultRoute6(""); len(got) != 0 {
		t.Errorf("leer: %v", got)
	}
	// Route ohne Merker „aktiv“ zählt nicht
	down := strings.Replace(testRoute4, "0003", "0002", 1)
	if got := parseDefaultRoute4(down); len(got) != 0 {
		t.Errorf("inaktive Route: %v", got)
	}
	// abgewiesene Route (RTF_REJECT 0x200) zählt nicht
	rej4 := strings.Replace(testRoute4, "0003", "0201", 1)
	if got := parseDefaultRoute4(rej4); len(got) != 0 {
		t.Errorf("abgewiesene IPv4-Route: %v", got)
	}
	// IPv6: RTF_REJECT (0x00200000) und Quelladresse (srcdst-Route) zählen nicht
	rej6 := strings.Replace(testRoute6, "00000003 eth0", "00200001 eth0", 1)
	if got := parseDefaultRoute6(rej6); len(got) != 0 {
		t.Errorf("abgewiesene IPv6-Route: %v", got)
	}
	src6 := strings.Replace(testRoute6, "00000000000000000000000000000000 00 fe80", "20010db8000000000000000000000001 40 fe80", 1)
	if got := parseDefaultRoute6(src6); len(got) != 0 {
		t.Errorf("an Quelladresse gebundene IPv6-Route: %v", got)
	}
	// zwei Karten: nur die mit der niedrigsten Metrik
	two := testRoute4 + "wlan0	00000000	0100A8C0	0003	0	0	600	00000000	0	0	0\n"
	if got := parseDefaultRoute4(two); len(got) != 1 || got[0] != "eth0" {
		t.Errorf("zwei Karten: %v", got)
	}
}

func TestSysIfaceIsReal(t *testing.T) {
	mk := func(extra map[string]string, link string) sysNet {
		f := map[string]string{"/sys/class/net/x0/type": "1", "/sys/class/net/x0/uevent": ""}
		for k, v := range extra {
			f["/sys/class/net/x0/"+k] = v
		}
		return fakeSys(f, map[string]string{"/sys/class/net/x0": link})
	}
	phys := "../../devices/pci0000:00/net/x0"
	virt := "../../devices/virtual/net/x0"
	cases := []struct {
		name string
		s    sysNet
		want bool
	}{
		{"echte Karte", mk(nil, phys), true},
		{"Brücke", mk(map[string]string{"bridge": ""}, virt), false},
		{"tun/tap", mk(map[string]string{"tun_flags": "0x1002"}, virt), false},
		{"WireGuard", mk(map[string]string{"uevent": "DEVTYPE=wireguard"}, virt), false},
		{"veth", mk(map[string]string{"uevent": "DEVTYPE=veth"}, virt), false},
		{"virtuell ohne Art", mk(nil, virt), false},
		{"VLAN", mk(map[string]string{"uevent": "DEVTYPE=vlan"}, virt), true},
		{"Bündel", mk(map[string]string{"uevent": "DEVTYPE=bond"}, virt), true},
		{"Typ Tunnel", fakeSys(map[string]string{"/sys/class/net/x0/type": "65534"}, map[string]string{"/sys/class/net/x0": phys}), false},
		{"Typ unlesbar", fakeSys(map[string]string{}, map[string]string{"/sys/class/net/x0": phys}), false},
	}
	for _, c := range cases {
		if got := c.s.ifaceIsReal("x0"); got != c.want {
			t.Errorf("%s: %v, erwartet %v", c.name, got, c.want)
		}
	}
	// Name allein genügt als zusätzlicher Schutz: eine „docker0“ mit Ethernet-Typ ist nie das Hausnetz
	s := fakeSys(map[string]string{"/sys/class/net/docker0/type": "1"}, map[string]string{"/sys/class/net/docker0": phys})
	if s.ifaceIsReal("docker0") || s.ifaceIsReal("../x") || s.ifaceIsReal("") {
		t.Error("Name docker0 / Pfad")
	}
}

// IPv6 länger als /64: genau das eingestellte Netz, nie das umgebende /64.
func TestAutoNetPrefixLongIPv6(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"2a02:f90:e128:500::14/80", "2a02:f90:e128:500::/80"},
		{"2a02:f90:e128:500:0:1:2:3/96", "2a02:f90:e128:500:0:1::/96"},
		{"2a02:f90:e128:500::14/65", "2a02:f90:e128:500::/65"},
		{"2a02:f90:e128:500::14/127", "2a02:f90:e128:500::14/127"},
		{"2a02:f90:e128:500::14/64", "2a02:f90:e128:500::/64"},
		{"2a02:f90:e128:500::14/56", "2a02:f90:e128:500::/64"},
		{"2a02:f90:e128:500::14/48", "2a02:f90:e128:500::/64"},
	} {
		q, ok := autoNetPrefix(netip.MustParsePrefix(c.in))
		if !ok || q.String() != c.want {
			t.Errorf("%s: %v %v, erwartet %s", c.in, q, ok, c.want)
		}
	}
	for _, in := range []string{"2a02:f90:e128:500::14/128", "2a02:f90::1/47"} {
		if _, ok := autoNetPrefix(netip.MustParsePrefix(in)); ok {
			t.Errorf("%s darf nicht zählen", in)
		}
	}
	// gleiche /64, außerhalb des eingestellten /80 → außen
	cfg := authNetConfig{Auto: []namedPrefix{{netip.MustParsePrefix("2a02:f90:e128:500::/80"), autoNetName}}}
	if o := classifyOrigin(netip.MustParseAddr("2a02:f90:e128:500::99"), viaDirect, cfg); !o.Inside {
		t.Error("innerhalb des /80 muss innen sein")
	}
	if o := classifyOrigin(netip.MustParseAddr("2a02:f90:e128:500:1::99"), viaDirect, cfg); o.Inside {
		t.Error("gleiches /64, außerhalb des /80: muss außen sein")
	}
}

// Die Adressarten sind getrennt: IPv4 nur von der Karte der IPv4-Standardroute, IPv6 nur von der der IPv6-Route.
func TestAutoNetsFamiliesSeparate(t *testing.T) {
	addrs := fakeAddrs(map[string][]string{
		"eth0": {"192.168.1.10/24", "2a02:f90:e128:500::14/64"},
		"eth1": {"10.5.0.7/24", "fd00:77::5/64"},
	})
	got := autoNetsFrom([]string{"eth0"}, []string{"eth1"}, addrs)
	var l []string
	for _, np := range got {
		l = append(l, np.P.String())
	}
	if strings.Join(l, " ") != "192.168.1.0/24 fd00:77::/64" {
		t.Fatalf("getrennt: %v", l)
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
	got := autoNetsFrom([]string{"eth0", "gibtsnicht"}, []string{"eth0"}, addrs)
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
	s := autoNetsSource{readFile: read, addrsOf: addrs, docker: func() bool { return false }, sys: ethSys()}
	if got, pr := s.detect(); len(got) != 1 || got[0].P.String() != "192.168.1.0/24" || len(pr) != 0 {
		t.Fatalf("Erkennung: %v %v", got, pr)
	}
	// eine Brücke als Karte der Standardroute: nichts
	bridge := s
	bridge.sys = fakeSys(map[string]string{"/sys/class/net/eth0/type": "1", "/sys/class/net/eth0/bridge": ""},
		map[string]string{"/sys/class/net/eth0": "../../devices/virtual/net/eth0"})
	if got, _ := bridge.detect(); len(got) != 0 {
		t.Errorf("Brücke: %v", got)
	}
	// ohne Angaben zur Kartenart: nichts (nie raten)
	none := s
	none.sys = fakeSys(nil, nil)
	if got, _ := none.detect(); len(got) != 0 {
		t.Errorf("Kartenart unbekannt: %v", got)
	}
	s.docker = func() bool { return true }
	if got, _ := s.detect(); len(got) != 0 {
		t.Errorf("Docker: %v", got)
	}
	s.docker = nil
	s.readFile = func(string) ([]byte, error) { return nil, os.ErrNotExist }
	if got, pr := s.detect(); len(got) != 0 || len(pr) != 1 { // IPv4 fehlt: Problem; IPv6 fehlt: kein Problem
		t.Errorf("nicht lesbar: %v %v", got, pr)
	}
	s.readFile = read
	s.addrsOf = func(string) ([]net.Addr, error) { return nil, errors.New("x") }
	if got, _ := s.detect(); len(got) != 0 {
		t.Errorf("Karte nicht lesbar: %v", got)
	}
	// Lesefehler einer Routendatei: nur diese Adressart bleibt leer, die andere gilt weiter
	s.addrsOf = fakeAddrs(map[string][]string{"eth0": {"192.168.1.10/24", "2a02:f90:e128:500::14/64"}})
	s.readFile = func(f string) ([]byte, error) {
		if strings.HasSuffix(f, "ipv6_route") {
			return nil, errors.New("Zugriff verweigert")
		}
		return []byte(testRoute4), nil
	}
	got, pr := s.detect()
	if len(got) != 1 || got[0].P.String() != "192.168.1.0/24" || len(pr) != 1 || !strings.Contains(pr[0], "IPv6") {
		t.Errorf("IPv6-Datei nicht lesbar: %v %v", got, pr)
	}
}

// Änderungen des Standes stehen genau einmal im Protokoll (logAutoNetsChange meldet nur bei Änderung).
func TestAutoNetsStateChangeOnce(t *testing.T) {
	var c autoNetCache
	l1 := []namedPrefix{{netip.MustParsePrefix("192.168.1.0/24"), autoNetName}}
	logAutoNetsChange(&c, nil, nil)
	s0 := c.lastState
	logAutoNetsChange(&c, l1, nil)
	if c.lastState == s0 {
		t.Error("Änderung nicht erkannt")
	}
	s1 := c.lastState
	logAutoNetsChange(&c, l1, nil)
	if c.lastState != s1 {
		t.Error("gleicher Stand ändert den Merker")
	}
	logAutoNetsChange(&c, l1, []string{"IPv6-Routen nicht lesbar: x"})
	if c.lastState == s1 {
		t.Error("neues Problem nicht erkannt")
	}
}

// IPv4 über IPv6 verpackt (::ffff:a.b.c.d) kommt als dieselbe Adresse an wie die IPv4-Adresse –
// vom Eingang der Anfrage bis zur Einordnung.
func TestAutoNetsIPv4Mapped(t *testing.T) {
	cfg := authNetConfig{
		Inside: []namedPrefix{{netip.MustParsePrefix("10.10.20.0/24"), "Büro"}},
		Auto:   []namedPrefix{{netip.MustParsePrefix("192.168.1.0/24"), autoNetName}},
	}
	mk := func(remote string, hdr map[string]string) requestOrigin {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = remote
		for k, v := range hdr {
			r.Header.Set(k, v)
		}
		a, via := originAddr(r)
		return classifyOrigin(a, via, cfg)
	}
	if o := mk("[::ffff:192.168.1.50]:5555", nil); !o.Inside || o.Net != autoNetName {
		t.Errorf("verpackte eigene Adresse: %+v", o)
	}
	if o := mk("[::ffff:10.10.20.5]:5555", nil); !o.Inside || o.Net != "Büro" {
		t.Errorf("verpackte Büro-Adresse: %+v", o)
	}
	if o := mk("[::ffff:203.0.113.7]:5555", nil); o.Inside {
		t.Errorf("verpackte fremde Adresse: %+v", o)
	}
	if o := mk("127.0.0.1:5555", map[string]string{"X-Forwarded-For": "::ffff:192.168.1.50"}); !o.Inside {
		t.Errorf("verpackt über Proxy: %+v", o)
	}
	if o := mk("127.0.0.1:5555", map[string]string{"X-Forwarded-For": "::ffff:203.0.113.7"}); o.Inside {
		t.Errorf("verpackt fremd über Proxy: %+v", o)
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

// Die Nachricht nach „Angleichen“ nennt genau die Haken, die wirklich weggefallen sind.
func TestAdoptClearedMsg(t *testing.T) {
	for _, c := range []struct {
		in, cards bool
		want      string
	}{
		{true, true, "die Haken „innerhalb“ und „Karten erlaubt“ wurden entfernt."},
		{true, false, "der Haken „innerhalb“ wurde entfernt."},
		{false, true, "der Haken „Karten erlaubt“ wurde entfernt."},
		{false, false, ""},
	} {
		got := adoptClearedMsg("Büro", "UniFi", c.in, c.cards)
		if c.want == "" && got != "" || c.want != "" && !strings.HasSuffix(got, c.want) {
			t.Errorf("in=%v cards=%v: %q", c.in, c.cards, got)
		}
		if c.in != c.cards && strings.Contains(got, "und „") {
			t.Errorf("nennt beide Haken: %q", got)
		}
	}
}

// Die Hinweiszeile nennt das eigene Netz des Servers.
func TestOriginLabelAutoNet(t *testing.T) {
	o := classifyOrigin(netip.MustParseAddr("2a02:f90:e128:500::99"), viaDirect, autoCfg())
	if got := o.Label("de"); !strings.Contains(got, "eigenes Netz des Servers") || !strings.Contains(got, "2a02:f90:e128:500::99") {
		t.Errorf("Label: %q", got)
	}
}
