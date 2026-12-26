package web

// Serverauslastung, Stufe 2 (Entwurf 2026-12-26-serverauslastung-design.md): Zwischenspeicher und Nextcloud.
//
// Zwischenspeicher: nur wenn eingeschaltet, je Minute mitgemessen und unter der Kennung des eigenen Servers abgelegt.
// Der passive Server kann nicht in die Datenbank schreiben; von ihm gibt es keinen Verlauf, nur die Jetzt-Werte auf
// seiner eigenen Seite. Nextcloud: nur wenn angebunden, alle fünf Minuten in einem eigenen Lauf (die Abfragen dauern
// länger als die Messung), Werte aus der Schnittstelle „serverinfo“ und – liegt sie auf diesem Server – vom
// Update-Agenten. Fehlt ein Wert, steht der Grund dabei; ein alter Wert erscheint nie.

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"pdh/internal/core/sysload"
	"pdh/internal/integrations/nextcloud"
)

const (
	loadNCNode    = "nc" // Reihe der Nextcloud-Werte (keine Zeile in server_load_node: kein Server)
	loadNCEvery   = 5 * time.Minute
	loadNCFresh   = 2 * time.Minute // so lange zeigt die Seite denselben Abruf
	loadNCStale   = 11 * time.Minute
	loadCacheWait = time.Second
	loadTuneWait  = 80 * time.Second // länger als der Agent (70 s), der länger wartet als die Unit (55 s)
)

// loadCacheCounters: Vorwert der Zähler des Zwischenspeichers.
type loadCacheCounters struct {
	ok                    bool
	hits, misses, evicted int64
}

// loadCacheMetrics: die Werte einer Abfrage; Treffer und Verdrängungen seit dem vorigen Lauf.
func loadCacheMetrics(st loadCacheStatus, prev loadCacheCounters) ([]sysload.Metric, loadCacheCounters) {
	if !st.Enabled || !st.Healthy {
		return nil, loadCacheCounters{}
	}
	m := []sysload.Metric{{Key: "cache.used", Value: float64(st.UsedBytes)}, {Key: "cache.keys", Value: float64(st.Keys)},
		{Key: "cache.latency", Value: float64(st.Latency.Microseconds()) / 1000}}
	if st.MaxBytes > 0 {
		m = append(m, sysload.Metric{Key: "cache.used_pct", Value: float64(st.UsedBytes) / float64(st.MaxBytes) * 100})
	}
	cur := loadCacheCounters{true, st.ServerHits, st.ServerMisses, st.Evicted}
	// nach einem Neustart des Dienstes beginnen die Zähler neu: dann fällt der Wert einmal aus
	if dh, dm, de := cur.hits-prev.hits, cur.misses-prev.misses, cur.evicted-prev.evicted; prev.ok && dh >= 0 && dm >= 0 && de >= 0 {
		m = append(m, sysload.Metric{Key: "cache.evicted", Value: float64(de)})
		if dh+dm > 0 {
			m = append(m, sysload.Metric{Key: "cache.hit_pct", Value: float64(dh) / float64(dh+dm) * 100})
		}
	}
	return m, cur
}

// loadStoreCache: nur wenn der Zwischenspeicher eingeschaltet ist.
func (h *Handler) loadStoreCache(ctx context.Context, node string, now time.Time) error {
	if !loadCacheEnabled() {
		return nil
	}
	cctx, cancel := context.WithTimeout(ctx, loadCacheWait)
	st := loadCacheStatusNow(cctx)
	cancel()
	s := &h.srvLoad
	s.mu.Lock()
	m, cur := loadCacheMetrics(st, s.cachePrev)
	s.cachePrev = cur
	s.mu.Unlock()
	return loadStoreMetrics(ctx, h.db, node, m, now)
}

// ── Nextcloud ────────────────────────────────────────────────

// loadNCAgent: Antwort von GET /v1/nextcloud/load.
type loadNCAgent struct {
	Local     bool      `json:"local"`
	Version   string    `json:"version"`
	LastCron  int64     `json:"lastcron"`
	CronMode  string    `json:"cron_mode"`
	FreeBytes int64     `json:"free_bytes"`
	DataBytes int64     `json:"data_bytes"`
	DataAt    time.Time `json:"data_at"`
	DataNote  string    `json:"data_note"`
}

// loadNCSnapshot: ein Abruf.
type loadNCSnapshot struct {
	At        time.Time
	Connected bool
	Info      nextcloud.ServerInfo
	InfoErr   string // "" = serverinfo hat geantwortet
	Agent     loadNCAgent
	AgentErr  string // "" = der Agent hat geantwortet
}

type loadNCState struct {
	fetch sync.Mutex // immer nur ein Abruf
	mu    sync.Mutex
	snap  loadNCSnapshot
}

