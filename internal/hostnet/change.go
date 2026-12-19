package hostnet

import (
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"strings"
)

// Prüfung einer gewünschten Änderung der IPv4-Einstellung (Seite „Netzwerk“ → „Bearbeiten“).
// Web und Update-Agent prüfen unabhängig voneinander mit denselben Regeln; der Agent entscheidet.
// Nicht geprüft wird hier, ob die Adresse im Netz schon belegt ist oder das Gateway antwortet –
// das macht das Skript auf dem Server (arping bzw. ping), weil nur dort das Netz erreichbar ist.

// Rückfallfristen in Sekunden: im selben Netz 2 Minuten, in einem anderen Netz 5 Minuten (der
// Server ist danach unter der alten Adresse nicht mehr erreichbar – Zeit, die neue zu öffnen).
const (
	RollbackSameNet  = 120
	RollbackOtherNet = 300
)

// Change ist die gewünschte feste IPv4-Einstellung der Netzwerkkarte der Standardroute.
type Change struct {
	Addr    string   // Adresse mit Präfix, z. B. 192.0.2.14/24
	Gateway string   // Gateway (muss im Netz der Adresse liegen)
	DNS     []string // ein bis drei IPv4-Adressen
	Search  []string // Suchdomänen (freiwillig, höchstens drei)
}

// Checked ist eine geprüfte, vereinheitlichte Änderung.
type Checked struct {
	Change
	Prefix    netip.Prefix
	NewSubnet bool // die Adresse liegt in einem anderen Netz als die jetzige
	NewAddr   bool // die Adresse selbst ist neu (nur dann wird sie auf Belegung geprüft)
	// AddrChange: Adresse oder Präfix ändern sich. Am aktiven Server des Verbunds gesperrt.
	AddrChange bool
}

// Rollback: Frist bis zum Rückfall in Sekunden.
func (c Checked) Rollback() int {
	if c.NewSubnet {
		return RollbackOtherNet
	}
	return RollbackSameNet
}

var searchDomainRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]{0,60}[a-z0-9])?$`)

// ValidIPv4Host: eine einzelne IPv4-Adresse ohne Präfix, in der Schreibweise a.b.c.d ohne
// führende Nullen.
func ValidIPv4Host(s string) (netip.Addr, bool) {
	a, err := netip.ParseAddr(strings.TrimSpace(s))
	if err != nil || !a.Is4() || a.String() != strings.TrimSpace(s) {
		return netip.Addr{}, false
	}
	return a, true
}

// SearchList: Suchdomänen aus Freitext (Komma, Semikolon, Leerzeichen), klein geschrieben,
// ohne Doppelte; ein Fehlertext, wenn eine ungültig ist oder es mehr als drei sind.
func SearchList(s string) ([]string, error) {
	var out []string
	for _, f := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ';' || r == ' ' || r == '\t' }) {
		f = strings.ToLower(strings.Trim(f, "."))
		if f == "" {
			continue
		}
		if !searchDomainRe.MatchString(f) {
			return nil, fmt.Errorf("Ungültige Suchdomäne: %s", f)
		}
		dup := false
		for _, x := range out {
			dup = dup || x == f
		}
		if !dup {
			out = append(out, f)
		}
	}
	if len(out) > 3 {
		return nil, errors.New("Höchstens drei Suchdomänen")
	}
	return out, nil
}

// CheckChange prüft c gegen den jetzigen Zustand cur. exclude: Adressen, die der Server nie
// bekommen darf (gemeinsame Adresse des Verbunds, Adressen des Partners und des Zeugen).
func CheckChange(c Change, cur Summary, exclude []netip.Addr) (Checked, error) {
	out := Checked{}
	p, err := netip.ParsePrefix(strings.TrimSpace(c.Addr))
	if err != nil || !p.Addr().Is4() {
		return out, errors.New("Adresse bitte mit Präfix eingeben, z. B. 192.0.2.14/24")
	}
	addr := p.Addr()
	if _, ok := ValidIPv4Host(addr.String()); !ok || addr.String()+"/"+fmt.Sprint(p.Bits()) != strings.TrimSpace(c.Addr) {
		return out, errors.New("Adresse bitte in der Schreibweise 192.0.2.14/24 eingeben")
	}
	if p.Bits() < 8 || p.Bits() > 30 {
		return out, fmt.Errorf("Der Präfix muss zwischen 8 und 30 liegen (eingegeben: /%d)", p.Bits())
	}
	if addr.IsUnspecified() || addr.IsLoopback() || addr.IsMulticast() || addr.IsLinkLocalUnicast() || addr.As4()[0] >= 240 {
		return out, fmt.Errorf("%s ist keine Adresse für einen Server", addr)
	}
	net := p.Masked()
	if addr == net.Addr() || addr == lastAddr(net) {
		return out, fmt.Errorf("%s ist die Netz- oder Broadcastadresse von %s", addr, net)
	}
	for _, x := range exclude {
		if x.Unmap() == addr {
			return out, fmt.Errorf("Die Adresse %s gehört schon zum Verbund (gemeinsame Adresse, Partner oder Zeuge)", addr)
		}
	}
	gw, ok := ValidIPv4Host(c.Gateway)
	if !ok {
		return out, errors.New("Gateway bitte als IPv4-Adresse eingeben, z. B. 192.0.2.1")
	}
	if !net.Contains(gw) {
		return out, fmt.Errorf("Das Gateway %s liegt nicht im Netz %s", gw, net)
	}
	if gw == addr || gw == net.Addr() || gw == lastAddr(net) {
		return out, fmt.Errorf("Das Gateway %s darf nicht die Adresse des Servers, des Netzes oder des Broadcasts sein", gw)
	}
	var dns []string
	for _, s := range c.DNS {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if !ValidDNS(s) {
			return out, fmt.Errorf("Ungültiger DNS-Server: %q", s)
		}
		s = netip.MustParseAddr(s).String()
		dup := false
		for _, x := range dns {
			dup = dup || x == s
		}
		if !dup {
			dns = append(dns, s)
		}
	}
	if len(dns) < 1 || len(dns) > 3 {
		return out, errors.New("Bitte ein bis drei DNS-Server eingeben")
	}
	search, err := SearchList(strings.Join(c.Search, ","))
	if err != nil {
		return out, err
	}
	out.Change = Change{Addr: p.String(), Gateway: gw.String(), DNS: dns, Search: search}
	out.Prefix = p
	if cp, err := netip.ParsePrefix(cur.Addr); err == nil {
		out.NewSubnet = cp.Masked() != net
		out.NewAddr = cp.Addr() != addr
		out.AddrChange = out.NewAddr || cp.Bits() != p.Bits()
	} else {
		out.NewAddr, out.AddrChange = true, true
	}
	return out, nil
}

// lastAddr: Broadcastadresse eines IPv4-Netzes.
func lastAddr(n netip.Prefix) netip.Addr {
	b := n.Addr().As4()
	host := uint32(0xFFFFFFFF) >> n.Bits()
	v := uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
	v |= host
	return netip.AddrFrom4([4]byte{byte(v >> 24), byte(v >> 16), byte(v >> 8), byte(v)})
}
