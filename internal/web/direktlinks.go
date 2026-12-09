package web

import (
	"html/template"
	"net/http"
	"net/url"
	"strings"

	"github.com/go-chi/chi/v5"
)

// Direktlinks (0.82.139, Entwurf 2026-12-09-direktlinks-design.md): Verwaltung → Einstellungen →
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
		Desc:   "Für den Wandbildschirm: der Standard-Leitstand im Vollbild, ohne Rahmen.",
		Path:   "/global/?vollbild=1", Route: "/global/", Access: "guest"},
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

// DirectLinksData: Seite Direktlinks.
type DirectLinksData struct {
	BaseData
	Cards     []directLinkCard
	Base      string
	FromHost  bool // Grundadresse stammt nur aus dem Aufruf dieser Seite (PDH_PUBLIC_URL fehlt)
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
	return h
}

// directLinkBase: Grundadresse – die eingestellte öffentliche Adresse (PDH_PUBLIC_URL), sonst
// Schema aus der Verbindung und Host der eigenen Anfrage. fromHost = ohne Einstellung.
func (h *Handler) directLinkBase(r *http.Request) (base string, fromHost bool) {
	return directLinkBaseFrom(h.mailConfig().PublicURL, r)
}

func directLinkBaseFrom(configured string, r *http.Request) (string, bool) {
	if u := strings.TrimRight(strings.TrimSpace(configured), "/"); u != "" {
		if pu, err := url.Parse(u); err == nil && (pu.Scheme == "http" || pu.Scheme == "https") && pu.Host != "" {
			return u, false
		}
	}
	host := directLinkHost(r)
	if host == "" {
		return "", true
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return scheme + "://" + host, true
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
	base, fromHost := h.directLinkBase(r)
	d := DirectLinksData{BaseData: h.baseData(r, "direktlinks", "Direktlinks", "Direktlinks"), Base: base, FromHost: fromHost}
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
