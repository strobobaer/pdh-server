package web

// Gemeinsame Herkunftsprüfung gegen Anfragen fremder Seiten (CSRF). Eine Stelle für die globale Prüfung
// (SecurityMiddleware), die Wartungsaktionen, den Spiegel, die Kiosk-Terminals und die SSO-Wege.
//
// Regeln:
//   - Geprüft werden nur schreibende Methoden (POST, PUT, PATCH, DELETE) mit Sitzungs-Cookie (pdh_token oder
//     Ausweis des Bildschirmschoners). Ohne Cookie gibt es nichts zu missbrauchen (Werkzeuge, Geräte, Webhooks).
//   - Anfragen mit Authorization: Bearer und ohne pdh_token-Cookie (Schnittstellen, App, Terminal-Software,
//     pdh-ha, Update-Agent) sind nicht anfällig und gehen durch.
//   - Sendet der Browser Sec-Fetch-Site, entscheidet es: nur same-origin und none. Ohne die Kopfzeile (ältere
//     Browser, einfaches http) entscheidet Origin, sonst Referer, gegen den eigenen Rechnernamen; fehlen beide
//     (Werkzeuge ohne Browser), geht die Anfrage durch.
//   - Ausnahmen nach Pfad (csrfExemptPaths): der Sammelweg für CSP-Meldungen, die KI-Schnittstelle /mcp (prüft
//     selbst, lehnt jede Anfrage mit Origin ab) und die App-Schnittstelle.

import (
	"net/http"
	"net/url"
	"strings"
)

// csrfExemptPaths: Wege, die die Prüfung nie trifft.
var csrfExemptPaths = []string{secReportPath, "/mcp", "/api/app/"}

func writingMethod(m string) bool {
	switch m {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	}
	return false
}

// foreignSite: Die Anfrage kommt laut Sec-Fetch-Site von einer anderen Seite (same-site oder cross-site).
// Schutz zusätzlich zum SameSite-Cookie; ohne die Kopfzeile (ältere Browser, einfaches HTTP, Werkzeuge) geht
// die Anfrage durch (R72).
func foreignSite(r *http.Request) bool {
	sfs := r.Header.Get("Sec-Fetch-Site")
	return sfs != "" && sfs != "same-origin" && sfs != "none"
}

// foreignOrigin: wie foreignOriginWith ohne weitere Rechnernamen.
func foreignOrigin(r *http.Request, publicURL string) bool {
	return foreignOriginWith(r, publicURL, nil, true)
}

// foreignOriginWith: Prüfung für schreibende Aktionen. Mit Sec-Fetch-Site wie foreignSite. Ohne die Kopfzeile
// entscheidet Origin, falls vorhanden (sonst Referer): Sein Host muss zu Host, X-Forwarded-Host (nur von einem
// Proxy im eigenen Netz), PDH_PUBLIC_URL oder einem eingetragenen Rechnernamen passen. Ist Host ein
// Loopback-Host (PDH hinter einem Proxy ohne Host-Weitergabe), geht die Anfrage durch. Ohne beide Kopfzeilen
// (Werkzeuge) ebenso.
func foreignOriginWith(r *http.Request, publicURL string, extra []string, trustFwd bool) bool {
	if r.Header.Get("Sec-Fetch-Site") != "" {
		return foreignSite(r)
	}
	o := r.Header.Get("Origin")
	if o == "" {
		o = r.Header.Get("Referer") // ohne Origin entscheidet die Herkunftsseite
	}
	if o == "" {
		return false
	}
	u, err := url.Parse(o)
	if err != nil || u.Host == "" {
		return true // z. B. „null“ aus einer abgeschotteten Seite
	}
	if loopbackHost(r.Host) {
		return false
	}
	hosts := []string{r.Host}
	if trustFwd {
		fwd, _, _ := strings.Cut(r.Header.Get("X-Forwarded-Host"), ",")
		hosts = append(hosts, strings.TrimSpace(fwd))
	}
	if pu, err := url.Parse(strings.TrimSpace(publicURL)); err == nil && pu.Host != "" {
		hosts = append(hosts, pu.Host)
	}
	hosts = append(hosts, extra...)
	for _, host := range hosts {
		if host != "" && strings.EqualFold(u.Host, host) {
			return false
		}
	}
	return true
}

// sameOriginRequest: die Anfrage stammt von dieser Seite (oder trägt keine Herkunft).
func sameOriginRequest(r *http.Request, publicURL string) bool {
	return !foreignOrigin(r, publicURL)
}

// csrfRefused: Soll die schreibende Anfrage abgewiesen werden? (Nur für writingMethod aufrufen.)
func csrfRefused(r *http.Request, publicURL string, extraHosts []string) bool {
	for _, p := range csrfExemptPaths {
		if r.URL.Path == strings.TrimSuffix(p, "/") || strings.HasPrefix(r.URL.Path, p) && strings.HasSuffix(p, "/") {
			return false
		}
	}
	tok, errTok := r.Cookie(sessionCookieName)
	hasTok := errTok == nil && tok.Value != ""
	saver, errSaver := r.Cookie(saverPassCookie)
	hasSaver := errSaver == nil && saver.Value != ""
	if !hasTok && !hasSaver {
		return false // keine Sitzung, die missbraucht werden könnte
	}
	if hasBearer(r) && !hasTok {
		return false // Zugangsschlüssel statt Cookie
	}
	return foreignOriginWith(r, publicURL, extraHosts, privateRemote(r))
}

func cookieValue(r *http.Request, name string) (string, bool) {
	c, err := r.Cookie(name)
	if err != nil || c.Value == "" {
		return "", false
	}
	return c.Value, true
}
