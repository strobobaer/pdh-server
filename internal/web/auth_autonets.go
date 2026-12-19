package web

import (
	"errors"
	"fmt"
	"hash/fnv"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Das eigene Netz des Servers zählt automatisch als „innerhalb“ (0.82.285).
//
// Ermittelt wird, über welche Netzwerkkarte die Standardroute wirklich läuft – getrennt je Adressart.
// Zuerst gilt die Route mit der besten Metrik (gültige, aktive, nicht abgewiesene Zeilen; IPv6 ohne
// Quelladresse), danach erst wird die Karte geprüft. Führt die bevorzugte Route über einen Tunnel, eine
// Brücke oder eine nicht nachweisbare Karte, zählt für diese Adressart nichts (nie die nachrangige Route).
// Gibt es mehrere gleichrangige Routen, bleibt die Adressart leer. Von der Karte zählt nur ein eindeutiges Netz,
// unabhängig von einem Zielrechner: bei IPv4 das Netz, in dem das Gateway der Standardroute liegt, bei IPv6 das
// einzige globale oder ULA-Netz der Karte (mehrere Netze: nichts, bitte von Hand eintragen). Aus dem
// IPv4-Subnetz (nur privat) wird genau dieses Subnetz, aus dem IPv6-Netz das /64 (bei einem Netz länger als /64
// genau das eingestellte).
// Eine Karte gilt nur, wenn sie als echte Ethernet-/WLAN-Karte nachgewiesen ist (sysNet.kind).
// Sie gelten zusätzlich zu den eingestellten Netzen – nie anstelle davon – und nur für „innerhalb“.
// Als Kartennetz zählen sie nie (Karten bleiben eine bewusste Einstellung, cardPlaceRule).
// Fehler, Docker, fremdes Betriebssystem, ein ausgeschalteter Schalter oder ein Wechsel der Standardroute
// ergeben eine leere Liste: dann gilt es wie bisher (nie mehr als erlaubt). Ein Administrator kann die
// Erkennung im Schalter „Eigenes Netz automatisch als innen zählen“ (keyAuthAutoNets) ausschalten.

// autoNetName: Name des Netzes in „Du kommst gerade aus …“.
const autoNetName = "eigenes Netz des Servers"

// keyAuthAutoNets: „0“ = die Erkennung des eigenen Netzes ist ausgeschaltet (app_settings). Fehlt der
// Wert, ist sie eingeschaltet.
const keyAuthAutoNets = "auth_auto_nets"

const (
	autoNetsTTL        = 60 * time.Second // so lange gilt ein ermittelter Stand höchstens
	autoNetsCheckEvery = 5 * time.Second  // so oft wird bei einem Treffer geprüft, ob sich Routen oder Adresse änderten
)

// Karten, die nie „der Server“ sind (virtuelle Brücken, Container, Tunnel, Tailnet) – als zusätzlicher
// Schutz neben der Prüfung der Kartenart.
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

// defaultRoute: eine gültige Standardroute mit Karte und Metrik.
type defaultRoute struct {
	iface  string
	metric uint64
	gw     netip.Addr // Gateway (ungültig/unspezifiziert = keiner)
}

// gw4: das Gateway einer Zeile aus /proc/net/route (Hexzahl, niedrigstwertiges Byte zuerst).
func gw4(s string) netip.Addr {
	v, err := strconv.ParseUint(s, 16, 32)
	if err != nil {
		return netip.Addr{}
	}
	return netip.AddrFrom4([4]byte{byte(v), byte(v >> 8), byte(v >> 16), byte(v >> 24)})
}

// gw6: der nächste Knoten einer Zeile aus /proc/net/ipv6_route (32 Hexzeichen).
func gw6(s string) netip.Addr {
	if len(s) != 32 {
		return netip.Addr{}
	}
	var b [16]byte
	for i := 0; i < 16; i++ {
		v, err := strconv.ParseUint(s[2*i:2*i+2], 16, 8)
		if err != nil {
			return netip.Addr{}
		}
		b[i] = byte(v)
	}
	return netip.AddrFrom16(b)
}

// bestRoutes liefert die Routen mit der niedrigsten Metrik (die Route, die wirklich genommen wird).
func bestRoutes(rs []defaultRoute) []defaultRoute {
	if len(rs) == 0 {
		return nil
	}
	sort.SliceStable(rs, func(i, j int) bool { return rs[i].metric < rs[j].metric })
	var out []defaultRoute
	for _, r := range rs {
		if r.metric != rs[0].metric {
			break
		}
		out = append(out, r)
	}
	return out
}

// parseDefaultRoutes4 liest /proc/net/route: alle gültigen Standardrouten (aktiv, nicht abgewiesen).
// Eine Zeile mit unlesbarer Metrik wird verworfen und als Problem gemeldet.
func parseDefaultRoutes4(route4 string) (rs []defaultRoute, problems []string) {
	for i, line := range strings.Split(route4, "\n") {
		f := strings.Fields(line)
		// Iface Destination Gateway Flags RefCnt Use Metric Mask …
		if i == 0 || len(f) < 8 || f[1] != "00000000" || f[7] != "00000000" {
			continue
		}
		fl, err := strconv.ParseUint(f[3], 16, 32)
		if err != nil || fl&0x1 == 0 || fl&0x200 != 0 { // RTF_UP; RTF_REJECT
			continue
		}
		m, err := strconv.ParseUint(f[6], 10, 64)
		if err != nil {
			problems = append(problems, "IPv4-Standardroute mit unlesbarer Metrik verworfen")
			continue
		}
		rs = append(rs, defaultRoute{f[0], m, gw4(f[2])})
	}
	return rs, problems
}

// parseDefaultRoutes6 liest /proc/net/ipv6_route: alle gültigen Standardrouten (aktiv, nicht abgewiesen,
// ohne Quelladresse).
func parseDefaultRoutes6(route6 string) (rs []defaultRoute, problems []string) {
	const zeros = "00000000000000000000000000000000"
	for _, line := range strings.Split(route6, "\n") {
		f := strings.Fields(line)
		// dest(32) plen src(32) slen nexthop metric refcnt use flags iface
		if len(f) < 10 || f[0] != zeros || f[1] != "00" {
			continue
		}
		if f[2] != zeros || f[3] != "00" { // an eine Quelladresse gebunden
			continue
		}
		fl, err := strconv.ParseUint(f[8], 16, 32)
		if err != nil || fl&0x1 == 0 || fl&0x00200000 != 0 || fl&0x00000200 != 0 { // UP; REJECT
			continue
		}
		m, err := strconv.ParseUint(f[5], 16, 64)
		if err != nil {
			problems = append(problems, "IPv6-Standardroute mit unlesbarer Metrik verworfen")
			continue
		}
		if m == 0xffffffff { // Sperrroute
			continue
		}
		rs = append(rs, defaultRoute{f[9], m, gw6(f[4])})
	}
	return rs, problems
}

// autoNetPrefix macht aus einer Adresse mit Länge einer Netzwerkkarte den Bereich, der automatisch als
// innen gilt – oder ok=false. IPv4: nur privat, keine /32 (mitwandernde Adresse), mindestens /8.
// IPv6: ULA (fc00::/7) oder globale Adresse; keine /128 (gemeinsame Adresse des Ausfallschutzes), nie
// größer als /48 (Anschlüsse mit /56 oder /48 liefern nur das /64 der Adresse). Ein Netz länger als /64
// (/65 bis /127) gilt genau so, wie es eingestellt ist – nie das umgebende /64.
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
	if bits > 64 { // genau das eingestellte Netz, nicht das umgebende /64
		return netip.PrefixFrom(a, bits).Masked(), true
	}
	// bei /48 oder /56 nur das /64 dieser Adresse
	return netip.PrefixFrom(a, 64).Masked(), true
}

