package web

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

// Widget „Scannen“ (dashboard_widgets.go): Kamera oder Handscanner liefert
// einen Code, GET /scan?code= öffnet das Passende:
//   - QR-Code einer Anlage bzw. eines IT-Assets (…/a/{id}, …/e/{id}) → Infoseite /a/{id}
//   - nackte UUID einer Anlage bzw. eines IT-Assets → /a/{id}
//   - Werkzeug: QR-Code …/werkzeuge/{id}, Nummer WZ-…, eingravierte Nummer → Akte (tooling_scan.go)
//   - alles andere (Etikett, Kanban-Karte, EAN, Teile-/Herstellernummer) → /inventory/lookup

var assetQRRe = regexp.MustCompile(`/(?:a|e)/([0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12})(?:[/?#].*)?$`)

var bareUUIDRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// scanTarget: Ziel fuer einen gescannten Code (kind: Art der UUID, "" = unbekannt).
func scanTarget(code string, kind func(id string) string) string {
	code = strings.TrimSpace(code)
	if code == "" {
		return "/"
	}
	if m := assetQRRe.FindStringSubmatch(code); m != nil {
		return "/a/" + strings.ToLower(m[1])
	}
	if bareUUIDRe.MatchString(code) && kind(code) != "" {
		return "/a/" + strings.ToLower(code)
	}
	return "/inventory/lookup?code=" + urlQueryEscapeCode(code)
}

// ScanWeb: GET /scan?code=
func (h *Handler) ScanWeb(w http.ResponseWriter, r *http.Request) {
	if code := r.URL.Query().Get("code"); qrCodeHash(code) != "" { // QR-Code der Anmeldung am PC (qr_login_phone.go)
		http.Redirect(w, r, qrPhonePath+"?code="+url.QueryEscape(strings.TrimSpace(code)), http.StatusSeeOther)
		return
	}
	target := scanTarget(r.URL.Query().Get("code"), func(id string) string { return h.assetKindOf(r.Context(), id) })
	if strings.HasPrefix(target, "/a/") { // Anlage oder IT-Asset: mit Auswahl Kommentar / Fertigmelden / Neu (scan_widget.go)
		target += "?scan=1"
	} else if t := h.toolingScanTarget(r, r.URL.Query().Get("code")); t != "" {
		target = t
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}
