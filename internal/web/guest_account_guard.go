package web

import (
	"net/http"
	"strings"
)

// Das Konto „Gast“ (pdhGuestUserID, Migration 272) ist nur Verfasser der Meldungen über Direktlinks.
// Wie der Systembenutzer ist es nicht bearbeitbar, nicht löschbar, nicht aktivierbar und bekommt
// kein Kennwort – in der Benutzerverwaltung (Web) und in der Schnittstelle (/api/…). Die Prüfung
// steht als Middleware vor allen Routen; sie sieht nur den Pfad (Kennungen sind schon kanonisch,
// NonCanonicalUUIDPathMiddleware läuft davor) und lässt Lesen zu.
func GuestAccountGuardMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions &&
			pathNamesGuestAccount(r.URL.Path) {
			http.Error(w, "Dieses Konto ist geschützt und lässt sich nicht ändern.", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// pathNamesGuestAccount: nennt der Pfad die Kennung des Gast-Kontos hinter users/user/people?
func pathNamesGuestAccount(p string) bool {
	segs := strings.Split(strings.ToLower(p), "/")
	for i, s := range segs {
		if s == pdhGuestUserID && i > 0 {
			switch segs[i-1] {
			case "users", "user", "people", "persons", "person", "accounts", "account", "benutzer", "personen", "konten", "staff", "employees":
				return true
			}
		}
	}
	return false
}
