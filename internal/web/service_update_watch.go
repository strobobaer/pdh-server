package web

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"
)

// Wächter für die Zusatzdienste (Grafana, code-server, n8n, pgAdmin, Ollama …): fragt den Update-Agenten jede
// Minute kurz nach dem Stand, hält den dauerhaften Hinweis „Update verfügbar für Zusatzdienste“ aktuell (Statusleiste beider
// Rahmen über /wartung/status, zusammen mit der Warnung von cloudflared), merkt, für welche Dienste eine neue Version
// bereitsteht – nur als Hinweis in der Statusleiste (an den Kacheln der Seite „Dienste“ gibt es kein Schild: dort fehlt eine
// stabile Kennung).

const (
	svuWatchFirst    = time.Minute
	svuWatchInterval = 60 * time.Second
	svuWatchTimeout  = 4 * time.Second // der Agent antwortet kurz; der Wächter wartet nicht auf einen laufenden Auftrag
	svuSilentAfter   = 10 * time.Minute
	svuSilentText    = "Stand der Zusatzdienste unbekannt – Update-Agent antwortet nicht"
)

// svuWarnText: der Hinweis für die Statusleiste, leer wenn nichts zu melden ist. Welche Dienste eine neue Version haben,
// berechnet der Agent (Kurzantwort: Titel in „pending“) – dieselbe Zählung wie die Karte, auch für Dienste, die nur
// angezeigt werden (z. B. mit docker run angelegt).
func svuWarnText(st *svuAgentStatus) string {
	if st == nil || len(st.Pending) == 0 {
		return ""
	}
	return "Update verfügbar für Zusatzdienste: " + strings.Join(st.Pending, ", ") + " – Server-Einstellungen › Cloudflare-Tunnel"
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
	if w := h.sshWarnFor(r); w != "" {
		parts = append(parts, w)
	}
	if w := h.svuWarnFor(r); w != "" {
		parts = append(parts, w)
	}
	if w := h.warpWarnFor(r); w != "" {
		parts = append(parts, w)
	}
	if w := h.vaultWarnFor(r); w != "" {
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
	// Auch am Spiegel: jeder Server meldet seine eigenen Dienste, die Karte zeigt sie dort ebenfalls.
	if !h.driveAgentConfigured() {
		h.svuWarn.Store("")
		return
	}
	cctx, cancel := context.WithTimeout(ctx, svuWatchTimeout)
	defer cancel()
	code, body, err := h.agentRaw(cctx, http.MethodGet, "/v1/services/status?kurz=1", nil) // nur Zahlen und Namen
	if err != nil {
		h.svuSilent()
		return
	}
	if code == http.StatusNotFound { // alter Agent ohne diese Schnittstelle
		h.svuOKAt.Store(time.Now().UnixNano())
		h.svuWarn.Store("")
		return
	}
	var st svuAgentStatus
	if code != http.StatusOK || json.Unmarshal(body, &st) != nil {
		h.svuSilent()
		return
	}
	if !st.OK || st.Err != "" {
		// HTTP 200, aber der Agent meldet selbst einen Fehler (z. B. Docker nicht lesbar): das ist kein gültiger Stand.
		// Bestehende Hinweise bleiben zunächst stehen, nach svuSilentAfter gilt „Stand unbekannt“.
		h.svuSilent()
		return
	}
	h.svuOKAt.Store(time.Now().UnixNano())
	h.svuWarn.Store(svuWarnText(&st))
}

// svuSilent: der Agent hat nicht gültig geantwortet. Eine bestehende Warnung bleibt zunächst stehen; schweigt der
// Agent länger als svuSilentAfter, ersetzt sie der Hinweis „Stand unbekannt“
// (nie ein Alarm ohne vorherige Warnung).
func (h *Handler) svuSilent() {
	if h.svuWarnGet() == "" {
		return
	}
	if at := h.svuOKAt.Load(); at != 0 && time.Since(time.Unix(0, at)) > svuSilentAfter {
		h.svuWarn.Store(svuSilentText)
	}
}
