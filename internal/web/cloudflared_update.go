package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"
)

// Server-Einstellungen → Reiter „Cloudflare-Tunnel“ → Karte „cloudflared auf diesem Server“ (Teil 1,
// Einzelserver): Stand zeigen, prüfen, aktualisieren, zurück, Tunnel neu starten. Ausgeführt vom
// Update-Agenten (cmd/update-agent/cfd_api.go). Die Seite verlangt system.server_config, jede Aktion
// zusätzlich system.cloudflare überall (Gate-Regeln und Handler); „Abbrechen“ system.maintenance_abort.
// Die Karte ist ein htmx-Baustein (Fragment „cloudflared-card“); Texte nur deutsch wie der übrige Reiter.

// cfdVersionRe: gleiches Muster wie im Agenten (cfd_detect.go).
var cfdVersionRe = regexp.MustCompile(`^20[0-9]{2}\.(1[0-2]|[1-9])\.[0-9]{1,3}$`)

var cfdWebJWTRe = regexp.MustCompile(`eyJ[A-Za-z0-9+/_=-]{16,}`)

// cfdWebRedact ersetzt Tunnel-Token (JWT-Form und Werte hinter --token, token:, token=, TUNNEL_TOKEN=/: ohne
// Unterscheidung von Groß- und Kleinschreibung) durch ***.
func cfdWebRedact(s string) string {
	return cfdWebTokenFlag(cfdWebJWTRe.ReplaceAllString(s, "***"))
}

// cfdWebTokenFlag ist der gemeinsame Parser für alle Schlüsselformen: --token (nur am Wortanfang, Leerraum oder =),
// token und TUNNEL_TOKEN (mit : oder =, an beliebiger Stelle im Wort, z. B. apiToken=). Beginnt der Wert mit " oder ' (auch als \"),
// gilt er bis zum passenden, nicht maskierten Zeichen (fehlt es: bis Zeilenende), sonst bis zum nächsten
// Leerraum (unicode.IsSpace, auch \f und \v). Ein unmittelbar folgendes --flag ohne = ist kein Wert.
func cfdWebTokenFlag(s string) string {
	var b strings.Builder
	i, n := 0, len(s)
	for i < n {
		// nächsten Schlüssel suchen
		start, kind, k := -1, 0, 0 // kind 1 = --token, 2 = token/TUNNEL_TOKEN
		for p := i; p < n; p++ {
			if p+7 <= n && s[p] == '-' && s[p+1] == '-' && strings.EqualFold(s[p+2:p+7], "token") {
				start, kind, k = p, 1, p+7
				break
			}
			if p+5 <= n && strings.EqualFold(s[p:p+5], "token") {
				start, kind, k = p, 2, p+5
				break
			}
		}
		if start < 0 {
			break
		}
		b.WriteString(s[i:k])
		i = k
		j := k
		eq := false
		if kind == 1 {
			if j < n && s[j] == '=' {
				j++
				eq = true
			} else {
				j = cfdWebSkipSp(s, j, false)
				if j == k && j < n {
					if r, w := utf8.DecodeRuneInString(s[j:]); r == utf8.RuneError && w == 1 {
						j++ // ungültiges Byte trennt wie Leerraum
					}
				}
				if j == k {
					continue // „--tokenxyz“ ist ein anderes Flag
				}
			}
		} else {
			// optionales schließendes Anführungszeichen des Schlüssels, Leerraum, dann : oder =
			for j < n && (s[j] == '"' || s[j] == '\'' || s[j] == '\\') {
				j++
			}
			j = cfdWebSkipSp(s, j, false)
			if j >= n || (s[j] != ':' && s[j] != '=') {
				continue
			}
			j++
			j0 := j
			j = cfdWebSkipSp(s, j, true) // nach token: / token= auch über den Zeilenumbruch (YAML)
			if strings.ContainsAny(s[j0:j], "\r\n") && cfdWebKeyAt(s, j) {
				// Folgezeile ist selbst ein Schlüssel: kein Wert, dort normal weitersuchen
				b.WriteString(s[k:j0])
				i = j0
				continue
			}
			eq = true
		}
		b.WriteString(s[k:j])
		i = j
		if j >= n || s[j] == '\n' || s[j] == '\r' {
			continue
		}
		if !eq && strings.HasPrefix(s[j:], "--") {
			continue
		}
		end := j
		switch {
		case strings.HasPrefix(s[j:], `\"`):
			end = j + 2
			for end < n && s[end] != '"' && s[end] != '\n' && s[end] != '\r' {
				end++
			}
			if end < n && s[end] == '"' {
				end++
			}
		case s[j] == '"' || s[j] == '\'':
			q := s[j]
			end = j + 1
			for end < n && s[end] != q && s[end] != '\n' && s[end] != '\r' {
				if s[end] == '\\' && end+1 < n && s[end+1] != '\n' && s[end+1] != '\r' {
					end++
				}
				end++
			}
			if end < n && s[end] == q {
				end++
			}
		default:
			for end < n {
				if r, _ := utf8.DecodeRuneInString(s[end:]); unicode.IsSpace(r) {
					break
				}
				if kind == 2 && strings.IndexByte(`]",}`, s[end]) >= 0 {
					break
				}
				end++
			}
		}
		b.WriteString("***")
		i = end
	}
	b.WriteString(s[i:])
	return b.String()
}