// netOnCard bestimmt das eine Netz der Standardroute auf ihrer Karte – eindeutig oder gar keins.
// IPv4: das private Subnetz der Karte, das das Gateway der Standardroute enthält. IPv6: das einzige
// erlaubte (globale oder ULA) /64-Netz auf der Karte; gibt es mehrere, bleibt es leer (kein Raten).
// ok=false mit Problem: mehrdeutig oder Adressen nicht lesbar; ok=false ohne Problem: nichts Passendes.
func netOnCard(r defaultRoute, v6 bool, addrsOf func(string) ([]net.Addr, error)) (namedPrefix, bool, string) {
	addrs, err := addrsOf(r.iface)
	if err != nil {
		return namedPrefix{}, false, "Adressen der Karte " + r.iface + " nicht lesbar"
	}
	seen := map[netip.Prefix]bool{}
	var cands []netip.Prefix
	for _, ad := range addrs {
		ipn, ok := ad.(*net.IPNet)
		if !ok {
			continue
		}
		ones, bitsTotal := ipn.Mask.Size()
		ip, ok := netip.AddrFromSlice(ipn.IP)
		if bitsTotal == 0 || !ok {
			continue
		}
		ip = normAddr(ip)
		if ip.Is6() != v6 {
			continue
		}
		q, ok := autoNetPrefix(netip.PrefixFrom(ip, ones))
		if !ok || seen[q] {
			continue
		}
		if !v6 && !(r.gw.IsValid() && !r.gw.IsUnspecified() && q.Contains(r.gw)) {
			continue // IPv4: nur das Netz, in dem das Gateway liegt
		}
		seen[q] = true
		cands = append(cands, q)
	}
	switch len(cands) {
	case 0:
		return namedPrefix{}, false, ""
	case 1:
		return namedPrefix{P: cands[0], Name: autoNetName}, true, ""
	}
	return namedPrefix{}, false, "mehrere Netze auf dem Anschluss " + r.iface + " – bitte von Hand eintragen"
}

