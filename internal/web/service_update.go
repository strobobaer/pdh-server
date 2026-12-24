package web

import (
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"strings"
	"time"
)

// Server-Einstellungen → Reiter „Cloudflare-Tunnel“ → Karte „Zusatzdienste und Updates“: Grafana, code-server,
// n8n, pgAdmin, Ollama und weitere Dienste auf diesem Server. Die Karte zeigt, was läuft und welche Version die neueste
// ist. Für Grafana, code-server, n8n und pgAdmin aktualisiert der Update-Agent selbst (Knopf „Jetzt aktualisieren“ und
// Haken „beim PDH-Update mit aktualisieren“, cmd/update-agent/svc_job.go): Daten sichern, Image tauschen, prüfen, bei
// einem Fehler selbst zurück. Das Ziel bestimmt allein der Agent – die Anfrage trägt nur den Dienstnamen, das gezeigte
// Ziel (zum Vergleich) und die Bestätigung. Alle anderen Dienste und der Verbund bleiben bei der Meldung mit fertigem
// Befehl zum Kopieren.
// Die Karte sieht, wer die Server-Einstellungen öffnen darf und das Recht system.service_update überall hat; Knopf und
// Haken verlangen zusätzlich system.service_update_run (überall). Aufbau wie cloudflared_update.go; die Karte ist ein
// htmx-Baustein (Fragment „service-update-card“). Der Agent nennt nie Inhalte von Compose- oder .env-Dateien; das PDH
// reicht nur Dienstname, Image-Angabe, Versionen, feste Texte und die fertigen Befehle durch.

const (
	permServiceUpdate    = "system.service_update"
	permServiceUpdateRun = "system.service_update_run"
)

const (
	svuNoRightHint = "Das darf, wer das Recht ‚Updates der Zusatzdienste sehen‘ hat."
	svuStaleMsg    = "Stand gerade nicht lesbar – wird nachgeladen."
	svuHelpLink    = "/help#hb-svc-von-hand"
)

// ── Antwort des Agenten (GET /v1/services/status) ─────────────────────────

type svuAgentStep struct {
	Label    string `json:"label"`
	Cmd      string `json:"cmd"`
	Text     string `json:"text"`
	Optional bool   `json:"optional"`
	Manual   bool   `json:"manual"`
}

type svuAgentItem struct {
	Key         string         `json:"key"`
	Title       string         `json:"title"`
	Art         string         `json:"art"`
	Reason      string         `json:"reason"`
	Image       string         `json:"image"`
	Running     bool           `json:"running"`
	Installed   string         `json:"installed"`
	ProgVersion string         `json:"prog_version"`
	Latest      string         `json:"latest"`
	LatestAt    time.Time      `json:"latest_at"`
	Target      string         `json:"target"`
	Moving      bool           `json:"moving"`
	Major       bool           `json:"major"`
	State       string         `json:"state"`
	CheckedAt   time.Time      `json:"checked_at"`
	CheckErr    string         `json:"check_err"`
	Steps       []svuAgentStep `json:"steps"`
	StepsErr    string         `json:"steps_err"`
	Managed     bool           `json:"managed"`
	CanUpdate   bool           `json:"can_update"`
	NoUpdate    string         `json:"no_update"`
	Auto        bool           `json:"auto"`
	FailedWhy   string         `json:"failed_why"`
	Last        *svuAgentLast  `json:"last"`
}

type svuAgentLast struct {
	At      time.Time `json:"at"`
	From    string    `json:"from"`
	Target  string    `json:"target"`
	OK      bool      `json:"ok"`
	Source  string    `json:"source"`
	Message string    `json:"message"`
}

type svuAgentJob struct {
	Active  bool      `json:"active"`
	Service string    `json:"service"`
	Title   string    `json:"title"`
	From    string    `json:"from"`
	Target  string    `json:"target"`
	Step    string    `json:"step"`
	Phase   string    `json:"phase"`
	OK      bool      `json:"ok"`
	Result  string    `json:"result"`
	Source  string    `json:"source"`
	EndedAt time.Time `json:"ended_at"`
}

