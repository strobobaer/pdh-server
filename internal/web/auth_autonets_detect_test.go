package web

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"strings"
	"testing"
	"time"
)

// Hilfen für die Erkennung des eigenen Netzes: gefälschte Routendateien, /sys und Karten.

func route4Lines(rows ...string) string {
	return "Iface\tDestination\tGateway \tFlags\tRefCnt\tUse\tMetric\tMask\t\tMTU\tWindow\tIRTT\n" + strings.Join(rows, "\n") + "\n"
}

// def4: eine IPv4-Standardroute.
func def4(iface, flags string, metric string) string {
	return fmt.Sprintf("%s\t00000000\t0100A8C0\t%s\t0\t0\t%s\t00000000\t0\t0\t0", iface, flags, metric)
}

// def6: eine IPv6-Standardroute (Metrik hexadezimal, 8 Stellen).
func def6(iface, flags, metric string) string {
	const z = "00000000000000000000000000000000"
	return fmt.Sprintf("%s 00 %s 00 fe80000000000000a1b2c3fffed4e5f6 %s 00000001 00000000 %s %s", z, z, metric, flags, iface)
}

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
		stat: func(p string) (bool, bool) {
			_, f := files[p]
			_, l := links[p]
			return f || l, true
		},
		read: func(p string) (string, bool) { s, ok := files[p]; return s, ok },
		link: func(p string) (string, bool) { s, ok := links[p]; return s, ok },
		list: func(p string) ([]string, bool) {
			var out []string
			add := func(k string) {
				if rest, ok := strings.CutPrefix(k, p+"/"); ok && !strings.Contains(rest, "/") {
					out = append(out, rest)
				}
			}
			for k := range files {
				add(k)
			}
			for k := range links {
				add(k)
			}
			return out, true
		},
	}
}

const physLink = "../../devices/pci0000:00/0000:00:1f.6/net/"
const virtLink = "../../devices/virtual/net/"

// nic: die Angaben einer echten Ethernet-Karte.
func nic(files, links map[string]string, name string) {
	b := "/sys/class/net/" + name
	files[b+"/type"] = "1"
	files[b+"/uevent"] = "INTERFACE=" + name
	files[b+"/device"] = ""
	links[b] = physLink + name
}

func ethSys() sysNet {
	f, l := map[string]string{}, map[string]string{}
	nic(f, l, "eth0")
	nic(f, l, "eth1")
	return fakeSys(f, l)
}

func TestParseDefaultRoutes(t *testing.T) {
	r4 := route4Lines(def4("eth0", "0003", "100"), def4("tailscale0", "0001", "5000"),
		"eth0\t0000A8C0\t00000000\t0001\t0\t0\t100\t00FFFFFF\t0\t0\t0")
	rs, pr := parseDefaultRoutes4(r4)
	if len(pr) != 0 || len(rs) != 2 {
		t.Fatalf("IPv4: %v %v", rs, pr)
	}
	if b := bestRoutes(rs); len(b) != 1 || b[0].iface != "eth0" {
		t.Fatalf("beste Route: %v", b)
	}
	if rs, _ := parseDefaultRoutes4(""); len(rs) != 0 {
		t.Errorf("leer: %v", rs)
	}
	// nicht aktiv und abgewiesen (RTF_REJECT 0x200) zählen nicht
	for name, fl := range map[string]string{"inaktiv": "0002", "abgewiesen": "0201"} {
		if rs, _ := parseDefaultRoutes4(route4Lines(def4("eth0", fl, "100"))); len(rs) != 0 {
			t.Errorf("%s: %v", name, rs)
		}
	}
	// ungültige Metrik: Zeile verworfen und gemeldet – sie gewinnt nie als „0“
	rs, pr = parseDefaultRoutes4(route4Lines(def4("eth0", "0003", "abc"), def4("eth1", "0003", "600")))
	if len(rs) != 1 || rs[0].iface != "eth1" || len(pr) != 1 {
		t.Errorf("ungültige Metrik IPv4: %v %v", rs, pr)
	}
	// IPv6
	r6 := def6("eth0", "00000003", "00000064") + "\n" + def6("lo", "00200200", "ffffffff") + "\n"
	rs, pr = parseDefaultRoutes6(r6)
	if len(pr) != 0 || len(rs) != 1 || rs[0].iface != "eth0" {
		t.Fatalf("IPv6: %v %v", rs, pr)
	}
	if rs, _ := parseDefaultRoutes6(def6("eth0", "00200001", "00000064")); len(rs) != 0 { // reject
		t.Errorf("abgewiesene IPv6-Route: %v", rs)
	}
	src := "00000000000000000000000000000000 00 20010db8000000000000000000000001 40 fe80000000000000a1b2c3fffed4e5f6 00000064 00000001 00000000 00000003 eth0"
	if rs, _ := parseDefaultRoutes6(src); len(rs) != 0 {
		t.Errorf("an Quelladresse gebundene IPv6-Route: %v", rs)
	}
	rs, pr = parseDefaultRoutes6(def6("eth0", "00000003", "zzzz") + "\n" + def6("eth1", "00000003", "00000258"))
	if len(rs) != 1 || rs[0].iface != "eth1" || len(pr) != 1 {
		t.Errorf("ungültige Metrik IPv6: %v %v", rs, pr)
	}
}

