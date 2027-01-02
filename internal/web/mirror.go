package web

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"pdh/internal/core/users"
	"pdh/internal/hostnet"
	"pdh/internal/mirror"
	"pdh/internal/schoner"
	"pdh/pkg/database"
	"pdh/pkg/response"
)

// Schreibsperre im Spiegelmodus (PDH auf dem PostgreSQL-Hot-Standby).
// Eingehängt im Wurzel-Router (main.go) vor ChangeTrackingMiddleware, damit
// auch /api/v1 und die Löschvormerkung gesperrt sind.

const mirrorReadOnlyMsg = "Dieser Server ist der Spiegel – nur lesen. Änderungen bitte am aktiven Server."

// errMirrorNotCreated: etwas, das beim ersten Aufruf angelegt wird (Schlüssel,
// Zertifizierungsstelle), fehlt noch – im Spiegel wird nichts angelegt.
var errMirrorNotCreated = errors.New("Im Spiegel nicht verfügbar – wird beim ersten Aufruf am aktiven Server angelegt")

// mirrorAllowedWrite: Schreibanfragen, die der Spiegel trotzdem annimmt –
// Anmelden/Abmelden (auch über die Schnittstelle), Sprache (nur Cookie) und
// Ausfallschutz-Befehle (pdh-ha-Socket) und das Einrichten der ESPHome-Umgebung
// sowie „Jetzt prüfen“ und „Zurück zur vorigen Version“ bei ESPHome (jeder Server pflegt seine
// Umgebung selbst; sie schreiben nichts in die Datenbank) und die Karte „Dieser Server“ der Seite
// „Netzwerk“ (eigene Adresse fest einstellen oder bearbeiten, DNS ändern, bestätigen – nur dieser Server) und „Jetzt
// prüfen“ bei cloudflared (fragt nur GitHub; Aktualisieren, Zurück und Neustart bleiben gesperrt) und
// „Jetzt prüfen“ der Zusatzdienste (fragt nur die Registries; jeder Server meldet seine eigenen Dienste). Nicht
// dabei: Passwort vergessen, zurücksetzen und Pflichtwechsel (/login/forgot,
// /login/reset, /login/change) – sie schreiben und bekommen die Sperrmeldung
// statt einer falschen Bestätigung.
func mirrorAllowedWrite(path string) bool {
	switch path {
	case "/login", "/login/rfid", "/login/2fa", "/login/passkey", "/login/passkey/start", "/logout", "/lang", "/api/v1/users/login", "/admin/server-config/esppdh/install",
		"/admin/server-config/esppdh/check", "/admin/server-config/esppdh/rollback", "/admin/server-config/cloudflared/check",
		// Zwischenspeicher: jeder Server hat seinen eigenen Valkey – installieren, prüfen, leeren und entfernen schreiben nichts
		// in die Datenbank (ein- und ausschalten, „cache/mode“, bleibt dem aktiven Server vorbehalten)
		"/admin/server-config/cache/install", "/admin/server-config/cache/test", "/admin/server-config/cache/flush", "/admin/server-config/cache/remove",
		"/admin/auslastung/zwischenspeicher",  // Valkey dieses Servers einstellen: macht nur der Update-Agent
		"/admin/server-config/services/check", // „Jetzt prüfen“ der Zusatzdienste: fragt nur Registries, schreibt nichts in die Datenbank
		"/admin/network/server/fix", "/admin/network/server/dns", "/admin/network/server/edit", "/admin/network/server/confirm",
		"/admin/server-config/ssh/disable",      // SSH-Zugang beenden: entfernt nur bei Cloudflare, schreibt am Spiegel nichts
		"/mcp",                                  // KI-Zugang: nur lesende Werkzeuge (mcp.go), am Spiegel ohne „zuletzt genutzt“
		"/schoner/start", "/schoner/entsperren", // Bildschirmschoner: wie Abmelden bzw. Anmelden (screensaver.go)
		"/screensaver/v1/login", // Bildschirmschoner-PC mit Geräteidentität (Pipinet): wie /schoner/pc/anmelden
		"/schoner/pc/anmelden":  // Bildschirmschoner-PC: Ausweis holen, am Spiegel ohne „zuletzt gesehen“ (screensaver_pc_api.go)
		return true
	}
	return strings.HasPrefix(path, "/admin/server-config/ha/") || mirrorTIACheckRe.MatchString(path) ||
		strings.HasPrefix(path, "/api/directory/") // antwortet selbst mit 503 (directory_api.go) und erst nach den Prüfungen
}

