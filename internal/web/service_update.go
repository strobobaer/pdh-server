package web

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"
)

// Server-Einstellungen → Reiter „Cloudflare-Tunnel“ → Karte „Zusatzdienste und Updates“: Grafana, code-server,
// n8n, pgAdmin, Ollama und weitere Dienste auf diesem Server. Die Karte MELDET nur: was läuft, welche Version die
// neueste ist und – bei einer neuen Version – den fertigen Befehl zum Aktualisieren von Hand (Kopieren-Knopf). Das PDH
// führt nichts davon selbst aus (Aktualisieren per Knopf folgt in einer späteren Version). Gelesen wird vom
// Update-Agenten (cmd/update-agent/svc_api.go), der die Befehle baut.
// Die Karte sieht, wer die Server-Einstellungen öffnen darf und das Recht system.service_update überall hat. Aufbau wie
// cloudflared_update.go; die Karte ist ein htmx-Baustein (Fragment „service-update-card“). Der Agent nennt nie Inhalte
// von Compose- oder .env-Dateien; das PDH reicht nur Dienstname, Image-Angabe, Versionen und die fertigen Befehle durch.

const permServiceUpdate = "system.service_update"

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
	for i := range st.Items {
		a := &st.Items[i]
		it := svuItem{Key: a.Key, Title: a.Title, Art: a.Art, ArtText: svuArtText(a.Art), Reason: a.Reason, Image: a.Image,
			Running: a.Running, Installed: a.Installed, ProgVersion: a.ProgVersion, Latest: a.Latest,
			LatestAt: svuShowTime(a.LatestAt, "02.01.2006"), Target: a.Target, TargetText: svuTargetText(a), State: a.State,
			Moving: a.Moving, Major: a.Major,
			CheckedAt: svuShowTime(a.CheckedAt, "02.01.2006 15:04"), CheckErr: a.CheckErr, StepsErr: a.StepsErr}
		it.StateText, it.Kind = svuStateText(a)
		it.Update = a.State == "neu" || a.State == "hauptversion"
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