func TestSysKind(t *testing.T) {
	mk := func(mod func(f, l map[string]string)) sysNet {
		f, l := map[string]string{}, map[string]string{}
		nic(f, l, "x0")
		if mod != nil {
			mod(f, l)
		}
		return fakeSys(f, l)
	}
	b := "/sys/class/net/x0"
	cases := []struct {
		name    string
		s       sysNet
		want    bool
		problem bool
	}{
		{"echte Karte", mk(nil), true, false},
		{"Brücke", mk(func(f, l map[string]string) { f[b+"/bridge"] = "" }), false, false},
		{"tun/tap", mk(func(f, l map[string]string) { f[b+"/tun_flags"] = "0x1002" }), false, false},
		{"WireGuard", mk(func(f, l map[string]string) { f[b+"/uevent"] = "DEVTYPE=wireguard" }), false, false},
		{"veth", mk(func(f, l map[string]string) { f[b+"/uevent"] = "DEVTYPE=veth" }), false, false},
		{"virtuell", mk(func(f, l map[string]string) { l[b] = virtLink + "x0"; delete(f, b+"/device") }), false, false},
		{"Typ Tunnel", mk(func(f, l map[string]string) { f[b+"/type"] = "65534" }), false, false},
		{"Typ unlesbar", mk(func(f, l map[string]string) { delete(f, b+"/type") }), false, true},
		// Typ lesbar (1), Readlink schlägt fehl, DEVTYPE unbekannt: nie innen, und das steht im Protokoll
		{"Readlink fehlt", mk(func(f, l map[string]string) { delete(l, b); delete(f, b+"/device") }), false, true},
		{"Readlink fehlt, Gerät da", mk(func(f, l map[string]string) { delete(l, b) }), false, true},
		{"uevent unlesbar", mk(func(f, l map[string]string) { delete(f, b+"/uevent") }), false, true},
		{"kein Gerät", mk(func(f, l map[string]string) { delete(f, b+"/device") }), false, true},
	}
	for _, c := range cases {
		ok, pr := c.s.kind("x0")
		if ok != c.want || (pr != "") != c.problem {
			t.Errorf("%s: ok=%v problem=%q", c.name, ok, pr)
		}
	}
	// Name allein ist zusätzlicher Schutz
	f, l := map[string]string{}, map[string]string{}
	nic(f, l, "docker0")
	s := fakeSys(f, l)
	if ok, _ := s.kind("docker0"); ok {
		t.Error("docker0")
	}
	if ok, _ := s.kind("../x"); ok {
		t.Error("Pfad")
	}
	if ok, _ := s.kind(""); ok {
		t.Error("leer")
	}
}