func cfdWebAlnum(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

// Zeitgrenzen der Agent-Anfragen. Der Agent antwortet Start und Prüfen nach höchstens 90 s (GitHub, Tunnel,
// Programm des Dienstes). Das PDH wartet 95 s und bleibt damit unter den 100 s, nach denen Cloudflare dem
// Browser einen Fehler 524 liefert; der Server selbst schreibt bis 120 s. Der Status antwortet kurz.
var (
	cfdStatusTimeout = 4 * time.Second
	cfdActionTimeout = 95 * time.Second
)

// cfdJobSeen: wann die Karte zuletzt einen laufenden Auftrag gesehen hat (Unix-Sekunden, 0 = keinen). Fällt
// die Statusabfrage kurz danach aus (der Tunnel startet neu, der Agent auch), fragt die Karte weiter ab.
var cfdJobSeen atomic.Int64

const cfdJobSeenTTL = 15 * time.Minute

func cfdJobRecent() bool {
	t := cfdJobSeen.Load()
	return t > 0 && time.Since(time.Unix(t, 0)) < cfdJobSeenTTL
}

const (
	cfdLateMsg     = "Der Auftrag läuft noch – Stand wird nachgeladen."
	cfdStaleMsg    = "Stand gerade nicht lesbar – wird nachgeladen."
	cfdAskPrefix   = "cfd:"
	cfdKarenzDays  = 3
	cfdNoAgentMsg  = "Der Update-Agent ist nicht eingerichtet."
	cfdAgentGone   = "Der Update-Agent antwortet nicht."
	cfdAgentOld    = "Der Update-Agent ist zu alt – zuerst das PDH aktualisieren."
	cfdNoRightHint = "Das darf, wer das Recht ‚Cloudflare verwalten (DNS, Proxy, Tunnel)‘ hat."
	cfdTimerMsg    = "cloudflared aktualisiert sich hier selbst (cloudflared-update.timer). Solange der Zeitgeber aktiv ist, aktualisiert das PDH nicht."
	cfdTimerCmd    = "sudo systemctl disable --now cloudflared-update.timer"
)

// Aktionen der Karte (zugleich der letzte Teil der Adresse).
const (
	cfdActInstall  = "install"
	cfdActRollback = "rollback"
	cfdActRestart  = "restart"
)

// ── Antwort des Agenten (GET /v1/cloudflared/status) ──────────────────────

type cfdAgentService struct {
	Loaded      bool `json:"loaded"`
	Active      bool `json:"active"`
	Activating  bool `json:"activating"`
	Failed      bool `json:"failed"`
	Enabled     bool `json:"enabled"`
	UpdateTimer bool `json:"update_timer"`
}

type cfdAgentTunnel struct {
	Known       bool   `json:"known"`
	Ambiguous   bool   `json:"ambiguous"`
	Ready       bool   `json:"ready"`
	Connections int    `json:"connections"`
	Running     string `json:"running"`
}

type cfdAgentRelease struct {
	Version   string    `json:"version"`
	Published time.Time `json:"published"`
}

type cfdAgentFailed struct {
	Version string    `json:"version"`
	Reason  string    `json:"reason"`
	At      time.Time `json:"at"`
}

type cfdAgentJob struct {
	ID        string    `json:"id"`
	Kind      string    `json:"kind"`
	Step      string    `json:"step"`
	StepText  string    `json:"step_text"`
	From      string    `json:"from"`
	To        string    `json:"to"`
	Abortable bool      `json:"abortable"`
	StartedAt time.Time `json:"started_at"`
}

type cfdAgentLastRun struct {
	ID         string    `json:"id"`
	Kind       string    `json:"kind"`
	From       string    `json:"from"`
	To         string    `json:"to"`
	Outcome    string    `json:"outcome"`
	Message    string    `json:"message"`
	Journal    string    `json:"journal"`
	ConsoleCmd string    `json:"console_cmd"`
	At         time.Time `json:"at"`
	OK         bool      `json:"ok"`
}

// cfdAgentStatus: Spiegel von cfdStatusResp des Agenten, nur die gelesenen Felder.
type cfdAgentStatus struct {
	OK            bool              `json:"ok"`
	Available     bool              `json:"available"`
	Cluster       bool              `json:"cluster"`
	Docker        bool              `json:"docker"`
	Reason        string            `json:"reason"`
	Art           string            `json:"art"`
	ArtText       string            `json:"art_text"`
	Installed     string            `json:"installed"`
	Running       string            `json:"running"`
	Held          bool              `json:"held"`
	HeldByPDH     bool              `json:"held_by_pdh"`
	SelfUpdate    bool              `json:"self_update"`
	NoAutoupdate  *bool             `json:"no_autoupdate"`
	ForeignBinary bool              `json:"foreign_binary"`
	Service       cfdAgentService   `json:"service"`
	Tunnel        cfdAgentTunnel    `json:"tunnel"`
	Releases      []cfdAgentRelease `json:"releases"`
	Latest        string            `json:"latest"`
	LatestAt      time.Time         `json:"latest_at"`
	Newer         bool              `json:"newer"`
	CheckedAt     time.Time         `json:"checked_at"`
	CheckErr      string            `json:"check_err"`
	Previous      string            `json:"previous"`
	Failed        []cfdAgentFailed  `json:"failed"`
	Job           *cfdAgentJob      `json:"job"`
	LastRun       *cfdAgentLastRun  `json:"last_run"`
	Broken        bool              `json:"broken"`
	ConsoleCmd    string            `json:"console_cmd"`
	Hint          string            `json:"hint"` // nur bei POST /check
}

// ── Ansichtsdaten ─────────────────────────────────────────────────────────

type cfdFailedView struct{ Version, Reason, At, Journal string }

type cfdJobViewWeb struct {
	Kind, StepText, From, To, Since string
	Abortable                       bool
}

type cfdLastRunView struct {
	Outcome, Message, Journal, At string
	OK                            bool
}

// cfdView: Daten der Karte.
type cfdView struct {
	// Rechte und Betriebsart
	CanAct, CanAbort, Available, Docker, Cluster bool
	// Stand
	Newer, RunningDiffers, ServiceActive, TunnelKnown, TunnelAmbiguous, TunnelReady bool
	Held, HeldByPDH, SelfUpdate, ForeignBinary, NoAutoupdateMissing, Broken         bool
	Connections, LatestDays                                                         int
	// Texte
	Err, Reason, Art, ArtText, Installed, Running, Latest, LatestAt, CheckedAt, CheckErr, Previous string
	State, StateText, Notice, NoticeKind, ConsoleCmd, TimerMsg, TimerCmd, KarenzText, NoRightHint  string
	// Auftrag und Verlauf
	Failed  *cfdFailedView
	Job     *cfdJobViewWeb
	LastRun *cfdLastRunView
	// Rückfrage des Agenten („Trotzdem fortfahren?“), gemerkt je Benutzer
	Ask, AskToken, AskAction, AskVersion string

	Polling bool // die Karte fragt alle 5 s neu ab (Auftrag läuft oder Stand fiel währenddessen aus)

	errKind string // kein-agent | agent-weg | agent-alt
}

func cfdShowTime(t time.Time, layout string) string {
	if t.IsZero() || t.Year() < 2000 {
		return ""
	}
	return t.Local().Format(layout)
}

// cfdMayAct: prüfen, aktualisieren, zurück, neu starten – Server-Einstellungen und das Recht „Cloudflare
// verwalten“, beide überall (das Update betrifft den ganzen Server).
func (h *Handler) cfdMayAct(r *http.Request) bool {
	return h.canServerConfig(r) && h.osEverywhere(r, permCloudflare)
}

// cfdMayAbort: wie der Abbruch-Knopf der Wartung.
func (h *Handler) cfdMayAbort(r *http.Request) bool {
	return h.canServerConfig(r) && h.osMayAbort(r)
}

// ── Rückfrage ─────────────────────────────────────────────────────────────

// cfdAskPut merkt die Rückfrage des Agenten für diesen Benutzer samt Aktion und Version.
func cfdAskPut(userID, reason, action, version string) {
	updateAskPut(cfdAskPrefix+userID, reason, []string{action, version})
}

// cfdAskConsume: gilt der Token für genau diese Aktion und Version? Erst prüfen, dann verbrauchen – ein
// falscher Versuch verbraucht die Rückfrage nicht.
func cfdAskConsume(userID, action, version, token string) bool {
	a, ok := updateAskGet(cfdAskPrefix + userID)
	if !ok || len(a.Hints) != 2 || a.Hints[0] != action || a.Hints[1] != version || token == "" || a.Token != token {
		return false
	}
	return updateAskConsume(cfdAskPrefix+userID, token)
}

// ── Karte zusammenstellen ─────────────────────────────────────────────────

// cloudflaredViewFor stellt die Karte zusammen. Fehler des Agenten stehen in Err – die Karte rendert immer.
func (h *Handler) cloudflaredViewFor(ctx context.Context, r *http.Request) *cfdView {
	v := &cfdView{CanAct: h.cfdMayAct(r), CanAbort: h.cfdMayAbort(r), NoRightHint: cfdNoRightHint}
	defer func() { v.State, v.StateText = cfdCardState(v) }()
	if !h.driveAgentConfigured() {
		v.Err, v.errKind = cfdNoAgentMsg, "kein-agent"
		return v
	}
	ctx, cancel := context.WithTimeout(ctx, cfdStatusTimeout)
	defer cancel()
	code, body, err := h.agentRaw(ctx, http.MethodGet, "/v1/cloudflared/status", nil)
	if err != nil {
		componentLog("cloudflared").Warn().Err(err).Msg("update-agent antwortet nicht (status)")
		v.Err, v.errKind = cfdAgentGone, "agent-weg"
		v.stale()
		return v
	}
	if code == http.StatusNotFound {
		v.Err, v.errKind = cfdAgentOld, "agent-alt"
		return v
	}
	var st cfdAgentStatus
	if code != http.StatusOK || json.Unmarshal(body, &st) != nil {
		componentLog("cloudflared").Warn().Int("status", code).Msg("update-agent: status nicht lesbar")
		v.Err, v.errKind = cfdAgentGone, "agent-weg"
		v.stale()
		return v
	}
	h.cfdFill(v, &st)
	if v.Job != nil {
		cfdJobSeen.Store(time.Now().Unix())
		v.Polling = true
	} else {
		cfdJobSeen.Store(0)
	}
	if uid := getUser(r).ID; uid != "" && v.Job == nil { // während eines Auftrags gibt es nichts zu bestätigen
		if a, ok := updateAskGet(cfdAskPrefix + uid); ok && len(a.Hints) == 2 {
			v.Ask, v.AskToken, v.AskAction, v.AskVersion = a.Reason, a.Token, a.Hints[0], a.Hints[1]
		}
	}
	return v
}

// stale: kein Stand, aber kurz zuvor lief ein Auftrag – weiter abfragen, statt auf „arbeitet“ zu hängen.
func (v *cfdView) stale() {
	if cfdJobRecent() {
		v.Err, v.Polling = cfdStaleMsg, true
	}
}

func (h *Handler) cfdFill(v *cfdView, st *cfdAgentStatus) {
	v.Available, v.Docker, v.Cluster, v.Reason = st.Available, st.Docker, st.Cluster, st.Reason
	v.Art, v.ArtText, v.Installed, v.Running = st.Art, st.ArtText, st.Installed, st.Running
	v.Held, v.HeldByPDH, v.SelfUpdate, v.ForeignBinary = st.Held, st.HeldByPDH, st.SelfUpdate, st.ForeignBinary
	v.NoAutoupdateMissing = st.NoAutoupdate != nil && !*st.NoAutoupdate
	v.ServiceActive = st.Service.Active
	v.TunnelKnown, v.TunnelAmbiguous, v.TunnelReady, v.Connections = st.Tunnel.Known, st.Tunnel.Ambiguous, st.Tunnel.Ready, st.Tunnel.Connections
	if v.Running == "" {
		v.Running = st.Tunnel.Running
	}
	v.RunningDiffers = v.Running != "" && v.Installed != "" && v.Running != v.Installed
	v.Newer, v.Latest = st.Newer, st.Latest
	v.LatestAt = cfdShowTime(st.LatestAt, "02.01.2006")
	if !st.LatestAt.IsZero() && st.LatestAt.Year() > 2000 {
		if d := int(time.Since(st.LatestAt).Hours() / 24); d >= 0 {
			v.LatestDays = d
		}
	}
	v.CheckedAt, v.CheckErr, v.Previous = cfdShowTime(st.CheckedAt, "02.01.2006 15:04"), cfdWebRedact(st.CheckErr), st.Previous
	v.Broken, v.ConsoleCmd = st.Broken, cfdWebRedact(st.ConsoleCmd)
	if v.SelfUpdate {
		v.TimerMsg, v.TimerCmd = cfdTimerMsg, cfdTimerCmd
	}
	if v.Newer && v.LatestDays < cfdKarenzDays {
		switch v.LatestDays {
		case 0:
			v.KarenzText = "Die Version ist erst seit weniger als einem Tag veröffentlicht."
		case 1:
			v.KarenzText = "Die Version ist erst seit 1 Tag veröffentlicht."
		default:
			v.KarenzText = "Die Version ist erst seit " + strconv.Itoa(v.LatestDays) + " Tagen veröffentlicht."
		}
	}
	for _, f := range st.Failed {
		if f.Version == st.Latest {
			v.Failed = &cfdFailedView{Version: f.Version, Reason: cfdWebRedact(f.Reason), At: cfdShowTime(f.At, "02.01.2006 15:04")}
			if lr := st.LastRun; lr != nil && lr.To == f.Version {
				v.Failed.Journal = cfdWebRedact(lr.Journal) // das Protokoll gehört zu dieser Version
			}
			break
		}
	}
	if j := st.Job; j != nil {
		since := ""
		if !j.StartedAt.IsZero() {
			since = cfdShowTime(j.StartedAt, "15:04")
		}
		v.Job = &cfdJobViewWeb{Kind: j.Kind, StepText: cfdWebRedact(j.StepText), From: j.From, To: j.To, Since: since, Abortable: j.Abortable}
	}
	if lr := st.LastRun; lr != nil && !lr.At.IsZero() {
		v.LastRun = &cfdLastRunView{Outcome: lr.Outcome, Message: cfdWebRedact(lr.Message), Journal: cfdWebRedact(lr.Journal), At: cfdShowTime(lr.At, "02.01.2006 15:04"), OK: lr.OK}
	}
}

// cfdCardState: der eine Zustand der Karte und sein Satz. Zustände: kein-agent, agent-weg, agent-alt, docker,
// fehlt, hinweis, laeuft, gestoert, gescheitert, neu, ungeprueft, aktuell.
func cfdCardState(v *cfdView) (state, text string) {
	switch {
	case v.errKind != "":
		return v.errKind, v.Err
	case v.Docker:
		return "docker", firstNonEmpty(v.Reason, "Im Docker-Betrieb nicht verfügbar.")
	case v.Job != nil:
		what := "cloudflared wird aktualisiert"
		switch v.Job.Kind {
		case "zurueck":
			what = "cloudflared wird zurückgesetzt"
		case "neustart":
			what = "Der Tunnel wird neu gestartet"
		}
		return "laeuft", what + ": " + v.Job.StepText
	case v.Art == "fehlt":
		if v.TunnelKnown || v.Running != "" {
			return "hinweis", "cloudflared läuft, wird vom PDH nicht verwaltet."
		}
		return "fehlt", "cloudflared ist nicht installiert – Einrichtung siehe Anleitung unten."
	case v.Cluster:
		return "hinweis", firstNonEmpty(v.Reason, "Im Verbund kommt das cloudflared-Update mit einer späteren Version.")
	case v.SelfUpdate:
		return "hinweis", v.TimerMsg
	case v.ForeignBinary:
		return "hinweis", "Hier läuft ein anderes Programm als das installierte cloudflared – das PDH aktualisiert es nicht."
	case !v.Available:
		return "hinweis", firstNonEmpty(v.Reason, "Das PDH kann cloudflared hier nicht aktualisieren.")
	case v.Broken:
		return "gestoert", "Tunnel gestört – er hat keine Verbindung."
	case v.Failed != nil && v.Newer:
		when := ""
		if v.Failed.At != "" {
			when = " (" + v.Failed.At + ")"
		}
		return "gescheitert", v.Failed.Version + " gescheitert" + when + ": " + v.Failed.Reason
	case v.Newer:
		return "neu", v.Latest + " verfügbar"
	case v.CheckedAt == "":
		return "ungeprueft", "Noch nicht geprüft."
	}
	return "aktuell", "aktuell"
}

// ── Routen ────────────────────────────────────────────────────────────────

func (h *Handler) cfdForbidden(w http.ResponseWriter, r *http.Request) {
	http.Error(w, tr(h.requestLang(r), "Keine Berechtigung"), http.StatusForbidden)
}

// cfdRender antwortet mit der Karte; notice (optional) steht darin.
func (h *Handler) cfdRender(w http.ResponseWriter, r *http.Request, notice, kind string) {
	v := h.cloudflaredViewFor(r.Context(), r)
	v.Notice, v.NoticeKind = notice, kind
	h.renderFragment(w, "cloudflared-card", v)
}

// CloudflaredCardWeb: GET /admin/server-config/cloudflared/card
func (h *Handler) CloudflaredCardWeb(w http.ResponseWriter, r *http.Request) {
	if !h.canServerConfig(r) {
		h.cfdForbidden(w, r)
		return
	}
	h.cfdRender(w, r, "", "")
}

// cfdByName: Name des Benutzers für das Protokoll des Agenten.
func cfdByName(r *http.Request) string {
	u := getUser(r)
	if n := strings.TrimSpace(u.FirstName + " " + u.LastName); n != "" {
		return n
	}
	return u.ID
}

type cfdAgentReply struct {
	OK      bool            `json:"ok"`
	Confirm bool            `json:"confirm"`
	Error   string          `json:"error"`
	Reason  string          `json:"reason"`
	Job     json.RawMessage `json:"job"`
}

// cfdCall ruft den Agenten mit langer Frist; ok=false: Antwort (Notice) steht schon da.
func (h *Handler) cfdCall(w http.ResponseWriter, r *http.Request, path string, body any) (code int, rep cfdAgentReply, raw []byte, ok bool) {
	ctx, cancel := context.WithTimeout(r.Context(), cfdActionTimeout)
	defer cancel()
	code, raw, err := h.agentRaw(ctx, http.MethodPost, path, body)
	if err != nil {
		componentLog("cloudflared").Warn().Err(err).Str("pfad", path).Msg("update-agent antwortet nicht")
		msg := cfdAgentGone
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			cfdJobSeen.Store(time.Now().Unix())
			v := h.cloudflaredViewFor(r.Context(), r)
			v.Notice, v.NoticeKind, v.Polling = cfdLateMsg, "warn", true
			h.renderFragment(w, "cloudflared-card", v)
			return 0, rep, nil, false
		}
		h.cfdRender(w, r, msg, "error")
		return 0, rep, nil, false
	}
	if code == http.StatusNotFound {
		h.cfdRender(w, r, cfdAgentOld, "error")
		return code, rep, raw, false
	}
	_ = json.Unmarshal(raw, &rep)
	return code, rep, raw, true
}