// svuAgentStatus: Spiegel von svcStatusResp des Agenten, nur die gelesenen Felder.
type svuAgentStatus struct {
	OK        bool           `json:"ok"`
	Available bool           `json:"available"`
	Cluster   bool           `json:"cluster"`
	Docker    bool           `json:"docker"`
	Reason    string         `json:"reason"`
	Items     []svuAgentItem `json:"items"`
	Newer     int            `json:"newer"`
	Pending   []string       `json:"pending"`
	Total     int            `json:"total"`
	Unsure    int            `json:"unsure"`
	Err       string         `json:"err"`
	CheckedAt time.Time      `json:"checked_at"`
	Hint      string         `json:"hint"` // nur bei POST /check
	Job       *svuAgentJob   `json:"job"`
}

// ── Ansichtsdaten ─────────────────────────────────────────────────────────

type svuStep struct {
	Label, Cmd, Text string
	Optional, Manual bool
}

// svuItem: eine Zeile der Karte.
type svuItem struct {
	Key, Title, Art, ArtText, Reason, Image, Installed, ProgVersion, Latest, LatestAt string
	Target, TargetText, State, StateText, Kind, CheckedAt, CheckErr                   string
	Running, Moving, Major, Update                                                    bool
	HasManual                                                                         bool // ein Pflichtschritt von Hand steht davor (Hinweis über der Befehlsfolge)
	Steps                                                                             []svuStep
	StepsErr                                                                          string

	// Aktualisieren durch das PDH
	Managed, Auto, Button, ShowSteps bool   // Haken möglich, Haken gesetzt, Knopf „Jetzt aktualisieren“, Befehle von Hand zeigen
	NoUpdate, FailedWhy              string // warum nicht / früher gescheitert (feste Sätze des Agenten)
	LastText, LastKind               string // letztes Update dieses Dienstes
	Busy                             bool   // an diesem Dienst läuft gerade ein Auftrag
}

// svuJob: laufender oder zuletzt beendeter Auftrag (Anzeige oben auf der Karte).
type svuJob struct {
	Active, OK        bool
	Title, Step, Text string
	Kind              string
}

// svuAsk: Rückfrage vor einem Update (Hauptversion, früher gescheitert).
type svuAsk struct{ Key, Title, Expect, Reason string }

// AskOrphan: Gibt es eine Rückfrage, deren Dienst keine eigene Zeile (mehr) hat? Dann steht sie oben in der Karte.
func (v svuView) AskOrphan() bool {
	if v.Ask == nil {
		return false
	}
	for _, it := range v.Items {
		if it.Key == v.Ask.Key && !v.Docker {
			return false
		}
	}
	return true
}

// svuView: Daten der Karte.
type svuView struct {
	CanAct, Available, Docker, Cluster bool
	Err, Reason, CheckedAt, Notice     string
	NoticeKind, NoRightHint, HelpLink  string
	State, StateText, StateKind        string // Gesamtzustand der Karte
	Items                              []svuItem
	Newer                              int
	Total, Unsure                      int // Zahlen des Agenten: alle erkannten Dienste, davon nicht (sicher) geprüft

	CanRun  bool    // Knopf und Haken (Recht system.service_update_run überall)
	Job     *svuJob // laufender Auftrag (die Karte lädt sich dann alle 5 Sekunden neu) oder zuletzt beendeter
	Polling bool    // ein Auftrag läuft
	Ask     *svuAsk // Rückfrage

	CanTerminal bool   // Knopf „Im Terminal öffnen“ (Recht services.terminal überall, keine Systembenutzer)
	Lang        string // Sprache der Person (Übersetzung der Kartentexte)
	Gone        bool   // der Agent fehlt, antwortet nicht oder ist zu alt
	errKind     string // kein-agent | agent-weg | agent-alt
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
		return "Container"
	}
	return art
}

func svuShowTime(t time.Time, layout string) string { return cfdShowTime(t, layout) }

// svuMayAct: Karte, Prüfung und Schild – Server-Einstellungen und das Recht „Updates der Zusatzdienste sehen“, beide
// überall (die Dienste gehören dem ganzen Server).
func (h *Handler) svuMayAct(r *http.Request) bool {
	return coreOpen(r) && h.canServerConfig(r) && h.osEverywhere(r, permServiceUpdate)
}

