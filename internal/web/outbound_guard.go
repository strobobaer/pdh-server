package web

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/net/http/httpproxy"
	"golang.org/x/net/idna"
)

// Eine gemeinsame Regel fuer jeden ausgehenden Aufruf, dessen Ziel eine Person
// oder ein Fremdsystem bestimmt (Web-Push-Adresse, REST-/Web-Import, Bildsuche,
// Dokumentensuche). Schutz vor SSRF:
//
//   - nur http und https;
//   - der Name wird VOR dem Verbinden aufgeloest, ALLE Antworten werden geprueft
//     (eine einzige verbotene Adresse lehnt den Aufruf ab) und es wird nur an die
//     geprueften IP-Adressen verbunden (kein DNS-Rebinding, kein zweiter Lookup);
//   - zusaetzlich prueft Control die Adresse, an die das Betriebssystem tatsaechlich
//     verbindet (auch bei Weiterleitungen);
//   - immer gesperrt: Loopback, link-local (169.254.0.0/16 samt Cloud-Metadaten,
//     fe80::/10), nicht zugewiesene Adresse, Multicast, Broadcast, 0.0.0.0/8,
//     240.0.0.0/4, ::/96, Teredo und in IPv6 eingebettete Adressen (IPv4-mapped,
//     NAT64, 6to4), gaengige Schreibweisen wie 0x7f.1, 2130706433, 0177.0.0.1;
//   - private Netze (10/8, 172.16/12, 192.168/16, fc00::/7, 100.64/10) sind je Funktion
//     erlaubt oder gesperrt (outboundPolicy.AllowPrivate).
//
// Neue Aufrufe mit nutzerbestimmtem Ziel nehmen newOutboundClient; der Waechter
// TestOutboundCallsGuarded findet jede andere Stelle.
type outboundPolicy struct {
	AllowPrivate  bool // 10/8, 172.16/12, 192.168/16, fc00::/7, 100.64/10 ... (Firmennetz)
	allowLoopback bool // nur Tests
	denyOwn       bool // auch die eigenen Adressen dieses Servers im Netz sperren
}

// outboundPublic: nur oeffentliche Ziele (Push-Dienste, Bild- und Dokumentensuche).
var outboundPublic = outboundPolicy{}

var errOutboundBlocked = errors.New("Adresse ist nicht erlaubt")

func mustCIDR(s string) *net.IPNet {
	_, n, err := net.ParseCIDR(s)
	if err != nil {
		panic(err)
	}
	return n
}

var (
	nat64Net    = mustCIDR("64:ff9b::/96")
	nat64LocalN = mustCIDR("64:ff9b:1::/48")
	sixToFour   = mustCIDR("2002::/16")
	teredoNet   = mustCIDR("2001::/32")
	v4CompatNet = mustCIDR("::/96")
	awsMetaV6   = mustCIDR("fd00:ec2::/32")
	cgnatNet    = mustCIDR("100.64.0.0/10")
	ietfNet     = mustCIDR("192.0.0.0/24")
	benchNet    = mustCIDR("198.18.0.0/15")
	siteLocalV6 = mustCIDR("fec0::/10")
	zeroNet     = mustCIDR("0.0.0.0/8")
	reservedNet = mustCIDR("240.0.0.0/4") // samt 255.255.255.255
)

// ipNormalize: IPv4-mapped (::ffff:a.b.c.d) wird zur IPv4-Adresse.
func ipNormalize(ip net.IP) net.IP {
	if v4 := ip.To4(); v4 != nil {
		return v4
	}
	return ip
}

// ipEmbeddedV4: IPv4-Adresse, die in einer IPv6-Adresse steckt (NAT64, 6to4).
func ipEmbeddedV4(ip net.IP) net.IP {
	if ip.To4() != nil || len(ip) != net.IPv6len {
		return nil
	}
	switch {
	case nat64Net.Contains(ip):
		return net.IP{ip[12], ip[13], ip[14], ip[15]}
	case sixToFour.Contains(ip):
		return net.IP{ip[2], ip[3], ip[4], ip[5]}
	}
	return nil
}