func cfdAgentError(code int, rep cfdAgentReply) string {
	if s := strings.TrimSpace(rep.Error); s != "" {
		return cfdWebRedact(s)
	}
	return "Der Update-Agent hat die Anfrage abgelehnt (HTTP " + strconv.Itoa(code) + ")."
}

// CloudflaredCheckWeb: POST /admin/server-config/cloudflared/check
func (h *Handler) CloudflaredCheckWeb(w http.ResponseWriter, r *http.Request) {
	if !h.cfdMayAct(r) {
		h.cfdForbidden(w, r)
		return
	}
	if !h.driveAgentConfigured() {
		h.cfdRender(w, r, cfdNoAgentMsg, "error")
		return
	}
	componentLog("cloudflared").Info().Str("user", getUser(r).ID).Str("aktion", "check").Msg("cloudflared-knopf")
	code, rep, raw, ok := h.cfdCall(w, r, "/v1/cloudflared/check", struct{}{})
	if !ok {
		return
	}
	if code != http.StatusOK {
		h.cfdRender(w, r, cfdAgentError(code, rep), "error")
		return
	}
	var st cfdAgentStatus
	_ = json.Unmarshal(raw, &st)
	if hint := cfdWebRedact(strings.TrimSpace(st.Hint)); hint != "" {
		h.cfdRender(w, r, hint, "warn")
		return
	}
	h.cfdRender(w, r, "Geprüft.", "ok")
}