// ── Karte zusammenstellen ─────────────────────────────────────────────────

// svuStateText: Satz und Farbe je Zustand eines Dienstes.
func svuStateText(it *svuAgentItem) (text, kind string) {
	switch it.State {
	case "aktuell":
		return "aktuell", "ok"
	case "neu":
		return "Update verfügbar", "warn"
	case "hauptversion":
		return "Hauptversion verfügbar – Hinweise des Herstellers lesen", "warn"
	case "pruefung-fehlgeschlagen":
		return "Prüfung fehlgeschlagen", "err"
	case "gestoppt":
		return "angehalten", "warn"
	case svcArtReportOnWeb:
		return "nur Anzeige", "info"
	}
	return "noch nicht geprüft", "warn"
}

// svuTargetText: die Zeile „Neueste“ eines Dienstes.
func svuTargetText(it *svuAgentItem) string {
	if it.Moving || strings.HasPrefix(it.Target, "digest:") {
		return it.Latest
	}
	return it.Target
}

// svuViewFor stellt die Karte zusammen. Fehler des Agenten stehen in Err – die Karte rendert immer.
func (h *Handler) svuViewFor(ctx context.Context, r *http.Request) *svuView {
	v := &svuView{CanAct: h.svuMayAct(r), NoRightHint: tr(h.requestLang(r), svuNoRightHint), Lang: h.requestLang(r), HelpLink: svuHelpLink}
	v.CanRun = v.CanAct && h.osEverywhere(r, permServiceUpdateRun)
	if u := getUser(r); u != nil && u.ID != "" && !u.IsSystemUser {
		v.CanTerminal = h.hasPermEverywhere(r, permHostTerminal)
	}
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
		return v
	}
	h.svuFill(v, &st)
	return v
}

func (h *Handler) svuFill(v *svuView, st *svuAgentStatus) {
	v.Available, v.Docker, v.Cluster, v.Reason = st.Available, st.Docker, st.Cluster, st.Reason
	v.Newer, v.Total, v.Unsure = st.Newer, st.Total, st.Unsure
	v.CheckedAt = svuShowTime(st.CheckedAt, "02.01.2006 15:04")
	if st.Err != "" {
		v.Err = st.Err
	}
	if j := st.Job; j != nil && j.Service != "" {
		v.Job = &svuJob{Active: j.Active, OK: j.OK, Title: j.Title, Step: j.Step, Text: j.Result, Kind: "info"}
		v.Polling = j.Active
		if !j.Active {
			v.Job.Kind = "ok"
			if !j.OK {
				v.Job.Kind = "err"
			}
			if !j.EndedAt.IsZero() && time.Since(j.EndedAt) > 24*time.Hour {
				v.Job = nil // ältere Ergebnisse stehen nur noch beim Dienst („Zuletzt“)
			}
		}
	}
	for i := range st.Items {
		a := &st.Items[i]
		it := svuItem{Key: a.Key, Title: a.Title, Art: a.Art, ArtText: svuArtText(a.Art), Reason: a.Reason, Image: a.Image,
			Running: a.Running, Installed: a.Installed, ProgVersion: a.ProgVersion, Latest: a.Latest,
			LatestAt: svuShowTime(a.LatestAt, "02.01.2006"), Target: a.Target, TargetText: svuTargetText(a), State: a.State,
			Moving: a.Moving, Major: a.Major,
			CheckedAt: svuShowTime(a.CheckedAt, "02.01.2006 15:04"), CheckErr: a.CheckErr, StepsErr: a.StepsErr}
		it.StateText, it.Kind = svuStateText(a)
		it.Update = a.State == "neu" || a.State == "hauptversion"
		it.Managed, it.Auto, it.NoUpdate, it.FailedWhy = a.Managed, a.Auto, a.NoUpdate, a.FailedWhy
		jobOn := st.Job != nil && st.Job.Active
		it.Busy = jobOn && st.Job.Service == a.Key
		// Knopf nur ohne Verbund, mit dem Recht, ohne laufenden Auftrag; sonst bleibt der Befehl von Hand
		it.Button = v.CanRun && !st.Cluster && a.CanUpdate && !jobOn
		it.ShowSteps = it.Update && !(v.CanRun && a.CanUpdate && !st.Cluster)
		if l := a.Last; l != nil && !l.At.IsZero() {
			src := "Knopf"
			if l.Source == "haken" {
				src = "beim PDH-Update"
			}
			it.LastText = svuShowTime(l.At, "02.01.2006 15:04") + " · " + src + " · " + l.Message
			it.LastKind = "ok"
			if !l.OK {
				it.LastKind = "err"
			}
		}
		for _, s := range a.Steps {
			it.Steps = append(it.Steps, svuStep{Label: s.Label, Cmd: s.Cmd, Text: s.Text, Optional: s.Optional, Manual: s.Manual})
			if s.Manual {
				it.HasManual = true
			}
		}
		v.Items = append(v.Items, it)
	}
}