// mirrorTIACheckRe: „Prüfen“ der Seite TIA-Baustein liest nur (Herunterladen
// kann Zuordnungen anlegen und bleibt gesperrt).
var mirrorTIACheckRe = regexp.MustCompile(`^/import/connections/[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}/tia/check$`)

// MirrorMiddleware: Spiegel aus → durchreichen. Spiegel an → Schreibanfragen
// abweisen; Anfragen, die beim Lesen doch schreiben (SQLSTATE 25006, Marke vom
// Tracer), bekommen statt 5xx die Sperrmeldung.
func (h *Handler) MirrorMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !h.Mirror().On {
			next.ServeHTTP(w, r)
			return
		}
		ctx, mark := database.ReadOnlyMark(r.Context())
		r = r.WithContext(ctx)
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
		default:
			if !mirrorAllowedWrite(r.URL.Path) {
				h.mirrorRefuse(w, r)
				return
			}
		}
		next.ServeHTTP(&mirrorWriter{ResponseWriter: w, h: h, r: r, mark: mark}, r)
	})
}

// mirrorRefuse: 409 mit Sperrmeldung – htmx als Text (base.gohtml zeigt ihn in
// der Statusleiste), Schnittstelle als JSON, sonst als kleine Seite.
func (h *Handler) mirrorRefuse(w http.ResponseWriter, r *http.Request) {
	w.Header().Del("Content-Length")
	w.Header().Set("X-PDH-Spiegel", "1")
	switch {
	case r.Header.Get("HX-Request") == "true":
		w.Header().Set("HX-Reswap", "none")
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusConflict)
		io.WriteString(w, mirrorReadOnlyMsg)
	case strings.HasPrefix(r.URL.Path, "/api/app/v1"):
		appJSONErr(w, http.StatusConflict, "app_read_only", mirrorReadOnlyMsg)
	case strings.HasPrefix(r.URL.Path, "/schoner/pc/"), strings.HasPrefix(r.URL.Path, "/screensaver/v1/"), r.URL.Path == schoner.PathIDRenew:
		// Vertrag des Windows-Programms: 409 hieße dort „Verteilcode aufgebraucht“
		saverPCFail(w, http.StatusServiceUnavailable, "spiegel", msgPCMirror)
	case strings.HasPrefix(r.URL.Path, "/api/"):
		response.Error(w, http.StatusConflict, mirrorReadOnlyMsg)
	default:
		link := ""
		if h.mirrorActiveURL != nil {
			if u := h.mirrorActiveURL(r); u != "" {
				link = fmt.Sprintf(`<a href="%s">Zum aktiven Server</a> · `, esc(u))
			}
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusConflict)
		fmt.Fprintf(w, `<!doctype html><meta charset="utf-8"><title>Spiegel – nur lesen</title><body style="font-family:sans-serif;padding:40px"><h2>Spiegel – nur lesen</h2><p>%s</p><p>%s<a href="javascript:history.back()">Zurück</a></p>`, esc(mirrorReadOnlyMsg), link)
	}
}

// mirrorWriter entscheidet beim ersten Status: ≥ 500 bei gesetzter Marke →
// Antwort des Handlers verwerfen, Sperrmeldung senden. Sonst wird ungepuffert
// durchgereicht – Ereignisströme (SSE), Downloads und WebSockets (Hijack)
// laufen unverändert.
type mirrorWriter struct {
	http.ResponseWriter
	h       *Handler
	r       *http.Request
	mark    *atomic.Bool
	wrote   bool
	refused bool
}

func (m *mirrorWriter) WriteHeader(code int) {
	if m.refused {
		return
	}
	if m.wrote || code < 200 {
		m.ResponseWriter.WriteHeader(code)
		return
	}
	m.wrote = true
	if code >= 500 && m.mark.Load() {
		m.refused = true
		hd := m.Header()
		for k := range hd {
			if strings.HasPrefix(strings.ToLower(k), "hx-") {
				hd.Del(k)
			}
		}
		// Kopfzeilen der verworfenen Antwort passen nicht zur Sperrmeldung
		for _, k := range []string{"Content-Disposition", "Content-Encoding", "ETag", "Last-Modified"} {
			hd.Del(k)
		}
		hd.Set("Cache-Control", "no-store")
		m.h.mirrorRefuse(m.ResponseWriter, m.r)
		return
	}
	m.ResponseWriter.WriteHeader(code)
}