func (h *Handler) cfdAct(w http.ResponseWriter, r *http.Request, action, path, started string) {
	if !h.cfdMayAct(r) {
		h.cfdForbidden(w, r)
		return
	}
	if !h.driveAgentConfigured() {
		h.cfdRender(w, r, cfdNoAgentMsg, "error")
		return
	}
	_ = r.ParseForm()
	version := ""
	if action == cfdActInstall || action == cfdActRollback { // beim Zurücksetzen: die Vorgängerversion, die die Karte zeigte
		version = strings.TrimSpace(r.FormValue("version"))
		if !cfdVersionRe.MatchString(version) {
			h.cfdRender(w, r, "Die Version fehlt oder ist ungültig – bitte die Karte neu laden.", "error")
			return
		}
	}
	uid := getUser(r).ID
	force := r.FormValue("force") == "1" && cfdAskConsume(uid, action, version, r.FormValue("token"))
	componentLog("cloudflared").Info().Str("user", uid).Str("aktion", action).Str("version", version).Bool("force", force).Msg("cloudflared-knopf")
	body := map[string]any{"force": force, "by": cfdByName(r)}
	if action == cfdActInstall || action == cfdActRollback {
		body["version"] = version
	}
	code, rep, _, ok := h.cfdCall(w, r, path, body)
	if !ok {
		return
	}
	switch {
	case code == http.StatusOK && rep.OK:
		h.cfdRender(w, r, started, "ok")
	case code == http.StatusConflict && rep.Confirm && !force:
		cfdAskPut(uid, cfdAgentError(code, rep), action, version)
		h.cfdRender(w, r, "", "")
	default:
		h.cfdRender(w, r, cfdAgentError(code, rep), "error")
	}
}