// svuCardState: der eine Zustand der Karte und sein Satz.
func svuCardState(v *svuView) (state, text, kind string) {
	failed, unchecked, reportOnly := 0, 0, 0
	for _, it := range v.Items {
		switch it.State {
		case "pruefung-fehlgeschlagen":
			failed++
		case "ungeprueft":
			unchecked++
		case svcArtReportOnWeb:
			reportOnly++
		}
	}
	// Meldet der Agent mehr nicht sicher Geprüfte, als die Zeilen zeigen, zählen die übrigen als nicht geprüft.
	if extra := v.Unsure - failed - unchecked - reportOnly; extra > 0 && v.Total >= len(v.Items) {
		unchecked += extra
	}
	switch {
	case v.errKind != "":
		return v.errKind, v.Err, "warn"
	case v.Docker:
		return "docker", firstNonEmpty(v.Reason, "Im Docker-Betrieb nicht verfügbar."), "info"
	case !v.Available:
		return "hinweis", firstNonEmpty(v.Reason, "Das PDH kann die Zusatzdienste hier nicht abfragen."), "warn"
	case v.Err != "":
		return "fehler", v.Err, "warn"
	case len(v.Items) == 0:
		return "leer", "Auf diesem Server wurden keine Zusatzdienste gefunden.", "info"
	case v.Newer > 0:
		// Neutral: nur zählen, nichts über die übrigen Dienste behaupten („aktuell“ sagt nur der letzte Fall).
		t := "Für 1 Dienst ist ein Update verfügbar."
		if v.Newer != 1 {
			t = "Für " + itoa(v.Newer) + " Dienste sind Updates verfügbar."
		}
		return "neu", t + svuRestText(failed, unchecked, reportOnly), "warn"
	case failed > 0:
		t := "Bei 1 Dienst ist die Prüfung auf neue Versionen fehlgeschlagen."
		if failed != 1 {
			t = "Bei " + itoa(failed) + " Diensten ist die Prüfung auf neue Versionen fehlgeschlagen."
		}
		return "pruefung", t + svuRestText(0, unchecked, reportOnly), "err"
	case unchecked > 0:
		// „Alle aktuell“ gibt es nur, wenn jeder Dienst geprüft ist – teilweise Geprüftes steht neutral da.
		if unchecked == len(v.Items) {
			return "ungeprueft", "Noch nicht geprüft.", "warn"
		}
		t := "Bei 1 Dienst steht die Prüfung noch aus."
		if unchecked != 1 {
			t = "Bei " + itoa(unchecked) + " Diensten steht die Prüfung noch aus."
		}
		return "ungeprueft", t + svuRestText(0, 0, reportOnly), "warn"
	case v.CheckedAt == "" && reportOnly < len(v.Items):
		return "ungeprueft", "Noch nicht geprüft.", "warn"
	case reportOnly > 0:
		// nichts Neues, aber nicht alles lässt sich prüfen (z. B. lokal gebaute Images): ehrlich sagen, nicht „alle aktuell“
		if reportOnly == 1 {
			return "teilweise", "Die prüfbaren Dienste sind aktuell. 1 Dienst lässt sich nicht prüfen (nur Anzeige).", "info"
		}
		return "teilweise", "Die prüfbaren Dienste sind aktuell. " + itoa(reportOnly) + " Dienste lassen sich nicht prüfen (nur Anzeige).", "info"
	}
	return "aktuell", "Alle Dienste sind aktuell.", "ok"
}