// sysNet: Lesezugriff auf /sys/class/net (Tests tauschen ihn aus).
type sysNet struct {
	stat func(path string) (exists, known bool) // known=false: nicht prüfbar (Zugriffsfehler)
	read func(path string) (string, bool)
	link func(path string) (string, bool)
	list func(path string) ([]string, bool)
	// resolve löst alle Links auf (EvalSymlinks); ok=false bei hängendem Link.
	resolve func(path string) (string, bool)
}

func systemSysNet() sysNet {
	return sysNet{
		stat: func(p string) (bool, bool) {
			_, err := os.Stat(p)
			if err == nil {
				return true, true
			}
			return false, errors.Is(err, os.ErrNotExist)
		},
		read: func(p string) (string, bool) {
			b, err := os.ReadFile(p)
			return strings.TrimSpace(string(b)), err == nil
		},
		link: func(p string) (string, bool) {
			s, err := os.Readlink(p)
			return s, err == nil
		},
		resolve: func(p string) (string, bool) {
			r, err := filepath.EvalSymlinks(p)
			return filepath.ToSlash(r), err == nil
		},
		list: func(p string) ([]string, bool) {
			es, err := os.ReadDir(p)
			if err != nil {
				return nil, false
			}
			var out []string
			for _, e := range es {
				out = append(out, e.Name())
			}
			return out, true
		},
	}
}

// kind: Ist name eine nachgewiesene echte Netzwerkkarte (Ethernet oder WLAN am Gerät, auch VLAN und Bündel
// über echten Karten)? ok=false: nein. problem ≠ "": nein, weil sich die Art nicht nachweisen ließ (wird
// einmal protokolliert); problem = "" bei ok=false heißt eindeutig „keine echte Karte“ (Brücke, Tunnel …).
// Ohne positiven Nachweis (Typ lesbar und 1, kein bridge/tun, uevent lesbar, Readlink lesbar und nicht
// virtuell, Gerät vorhanden) zählt die Karte nie.
func (s sysNet) kind(name string) (bool, string) { return s.kindDepth(name, 0) }

