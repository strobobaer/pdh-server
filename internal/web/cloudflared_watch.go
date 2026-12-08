package web

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"pdh/internal/core/users"
)

// Wächter für cloudflared (Teil 1): fragt den Update-Agenten jede Minute kurz nach dem Stand, hält die
// dauerhafte Warnung „Tunnel gestört“ aktuell (Statusleiste beider Rahmen über /wartung/status) und
// meldet den letzten Lauf einmal im Server-Protokoll; bei Rückfall oder gestörtem Tunnel zusätzlich als
// Nachricht an die Verantwortlichen.

const keyCfdLastLogged = "cloudflared.last_logged"

const (
	cfdWatchFirst    = time.Minute
	cfdWatchInterval = 60 * time.Second
	cfdWatchTimeout  = 4 * time.Second // der Agent antwortet nach höchstens 90 s – der Wächter wartet nicht darauf
)

// cfdWarnText: die Warnung für die Statusleiste, leer wenn nichts zu melden ist. Die Regel (Broken) berechnet
// der Agent: letzter Lauf „gestört“/„unklar“ und der Tunnel ist jetzt nicht wieder in Ordnung.
func cfdWarnText(st *cfdAgentStatus) string {
	if st != nil && st.Broken {
		return "Tunnel gestört: cloudflared läuft nicht richtig – Server-Einstellungen › Cloudflare-Tunnel"
	}
	return ""
}

func (h *Handler) cfdWarnGet() string {
	s, _ := h.cfdWarn.Load().(string)
	return s
}

// cfdWarnFor: der Warntext nur für Sitzungen, die die Server-Einstellungen sehen dürfen.
// /wartung/status läuft vor der Anmeldung (MaintLockMiddleware), deshalb wird der Benutzer aus dem Token geladen.
func (h *Handler) cfdWarnFor(r *http.Request) string {
	w := h.cfdWarnGet()
	if w == "" {
		return ""
	}
	u := h.cfdSessionUser(r)
	if u == nil {
		return ""
	}
	r = r.WithContext(context.WithValue(r.Context(), "user", u))
	if !h.canServerConfig(r) {
		return ""
	}
	return w
}

// cfdSessionUser: der angemeldete Benutzer einer normalen Browser-Sitzung, sonst nil – ohne Protokollzeilen
// (die Seite fragt alle 15 s; ein abgelaufenes Token soll das Protokoll nicht füllen). Kein Terminalgerät,
// keine PDH-Sitzung am Terminal, kein Systembenutzer, kein zurückgezogenes Token, kein inaktives Konto.
func (h *Handler) cfdSessionUser(r *http.Request) *users.User {
	c, err := r.Cookie("pdh_token")
	if err != nil || c.Value == "" {
		return nil
	}
	s := h.parseSessionToken(c.Value)
	if s.problem != "" || s.sub == "" || s.device != "" || s.tsess != "" || s.sub == pdhSystemUserID {
		return nil
	}
	if h.sessionTokenRevoked(r.Context(), c.Value) {
		return nil
	}
	u, err := h.userByID(r.Context(), s.sub)
	if err != nil || u == nil || !u.Active || u.ID == pdhSystemUserID || h.sessionRevoked(u, s.iat) {
		return nil
	}
	return u
}

// StartCloudflaredWatch: erster Lauf nach 1 min, dann alle 60 s.
func (h *Handler) StartCloudflaredWatch(ctx context.Context) {
	go func() {
		timer := time.NewTimer(cfdWatchFirst)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
				h.cfdWatchOnce(ctx)
				timer.Reset(cfdWatchInterval)
			}
		}
	}()
}

// cfdWatchOnce: ein Lauf. Setzt die Warnung bei jedem Lauf neu (unabhängig davon, ob der Lauf schon gemeldet
// ist) und meldet danach den letzten Lauf einmal. Schlägt die Abfrage fehl (Agent startet neu), bleibt die
// bisherige Warnung stehen.
func (h *Handler) cfdWatchOnce(ctx context.Context) {
	if h.Mirror().On || !h.driveAgentConfigured() {
		h.cfdWarn.Store("")
		return
	}
	cctx, cancel := context.WithTimeout(ctx, cfdWatchTimeout)
	defer cancel()
	code, body, err := h.agentRaw(cctx, http.MethodGet, "/v1/cloudflared/status?kurz=1", nil)
	if err != nil {
		h.cfdSilent()
		return
	}
	if code == http.StatusNotFound {
		h.cfdOKAt.Store(time.Now().UnixNano())
		h.cfdWarn.Store("")
		return
	}
	var st cfdAgentStatus
	if code != http.StatusOK || json.Unmarshal(body, &st) != nil {
		h.cfdSilent()
		return
	}
	h.cfdOKAt.Store(time.Now().UnixNano())
	h.cfdWarn.Store(cfdWarnText(&st))
	if st.LastRun != nil {
		h.cfdLogRun(ctx, st.LastRun, st.Failed)
	} else {
		h.cfdAdopt(ctx, "-")
	}
}

