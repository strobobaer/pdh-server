package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Server-Einstellungen → Reiter „Cloudflare-Tunnel“ → Karte „Zusatzdienste und Updates“: Grafana, code-server,
// n8n, pgAdmin, Ollama und weitere Dienste auf diesem Server. Stand zeigen, prüfen, aktualisieren, zurück,
// Schalter „automatisch im Wartungsfenster“. Ausgeführt vom Update-Agenten (cmd/update-agent/svc_api.go).
// Die Karte sieht, wer die Server-Einstellungen öffnen darf; jede Aktion verlangt zusätzlich das Recht
// system.service_update überall (Gate-Regeln und Handler). Aufbau wie cloudflared_update.go; die Karte ist ein
// htmx-Baustein (Fragment „service-update-card“), Texte nur deutsch wie der übrige Reiter. Der Agent nennt
// nie Inhalte von Compose- oder .env-Dateien; das PDH reicht nur Dienstname, Image-Angabe und Versionen durch.

const permServiceUpdate = "system.service_update"

// Zeichen, die Dienstnamen und Versionen haben dürfen (der Agent prüft noch einmal gegen seine eigene Liste).
var (
	svuKeyRe     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,80}$`)
	svuVersionRe = regexp.MustCompile(`^(?:[A-Za-z0-9][A-Za-z0-9._+-]{0,60}|digest:[0-9a-f]{6,64})$`)
)

const (
	svuAskPrefix   = "svc:"
	svuNoRightHint = "Das darf, wer das Recht ‚Zusatzdienste aktualisieren‘ hat."
	svuLateMsg     = "Der Auftrag läuft noch – Stand wird nachgeladen."
	svuStaleMsg    = "Stand gerade nicht lesbar – wird nachgeladen."
)

// Aktionen der Karte (zugleich der letzte Teil der Adresse).
const (
	svuActStart    = "start"
	svuActRollback = "rollback"
)

// svuJobSeen: wann die Karte zuletzt einen laufenden Auftrag gesehen hat (Unix-Sekunden, 0 = keinen).
var svuJobSeen atomic.Int64

func svuJobRecent() bool {
	t := svuJobSeen.Load()
	return t > 0 && time.Since(time.Unix(t, 0)) < cfdJobSeenTTL
}

// ── Antwort des Agenten (GET /v1/services/status) ─────────────────────────

type svuAgentFailed struct {
	Version string    `json:"version"`
	Reason  string    `json:"reason"`
	At      time.Time `json:"at"`
}

type svuAgentLastRun struct {
	ID      string    `json:"id"`
	Kind    string    `json:"kind"`
	From    string    `json:"from"`
	To      string    `json:"to"`
	Outcome string    `json:"outcome"`
	Message string    `json:"message"`
	At      time.Time `json:"at"`
	OK      bool      `json:"ok"`
	Source  string    `json:"source"`
}

type svuAgentItem struct {
	Key         string           `json:"key"`
	Title       string           `json:"title"`
	Art         string           `json:"art"`
	Reason      string           `json:"reason"`
	Image       string           `json:"image"`
	Running     bool             `json:"running"`
	Installed   string           `json:"installed"`
	ProgVersion string           `json:"prog_version"`
	Latest      string           `json:"latest"`
	LatestAt    time.Time        `json:"latest_at"`
	Target      string           `json:"target"`
	AutoTarget  string           `json:"auto_target"`
	Moving      bool             `json:"moving"`
	Major       bool             `json:"major"`
	State       string           `json:"state"`
	Auto        bool             `json:"auto"`
	AutoAt      time.Time        `json:"auto_at"`
	Waiting     bool             `json:"waiting"`
	Failed      *svuAgentFailed  `json:"failed"`
	Previous    string           `json:"previous"`
	CheckedAt   time.Time        `json:"checked_at"`
	CheckErr    string           `json:"check_err"`
	LastRun     *svuAgentLastRun `json:"last_run"`
}

type svuAgentJob struct {
	ID        string    `json:"id"`
	Kind      string    `json:"kind"`
	Service   string    `json:"service"`
	Title     string    `json:"title"`
	Step      string    `json:"step"`
	StepText  string    `json:"step_text"`
	From      string    `json:"from"`
	To        string    `json:"to"`
	StartedAt time.Time `json:"started_at"`
}

// svuAgentStatus: Spiegel von svcStatusResp des Agenten, nur die gelesenen Felder.
type svuAgentStatus struct {
	OK        bool             `json:"ok"`
	Available bool             `json:"available"`
	Cluster   bool             `json:"cluster"`
	Docker    bool             `json:"docker"`
	Reason    string           `json:"reason"`
	Items     []svuAgentItem   `json:"items"`
	Job       *svuAgentJob     `json:"job"`
	LastRun   *svuAgentLastRun `json:"last_run"`
	Broken    []string         `json:"broken"`
	Newer     int              `json:"newer"`
	Err       string           `json:"err"`
	CheckedAt time.Time        `json:"checked_at"`
	Hint      string           `json:"hint"` // nur bei POST /check
}

// ── Ansichtsdaten ─────────────────────────────────────────────────────────

type svuLastRunView struct {
	Outcome, Message, At, From, To, Source string
	OK                                     bool
}

type svuFailedView struct{ Version, Reason, At string }

// svuItem: eine Zeile der Karte.
type svuItem struct {
	Key, Title, Art, ArtText, Reason, Image, Installed, ProgVersion, Latest, LatestAt string
	Target, TargetText, State, StateText, Kind, Previous, CheckedAt, CheckErr, AutoAt string
	Running, Moving, Major, Auto, Waiting                                             bool
	CanUpdate, CanRollback, CanAuto                                                   bool
	Failed                                                                            *svuFailedView
	LastRun                                                                           *svuLastRunView
	Busy                                                                              bool // für diesen Dienst läuft ein Auftrag
}

type svuJobView struct {
	Kind, Title, StepText, From, To, Since string
}

// svuView: Daten der Karte.
type svuView struct {
	CanAct, Available, Docker, Cluster bool
	Err, Reason, CheckedAt, Notice     string
	NoticeKind, NoRightHint            string
	State, StateText, StateKind        string // Gesamtzustand der Karte
	Items                              []svuItem
	Job                                *svuJobView
	LastRun                            *svuLastRunView
	Broken                             []string
	Newer                              int

	// Rückfrage des Agenten („Trotzdem fortfahren?“), gemerkt je Benutzer
	Ask, AskToken, AskAction, AskService, AskVersion string

	Lang    string // Sprache der Person (Übersetzung der Kartentexte)
	Polling bool
	Gone    bool   // der Agent fehlt, antwortet nicht oder ist zu alt
	errKind string // kein-agent | agent-weg | agent-alt
}

const svcArtReportOnWeb = "nur-melden"

// Language: Sprache für renderFragment (bindLang).
func (v *svuView) Language() string {
	if v == nil || v.Lang == "" {
		return defaultLang
	}
	return v.Lang
}

func svuArtText(art string) string {
	switch art {
	case "pdh-script":
		return "vom PDH eingerichtet"
	case "compose":
		return "Docker Compose"
	case "binary":
		return "Programm"
	case svcArtReportOnWeb:
		return "nur Anzeige"
	}
	return art
}

func svuShowTime(t time.Time, layout string) string { return cfdShowTime(t, layout) }

// svuMayAct: prüfen, aktualisieren, zurück, Schalter – Server-Einstellungen und das Recht „Zusatzdienste
// aktualisieren“, beide überall (das Update betrifft den ganzen Server).
func (h *Handler) svuMayAct(r *http.Request) bool {
	return coreOpen(r) && h.canServerConfig(r) && h.osEverywhere(r, permServiceUpdate)
}

// ── Rückfrage ─────────────────────────────────────────────────────────────

func svuAskPut(userID, reason, action, service, version string) {
	updateAskPut(svuAskPrefix+userID, reason, []string{action, service, version})
}

// svuAskConsume: gilt der Token für genau diese Aktion, diesen Dienst und diese Version? Erst prüfen, dann
// verbrauchen – ein falscher Versuch verbraucht die Rückfrage nicht.
func svuAskConsume(userID, action, service, version, token string) bool {
	a, ok := updateAskGet(svuAskPrefix + userID)
	if !ok || len(a.Hints) != 3 || a.Hints[0] != action || a.Hints[1] != service || a.Hints[2] != version || token == "" || a.Token != token {
		return false
	}
	return updateAskConsume(svuAskPrefix+userID, token)
}

// ── Karte zusammenstellen ─────────────────────────────────────────────────

// svuStateText: Satz und Farbe je Zustand eines Dienstes.
func svuStateText(it *svuAgentItem) (text, kind string) {
	switch it.State {
	case "laeuft":
		return "wird aktualisiert", "info"
	case "aktuell":
		return "aktuell", "ok"
	case "neu":
		return "Update verfügbar", "warn"
	case "hauptversion":
		return "Hauptversion verfügbar – Hinweise des Herstellers lesen", "warn"
	case "gescheitert":
		return "Update gescheitert", "err"
	case "gestoert":
		return "gestört – läuft nicht richtig", "err"
	case "gestoppt":
		return "angehalten", "warn"
	case svcArtReportOnWeb:
		return "nur Anzeige", "info"
	}
	return "noch nicht geprüft", "warn"
}

// suvNewerText: die Zeile „Neueste“ eines Dienstes.
func svuTargetText(it *svuAgentItem) string {
	if it.Moving || strings.HasPrefix(it.Target, "digest:") {
		return it.Latest
	}
	return it.Target
}

// svuViewFor stellt die Karte zusammen. Fehler des Agenten stehen in Err – die Karte rendert immer.
func (h *Handler) svuViewFor(ctx context.Context, r *http.Request) *svuView {
	v := &svuView{CanAct: h.svuMayAct(r), NoRightHint: tr(h.requestLang(r), svuNoRightHint), Lang: h.requestLang(r)}
	defer func() { v.Gone = v.errKind != ""; v.State, v.StateText, v.StateKind = svuCardState(v) }()
	if !h.driveAgentConfigured() {
		v.Err, v.errKind = cfdNoAgentMsg, "kein-agent"
		return v
	}
	ctx, cancel := context.WithTimeout(ctx, cfdStatusTimeout)
	defer cancel()
	code, body, err := h.agentRaw(ctx, http.MethodGet, "/v1/services/status", nil)
	if err != nil {
		componentLog("zusatzdienste").Warn().Err(err).Msg("update-agent antwortet nicht (status)")
		v.Err, v.errKind = cfdAgentGone, "agent-weg"
		v.stale()
		return v
	}
	if code == http.StatusNotFound {
		v.Err, v.errKind = cfdAgentOld, "agent-alt"
		return v
	}
	var st svuAgentStatus
	if code != http.StatusOK || json.Unmarshal(body, &st) != nil {
		componentLog("zusatzdienste").Warn().Int("status", code).Msg("update-agent: status nicht lesbar")
		v.Err, v.errKind = cfdAgentGone, "agent-weg"
		v.stale()
		return v
	}
	h.svuFill(v, &st)
	if v.Job != nil {
		svuJobSeen.Store(time.Now().Unix())
		v.Polling = true
	} else {
		svuJobSeen.Store(0)
	}
	if uid := getUser(r).ID; uid != "" && v.Job == nil { // während eines Auftrags gibt es nichts zu bestätigen
		if a, ok := updateAskGet(svuAskPrefix + uid); ok && len(a.Hints) == 3 {
			v.Ask, v.AskToken, v.AskAction, v.AskService, v.AskVersion = a.Reason, a.Token, a.Hints[0], a.Hints[1], a.Hints[2]
		}
	}
	return v
}

func (v *svuView) stale() {
	if svuJobRecent() {
		v.Err, v.Polling = svuStaleMsg, true
	}
}

func svuLastRunOf(lr *svuAgentLastRun) *svuLastRunView {
	if lr == nil || lr.At.IsZero() {
		return nil
	}
	return &svuLastRunView{Outcome: lr.Outcome, Message: lr.Message, At: svuShowTime(lr.At, "02.01.2006 15:04"), From: lr.From, To: lr.To, Source: lr.Source, OK: lr.OK}
}

func (h *Handler) svuFill(v *svuView, st *svuAgentStatus) {
	v.Available, v.Docker, v.Cluster, v.Reason = st.Available, st.Docker, st.Cluster, st.Reason
	v.Broken, v.Newer = st.Broken, st.Newer
	v.CheckedAt = svuShowTime(st.CheckedAt, "02.01.2006 15:04")
	if st.Err != "" {
		v.Err = st.Err
	}
	if j := st.Job; j != nil {
		since := ""
		if !j.StartedAt.IsZero() {
			since = svuShowTime(j.StartedAt, "15:04")
		}
		v.Job = &svuJobView{Kind: j.Kind, Title: j.Title, StepText: j.StepText, From: j.From, To: j.To, Since: since}
	}
	v.LastRun = svuLastRunOf(st.LastRun)
	for i := range st.Items {
		a := &st.Items[i]
		it := svuItem{Key: a.Key, Title: a.Title, Art: a.Art, ArtText: svuArtText(a.Art), Reason: a.Reason, Image: a.Image,
			Running: a.Running, Installed: a.Installed, ProgVersion: a.ProgVersion, Latest: a.Latest,
			LatestAt: svuShowTime(a.LatestAt, "02.01.2006"), Target: a.Target, TargetText: svuTargetText(a), State: a.State,
			Moving: a.Moving, Major: a.Major, Auto: a.Auto, Waiting: a.Waiting, Previous: a.Previous,
			CheckedAt: svuShowTime(a.CheckedAt, "02.01.2006 15:04"), CheckErr: a.CheckErr, AutoAt: svuShowTime(a.AutoAt, "02.01.2006")}
		it.StateText, it.Kind = svuStateText(a)
		it.Busy = v.Job != nil
		it.CanAuto = a.Art != svcArtReportOnWeb && v.Available
		it.CanUpdate = v.Available && v.Job == nil && a.Art != svcArtReportOnWeb && a.Target != "" &&
			(a.State == "neu" || a.State == "hauptversion" || a.State == "gescheitert")
		it.CanRollback = v.Available && v.Job == nil && a.Art != svcArtReportOnWeb && a.Previous != ""
		if a.Failed != nil {
			it.Failed = &svuFailedView{Version: a.Failed.Version, Reason: a.Failed.Reason, At: svuShowTime(a.Failed.At, "02.01.2006 15:04")}
		}
		it.LastRun = svuLastRunOf(a.LastRun)
		v.Items = append(v.Items, it)
	}
}

// svuCardState: der eine Zustand der Karte und sein Satz.
func svuCardState(v *svuView) (state, text, kind string) {
	switch {
	case v.errKind != "":
		return v.errKind, v.Err, "warn"
	case v.Docker:
		return "docker", firstNonEmpty(v.Reason, "Im Docker-Betrieb nicht verfügbar."), "info"
	case v.Job != nil:
		verb, name := " wird aktualisiert", firstNonEmpty(v.Job.Title, "Ein Dienst")
		if v.Job.Kind == "rollback" {
			verb = " wird zurückgesetzt"
		}
		what := name + verb
		return "laeuft", what + ": " + v.Job.StepText, "info"
	case v.Cluster:
		return "hinweis", firstNonEmpty(v.Reason, "Im Verbund kommt das Update der Zusatzdienste mit einer späteren Version."), "info"
	case !v.Available:
		return "hinweis", firstNonEmpty(v.Reason, "Das PDH kann die Zusatzdienste hier nicht aktualisieren."), "warn"
	case v.Err != "":
		return "fehler", v.Err, "warn"
	case len(v.Broken) > 0:
		return "gestoert", "Gestört nach einem Update: " + strings.Join(v.Broken, ", "), "err"
	case len(v.Items) == 0:
		return "leer", "Auf diesem Server wurden keine Zusatzdienste gefunden.", "info"
	case v.Newer > 0:
		if v.Newer == 1 {
			return "neu", "Für 1 Dienst ist ein Update verfügbar.", "warn"
		}
		return "neu", "Für " + itoa(v.Newer) + " Dienste sind Updates verfügbar.", "warn"
	case v.CheckedAt == "":
		return "ungeprueft", "Noch nicht geprüft.", "warn"
	}
	return "aktuell", "Alle Dienste sind aktuell.", "ok"
}

// ── Routen ────────────────────────────────────────────────────────────────

func (h *Handler) svuForbidden(w http.ResponseWriter, r *http.Request) {
	http.Error(w, tr(h.requestLang(r), "Keine Berechtigung"), http.StatusForbidden)
}

func (h *Handler) svuRender(w http.ResponseWriter, r *http.Request, notice, kind string) {
	v := h.svuViewFor(r.Context(), r)
	v.Notice, v.NoticeKind = notice, kind
	h.renderFragment(w, "service-update-card", v)
}

// ServiceUpdateCardWeb: GET /admin/server-config/services/card
func (h *Handler) ServiceUpdateCardWeb(w http.ResponseWriter, r *http.Request) {
	if !h.svuMayAct(r) {
		// Ohne das Recht gibt es die Karte nicht: leere Antwort, htmx entfernt den Platzhalter.
		w.WriteHeader(http.StatusOK)
		return
	}
	h.svuRender(w, r, "", "")
}

type svuAgentReply struct {
	OK      bool            `json:"ok"`
	Confirm bool            `json:"confirm"`
	Error   string          `json:"error"`
	Reason  string          `json:"reason"`
	Token   string          `json:"token"` // Einmal-Token der Rückfrage des Agenten (gebunden an Dienst und Ziel)
	Job     json.RawMessage `json:"job"`
}

// svuAgentToks: Einmal-Token des Agenten zur Rückfrage der Web-Seite (Schlüssel = Token der Web-Rückfrage).
// Ohne dieses Token nimmt der Agent „force“ nicht an.
var svuAgentToks sync.Map

// svuCall ruft den Agenten mit langer Frist; ok=false: die Antwort steht schon da.
func (h *Handler) svuCall(w http.ResponseWriter, r *http.Request, path string, body any) (code int, rep svuAgentReply, raw []byte, ok bool) {
	ctx, cancel := context.WithTimeout(r.Context(), cfdActionTimeout)
	defer cancel()
	code, raw, err := h.agentRaw(ctx, http.MethodPost, path, body)
	if err != nil {
		componentLog("zusatzdienste").Warn().Err(err).Str("pfad", path).Msg("update-agent antwortet nicht")
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			svuJobSeen.Store(time.Now().Unix())
			v := h.svuViewFor(r.Context(), r)
			v.Notice, v.NoticeKind, v.Polling = svuLateMsg, "warn", true
			h.renderFragment(w, "service-update-card", v)
			return 0, rep, nil, false
		}
		h.svuRender(w, r, cfdAgentGone, "error")
		return 0, rep, nil, false
	}
	if code == http.StatusNotFound {
		h.svuRender(w, r, cfdAgentOld, "error")
		return code, rep, raw, false
	}
	_ = json.Unmarshal(raw, &rep)
	return code, rep, raw, true
}

func svuAgentError(code int, rep svuAgentReply) string {
	if s := strings.TrimSpace(rep.Error); s != "" {
		return s
	}
	return "Der Update-Agent hat die Anfrage abgelehnt (HTTP " + itoa(code) + ")."
}

// ServiceUpdateCheckWeb: POST /admin/server-config/services/check
func (h *Handler) ServiceUpdateCheckWeb(w http.ResponseWriter, r *http.Request) {
	if h.refuseForeignSite(w, r) {
		return
	}
	if !h.svuMayAct(r) {
		h.svuForbidden(w, r)
		return
	}
	if !h.driveAgentConfigured() {
		h.svuRender(w, r, cfdNoAgentMsg, "error")
		return
	}
	componentLog("zusatzdienste").Info().Str("user", getUser(r).ID).Str("aktion", "check").Msg("zusatzdienste-knopf")
	code, rep, raw, ok := h.svuCall(w, r, "/v1/services/check", struct{}{})
	if !ok {
		return
	}
	if code != http.StatusOK {
		h.svuRender(w, r, svuAgentError(code, rep), "error")
		return
	}
	var st svuAgentStatus
	_ = json.Unmarshal(raw, &st)
	if hint := strings.TrimSpace(st.Hint); hint != "" {
		h.svuRender(w, r, hint, "warn")
		return
	}
	h.svuRender(w, r, "Geprüft.", "ok")
}

// svuAct: Aktualisieren oder Zurücksetzen eines Dienstes.
func (h *Handler) svuAct(w http.ResponseWriter, r *http.Request, action, path, started string) {
	if h.refuseForeignSite(w, r) {
		return
	}
	if !h.svuMayAct(r) {
		h.svuForbidden(w, r)
		return
	}
	if !h.driveAgentConfigured() {
		h.svuRender(w, r, cfdNoAgentMsg, "error")
		return
	}
	_ = r.ParseForm()
	service, version := strings.TrimSpace(r.FormValue("service")), strings.TrimSpace(r.FormValue("version"))
	if !svuKeyRe.MatchString(service) || !svuVersionRe.MatchString(version) {
		h.svuRender(w, r, "Der Dienst oder die Version fehlt oder ist ungültig – bitte die Karte neu laden.", "error")
		return
	}
	uid := getUser(r).ID
	force := r.FormValue("force") == "1" && svuAskConsume(uid, action, service, version, r.FormValue("token"))
	agentTok := ""
	if force {
		if v, ok := svuAgentToks.LoadAndDelete(r.FormValue("token")); ok {
			agentTok, _ = v.(string)
		}
	}
	if force && agentTok == "" {
		force = false // ohne das Token des Agenten gibt es keine Bestätigung
	}
	componentLog("zusatzdienste").Info().Str("user", uid).Str("aktion", action).Str("dienst", service).Str("version", version).Bool("force", force).Msg("zusatzdienste-knopf")
	code, rep, _, ok := h.svuCall(w, r, path, map[string]any{"service": service, "version": version, "force": force, "token": agentTok, "by": cfdByName(r)})
	if !ok {
		return
	}
	switch {
	case code == http.StatusOK && rep.OK:
		h.svuRender(w, r, started, "ok")
	case code == http.StatusConflict && rep.Confirm && !force:
		svuAskPut(uid, svuAgentError(code, rep), action, service, version)
		if ask, ok := updateAskGet(svuAskPrefix + uid); ok && rep.Token != "" {
			svuAgentToks.Store(ask.Token, rep.Token)
		}
		h.svuRender(w, r, "", "")
	default:
		h.svuRender(w, r, svuAgentError(code, rep), "error")
	}
}

// ServiceUpdateStartWeb: POST /admin/server-config/services/start (service, version, force, token)
func (h *Handler) ServiceUpdateStartWeb(w http.ResponseWriter, r *http.Request) {
	h.svuAct(w, r, svuActStart, "/v1/services/job/start", "Die Aktualisierung wurde gestartet.")
}

// ServiceUpdateRollbackWeb: POST /admin/server-config/services/rollback (service, version, force, token)
func (h *Handler) ServiceUpdateRollbackWeb(w http.ResponseWriter, r *http.Request) {
	h.svuAct(w, r, svuActRollback, "/v1/services/rollback", "Das Zurücksetzen wurde gestartet.")
}

// ServiceUpdateAutoWeb: POST /admin/server-config/services/auto (service, auto=1|0)
func (h *Handler) ServiceUpdateAutoWeb(w http.ResponseWriter, r *http.Request) {
	if h.refuseForeignSite(w, r) {
		return
	}
	if !h.svuMayAct(r) {
		h.svuForbidden(w, r)
		return
	}
	if !h.driveAgentConfigured() {
		h.svuRender(w, r, cfdNoAgentMsg, "error")
		return
	}
	_ = r.ParseForm()
	service := strings.TrimSpace(r.FormValue("service"))
	if !svuKeyRe.MatchString(service) {
		h.svuRender(w, r, "Der Dienst fehlt oder ist ungültig – bitte die Karte neu laden.", "error")
		return
	}
	on := r.FormValue("auto") == "1"
	componentLog("zusatzdienste").Info().Str("user", getUser(r).ID).Str("aktion", "auto").Str("dienst", service).Bool("an", on).Msg("zusatzdienste-knopf")
	code, rep, _, ok := h.svuCall(w, r, "/v1/services/auto", map[string]any{"service": service, "auto": on, "by": cfdByName(r)})
	if !ok {
		return
	}
	if code != http.StatusOK || !rep.OK {
		h.svuRender(w, r, svuAgentError(code, rep), "error")
		return
	}
	if on {
		h.svuRender(w, r, "Automatisch im Wartungsfenster: an.", "ok")
		return
	}
	h.svuRender(w, r, "Automatisch im Wartungsfenster: aus.", "ok")
}

// ServiceUpdateAskCancelWeb: POST /admin/server-config/services/ask-cancel (token) – „Abbrechen“ in der
// Rückfrage verwirft sie auch hier. Ein falscher Token verwirft nichts.
func (h *Handler) ServiceUpdateAskCancelWeb(w http.ResponseWriter, r *http.Request) {
	if h.refuseForeignSite(w, r) {
		return
	}
	if !h.svuMayAct(r) {
		h.svuForbidden(w, r)
		return
	}
	_ = r.ParseForm()
	updateAskConsume(svuAskPrefix+getUser(r).ID, r.FormValue("token"))
	h.svuRender(w, r, "", "")
}