func (s sysNet) kindDepth(name string, depth int) (bool, string) {
	if name == "" || strings.ContainsAny(name, "/\\") || autoNetIfaceSkipped(name) {
		return false, ""
	}
	if depth > 3 {
		return false, "Karte " + name + ": zu viele Ebenen"
	}
	if s.stat == nil || s.read == nil || s.link == nil || s.list == nil {
		return false, "Kartenart nicht prüfbar"
	}
	base := "/sys/class/net/" + name
	unknown := "Karte " + name + ": Art nicht nachweisbar"
	t, ok := s.read(base + "/type")
	if !ok {
		return false, unknown
	}
	if t != "1" { // 1 = Ethernet; Tunnel haben 65534 u. a.
		return false, ""
	}
	for _, m := range []string{"/bridge", "/tun_flags"} {
		ex, known := s.stat(base + m)
		if !known {
			return false, unknown
		}
		if ex {
			return false, ""
		}
	}
	u, ok := s.read(base + "/uevent")
	if !ok {
		return false, unknown
	}
	devtype := ""
	for _, l := range strings.Split(u, "\n") {
		if v, found := strings.CutPrefix(strings.TrimSpace(l), "DEVTYPE="); found {
			devtype = v
		}
	}
	switch devtype {
	case "bridge", "wireguard", "tun", "tap", "veth", "vxlan", "gre", "ipip", "sit", "macvlan", "ipvlan", "dummy", "ifb":
		return false, ""
	}
	bonding, bknown := s.stat(base + "/bonding")
	if !bknown {
		return false, unknown
	}
	if devtype == "vlan" || devtype == "bond" || bonding { // nur, wenn die Karten darunter ebenfalls bestehen
		lowers, bad := s.lowerMembers(base, devtype == "vlan" && !bonding)
		if bad != "" {
			return false, "Karte " + name + ": " + bad
		}
		for _, l := range lowers {
			if ok, pr := s.kindDepth(l, depth+1); !ok {
				return false, pr
			}
		}
		return true, ""
	}
	l, ok := s.link(base)
	if !ok {
		return false, unknown
	}
	if strings.Contains(l, "/virtual/") {
		return false, ""
	}
	if dev, known := s.stat(base + "/device"); !known || !dev {
		return false, unknown
	}
	return true, ""
}

// lowerMembers: die Karten unter einem VLAN oder Bündel – positiv nachgewiesen oder abgelehnt (bad ≠ "").
// Jeder lower_*-Verweis muss lesbar sein, auf eine vorhandene Karte desselben Namens zeigen; ein VLAN hat genau
// eine Karte darunter. Bei einem Bündel muss bonding/slaves lesbar und nicht leer sein und genau dieselben
// Karten nennen wie die lower_*-Verweise (fehlende lower_*-Verweise: die Mitglieder aus slaves gelten dann
// allein, jedes wird einzeln geprüft). Fehlendes, unlesbares oder widersprüchliches lehnt ab.
func (s sysNet) lowerMembers(base string, isVlan bool) ([]string, string) {
	names, ok := s.list(base)
	if !ok {
		return nil, "Unterkarten nicht lesbar"
	}
	set := map[string]bool{}
	for _, n := range names {
		v, found := strings.CutPrefix(n, "lower_")
		if !found || v == "" {
			continue
		}
		target, ok := s.link(base + "/" + n)
		if !ok {
			return nil, "Verweis auf Unterkarte " + v + " nicht lesbar"
		}
		if t := target[strings.LastIndexAny(target, "/")+1:]; t != v {
			return nil, "Verweis auf Unterkarte " + v + " widersprüchlich"
		}
		// das Linkziel muss wirklich genau diese Karte sein (nicht nur der gleiche Name irgendwo)
		got, ok1 := s.resolve(base + "/" + n)
		want, ok2 := s.resolve("/sys/class/net/" + v)
		if !ok1 || !ok2 || got != want {
			return nil, "Verweis auf Unterkarte " + v + " zeigt nicht auf diese Karte"
		}
		if ex, known := s.stat("/sys/class/net/" + v); !known || !ex {
			return nil, "Unterkarte " + v + " nicht vorhanden"
		}
		set[v] = true
	}
	if !isVlan { // Bündel: bonding/slaves immer lesen und mit den Verweisen vergleichen
		sl, ok := s.read(base + "/bonding/slaves")
		if !ok {
			return nil, "Mitglieder des Bündels nicht lesbar"
		}
		slaves := strings.Fields(sl)
		if len(slaves) == 0 {
			return nil, "Bündel ohne Mitglieder"
		}
		if len(set) > 0 {
			if len(set) != len(slaves) {
				return nil, "Mitglieder des Bündels widersprüchlich"
			}
			for _, m := range slaves {
				if !set[m] {
					return nil, "Mitglieder des Bündels widersprüchlich"
				}
			}
		}
		set = map[string]bool{}
		for _, m := range slaves {
			set[m] = true
		}
	}
	if len(set) == 0 {
		return nil, "keine Unterkarte erkennbar"
	}
	if isVlan && len(set) != 1 {
		return nil, "VLAN mit mehr als einer Unterkarte"
	}
	out := make([]string, 0, len(set))
	for m := range set {
		out = append(out, m)
	}
	sort.Strings(out)
	return out, ""
}