// cfdSilentAfter: so lange bleibt eine Warnung ohne Antwort des Agenten stehen (er startet nur neu).
const cfdSilentAfter = 10 * time.Minute

const cfdSilentText = "Stand von cloudflared unbekannt – Update-Agent antwortet nicht"

// cfdSilent: der Agent hat nicht gültig geantwortet. Eine bestehende Warnung bleibt zunächst stehen; schweigt der
// Agent länger als cfdSilentAfter, ersetzt sie der Hinweis „Stand unbekannt“ (nie ein Alarm ohne vorherige Warnung).
func (h *Handler) cfdSilent() {
	if h.cfdWarnGet() == "" {
		return
	}
	at := h.cfdOKAt.Load()
	if at != 0 && time.Since(time.Unix(0, at)) > cfdSilentAfter {
		h.cfdWarn.Store(cfdSilentText)
	}
}

// cfdRunID: Kennung eines Laufs (die des Agenten, sonst aus Art, Versionen, Zeit und Ausgang).
func cfdRunID(lr *cfdAgentLastRun) string {
	if lr.ID != "" {
		return lr.ID
	}
	return lr.Kind + "|" + lr.From + "|" + lr.To + "|" + strconv.FormatInt(lr.At.Unix(), 10) + "|" + lr.Outcome
}

// cfdFailReason: Grund der gescheiterten Version aus der Liste des Agenten.
func cfdFailReason(st []cfdAgentFailed, version, fallback string) string {
	for _, f := range st {
		if f.Version == version && strings.TrimSpace(f.Reason) != "" {
			return strings.TrimSpace(f.Reason)
		}
	}
	return fallback
}

// cfdLogLastRun meldet den Lauf einmal. Das Setting wird vor der Meldung geschrieben; scheitert das, gibt es
// weder Zeile noch Nachricht (sonst käme sie jede Minute).
func (h *Handler) cfdLogLastRun(ctx context.Context, lr *cfdAgentLastRun) bool {
	return h.cfdLogRun(ctx, lr, nil)
}

func (h *Handler) cfdLogRun(ctx context.Context, lr *cfdAgentLastRun, failed []cfdAgentFailed) bool {
	if lr == nil {
		return false
	}
	if lr.Outcome == "" { // läuft noch: diesen Server als übernommen markieren, der Abschluss wird später gemeldet
		h.cfdAdopt(ctx, "-")
		return false
	}
	id := cfdRunID(lr)
	if h.cfdAdopt(ctx, id) {
		return false
	}
	if h.getUpdateSetting(ctx, h.cfdLoggedKey(), "") == id {
		return false
	}
	if err := h.cfdPutLogged(ctx, id); err != nil {
		return false
	}
	l := componentLog("cloudflared")
	ev := l.Info()
	switch lr.Outcome {
	case cfdOutBack, cfdOutFailed:
		ev = l.Warn()
	case cfdOutBroken, cfdOutUnclear:
		ev = l.Error()
	}
	ev.Str("art", lr.Kind).Str("von", lr.From).Str("nach", lr.To).Str("ausgang", lr.Outcome).Str("meldung", cfdWebRedact(lr.Message)).Msg("cloudflared: Lauf beendet")

	switch lr.Outcome {
	case cfdOutBack:
		// Nur die eingesetzten Teile werden geschwärzt, nie der fertige Satz (ein offenes Anführungszeichen im Grund würde ihn sonst verschlucken).
		reason := cfdWebRedact(cfdFailReason(failed, lr.To, firstNonEmpty(strings.TrimSpace(lr.Message), "Grund unbekannt")))
		h.cfdSend(ctx, "cloudflared "+cfdWebRedact(lr.To)+" ist gescheitert ("+reason+"). Das PDH hat "+cfdWebRedact(lr.From)+" wieder eingespielt. Details: Server-Einstellungen → Cloudflare-Tunnel.")
	case cfdOutBroken, cfdOutUnclear:
		h.cfdSend(ctx, "Tunnel gestört: cloudflared "+cfdWebRedact(lr.To)+" ist gescheitert, und der Rückfall auf "+cfdWebRedact(lr.From)+" hat nicht geklappt. Das PDH ist von außen vermutlich nicht erreichbar. Befehl für die Konsole im Haus: "+cfdWebRedact(lr.ConsoleCmd))
	}
	return true
}

const (
	cfdOutBack    = "zurueck"
	cfdOutBroken  = "gestoert"
	cfdOutUnclear = "unklar"
	cfdOutFailed  = "fehlgeschlagen"
)

