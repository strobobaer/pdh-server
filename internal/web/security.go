package web

// Sicherheitspaket 4: allgemeine Schutzschicht und die Seite „Security“ (Verwaltung › Server, Recht
// system.security, nur überall). Eine Middleware (SecurityMiddleware) setzt die Sicherheits-Kopfzeilen,
// prüft schreibende Anfragen aus dem Browser gegen fremde Seiten (CSRF, gemeinsame Funktion in csrf.go)
// und begrenzt die Größe von JSON- und Formularanfragen; CORSMiddleware ersetzt das alte „Access-Control-
// Allow-Origin: *“. Alle Schalter liegen in app_settings (security.*) und werden 10 s zwischengespeichert.

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Schlüssel in app_settings.
const (
	keySecCSRF    = "security.csrf"          // "on" (Vorgabe) | "off" (Notbremse)
	keySecCSP     = "security.csp_mode"      // "frame" (Vorgabe) | "report" | "enforce" | "off"
	keySecUploads = "security.uploads_mode"  // "report" (Vorgabe) | "enforce" | "off" – Dateien unter /uploads (uploads_guard.go)
	keySecScript  = "security.csp_script_mode" // "report" (Vorgabe) | "report-all" | "off" – strenge Skript-Regel mit Nonce, nur melden (csp_nonce.go)
	keySecFrame   = "security.frame_origins" // weitere Herkünfte, die das PDH einbetten dürfen
	keySecCORS    = "security.cors_origins"  // Herkünfte mit CORS-Zugriff auf die Schnittstellen
	keySecHosts   = "security.trusted_hosts" // weitere Rechnernamen für die Herkunftsprüfung (CSRF)
	keySecHSTS    = "security.hsts"          // "on" (Vorgabe) | "off"
	keySecHealth  = "security.health"        // "intern" (Vorgabe) | "alle"
	keySecBodyMB  = "security.max_body_mb"   // Größengrenze JSON/Formular, Vorgabe 5, 0 = aus
	keyBoardPick  = "security.board_pick_without_card"
	keyBoardPub   = "security.board_public"
	keyBoardOuter = "security.board_public_outside"

	secDefaultBodyMB = 5
	secCacheTTL      = 10 * time.Second
	secMaxBodyMB     = 1024
	secRetryAfter    = 2 * time.Second
)

// secConfig: die Schalter einer Momentaufnahme. Fehlt ein Wert oder ist er unlesbar, gilt die sichere Vorgabe.
type secConfig struct {
	CSRF         bool
	CSP          string // off | report | frame | enforce (frame: Einbetten durchsetzen, sonst melden – Vorgabe)
	Uploads      string // off | report | enforce (Dateien unter /uploads)
	CSPScript    string // off | report | report-all (strenge Skript-Regel, nie durchgesetzt)
	Frame        []string
	CORS         []string
	Hosts        []string
	HSTS         bool
	HealthAll    bool
	BodyMB       int
	BoardPick    string // "" (nicht festgelegt) | 1 | 0 – vom Leitstand (Paket 2) mit appsettings.GetInt gelesen
	BoardPublic  string
	BoardOutside string
}

func defaultSecConfig() *secConfig {
	return &secConfig{CSRF: true, CSP: "frame", Uploads: "report", CSPScript: cspScriptReport, BodyMB: secDefaultBodyMB}
}

// secFallbackConfig: Stand, solange die Einstellungen noch nie gelesen werden konnten (Datenbank beim Start nicht
// erreichbar): die Dateien unter /uploads nicht lockern. Ohne Datenbank lässt sich ohnehin nichts prüfen (503);
// war „Durchsetzen“ gespeichert, gilt es weiter.
func secFallbackConfig() *secConfig {
	c := defaultSecConfig()
	c.Uploads = "enforce"
	return c
}