// svuRestText: was sonst nicht geprüft ist – nur als Zahlen, nie als „die übrigen sind aktuell“.
func svuRestText(failed, unchecked, reportOnly int) string {
	var p []string
	if failed > 0 {
		p = append(p, itoa(failed)+" Prüfung fehlgeschlagen")
	}
	if unchecked > 0 {
		p = append(p, itoa(unchecked)+" nicht geprüft")
	}
	if reportOnly > 0 {
		p = append(p, itoa(reportOnly)+" nur Anzeige")
	}
	if len(p) == 0 {
		return ""
	}
	return " Außerdem: " + strings.Join(p, ", ") + "."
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
	ctx, cancel := context.WithTimeout(r.Context(), cfdActionTimeout)
	defer cancel()
	code, raw, err := h.agentRaw(ctx, http.MethodPost, "/v1/services/check", struct{}{})
	if err != nil {
		componentLog("zusatzdienste").Warn().Err(err).Msg("update-agent antwortet nicht (check)")
		h.svuRender(w, r, cfdAgentGone, "error")
		return
	}
	if code == http.StatusNotFound {
		h.svuRender(w, r, cfdAgentOld, "error")
		return
	}
	if code != http.StatusOK {
		var rep struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(raw, &rep)
		msg := strings.TrimSpace(rep.Error)
		if msg == "" {
			msg = "Der Update-Agent hat die Anfrage abgelehnt (HTTP " + itoa(code) + ")."
		}
		h.svuRender(w, r, msg, "error")
		return
	}
	var st svuAgentStatus
	if json.Unmarshal(raw, &st) != nil || !st.OK {
		// keine gültige Antwort: nie „Geprüft.“ melden
		componentLog("zusatzdienste").Warn().Msg("update-agent: Antwort auf die Prüfung nicht lesbar")
		h.svuRender(w, r, "Die Antwort des Update-Agenten war nicht lesbar – die Prüfung ist nicht bestätigt.", "error")
		return
	}
	if hint := strings.TrimSpace(st.Hint); hint != "" {
		h.svuRender(w, r, hint, "warn")
		return
	}
	if st.Err != "" {
		h.svuRender(w, r, st.Err, "error")
		return
	}
	h.svuRender(w, r, "Geprüft.", "ok")
}

// ── Aktualisieren und Haken ───────────────────────────────────────────────