func (h *Handler) cfdSend(ctx context.Context, body string) {
	ids := h.cfdRecipients(ctx)
	if len(ids) == 0 { // die Statusleiste zeigt die Warnung ohnehin; das Protokoll nennt, dass niemand benachrichtigt wird
		componentLog("cloudflared").Warn().Msg("cloudflared: keine Empfänger mit Zugang zur Karte – Meldung nicht zugestellt")
	}
	if h.cfdNotify != nil {
		h.cfdNotify(ctx, ids, body)
		return
	}
	h.systemNotify(ctx, ids, body)
}

// cfdRecipients: Administratoren und alle mit dem Recht „Cloudflare verwalten“, aber nur wer die Karte auch
// öffnen kann: das Recht überall und den Zugang zu den Server-Einstellungen (wie canServerConfig).
func (h *Handler) cfdRecipients(ctx context.Context) []string {
	var ids []string
	if h.cfdAdminIDs != nil {
		ids = append(ids, h.cfdAdminIDs(ctx)...)
	} else if h.db != nil {
		ids = append(ids, h.adminIDs(ctx)...)
	}
	cand := h.cfdCandidates
	if cand == nil {
		cand = func(ctx context.Context) []string {
			if h.db == nil {
				return nil
			}
			return h.usersWithPerm(ctx, permCloudflare, "") // höchstens 200
		}
	}
	ids = append(ids, cand(ctx)...)
	var out []string
	for _, id := range h.cfdFilterEverywhere(ctx, uniqueStrings(ids)) {
		if h.cfdMayOpenServerConfig(ctx, id) {
			out = append(out, id)
		}
	}
	return out
}

// cfdMayOpenServerConfig: wie canServerConfig, aber für eine Person ohne Anfrage.
func (h *Handler) cfdMayOpenServerConfig(ctx context.Context, id string) bool {
	if h.cfdServerCfg != nil {
		return h.cfdServerCfg(ctx, id)
	}
	if h.rbac == nil || h.db == nil {
		return false
	}
	u, err := h.userByID(ctx, id)
	if err != nil || u == nil {
		return false // im Zweifel nicht aufnehmen
	}
	return u.Role == users.RoleAdmin && h.rbac.HasPermissionForUser(u.ID, string(u.Role), "system.server_config")
}

// cfdFilterEverywhere: nur wer das Recht überall hat, nicht nur in einer Abteilung.
func (h *Handler) cfdFilterEverywhere(ctx context.Context, ids []string) []string {
	scope := h.cfdScopeAll
	if scope == nil {
		scope = func(ctx context.Context, id string) bool {
			if h.rbac == nil || h.db == nil {
				return false
			}
			u, err := h.userByID(ctx, id)
			if err != nil || u == nil {
				return false // im Zweifel nicht aufnehmen
			}
			all, _ := h.rbac.Scope(u.ID, string(u.Role), permCloudflare)
			return all
		}
	}
	var out []string
	for _, id := range ids {
		if scope(ctx, id) {
			out = append(out, id)
		}
	}
	return out
}

// cfdLoggedKey: die gemeldete Lauf-Kennung gilt je Server (die Einstellungen sind im Verbund gemeinsam).
// Sonst meldet nach einem Rollentausch der andere Server denselben Lauf noch einmal.
func (h *Handler) cfdLoggedKey() string {
	host := ""
	if h.cfdHost != nil {
		host = h.cfdHost()
	} else {
		host, _ = os.Hostname()
	}
	if host = strings.TrimSpace(host); host == "" {
		host = "server"
	}
	return keyCfdLastLogged + "." + host
}

// cfdAdopt: für diesen Server ist noch nichts gespeichert (erster Lauf nach dem Update) – den vorhandenen
// Lauf still übernehmen, ohne Zeile und ohne Nachricht. Ein Lauf vor dem Update wird nicht nachgemeldet; Karte
// und Warnung zeigen den Zustand trotzdem. Ohne Lauf wird ein Platzhalter gesetzt, damit ein späterer Lauf
// gemeldet wird. true = übernommen, nichts weiter zu tun.
func (h *Handler) cfdAdopt(ctx context.Context, id string) bool {
	if h.getUpdateSetting(ctx, h.cfdLoggedKey(), "") != "" {
		return false
	}
	_ = h.cfdPutLogged(ctx, id)
	return true
}

func (h *Handler) cfdPutLogged(ctx context.Context, id string) error {
	if h.cfdSetSetting != nil {
		return h.cfdSetSetting(ctx, h.cfdLoggedKey(), id)
	}
	return h.setUpdateSetting(ctx, h.cfdLoggedKey(), id)
}