// secState: Zwischenspeicher und Zähler im Handler.
type secState struct {
	mu          sync.Mutex
	cfg         *secConfig
	at          time.Time
	loading     bool         // eine Abfrage läuft schon (andere Anfragen bedienen sich aus dem Zwischenspeicher)
	csrfBlocked atomic.Int64 // seit dem Start abgewiesene Anfragen
	corsDenied  atomic.Int64 // Herkünfte ohne Eintrag, die CORS wollten
	cspMu       sync.Mutex
	cspSeen     map[string]cspRate
	cspGlobal   cspRate           // alle Absender zusammen
	cspBuf      map[[2]string]int // gesammelte Meldungen, gebündelt alle 60 s geschrieben
	cspFlushAt  time.Time
	cspFlushing bool
}

// secCfg: die gültigen Schalter (höchstens 10 s alt). Ohne Datenbank (Tests) und bei einem Lesefehler gelten die
// Vorgaben bzw. der letzte gelesene Stand.
func (h *Handler) secCfg() *secConfig {
	s := &h.sec
	s.mu.Lock()
	if s.cfg != nil && (time.Since(s.at) < secCacheTTL || s.loading) {
		c := s.cfg
		s.mu.Unlock()
		return c
	}
	if h.db == nil {
		if s.cfg == nil {
			s.cfg = defaultSecConfig()
		}
		s.at = time.Now()
		c := s.cfg
		s.mu.Unlock()
		return c
	}
	s.loading = true
	s.mu.Unlock()

	// Die Abfrage läuft ohne Sperre: andere Anfragen warten nicht auf die Datenbank. loading wird in jedem Fall
	// (auch bei einer Panik) wieder zurückgesetzt.
	var vals map[string]string
	var err error
	func() {
		defer func() {
			if rec := recover(); rec != nil {
				err = fmt.Errorf("sicherheitseinstellungen lesen: %v", rec)
			}
		}()
		vals, err = h.readSecSettings()
	}()

	s.mu.Lock()
	defer s.mu.Unlock()
	s.loading = false
	if err != nil {
		if s.cfg == nil {
			s.cfg = secFallbackConfig()
		}
		s.at = time.Now().Add(secCacheTTL - secRetryAfter) // bald noch einmal versuchen
		return s.cfg
	}
	s.cfg, s.at = parseSecConfig(vals), time.Now()
	return s.cfg
}

