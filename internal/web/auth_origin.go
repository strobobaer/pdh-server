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
	viaWarp       originVia = "cloudflare-geraet" // Gerät mit der Cloudflare-App, Nachweis geprüft (warp_gate.go)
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

// senderKey ist der Schlüssel für Bremsen, Zähler und Warteschlange je Absender: immer die volle
// Adresse (IPv4 und IPv6).
func senderKey(o requestOrigin) string {
	a := normAddr(o.Addr)
	if !a.IsValid() {
		return "absender:unbekannt"
	}
	return "absender:" + a.String()
}

// senderNetPrefix: Schlüsselanfang der zweiten Stufe – das /64 einer öffentlichen IPv6-Adresse.
const senderNetPrefix = "absender-netz:"

// senderNetKey: Eine öffentliche IPv6-Adresse von außerhalb zählt zusätzlich mit ihrem ganzen /64,
// mit höherer Grenze (senderNetMaxFails): Jeder Anschluss hat so viele Adressen und könnte sonst je
// Versuch eine neue nehmen. Die erste Stufe bleibt je Adresse – ein einzelnes Gerät mit altem
// Passwort sperrt so nicht alle, die über dasselbe /64 kommen (z. B. die Firma über Cloudflare).
// Im Firmennetz, im Tailnet, bei ULA und Link-Local ist ein /64 ein ganzes Netz vieler Geräte – dort
// gibt es keine zweite Stufe, ebenso bei IPv4. "" = keine zweite Stufe.
func senderNetKey(o requestOrigin) string {
	a := normAddr(o.Addr)
	if a.IsValid() && a.Is6() && !o.Inside && a.IsGlobalUnicast() && !a.IsPrivate() && !isTailnetAddr(a) {
		return senderNetPrefix + netip.PrefixFrom(a, 64).Masked().String()
	}
	return ""
}

// senderKeys: alle Absender-Schlüssel einer Anfrage, die volle Adresse immer zuerst.
func senderKeys(o requestOrigin) []string {
	if nk := senderNetKey(o); nk != "" {
		return []string{senderKey(o), nk}
	}
	return []string{senderKey(o)}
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
// X-Forwarded-For; ist ein Eintrag weiter rechts unlesbar, ist der Absender unbekannt.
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
		a, ok := parseOriginAddr(entries[i])
		if !ok {
			break // rechtester Eintrag unlesbar: nie weiter nach links (dort steht Gefälschtes)
		}
		if !a.IsLoopback() && !a.IsUnspecified() {
			addr = a
			break
		}
	}
	if cf {
		if _, ok := warpVisitOf(r); ok {
			return addr, viaWarp
		}
		return addr, viaCloudflare
	}
	if !addr.IsValid() {
		return netip.Addr{}, viaUnknown
	}
	return addr, viaProxy
}