func loadNCConnected() bool { return strings.TrimSpace(os.Getenv("PDH_NEXTCLOUD_BASEURL")) != "" }

// loadNCFetch: serverinfo und Update-Agent. Fehlertexte sind fest, ohne Adressen und Zugangsdaten.
func (h *Handler) loadNCFetch(ctx context.Context) loadNCSnapshot {
	s := loadNCSnapshot{At: time.Now(), Connected: loadNCConnected()}
	if !s.Connected {
		return s
	}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		defer h.loadRecover()
		cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		info, err := nextcloud.UserClientFromEnv().ServerInfo(cctx)
		switch {
		case err == nil:
			s.Info = info
		case errors.Is(err, nextcloud.ErrLoginFailed):
			s.InfoErr = "Das Konto des PDH darf die Schnittstelle „serverinfo“ nicht lesen (Administrator nötig)"
		case errors.Is(err, nextcloud.ErrNoServerInfo):
			s.InfoErr = "In der Nextcloud ist die App „serverinfo“ nicht eingeschaltet"
		default:
			s.InfoErr = "Die Schnittstelle der Nextcloud antwortet nicht"
		}
	}()
	go func() {
		defer wg.Done()
		defer h.loadRecover()
		if !h.driveAgentConfigured() {
			s.AgentErr = "Der Update-Agent ist nicht eingerichtet"
			return
		}
		cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		var res loadNCAgent
		err := h.agentJSON(cctx, http.MethodGet, "/v1/nextcloud/load", nil, &res)
		var ae *agentError
		switch {
		case err == nil:
			s.Agent = res
		case errors.As(err, &ae) && ae.Kind == agentErrOld:
			s.AgentErr = "Bitte den Update-Agenten aktualisieren – er kennt diese Werte noch nicht"
		case errors.As(err, &ae) && ae.Kind == agentErrRefused:
			s.AgentErr = ae.Error()
		default:
			s.AgentErr = "Der Update-Agent antwortet nicht"
		}
	}()
	wg.Wait()
	return s
}

// loadNC: der letzte Abruf, höchstens maxAge alt.
func (h *Handler) loadNC(ctx context.Context, maxAge time.Duration) loadNCSnapshot {
	n := &h.srvLoad.nc
	n.fetch.Lock()
	defer n.fetch.Unlock()
	if s := h.loadNCLast(); !s.At.IsZero() && time.Since(s.At) < maxAge && s.Connected == loadNCConnected() {
		return s
	}
	s := h.loadNCFetch(ctx)
	n.mu.Lock()
	n.snap = s
	n.mu.Unlock()
	return s
}

// loadNCLast: der gemerkte Abruf, ohne selbst zu fragen (Widget).
func (h *Handler) loadNCLast() loadNCSnapshot {
	n := &h.srvLoad.nc
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.snap
}

// loadNCCronAge: Minuten seit dem letzten Lauf der Hintergrundaufgaben.
func loadNCCronAge(a loadNCAgent, now time.Time) (float64, bool) {
	if a.LastCron <= 0 {
		return 0, false
	}
	return max(now.Sub(time.Unix(a.LastCron, 0)).Minutes(), 0), true
}

// loadNCCronLevel: mit „cron“ läuft die Nextcloud alle 5 Minuten.
func loadNCCronLevel(minutes float64) string {
	switch {
	case minutes > 60:
		return "crit"
	case minutes > 15:
		return "warn"
	}
	return "ok"
}

func loadNCMetrics(s loadNCSnapshot, now time.Time) []sysload.Metric {
	var m []sysload.Metric
	add := func(k string, v int64) {
		if v > 0 {
			m = append(m, sysload.Metric{Key: k, Value: float64(v)})
		}
	}
	add("nc.data", s.Agent.DataBytes)
	free := s.Agent.FreeBytes
	if free == 0 && s.Info.FreeSpace != nil {
		free = *s.Info.FreeSpace
	}
	add("nc.free", free)
	if s.Info.Active1h != nil {
		m = append(m, sysload.Metric{Key: "nc.active", Value: float64(*s.Info.Active1h)})
	}
	if age, ok := loadNCCronAge(s.Agent, now); ok {
		m = append(m, sysload.Metric{Key: "nc.cron_age", Value: age})
	}
	return m
}

// loadNCRun: ein Lauf; ohne angebundene Nextcloud passiert nichts.
func (h *Handler) loadNCRun(ctx context.Context, now time.Time) {
	defer h.loadRecover()
	if !loadNCConnected() || h.maintSkip("serverauslastung") {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	s := h.loadNC(ctx, loadNCFresh)
	h.loadWarn(loadStoreMetrics(ctx, h.db, loadNCNode, loadNCMetrics(s, now), now), "werte der nextcloud nicht gespeichert")
}