func (m *mirrorWriter) Write(b []byte) (int, error) {
	if !m.wrote {
		m.WriteHeader(http.StatusOK)
	}
	if m.refused {
		return len(b), nil
	}
	return m.ResponseWriter.Write(b)
}

func (m *mirrorWriter) Flush() {
	if m.refused {
		return
	}
	m.wrote = true // Flush sendet sonst implizit 200 an der Prüfung vorbei
	if f, ok := m.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (m *mirrorWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	if hj, ok := m.ResponseWriter.(http.Hijacker); ok {
		m.wrote = true
		return hj.Hijack()
	}
	return nil, nil, errors.New("hijack nicht unterstützt")
}

func (m *mirrorWriter) Unwrap() http.ResponseWriter { return m.ResponseWriter }

// ── Anmeldung am Spiegel (Regel C) und eingeschränkter Modus ─

// msgMirrorLogin: Hinweis auf der Anmeldeseite des Spiegels (login.gohtml, gleicher Wortlaut). Er
// nennt beide Gründe, weil richtige und falsche Zugangsdaten hier dieselbe Antwort bekommen.
const msgMirrorLogin = "Am Spiegel melden sich nur Administratoren an. Anmeldedaten ungültig oder bitte den aktiven Server nutzen"

const (
	mirrorLoginURL      = "/login?spiegel=1"
	mirrorRestrictedURL = "/admin/server-config?tab=dr"
	mirrorPeerTTL       = 5 * time.Second
	mirrorPeerGrace     = 30 * time.Second // Abruffehler: letzter Erfolg gilt so lange weiter
	mirrorPeerTimeout   = 2 * time.Second  // hängender Socket darf Anfragen nicht aufhalten
	mirrorLagTTL        = 2 * time.Second
	mirrorLagTimeout    = time.Second
)

// mirrorPeer: was pdh-ha über den aktiven Server weiß.
type mirrorPeer struct {
	Known      bool   // Status von pdh-ha gelesen
	ActiveSeen bool   // aktiver Server gerade erreichbar
	ActiveAddr string // Host des aktiven Servers, ohne Port
}

// mirrorLoginAllowed – Regel C: Admins immer; alle anderen nur, wenn sicher
// feststeht, dass der aktive Server weg ist.
func mirrorLoginAllowed(admin bool, p mirrorPeer) bool {
	return admin || (p.Known && !p.ActiveSeen)
}

// mirrorRestrictedAllowed: Pfade im eingeschränkten Modus (Schema älter als
// das Programm) – nur Ausfallschutz, Anmeldung, Sprache, Handbuch, Impressum.
func mirrorRestrictedAllowed(path string) bool {
	switch path {
	case "/admin/server-config", "/login", "/logout", "/lang", "/help", imprintURL, imprintTextURL:
		return true
	}
	for _, pre := range []string{"/admin/server-config/", "/login/", "/static/", "/help/"} {
		if strings.HasPrefix(path, pre) {
			return true
		}
	}
	return false
}

// mirrorCache: Wert mit Lebensdauer. Genau ein Abruf gleichzeitig, ohne
// gehaltene Sperre; die anderen bekommen den letzten Wert (nur ganz ohne Wert
// warten sie). Fehlschlag: letzter Erfolg gilt noch grace lang, dann Nullwert.
type mirrorCache[T any] struct {
	mu   sync.Mutex
	val  T
	at   time.Time     // letzter Abruf
	okAt time.Time     // letzter erfolgreicher Abruf
	wait chan struct{} // laufender Abruf, nil = keiner
}

func (c *mirrorCache[T]) get(ttl, grace time.Duration, fetch func() (T, bool)) (out T) {
	c.mu.Lock()
	if !c.at.IsZero() && time.Since(c.at) < ttl {
		defer c.mu.Unlock()
		return c.val
	}
	if w := c.wait; w != nil {
		if !c.at.IsZero() {
			defer c.mu.Unlock()
			return c.val
		}
		c.mu.Unlock()
		<-w
		c.mu.Lock()
		defer c.mu.Unlock()
		return c.val
	}
	w := make(chan struct{})
	c.wait = w
	c.mu.Unlock()
	var v T
	ok := false
	defer func() { // auch bei panic: Wartende freigeben
		c.mu.Lock()
		now := time.Now()
		if ok {
			c.val, c.okAt = v, now
		} else if c.okAt.IsZero() || now.Sub(c.okAt) >= grace {
			var zero T
			c.val = zero
		}
		c.at, c.wait = now, nil
		close(w)
		out = c.val
		c.mu.Unlock()
	}()
	v, ok = fetch()
	return v
}

// mirrorPeerState: Lage des aktiven Servers, 5 s zwischengespeichert.
// pdh-ha fehlt oder ist nicht eingerichtet → Known=false; antwortet es nicht,
// gilt der letzte Stand noch 30 s.
func (h *Handler) mirrorPeerState(ctx context.Context) mirrorPeer {
	return h.mirrorPeerC.get(mirrorPeerTTL, mirrorPeerGrace, func() (mirrorPeer, bool) {
		fetch := h.mirrorPeerFetch
		if fetch == nil {
			fetch = h.haStatusFetch
		}
		// abgebrochene Anfrage soll nicht „unbekannt“ für alle zwischenspeichern
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), mirrorPeerTimeout)
		defer cancel()
		st, err := fetch(ctx)
		if err != nil {
			return mirrorPeer{}, false
		}
		if !st.Configured {
			return mirrorPeer{}, true
		}
		return mirrorPeerFrom(st), true
	})
}