// ipAlwaysBlocked: Adressen, die nie ein erlaubtes Ziel sind.
func ipAlwaysBlocked(ip net.IP) bool {
	if ip == nil {
		return true
	}
	ip = ipNormalize(ip)
	if ip.IsLoopback() || ip.IsUnspecified() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsMulticast() || ip.IsInterfaceLocalMulticast() {
		return true
	}
	if ip.To4() != nil {
		return zeroNet.Contains(ip) || reservedNet.Contains(ip)
	}
	if v4CompatNet.Contains(ip) || teredoNet.Contains(ip) || awsMetaV6.Contains(ip) || nat64LocalN.Contains(ip) {
		return true
	}
	if e := ipEmbeddedV4(ip); e != nil {
		return ipAlwaysBlocked(e)
	}
	return false
}

// ipPrivate: Adressen im Firmennetz (nicht im oeffentlichen Internet).
func ipPrivate(ip net.IP) bool {
	ip = ipNormalize(ip)
	if e := ipEmbeddedV4(ip); e != nil {
		ip = e
	}
	return ip.IsPrivate() || cgnatNet.Contains(ip) || ietfNet.Contains(ip) || benchNet.Contains(ip) || siteLocalV6.Contains(ip)
}

// outboundIPAllowed entscheidet fuer eine tatsaechliche Zieladresse.
func outboundIPAllowed(ip net.IP, pol outboundPolicy) bool {
	if ip == nil {
		return false
	}
	if ip = ipNormalize(ip); ip.IsLoopback() && pol.allowLoopback {
		return true
	}
	if ipAlwaysBlocked(ip) || pol.denyOwn && ipOwn(ip) {
		return false
	}
	return pol.AllowPrivate || !ipPrivate(ip)
}

// ifaceAddrs: Adressen der Schnittstellen dieses Servers, bei jeder Pruefung neu gelesen (im Verbund wandert die gemeinsame
// Adresse); Tests setzen eigene.
var ifaceAddrs = net.InterfaceAddrs

// ipOwn: Gehoert die Adresse (auch in IPv6 eingebettet) diesem Server oder dem anderen Server im Verbund (clusterPeers)? Lassen sich die eigenen nicht lesen, gilt sie als eigene.
func ipOwn(ip net.IP) bool {
	list, err := ifaceAddrs()
	if err != nil {
		return true
	}
	if e := ipEmbeddedV4(ip); e != nil {
		ip = e
	}
	if peers := clusterPeers.Load(); peers != nil && slices.ContainsFunc(*peers, ip.Equal) {
		return true
	}
	for _, a := range list {
		if n, ok := a.(*net.IPNet); ok && n.IP.Equal(ip) {
			return true
		}
	}
	return false
}

// blockedIP: nur oeffentliche Ziele (Bild- und Dokumentensuche).
func blockedIP(ip net.IP) bool { return !outboundIPAllowed(ip, outboundPublic) }

var numericPart = regexp.MustCompile(`^(0[xX][0-9a-fA-F]*|[0-9]+)$`)

// parseHostIP liest eine Adresse in jeder Schreibweise, die ein Betriebssystem als IP versteht:
// 127.0.0.1, ::1, ::ffff:127.0.0.1, 0x7f.1, 0177.0.0.1, 2130706433, 127.1.
// numeric = der Host sieht wie eine Zahlenadresse aus (auch wenn sie sich nicht lesen laesst).
func parseHostIP(host string) (ip net.IP, numeric bool) {
	host = strings.TrimSuffix(strings.Trim(host, "[]"), ".")
	if host == "" {
		return nil, false
	}
	if strings.Contains(host, ":") { // IPv6 (Zonen wie fe80::1%eth0 sind keine gueltigen Ziele)
		return net.ParseIP(host), true
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip, true
	}
	parts := strings.Split(host, ".")
	if len(parts) > 4 {
		return nil, false
	}
	vals := make([]uint64, len(parts))
	for i, p := range parts {
		if !numericPart.MatchString(p) {
			return nil, false // ein Name
		}
		base, s := 10, p
		switch {
		case len(p) > 1 && (p[1] == 'x' || p[1] == 'X') && p[0] == '0':
			base, s = 16, p[2:]
		case len(p) > 1 && p[0] == '0':
			base, s = 8, p[1:]
		case len(p) == 2 && p[0] == '0' && (p[1] == 'x' || p[1] == 'X'):
			s = ""
		}
		if s == "" {
			if base == 16 {
				return nil, true
			}
			s = "0"
		}
		v, err := strconv.ParseUint(s, base, 64)
		if err != nil {
			return nil, true
		}
		vals[i] = v
	}
	// inet_aton: die letzte Zahl fuellt die uebrigen Bytes
	var n uint64
	for i := 0; i < len(vals)-1; i++ {
		if vals[i] > 255 {
			return nil, true
		}
		n |= vals[i] << (8 * uint(3-i))
	}
	last := vals[len(vals)-1]
	if last >= 1<<(8*uint(5-len(vals))) {
		return nil, true
	}
	n |= last
	return net.IPv4(byte(n>>24), byte(n>>16), byte(n>>8), byte(n)), true
}