// VLAN und Bündel zählen nur, wenn die Karten darunter ebenfalls echt sind.
func TestSysKindVlanBond(t *testing.T) {
	build := func(lowerReal bool) sysNet {
		f, l := map[string]string{}, map[string]string{}
		nic(f, l, "eth0")
		f["/sys/class/net/eth0.10/type"] = "1"
		f["/sys/class/net/eth0.10/uevent"] = "DEVTYPE=vlan"
		l["/sys/class/net/eth0.10"] = virtLink + "eth0.10"
		l["/sys/class/net/eth0.10/lower_eth0"] = "../eth0"
		if !lowerReal {
			f["/sys/class/net/eth0/bridge"] = ""
		}
		f["/sys/class/net/bond0/type"] = "1"
		f["/sys/class/net/bond0/uevent"] = "DEVTYPE=bond"
		f["/sys/class/net/bond0/bonding"] = ""
		f["/sys/class/net/bond0/bonding/slaves"] = "eth0 eth1"
		l["/sys/class/net/bond0"] = virtLink + "bond0"
		nic(f, l, "eth1")
		return fakeSys(f, l)
	}
	if ok, pr := build(true).kind("eth0.10"); !ok || pr != "" {
		t.Errorf("VLAN über echter Karte: %v %q", ok, pr)
	}
	if ok, _ := build(false).kind("eth0.10"); ok {
		t.Error("VLAN über Brücke")
	}
	if ok, pr := build(true).kind("bond0"); !ok || pr != "" {
		t.Errorf("Bündel über echten Karten: %v %q", ok, pr)
	}
	if ok, _ := build(false).kind("bond0"); ok {
		t.Error("Bündel mit Brücke als Mitglied")
	}
	// VLAN ohne erkennbare Karte darunter: nicht nachweisbar
	f, l := map[string]string{}, map[string]string{}
	f["/sys/class/net/v0/type"] = "1"
	f["/sys/class/net/v0/uevent"] = "DEVTYPE=vlan"
	l["/sys/class/net/v0"] = virtLink + "v0"
	if ok, pr := fakeSys(f, l).kind("v0"); ok || pr == "" {
		t.Errorf("VLAN ohne Unterkarte: %v %q", ok, pr)
	}
}

// IPv6 länger als /64 ... siehe auth_autonets_test.go. Hier: Auswahl der Route und des Netzes.
func src(r4, r6 string, addrs map[string][]string, sys sysNet, s4, s6 string) autoNetsSource {
	parse := func(s string) netip.Addr {
		a, _ := netip.ParseAddr(s)
		return a
	}
	return autoNetsSource{
		readFile: func(f string) ([]byte, error) {
			if strings.HasSuffix(f, "ipv6_route") {
				return []byte(r6), nil
			}
			return []byte(r4), nil
		},
		addrsOf: fakeAddrs(addrs),
		docker:  func() bool { return false },
		sys:     sys,
		srcOf: func(v6 bool) netip.Addr {
			if v6 {
				return parse(s6)
			}
			return parse(s4)
		},
	}
}

func prefixes(l []namedPrefix) string {
	var o []string
	for _, np := range l {
		o = append(o, np.P.String())
	}
	return strings.Join(o, " ")
}

