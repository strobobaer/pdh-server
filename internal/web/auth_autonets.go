package web

import (
	"net"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Das eigene Netz des Servers zählt automatisch als „innerhalb“ (0.82.285).
//
// Ermittelt werden die Bereiche der Netzwerkkarte(n), über die die Standardroute (IPv4 und IPv6)
// läuft: das IPv4-Subnetz (nur privat), das globale IPv6-/64 (Provider-Präfix) und ein ULA-/64.
// Sie gelten zusätzlich zu den eingestellten Netzen – nie anstelle davon – und nur für „innerhalb“.
// Als Kartennetz zählen sie nie (Karten bleiben eine bewusste Einstellung, cardPlaceRule).
// Fehler, Docker, fremdes Betriebssystem oder ein Wechsel der Standardroute ergeben eine leere Liste:
// dann gilt es wie bisher (nie mehr als erlaubt).

// autoNetName: Name des Netzes in „Du kommst gerade aus …“.
const autoNetName = "eigenes Netz des Servers"

// autoNetsTTL: so lange gilt ein ermittelter Stand; ändert sich ein Provider-Präfix, zieht das PDH nach.
const autoNetsTTL = 3 * time.Minute

// Karten, die nie „der Server“ sind (virtuelle Brücken, Container, Tunnel, Tailnet).
var autoNetSkipIface = []string{"lo", "docker", "br-", "veth", "virbr", "lxc", "cni", "flannel", "cali",
	"tailscale", "ts", "wg", "tun", "tap", "zt", "vboxnet", "vmnet", "podman", "kube"}

func autoNetIfaceSkipped(name string) bool {
	for _, p := range autoNetSkipIface {
		if name == p || strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

// parseDefaultRouteIfaces liest /proc/net/route (IPv4) und /proc/net/ipv6_route: die Karten mit Standardroute.
func parseDefaultRouteIfaces(route4, route6 string) []string {
	var out []string
	add := func(n string) {
		if n == "" || autoNetIfaceSkipped(n) {
			return
		}
		for _, x := range out {
			if x == n {
				return
			}
		}
		out = append(out, n)
	}
	for i, line := range strings.Split(route4, "\n") {
		f := strings.Fields(line)
		// Iface Destination Gateway Flags RefCnt Use Metric Mask …
		if i == 0 || len(f) < 8 || f[1] != "00000000" || f[7] != "00000000" {
			continue
		}
		if fl, err := strconv.ParseUint(f[3], 16, 32); err != nil || fl&1 == 0 { // RTF_UP
			continue
		}
		add(f[0])
	}
	for _, line := range strings.Split(route6, "\n") {
		f := strings.Fields(line)
		// dest(32) plen src(32) slen nexthop metric refcnt use flags iface
		if len(f) < 10 || f[0] != "00000000000000000000000000000000" || f[1] != "00" {
			continue
		}
		if fl, err := strconv.ParseUint(f[8], 16, 32); err != nil || fl&1 == 0 {
			continue
		}
		add(f[9])
	}
	return out
}

// autoNetPrefix macht aus einer Adresse mit Länge einer Netzwerkkarte den Bereich, der automatisch als
// innen gilt – oder ok=false. IPv4: nur privat, keine /32 (mitwandernde Adresse), mindestens /8.
// IPv6: ULA (fc00::/7) oder globale Adresse; keine /128 (gemeinsame Adresse des Ausfallschutzes), nie
// größer als /48 (Anschlüsse mit /56 oder /48 liefern das /64 der Adresse), nie kleiner als /64.
func autoNetPrefix(p netip.Prefix) (netip.Prefix, bool) {
	a := normAddr(p.Addr())
	if !a.IsValid() || a.IsLoopback() || a.IsUnspecified() || a.IsMulticast() || a.IsLinkLocalUnicast() || isTailnetAddr(a) {
		return netip.Prefix{}, false
	}
	bits := p.Bits()
	if a.Is4() {
		if bits < 8 || bits >= 32 || !defaultPrivate(a) {
			return netip.Prefix{}, false
		}
		q := netip.PrefixFrom(a, bits).Masked()
		if authRangeWhy(q) >= 0 {
			return netip.Prefix{}, false
		}
		return q, true
	}
	if bits < 48 || bits >= 128 {
		return netip.Prefix{}, false
	}
	if !a.IsGlobalUnicast() { // ULA zählt als Unicast mit IsPrivate; alles andere (z. B. ::1) nicht
		return netip.Prefix{}, false
	}
	if !a.IsPrivate() && !netip.MustParsePrefix("2000::/3").Contains(a) {
		return netip.Prefix{}, false
	}
	// immer das /64 des Anschlusses (bei /48 oder /56 nur das /64 dieser Adresse)
	return netip.PrefixFrom(a, 64).Masked(), true
}

// autoNetsFrom bildet die Liste aus den Karten mit Standardroute. addrsOf liefert die Adressen einer Karte.
func autoNetsFrom(ifaces []string, addrsOf func(string) ([]net.Addr, error)) []namedPrefix {
	var out []namedPrefix
	seen := map[netip.Prefix]bool{}
	for _, name := range ifaces {
		addrs, err := addrsOf(name)
		if err != nil {
			continue
		}
		for _, ad := range addrs {
			ipn, ok := ad.(*net.IPNet)
			if !ok {
				continue
			}
			ones, bitsTotal := ipn.Mask.Size()
			if bitsTotal == 0 {
				continue
			}
			ip, ok := netip.AddrFromSlice(ipn.IP)
			if !ok {
				continue
			}
			q, ok := autoNetPrefix(netip.PrefixFrom(normAddr(ip), ones))
			if !ok || seen[q] {
				continue
			}
			seen[q] = true
			out = append(out, namedPrefix{P: q, Name: autoNetName})
		}
	}
	return out
}

// autoNetsSource: woher die Ermittlung ihre Angaben nimmt (Tests tauschen sie aus).
type autoNetsSource struct {
	readFile func(string) ([]byte, error)
	addrsOf  func(string) ([]net.Addr, error)
	docker   func() bool
}

func systemAutoNetsSource() autoNetsSource {
	return autoNetsSource{
		readFile: os.ReadFile,
		addrsOf: func(n string) ([]net.Addr, error) {
			ifc, err := net.InterfaceByName(n)
			if err != nil {
				return nil, err
			}
			return ifc.Addrs()
		},
		docker: inDocker,
	}
}

// detect liefert die eigenen Netze. Im Docker-Betrieb (Brücken-Adressen sagen nichts über das Netz
// des Hauses) und bei jedem Fehler: leer.
func (s autoNetsSource) detect() []namedPrefix {
	if s.docker != nil && s.docker() {
		return nil
	}
	r4, e4 := s.readFile("/proc/net/route")
	r6, e6 := s.readFile("/proc/net/ipv6_route")
	if e4 != nil && e6 != nil {
		return nil
	}
	return autoNetsFrom(parseDefaultRouteIfaces(string(r4), string(r6)), s.addrsOf)
}

// autoNetCache: kurzer Zwischenspeicher je Server.
type autoNetCache struct {
	mu    sync.Mutex
	list  []namedPrefix
	at    time.Time
	valid bool
}

// serverNets liefert die automatisch erkannten eigenen Netze (höchstens autoNetsTTL alt).
func (h *Handler) serverNets() []namedPrefix {
	if h.autoNetsFn != nil { // nur Tests
		return h.autoNetsFn()
	}
	c := &h.autoNetCache
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.valid && time.Since(c.at) < autoNetsTTL {
		return c.list
	}
	c.list, c.at, c.valid = systemAutoNetsSource().detect(), time.Now(), true
	return c.list
}

// pickAuto: liegt die Adresse in einem der automatisch erkannten Netze?
func pickAuto(a netip.Addr, list []namedPrefix) bool {
	for _, np := range list {
		if np.P.Contains(a) {
			return true
		}
	}
	return false
}
