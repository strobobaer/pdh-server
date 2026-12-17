package web

// Terminal zum Linux-Host (Entwurf docs/superpowers/specs/2026-12-17-host-terminal-design.md):
// Das PDH zeigt eine Shell des eigenen Servers im Browser (xterm.js). Die Shell startet der Update-Agent
// (cmd/update-agent/term_api.go) als Dienstbenutzer des PDH, nie das Webprogramm. Das PDH prüft hier
// Anmeldung, Recht (nur überall), Kennwort-Bestätigung, Herkunft und Origin und reicht Ein- und Ausgabe
// zwischen Browser und Agent durch. Getippte Zeichen werden nie gespeichert oder protokolliert.
//
//   GET  /services/terminal       Seite (Servername, Grund, wenn es nicht geht, letzte Sitzungen)
//   POST /services/terminal/open  Kennwort-Bestätigung → Einmal-Ticket (60 s, an Person und Sitzung gebunden)
//   GET  /services/terminal/ws?ticket=…&cols=&rows=   WebSocket zum Agenten

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"pdh/internal/core/users"
)

const permHostTerminal = "services.terminal"

const (
	hostTermSSOFor    = 2 * time.Minute  // so lange gilt eine SSO-Neuanmeldung für genau ein Ticket
	hostTermSSOMaxAge = 5 * time.Minute  // auth_time des Anbieters höchstens so alt
	hostTermTicketTTL = 60 * time.Second // so lange gilt ein Ticket zum Verbinden
	hostTermReadLimit = 64 << 10         // größte Nachricht aus dem Browser (Eingabe, Einfügen)
	hostTermWriteWait = 30 * time.Second // hängt der Browser beim Lesen länger, endet die Verbindung
	hostTermKeepDays  = 365              // Aufbewahrung des Sitzungsprotokolls
)

// hostTermCheckEvery: so oft prüft eine offene Verbindung Anmeldung, Recht und Wartung (Tests verkürzen).
var hostTermCheckEvery = 5 * time.Second

// hostTermPingEvery: Ping an den Browser, damit Proxys eine ruhige Verbindung offen lassen (Tests verkürzen).
var hostTermPingEvery = 25 * time.Second

// hostTermCheckHook ersetzt in Tests die Prüfung der offenen Verbindung (hostTermStillAllowed).
var hostTermCheckHook func(r *http.Request, raw string) string

// hostTermTicket: Erlaubnis zum Verbinden, einmal verwendbar.
type hostTermTicket struct {
	uid, fp string
	until   time.Time
}

// hostTermState: SSO-Neuanmeldungen (je Fingerabdruck der Sitzung, einmal verwendbar) und Tickets – nur im
// Speicher dieses Servers. Eine Kennwort-Bestätigung wird nie gemerkt: jedes Ticket verlangt das Kennwort (W1).
var hostTermState = struct {
	mu        sync.Mutex
	confirmed map[string]time.Time
	tickets   map[string]hostTermTicket
}{confirmed: map[string]time.Time{}, tickets: map[string]hostTermTicket{}}