// recording: eine Kopie, die jede gelesene Angabe in log festhält (für den Abdruck der Erkennung).
func (s sysNet) recording(log *[]string) sysNet {
	if s.stat == nil || s.read == nil || s.link == nil || s.list == nil || s.resolve == nil {
		return s
	}
	return sysNet{
		resolve: func(p string) (string, bool) {
			v, ok := s.resolve(p)
			*log = append(*log, fmt.Sprintf("E %s %q %v", p, v, ok))
			return v, ok
		},
		stat: func(p string) (bool, bool) {
			e, k := s.stat(p)
			*log = append(*log, fmt.Sprintf("S %s %v %v", p, e, k))
			return e, k
		},
		read: func(p string) (string, bool) {
			v, ok := s.read(p)
			*log = append(*log, fmt.Sprintf("R %s %q %v", p, v, ok))
			return v, ok
		},
		link: func(p string) (string, bool) {
			v, ok := s.link(p)
			*log = append(*log, fmt.Sprintf("L %s %q %v", p, v, ok))
			return v, ok
		},
		list: func(p string) ([]string, bool) {
			v, ok := s.list(p)
			c := append([]string(nil), v...)
			sort.Strings(c)
			*log = append(*log, fmt.Sprintf("D %s %v %v", p, c, ok))
			return v, ok
		},
	}
}

// autoNetsSource: woher die Ermittlung ihre Angaben nimmt (Tests tauschen sie aus).
type autoNetsSource struct {
	readFile func(string) ([]byte, error)
	addrsOf  func(string) ([]net.Addr, error)
	docker   func() bool
	sys      sysNet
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
		sys:    systemSysNet(),
	}
}

// autoSnapshot: was die Erkennung gerade sieht. fp deckt alle Eingaben des Ergebnisses ab: die Routendateien,
// die Adressen (mit Präfixlängen) der Karten der Standardrouten und den /sys-Nachweis dieser Karten samt
// ihrer Unterkarten.
type autoSnapshot struct {
	docker bool
	r4, r6 string
	e4, e6 error
	fp     string
}

func (s autoNetsSource) snapshot() autoSnapshot {
	var sn autoSnapshot
	if s.docker != nil && s.docker() {
		sn.docker = true
		sn.fp = "docker"
		return sn
	}
	b4, e4 := s.readFile("/proc/net/route")
	b6, e6 := s.readFile("/proc/net/ipv6_route")
	sn.r4, sn.r6, sn.e4, sn.e6 = string(b4), string(b6), e4, e6
	var ev []string
	cards := map[string]bool{}
	if e4 == nil {
		rs, _ := parseDefaultRoutes4(sn.r4)
		for _, r := range bestRoutes(rs) {
			cards[r.iface] = true
		}
	}
	if e6 == nil {
		rs, _ := parseDefaultRoutes6(sn.r6)
		for _, r := range bestRoutes(rs) {
			cards[r.iface] = true
		}
	}
	names := make([]string, 0, len(cards))
	for n := range cards {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		rec := s.sys.recording(&ev)
		rec.kind(n)
		if ads, err := s.addrsOf(n); err != nil {
			ev = append(ev, "A "+n+" Fehler")
		} else {
			var as []string
			for _, a := range ads {
				as = append(as, a.String())
			}
			sort.Strings(as)
			ev = append(ev, "A "+n+" "+strings.Join(as, ","))
		}
	}
	h := fnv.New64a()
	_, _ = h.Write([]byte(sn.r4 + "\x00" + sn.r6 + "\x00" + strings.Join(ev, "\n")))
	sn.fp = strconv.FormatUint(h.Sum64(), 16)
	return sn
}