func (h *Handler) haStatusFetch(ctx context.Context) (haStatus, error) {
	var st haStatus
	err := h.haDo(ctx, http.MethodGet, "/v1/status", nil, &st)
	return st, err
}

// mirrorPeerFrom: aktiver Partner (kein Zeuge); ein gesehener hat Vorrang.
func mirrorPeerFrom(st haStatus) mirrorPeer {
	p := mirrorPeerPaths(st)
	// Mitwandernde Adresse: der Link führt immer zum aktiven Server, egal welcher es ist.
	if st.Access.VIPOn && st.Access.VIP != "" {
		p.ActiveAddr = vipAddr(st.Access.VIP)
	}
	return p
}

func mirrorPeerPaths(st haStatus) mirrorPeer {
	p := mirrorPeer{Known: true}
	for _, n := range st.Peers {
		if n.Role != "aktiv" || n.Kind == "witness" {
			continue
		}
		addr := peerAddr(n, st.Self.Net)
		if n.Seen {
			return mirrorPeer{Known: true, ActiveSeen: true, ActiveAddr: addr}
		}
		if p.ActiveAddr == "" {
			p.ActiveAddr = addr
		}
	}
	return p
}

// peerAddr: Adresse, die der andere Server selbst meldet; sonst ein Weg zu ihm (lebende zuerst). Baut der andere
// Server die Verbindung auf, stehen in den Wegen die eigenen Adressen – die eigene zählt deshalb nie.
func peerAddr(n haNode, own *hostnet.Summary) string {
	if a := netHost(n.Net); a != "" {
		return a
	}
	if as := peerPathAddrs(n, own); len(as) > 0 {
		return as[0]
	}
	return ""
}

// peerPathAddrs: Adressen aus den Wegen ohne die eigenen, lebende zuerst.
func peerPathAddrs(n haNode, own *hostnet.Summary) []string {
	mine := ownAddrSet(own)
	var out []string
	for _, alive := range []bool{true, false} {
		for _, pa := range n.Paths {
			if a := hostOnly(pa.Addr); pa.Alive == alive && a != "" && !mine[addrKey(a)] && !slices.Contains(out, a) {
				out = append(out, a)
			}
		}
	}
	return out
}

// ownAddrSet: alle Adressen dieses Servers – Karten und was er selbst meldet.
func ownAddrSet(own *hostnet.Summary) map[string]bool {
	out := map[string]bool{addrKey(netHost(own)): true}
	addrs, _ := ifaceAddrs()
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok {
			out[n.IP.String()] = true
		}
	}
	return out
}

// addrKey: IP in einheitlicher Schreibweise, Namen klein.
func addrKey(a string) string {
	if ip := net.ParseIP(a); ip != nil {
		return ip.String()
	}
	return strings.ToLower(a)
}

// netHost: Adresse ohne Präfix, "" wenn nicht gemeldet.
func netHost(n *hostnet.Summary) string {
	if n == nil {
		return ""
	}
	a, _, _ := strings.Cut(n.Addr, "/")
	return a
}

func hostOnly(addr string) string {
	if host, _, err := net.SplitHostPort(addr); err == nil {
		return host
	}
	return strings.Trim(addr, "[]")
}

