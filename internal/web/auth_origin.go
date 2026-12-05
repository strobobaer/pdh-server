package web

import (
	"net"
	"net/http"
	"net/netip"
	"strings"
)

// originVia sagt, auf welchem Weg eine Anfrage beim PDH angekommen ist.
type originVia string

const (
	viaServer     originVia = "server"            // vom Server selbst (Loopback, ohne Kopfzeilen)
	viaDirect     originVia = "direkt"            // direkt von einer Adresse im Netz
	viaProxy      originVia = "proxy"             // über den eigenen Proxy (nginx) auf diesem Rechner
	viaCloudflare originVia = "cloudflare"        // über den Cloudflare-Tunnel
	viaForeign    originVia = "fremde-kopfzeilen" // fremder Absender mit Weiterleitungs-Kopfzeilen
	viaUnknown    originVia = "unbekannt"         // Adresse nicht bestimmbar
)

// tailnetPrefixes sind die Adressbereiche eines Tailnets.
var tailnetPrefixes = []netip.Prefix{
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("fd7a:115c:a1e0::/48"),
}

// isTailnetAddr meldet, ob die Adresse in einem Tailnet-Bereich liegt.
func isTailnetAddr(a netip.Addr) bool {
	a = normAddr(a)
	for _, p := range tailnetPrefixes {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// senderKey ist der Schlüssel für Bremsen und Zähler je Absender. Eine öffentliche IPv6-Adresse
// von außerhalb zählt mit ihrem ganzen /64: Jeder Anschluss hat mindestens so viele Adressen und
// könnte sonst je Versuch eine neue nehmen. Im Firmennetz, im Tailnet und bei Link-Local ist ein
// /64 dagegen ein ganzes Netz vieler Geräte – dort zählt die volle Adresse, ebenso bei IPv4.
func senderKey(o requestOrigin) string {
	a := normAddr(o.Addr)
	if !a.IsValid() {
		return "absender:unbekannt"
	}
	if a.Is6() && !o.Inside && a.IsGlobalUnicast() && !a.IsPrivate() && !isTailnetAddr(a) {
		return "absender:" + netip.PrefixFrom(a, 64).Masked().String()
	}
	return "absender:" + a.String()
}

func normAddr(a netip.Addr) netip.Addr {
	if !a.IsValid() {
		return a
	}
	return a.Unmap().WithZone("")
}

// parseOriginAddr liest eine Adresse (auch mit Leerzeichen, Port oder
// eckigen Klammern). Unlesbares ergibt false.
func parseOriginAddr(s string) (netip.Addr, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return netip.Addr{}, false
	}
	if a, err := netip.ParseAddr(s); err == nil {
		return normAddr(a), true
	}
	if ap, err := netip.ParseAddrPort(s); err == nil {
		return normAddr(ap.Addr()), true
	}
	if strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]") {
		if a, err := netip.ParseAddr(s[1 : len(s)-1]); err == nil {
			return normAddr(a), true
		}
	}
	return netip.Addr{}, false
}

// originAddr bestimmt Absenderadresse und Weg einer Anfrage, ohne Datenbank.
// CF-Connecting-IP ist nur ein Merkmal für Cloudflare, nie die Quelle der
// Adresse; sie kommt aus dem rechtesten Nicht-Loopback-Eintrag von
// X-Forwarded-For.
func originAddr(r *http.Request) (netip.Addr, originVia) {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	remote, ok := parseOriginAddr(host)
	if !ok {
		return netip.Addr{}, viaUnknown
	}
	h := r.Header
	forwarded := len(h.Values("X-Forwarded-For")) > 0 || len(h.Values("X-Real-IP")) > 0 || len(h.Values("Forwarded")) > 0
	cf := len(h.Values("CF-Connecting-IP")) > 0 || len(h.Values("Cf-Ray")) > 0 || len(h.Values("Cdn-Loop")) > 0
	if !remote.IsLoopback() {
		if forwarded || cf {
			return remote, viaForeign
		}
		return remote, viaDirect
	}
	if !forwarded && !cf {
		return remote, viaServer
	}
	var addr netip.Addr
	var entries []string
	for _, v := range h.Values("X-Forwarded-For") {
		entries = append(entries, strings.Split(v, ",")...)
	}
	for i := len(entries) - 1; i >= 0; i-- {
		if a, ok := parseOriginAddr(entries[i]); ok && !a.IsLoopback() && !a.IsUnspecified() {
			addr = a
			break
		}
	}
	if cf {
		return addr, viaCloudflare
	}
	if !addr.IsValid() {
		return netip.Addr{}, viaUnknown
	}
	return addr, viaProxy
}
