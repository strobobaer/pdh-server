package web

// Serverauslastung (Entwurf 2026-12-26-serverauslastung-design.md, Stufe 1): jede Minute eine Messung des
// eigenen Servers (internal/core/sysload), Ablage je Server, Verdichtung auf Stundenwerte und Aufräumen.
// Nur der aktive Server schreibt in die Datenbank: der passive hat eine nur lesende Kopie, dort läuft das PDH
// im Spiegelmodus. Seine Messung macht deshalb pdh-ha und schickt sie im Lebenszeichen mit; der aktive liest
// sie aus dem Status von pdh-ha und legt sie unter der Kennung des Partners ab.
// Warnungen: serverload_alerts.go, Datenbank: serverload_db.go, Seite und Widget: serverload_page.go.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"pdh/internal/core/sysload"
)

const (
	permLoadView   = "system.load_view"
	permLoadManage = "system.load_manage"

	loadSingleNode = "lokal" // Kennung ohne Ausfallschutz
	loadDBNode     = "db"    // die Datenbank wandert beim Rollentausch mit: eigene Reihe

	loadStale      = 3 * time.Minute // ältere Messung gilt nicht mehr als „jetzt“
	loadKeepMinute = 14 * 24 * time.Hour
	loadKeepMonths = 13
	loadChunk      = 5000 // Aufräumen in kleinen Schritten
	loadMaxChunks  = 40
	loadNamesAge   = 10 * time.Minute
)

// serverLoad: Zustand der Messung.
type serverLoad struct {
	col    *sysload.Collector
	cancel context.CancelFunc
	done   chan struct{}
	send   func(context.Context, string, string) error // Tests: Zustellung an ein Konto; nil = PDH-System
	nc     loadNCState                                 // letzter Abruf der Nextcloud (serverload_extra.go)

	mu       sync.Mutex
	self     string // Kennung dieses Servers
	names    map[string]string
	namesAt  time.Time
	dbPrev   loadDBCounters
	sizeAt   time.Time
	lastHour time.Time
	tables   []loadDBTable // Rangliste der Tabellen, serverweit für loadTablesAge
	tablesAt time.Time

	cachePrev loadCacheCounters // Zähler des Zwischenspeichers
}

// loadStored: letzte Messung eines Servers (server_load_node.sample).
type loadStored struct {
	sysload.Sample
	NoContainers bool `json:"no_containers,omitempty"` // Containernamen nicht lesbar (Update-Agent)
}

// StartServerLoad: Messung im Minutentakt (nur am aktiven Server).
func (h *Handler) StartServerLoad(ctx context.Context) {
	ctx, cancel := context.WithCancel(ctx)
	s := &h.srvLoad
	s.cancel, s.done = cancel, make(chan struct{})
	s.col = &sysload.Collector{Units: sysload.DefaultUnits}
	s.nc.mu.Lock()
	s.nc.base = ctx
	s.nc.mu.Unlock()
	// Nextcloud in eigenem Takt: ihre Abfragen dürfen die Messung des Servers nicht aufhalten
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(loadNCEvery):
				h.loadNCRun(ctx, time.Now())
			}
		}
	}()
	go func() {
		defer close(s.done)
		func() {
			defer h.loadRecover()
			s.col.Sample(ctx) // Vorwert für die Differenzen
		}()
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Until(sysload.NextTick(time.Now()))): // nacheinander, nie zwei
				h.loadRun(ctx, time.Now())
			}
		}
	}()
}

// loadStopWait: so lange wartet das Herunterfahren auf den laufenden Lauf.
var loadStopWait = 5 * time.Second

// StopServerLoad beendet die Messung beim Herunterfahren und wartet auf den laufenden Lauf.
func (h *Handler) StopServerLoad() {
	if s := &h.srvLoad; s.cancel != nil {
		s.cancel()
		select {
		case <-s.done:
		case <-time.After(loadStopWait):
			componentLog("auslastung").Warn().Msg("laufende messung beim beenden nicht abgewartet")
		}
	}
}

// loadShortCtx: für Vermerk und Zurückrollen, auch wenn die Zeit des Laufs abgelaufen ist – nie unbegrenzt.
func loadShortCtx(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
}

func loadRollback(ctx context.Context, tx pgx.Tx) {
	rctx, cancel := loadShortCtx(ctx)
	defer cancel()
	_ = tx.Rollback(rctx)
}