// mirrorActiveLink: Adresse des aktiven Servers mit Schema und Port der
// aktuellen Anfrage; ohne bekannte Adresse "".
func mirrorActiveLink(r *http.Request, p mirrorPeer) string {
	if p.ActiveAddr == "" {
		return ""
	}
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	host := p.ActiveAddr
	if _, port, err := net.SplitHostPort(r.Host); err == nil && port != "" {
		host = net.JoinHostPort(host, port)
	} else if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	return scheme + "://" + host + "/"
}

// mirrorAdmin: darf den Spiegel immer bedienen (Server-Einstellungen).
func (h *Handler) mirrorAdmin(r *http.Request) bool {
	if h.mirrorAdminFn != nil {
		return h.mirrorAdminFn(r)
	}
	return h.canServerConfig(r)
}

// mirrorRefusesUsers: Der Spiegel lässt gerade nur Administratoren an (Regel C oder eingeschränkter Modus).
func (h *Handler) mirrorRefusesUsers(r *http.Request) bool {
	m := h.Mirror()
	if !m.On {
		return false
	}
	return m.Restricted || !mirrorLoginAllowed(false, h.mirrorPeerState(r.Context()))
}

// mirrorDenied: Benutzer im Kontext darf am Spiegel nicht angemeldet sein.
func (h *Handler) mirrorDenied(r *http.Request) bool {
	if !h.Mirror().On || h.mirrorAdmin(r) {
		return false
	}
	return h.mirrorRefusesUsers(r)
}

// mirrorLoginAccept: Lässt der Spiegel nur Administratoren an, gilt das richtige Passwort (oder die
// gültige Karte) eines anderen wie ein falsches – gleiche Antwort, gleiches Zählen. Sonst ließe sich
// am Spiegel prüfen, ob ein Passwort stimmt, ohne angemeldet zu werden. nil = alle zulassen.
func (h *Handler) mirrorLoginAccept(r *http.Request) authAccept {
	if !h.mirrorRefusesUsers(r) {
		return nil
	}
	return func(u *users.User) (bool, string) {
		if h.mirrorAdmin(r.WithContext(context.WithValue(r.Context(), "user", u))) {
			return true, ""
		}
		return false, "spiegel: regel C"
	}
}

// mirrorLoginFailed: Antwort auf eine abgelehnte Anmeldung am Spiegel, der nur Administratoren
// zulässt – für richtige und falsche Zugangsdaten byte-gleich (Weiterleitung zum Hinweis).
// true → beantwortet.
func (h *Handler) mirrorLoginFailed(w http.ResponseWriter, r *http.Request, out authOutcome) bool {
	if out.OK || out.Kind != authBad || !h.mirrorRefusesUsers(r) {
		return false
	}
	http.Redirect(w, r, mirrorLoginURL, http.StatusFound)
	return true
}

// mirrorGate: nach dem Auflösen der Sitzung (authMiddleware). true → beantwortet.
func (h *Handler) mirrorGate(w http.ResponseWriter, r *http.Request) bool {
	if !h.Mirror().On {
		return false
	}
	htmx := r.Header.Get("HX-Request") == "true"
	if h.mirrorDenied(r) {
		clearSessionCookies(w)
		if htmx {
			w.Header().Set("HX-Redirect", mirrorLoginURL)
			return true
		}
		http.Redirect(w, r, mirrorLoginURL, http.StatusFound)
		return true
	}
	if h.Mirror().Restricted && !mirrorRestrictedAllowed(r.URL.Path) {
		if htmx || mirrorBackground(r) { // Hintergrundabfragen der Seite: nichts tauschen
			w.Header().Set("HX-Reswap", "none")
			w.WriteHeader(http.StatusNoContent)
			return true
		}
		http.Redirect(w, r, mirrorRestrictedURL, http.StatusFound)
		return true
	}
	return false
}

// mirrorBackground: Abruf aus einer Seite (fetch, Teilansicht), keine Seitennavigation.
func mirrorBackground(r *http.Request) bool {
	return r.URL.Query().Get("fragment") == "1" || !strings.Contains(r.Header.Get("Accept"), "text/html")
}

