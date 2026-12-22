package web

import (
	"context"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"pdh/internal/core/users"
)

// pgAdmin-Anmeldung über das PDH (Webserver-Authentifizierung, ohne zweite Anmeldung).
//
// Ist der Schalter „pgAdmin-Anmeldung über das PDH“ an (Vorgabe: aus), setzt der Proxy unter /pgadmin/ für den
// angemeldeten PDH-Administrator die Kopfzeile pgadminSSOHeader mit dem PDH-Benutzernamen. pgAdmin läuft dafür mit
// AUTHENTICATION_SOURCES = ['webserver','internal'] und WEBSERVER_REMOTE_USER = pgadminSSOEnv (scripts/reset-pdh-pgadmin.sh
// --webserver-auth). Sicherheitsgrundlage: Der Proxy löscht jede vom Browser mitgeschickte Kopfzeile dieser Art
// (pgadminStripIdentity, auch bei ausgeschaltetem Schalter), und pgAdmin darf nur auf
// 127.0.0.1 hören – sonst könnte jemand die Kopfzeile selbst setzen. Deshalb schaltet sich die Funktion nur ein, wenn
// PDH_PGADMIN_INTERNAL_URL auf die Loopback-Adresse zeigt und pgAdmin an keiner anderen Adresse dieses Rechners antwortet.
// Kein Kennwort in Adressen oder Verweisen.

const (
	permPgadminSSO    = "system.pgadmin_sso"
	pgadminSSOSetting = "pgadmin.sso_login" // „1“ = an; fehlt oder anderes = aus
	// pgadminSSOHeader: Kopfzeile an pgAdmin; pgadminSSOEnv: derselbe Name, wie ihn pgAdmin (WSGI) als Umgebungsvariable
	// liest (HTTP_ + Großbuchstaben, „-“ wird „_“) – das trägt das Skript als WEBSERVER_REMOTE_USER ein.
	pgadminSSOHeader  = "X-PDH-Remote-User"
	pgadminSSOEnv     = "HTTP_X_PDH_REMOTE_USER"
	pgadminSSOMaxName = 64
)

// pgadminIdentityNames: Kopfzeilen (Schreibweise normalisiert: Großbuchstaben, „-“ wie „_“), mit denen Proxys und Server
// gängig einen Benutzernamen weiterreichen. WSGI macht aus „-“ und „_“ dieselbe Variable – deshalb vergleicht der Proxy
// normalisiert (X_PDH_Remote_User wäre sonst derselbe Name wie X-PDH-Remote-User).
var pgadminIdentityNames = map[string]bool{
	"REMOTE_USER": true, "HTTP_REMOTE_USER": true, "X_REMOTE_USER": true, "X_FORWARDED_USER": true,
	"X_FORWARDED_PREFERRED_USERNAME": true, "X_FORWARDED_EMAIL": true, "X_AUTH_USER": true, "X_AUTHENTICATED_USER": true,
	"X_WEBAUTH_USER": true, "X_USER": true, "X_USERNAME": true, "X_AUTH_REQUEST_USER": true, "X_AUTH_REQUEST_EMAIL": true,
	"X_AUTH_REQUEST_PREFERRED_USERNAME": true, "X_FORWARDED_REMOTE_USER": true,
}

func pgadminNormHeader(k string) string { return strings.ToUpper(strings.ReplaceAll(k, "-", "_")) }

// pgadminStripIdentity entfernt alle Kopfzeilen, die eine Anmeldung vortäuschen könnten.
func pgadminStripIdentity(h http.Header) {
	for k := range h {
		n := pgadminNormHeader(k)
		if pgadminIdentityNames[n] || strings.HasPrefix(n, "X_PDH_") || n == pgadminNormHeader(pgadminSSOHeader) {
			delete(h, k)
		}
	}
}

