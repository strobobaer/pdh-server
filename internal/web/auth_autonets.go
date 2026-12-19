package web

import (
	"errors"
	"hash/fnv"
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
// Ermittelt wird, über welche Netzwerkkarte die Standardroute wirklich läuft – getrennt je Adressart.
// Zuerst gilt die Route mit der besten Metrik (gültige, aktive, nicht abgewiesene Zeilen; IPv6 ohne
// Quelladresse), danach erst wird die Karte geprüft. Führt die bevorzugte Route über einen Tunnel, eine
// Brücke oder eine nicht nachweisbare Karte, zählt für diese Adressart nichts (nie die nachrangige Route).
// Bei gleicher Metrik zählt die Adressart nur, wenn alle Karten geeignet sind. Von der Karte zählt nur das
// Netz, aus dem der Server wirklich ins Netz geht (Quelladresse der Standardroute), nicht jedes andere
// Netz auf derselben Karte. Aus dem IPv4-Subnetz (nur privat) wird genau dieses Subnetz, aus einem
// globalen oder ULA-IPv6-Netz das /64 der Adresse (bei einem Netz länger als /64 genau das eingestellte).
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
		rs = append(rs, defaultRoute{f[0], m})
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
		rs = append(rs, defaultRoute{f[9], m})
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

// autoNetsFrom bildet die Netze einer Adressart: je Karte nur das Netz, das die Quelladresse src enthält.
// addrsOf liefert die Adressen einer Karte; ein Fehler dabei kommt als Problem zurück.
func autoNetsFrom(ifaces []string, src netip.Addr, addrsOf func(string) ([]net.Addr, error)) (out []namedPrefix, problems []string) {
	src = normAddr(src)
	if !src.IsValid() {
		return nil, nil
	}
	seen := map[netip.Prefix]bool{}
	for _, name := range ifaces {
		addrs, err := addrsOf(name)
		if err != nil {
			problems = append(problems, "Adressen der Karte "+name+" nicht lesbar")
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
			if !ok || normAddr(ip) != src {
				continue
			}
			q, ok := autoNetPrefix(netip.PrefixFrom(src, ones))
			if !ok || seen[q] {
				continue
			}
			seen[q] = true
			out = append(out, namedPrefix{P: q, Name: autoNetName})
		}
	}
	return out, problems
}

// sysNet: Lesezugriff auf /sys/class/net (Tests tauschen ihn aus).
type sysNet struct {
	stat func(path string) (exists, known bool) // known=false: nicht prüfbar (Zugriffsfehler)
	read func(path string) (string, bool)
	link func(path string) (string, bool)
	list func(path string) ([]string, bool)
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
		lowers := s.lowerNames(base)
		if len(lowers) == 0 {
			return false, unknown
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

// lowerNames: die Karten unter einem VLAN oder Bündel (lower_*-Verweise, bonding/slaves).
func (s sysNet) lowerNames(base string) []string {
	var out []string
	if names, ok := s.list(base); ok {
		for _, n := range names {
			if v, found := strings.CutPrefix(n, "lower_"); found && v != "" {
				out = append(out, v)
			}
		}
	}
	if len(out) == 0 {
		if sl, ok := s.read(base + "/bonding/slaves"); ok {
			out = strings.Fields(sl)
		}
	}
	return out
}

// autoNetsSource: woher die Ermittlung ihre Angaben nimmt (Tests tauschen sie aus).
type autoNetsSource struct {
	readFile func(string) ([]byte, error)
	addrsOf  func(string) ([]net.Addr, error)
	docker   func() bool
	sys      sysNet
	// srcOf: die Quelladresse, mit der der Server über die Standardroute ins Netz geht (ungültig = unbekannt).
	srcOf func(v6 bool) netip.Addr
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
		srcOf: func(v6 bool) netip.Addr {
			// Verbindungslose Verbindung: es wird nichts gesendet, der Kernel nennt nur die Quelladresse.
			target := "1.1.1.1:53"
			if v6 {
				target = "[2606:4700:4700::1111]:53"
			}
			c, err := net.Dial("udp", target)
			if err != nil {
				return netip.Addr{}
			}
			defer c.Close()
			if ua, ok := c.LocalAddr().(*net.UDPAddr); ok {
				if a, ok := netip.AddrFromSlice(ua.IP); ok {
					return normAddr(a)
				}
			}
			return netip.Addr{}
		},
	}
}

// autoSnapshot: was die Erkennung gerade sieht (Routendateien und Quelladressen).
type autoSnapshot struct {
	docker     bool
	r4, r6     string
	e4, e6     error
	src4, src6 netip.Addr
	fp         string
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
	if s.srcOf != nil {
		sn.src4, sn.src6 = s.srcOf(false), s.srcOf(true)
	}
	h := fnv.New64a()
	_, _ = h.Write([]byte(sn.r4 + "\x00" + sn.r6 + "\x00" + sn.src4.String() + "\x00" + sn.src6.String()))
	sn.fp = strconv.FormatUint(h.Sum64(), 16)
	return sn
}

// detect liefert die eigenen Netze und die Probleme der Ermittlung (zum Protokollieren).
func (s autoNetsSource) detect() ([]namedPrefix, []string) { return s.detectFrom(s.snapshot()) }

func (s autoNetsSource) detectFrom(sn autoSnapshot) (nets []namedPrefix, problems []string) {
	if sn.docker { // Brücken-Adressen sagen nichts über das Netz des Hauses
		return nil, nil
	}
	family := func(rs []defaultRoute, src netip.Addr, label string) {
		best := bestRoutes(rs)
		if len(best) == 0 {
			return
		}
		var ifaces []string
		for _, r := range best {
			ok, pr := s.sys.kind(r.iface)
			if pr != "" {
				problems = append(problems, pr)
			}
			if !ok { // die bevorzugte Route ist keine nachgewiesene echte Karte: für diese Adressart nichts
				return
			}
			ifaces = append(ifaces, r.iface)
		}
		if !src.IsValid() {
			problems = append(problems, label+": Quelladresse der Standardroute nicht ermittelbar")
			return
		}
		got, pr := autoNetsFrom(ifaces, src, s.addrsOf)
		problems = append(problems, pr...)
		nets = append(nets, got...)
	}
	if sn.e4 != nil {
		problems = append(problems, "IPv4-Routen nicht lesbar: "+sn.e4.Error())
	} else {
		rs, pr := parseDefaultRoutes4(sn.r4)
		problems = append(problems, pr...)
		family(rs, sn.src4, "IPv4")
	}
	if sn.e6 != nil {
		if !errors.Is(sn.e6, os.ErrNotExist) { // fehlt die Datei, ist IPv6 aus – kein Problem
			problems = append(problems, "IPv6-Routen nicht lesbar: "+sn.e6.Error())
		}
	} else {
		rs, pr := parseDefaultRoutes6(sn.r6)
		problems = append(problems, pr...)
		family(rs, sn.src6, "IPv6")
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
// Treffer wird alle autoNetsCheckEvery geprüft, ob sich Routen oder Quelladresse geändert haben. Jede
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
	list, problems := src.detectFrom(sn)
	c.list, c.at, c.checked, c.fp, c.valid = list, now, now, sn.fp, true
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
	if cfg := h.authNets(r.Context()); cfg.Broken || len(cfg.Auto) == 0 {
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
