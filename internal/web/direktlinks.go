package web

import (
	"html/template"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"

	"github.com/go-chi/chi/v5"
)

// Direktlinks (0.82.138, Entwurf 2026-12-09-direktlinks-design.md): Verwaltung → Einstellungen →
// Direktlinks. Je Geräte-Seite die fertige Adresse zum Eintragen als Startseite im Browser,
// mit Kopieren, Öffnen und QR-Code. Nur Adressen, nie ein Token oder Anmeldedaten im Link.
// Recht: system.ui_defaults.

// directLinkDef: ein Eintrag des Registers – neue Geräte-Seiten brauchen nur eine Zeile.
type directLinkDef struct {
	Key, Name, Desc, Icon string
	Path                  string // Adresse (mit Vollbild-Parameter, wo die Seite ihn kennt)
	Route                 string // Route ohne Parameter, die vorhanden sein muss ("" = Path ohne Abfrage)
	Access                string // guest | login | card | terminal
	Optional              bool   // nur anzeigen, wenn die Route im Programm registriert ist
}

var directLinkDefs = []directLinkDef{
	{Key: "leitstand", Name: "Leitstand (Wandbildschirm)", Icon: "ti-device-tv",
		Desc: "Für den Wandbildschirm: der Standard-Leitstand im Vollbild, ohne Rahmen.",
		Path: "/global/?vollbild=1", Route: "/global/", Access: "guest"},
	{Key: "bm", Name: "Betriebsmittelausgabe", Icon: "ti-hand-grab",
		Desc: "Für den Rechner an der Ausgabe: Betriebsmittel ausgeben und zurücknehmen.",
		Path: "/bm", Access: "card", Optional: true},
	{Key: "terminal", Name: "Anlagenterminal und Infobildschirm", Icon: "ti-device-desktop",
		Desc: "Für den Wandmonitor an der Anlage oder den Infobildschirm mit Folien.",
		Path: "/terminal", Access: "terminal"},
	{Key: "material", Name: "Material buchen", Icon: "ti-package-import",
		Desc: "Für den Rechner im Lager: Teile entnehmen, zurückgeben und zubuchen.",
		Path: "/inventory/book", Access: "card"},
	{Key: "stocktake", Name: "Inventur", Icon: "ti-clipboard-list",
		Desc: "Für das Tablet beim Zählen im Lager.",
		Path: "/inventory/stocktake", Access: "login"},
}

// directLinkAccess: Hinweis, was die Zielseite zum Benutzen braucht.
func directLinkAccess(access string) (label, icon string) {
	switch access {
	case "guest":
		return "Ohne Anmeldung", "ti-eye"
	case "card":
		return "Anmeldung oder Karte", "ti-id-badge-2"
	case "terminal":
		return "Terminal-Kopplung nötig", "ti-link"
	}
	return "Anmeldung nötig", "ti-user-check"
}

type directLinkCard struct {
	Key, Name, Desc, Icon string
	URL                   string
	Access, AccessIcon    string
	QR                    template.HTML
}

// directLinkAddr: eine bekannte Grundadresse zur Auswahl.
type directLinkAddr struct {
	Key, Label, Base string
	Selected         bool
	Href             string // Auswahl-Link (?adresse=)
}

// DirectLinksData: Seite Direktlinks.
type DirectLinksData struct {
	BaseData
	Cards     []directLinkCard
	Base      string
	Addrs     []directLinkAddr // bekannte Adressen; mehrere = Auswahl
	Known     bool             // mindestens eine feste (eingestellte) Adresse bekannt
	KioskLine string
}

// directLinkHost: Host aus der eigenen Anfrage – nur wenn er wie ein Rechnername mit
// optionalem Anschluss aussieht. Nie X-Forwarded-Host.
func directLinkHost(r *http.Request) string {
	h := strings.TrimSpace(r.Host)
	if h == "" || strings.ContainsAny(h, "/\\@?#% \t\r\n\"'<>") {
		return ""
	}
	if u, err := url.Parse("//" + h); err != nil || u.Host != h {
		return ""
	}
	if !directLinkOwnName(h) {
		return ""
	}
	return h
}

// directLinkOwnName: nur Namen, die wie die eigene Adresse im Haus aussehen (private oder lokale
// Adresse, Name ohne Punkt, .local/.lan/.internal/.home.arpa/.intranet). Ein Host-Name aus dem Netz
// zählt nie – dafür gibt es die eingestellte öffentliche Adresse (PDH_PUBLIC_URL) und den Cloudflare-Namen.
func directLinkOwnName(hostport string) bool {
	host := hostport
	if hh, _, err := net.SplitHostPort(hostport); err == nil {
		host = hh
	}
	host = strings.ToLower(strings.Trim(host, "[]"))
	if host == "" {
		return false
	}
	if a, err := netip.ParseAddr(host); err == nil {
		cgnat := netip.MustParsePrefix("100.64.0.0/10") // Tailscale
		return a.IsLoopback() || a.IsPrivate() || a.IsLinkLocalUnicast() || cgnat.Contains(a)
	}
	if !strings.Contains(host, ".") {
		return true
	}
	for _, suf := range []string{".local", ".lan", ".internal", ".intranet", ".home.arpa"} {
		if strings.HasSuffix(host, suf) {
			return true
		}
	}
	return false
}

// directLinkScheme: https, wenn die Verbindung TLS ist oder ein Proxy auf diesem Rechner (nginx,
// Tunnel) „X-Forwarded-Proto: https“ gesetzt hat – von anderen Absendern zählt der Kopf nie.
func directLinkScheme(r *http.Request) string {
	if r.TLS != nil {
		return "https"
	}
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		if a, err := netip.ParseAddr(host); err == nil && a.IsLoopback() && strings.EqualFold(strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Proto"), ",")[0]), "https") {
			return "https"
		}
	}
	return "http"
}