// hostASCII bringt einen Rechnernamen in die Form, in der der Transport und das Betriebssystem
// ihn verwenden: ohne eckige Klammern und Schlusspunkt, IDNA/Punycode (Vollbreite-Zeichen wie
// 127.0.0.1 werden zu 127.0.0.1) und klein geschrieben. Fehler = unzulaessiger Name.
func hostASCII(host string) (string, error) {
	h := strings.TrimSuffix(strings.Trim(host, "[]"), ".")
	if h == "" {
		return "", nil
	}
	if strings.Contains(h, ":") { // IPv6-Zahlenadresse
		return strings.ToLower(h), nil
	}
	// wie net/http: nur Namen mit Nicht-ASCII-Zeichen gehen durch IDNA (die strenge Prüfung
	// lehnte sonst legitime Namen wie erp_server oder r3---sn-x.example ab)
	for i := 0; i < len(h); i++ {
		if h[i] >= 0x80 {
			a, err := idna.Lookup.ToASCII(h)
			if err != nil {
				return "", err
			}
			h = strings.TrimSuffix(a, ".")
			break
		}
	}
	return strings.ToLower(h), nil
}

// outboundHostOK prueft den Host einer Adresse (ohne Aufloesung): Zahlenadressen
// jeder Schreibweise und die Namen localhost / *.localhost.
func outboundHostOK(host string, pol outboundPolicy) error {
	h, err := hostASCII(host)
	if err != nil || h == "" {
		return errors.New("Adresse ohne gültigen Rechnernamen")
	}
	if !pol.allowLoopback && (h == "localhost" || strings.HasSuffix(h, ".localhost") || strings.HasSuffix(h, ".localdomain")) {
		return errOutboundBlocked
	}
	if ip, numeric := parseHostIP(h); numeric {
		if ip == nil || !outboundIPAllowed(ip, pol) {
			return errOutboundBlocked
		}
	}
	return nil
}

// checkOutboundURL: Schema http/https, Host zulaessig. Aufgeloest wird beim Verbinden.
func checkOutboundURL(raw string, pol outboundPolicy) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return nil, errors.New("ungültige Adresse")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, errors.New("nur http und https erlaubt")
	}
	if u.Hostname() == "" {
		return nil, errors.New("Adresse ohne Rechnernamen")
	}
	if err := outboundHostOK(u.Hostname(), pol); err != nil {
		return nil, fmt.Errorf("%s: %s", u.Hostname(), err.Error())
	}
	if isProxyTarget(u) {
		return nil, errors.New("Ziel ist der Proxy selbst")
	}
	return u, nil
}

// outboundControl prueft die Adresse, an die das System wirklich verbindet.
func outboundControl(pol outboundPolicy) func(network, address string, _ syscall.RawConn) error {
	return func(network, address string, _ syscall.RawConn) error {
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			return err
		}
		if !outboundIPAllowed(net.ParseIP(host), pol) {
			return fmt.Errorf("Adresse %s ist nicht erlaubt", host)
		}
		return nil
	}
}

// outboundDial loest auf, prueft alle Antworten und verbindet nur an die geprueften Adressen.
func outboundDial(pol outboundPolicy) func(ctx context.Context, network, addr string) (net.Conn, error) {
	dialer := &net.Dialer{Timeout: 8 * time.Second, Control: outboundControl(pol)}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		if isProxyAddr(addr) { // Verbindung zum Proxy der Umgebung (Ziel wurde schon geprueft)
			return (&net.Dialer{Timeout: 8 * time.Second}).DialContext(ctx, network, addr)
		}
		ips, err := outboundResolve(ctx, host, pol)
		if err != nil {
			return nil, err
		}
		var last error
		for _, ip := range ips {
			c, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
			if err == nil {
				return c, nil
			}
			last = err
		}
		return nil, last
	}
}