// pgadminSSOName: der Benutzername für pgAdmin aus dem PDH-Konto. Nur Buchstaben, Ziffern und . _ - @ (ASCII), höchstens
// 64 Zeichen, nicht leer. Bewusst nicht gekürzt: ein gekürzter Name könnte zwei Konten in einem pgAdmin-Konto
// zusammenfallen lassen.
func pgadminSSOName(u *users.User) (string, bool) {
	if u == nil {
		return "", false
	}
	n := u.Username
	if n == "" || len(n) > pgadminSSOMaxName {
		return "", false
	}
	for i := 0; i < len(n); i++ {
		c := n[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '_' || c == '-' || c == '@') {
			return "", false
		}
	}
	return n, true
}

// pgadminLoopbackURL: zeigt die Adresse auf den eigenen Rechner (127.0.0.0/8, ::1, localhost)? Andere Namen gelten nie
// als sicher. Der zweite Wert ist der Port.
func pgadminLoopbackURL(raw string) (loopback bool, port string) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return false, ""
	}
	host := strings.ToLower(u.Hostname())
	port = u.Port()
	if port == "" {
		port = "80"
		if u.Scheme == "https" {
			port = "443"
		}
	}
	if host == "localhost" {
		return true, port
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback(), port
}

// pgadminExposedProbe: antwortet etwas an einer anderen Adresse dieses Rechners auf dem Port von pgAdmin? Liefert die
// erste gefundene Adresse (leer = keine). Nur ein Verbindungsversuch je Adresse, kurz.
func pgadminExposedProbe(port string) string {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return ""
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	found := ""
	for _, a := range addrs {
		ipn, ok := a.(*net.IPNet)
		if !ok || ipn.IP.IsLoopback() || ipn.IP.IsLinkLocalUnicast() {
			continue
		}
		wg.Add(1)
		go func(ip net.IP) {
			defer wg.Done()
			c, err := net.DialTimeout("tcp", net.JoinHostPort(ip.String(), port), 600*time.Millisecond)
			if err != nil {
				return
			}
			_ = c.Close()
			mu.Lock()
			if found == "" || ip.String() < found {
				found = ip.String()
			}
			mu.Unlock()
		}(ipn.IP)
	}
	wg.Wait()
	return found
}

// pgadminSSOBlocker prüft, ob die Anmeldung über das PDH sicher möglich ist. Leerer Rückgabewert = ja; sonst der Grund
// (deutscher Text, wird übersetzt).
func (h *Handler) pgadminSSOBlocker(probe bool) (reason, exposed string) {
	tool := adminTools[1]
	raw := tool.internalURL()
	if raw == "" {
		return "pgAdmin ist nicht eingerichtet (PDH_PGADMIN_INTERNAL_URL fehlt).", ""
	}
	lb, port := pgadminLoopbackURL(raw)
	if !lb {
		return "pgAdmin ist nicht über die Loopback-Adresse (127.0.0.1) angebunden.", ""
	}
	if probe {
		p := pgadminExposedProbe
		if h.pgadminProbeHook != nil {
			p = h.pgadminProbeHook
		}
		if ex := p(port); ex != "" {
			return "pgAdmin antwortet auch an einer anderen Adresse dieses Servers.", ex
		}
	}
	return "", ""
}

// pgadminSSOOn: Schalter an und Anbindung sicher (nur Loopback) – erst dann setzt der Proxy die Kopfzeile.
func (h *Handler) pgadminSSOOn(ctx context.Context) bool {
	if h.getUpdateSetting(ctx, pgadminSSOSetting, "0") != "1" {
		return false
	}
	reason, _ := h.pgadminSSOBlocker(false)
	return reason == ""
}

// toolSessionUser: der angemeldete Benutzer des Werkzeug-Proxys (Tests ersetzen die Sitzungsprüfung).
func (h *Handler) toolSessionUser(r *http.Request) *users.User {
	if h.toolUserHook != nil {
		return h.toolUserHook(r)
	}
	return h.sessionUser(r)
}