// hostTermFP: Fingerabdruck des Sitzungs-Cookies (nie das Token selbst im Speicher behalten).
func hostTermFP(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

// hostTermPrune entfernt Abgelaufenes (unter der Sperre aufrufen).
func hostTermPrune(now time.Time) {
	for k, v := range hostTermState.confirmed {
		if now.After(v) {
			delete(hostTermState.confirmed, k)
		}
	}
	for k, v := range hostTermState.tickets {
		if now.After(v.until) {
			delete(hostTermState.tickets, k)
		}
	}
}

// hostTermSecure: nur über https oder aus dem Firmennetz bzw. Tailnet – nie im Klartext durchs Internet.
func (h *Handler) hostTermSecure(r *http.Request) bool {
	if mcpSecure(r) {
		return true
	}
	o := h.requestOrigin(r)
	return o.Inside || o.Tailnet
}

// hostTermSession: Rohwert des Sitzungs-Cookies, wenn es eine eigene, volle Anmeldung der Person ist.
func (h *Handler) hostTermSession(r *http.Request, u *users.User) (string, bool) {
	if u == nil || u.ID == "" || u.IsSystemUser || isBoardVisit(r) {
		return "", false
	}
	if c, err := r.Cookie("pdh_return_token"); err == nil && c.Value != "" {
		return "", false // Person über einem Systembenutzer (Override am Terminal oder Leitstand)
	}
	c, err := r.Cookie("pdh_token")
	if err != nil || c.Value == "" {
		return "", false
	}
	s := h.parseSessionToken(c.Value)
	if s.problem != "" || s.sub != u.ID || s.device != "" || s.tsess != "" || s.override || s.boardVisit {
		return "", false
	}
	return c.Value, true
}

// hostTermDenied: Grund, warum die Person hier und jetzt kein Terminal öffnen darf ("" = darf).
func (h *Handler) hostTermDenied(r *http.Request) (int, string) {
	lang := h.requestLang(r)
	u := getUser(r)
	if _, ok := h.hostTermSession(r, u); !ok {
		return http.StatusForbidden, tr(lang, "Das Terminal öffnet nur eine eigene, volle Anmeldung – nicht am Terminal-Systembenutzer, nicht im Leitstand und nicht über einer Kartenanmeldung am Gerät.")
	}
	if !h.hasPermEverywhere(r, permHostTerminal) {
		return http.StatusForbidden, tr(lang, "Dafür fehlt das Recht „Terminal zum Linux-Host öffnen“ (überall).")
	}
	if h.Mirror().On {
		return http.StatusConflict, tr(lang, "Am Spiegelserver ist das Terminal gesperrt – öffne es am aktiven Server.")
	}
	if h.MaintLocked() {
		return http.StatusServiceUnavailable, tr(lang, "Während der Wartung ist das Terminal gesperrt.")
	}
	if !h.hostTermSecure(r) {
		return http.StatusForbidden, tr(lang, "Das Terminal öffnet nur im Firmennetz oder über https.")
	}
	return 0, ""
}

// hostTermServer: Name dieses Servers (Anzeige und Protokoll).
// hostTermDisplayName: Name der Person fürs Journal des Agenten (dort gekürzt und von Steuerzeichen befreit).
func hostTermDisplayName(u *users.User) string {
	if n := strings.TrimSpace(u.FirstName + " " + u.LastName); n != "" {
		return n
	}
	return u.Username
}

func hostTermServer() string {
	n, err := os.Hostname()
	if err != nil || n == "" {
		return "PDH"
	}
	return n
}

// hostTermAgentStatus: Antwort von GET /v1/terminal/status.
type hostTermAgentStatus struct {
	Available bool   `json:"available"`
	Reason    string `json:"reason"`
	User      string `json:"user"`
	Open      int    `json:"open"`
	Max       int    `json:"max"`
	IdleMin   int    `json:"idle_min"`
	MaxHours  int    `json:"max_hours"`
}

const (
	msgHostTermAgentDown = "Der Update-Agent antwortet nicht."
	msgHostTermAgentOld  = "Der Update-Agent kennt das Terminal noch nicht – Update ausführen."
)

// hostTermStatus fragt den Agenten; err ist ein Satz für die Seite.
func (h *Handler) hostTermStatus(ctx context.Context) (hostTermAgentStatus, error) {
	var st hostTermAgentStatus
	if !h.driveAgentConfigured() {
		return st, errors.New("Der Update-Agent ist auf diesem Server nicht eingerichtet.")
	}
	c, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	code, data, err := h.agentRaw(c, http.MethodGet, "/v1/terminal/status", nil)
	switch {
	case err != nil:
		return st, errors.New(msgHostTermAgentDown)
	case code == http.StatusNotFound:
		return st, errors.New(msgHostTermAgentOld)
	case code != http.StatusOK || json.Unmarshal(data, &st) != nil:
		return st, errors.New(msgHostTermAgentDown)
	}
	return st, nil
}

// hostTermRow: Zeile „Letzte Sitzungen“.
type hostTermRow struct {
	Who, Server, ShellUser, Addr, Reason string
	Started                              time.Time
	Ended                                *time.Time
}

type hostTermPage struct {
	BaseData
	Server    string
	Blocked   string // Grund, warum hier kein Terminal geht ("" = geht)
	ShellUser string
	Limits    hostTermAgentStatus
	SSO       []hostTermSSOOpt // Neuanmeldung per SSO statt Kennwort (verbundene Anbieter)
	SSOState  string           // ?sso= nach der Rückkehr: ok oder Fehlercode
	Rows      []hostTermRow
}

// HostTerminalPage: GET /services/terminal
func (h *Handler) HostTerminalPage(w http.ResponseWriter, r *http.Request) {
	u := getUser(r)
	if !h.hasPermEverywhere(r, permHostTerminal) || u.IsSystemUser {
		http.Error(w, tr(h.requestLang(r), "Dafür fehlt das Recht „Terminal zum Linux-Host öffnen“ (überall)."), http.StatusForbidden)
		return
	}
	d := hostTermPage{BaseData: h.baseData(r, "hostterm", "Terminal", "Dienste"), Server: hostTermServer()}
	if _, why := h.hostTermDenied(r); why != "" {
		d.Blocked = why
	} else if st, err := h.hostTermStatus(r.Context()); err != nil {
		d.Blocked = tr(d.Lang, err.Error())
	} else if !st.Available {
		d.Blocked = st.Reason
	} else {
		d.ShellUser, d.Limits = st.User, st
	}
	if d.Blocked == "" {
		d.SSO = h.hostTermSSOOptions(r.Context(), u.ID)
	}
	switch s := r.URL.Query().Get("sso"); {
	case s == "ok":
		d.SSOState = "ok"
	case s != "":
		d.SSOState = "fehler"
	}
	if !h.Mirror().On {
		h.hostTermCloseStale(r.Context(), d.Server)
	}
	d.Rows = h.hostTermRecent(r.Context())
	for i := range d.Rows {
		reason := d.Rows[i].Reason
		if d.Rows[i].Ended != nil && reason == "" {
			reason = "?" // beendet ohne Grund (z. B. Neustart des PDH während der Sitzung)
		}
		d.Rows[i].Reason = hostTermReasonText(d.Lang, reason)
	}
	h.render(w, "host_terminal", d)
}

// hostTermActive: Protokollzeilen der Verbindungen, die dieser Prozess gerade führt.
var hostTermActive = struct {
	mu  sync.Mutex
	ids map[string]bool
}{ids: map[string]bool{}}

func hostTermMarkActive(id string, on bool) {
	hostTermActive.mu.Lock()
	defer hostTermActive.mu.Unlock()
	if on {
		hostTermActive.ids[id] = true
	} else {
		delete(hostTermActive.ids, id)
	}
}

// hostTermCloseStale schließt offene Zeilen dieses Servers, die kein laufender Prozess mehr führt (Neustart des
// PDH während einer Sitzung) – sonst stünden sie für immer auf „läuft“.
func (h *Handler) hostTermCloseStale(ctx context.Context, server string) {
	if h.db == nil {
		return
	}
	hostTermActive.mu.Lock()
	ids := make([]string, 0, len(hostTermActive.ids))
	for id := range hostTermActive.ids {
		ids = append(ids, id)
	}
	hostTermActive.mu.Unlock()
	if _, err := h.db.Exec(ctx, `UPDATE host_terminal_sessions SET ended_at = now(), end_reason = 'restart'
		WHERE server = $1 AND ended_at IS NULL AND started_at < now() - interval '1 minute'
		AND NOT (id::text = ANY($2::text[]))`, server, ids); err != nil {
		componentLog("hostterm").Warn().Err(err).Msg("offene sitzungen abschließen")
	}
}

// hostTermTakeSSO: Gibt es für diese Sitzung eine frische SSO-Neuanmeldung? Sie gilt genau einmal.
func hostTermTakeSSO(fp string, now time.Time) bool {
	hostTermState.mu.Lock()
	defer hostTermState.mu.Unlock()
	until, ok := hostTermState.confirmed[fp]
	delete(hostTermState.confirmed, fp)
	return ok && fp != "" && now.Before(until)
}

// hostTermPasswordOK prüft das Kennwort der Person (Bremse wie bei der Anmeldung; bei „Nur SSO“ nur für Ausnahmen).
// Tests ersetzen die Prüfung (sie braucht die Datenbank).
var hostTermPasswordOK = func(h *Handler, r *http.Request, u *users.User, pw string) authOutcome {
	return h.checkPersonPassword(r, u, pw, "hostterm-bestaetigen", nil) // = hostTermPasswordMethod (Wächter liest die Zeichenkette)
}

// HostTerminalCmd: GET /services/terminal/cmd?svc=<Dienst>&step=<Nr> – der Befehl eines Schritts der Karte
// „Zusatzdienste und Updates“ (K3). Zwischen den Tabs wandert nur die Kennung; den Text liefert der Server, genau so,
// wie die Karte ihn zeigt (Agent, svuViewFor). Nur mit dem Recht für das Terminal und für die Karte.
func (h *Handler) HostTerminalCmd(w http.ResponseWriter, r *http.Request) {
	lang := h.requestLang(r)
	u := getUser(r)
	if u == nil || u.ID == "" || u.IsSystemUser || !h.hasPermEverywhere(r, permHostTerminal) || !h.svuMayAct(r) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "denied", "text": tr(lang, "Dafür fehlt das Recht „Terminal zum Linux-Host öffnen“ (überall).")})
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	svc := r.URL.Query().Get("svc")
	step, err := strconv.Atoi(r.URL.Query().Get("step"))
	if svc == "" || err != nil || step < 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad", "text": tr(lang, "Diesen Befehl gibt es nicht (mehr).")})
		return
	}
	v := h.svuViewFor(r.Context(), r)
	for _, it := range v.Items {
		if it.Key != svc || !it.Update || it.StepsErr != "" || step >= len(it.Steps) || it.Steps[step].Cmd == "" {
			continue
		}
		writeJSON(w, http.StatusOK, map[string]string{"cmd": it.Steps[step].Cmd, "label": it.Steps[step].Label, "title": it.Title})
		return
	}
	writeJSON(w, http.StatusNotFound, map[string]string{"error": "gone", "text": tr(lang, "Diesen Befehl gibt es nicht (mehr).")})
}