var (
	svuNameRe   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)
	svuExpectRe = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.:-]{0,127}$`)
)

// svuMayRun: Knopf „Jetzt aktualisieren“ und Haken – zusätzlich zum Sehen-Recht das Recht „Zusatzdienste aktualisieren“,
// beide überall (der Update-Agent greift in den ganzen Server ein).
func (h *Handler) svuMayRun(r *http.Request) bool {
	return h.svuMayAct(r) && h.osEverywhere(r, permServiceUpdateRun)
}

// svuRenderAsk: die Karte mit einer Rückfrage zu einem Dienst.
func (h *Handler) svuRenderAsk(w http.ResponseWriter, r *http.Request, key, expect, reason string) {
	v := h.svuViewFor(r.Context(), r)
	title := key
	for _, it := range v.Items {
		if it.Key == key {
			title = it.Title
		}
	}
	v.Ask = &svuAsk{Key: key, Title: title, Expect: expect, Reason: reason}
	h.renderFragment(w, "service-update-card", v)
}

// ServiceUpdateStartWeb: POST /admin/server-config/services/update (service, expect, confirm=1)
// Das Ziel bestimmt allein der Update-Agent; „expect“ ist das gezeigte Ziel und dient nur dem Vergleich.
func (h *Handler) ServiceUpdateStartWeb(w http.ResponseWriter, r *http.Request) {
	if h.refuseForeignSite(w, r) {
		return
	}
	if !h.svuMayRun(r) {
		h.svuForbidden(w, r)
		return
	}
	lang := h.requestLang(r)
	if !h.driveAgentConfigured() {
		h.svuRender(w, r, cfdNoAgentMsg, "error")
		return
	}
	_ = r.ParseForm()
	svc, expect, confirm := strings.TrimSpace(r.FormValue("service")), strings.TrimSpace(r.FormValue("expect")), r.FormValue("confirm") == "1"
	if !svuNameRe.MatchString(svc) || (expect != "" && !svuExpectRe.MatchString(expect)) {
		h.svuRender(w, r, tr(lang, "Ungültige Anfrage."), "error")
		return
	}
	uid := getUser(r).ID
	componentLog("zusatzdienste").Info().Str("user", uid).Str("aktion", "update").Str("dienst", svc).Bool("bestaetigt", confirm).Msg("zusatzdienste-knopf")
	ctx, cancel := context.WithTimeout(r.Context(), cfdActionTimeout)
	defer cancel()
	code, raw, err := h.agentRaw(ctx, http.MethodPost, "/v1/services/update", map[string]any{"service": svc, "expect": expect, "confirm": confirm, "by": uid})
	if err != nil {
		componentLog("zusatzdienste").Warn().Err(err).Msg("update-agent antwortet nicht (update)")
		h.svuRender(w, r, cfdAgentGone, "error")
		return
	}
	if code == http.StatusNotFound {
		h.svuRender(w, r, cfdAgentOld, "error")
		return
	}
	var rep struct {
		OK      bool   `json:"ok"`
		Confirm bool   `json:"confirm"`
		Error   string `json:"error"`
	}
	_ = json.Unmarshal(raw, &rep)
	switch {
	case code == http.StatusOK && rep.OK:
		h.svuRender(w, r, tr(lang, "Das Update wurde gestartet. Die Karte zeigt den Stand."), "ok")
	case code == http.StatusConflict && rep.Confirm:
		h.svuRenderAsk(w, r, svc, expect, rep.Error)
	default:
		msg := strings.TrimSpace(rep.Error)
		if msg == "" {
			msg = tr(lang, "Der Update-Agent hat die Anfrage abgelehnt (HTTP %d).", code)
		}
		h.svuRender(w, r, msg, "error")
	}
}

// ServiceUpdateConfigWeb: POST /admin/server-config/services/config (service, with=1) – der Haken „beim PDH-Update
// mit aktualisieren“ (Vorgabe: aus, je Dienst).
func (h *Handler) ServiceUpdateConfigWeb(w http.ResponseWriter, r *http.Request) {
	if h.refuseForeignSite(w, r) {
		return
	}
	if !h.svuMayRun(r) {
		h.svuForbidden(w, r)
		return
	}
	lang := h.requestLang(r)
	if !h.driveAgentConfigured() {
		h.svuRender(w, r, cfdNoAgentMsg, "error")
		return
	}
	_ = r.ParseForm()
	svc, with := strings.TrimSpace(r.FormValue("service")), r.FormValue("with") == "1"
	if !svuNameRe.MatchString(svc) {
		h.svuRender(w, r, tr(lang, "Ungültige Anfrage."), "error")
		return
	}
	componentLog("zusatzdienste").Info().Str("user", getUser(r).ID).Str("aktion", "haken").Str("dienst", svc).Bool("an", with).Msg("zusatzdienste-knopf")
	ctx, cancel := context.WithTimeout(r.Context(), cfdActionTimeout)
	defer cancel()
	code, raw, err := h.agentRaw(ctx, http.MethodPost, "/v1/services/config", map[string]any{"service": svc, "with_pdh_update": with})
	if err != nil {
		h.svuRender(w, r, cfdAgentGone, "error")
		return
	}
	if code == http.StatusNotFound && len(raw) == 0 {
		h.svuRender(w, r, cfdAgentOld, "error")
		return
	}
	if code != http.StatusOK {
		var rep struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(raw, &rep)
		h.svuRender(w, r, firstNonEmpty(strings.TrimSpace(rep.Error), tr(lang, "Einstellung nicht gespeichert.")), "error")
		return
	}
	if with {
		h.svuRender(w, r, tr(lang, "Gespeichert: Das PDH-Update spielt auch dieses Zusatzprogramm ein (keine Hauptversionen)."), "ok")
		return
	}
	h.svuRender(w, r, tr(lang, "Gespeichert: Das PDH-Update lässt dieses Zusatzprogramm in Ruhe."), "ok")
}