// detect liefert die eigenen Netze und die Probleme der Ermittlung (zum Protokollieren).
func (s autoNetsSource) detect() ([]namedPrefix, []string) { return s.detectFrom(s.snapshot()) }

// detectFrom: eindeutig oder leer. Je Adressart gilt die Standardroute mit der besten Metrik; gibt es mehrere
// gleichrangige, bleibt die Adressart leer. Die Karte muss nachgewiesen echt sein; von ihr zählt nur das
// eine Netz nach netOnCard.
func (s autoNetsSource) detectFrom(sn autoSnapshot) (nets []namedPrefix, problems []string) {
	if sn.docker { // Brücken-Adressen sagen nichts über das Netz des Hauses
		return nil, nil
	}
	family := func(rs []defaultRoute, v6 bool, label string) {
		best := bestRoutes(rs)
		if len(best) == 0 {
			return
		}
		if len(best) > 1 {
			problems = append(problems, label+": mehrere gleichrangige Standardrouten – bitte Netze von Hand eintragen")
			return
		}
		ok, pr := s.sys.kind(best[0].iface)
		if pr != "" {
			problems = append(problems, pr)
		}
		if !ok { // die bevorzugte Route ist keine nachgewiesene echte Karte: für diese Adressart nichts
			return
		}
		np, ok, pr := netOnCard(best[0], v6, s.addrsOf)
		if pr != "" {
			problems = append(problems, label+": "+pr)
		}
		if ok {
			nets = append(nets, np)
		}
	}
	if sn.e4 != nil {
		problems = append(problems, "IPv4-Routen nicht lesbar: "+sn.e4.Error())
	} else {
		rs, pr := parseDefaultRoutes4(sn.r4)
		problems = append(problems, pr...)
		family(rs, false, "IPv4")
	}
	if sn.e6 != nil {
		if !errors.Is(sn.e6, os.ErrNotExist) { // fehlt die Datei, ist IPv6 aus – kein Problem
			problems = append(problems, "IPv6-Routen nicht lesbar: "+sn.e6.Error())
		}
	} else {
		rs, pr := parseDefaultRoutes6(sn.r6)
		problems = append(problems, pr...)
		family(rs, true, "IPv6")
	}
	return nets, problems
}

// autoNetCache: kurzer Zwischenspeicher je Server.
type autoNetCache struct {
	mu        sync.Mutex
	list      []namedPrefix
	at        time.Time // wann zuletzt erkannt
	checked   time.Time // wann zuletzt auf geänderte Routen geprüft
	fp        string
	valid     bool
	lastState string // zuletzt protokollierter Stand (Bereiche und Probleme)
	logged    bool
}

func autoNetsState(list []namedPrefix, problems []string) string {
	var l []string
	for _, np := range list {
		l = append(l, np.P.String())
	}
	sort.Strings(l)
	p := append([]string(nil), problems...)
	sort.Strings(p)
	return strings.Join(l, ",") + "|" + strings.Join(p, ";")
}

func (h *Handler) autoSource() autoNetsSource {
	if h.autoNetsSrcFn != nil { // nur Tests
		return h.autoNetsSrcFn()
	}
	return systemAutoNetsSource()
}

// forgetAutoNets verwirft den Erkennungsstand (beim Umschalten des Schalters, in Tests).
func (h *Handler) forgetAutoNets() {
	c := &h.autoNetCache
	c.mu.Lock()
	c.valid = false
	c.mu.Unlock()
}