// directLinkAddrs: bekannte Grundadressen in fester Reihenfolge – 1. eingestellte öffentliche
// Adresse (PDH_PUBLIC_URL), 2. Name des Cloudflare-Tunnels (https), 3. Aufruf dieser Seite
// (Schema aus der Verbindung, Host der Anfrage; nie X-Forwarded-*). Gleiche Adressen nur einmal.
// Known = eine der ersten beiden ist vorhanden.
func directLinkAddrs(publicURL, cfHost string, r *http.Request) (addrs []directLinkAddr, known bool) {
	seen := map[string]bool{}
	add := func(key, label, base string) {
		base = strings.TrimRight(strings.TrimSpace(base), "/")
		if base == "" || seen[strings.ToLower(base)] {
			return
		}
		seen[strings.ToLower(base)] = true
		addrs = append(addrs, directLinkAddr{Key: key, Label: label, Base: base})
	}
	if pu, err := url.Parse(strings.TrimSpace(publicURL)); err == nil && (pu.Scheme == "http" || pu.Scheme == "https") && pu.Host != "" {
		add("public", "Öffentliche Adresse (Server-Einstellungen)", pu.Scheme+"://"+pu.Host+strings.TrimRight(pu.Path, "/"))
	}
	if h := strings.ToLower(strings.TrimSpace(cfHost)); h != "" && cfHostRe.MatchString(h) {
		add("cloudflare", "Cloudflare-Name (von außen)", "https://"+h)
	}
	known = len(addrs) > 0
	if host := directLinkHost(r); host != "" {
		add("request", "Aufruf dieser Seite", directLinkScheme(r)+"://"+host)
	}
	return addrs, known
}

// directLinkPick: wählt die Adresse (Schlüssel aus ?adresse=, sonst die erste) und setzt die Auswahl-Links.
func directLinkPick(addrs []directLinkAddr, want string) (string, []directLinkAddr) {
	sel := 0
	for i, a := range addrs {
		if a.Key == want {
			sel = i
		}
	}
	for i := range addrs {
		addrs[i].Selected = i == sel
		addrs[i].Href = "/admin/direktlinks?adresse=" + addrs[i].Key
	}
	if len(addrs) == 0 {
		return "", addrs
	}
	return addrs[sel].Base, addrs
}

// directLinkPresent: ist die Route im Programm registriert? Über den Router der Anfrage;
// ohne Router (Test, Rückgriff) gilt sie als nicht vorhanden.
func directLinkPresent(r *http.Request, route string) bool {
	rc := chi.RouteContext(r.Context())
	if rc == nil || rc.Routes == nil {
		return false
	}
	return rc.Routes.Match(chi.NewRouteContext(), http.MethodGet, route)
}

// directLinkCards: die Karten – aus dem Register, plus eine je gespeicherter Leitstand-Tafel.
func directLinkCards(base string, present func(route string) bool, boards []*leitstand) []directLinkCard {
	var out []directLinkCard
	add := func(d directLinkDef) {
		acc, icon := directLinkAccess(d.Access)
		out = append(out, directLinkCard{Key: d.Key, Name: d.Name, Desc: d.Desc, Icon: d.Icon,
			URL: base + d.Path, Access: acc, AccessIcon: icon})
	}
	for _, d := range directLinkDefs {
		route := d.Route
		if route == "" {
			route = d.Path
			if i := strings.IndexAny(route, "?"); i >= 0 {
				route = route[:i]
			}
		}
		if d.Optional && !present(route) {
			continue
		}
		add(d)
		if d.Key == "leitstand" { // je Tafel dieselbe Adresse mit der Tafel
			for _, b := range boards {
				if b == nil || b.IsDefault || !b.Active || !leitstandSlugRe.MatchString(b.Slug) {
					continue
				}
				acc, icon := directLinkAccess("guest")
				out = append(out, directLinkCard{Key: "leitstand-" + b.Slug, Name: "Leitstand: " + b.Name, Icon: d.Icon,
					Desc: "Für den Wandbildschirm: die Tafel „" + b.Name + "“ im Vollbild.",
					URL:  base + "/global/b/" + url.PathEscape(b.Slug) + "?vollbild=1", Access: acc, AccessIcon: icon})
			}
		}
	}
	return out
}

// DirectLinksPage: GET /admin/direktlinks – Recht system.ui_defaults.
func (h *Handler) DirectLinksPage(w http.ResponseWriter, r *http.Request) {
	if !h.hasPerm(r, permUIDefaults) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	cf := ""
	if h.db != nil {
		cf = h.cloudflareSettings(r.Context()).Host
	}
	addrs, known := directLinkAddrs(h.mailConfig().PublicURL, cf, r)
	base, addrs := directLinkPick(addrs, r.URL.Query().Get("adresse"))
	d := DirectLinksData{BaseData: h.baseData(r, "direktlinks", "Direktlinks", "Direktlinks"), Base: base, Addrs: addrs, Known: known}
	d.Cards = directLinkCards(base, func(route string) bool { return directLinkPresent(r, route) }, h.listLeitstaende(r.Context()))
	for i := range d.Cards {
		if qr, err := qrSVG(d.Cards[i].URL); err == nil {
			d.Cards[i].QR = qr
		}
	}
	if len(d.Cards) > 0 {
		d.KioskLine = "msedge --kiosk " + d.Cards[0].URL + " --edge-kiosk-type=fullscreen"
	}
	w.Header().Set("Cache-Control", "no-store")
	h.render(w, "direktlinks", d)
}
