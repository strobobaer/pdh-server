package web

import (
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"pdh/internal/core/users"
)

// QR-Code einer Anlage am Handy: Für die Instandhaltung öffnet /a/{id} die Anlage in der Web-App (app_web_package.go)
// statt der Infoseite. Der aufgedruckte Code bleibt, wie er ist. Für alle anderen (Bediener, die nur melden), am PC, ohne
// Anmeldung (Easy-Mode) und ohne abgelegte Web-App ändert sich nichts.

const (
	// appWebAssetFrom: ab dieser Version öffnet die Web-App die Anlage aus /app/web/?a=<id>.
	appWebAssetFrom = "1.9.1"
	// assetPlainQuery: /a/{id}?ansicht=pdh – „Alles im PDH“ in der Web-App, immer die Infoseite.
	assetPlainQuery = "ansicht"
)

// assetAppURL: Adresse der Anlage in der Web-App, "" = die Infoseite zeigen.
func (h *Handler) assetAppURL(r *http.Request, id string) string {
	if r.Method != http.MethodGet || !h.appIsPerson(r) || isBoardVisit(r) || h.scanStrict(r) {
		return ""
	}
	switch r.Header.Get("Sec-Fetch-Dest") {
	case "document", "": // leer: älterer Browser
	default:
		return ""
	}
	q := r.URL.Query()
	scanned := q.Get("scan") == "1" // „Scannen“ im PDH (scan_widget.go)
	onApp, may := h.appViewFor(r)
	if q.Get(assetPlainQuery) == viewPDH && (may || !h.onAppAddress(r)) {
		return ""
	}
	for k := range q { // Abschluss, Rüsten, „nur diese Anlage“ gibt es nur auf der Infoseite
		if k != "scan" && k != assetPlainQuery {
			return ""
		}
	}
	if !onApp && (h.onAppAddress(r) || !mobileDevice(r) || !scanned && fromPDHPage(r) || !h.scansInApp(r)) {
		return ""
	}
	b := h.appWebBuild(r.Context())
	if b == nil {
		return ""
	}
	if old, ok := appVersionLess(b.Version, appWebAssetFrom); old || !ok {
		return ""
	}
	if _, err := os.Stat(filepath.Join(b.dir(), "index.html")); err != nil {
		return ""
	}
	return appWebBase + "?a=" + strings.ToLower(id)
}

// scansInApp: Instandhaltung (wie beim Fertigmelden über den QR-Code, scan_jump.go) und Administratoren.
func (h *Handler) scansInApp(r *http.Request) bool {
	u := getUser(r)
	if u.Role.Base() == users.RoleAdmin {
		return true
	}
	team, err := h.scanTeam(r.Context())
	return err == nil && team[u.ID]
}

// fromPDHPage: führte ein Verweis im PDH hierher? Wer am Handy im vollen PDH arbeitet, bleibt dort. Anmeldung und
// Meldeseite zählen nicht: Dort geht es nach dem Scannen weiter.
func fromPDHPage(r *http.Request) bool {
	u, err := url.Parse(r.Referer())
	if err != nil || u.Host == "" || !strings.EqualFold(u.Host, r.Host) {
		return false
	}
	return !underPath(u.Path, "/login") && !underPath(u.Path, "/e")
}