// ── Karte in den Server-Einstellungen (Reiter „Cloudflare-Tunnel“, unter den Zusatzdiensten) ──

type pgadminSSOView struct {
	On, CanSwitch      bool
	Blocker, Exposed   string
	Header, Env        string
	Notice, NoticeKind string
	Lang               string
}

// Language: Sprache für renderFragment (bindLang).
func (v *pgadminSSOView) Language() string {
	if v == nil || v.Lang == "" {
		return defaultLang
	}
	return v.Lang
}

// pgadminSSOMay: Server-Einstellungen, Systemverwalter und das Recht überall (der Schalter öffnet eine Verwaltungsoberfläche
// für die Datenbank).
func (h *Handler) pgadminSSOMay(r *http.Request) bool {
	return coreOpen(r) && h.canServerConfig(r) && h.osEverywhere(r, permPgadminSSO)
}

func (h *Handler) pgadminSSOViewFor(r *http.Request) *pgadminSSOView {
	v := &pgadminSSOView{Header: pgadminSSOHeader, Env: pgadminSSOEnv, Lang: h.requestLang(r)}
	v.On = h.getUpdateSetting(r.Context(), pgadminSSOSetting, "0") == "1"
	v.Blocker, v.Exposed = h.pgadminSSOBlocker(true)
	v.CanSwitch = v.Blocker == ""
	return v
}

func (h *Handler) pgadminSSORender(w http.ResponseWriter, r *http.Request, notice, kind string) {
	v := h.pgadminSSOViewFor(r)
	v.Notice, v.NoticeKind = notice, kind
	h.renderFragment(w, "pgadmin-sso-card", v)
}

// PgadminSSOCardWeb: GET /admin/server-config/pgadmin-sso/card
func (h *Handler) PgadminSSOCardWeb(w http.ResponseWriter, r *http.Request) {
	if !h.pgadminSSOMay(r) {
		w.WriteHeader(http.StatusOK) // ohne das Recht gibt es die Karte nicht
		return
	}
	h.pgadminSSORender(w, r, "", "")
}

// PgadminSSOSaveWeb: POST /admin/server-config/pgadmin-sso (on=1|leer). Ausschalten geht immer; Einschalten nur bei sicherer
// Anbindung. Beides steht im Server-Protokoll (Bereich sicherheit).
func (h *Handler) PgadminSSOSaveWeb(w http.ResponseWriter, r *http.Request) {
	if h.refuseForeignSite(w, r) {
		return
	}
	if !h.pgadminSSOMay(r) {
		http.Error(w, tr(h.requestLang(r), "Keine Berechtigung"), http.StatusForbidden)
		return
	}
	lang := h.requestLang(r)
	_ = r.ParseForm()
	want := r.FormValue("on") == "1"
	u := getUser(r)
	if want {
		if reason, _ := h.pgadminSSOBlocker(true); reason != "" {
			componentLog("sicherheit").Warn().Str("user", u.ID).Str("grund", reason).Msg("pgadmin-anmeldung über das pdh: einschalten abgelehnt")
			h.pgadminSSORender(w, r, tr(lang, reason), "error")
			return
		}
	}
	val, msg := "0", tr(lang, "Die Anmeldung an pgAdmin über das PDH ist aus.")
	if want {
		val, msg = "1", tr(lang, "Die Anmeldung an pgAdmin über das PDH ist an.")
	}
	if err := h.setUpdateSetting(r.Context(), pgadminSSOSetting, val); err != nil {
		componentLog("sicherheit").Error().Err(err).Msg("pgadmin-anmeldung über das pdh: speichern")
		h.pgadminSSORender(w, r, tr(lang, "Einstellung konnte nicht gespeichert werden."), "error")
		return
	}
	componentLog("sicherheit").Warn().Str("user", u.ID).Bool("an", want).Msg("pgadmin-anmeldung über das pdh geändert")
	h.pgadminSSORender(w, r, msg, "ok")
}
