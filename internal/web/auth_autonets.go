package web

import (
	"errors"
	"net"
	"net/http"
	"net/netip"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Das eigene Netz des Servers zählt automatisch als „innerhalb“ (0.82.285).
//
// Ermittelt werden die Bereiche der Netzwerkkarte, über die die Standardroute läuft – getrennt je
// Adressart: IPv4-Bereiche nur von der Karte der IPv4-Standardroute, IPv6-Bereiche nur von der Karte der
// IPv6-Standardroute. Abgewiesene (reject/unreachable) und an eine Quelladresse gebundene Routen zählen
// nicht; Brücken, Container, Tunnel, WireGuard und Tailnet werden an der Art der Karte erkannt (sysfs),
// nicht nur am Namen. Aus dem IPv4-Subnetz (nur privat) wird genau dieses Subnetz, aus einem globalen
// oder ULA-IPv6-Netz das /64 der Adresse (bei einem Netz länger als /64 genau das eingestellte Netz).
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

// autoNetsTTL: so lange gilt ein ermittelter Stand; ändert sich ein Provider-Präfix, zieht das PDH nach.
const autoNetsTTL = 3 * time.Minute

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

// defaultRoute: eine Standardroute mit Karte und Metrik.
type defaultRoute struct {
	iface  string
	metric uint64
}

// bestRoutes liefert die Karten mit der niedrigsten Metrik (die Route, die wirklich genommen wird).
func bestRoutes(rs []defaultRoute) []string {
	if len(rs) == 0 {
		return nil
	}
	sort.SliceStable(rs, func(i, j int) bool { return rs[i].metric < rs[j].metric })
	var out []string
	for _, r := range rs {
		if r.metric != rs[0].metric {
			break
		}
		dup := false
		for _, x := range out {
			dup = dup || x == r.iface
		}
		if !dup {
			out = append(out, r.iface)
		}
	}
	return out
}

// parseDefaultRoute4 liest /proc/net/route: die Karte der IPv4-Standardroute (aktiv, nicht abgewiesen).
func parseDefaultRoute4(route4 string) []string {
	var rs []defaultRoute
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
		if f[0] == "" || autoNetIfaceSkipped(f[0]) {
			continue
		}
		m, _ := strconv.ParseUint(f[6], 10, 64)
		rs = append(rs, defaultRoute{f[0], m})
	}
	return bestRoutes(rs)
}

// parseDefaultRoute6 liest /proc/net/ipv6_route: die Karte der IPv6-Standardroute (aktiv, nicht abgewiesen,
// ohne Quelladresse).
func parseDefaultRoute6(route6 string) []string {
	var rs []defaultRoute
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
		if autoNetIfaceSkipped(f[9]) {
			continue
		}
		m, _ := strconv.ParseUint(f[5], 16, 64)
		if m == 0xffffffff { // Sperrroute
			continue
		}
		rs = append(rs, defaultRoute{f[9], m})
	}
	return bestRoutes(rs)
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

// autoNetsFrom bildet die Liste: IPv4-Bereiche nur von den Karten ifaces4, IPv6-Bereiche nur von ifaces6.
// addrsOf liefert die Adressen einer Karte.
func autoNetsFrom(ifaces4, ifaces6 []string, addrsOf func(string) ([]net.Addr, error)) []namedPrefix {
	var out []namedPrefix
	seen := map[netip.Prefix]bool{}
	take := func(names []string, v6 bool) {
		for _, name := range names {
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
				ip = normAddr(ip)
				if ip.Is6() != v6 {
					continue
				}
				q, ok := autoNetPrefix(netip.PrefixFrom(ip, ones))
				if !ok || seen[q] {
					continue
				}
				seen[q] = true
				out = append(out, namedPrefix{P: q, Name: autoNetName})
			}
		}
	}
	take(ifaces4, false)
	take(ifaces6, true)
	return out
}

// sysNet: Lesezugriff auf /sys/class/net (Tests tauschen ihn aus).
type sysNet struct {
	exists func(path string) bool
	read   func(path string) (string, bool)
	link   func(path string) (string, bool)
}

func systemSysNet() sysNet {
	return sysNet{
		exists: func(p string) bool { _, err := os.Stat(p); return err == nil },
		read: func(p string) (string, bool) {
			b, err := os.ReadFile(p)
			return strings.TrimSpace(string(b)), err == nil
		},
		link: func(p string) (string, bool) {
			s, err := os.Readlink(p)
			return s, err == nil
		},
	}
}