// serverNets liefert die automatisch erkannten eigenen Netze: höchstens autoNetsTTL alt, und bei einem
// Treffer wird alle autoNetsCheckEvery geprüft, ob sich Routen, Adressen oder der Kartennachweis geändert haben. Jede
// Änderung des Standes (andere Bereiche, neue oder behobene Fehler) steht genau einmal im Server-Protokoll.
func (h *Handler) serverNets() []namedPrefix {
	if h.autoNetsFn != nil { // nur Tests
		return h.autoNetsFn()
	}
	c := &h.autoNetCache
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	if c.valid && now.Sub(c.at) < autoNetsTTL && now.Sub(c.checked) < autoNetsCheckEvery {
		return c.list
	}
	src := h.autoSource()
	sn := src.snapshot()
	if c.valid && now.Sub(c.at) < autoNetsTTL && sn.fp == c.fp {
		c.checked = now
		return c.list
	}
	// Abdruck vor und nach der Erkennung: ändert sich etwas währenddessen, gilt das Ergebnis nicht (höchstens 2 Versuche).
	for try := 0; try < 2; try++ {
		list, problems := src.detectFrom(sn)
		after := src.snapshot()
		if after.fp == sn.fp {
			c.list, c.at, c.checked, c.fp, c.valid = list, now, now, sn.fp, true
			logAutoNetsChange(c, list, problems)
			return c.list
		}
		sn = after
	}
	// nicht zur Ruhe gekommen: leer, nicht zwischenspeichern
	c.list, c.valid = nil, false
	logAutoNetsChange(c, nil, []string{"Routen oder Karten ändern sich laufend – keine Erkennung"})
	return nil
}

// logAutoNetsChange schreibt eine Zeile, wenn sich der Stand gegenüber dem zuletzt gemeldeten geändert hat.
// Der Aufrufer hält c.mu.
func logAutoNetsChange(c *autoNetCache, list []namedPrefix, problems []string) {
	st := autoNetsState(list, problems)
	if c.logged && st == c.lastState {
		return
	}
	first := !c.logged
	c.lastState, c.logged = st, true
	if first && len(list) == 0 && len(problems) == 0 {
		return // nichts erkannt, nichts gestört: kein Anlass für eine Zeile
	}
	var l []string
	for _, np := range list {
		l = append(l, np.P.String())
	}
	lg := componentLog("netzwerk")
	ev := lg.Info()
	if len(problems) > 0 {
		ev = lg.Warn().Strs("probleme", problems)
	}
	ev.Strs("netze", l).Msg("eigene Netze des Servers: Stand geändert (zählen automatisch als innen)")
}

// NetworkAutoNetsWeb: POST /admin/network/auto-nets (on = 1/0). Gate: system.server_config (perm_gate.go);
// zusätzlich Administrator wie bei den übrigen Netz-Schaltern. Der Schalter ist ohne Datenbankänderung
// ein Eintrag in app_settings; jede Änderung steht mit Benutzer im Server-Protokoll. Beim Umschalten wird
// der Erkennungsstand sofort verworfen.
func (h *Handler) NetworkAutoNetsWeb(w http.ResponseWriter, r *http.Request) {
	if !h.canServerConfig(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Eingabe unlesbar", http.StatusBadRequest)
		return
	}
	val := r.PostForm.Get("on")
	if val != "0" && val != "1" {
		http.Error(w, "Eingabe ungültig", http.StatusBadRequest)
		return
	}
	if err := h.setUpdateSetting(r.Context(), keyAuthAutoNets, val); err != nil {
		componentLog("netzwerk").Error().Err(err).Msg("automatisches eigenes netz speichern")
		networkBack(w, r, "", "save")
		return
	}
	h.forgetAutoNets()
	h.forgetAuthNets()
	componentLog("netzwerk").Info().Str("benutzer", getUser(r).ID).Bool("automatisch", val == "1").
		Msg("eigenes netz des servers automatisch als innen: umgeschaltet")
	if val == "0" {
		networkBack(w, r, "auto-off", "")
		return
	}
	// Die Meldung sagt, was jetzt wirklich gilt: bei leerer Erkennung ist nichts dazugekommen.
	if cfg := h.authNets(r.Context()); cfg.Broken {
		networkBack(w, r, "auto-on-broken", "")
		return
	}
	if cfg := h.authNets(r.Context()); len(cfg.Auto) == 0 {
		networkBack(w, r, "auto-on-none", "")
		return
	}
	networkBack(w, r, "auto-on", "")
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