// hostTermPasswordMethod: Verfahren im Anmeldeprotokoll und in ssoPasswordRules.
const hostTermPasswordMethod = "hostterm-bestaetigen"

// hostTermRecent: letzte 20 Sitzungen dieses und des anderen Servers (gemeinsame Datenbank).
func (h *Handler) hostTermRecent(ctx context.Context) []hostTermRow {
	if h.db == nil {
		return nil
	}
	rows, err := h.db.Query(ctx, `SELECT COALESCE(NULLIF(trim(concat_ws(' ', u.first_name, u.last_name)), ''), s.user_name),
		s.server, s.shell_user, s.remote_addr, s.end_reason, s.started_at, s.ended_at
		FROM host_terminal_sessions s LEFT JOIN users u ON u.id = s.user_id
		ORDER BY s.started_at DESC LIMIT 20`)
	if err != nil {
		componentLog("hostterm").Error().Err(err).Msg("sitzungen lesen")
		return nil
	}
	defer rows.Close()
	var out []hostTermRow
	for rows.Next() {
		var x hostTermRow
		if rows.Scan(&x.Who, &x.Server, &x.ShellUser, &x.Addr, &x.Reason, &x.Started, &x.Ended) == nil {
			out = append(out, x)
		}
	}
	return out
}

// hostTermSameSite: Schreibende Anfragen nur von dieser Seite (Sec-Fetch-Site bzw. Origin/Referer) und mit
// eigener Kopfzeile (einfache Formulare fremder Seiten können sie nicht setzen).
func (h *Handler) hostTermSameSite(r *http.Request) bool {
	return r.Header.Get("X-PDH-Hostterm") == "1" && h.hostTermOriginStrict(r)
}