func TestAutoNetsDetect(t *testing.T) {
	addrs := map[string][]string{
		"eth0": {"192.168.1.10/24", "10.77.0.5/24", "2a02:f90:e128:500::14/64", "fd00:20::5/64", "2a02:f90:e128:500::1/128"},
		"eth1": {"10.5.0.7/24"},
	}
	r4 := route4Lines(def4("eth0", "0003", "100"))
	r6 := def6("eth0", "00000003", "00000064") + "\n"
	// Normalfall: je Adressart nur das Netz der Quelladresse – nicht das Gastnetz (10.77.0.0/24) auf derselben Karte
	got, pr := src(r4, r6, addrs, ethSys(), "192.168.1.10", "2a02:f90:e128:500::14").detect()
	if prefixes(got) != "192.168.1.0/24 2a02:f90:e128:500::/64" || len(pr) != 0 {
		t.Fatalf("Normalfall: %q %v", prefixes(got), pr)
	}
	// IPv4-Quelladresse im Gastnetz: dann ist es das Netz der Route
	got, _ = src(r4, "", addrs, ethSys(), "10.77.0.5", "").detect()
	if prefixes(got) != "10.77.0.0/24" {
		t.Errorf("Quelladresse im anderen Netz: %q", prefixes(got))
	}
	// Quelladresse unbekannt: nichts (und ein Problem)
	got, pr = src(r4, "", addrs, ethSys(), "", "").detect()
	if len(got) != 0 || len(pr) != 1 {
		t.Errorf("ohne Quelladresse: %q %v", prefixes(got), pr)
	}
	// Quelladresse gehört nicht zur Karte der Route: nichts
	if got, _ = src(r4, "", addrs, ethSys(), "172.16.9.9", "").detect(); len(got) != 0 {
		t.Errorf("fremde Quelladresse: %q", prefixes(got))
	}
	// Die bevorzugte Route (Metrik 50) führt über einen Tunnel: KEINE Karte dieser Adressart – nicht die
	// nachrangige Ethernet-Route (Metrik 100)
	tun := route4Lines(def4("tailscale0", "0001", "50"), def4("eth0", "0003", "100"))
	if got, _ = src(tun, "", addrs, ethSys(), "192.168.1.10", "").detect(); len(got) != 0 {
		t.Errorf("bevorzugter Tunnel: %q", prefixes(got))
	}
	// Dasselbe mit einer Brücke als bevorzugte Route
	f, l := map[string]string{}, map[string]string{}
	nic(f, l, "eth0")
	f["/sys/class/net/vmbr0/type"] = "1"
	f["/sys/class/net/vmbr0/bridge"] = ""
	l["/sys/class/net/vmbr0"] = virtLink + "vmbr0"
	f["/sys/class/net/vmbr0/uevent"] = ""
	br := route4Lines(def4("vmbr0", "0003", "50"), def4("eth0", "0003", "100"))
	if got, _ = src(br, "", addrs, fakeSys(f, l), "192.168.1.10", "").detect(); len(got) != 0 {
		t.Errorf("bevorzugte Brücke: %q", prefixes(got))
	}
	// gleiche Metrik: nur wenn alle Kandidaten geeignet sind
	tie := route4Lines(def4("eth0", "0003", "100"), def4("eth1", "0003", "100"))
	got, _ = src(tie, "", addrs, ethSys(), "192.168.1.10", "").detect()
	if prefixes(got) != "192.168.1.0/24" { // beide geeignet; nur das Netz der Quelladresse
		t.Errorf("gleiche Metrik, beide echt: %q", prefixes(got))
	}
	tie2 := route4Lines(def4("eth0", "0003", "100"), def4("tailscale0", "0001", "100"))
	if got, _ = src(tie2, "", addrs, ethSys(), "192.168.1.10", "").detect(); len(got) != 0 {
		t.Errorf("gleiche Metrik mit Tunnel: %q", prefixes(got))
	}
	// getrennte Adressarten: Brücke bei IPv6 sperrt IPv4 nicht
	mixed6 := def6("tailscale0", "00000003", "00000032") + "\n" + def6("eth0", "00000003", "00000064") + "\n"
	got, _ = src(r4, mixed6, addrs, ethSys(), "192.168.1.10", "2a02:f90:e128:500::14").detect()
	if prefixes(got) != "192.168.1.0/24" {
		t.Errorf("getrennte Adressarten: %q", prefixes(got))
	}
	// Docker: nichts
	d := src(r4, r6, addrs, ethSys(), "192.168.1.10", "2a02:f90:e128:500::14")
	d.docker = func() bool { return true }
	if got, _ := d.detect(); len(got) != 0 {
		t.Errorf("Docker: %q", prefixes(got))
	}
	// Karte ohne nachweisbare Art: nichts, Problem steht im Ergebnis
	got, pr = src(r4, "", addrs, fakeSys(map[string]string{"/sys/class/net/eth0/type": "1"}, map[string]string{}), "192.168.1.10", "").detect()
	if len(got) != 0 || len(pr) == 0 {
		t.Errorf("unbekannte Art: %q %v", prefixes(got), pr)
	}
	// Lesefehler: nur diese Adressart bleibt leer, die andere gilt weiter
	e := src(r4, r6, addrs, ethSys(), "192.168.1.10", "2a02:f90:e128:500::14")
	e.readFile = func(f string) ([]byte, error) {
		if strings.HasSuffix(f, "ipv6_route") {
			return nil, errors.New("Zugriff verweigert")
		}
		return []byte(r4), nil
	}
	got, pr = e.detect()
	if prefixes(got) != "192.168.1.0/24" || len(pr) != 1 || !strings.Contains(pr[0], "IPv6") {
		t.Errorf("IPv6-Datei nicht lesbar: %q %v", prefixes(got), pr)
	}
	// fehlende IPv6-Datei = IPv6 aus, kein Problem; fehlende IPv4-Datei ist eins
	e.readFile = func(f string) ([]byte, error) {
		if strings.HasSuffix(f, "ipv6_route") {
			return nil, os.ErrNotExist
		}
		return []byte(r4), nil
	}
	if _, pr = e.detect(); len(pr) != 0 {
		t.Errorf("IPv6 aus: %v", pr)
	}
	// Adressen der Karte nicht lesbar: Problem
	e.addrsOf = func(string) ([]net.Addr, error) { return nil, errors.New("x") }
	if got, pr = e.detect(); len(got) != 0 || len(pr) == 0 {
		t.Errorf("Karte nicht lesbar: %q %v", prefixes(got), pr)
	}
}