// CloudflaredInstallWeb: POST /admin/server-config/cloudflared/install (version, force, token)
func (h *Handler) CloudflaredInstallWeb(w http.ResponseWriter, r *http.Request) {
	h.cfdAct(w, r, cfdActInstall, "/v1/cloudflared/job/start", "Die Aktualisierung wurde gestartet.")
}

// CloudflaredRollbackWeb: POST /admin/server-config/cloudflared/rollback
func (h *Handler) CloudflaredRollbackWeb(w http.ResponseWriter, r *http.Request) {
	h.cfdAct(w, r, cfdActRollback, "/v1/cloudflared/rollback", "Das Zurücksetzen wurde gestartet.")
}

// CloudflaredRestartWeb: POST /admin/server-config/cloudflared/restart
func (h *Handler) CloudflaredRestartWeb(w http.ResponseWriter, r *http.Request) {
	h.cfdAct(w, r, cfdActRestart, "/v1/cloudflared/restart", "Der Neustart des Tunnels wurde gestartet.")
}

// CloudflaredAskCancelWeb: POST /admin/server-config/cloudflared/ask-cancel (token) – „Abbrechen“ in der
// Rückfrage verwirft sie auch hier, damit sie beim nächsten Laden der Karte nicht wiederkommt. Ein falscher
// Token verwirft nichts.
func (h *Handler) CloudflaredAskCancelWeb(w http.ResponseWriter, r *http.Request) {
	if !h.cfdMayAct(r) {
		h.cfdForbidden(w, r)
		return
	}
	_ = r.ParseForm()
	updateAskConsume(cfdAskPrefix+getUser(r).ID, r.FormValue("token"))
	h.cfdRender(w, r, "", "")
}