// ifaceIsReal: eine echte Netzwerkkarte (Ethernet oder WLAN, auch VLAN und Bündel) – keine Brücke, kein
// Tunnel, kein WireGuard, kein virtuelles Gerät (Container, veth, dummy).
func (s sysNet) ifaceIsReal(name string) bool {
	if name == "" || strings.ContainsAny(name, "/\\") || autoNetIfaceSkipped(name) {
		return false
	}
	base := "/sys/class/net/" + name
	if s.exists == nil || s.read == nil || s.link == nil {
		return false
	}
	if s.exists(base + "/bridge") { // Brücke
		return false
	}
	if t, ok := s.read(base + "/type"); !ok || t != "1" { // 1 = Ethernet; Tunnel haben 65534 u. a.
		return false
	}
	if s.exists(base + "/tun_flags") { // tun/tap
		return false
	}
	devtype := ""
	if u, ok := s.read(base + "/uevent"); ok {
		for _, l := range strings.Split(u, "\n") {
			if v, found := strings.CutPrefix(strings.TrimSpace(l), "DEVTYPE="); found {
				devtype = v
			}
		}
	}
	switch devtype {
	case "bridge", "wireguard", "tun", "tap", "veth", "vxlan", "gre", "ipip", "sit", "macvlan", "ipvlan", "dummy", "ifb":
		return false
	}
	if l, ok := s.link(base); ok && strings.Contains(l, "/virtual/") {
		// virtuell erlaubt nur: VLAN und Bündel (Bonding) – beide hängen an echten Karten
		return devtype == "vlan" || devtype == "bond" || s.exists(base+"/bonding")
	}
	return true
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

// detect liefert die eigenen Netze und die Probleme der Ermittlung (zum Protokollieren). Im Docker-Betrieb
// (Brücken-Adressen sagen nichts über das Netz des Hauses) und bei jedem Fehler: leer. Lässt sich eine
// Routendatei nicht lesen, bleibt nur diese Adressart leer; fehlt /proc/net/ipv6_route, ist IPv6 aus
// (kein Problem).
func (s autoNetsSource) detect() (nets []namedPrefix, problems []string) {
	if s.docker != nil && s.docker() {
		return nil, nil
	}
	var if4, if6 []string
	r4, e4 := s.readFile("/proc/net/route")
	if e4 != nil {
		problems = append(problems, "IPv4-Routen nicht lesbar: "+e4.Error())
	} else {
		if4 = parseDefaultRoute4(string(r4))
	}
	r6, e6 := s.readFile("/proc/net/ipv6_route")
	if e6 != nil {
		if !errors.Is(e6, os.ErrNotExist) {
			problems = append(problems, "IPv6-Routen nicht lesbar: "+e6.Error())
		}
	} else {
		if6 = parseDefaultRoute6(string(r6))
	}
	onlyReal := func(l []string) []string {
		var out []string
		for _, n := range l {
			if s.sys.ifaceIsReal(n) {
				out = append(out, n)
			}
		}
		return out
	}
	return autoNetsFrom(onlyReal(if4), onlyReal(if6), s.addrsOf), problems
}

// autoNetCache: kurzer Zwischenspeicher je Server.
type autoNetCache struct {
	mu        sync.Mutex
	list      []namedPrefix
	at        time.Time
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

// serverNets liefert die automatisch erkannten eigenen Netze (höchstens autoNetsTTL alt). Jede Änderung
// des Standes (andere Bereiche, neue oder behobene Fehler) steht genau einmal im Server-Protokoll.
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
	list, problems := systemAutoNetsSource().detect()
	c.list, c.at, c.valid = list, time.Now(), true
	logAutoNetsChange(c, list, problems)
	return c.list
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
// ein Eintrag in app_settings; jede Änderung steht mit Benutzer im Server-Protokoll.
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
	h.forgetAuthNets()
	componentLog("netzwerk").Info().Str("benutzer", getUser(r).ID).Bool("automatisch", val == "1").
		Msg("eigenes netz des servers automatisch als innen: umgeschaltet")
	if val == "1" {
		networkBack(w, r, "auto-on", "")
		return
	}
	networkBack(w, r, "auto-off", "")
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