// outboundResolve löst den Namen auf und prüft ALLE Antworten gegen die Richtlinie.
func outboundResolve(ctx context.Context, host string, pol outboundPolicy) ([]net.IP, error) {
	if err := outboundHostOK(host, pol); err != nil {
		return nil, fmt.Errorf("%s: %w", host, err)
	}
	host, _ = hostASCII(host) // genau der Name, den auch die Prüfung gesehen hat
	var ips []net.IP
	if ip, numeric := parseHostIP(host); numeric && ip != nil {
		ips = []net.IP{ip}
	} else {
		addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
		if err != nil {
			return nil, err
		}
		for _, a := range addrs {
			ips = append(ips, a.IP)
		}
	}
	if len(ips) == 0 {
		return nil, errors.New("Name nicht aufgelöst")
	}
	for _, ip := range ips {
		if !outboundIPAllowed(ip, pol) {
			return nil, fmt.Errorf("%s zeigt auf %s: %w", host, ip, errOutboundBlocked)
		}
	}
	return ips, nil
}

// proxyAddrs: die Proxy-Adressen (Host:Port) aus der Umgebung. Der Proxy ist vom
// Administrator eingerichtet und darf auch im Firmennetz oder auf diesem Rechner stehen.
func proxyAddrs() map[string]bool {
	out := map[string]bool{}
	for _, k := range []string{"HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy"} {
		v := strings.TrimSpace(os.Getenv(k))
		if v == "" {
			continue
		}
		if !strings.Contains(v, "://") {
			v = "http://" + v
		}
		u, err := url.Parse(v)
		if err != nil || u.Hostname() == "" {
			continue
		}
		port := u.Port()
		if port == "" {
			port = map[string]string{"https": "443", "socks5": "1080", "socks5h": "1080"}[u.Scheme]
			if port == "" {
				port = "80"
			}
		}
		if h, err := hostASCII(u.Hostname()); err == nil && h != "" {
			out[net.JoinHostPort(h, port)] = true
		}
	}
	return out
}

// isProxyAddr: ist host:port (nach IDNA-Umwandlung und Kleinschreibung, wie der Transport es
// verbindet) die Adresse des Proxys der Umgebung?
func isProxyAddr(addr string) bool {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	h, err := hostASCII(host)
	if err != nil {
		return false
	}
	return proxyAddrs()[net.JoinHostPort(h, port)]
}

// sameHostPort: gleicher Rechner (nach IDNA) und gleicher Anschluss. Ohne ausdrückliche Portangabe
// auf beiden Seiten gilt der Wechsel http -> https am selben Rechner als gleich.
func sameHostPort(a, b *url.URL) bool {
	ha, e1 := hostASCII(a.Hostname())
	hb, e2 := hostASCII(b.Hostname())
	if e1 != nil || e2 != nil || ha == "" || ha != hb {
		return false
	}
	if a.Port() == "" && b.Port() == "" {
		return true
	}
	eff := func(u *url.URL) string {
		if p := u.Port(); p != "" {
			return p
		}
		if strings.EqualFold(u.Scheme, "https") {
			return "443"
		}
		return "80"
	}
	return eff(a) == eff(b)
}

// isProxyTarget: zeigt die Adresse auf den Proxy selbst (Weiterleitung, NO_PROXY)?
func isProxyTarget(u *url.URL) bool {
	port := u.Port()
	if port == "" {
		port = "80"
		if u.Scheme == "https" {
			port = "443"
		}
	}
	return isProxyAddr(net.JoinHostPort(u.Hostname(), port))
}

// outboundProxy: Proxy aus der Umgebung (HTTPS_PROXY, NO_PROXY). Das Ziel wird VOR dem
// Proxy aufgelöst und geprüft; Ziele, die auf den Proxy selbst zeigen, sind nie erlaubt.
func outboundProxy(pol outboundPolicy) func(*http.Request) (*url.URL, error) {
	return func(req *http.Request) (*url.URL, error) {
		if len(proxyAddrs()) == 0 {
			return nil, nil
		}
		if isProxyTarget(req.URL) {
			return nil, errors.New("Ziel ist der Proxy selbst")
		}
		p, err := httpproxy.FromEnvironment().ProxyFunc()(req.URL) // Umgebung bei jedem Aufruf neu lesen
		if err != nil || p == nil {
			return nil, err
		}
		if _, err := outboundResolve(req.Context(), req.URL.Hostname(), pol); err != nil {
			return nil, err
		}
		return p, nil
	}
}

