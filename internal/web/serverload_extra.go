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
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"pdh/internal/core/sysload"
	"pdh/internal/integrations/nextcloud"
)

const (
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
	FreeBytes *int64    `json:"free_bytes"`
	Hosts     []string  `json:"hosts"`
	DataBytes int64     `json:"data_bytes"`
	DataAt    time.Time `json:"data_at"`
	DataNote  string    `json:"data_note"`
	Partial   bool      `json:"partial"`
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
	mu      sync.Mutex
	base    context.Context // Lebensdauer des Servers (nil = ohne Ende)
	running *loadNCFlight   // laufender Abruf, auf den weitere warten
	snap    loadNCSnapshot
}

type loadNCFlight struct {
	done chan struct{}
	res  loadNCSnapshot
}

const loadNCFetchWait = 30 * time.Second

// loadNCNode: Reihe der Nextcloud-Werte (keine Zeile in server_load_node: kein Server). Je Anbindung eine eigene: eine
// andere Nextcloud (BASEURL) schreibt den alten Verlauf nicht fort.
func loadNCNode() string {
	addr := strings.TrimRight(strings.TrimSpace(os.Getenv("PDH_NEXTCLOUD_BASEURL")), "/")
	if u, err := url.Parse(addr); err == nil { // nur Schema und Host ohne Groß-/Kleinschreibung, der Pfad zählt genau
		u.Scheme, u.Host = strings.ToLower(u.Scheme), strings.ToLower(u.Host)
		addr = u.String()
	}
	sum := sha256.Sum256([]byte(addr))
	return "nc:" + hex.EncodeToString(sum[:6])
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

// loadNC: der letzte Abruf, höchstens maxAge alt. Gleichzeitige Anfragen teilen sich einen Abruf; der läuft mit eigener
// Zeitgrenze, nicht mit der einer Anfrage. Wer nicht länger warten kann, bekommt „nicht verfügbar“, nie alte Werte.
func (h *Handler) loadNC(ctx context.Context, maxAge time.Duration) loadNCSnapshot {
	n := &h.srvLoad.nc
	connected := loadNCConnected()
	n.mu.Lock()
	if s := n.snap; !s.At.IsZero() && time.Since(s.At) < maxAge && s.Connected == connected {
		n.mu.Unlock()
		return s
	}
	f := n.running
	if f == nil {
		f = &loadNCFlight{done: make(chan struct{})}
		n.running = f
		base := n.base
		if base == nil {
			base = context.WithoutCancel(ctx)
		}
		go h.loadNCShared(base, f)
	}
	n.mu.Unlock()
	select {
	case <-f.done:
		return f.res
	case <-ctx.Done():
		return loadNCAborted(connected)
	}
}

func loadNCAborted(connected bool) loadNCSnapshot {
	return loadNCSnapshot{At: time.Now(), Connected: connected, InfoErr: "Die Schnittstelle der Nextcloud antwortet nicht", AgentErr: "Der Update-Agent antwortet nicht"}
}

// loadNCShared: der eigentliche Abruf. Ein abgebrochener Lauf wird nicht gemerkt.
func (h *Handler) loadNCShared(base context.Context, f *loadNCFlight) {
	n := &h.srvLoad.nc
	f.res = loadNCAborted(loadNCConnected())
	stored := false
	defer func() {
		n.mu.Lock()
		if stored {
			n.snap = f.res
		}
		n.running = nil
		n.mu.Unlock()
		close(f.done)
	}()
	defer h.loadRecover()
	ctx, cancel := context.WithTimeout(base, loadNCFetchWait)
	defer cancel()
	s := h.loadNCFetch(ctx)
	if ctx.Err() == nil {
		f.res, stored = s, true
	}
}

// loadNCSame: ist die Nextcloud auf diesem Server nachweislich die angebundene? Die Schnittstelle muss geantwortet haben
// und dieselbe Version nennen, und die Adresse des PDH muss in ihren trusted_domains stehen.
func loadNCSame(s loadNCSnapshot) bool {
	if !s.Agent.Local {
		return false
	}
	if s.InfoErr != "" || s.Info.Version != s.Agent.Version {
		return false
	}
	u, err := url.Parse(strings.TrimSpace(os.Getenv("PDH_NEXTCLOUD_BASEURL")))
	if err != nil || u.Hostname() == "" {
		return false
	}
	for _, host := range s.Agent.Hosts {
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		if strings.EqualFold(strings.Trim(host, "[]"), u.Hostname()) {
			return true
		}
	}
	return false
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
	add := func(k string, v int64) { m = append(m, sysload.Metric{Key: k, Value: float64(v)}) }
	// Werte vom Rechner nur, wenn er nachweislich die angebundene Nextcloud trägt; 0 ist ein Messwert
	same := loadNCSame(s)
	if same && !s.Agent.DataAt.IsZero() {
		add("nc.data", s.Agent.DataBytes)
	}
	switch {
	case same && s.Agent.FreeBytes != nil:
		add("nc.free", *s.Agent.FreeBytes)
	case s.Info.FreeSpace != nil:
		add("nc.free", *s.Info.FreeSpace)
	}
	if s.Info.Active1h != nil {
		add("nc.active", *s.Info.Active1h)
	}
	if age, ok := loadNCCronAge(s.Agent, now); ok && same {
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
	if ctx.Err() != nil {
		return
	}
	h.loadWarn(loadStoreMetrics(ctx, h.db, loadNCNode(), loadNCMetrics(s, now), now), "werte der nextcloud nicht gespeichert")
}