// hostTermOriginStrict (K10): strenger als foreignOrigin – Origin ist Pflicht (auch ohne Sec-Fetch-Site), nur
// http/https ohne Pfad, und der Host muss genau zu Host, X-Forwarded-Host oder PDH_PUBLIC_URL passen. Kein Durchlass
// für Loopback-Hosts, kein Rückgriff auf Referer; Sec-Fetch-Site, wenn gesendet, muss „same-origin“ sein.
func (h *Handler) hostTermOriginStrict(r *http.Request) bool {
	if s := r.Header.Get("Sec-Fetch-Site"); s != "" && s != "same-origin" {
		return false
	}
	o := strings.TrimSpace(r.Header.Get("Origin"))
	u, err := url.Parse(o)
	if o == "" || err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.User != nil {
		return false
	}
	fwd, _, _ := strings.Cut(r.Header.Get("X-Forwarded-Host"), ",")
	for _, host := range []string{r.Host, strings.TrimSpace(fwd)} {
		if host != "" && strings.EqualFold(u.Host, host) {
			return true
		}
	}
	if pu, err := url.Parse(strings.TrimSpace(h.mailConfig().PublicURL)); err == nil && pu.Host != "" {
		return strings.EqualFold(u.Host, pu.Host) && strings.EqualFold(u.Scheme, pu.Scheme)
	}
	return false
}