// loadDB: Verbindungspool oder laufende Transaktion (dort wird Begin zum Sicherungspunkt).
type loadDB interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
	Query(context.Context, string, ...any) (pgx.Rows, error)
	Begin(context.Context) (pgx.Tx, error)
}

func (h *Handler) loadWarn(err error, what string) {
	if err != nil {
		componentLog("auslastung").Warn().Err(err).Msg(what)
	}
}

// loadRecover: ein Absturz in der Messung beendet nur diesen Lauf, nie das PDH.
func (h *Handler) loadRecover() {
	if p := recover(); p != nil {
		componentLog("auslastung").Error().Interface("fehler", p).Msg("messung abgebrochen")
	}
}

// loadRun: ein Lauf mit Zeitgrenze; während der Wartungssperre schreibt er nicht.
func (h *Handler) loadRun(ctx context.Context, now time.Time) {
	defer h.loadRecover()
	if h.maintSkip("serverauslastung") {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	h.loadTick(ctx, now)
}

// loadTick: ein Lauf. Ist die Datenbank weg, fehlt nur dieser Wert.
func (h *Handler) loadTick(ctx context.Context, now time.Time) {
	sctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	sample, ok := h.srvLoad.col.Sample(sctx)
	cancel()
	if !ok {
		return
	}
	self, st := h.loadIdentify(ctx)
	if self != "" {
		stored := h.loadNamed(ctx, sample)
		h.loadWarn(h.loadStore(ctx, self, stored, now), "messung nicht gespeichert")
		h.loadWarn(h.loadCheckAlerts(ctx, self, sample.Host, loadValues(sample), now), "warnungen nicht geprüft")
		h.loadWarn(h.loadStoreCache(ctx, self, now), "werte des zwischenspeichers nicht gespeichert")
	}
	if st.Configured {
		h.loadWarn(h.loadStorePeers(ctx, st, now), "messung des partners nicht gespeichert")
	}
	h.loadWarn(h.loadStoreDB(ctx, now), "datenbankwerte nicht gespeichert")
	h.loadFlushAlerts(ctx, now)

	s := &h.srvLoad
	s.mu.Lock()
	due := !s.lastHour.Equal(now.Truncate(time.Hour))
	s.mu.Unlock()
	if !due {
		return
	}
	err := h.loadRollup(ctx, now)
	if err == nil {
		err = h.loadCleanup(ctx, now)
	}
	h.loadWarn(err, "verdichten bzw. aufräumen gescheitert")
	if err == nil {
		s.mu.Lock()
		s.lastHour = now.Truncate(time.Hour)
		s.mu.Unlock()
	}
}

// loadIdentify: Kennung dieses Servers und Stand des Verbunds. "" = Verbund eingerichtet, Kennung noch
// unbekannt (pdh-ha antwortet nicht) – dann wird nichts Eigenes gespeichert, statt einen zweiten Server
// zu erfinden.
func (h *Handler) loadIdentify(ctx context.Context) (string, haStatus) {
	if !haInstalled() {
		h.loadSetSelf(loadSingleNode)
		return loadSingleNode, haStatus{}
	}
	cctx, cancel := context.WithTimeout(ctx, haTimeout)
	defer cancel()
	st, err := h.haStatusFetch(cctx)
	id := loadNodeID(st, err, h.loadSelf())
	if err != nil {
		return id, haStatus{}
	}
	if id != "" {
		h.loadSetSelf(id)
	}
	return id, st
}

// loadNodeID: meldet pdh-ha einen Fehler, ist nicht bekannt, ob es einen Verbund gibt – dann
// bleibt es bei der bisherigen Kennung (beim Start: keine).
func loadNodeID(st haStatus, err error, prev string) string {
	switch {
	case err != nil:
		return prev
	case st.Configured && st.Self.ID != "":
		return st.Self.ID
	case st.Error != "":
		return prev
	}
	return loadSingleNode
}

func (h *Handler) loadSelf() string {
	h.srvLoad.mu.Lock()
	defer h.srvLoad.mu.Unlock()
	return h.srvLoad.self
}

func (h *Handler) loadSetSelf(id string) {
	h.srvLoad.mu.Lock()
	h.srvLoad.self = id
	h.srvLoad.mu.Unlock()
}

// loadNamed gibt Containern ihre Namen (vom Update-Agent). Ohne Namen fehlen nur diese Zeilen.
func (h *Handler) loadNamed(ctx context.Context, s sysload.Sample) loadStored {
	out := loadStored{Sample: s}
	hasContainer := false
	for _, v := range s.Services {
		hasContainer = hasContainer || v.Container != ""
	}
	if !hasContainer {
		return out
	}
	names := h.loadContainerNames(ctx, s.Services)
	out.Services = nil
	for _, v := range s.Services {
		if v.Container != "" {
			name := names[v.Container]
			if name == "" {
				out.NoContainers = true
				continue
			}
			v.Name = name
		}
		out.Services = append(out.Services, v)
	}
	return out
}

func (h *Handler) loadContainerNames(ctx context.Context, services []sysload.Service) map[string]string {
	s := &h.srvLoad
	s.mu.Lock()
	names, at := s.names, s.namesAt
	s.mu.Unlock()
	missing := false
	for _, v := range services {
		missing = missing || (v.Container != "" && names[v.Container] == "")
	}
	// neue Container sofort, sonst alle 10 Minuten; ohne Antwort frühestens in einer Minute wieder
	if age := time.Since(at); age < time.Minute || (!missing && age < loadNamesAge) || !h.driveAgentConfigured() {
		return names
	}
	cctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	var res struct {
		Containers map[string]string `json:"containers"`
	}
	if err := h.agentJSON(cctx, http.MethodGet, "/v1/containers", nil, &res); err == nil {
		names = res.Containers
	}
	s.mu.Lock()
	s.names, s.namesAt = names, time.Now()
	s.mu.Unlock()
	return names
}

// loadStore legt eine Messung ab: Werte der Minute und der letzte Stand des Servers.
func (h *Handler) loadStore(ctx context.Context, node string, s loadStored, at time.Time) error {
	return loadStoreIn(ctx, h.db, node, s, at)
}

func loadStoreIn(ctx context.Context, db loadDB, node string, s loadStored, at time.Time) error {
	raw, err := json.Marshal(s)
	if err != nil {
		return err
	}
	tx, err := db.Begin(ctx) // letzter Stand und Minutenwerte gehören zusammen
	if err != nil {
		return err
	}
	defer loadRollback(ctx, tx)
	if _, err := tx.Exec(ctx, `INSERT INTO server_load_node (node, host, at, sample) VALUES ($1, $2, $3, $4)
		ON CONFLICT (node) DO UPDATE SET host = EXCLUDED.host, at = EXCLUDED.at, sample = EXCLUDED.sample`,
		node, s.Host, at, raw); err != nil {
		return err
	}
	if err := loadStoreMetrics(ctx, tx, node, s.Metrics(), at); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func loadStoreMetrics(ctx context.Context, db loadDB, node string, m []sysload.Metric, at time.Time) error {
	if len(m) == 0 {
		return nil
	}
	keys, values := make([]string, len(m)), make([]float64, len(m))
	for i, v := range m {
		keys[i], values[i] = v.Key, v.Value
	}
	_, err := db.Exec(ctx, `INSERT INTO server_load_minute (node, metric, at, value)
		SELECT DISTINCT ON (u.metric) $1, u.metric, $2, u.value FROM unnest($3::text[], $4::float8[]) AS u(metric, value)
		ON CONFLICT (node, metric, at) DO UPDATE SET value = EXCLUDED.value`, node, at.UTC().Truncate(time.Minute), keys, values)
	return err
}

// loadClockBack: eine so viel ältere Messung heißt, die Uhr des Partners wurde zurückgestellt.
const loadClockBack = 10 * time.Minute

// loadStorePeers: Messungen der anderen Server aus dem Lebenszeichen. Das Alter kommt als Sekunden (Alter
// beim Senden plus Alter des Lebenszeichens), Uhrzeiten beider Server werden nie verglichen. Dieselbe
// Messung zählt nur einmal; die Werte werden auf sinnvolle Grenzen geprüft.
func (h *Handler) loadStorePeers(ctx context.Context, st haStatus, now time.Time) error {
	var failed []error
	for _, n := range st.Peers {
		if n.Kind == "witness" || !n.Seen || n.Load == nil || n.ID == "" {
			continue
		}
		age := n.Load.Age + max(n.LastSeenAgo, 0)
		if !(n.Load.Age >= 0 && age <= loadStale.Seconds()) {
			continue
		}
		taken := now.Add(-time.Duration(age * float64(time.Second)))
		var last time.Time
		if prev, ok := h.loadLatest(ctx, n.ID); ok {
			last = prev.Sample.At
		}
		// dieselbe oder eine ältere Messung als die gespeicherte
		if !last.IsZero() && !n.Load.At.After(last) && last.Sub(n.Load.At) <= loadClockBack {
			continue
		}
		clean := n.Load.Sanitize()
		clean.Age = 0
		s := loadStored{Sample: clean}
		s.Services = nil
		for _, v := range clean.Services { // Containernamen kennt nur der Server selbst
			if v.Container == "" {
				s.Services = append(s.Services, v)
			}
		}
		if err := h.loadStorePeer(ctx, n.ID, s, taken, now); err != nil {
			failed = append(failed, err)
		}
	}
	return errors.Join(failed...)
}

// loadStorePeer: Messung und Warnstand gemeinsam. Scheitert die Prüfung, ist auch nichts gespeichert
// und der nächste Lauf holt beides nach.
func (h *Handler) loadStorePeer(ctx context.Context, node string, s loadStored, taken, now time.Time) error {
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer loadRollback(ctx, tx)
	if err := loadStoreIn(ctx, tx, node, s, taken); err != nil {
		return err
	}
	if err := h.loadCheckAlertsIn(ctx, tx, node, s.Host, loadValues(s.Sample), now); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// loadNodeRow: letzter Stand eines Servers.
type loadNodeRow struct {
	Node, Host string
	At         time.Time
	Sample     loadStored
}

func (h *Handler) loadLatest(ctx context.Context, node string) (loadNodeRow, bool) {
	r := loadNodeRow{Node: node}
	var raw []byte
	if err := h.db.QueryRow(ctx, `SELECT host, at, sample FROM server_load_node WHERE node = $1`, node).Scan(&r.Host, &r.At, &raw); err != nil {
		return r, false
	}
	return r, json.Unmarshal(raw, &r.Sample) == nil
}

// loadRollup: volle Stunden auf Mittel und Höchstwert verdichten. Die letzten zwei Stunden werden jedes Mal
// neu aus den Minutenwerten gerechnet (späte Werte), ohne Doppelzählung.
func (h *Handler) loadRollup(ctx context.Context, now time.Time) error {
	var from *time.Time
	if err := h.db.QueryRow(ctx, `SELECT max(at) - interval '2 hours' FROM server_load_hour`).Scan(&from); err != nil {
		return err
	}
	if from == nil {
		epoch := time.Unix(0, 0).UTC()
		from = &epoch
	}
	_, err := h.db.Exec(ctx, `INSERT INTO server_load_hour (node, metric, at, avg, max, n)
		SELECT node, metric, date_trunc('hour', at, 'UTC'), avg(value), max(value), count(*)
		  FROM server_load_minute WHERE at >= $1 AND at < $2 GROUP BY 1, 2, 3
		ON CONFLICT (node, metric, at) DO UPDATE SET avg = EXCLUDED.avg, max = EXCLUDED.max, n = EXCLUDED.n`,
		*from, now.UTC().Truncate(time.Hour))
	return err
}

// loadCleanup: Minutenwerte 14 Tage, Stundenwerte 13 Monate; in kleinen Schritten.
func (h *Handler) loadCleanup(ctx context.Context, now time.Time) error {
	old := now.AddDate(0, -loadKeepMonths, 0)
	for _, c := range []struct {
		table string
		cut   time.Time
	}{{"server_load_minute", now.Add(-loadKeepMinute)}, {"server_load_hour", old}} {
		for range loadMaxChunks {
			tag, err := h.db.Exec(ctx, `DELETE FROM `+c.table+` WHERE ctid = ANY(ARRAY(SELECT ctid FROM `+c.table+` WHERE at < $1 LIMIT $2))`, c.cut, loadChunk)
			if err != nil {
				return err
			}
			if tag.RowsAffected() < loadChunk {
				break
			}
		}
	}
	if _, err := h.db.Exec(ctx, `DELETE FROM server_load_node WHERE at < $1`, old); err != nil {
		return err
	}
	// Warnstand verschwundener Laufwerke und Server: still vergessen
	_, err := h.db.Exec(ctx, `DELETE FROM server_load_alert WHERE last_seen < $1`, now.Add(-24*time.Hour))
	return err
}