// newOutboundClient baut einen HTTP-Client mit allen Schutzmassnahmen.
// redirects = 0: keine Weiterleitung (die 3xx-Antwort kommt unveraendert zurueck);
// sameHost: Weiterleitungen nur auf denselben Host (Zugangsdaten bleiben beim Ziel).
func newOutboundClient(pol outboundPolicy, timeout time.Duration, redirects int, sameHost bool) *http.Client {
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			Proxy:                 outboundProxy(pol),
			DialContext:           outboundDial(pol),
			TLSHandshakeTimeout:   8 * time.Second,
			ResponseHeaderTimeout: 10 * time.Second,
			MaxIdleConns:          10,
			IdleConnTimeout:       30 * time.Second,
		},
		CheckRedirect: outboundRedirect(pol, redirects, sameHost),
	}
}

func outboundRedirect(pol outboundPolicy, redirects int, sameHost bool) func(*http.Request, []*http.Request) error {
	return func(req *http.Request, via []*http.Request) error {
		if redirects <= 0 {
			return http.ErrUseLastResponse
		}
		if len(via) >= redirects {
			return errors.New("zu viele Weiterleitungen")
		}
		if _, err := checkOutboundURL(req.URL.String(), pol); err != nil {
			return err
		}
		if sameHost && len(via) > 0 && via[len(via)-1].URL.Scheme == "https" && req.URL.Scheme != "https" {
			return errors.New("Weiterleitung von https auf http nicht erlaubt")
		}
		if sameHost && len(via) > 0 && !sameHostPort(req.URL, via[0].URL) {
			return errors.New("Weiterleitung auf einen anderen Rechner oder Anschluss nicht erlaubt")
		}
		return nil
	}
}

// NewFirmennetzClient: geschützter Client für Ziele, die ein Administrator einträgt und die
// meist im Firmennetz stehen (Add-in-Webhooks, Ollama-Adresse des Copilot): private Netze
// erlaubt, Loopback, link-local, Multicast und Metadaten-Adressen nie, keine Weiterleitung.
// Für Pakete außerhalb von internal/web (die es nicht importieren können). Die Wartezeit
// auf die Antwort entspricht der Gesamtzeit, weil Sprachmodelle erst am Ende antworten.
//
// allowLoopback nur für Ziele, die der Betreiber selbst in der Server-Konfiguration festlegt
// (Ollama läuft oft auf demselben Rechner); Link-local und Metadaten bleiben auch dann gesperrt.
func NewFirmennetzClient(timeout time.Duration, allowLoopback bool) *http.Client {
	return firmennetzClient(outboundPolicy{AllowPrivate: true, allowLoopback: allowLoopback}, timeout)
}

func firmennetzClient(pol outboundPolicy, timeout time.Duration) *http.Client {
	c := newOutboundClient(pol, timeout, 0, true)
	if t, ok := c.Transport.(*http.Transport); ok {
		t.ResponseHeaderTimeout = timeout
	}
	return c
}

// ── Import (Web / REST-Schnittstelle) ───────────────────────────

// importOutboundPolicy: Fremdsysteme stehen meist im Firmennetz, deshalb sind private
// Adressen erlaubt – Loopback, Metadaten und link-local nie. PDH_IMPORT_ALLOW_PRIVATE=0
// sperrt auch das Firmennetz.
var importOutboundPolicy = func() outboundPolicy {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("PDH_IMPORT_ALLOW_PRIVATE"))) {
	case "0", "false", "aus", "off", "no", "nein":
		return outboundPolicy{}
	}
	return outboundPolicy{AllowPrivate: true}
}

var (
	importClientMu sync.Mutex
	importClients  = map[outboundPolicy]*http.Client{}
)

// importClient: Web-/REST-Abrufe der Importverbindungen (Weiterleitung nur auf denselben
// Rechner, nie von https auf http). Je Richtlinie ein gemeinsamer Client, damit keine
// Verbindungen liegen bleiben.
func importClient() *http.Client {
	pol := importOutboundPolicy()
	importClientMu.Lock()
	defer importClientMu.Unlock()
	if c, ok := importClients[pol]; ok {
		return c
	}
	c := newOutboundClient(pol, webFetchTimeout, 3, true)
	importClients[pol] = c
	return c
}