// HostTerminalOpen: POST /services/terminal/open – Bestätigung und Ticket.
func (h *Handler) HostTerminalOpen(w http.ResponseWriter, r *http.Request) {
	lang := h.requestLang(r)
	if !h.hostTermSameSite(r) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "origin", "text": tr(lang, "Anfrage von einer fremden Seite abgelehnt.")})
		return
	}
	if code, why := h.hostTermDenied(r); why != "" {
		writeJSON(w, code, map[string]string{"error": "denied", "text": why})
		return
	}
	u := getUser(r)
	raw, _ := h.hostTermSession(r, u)
	fp := hostTermFP(raw)
	now := h.authNow()
	// Jedes Ticket verlangt das Kennwort – keine Abkürzung über eine frische Anmeldung oder eine gemerkte
	// Bestätigung (W1). Ohne nutzbares Kennwort („Nur SSO“) zählt nur eine eben erfolgte SSO-Neuanmeldung mit
	// prompt=login und max_age=0 (HostTerminalSSO), und auch die genau einmal.
	if pw := r.FormValue("reauth_password"); pw != "" {
		out := hostTermPasswordOK(h, r, u, pw)
		if !out.OK {
			text := tr(lang, "Das Kennwort stimmt nicht.")
			if out.Kind == authWait && out.Msg != "" {
				text = out.Msg
			}
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "wrong_password", "text": text})
			return
		}
		authLog(r, true, hostTermPasswordMethod, "", u.ID, strings.TrimSpace(u.FirstName+" "+u.LastName), "")
	} else if !hostTermTakeSSO(fp, now) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "need_password", "text": tr(lang, "Bitte bestätige mit deinem Kennwort.")})
		return
	}
	var b [24]byte
	_, _ = rand.Read(b[:])
	ticket := hex.EncodeToString(b[:])
	hostTermState.mu.Lock()
	hostTermPrune(now)
	if len(hostTermState.tickets) > 1000 { // Schutz des Speichers; normal sind es wenige
		hostTermState.tickets = map[string]hostTermTicket{}
	}
	hostTermState.tickets[ticket] = hostTermTicket{uid: u.ID, fp: fp, until: now.Add(hostTermTicketTTL)}
	hostTermState.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]string{"ticket": ticket, "server": hostTermServer()})
}

// hostTermTakeTicket: Ticket genau einmal einlösen – nur durch dieselbe Person mit derselben Sitzung.
func hostTermTakeTicket(ticket, uid, fp string, now time.Time) bool {
	hostTermState.mu.Lock()
	defer hostTermState.mu.Unlock()
	t, ok := hostTermState.tickets[ticket]
	if !ok {
		return false
	}
	delete(hostTermState.tickets, ticket)
	return t.uid == uid && t.fp == fp && now.Before(t.until)
}

// hostTermOriginOK: Der WebSocket muss von dieser Seite kommen (Origin Pflicht, passend zu Host, weitergereichtem
// Host oder PDH_PUBLIC_URL) – Schutz vor dem Mitnutzen der Anmeldung durch fremde Webseiten.
func (h *Handler) hostTermOriginOK(r *http.Request) bool {
	return h.hostTermOriginStrict(r)
}

