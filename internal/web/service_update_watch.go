package web

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"
)

// Wächter für die Zusatzdienste (Grafana, code-server, n8n, pgAdmin, Ollama …): fragt den Update-Agenten jede
// Minute kurz nach dem Stand, hält die dauerhafte Warnung „Zusatzdienst gestört“ aktuell (Statusleiste beider
// Rahmen über /wartung/status, zusammen mit der Warnung von cloudflared), merkt, für welche Dienste ein Update
// bereitsteht (Schild auf der Seite „Dienste“) und meldet den letzten Lauf einmal im Server-Protokoll.

const (
	svuWatchFirst    = time.Minute
	svuWatchInterval = 60 * time.Second
	svuWatchTimeout  = 4 * time.Second // der Agent antwortet kurz; der Wächter wartet nicht auf einen laufenden Auftrag
	svuSilentAfter   = 10 * time.Minute
	svuSilentText    = "Stand der Zusatzdienste unbekannt – Update-Agent antwortet nicht"
)

// svuWarnText: die Warnung für die Statusleiste, leer wenn nichts zu melden ist. Welche Dienste „gestört“ sind,
// berechnet der Agent (letzter Lauf „gestört“/„unklar“ und der Dienst läuft jetzt nicht).
func svuWarnText(st *svuAgentStatus) string {
	if st != nil && len(st.Broken) > 0 {
		return "Zusatzdienst gestört: " + strings.Join(st.Broken, ", ") + " – Server-Einstellungen › Cloudflare-Tunnel"
	}
	return ""
}

func (h *Handler) svuWarnGet() string {
	s, _ := h.svuWarn.Load().(string)
	return s
}

// svuWarnFor: der Warntext nur für Sitzungen, die die Server-Einstellungen sehen dürfen (wie cfdWarnFor).
func (h *Handler) svuWarnFor(r *http.Request) string {
	w := h.svuWarnGet()
	if w == "" {
		return ""
	}
	u := h.cfdSessionUser(r)
	if u == nil {
		return ""
	}
	r = r.WithContext(context.WithValue(r.Context(), "user", u))
	if !h.svuMayAct(r) { // dieselbe Prüfung wie die Karte (Server-Einstellungen, Recht überall, coreOpen)
		return ""
	}
	return w
}

// statusWarnFor: alle dauerhaften Warnungen dieser Art (cloudflared, Zusatzdienste) in einem Text für /wartung/status.
func (h *Handler) statusWarnFor(r *http.Request) string {
	var parts []string
	if w := h.cfdWarnFor(r); w != "" {
		parts = append(parts, w)
	}
	if w := h.svuWarnFor(r); w != "" {
		parts = append(parts, w)
	}
	return strings.Join(parts, " · ")
}

// StartServiceUpdateWatch: erster Lauf nach 1 min, dann alle 60 s.
func (h *Handler) StartServiceUpdateWatch(ctx context.Context) {
	go func() {
		timer := time.NewTimer(svuWatchFirst)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
				h.svuWatchOnce(ctx)
				timer.Reset(svuWatchInterval)
			}
		}
	}()
}

// svuWatchOnce: ein Lauf. Schlägt die Abfrage fehl (Agent startet neu), bleibt die bisherige Warnung stehen.
func (h *Handler) svuWatchOnce(ctx context.Context) {
	if h.Mirror().On || !h.driveAgentConfigured() {
		h.svuWarn.Store("")
		h.svuPending.Store([]string(nil))
		return
	}
	cctx, cancel := context.WithTimeout(ctx, svuWatchTimeout)
	defer cancel()
	code, body, err := h.agentRaw(cctx, http.MethodGet, "/v1/services/status", nil)
	if err != nil {
		h.svuSilent()
		return
	}
	if code == http.StatusNotFound { // alter Agent ohne diese Schnittstelle
		h.svuOKAt.Store(time.Now().UnixNano())
		h.svuWarn.Store("")
		h.svuPending.Store([]string(nil))
		return
	}
	var st svuAgentStatus
	if code != http.StatusOK || json.Unmarshal(body, &st) != nil {
		h.svuSilent()
		return
	}
	h.svuOKAt.Store(time.Now().UnixNano())
	h.svuWarn.Store(svuWarnText(&st))
	var pending []string
	for _, it := range st.Items {
		if (it.State == "neu" || it.State == "hauptversion") && it.Art != svcArtReportOnWeb {
			pending = append(pending, svuNorm(it.Title), svuNorm(it.Key))
		}
	}
	h.svuPending.Store(pending)
	h.svuLogRun(st.LastRun)
}

// svuSilent: der Agent hat nicht gültig geantwortet. Eine bestehende Warnung bleibt zunächst stehen; schweigt der
// Agent länger als svuSilentAfter, ersetzt sie der Hinweis „Stand unbekannt“ (nie ein Alarm ohne vorherige Warnung).
func (h *Handler) svuSilent() {
	if h.svuWarnGet() == "" {
		return
	}
	if at := h.svuOKAt.Load(); at != 0 && time.Since(time.Unix(0, at)) > svuSilentAfter {
		h.svuWarn.Store(svuSilentText)
	}
}

// svuLogRun meldet den letzten Lauf einmal im Server-Protokoll (Gedächtnis nur im Arbeitsspeicher: nach einem
// Neustart des PDH kann dieselbe Zeile noch einmal erscheinen).
func (h *Handler) svuLogRun(lr *svuAgentLastRun) {
	if lr == nil || lr.Outcome == "" || lr.At.IsZero() {
		return
	}
	id := lr.ID
	if id == "" {
		id = lr.Kind + "|" + lr.From + "|" + lr.To + "|" + lr.At.UTC().Format(time.RFC3339) + "|" + lr.Outcome
	}
	if h.svuLogged.Swap(id) == id {
		return
	}
	l := componentLog("zusatzdienste")
	ev := l.Info()
	switch lr.Outcome {
	case "zurueck", "fehlgeschlagen":
		ev = l.Warn()
	case "gestoert", "unklar":
		ev = l.Error()
	}
	ev.Str("art", lr.Kind).Str("von", lr.From).Str("nach", lr.To).Str("ausgang", lr.Outcome).Str("quelle", lr.Source).Str("meldung", lr.Message).Msg("zusatzdienste: Lauf beendet")
}

// svuNorm: Kleinbuchstaben ohne Leerraum am Rand, zum Vergleichen eines Dienstnamens mit dem Titel im Agenten.
// Satzzeichen werden nicht angeglichen („Grafana-Statistik“ ist nicht „Grafana Statistik“ und nicht „grafana“).
func svuNorm(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}

// svuUpdateFor: steht für den eingebundenen Dienst „name“ (Seite „Dienste“) ein Update bereit? Nur Namen mit
// mindestens drei Zeichen zählen; der Name muss genau dem Titel oder dem Container-Namen entsprechen
// (keine Teiltreffer: „Grafana Statistik“ ist nicht „grafana“).
func (h *Handler) svuUpdateFor(name string) bool {
	pending, _ := h.svuPending.Load().([]string)
	n := svuNorm(name)
	if len(n) < 3 {
		return false
	}
	for _, p := range pending {
		if len(p) >= 3 && n == p {
			return true
		}
	}
	return false
}
