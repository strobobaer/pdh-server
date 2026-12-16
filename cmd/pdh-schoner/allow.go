package main

import (
	"errors"
	"net"
	"net/url"
	"path"
	"strings"
)

// allowList ist die Sperrliste des Programms: Alles, was sie nicht ausdrücklich nennt, bekommt 403.
// Erlaubt sind nur die Schoner-Wege und versionierten Dateien des eigenen Servers sowie die vom
// Server genannten Zusatzquellen (Ursprünge oder Pfade freigegebener Folien).
type allowList struct {
	base  *url.URL
	extra []extraSource
}

// extraSource ist eine Zusatzquelle: ganzer Ursprung (prefix == "") oder Pfad-Vorsatz mit "/" am Ende.
type extraSource struct {
	scheme, host string
	prefix       string
}

// newAllowList baut die Sperrliste. server ist der Ursprung des PDH (https://host[:port]),
// extra die Zusatzquellen ("https://host[:port]" oder "https://host/pfad/" mit Pfad). http ist nur mit
// allowHTTP erlaubt; Aufrufer geben dafür ausschließlich laborBuild mit.
func newAllowList(server string, extra []string, allowHTTP bool) (*allowList, error) {
	base, err := parseOrigin(server, allowHTTP)
	if err != nil {
		return nil, err
	}
	if p := base.EscapedPath(); p != "" && p != "/" {
		return nil, errors.New("Serveradresse ohne Pfad erwartet")
	}
	a := &allowList{base: base}
	for _, raw := range extra {
		u, err := parseOrigin(raw, allowHTTP)
		if err != nil {
			return nil, err
		}
		p := u.EscapedPath()
		if p == "" || p == "/" {
			if sameOrigin(u, base) {
				return nil, errors.New("Zusatzquelle darf nicht der ganze eigene Server sein")
			}
			a.extra = append(a.extra, extraSource{scheme: strings.ToLower(u.Scheme), host: hostKey(u)})
			continue
		}
		if badPath(p) {
			return nil, errors.New("ungültiger Pfad in Zusatzquelle")
		}
		if !strings.HasSuffix(p, "/") {
			p += "/"
		}
		a.extra = append(a.extra, extraSource{scheme: strings.ToLower(u.Scheme), host: hostKey(u), prefix: p})
	}
	return a, nil
}

// parseOrigin liest eine Adresse und prüft Schema (https, http nur mit allowHTTP), Host und fehlende Zugangsdaten.
func parseOrigin(raw string, allowHTTP bool) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return nil, errors.New("Adresse nicht lesbar")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "https" && !(allowHTTP && scheme == "http") {
		return nil, errors.New("nur https ist erlaubt")
	}
	if u.Host == "" || u.Hostname() == "" || !asciiHost(u.Host) || u.User != nil || u.Opaque != "" || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("ungültige Adresse")
	}
	if h := u.Hostname(); net.ParseIP(h) == nil && !dnsName(h) {
		return nil, errors.New("ungültiger Hostname")
	}
	return u, nil
}

// dnsName (N2): ein Hostname als echter DNS-Name – Teile aus Buchstaben, Ziffern, "-" und "_" (Windows-Namen), je
// 1 bis 63 Zeichen, "-" nicht am Rand eines Teils; kein leerer Teil, also kein führender, doppelter oder
// abschließender Punkt (in der Ausnahmeliste der Netzschranke hieße ".firma.de" „alle Unterdomänen“); kein "*";
// höchstens 253 Zeichen.
func dnsName(h string) bool {
	if h == "" || len(h) > 253 {
		return false
	}
	for _, l := range strings.Split(h, ".") {
		if l == "" || len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' {
			return false
		}
		for i := 0; i < len(l); i++ {
			c := l[i]
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
				return false
			}
		}
	}
	return true
}

// hostKey: kleingeschriebener Host mit Port; der Standardport des Schemas entfällt.
func hostKey(u *url.URL) string {
	h := strings.ToLower(u.Hostname())
	port := u.Port()
	if port == "" || (port == "443" && strings.EqualFold(u.Scheme, "https")) || (port == "80" && strings.EqualFold(u.Scheme, "http")) {
		return h
	}
	return net.JoinHostPort(h, port)
}

// asciiHost: Hosts mit Nicht-ASCII-Zeichen werden nie angenommen (Browser melden Punycode; kein Vergleich über Schreibweisen).
func asciiHost(h string) bool {
	for i := 0; i < len(h); i++ {
		if h[i] >= 0x80 {
			return false
		}
	}
	return true
}

// cleanPath: der Pfad ist schon in Normalform (kein //, /./ oder /../); ein einzelner Schrägstrich am Ende ist erlaubt.
func cleanPath(p string) bool {
	if p == "" || p == "/" {
		return true
	}
	return path.Clean(strings.TrimSuffix(p, "/")) == strings.TrimSuffix(p, "/")
}

func sameOrigin(a, b *url.URL) bool {
	return strings.EqualFold(a.Scheme, b.Scheme) && hostKey(a) == hostKey(b)
}

// badPath: Rückwärtsschritte und verschlüsselte Trenner (%2e, %2f, %5c) sowie Rückstriche.
func badPath(escaped string) bool {
	l := strings.ToLower(escaped)
	return strings.Contains(l, "..") || strings.Contains(l, "%2e") || strings.Contains(l, "%2f") ||
		strings.Contains(l, "%5c") || strings.Contains(l, `\`)
}

// allowed sagt, ob das Programm die Adresse laden darf.
func (a *allowList) allowed(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Opaque != "" || u.Host == "" || !asciiHost(u.Host) {
		return false
	}
	p := u.EscapedPath()
	if badPath(p) || badPath(u.Path) || !cleanPath(p) || !cleanPath(u.Path) {
		return false
	}
	if sameOrigin(u, a.base) {
		// Kopplung und Anmeldung führt nur das Programm selbst aus; ohne Rücksicht auf Groß-/Kleinschreibung
		// und auch in verschlüsselter Schreibweise (%70c).
		for _, q := range []string{p, u.Path} {
			l := strings.ToLower(q)
			if l == "/schoner/pc" || strings.HasPrefix(l, "/schoner/pc/") {
				return false
			}
		}
		if p == "/schoner" || strings.HasPrefix(p, "/schoner/") || strings.HasPrefix(p, "/vendor/") {
			return true
		}
	}
	for _, e := range a.extra {
		if !strings.EqualFold(u.Scheme, e.scheme) || hostKey(u) != e.host {
			continue
		}
		if e.prefix == "" || p == strings.TrimSuffix(e.prefix, "/") || strings.HasPrefix(p, e.prefix) {
			return true
		}
	}
	return false
}