var hostTermUpgrader = websocket.Upgrader{
	ReadBufferSize:  4 << 10,
	WriteBufferSize: 32 << 10,
	CheckOrigin:     func(*http.Request) bool { return true }, // geprüft vorher in hostTermOriginOK (strenger als die Vorgabe)
}

// hostTermReasonText: Grund des Endes in Worten (Kürzel aus Agent und Web).
func hostTermReasonText(lang, reason string) string {
	switch reason {
	case "exit":
		return tr(lang, "Die Shell wurde beendet.")
	case "idle":
		return tr(lang, "15 Minuten ohne Eingabe – das Terminal wurde geschlossen.")
	case "max":
		return tr(lang, "Höchstdauer von 8 Stunden erreicht.")
	case "attach":
		return tr(lang, "Die Verbindung kam nicht zustande.")
	case "disconnect", "browser":
		return tr(lang, "Verbindung getrennt.")
	case "closed":
		return tr(lang, "Geschlossen.")
	case "revoked":
		return tr(lang, "Du wurdest abgemeldet – das Terminal wurde geschlossen.")
	case "right":
		return tr(lang, "Das Recht für das Terminal gilt nicht mehr.")
	case "maint":
		return tr(lang, "Wartung begonnen – das Terminal wurde geschlossen.")
	case "agent":
		return tr(lang, "Der Update-Agent hat die Verbindung beendet.")
	case "mirror":
		return tr(lang, "Dieser Server ist jetzt Spiegelserver – das Terminal wurde geschlossen.")
	case "restart":
		return tr(lang, "Das PDH wurde während der Sitzung neu gestartet.")
	case "":
		return tr(lang, "läuft")
	}
	return tr(lang, "Beendet.")
}