// mirrorLoginRefused – Regel C schon beim Anmelden: abgewiesen → kein Cookie,
// Hinweis auf der Anmeldeseite. true → beantwortet.
func (h *Handler) mirrorLoginRefused(w http.ResponseWriter, r *http.Request, u *users.User, method, login string) bool {
	if !h.Mirror().On || !h.mirrorDenied(r.WithContext(context.WithValue(r.Context(), "user", u))) {
		return false
	}
	authLog(r, false, method, login, u.ID, strings.TrimSpace(u.FirstName+" "+u.LastName), "spiegel: regel C")
	http.Redirect(w, r, mirrorLoginURL, http.StatusFound)
	return true
}

// mirrorLoginHint: Hinweis „aktiven Server verwenden“ auf der Anmeldeseite (?spiegel=1).
func (h *Handler) mirrorLoginHint(r *http.Request, d LoginData) LoginData {
	if !h.Mirror().On || r.URL.Query().Get("spiegel") != "1" {
		return d
	}
	d.Mirror = true
	d.MirrorURL = mirrorActiveLink(r, h.mirrorPeerState(r.Context()))
	return d
}

// ── Band „Spiegel – nur lesen“ (base.gohtml) ─

// MirrorBanner: Inhalt des Bands oben im Inhalt. Lag/DataAt "" = unbekannt.
// Known=false: Lage des aktiven Servers unbekannt (pdh-ha nicht lesbar).
// Current: Spiegel hat alles vom aktiven Server eingespielt.
type MirrorBanner struct {
	Restricted, Known, ActiveSeen, Admin, Current bool
	Lag, DataAt, ActiveURL, Reason                string
}

// ActiveHost: Adresse für die Anzeige (ohne Schema und Schrägstrich).
func (m MirrorBanner) ActiveHost() string {
	u := strings.TrimSuffix(m.ActiveURL, "/")
	if i := strings.Index(u, "://"); i >= 0 {
		u = u[i+3:]
	}
	return u
}

// mirrorLagText: Rückstand knapp – „59 s“, „1 min“, „1 h 5 min“.
func mirrorLagText(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%d s", int(d/time.Second))
	case d < time.Hour:
		return fmt.Sprintf("%d min", int(d/time.Minute))
	}
	return fmt.Sprintf("%d h %d min", int(d/time.Hour), int(d%time.Hour/time.Minute))
}

// mirrorLag: zuletzt gelesener Rückstand; ok=false → unbekannt.
type mirrorLag struct {
	ok      bool
	lag     time.Duration
	at      time.Time // zuletzt eingespielte Transaktion
	got     time.Time // Zeitpunkt der Abfrage
	current bool      // alles Empfangene eingespielt, Empfänger streamt (mirror.Current)
}

// mirrorLagState: Rückstand des Spiegels, 2 s zwischengespeichert.
func (h *Handler) mirrorLagState(ctx context.Context) mirrorLag {
	return h.mirrorLagC.get(mirrorLagTTL, 0, func() (mirrorLag, bool) {
		lagFn, curFn := h.mirrorLagFetch, h.mirrorCurFetch
		if h.db != nil {
			if lagFn == nil {
				lagFn = func(ctx context.Context) (time.Duration, time.Time, error) { return mirror.ReplayLag(ctx, h.db) }
			}
			if curFn == nil {
				curFn = func(ctx context.Context) (bool, error) { return mirror.Current(ctx, h.db) }
			}
		}
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), mirrorLagTimeout)
		defer cancel()
		var l mirrorLag
		if curFn != nil {
			cur, err := curFn(ctx)
			l.current = cur && err == nil
		}
		if lagFn != nil {
			if lag, at, err := lagFn(ctx); err == nil && !at.IsZero() {
				l.ok, l.lag, l.at, l.got = true, lag, at, time.Now()
			}
		}
		return l, l.ok || l.current
	})
}

// mirrorBanner: Band für die Seite; nil außerhalb des Spiegels.
func (h *Handler) mirrorBanner(r *http.Request) *MirrorBanner {
	m := h.Mirror()
	if !m.On {
		return nil
	}
	p := h.mirrorPeerState(r.Context())
	b := &MirrorBanner{
		Restricted: m.Restricted,
		Reason:     m.Reason,
		Known:      p.Known,
		ActiveSeen: p.ActiveSeen,
		Admin:      h.mirrorAdmin(r),
		ActiveURL:  mirrorActiveLink(r, p),
	}
	l := h.mirrorLagState(r.Context())
	b.Current = l.current
	if l.ok {
		b.Lag = mirrorLagText(l.lag + time.Since(l.got))
		b.DataAt = l.at.Local().Format("02.01. 15:04")
	}
	return b
}