// CloudflaredAbortWeb: POST /admin/server-config/cloudflared/abort
func (h *Handler) CloudflaredAbortWeb(w http.ResponseWriter, r *http.Request) {
	if !h.cfdMayAbort(r) {
		h.cfdForbidden(w, r)
		return
	}
	if !h.driveAgentConfigured() {
		h.cfdRender(w, r, cfdNoAgentMsg, "error")
		return
	}
	componentLog("cloudflared").Info().Str("user", getUser(r).ID).Str("aktion", "abort").Msg("cloudflared-knopf")
	code, rep, _, ok := h.cfdCall(w, r, "/v1/cloudflared/job/abort", map[string]any{"by": cfdByName(r)})
	if !ok {
		return
	}
	switch {
	case code == http.StatusOK && rep.OK:
		h.cfdRender(w, r, "Der Abbruch wurde gemeldet.", "ok")
	case rep.Reason == "kein_auftrag":
		h.cfdRender(w, r, "Es läuft kein Auftrag mehr.", "warn")
	case rep.Reason == "zu_spaet":
		h.cfdRender(w, r, "Das Einspielen läuft bereits – Abbruch nicht mehr möglich.", "warn")
	default:
		h.cfdRender(w, r, cfdAgentError(code, rep), "error")
	}
}