// hostTermAgentWS: Adresse des Datenstroms beim Agenten.
func (h *Handler) hostTermAgentWS(id string) (string, error) {
	u, err := url.Parse(h.updateAgentURL)
	if err != nil || u.Host == "" {
		return "", errors.New("agent-adresse ungültig")
	}
	switch u.Scheme {
	case "http":
		u.Scheme = "ws"
	case "https":
		u.Scheme = "wss"
	default:
		return "", errors.New("agent-adresse ungültig")
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/v1/terminal/stream"
	u.RawQuery = url.Values{"id": {id}}.Encode()
	return u.String(), nil
}

// hostTermDim: Spalten bzw. Zeilen aus der Adresse, sonst die Vorgabe.
func hostTermDim(v string, lo, hi, def int) int {
	n, err := strconv.Atoi(v)
	if err != nil || n < lo || n > hi {
		return def
	}
	return n
}

// HostTerminalWS: GET /services/terminal/ws?ticket=… (im Anfrage-Protokoll maskiert, request_log.go)
func (h *Handler) HostTerminalWS(w http.ResponseWriter, r *http.Request) {
	lang := h.requestLang(r)
	if !h.hostTermOriginOK(r) {
		http.Error(w, tr(lang, "Anfrage von einer fremden Seite abgelehnt."), http.StatusForbidden)
		return
	}
	if code, why := h.hostTermDenied(r); why != "" {
		http.Error(w, why, code)
		return
	}
	u := getUser(r)
	raw, _ := h.hostTermSession(r, u)
	if !hostTermTakeTicket(r.URL.Query().Get("ticket"), u.ID, hostTermFP(raw), h.authNow()) {
		http.Error(w, tr(lang, "Bitte das Terminal neu öffnen (Bestätigung abgelaufen)."), http.StatusForbidden)
		return
	}
	cols := hostTermDim(r.URL.Query().Get("cols"), 2, 1000, 80)
	rows := hostTermDim(r.URL.Query().Get("rows"), 1, 500, 24)

	ws, err := hostTermUpgrader.Upgrade(w, r, nil)
	if err != nil {
		return // Upgrade schreibt die Antwort selbst
	}
	defer ws.Close()
	_ = ws.NetConn().SetDeadline(time.Time{}) // Zeitlimits des HTTP-Servers gelten nicht für den Datenstrom
	ws.SetReadLimit(hostTermReadLimit)
	closeWith := func(text string) {
		_ = ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(4000, hmiCloseReason(text)), time.Now().Add(time.Second))
	}
	log := componentLog("hostterm").With().Str("user", u.ID).Logger()

	// Shell beim Agenten öffnen
	ctx, cancel := context.WithCancel(context.WithoutCancel(r.Context()))
	defer cancel()
	octx, ocancel := context.WithTimeout(ctx, 20*time.Second)
	code, data, err := h.agentRaw(octx, http.MethodPost, "/v1/terminal/open", map[string]any{"person": u.ID, "name": hostTermDisplayName(u), "cols": cols, "rows": rows})
	ocancel()
	var opened struct {
		ID, User, Error, Reason string
	}
	_ = json.Unmarshal(data, &opened)
	switch {
	case err != nil:
		closeWith(tr(lang, msgHostTermAgentDown))
		return
	case code == http.StatusNotFound:
		closeWith(tr(lang, msgHostTermAgentOld))
		return
	case code == http.StatusConflict && opened.Error == "person":
		closeWith(tr(lang, "Du hast schon ein Terminal offen."))
		return
	case code == http.StatusConflict:
		closeWith(tr(lang, "Es sind schon 4 Terminals offen."))
		return
	case code == http.StatusServiceUnavailable && opened.Reason != "":
		closeWith(opened.Reason)
		return
	case code != http.StatusCreated || opened.ID == "":
		closeWith(tr(lang, msgHostTermAgentDown))
		return
	}
	closeAgent := func() {
		c, cc := context.WithTimeout(context.Background(), 10*time.Second)
		defer cc()
		_, _, _ = h.agentRaw(c, http.MethodPost, "/v1/terminal/close", map[string]string{"id": opened.ID})
	}
	addr := ""
	if a, _ := originAddr(r); a.IsValid() {
		addr = normAddr(a).String()
	}
	server := hostTermServer()
	name := strings.TrimSpace(u.FirstName + " " + u.LastName)
	if name == "" {
		name = u.Username
	}
	var rowID string
	if h.db != nil {
		_, _ = h.db.Exec(ctx, `DELETE FROM host_terminal_sessions WHERE started_at < now() - make_interval(days => $1)`, hostTermKeepDays)
		if err := h.db.QueryRow(ctx, `INSERT INTO host_terminal_sessions (user_id, user_name, server, shell_user, remote_addr)
			VALUES ($1::uuid, $2, $3, $4, $5) RETURNING id::text`, u.ID, name, server, opened.User, addr).Scan(&rowID); err != nil {
			log.Error().Err(err).Msg("sitzung nicht protokolliert – terminal wird nicht geöffnet")
			closeAgent()
			closeWith(tr(lang, "Die Sitzung ließ sich nicht protokollieren – das Terminal öffnet nicht."))
			return
		}
		hostTermMarkActive(rowID, true)
		defer hostTermMarkActive(rowID, false)
	}
	log.Info().Str("server", server).Str("shell_user", opened.User).Str("addr", addr).Msg("terminal geöffnet")

	// Datenstrom zum Agenten
	agentURL, err := h.hostTermAgentWS(opened.ID)
	var aws *websocket.Conn
	if err == nil {
		d := websocket.Dialer{HandshakeTimeout: 10 * time.Second, ReadBufferSize: 32 << 10, WriteBufferSize: 4 << 10}
		hdr := http.Header{"Authorization": {"Bearer " + h.updateAgentToken}}
		var resp *http.Response
		aws, resp, err = d.DialContext(ctx, agentURL, hdr)
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
	}
	finish := func(reason string) {
		if rowID != "" {
			c, cc := context.WithTimeout(context.Background(), 10*time.Second)
			_, _ = h.db.Exec(c, `UPDATE host_terminal_sessions SET ended_at = now(), end_reason = $2 WHERE id = $1::uuid AND ended_at IS NULL`, rowID, reason)
			cc()
		}
		log.Info().Str("grund", reason).Msg("terminal beendet")
	}
	if err != nil {
		log.Warn().Err(err).Msg("datenstrom zum agenten")
		closeAgent()
		finish("attach")
		closeWith(tr(lang, msgHostTermAgentDown))
		return
	}
	defer aws.Close()
	_ = aws.NetConn().SetDeadline(time.Time{})
	aws.SetReadLimit(64 << 10)

	var once sync.Once
	done := make(chan string, 1)
	stop := func(reason string) { once.Do(func() { done <- reason }) }

	go func() { // Agent → Browser
		for {
			mt, p, err := aws.ReadMessage()
			if err != nil {
				var ce *websocket.CloseError
				if errors.As(err, &ce) && ce.Text != "" {
					stop(ce.Text)
				} else {
					stop("agent")
				}
				return
			}
			if mt != websocket.BinaryMessage {
				continue
			}
			_ = ws.SetWriteDeadline(time.Now().Add(hostTermWriteWait))
			if ws.WriteMessage(websocket.BinaryMessage, p) != nil {
				stop("browser")
				return
			}
		}
	}()
	go func() { // Browser → Agent: Eingabe unverändert, Steuerung nur als geprüfte Größenänderung
		for {
			mt, p, err := ws.ReadMessage()
			if err != nil {
				stop("browser")
				return
			}
			switch mt {
			case websocket.BinaryMessage:
				_ = aws.SetWriteDeadline(time.Now().Add(hostTermWriteWait))
				if aws.WriteMessage(websocket.BinaryMessage, p) != nil {
					stop("agent")
					return
				}
			case websocket.TextMessage:
				var c struct {
					Type       string `json:"type"`
					Cols, Rows int
				}
				if json.Unmarshal(p, &c) != nil || c.Type != "resize" || c.Cols < 2 || c.Cols > 1000 || c.Rows < 1 || c.Rows > 500 {
					continue
				}
				msg, _ := json.Marshal(map[string]any{"type": "resize", "cols": c.Cols, "rows": c.Rows})
				_ = aws.SetWriteDeadline(time.Now().Add(hostTermWriteWait))
				if aws.WriteMessage(websocket.TextMessage, msg) != nil {
					stop("agent")
					return
				}
			}
		}
	}()
	go func() { // Wächter: Abmelden, Rückzug, Recht, Wartung; dazu Ping, damit Proxys (nginx 60 s, Cloudflare
		// rund 100 s) eine ruhige Shell nicht trennen. WriteControl darf neben WriteMessage laufen.
		tk := time.NewTicker(hostTermCheckEvery)
		defer tk.Stop()
		ping := time.NewTicker(hostTermPingEvery)
		defer ping.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ping.C:
				if ws.WriteControl(websocket.PingMessage, nil, time.Now().Add(hostTermWriteWait)) != nil {
					stop("browser")
					return
				}
			case <-tk.C:
				if reason := h.hostTermStillAllowed(r, raw); reason != "" {
					stop(reason)
					return
				}
			}
		}
	}()

	reason := <-done
	cancel()
	_ = aws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(time.Second))
	_ = aws.Close()
	closeAgent()
	finish(reason)
	closeWith(hostTermReasonText(lang, reason))
}

// hostTermStillAllowed: läuft die Verbindung weiter? "" = ja, sonst das Kürzel des Grundes. Prüft die Sitzung
// (Rückzug beim Abmelden, Konto deaktiviert, Wartung zieht Sitzungen zurück), das Recht mit der jetzigen Rolle
// und die Wartungssperre.
func (h *Handler) hostTermStillAllowed(r *http.Request, raw string) string {
	if hostTermCheckHook != nil {
		return hostTermCheckHook(r, raw)
	}
	if h.Mirror().On { // Rollentausch während der Sitzung: am Spiegel ist das Terminal gesperrt (K1)
		return "mirror"
	}
	if h.MaintLocked() {
		return "maint"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if h.sessionTokenRevoked(ctx, raw) {
		return "revoked"
	}
	rr := r.WithContext(ctx)
	fresh := h.sessionUser(rr)
	if fresh == nil || fresh.ID != getUser(r).ID || !fresh.Active || fresh.IsSystemUser {
		return "revoked"
	}
	if !h.hasPermEverywhere(rr.WithContext(context.WithValue(ctx, "user", fresh)), permHostTerminal) {
		return "right"
	}
	return ""
}