// Der Erkennungsstand über den echten Erkennungsweg (nicht autoNetsFn): Wechsel der Route oder Adresse wird
// ohne Ablauf der Zeit bemerkt; Umschalten verwirft ihn sofort.
func TestServerNetsCache(t *testing.T) {
	addrs := map[string][]string{"eth0": {"192.168.1.10/24", "192.168.2.10/24"}}
	r4 := route4Lines(def4("eth0", "0003", "100"))
	s4 := "192.168.1.10"
	calls := 0
	h := &Handler{}
	h.autoNetsSrcFn = func() autoNetsSource {
		calls++
		return src(r4, "", addrs, ethSys(), s4, "")
	}
	if got := h.serverNets(); prefixes(got) != "192.168.1.0/24" {
		t.Fatalf("erste Erkennung: %q", prefixes(got))
	}
	// innerhalb der Prüfpause: derselbe Stand ohne neue Abfrage der Quelle
	s4 = "192.168.2.10"
	n := calls
	if got := h.serverNets(); prefixes(got) != "192.168.1.0/24" || calls != n {
		t.Fatalf("in der Prüfpause neu erkannt: %q (%d Aufrufe)", prefixes(got), calls-n)
	}
	// nach der Prüfpause: die geänderte Quelladresse wird bemerkt, obwohl die Zeit nicht abgelaufen ist
	h.autoNetCache.mu.Lock()
	h.autoNetCache.checked = time.Now().Add(-time.Minute / 2)
	h.autoNetCache.mu.Unlock()
	if got := h.serverNets(); prefixes(got) != "192.168.2.0/24" {
		t.Fatalf("Adresswechsel nicht bemerkt: %q", prefixes(got))
	}
	// Wechsel der Standardroute (andere Karte, Tunnel bevorzugt): leer
	r4 = route4Lines(def4("tailscale0", "0001", "10"), def4("eth0", "0003", "100"))
	h.autoNetCache.mu.Lock()
	h.autoNetCache.checked = time.Time{}
	h.autoNetCache.mu.Unlock()
	if got := h.serverNets(); len(got) != 0 {
		t.Fatalf("Routenwechsel nicht bemerkt: %q", prefixes(got))
	}
	// Umschalten verwirft sofort, auch innerhalb der Prüfpause
	r4 = route4Lines(def4("eth0", "0003", "100"))
	s4 = "192.168.1.10"
	h.forgetAutoNets()
	if got := h.serverNets(); prefixes(got) != "192.168.1.0/24" {
		t.Fatalf("nach dem Umschalten: %q", prefixes(got))
	}
	// Ablauf der Zeit: neu erkennen
	r4 = route4Lines(def4("eth0", "0003", "100"))
	s4 = "192.168.2.10"
	h.autoNetCache.mu.Lock()
	h.autoNetCache.at = time.Now().Add(-2 * autoNetsTTL)
	h.autoNetCache.mu.Unlock()
	if got := h.serverNets(); prefixes(got) != "192.168.2.0/24" {
		t.Fatalf("nach Ablauf: %q", prefixes(got))
	}
}