func (h *Handler) readSecSettings() (map[string]string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	rows, err := h.db.Query(ctx, `SELECT key, value FROM app_settings WHERE key LIKE 'security.%'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	vals := map[string]string{}
	for rows.Next() {
		var k, v string
		if rows.Scan(&k, &v) == nil {
			vals[k] = v
		}
	}
	return vals, rows.Err()
}

// secForget: nach dem Speichern neu lesen.
func (h *Handler) secForget() {
	h.sec.mu.Lock()
	h.sec.cfg = nil
	h.sec.mu.Unlock()
}

func parseSecConfig(v map[string]string) *secConfig {
	c := defaultSecConfig()
	c.CSRF = v[keySecCSRF] != "off"
	switch v[keySecCSP] {
	case "off", "enforce", "report":
		c.CSP = v[keySecCSP]
	}
	switch v[keySecUploads] {
	case "off", "enforce", "report":
		c.Uploads = v[keySecUploads]
	}
	switch v[keySecScript] {
	case cspScriptOff, cspScriptReport, cspScriptReportAll:
		c.CSPScript = v[keySecScript]
	}
	c.Frame = splitOrigins(v[keySecFrame])
	c.CORS = splitOrigins(v[keySecCORS])
	c.Hosts = splitHosts(v[keySecHosts])
	c.HSTS = v[keySecHSTS] == "on"
	c.HealthAll = v[keySecHealth] == "alle"
	if n, err := strconv.Atoi(strings.TrimSpace(v[keySecBodyMB])); err == nil && n >= 0 && n <= secMaxBodyMB {
		c.BodyMB = n
	}
	c.BoardPick, c.BoardPublic, c.BoardOutside = secTriState(v[keyBoardPick]), secTriState(v[keyBoardPub]), secTriState(v[keyBoardOuter])
	return c
}

// secTriState: "1" | "0" (so liest sie der Leitstand mit appsettings.GetInt), alles andere = nicht festgelegt
// (kein Eintrag; der Leitstand nimmt dann die Vorgabe des PDH).
func secTriState(s string) string {
	if s == "1" || s == "0" {
		return s
	}
	return ""
}

// ── Listen ──────────────────────────────────────────────────────────────────

func secSplitList(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return r == '\n' || r == '\r' || r == ',' || r == ';' || r == ' ' || r == '\t' })
}

// cleanOrigin: „https://host[:port]“ – nur http und https, ohne Pfad, Abfrage und Zugangsdaten. "" = ungültig.
func cleanOrigin(s string) string {
	u, err := url.Parse(strings.TrimSpace(s))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil ||
		(u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" || strings.ContainsAny(u.Host, " *;'\"") {
		return ""
	}
	return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host)
}

func splitOrigins(s string) []string {
	var out []string
	seen := map[string]bool{}
	for _, e := range secSplitList(s) {
		if o := cleanOrigin(e); o != "" && !seen[o] {
			seen[o] = true
			out = append(out, o)
		}
	}
	return out
}

// cleanHost: Rechnername mit optionalem Port. "" = ungültig.
func cleanHost(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" || len(s) > 253 || strings.ContainsAny(s, " /\\?#@*;'\"") {
		return ""
	}
	if _, _, err := net.SplitHostPort(s); err != nil && strings.Count(s, ":") > 0 && !strings.HasPrefix(s, "[") {
		return ""
	}
	return s
}

func splitHosts(s string) []string {
	var out []string
	seen := map[string]bool{}
	for _, e := range secSplitList(s) {
		if h := cleanHost(e); h != "" && !seen[h] {
			seen[h] = true
			out = append(out, h)
		}
	}
	return out
}

// ── Vertrauenswürdige Herkunft ──────────────────────────────────────────────

// privateRemote: kommt die Anfrage von diesem Rechner oder aus dem eigenen Netz (Proxy)? Nur dann gilt
// X-Forwarded-* – von außen können Absender diese Kopfzeilen beliebig setzen.
func privateRemote(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	a, err := netip.ParseAddr(strings.Trim(host, "[]"))
	if err != nil {
		return false
	}
	a = a.Unmap()
	return a.IsLoopback() || a.IsPrivate() || a.IsLinkLocalUnicast() || isTailnetAddr(a)
}

// requestHTTPS: ist die Verbindung der Person https? Direkt (TLS) oder über den eigenen Proxy (X-Forwarded-Proto).
func requestHTTPS(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	if privateRemote(r) {
		p, _, _ := strings.Cut(r.Header.Get("X-Forwarded-Proto"), ",")
		return strings.EqualFold(strings.TrimSpace(p), "https")
	}
	return false
}

// ownOrigins: die Herkünfte, von denen das PDH selbst eingebettet werden darf (frame-ancestors):
// diese Seite, die öffentliche Adresse, Nextcloud und die eingetragenen weiteren.
func (h *Handler) ownOrigins(c *secConfig) []string {
	seen := map[string]bool{"'self'": true}
	out := []string{"'self'"}
	add := func(o string) {
		if o = cleanOrigin(o); o != "" && !seen[o] {
			seen[o] = true
			out = append(out, o)
		}
	}
	add(h.mailConfig().PublicURL)
	add(os.Getenv("PDH_NEXTCLOUD_BASEURL"))
	for _, o := range c.Frame {
		add(o)
	}
	return out
}

// ── Kopfzeilen ──────────────────────────────────────────────────────────────

// Kamera, Mikrofon und Standort bleiben für die eigene Seite erlaubt (Terminal, App, Scanner); Zahlung nie.
const secPermissionsPolicy = "camera=(self), microphone=(self), geolocation=(self), payment=(), usb=(self), serial=(self), hid=(self)"

// secHeaders setzt die Vorgaben vor dem Handler; eine Seite, die eine Kopfzeile selbst setzt (z. B. ihre eigene
// Content-Security-Policy), überschreibt sie mit Header().Set.
func (h *Handler) secHeaders(w http.ResponseWriter, r *http.Request, c *secConfig) {
	hd := w.Header()
	hd.Set("X-Content-Type-Options", "nosniff")
	hd.Set("Referrer-Policy", "same-origin")
	hd.Set("Permissions-Policy", secPermissionsPolicy)
	if c.HSTS && requestHTTPS(r) {
		hd.Set("Strict-Transport-Security", "max-age=15552000") // 180 Tage, ohne Unterdomänen
	}
	// Vorgabe „frame“ (seit 0.82.278): Das Einbetten wird durchgesetzt (frame-ancestors, dazu X-Frame-Options als
	// Rückfall für alte Browser), alle anderen Grundregeln werden nur gemeldet. „Nur melden“ erzwingt nichts
	// (auch kein frame-ancestors), „Durchsetzen“ sperrt alles, „Aus“ setzt nichts.
	switch c.CSP {
	case "off":
	case "enforce":
		hd.Set("Content-Security-Policy", secBasePolicy(h.ownOrigins(c))+"; report-uri "+secReportPath)
		h.secFrameFallback(hd, r, c)
	case "report":
		hd.Set("Content-Security-Policy-Report-Only", secBasePolicy(h.ownOrigins(c))+"; report-uri "+secReportPath)
	default:
		anc := h.ownOrigins(c)
		hd.Set("Content-Security-Policy", "frame-ancestors "+strings.Join(anc, " "))
		hd.Set("Content-Security-Policy-Report-Only", secBasePolicy(anc)+"; report-uri "+secReportPath)
		h.secFrameFallback(hd, r, c)
	}
}

// secFrameFallback: X-Frame-Options für Browser ohne frame-ancestors – nur wenn niemand Fremdes einbetten
// darf (sonst sperrte die Kopfzeile genau den erlaubten Einbetter; neue Browser nehmen frame-ancestors).
func (h *Handler) secFrameFallback(hd http.Header, r *http.Request, c *secConfig) {
	scheme := "http"
	if requestHTTPS(r) {
		scheme = "https"
	}
	own := scheme + "://" + strings.ToLower(r.Host)
	for _, o := range h.ownOrigins(c) {
		if o != "'self'" && !strings.EqualFold(o, own) {
			return
		}
	}
	hd.Set("X-Frame-Options", "SAMEORIGIN")
}

const secReportPath = "/security/csp-report"

// secBasePolicy: die Grundregeln. object-src bleibt 'self' (nicht 'none'), weil die PDF-Vorschau des Browsers
// sonst gesperrt würde; keine script-src-Regel – die Seiten tragen eigene Skripte. Die strenge Skript-Regel mit Nonce
// kommt getrennt und nur als Report-Only (csp_nonce.go).
func secBasePolicy(anc []string) string {
	return "object-src 'self'; base-uri 'self'; frame-ancestors " + strings.Join(anc, " ")
}

// ── Größengrenze ────────────────────────────────────────────────────────────

// secBodyExempt: Wege mit großen Nachrichten ohne Dateiformular (Fotos als Text, Firmware, Chat, Datenabgleich).
var secBodyExempt = []string{"/terminal/", "/api/terminal/", "/api/app/", appWebPrefix, "/datanet/", "/esppdh/", "/chat/", "/mcp", "/uploads/", "/api/v1/attachments", "/n8n", "/pgadmin", "/grafana", "/code"}

func secLimitBody(w http.ResponseWriter, r *http.Request, mb int) {
	if mb <= 0 || r.Body == nil || r.Body == http.NoBody {
		return
	}
	ct := strings.ToLower(r.Header.Get("Content-Type"))
	if !(strings.HasPrefix(ct, "application/json") || strings.HasPrefix(ct, "application/x-www-form-urlencoded") ||
		strings.HasPrefix(ct, "text/plain") || ct == "") {
		return // Dateien (multipart) und Rohdaten haben ihre eigenen Grenzen
	}
	for _, p := range secBodyExempt {
		if strings.HasPrefix(r.URL.Path, p) {
			return
		}
	}
	r.Body = http.MaxBytesReader(w, r.Body, int64(mb)<<20)
}

// ── Middleware ──────────────────────────────────────────────────────────────

// SecurityMiddleware: Kopfzeilen für alle Antworten, bei schreibenden Anfragen Herkunftsprüfung und Größengrenze.
func (h *Handler) SecurityMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c := h.secCfg()
		h.secHeaders(w, r, c)
		if c.CSPScript != cspScriptOff && cspNonceWanted(r) { // strenge Skript-Regel nur melden (csp_nonce.go)
			if n := newCSPNonce(); n != "" {
				nw := &nonceWriter{ResponseWriter: w, mode: c.CSPScript, nonce: n}
				defer nw.finish()
				w = nw
			}
		}
		if writingMethod(r.Method) {
			if c.CSRF && csrfRefused(r, h.mailConfig().PublicURL, c.Hosts) {
				h.sec.csrfBlocked.Add(1)
				componentLog("sicherheit").Warn().Str("pfad", r.URL.Path).Str("methode", r.Method).
					Str("sec_fetch_site", r.Header.Get("Sec-Fetch-Site")).Str("origin", clipLog(r.Header.Get("Origin"))).
					Msg("anfrage von fremder seite abgewiesen")
				http.Error(w, tr(h.requestLang(r), "Anfrage von fremder Seite abgewiesen"), http.StatusForbidden)
				return
			}
			secLimitBody(w, r, c.BodyMB)
		}
		next.ServeHTTP(w, r)
	})
}

func clipLog(s string) string {
	if len(s) > 120 {
		return s[:120]
	}
	return s
}

// appCORSPath: die App-Schnittstelle (Zugangsschlüssel statt Cookie) darf von jeder Herkunft gelesen werden.
func appCORSPath(p string) bool { return p == "/api/app" || strings.HasPrefix(p, "/api/app/") }

// CORSMiddleware: CORS nur für /api/app und eingetragene Herkünfte, sonst keine CORS-Kopfzeilen. Nie mit
// Zugangsdaten (kein Allow-Credentials): Cookies fremder Seiten gelten hier nicht.
func (h *Handler) CORSMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if origin == "" {
			next.ServeHTTP(w, r)
			return
		}
		hd := w.Header()
		hd.Add("Vary", "Origin")
		allowed := ""
		switch {
		case appCORSPath(r.URL.Path):
			allowed = "*"
		default:
			if o := cleanOrigin(origin); o != "" && strings.EqualFold(o, origin) {
				for _, e := range h.secCfg().CORS {
					if e == o {
						allowed = o
						break
					}
				}
			}
		}
		if allowed == "" {
			if !sameOriginRequest(r, h.mailConfig().PublicURL) {
				h.sec.corsDenied.Add(1)
			}
			next.ServeHTTP(w, r)
			return
		}
		hd.Set("Access-Control-Allow-Origin", allowed)
		if r.Method == http.MethodOptions && r.Header.Get("Access-Control-Request-Method") != "" {
			hd.Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
			hd.Set("Access-Control-Allow-Headers", "Content-Type, Authorization, X-PDH-Once, X-Request-Id")
			hd.Set("Access-Control-Max-Age", "600")
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// ── /health ─────────────────────────────────────────────────────────────────

// HealthDetailAllowed: Version, Modus und Stand der Migrationen nur im eigenen Netz (und für pdh-ha, den
// Update-Agenten und den Zeugen, die alle von dort fragen); von außen und über Cloudflare nur „ok“.
func (h *Handler) HealthDetailAllowed(r *http.Request) bool {
	if h.secCfg().HealthAll {
		return true
	}
	a, via := originAddr(r)
	if !a.IsValid() || via == viaCloudflare || via == viaWarp || via == viaForeign || via == viaUnknown {
		return false
	}
	a = normAddr(a)
	return a.IsLoopback() || a.IsPrivate() || a.IsLinkLocalUnicast() || isTailnetAddr(a)
}