// cfdWebSkipSp überspringt ab j Leerraum als ganze Zeichen (unicode.IsSpace); Zeilenumbrüche nur mit nl.
func cfdWebSkipSp(s string, j int, nl bool) int {
	for j < len(s) {
		r, w := utf8.DecodeRuneInString(s[j:])
		if !unicode.IsSpace(r) || (!nl && (r == '\n' || r == '\r')) {
			break
		}
		j += w
	}
	return j
}

// cfdWebKeyAt: steht ab j ein Token-Schlüssel? Nur das, was der Parser selbst schwärzt: --token (danach Leerraum, =
// oder Ende), ein Bezeichner mit "token" (ohne Groß-/Kleinschreibung) oder TUNNEL_TOKEN, dann optionaler
// Leerraum und : oder =. Alles andere in der Folgezeile ist der Wert.
func cfdWebKeyAt(s string, j int) bool {
	n := len(s)
	if j+7 <= n && s[j] == '-' && s[j+1] == '-' && strings.EqualFold(s[j+2:j+7], "token") {
		if j+7 == n || s[j+7] == '=' {
			return true
		}
		r, _ := utf8.DecodeRuneInString(s[j+7:])
		return unicode.IsSpace(r) || r == utf8.RuneError
	}
	if j < n && (s[j] == '"' || s[j] == '\'') {
		j++
	}
	st := j
	for j < n && (cfdWebAlnum(s[j]) || s[j] == '_' || s[j] == '.' || s[j] == '-') {
		j++
	}
	if j == st || !strings.Contains(strings.ToLower(s[st:j]), "token") {
		return false
	}
	for j < n && (s[j] == '"' || s[j] == '\'') {
		j++
	}
	j = cfdWebSkipSp(s, j, false)
	return j < n && (s[j] == ':' || s[j] == '=')
}
