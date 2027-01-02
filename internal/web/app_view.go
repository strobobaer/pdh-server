package web

import (
	"net/http"
	"net/url"
	"strings"
	"time"

	"pdh/internal/core/users"
)

// App-Ansicht unter der Adresse der Web-App (app_address.go): nur der Startbildschirm und die Seiten hinter seinen
// Kacheln, mit Fußleiste an jedem Gerät. Das volle PDH öffnet dort nur, wer app.desktop hat: am PC von selbst, an Handy
// und Tablet über „Zum PDH-Server“. Was jemand sehen und tun darf, regeln weiter allein die Rechte der Seiten; die
// öffentliche Adresse bleibt für alle, wie sie ist.

const (
	permAppDesktop = "app.desktop"
	viewCookie     = "pdh_ansicht" // gewählte Ansicht dieses Geräts: viewApp | viewPDH, sonst nach dem Gerät
	touchCookie    = "pdh_touch"   // setzt pdh-pwa.js am iPad, das sich als Mac ausgibt
	viewApp        = "app"
	viewPDH        = "pdh"
)

func cookieIs(r *http.Request, name, want string) bool {
	c, err := r.Cookie(name)
	return err == nil && c.Value == want
}

// mobileDevice: Handy oder Tablet? Die Angabe kommt vom Browser und entscheidet nur über die erste Ansicht.
func mobileDevice(r *http.Request) bool {
	ua := r.UserAgent()
	for _, s := range []string{"iPhone", "iPad", "Android", "Mobile"} {
		if strings.Contains(ua, s) {
			return true
		}
	}
	return cookieIs(r, touchCookie, "1")
}

// appViewFor: gilt für diese Anfrage die App-Ansicht? may: die Person darf ins volle PDH wechseln.
func (h *Handler) appViewFor(r *http.Request) (on, may bool) {
	if !h.appIsPerson(r) || isBoardVisit(r) || !h.onAppAddress(r) {
		return false, false
	}
	if !h.hasPerm(r, permAppDesktop) {
		return true, false
	}
	switch {
	case cookieIs(r, viewCookie, viewPDH):
		return false, true
	case cookieIs(r, viewCookie, viewApp):
		return true, true
	}
	return mobileDevice(r), true
}

// appViewPaths: Seiten der App neben den Zielen der Kacheln (startTileURL).
var appViewPaths = []string{"/storage", "/ms", "/help", "/app/cockpit", "/app/install", "/app/web", "/zwei-faktor", "/users/me"}

func underPath(path, base string) bool { return path == base || strings.HasPrefix(path, base+"/") }

// appViewBlocked: gehört die Seite nur zum vollen PDH? Gesperrt sind die Seiten der Navigation und der Verwaltung, die
// keine Kachel öffnet. Dateien, Bilder und Abfragen stehen in keiner Navigation und gehen weiter.
func appViewBlocked(path string) bool {
	for _, u := range startTileURL {
		if p, _, _ := strings.Cut(u, "?"); underPath(path, p) {
			return false
		}
	}
	for _, p := range appViewPaths {
		if underPath(path, p) {
			return false
		}
	}
	if underPath(path, "/admin") || underPath(path, "/core") {
		return true
	}
	for _, d := range navDefs {
		if p, _, _ := strings.Cut(d.Href, "?"); len(p) > 1 && underPath(path, p) {
			return true
		}
	}
	return false
}

// appViewGate: ohne app.desktop führt eine Seite des vollen PDH zurück zum Startbildschirm. true = beantwortet.
func (h *Handler) appViewGate(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodGet || !appViewBlocked(r.URL.Path) {
		return false
	}
	switch r.Header.Get("Sec-Fetch-Dest") {
	case "document":
	case "": // älterer Browser
		if r.Header.Get("HX-Request") != "" || !strings.Contains(r.Header.Get("Accept"), "text/html") {
			return false
		}
	default:
		return false
	}
	if on, may := h.appViewFor(r); !on || may {
		return false
	}
	http.Redirect(w, r, h.appHome(r.Context()), http.StatusFound)
	return true
}

// AppViewWeb: POST /ansicht (to=app|pdh) – Ansicht dieses Geräts wählen.
func (h *Handler) AppViewWeb(w http.ResponseWriter, r *http.Request) {
	to := r.FormValue("to")
	if to != viewApp && to != viewPDH {
		http.Error(w, tr(h.requestLang(r), "Ungültige Anfrage."), http.StatusBadRequest)
		return
	}
	if !h.onAppAddress(r) { // normale Adresse, aus der Web-App nach dem Scannen (asset_app.go): nichts zu merken
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	if _, may := h.appViewFor(r); !may {
		http.Error(w, tr(h.requestLang(r), "Keine Berechtigung."), http.StatusForbidden)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: viewCookie, Value: to, Path: "/", MaxAge: int((365 * 24 * time.Hour).Seconds()),
		HttpOnly: true, Secure: requestIsHTTPS(r), SameSite: http.SameSiteLaxMode})
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// attachAppView: Seitendaten für die App-Ansicht und die Benutzerliste des Geräts.
func (h *Handler) attachAppView(r *http.Request, b *BaseData, u *users.User) {
	b.AppView, b.CanAppDesktop = h.appViewFor(r)
	if u.ID != "" && !u.IsSystemUser && !b.IsOverrideSession && !b.IsBoardVisit && h.knownUsersOn(r) {
		b.KnownLogin = totpAccountName(u)
	}
}

// trimAppView: links bleibt nur der Weg zum Startbildschirm; im Menüband entfallen die Seiten des vollen PDH.
func trimAppView(b *BaseData) {
	home := navItem{"cockpit", startURL, "ti-layout-grid", tr(b.Lang, "Cockpit"), "cockpit_start", false}
	b.Nav = []navGroup{{Items: []navItem{home}}}
	area := navArea{Key: "cockpit", Label: home.Label, Icon: home.Icon, Items: []navItem{home}}
	b.Rail = areaView{Areas: []navArea{area}}
	if b.Page == home.Page {
		b.Rail.Current = area.Key
	}
	var tabs []ribbonTab
	for _, t := range b.Ribbon {
		if t.Href != "" && hrefBlocked(t.Href) {
			continue
		}
		var groups []ribbonGroup
		for _, g := range t.Groups {
			if g.Items = appRibbonItems(g.Items); len(g.Items) > 0 || g.Slot != "" {
				groups = append(groups, g)
			}
		}
		t.Groups = groups
		tabs = append(tabs, t)
	}
	b.Ribbon = tabs
}

func hrefBlocked(href string) bool {
	u, err := url.Parse(href)
	return err == nil && u.Host == "" && appViewBlocked(u.Path)
}

func appRibbonItems(in []ribbonItem) []ribbonItem {
	var out []ribbonItem
	for _, it := range in {
		if it.Href != "" && hrefBlocked(it.Href) {
			continue
		}
		if len(it.Menu) > 0 {
			if it.Menu = appRibbonItems(it.Menu); len(it.Menu) == 0 {
				continue
			}
		}
		out = append(out, it)
	}
	return out
}

// knownUsersOn: Merkt sich dieses Gerät die letzten Benutzer (pdh-users.js)? Unter der Adresse der Web-App und in der
// installierten Website. Die Liste liegt nur im Browser: Name und Anmeldename, nie ein Kennwort.
func (h *Handler) knownUsersOn(r *http.Request) bool { return pwaClient(r) || h.onAppAddress(r) }
