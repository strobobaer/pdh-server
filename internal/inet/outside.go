package inet

// Ziele des Vermittlers: nur Rechner im Internet. Einen Namen löst der Server zuerst selbst auf; zeigt er auf eine Adresse im
// Haus, geht er nicht über den Proxy. Der Proxy bekommt trotzdem den Namen: Seine Freigabelisten arbeiten mit Namen. Er löst
// ihn selbst noch einmal auf – Netze im Haus gehören deshalb auch dort gesperrt (steht im Handbuch).

import (
	"context"
	"net"
	"net/netip"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

var insideNets = func() (out []netip.Prefix) {
	for _, s := range []string{
		"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "192.88.99.0/24", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4",
		"::/96", "64:ff9b::/96", "64:ff9b:1::/48", "100::/64", "2001::/23", "2001:db8::/32", "2002::/16", "fec0::/10",
	} {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}()

var nat64 = netip.MustParsePrefix("64:ff9b::/96")

func outsideAddr(a netip.Addr) bool {
	a = a.Unmap().WithZone("")
	return a.IsGlobalUnicast() && !a.IsPrivate() && !slices.ContainsFunc(insideNets, func(p netip.Prefix) bool { return p.Contains(a) })
}

// outsideAnswer: wie outsideAddr, für Antworten des DNS. In Netzen nur mit IPv6 steckt die öffentliche IPv4-Adresse in 64:ff9b::/96.
func outsideAnswer(a netip.Addr) bool {
	if nat64.Contains(a) {
		b := a.As16()
		a = netip.AddrFrom4([4]byte(b[12:]))
	}
	return outsideAddr(a)
}

var (
	numberEndRe = regexp.MustCompile(`(^|\.)([0-9]+|0x[0-9a-f]*)$`) // andere Schreibweisen von IPv4: 127.1, 0x7f.0.0.1
	insideNames = []string{".local", ".localhost", ".localdomain", ".internal", ".intranet", ".lan", ".home", ".home.arpa", ".corp", ".private", ".ts.net", ".fritz.box", ".speedport.ip"}
)

// outsideName: ein Name, der ins Internet zeigen kann.
func outsideName(h string) bool {
	return hostOK(h) && strings.Contains(h, ".") && !numberEndRe.MatchString(h) &&
		!slices.ContainsFunc(insideNames, func(e string) bool { return strings.HasSuffix("."+h, e) })
}

// Gründe einer Ablehnung; sie stehen in der Kopfzeile relayHeader.
const (
	refuseInside = "ziel"
	refuseDNS    = "dns"
	refuseFull   = "voll"
	refuseDown   = "down"
	refuseTrust  = "proxy-aussteller"     // https-Proxy: Der Server vertraut dessen Zertifikat nicht
	refuseNeed   = "zertifikat-fehlt"     // der Proxy verlangt ein eigenes Zertifikat
	refuseDated  = "proxy-datum"          // https-Proxy: Dessen Zertifikat gilt gerade nicht
	refuseCert   = "zertifikat-abgelehnt" // der Proxy nimmt das eigene Zertifikat nicht an
)

const lookupWait = 3 * time.Second

// outside prüft Ziele und merkt sich das Ergebnis kurz.
type outside struct {
	lookup func(context.Context, string) ([]netip.Addr, error) // nil = DNS des Servers
	own    func() []string                                     // eigene Domänen; nil = aus /etc/resolv.conf

	mu    sync.Mutex
	known map[string]answer
}

type answer struct {
	refuse string
	until  time.Time
}

func (o *outside) resolve(ctx context.Context, host string) ([]netip.Addr, error) {
	ctx, cancel := context.WithTimeout(ctx, lookupWait)
	defer cancel()
	if o.lookup != nil {
		return o.lookup(ctx, host)
	}
	return net.DefaultResolver.LookupNetIP(ctx, "ip", host+".") // mit Punkt: ohne Suchendungen
}

func (o *outside) recall(key string) (string, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	a, ok := o.known[key]
	return a.refuse, ok && time.Now().Before(a.until)
}

func (o *outside) keep(key, refuse string, d time.Duration) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.known == nil || len(o.known) > 2000 {
		o.known = map[string]answer{}
	}
	o.known[key] = answer{refuse, time.Now().Add(d)}
}

// refuse: "" = erlaubt, sonst der Grund.
func (o *outside) refuse(ctx context.Context, host, port string) string {
	host = strings.ToLower(strings.TrimSuffix(strings.Trim(host, "[]"), "."))
	if port != "80" && port != "443" {
		return refuseInside
	}
	if a, err := netip.ParseAddr(host); err == nil {
		if a.Zone() != "" || !outsideAddr(a) {
			return refuseInside
		}
		return ""
	}
	if !outsideName(host) {
		return refuseInside
	}
	if r, ok := o.recall(host); ok {
		return r
	}
	works := make(chan bool, 1)
	go func() { works <- o.dnsWorks(ctx) }()
	addrs, err := o.resolve(ctx, host)
	r, d := "", 30*time.Second
	switch {
	case err == nil && len(addrs) > 0:
		if slices.ContainsFunc(addrs, func(a netip.Addr) bool { return !outsideAnswer(a) }) {
			r = refuseInside
		}
	case <-works:
		r, d = refuseDNS, 3*time.Second // vielleicht nur ein Aussetzer
	case o.inOwn(host):
		r = refuseInside
	}
	if ctx.Err() == nil { // eine abgebrochene Anfrage sagt nichts
		o.keep(host, r, d)
	}
	return r
}

// inOwn: Der Name gehört zur eigenen Domäne des Servers. Nur gefragt, wenn er sich nicht auflösen ließ.
func (o *outside) inOwn(host string) bool {
	own := o.own
	if own == nil {
		own = func() []string {
			b, _ := os.ReadFile("/etc/resolv.conf")
			return ownDomains(string(b))
		}
	}
	return slices.ContainsFunc(own(), func(d string) bool { return strings.HasSuffix("."+host, "."+d) })
}

func ownDomains(resolv string) (out []string) {
	for _, l := range strings.Split(resolv, "\n") {
		f := strings.Fields(l)
		if len(f) < 2 || f[0] != "search" && f[0] != "domain" {
			continue
		}
		for _, d := range f[1:] {
			if d = strings.ToLower(strings.Trim(d, ".")); d != "" {
				out = append(out, d)
			}
		}
	}
	return out
}

// dnsWorks: Löst der Server Namen im Internet auf? Hinter manchem Proxy kennt der DNS im Haus nur eigene Namen. Dort entscheidet
// der Proxy, sonst ginge gar nichts mehr. Kennt der Server das Internet, bleibt ein unauflösbarer Name gesperrt.
func (o *outside) dnsWorks(ctx context.Context) bool {
	const key = "*" // kein gültiger Name
	if r, ok := o.recall(key); ok {
		return r == ""
	}
	names := []string{"github.com", "proxy.golang.org", "registry-1.docker.io"}
	found := make(chan bool, len(names))
	for _, n := range names {
		go func() {
			addrs, err := o.resolve(ctx, n)
			found <- err == nil && slices.ContainsFunc(addrs, outsideAnswer)
		}()
	}
	for range names {
		if <-found {
			o.keep(key, "", 5*time.Minute)
			return true
		}
	}
	if ctx.Err() == nil {
		o.keep(key, refuseDNS, 30*time.Second)
	}
	return false
}
