// Package cache ist der optionale Zwischenspeicher des PDH (Valkey, Entwurf 2026-12-19-valkey-zwischenspeicher).
//
// Grundsätze:
//   - Das PDH läuft ohne Valkey voll. Ist der Zwischenspeicher aus oder gestört, fragen die Aufrufer die Datenbank
//     (Sicherheitsdaten: nie „erlaubt“ aus einem Fehlerpfad) bzw. nutzen ihren Speicher je Server.
//   - Die Datenbank ist maßgeblich. Valkey hält nur Abschriften mit Ablaufzeit; es speichert nichts auf die
//     Festplatte und gehört nicht in die Sicherung.
//   - Jeder Server hat seinen eigenen, unabhängigen Valkey (keine Replikation, kein Sentinel, kein Cluster).
//   - Schlüssel: pdh:v1:<Installation>:<Bereich>:<Generation>:<Schlüssel>. Eine Änderung, die Abschriften
//     entwertet, erhöht die Generation des Bereichs (Bump) – erst NACH dem Commit der Datenbankänderung. Scheitert das
//     Erhöhen, liest dieser Bereich nichts mehr aus dem Zwischenspeicher, bis es gelungen ist (Fail-closed).
//   - Nach jedem Start des PDH (Update, Wiederherstellung) gilt jeder Bereich als entwertet: beim ersten Zugriff wird
//     seine Generation erhöht.
package cache

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var (
	// ErrDisabled: der Zwischenspeicher ist nicht eingeschaltet.
	ErrDisabled = errors.New("Zwischenspeicher ist aus")
	// ErrUnavailable: Valkey ist gerade nicht erreichbar (Schutzschalter offen oder Zugriff gescheitert).
	ErrUnavailable = errors.New("Zwischenspeicher nicht erreichbar")
)

const (
	// DefaultOpTimeout: Zeitgrenze je Zugriff (Entwurf: nicht über etwa 50 ms warten; mit Reserve für den ersten Aufbau).
	DefaultOpTimeout = 80 * time.Millisecond
	// breakerOpen: so lange wird nach einem Verbindungsfehler gar nicht erst versucht (Schutzschalter).
	breakerOpen = 5 * time.Second
	genTTL      = time.Second // so lange gilt die gelesene Generation im Prozess
	maxValue    = 64 << 10
)

// Config: Verbindung zum Zwischenspeicher.
type Config struct {
	Enabled    bool
	Addr       string // host:port
	User       string // leer = nur Kennwort
	Password   string
	TLS        bool
	Instance   string // Installationskennung im Schlüssel (zwei PDH an einem externen Valkey berühren sich nie)
	OpTimeout  time.Duration
	BreakerFor time.Duration // 0 = 5 s
}

type genEntry struct {
	val string
	at  time.Time
}

// Manager verwaltet die Verbindung, den Schutzschalter und die Generationen.
type Manager struct {
	mu        sync.RWMutex
	cfg       Config
	cl        *client
	openUntil time.Time
	lastErr   string
	lastOK    time.Time
	gens      map[string]genEntry
	fresh     map[string]bool // Bereich wurde in dieser Konfiguration schon entwertet (Start-Bump erledigt)

	hits, misses, errs, fallbacks atomic.Int64
}

var def = New()

// Default: der Zwischenspeicher dieses Prozesses (ausgeschaltet, bis ihn das PDH einrichtet).
func Default() *Manager { return def }

// New liefert einen ausgeschalteten Manager.
func New() *Manager { return &Manager{gens: map[string]genEntry{}, fresh: map[string]bool{}} }

// Configure setzt die Verbindung neu. Eine Änderung verwirft Verbindungen, Schutzschalter und alle gemerkten
// Generationen; jeder Bereich wird beim nächsten Zugriff entwertet.
func (m *Manager) Configure(cfg Config) {
	if cfg.OpTimeout <= 0 {
		cfg.OpTimeout = DefaultOpTimeout
	}
	if strings.TrimSpace(cfg.Instance) == "" {
		cfg.Instance = "pdh"
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cl != nil {
		m.cl.close()
		m.cl = nil
	}
	m.cfg = cfg
	m.openUntil = time.Time{}
	m.lastErr = ""
	m.gens = map[string]genEntry{}
	m.fresh = map[string]bool{}
	if cfg.Enabled && strings.TrimSpace(cfg.Addr) != "" {
		m.cl = newClient(cfg.Addr, cfg.User, cfg.Password, cfg.TLS, cfg.OpTimeout)
	}
}

// Enabled: ist der Zwischenspeicher eingeschaltet (unabhängig davon, ob er gerade erreichbar ist)?
func (m *Manager) Enabled() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.cfg.Enabled && m.cl != nil
}

// NoteFallback zählt einen Zugriff, der auf die Datenbank bzw. den Speicher des Servers zurückgefallen ist.
func (m *Manager) NoteFallback() { m.fallbacks.Add(1) }

func (m *Manager) breakerFor() time.Duration {
	if m.cfg.BreakerFor > 0 {
		return m.cfg.BreakerFor
	}
	return breakerOpen
}

// run führt einen Befehl aus und pflegt den Schutzschalter.
func (m *Manager) run(ctx context.Context, args ...string) (any, error) {
	m.mu.RLock()
	cl, until, on := m.cl, m.openUntil, m.cfg.Enabled
	m.mu.RUnlock()
	if !on || cl == nil {
		return nil, ErrDisabled
	}
	if time.Now().Before(until) {
		return nil, ErrUnavailable
	}
	v, err := cl.do(ctx, args...)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cl != cl { // zwischendurch neu eingerichtet: das Ergebnis gehört zur alten Verbindung
		return v, err
	}
	switch {
	case err == nil:
		m.openUntil, m.lastOK, m.lastErr = time.Time{}, time.Now(), ""
	case IsServerError(err):
		m.lastErr = err.Error()
		m.errs.Add(1)
	default:
		m.openUntil = time.Now().Add(m.breakerFor())
		m.lastErr = err.Error()
		m.errs.Add(1)
	}
	return v, err
}

func (m *Manager) prefix() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return "pdh:v1:" + m.cfg.Instance + ":"
}

// generation liefert die Generation des Bereichs. Beim ersten Zugriff nach (Neu-)Konfiguration oder nach einem
// gescheiterten Bump wird sie erhöht (alles Frühere gilt als entwertet); scheitert das, gibt es einen Fehler.
func (m *Manager) generation(ctx context.Context, area string) (string, error) {
	m.mu.RLock()
	e, have := m.gens[area]
	fresh := m.fresh[area]
	m.mu.RUnlock()
	if fresh && have && time.Since(e.at) < genTTL {
		return e.val, nil
	}
	gkey := m.prefix() + "g:" + area
	if !fresh {
		return m.incr(ctx, area, gkey)
	}
	v, err := m.run(ctx, "GET", gkey)
	if err != nil {
		return "", err
	}
	b, _ := v.([]byte)
	if len(b) == 0 { // Schlüssel fehlt (verdrängt oder geleert): neu entwerten
		return m.incr(ctx, area, gkey)
	}
	m.setGen(area, string(b))
	return string(b), nil
}

func (m *Manager) incr(ctx context.Context, area, gkey string) (string, error) {
	v, err := m.run(ctx, "INCR", gkey)
	if err != nil {
		m.mu.Lock()
		delete(m.gens, area)
		m.fresh[area] = false
		m.mu.Unlock()
		return "", err
	}
	n, _ := v.(int64)
	val := strconv.FormatInt(n, 10)
	m.mu.Lock()
	m.gens[area] = genEntry{val: val, at: time.Now()}
	m.fresh[area] = true
	m.mu.Unlock()
	return val, nil
}

func (m *Manager) setGen(area, val string) {
	m.mu.Lock()
	m.gens[area] = genEntry{val: val, at: time.Now()}
	m.fresh[area] = true
	m.mu.Unlock()
}

func (m *Manager) dataKey(ctx context.Context, area, key string) (string, error) {
	g, err := m.generation(ctx, area)
	if err != nil {
		return "", err
	}
	return m.prefix() + area + ":" + g + ":" + key, nil
}

// Get liest einen Eintrag. ok=false ohne Fehler = nicht vorhanden; mit Fehler = nicht lesbar (der Aufrufer
// behandelt beides gleich: Datenbank fragen).
func (m *Manager) Get(ctx context.Context, area, key string) (val []byte, ok bool, err error) {
	k, err := m.dataKey(ctx, area, key)
	if err != nil {
		return nil, false, err
	}
	v, err := m.run(ctx, "GET", k)
	if err != nil {
		return nil, false, err
	}
	b, _ := v.([]byte)
	if b == nil {
		m.misses.Add(1)
		return nil, false, nil
	}
	m.hits.Add(1)
	return b, true, nil
}

// Generation liefert die aktuelle Generation des Bereichs. Wer einen Wert aus der Datenbank liest und danach
// zwischenspeichert, holt sie VOR dem Lesen und schreibt mit SetAt: Hat zwischendurch eine Änderung den Bereich
// entwertet, landet der (möglicherweise alte) Wert unter der alten Generation und wird nie gelesen.
func (m *Manager) Generation(ctx context.Context, area string) (string, error) {
	return m.generation(ctx, area)
}

// Set schreibt einen Eintrag mit Ablaufzeit (ttl > 0 Pflicht, Wert höchstens 64 KB).
func (m *Manager) Set(ctx context.Context, area, key string, val []byte, ttl time.Duration) error {
	g, err := m.generation(ctx, area)
	if err != nil {
		return err
	}
	return m.SetAt(ctx, area, g, key, val, ttl)
}

// SetAt: wie Set, aber unter der vorher mit Generation gelesenen Generation.
func (m *Manager) SetAt(ctx context.Context, area, gen, key string, val []byte, ttl time.Duration) error {
	if ttl <= 0 {
		return errors.New("Zwischenspeicher: Ablaufzeit fehlt")
	}
	if len(val) > maxValue {
		return errors.New("Zwischenspeicher: Wert zu groß")
	}
	k := m.prefix() + area + ":" + gen + ":" + key
	var err error
	ms := ttl.Milliseconds()
	if ms < 1 {
		ms = 1
	}
	_, err = m.run(ctx, "SET", k, string(val), "PX", strconv.FormatInt(ms, 10))
	return err
}

// Del löscht einen Eintrag. Scheitert das, ist der Eintrag unter Umständen noch da: Aufrufer, die damit etwas
// zurücknehmen (Freigaben), rufen deshalb Bump auf, wenn Del einen Fehler meldet.
func (m *Manager) Del(ctx context.Context, area, key string) error {
	k, err := m.dataKey(ctx, area, key)
	if err != nil {
		return err
	}
	_, err = m.run(ctx, "DEL", k)
	return err
}

// Bump entwertet alle Einträge des Bereichs. Gelingt das nicht, bleibt der Bereich gesperrt (Get/Set melden Fehler),
// bis ein späterer Zugriff die Generation erhöhen konnte.
func (m *Manager) Bump(ctx context.Context, area string) error {
	if !m.Enabled() {
		return ErrDisabled
	}
	_, err := m.incr(ctx, area, m.prefix()+"g:"+area)
	return err
}

// Ping prüft die Verbindung.
func (m *Manager) Ping(ctx context.Context) error {
	_, err := m.run(ctx, "PING")
	return err
}

// SelfTest: schreiben, lesen, ablaufen lassen – bevor „PDH nutzt Valkey“ eingeschaltet wird.
func (m *Manager) SelfTest(ctx context.Context) error {
	if err := m.Ping(ctx); err != nil {
		return err
	}
	const area = "selftest"
	if err := m.Set(ctx, area, "probe", []byte("ok"), 300*time.Millisecond); err != nil {
		return err
	}
	b, ok, err := m.Get(ctx, area, "probe")
	if err != nil {
		return err
	}
	if !ok || string(b) != "ok" {
		return errors.New("Zwischenspeicher: gelesener Wert stimmt nicht")
	}
	time.Sleep(400 * time.Millisecond)
	if _, ok, err := m.Get(ctx, area, "probe"); err != nil {
		return err
	} else if ok {
		return errors.New("Zwischenspeicher: Eintrag ist nicht abgelaufen")
	}
	return nil
}

// HealthWord: Zustand für /health ohne Netzzugriff: "aus", "ok" oder "gestört". „ok“ gilt, solange der letzte
// Zugriff gelungen ist; vor dem ersten Zugriff ist es „ok“, bis ein Fehler auftritt.
func (m *Manager) HealthWord() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	switch {
	case !m.cfg.Enabled || m.cl == nil:
		return "aus"
	case m.lastErr != "" || time.Now().Before(m.openUntil):
		return "gestört"
	}
	return "ok"
}

// Status: Zustand für Karte und /health.
type Status struct {
	Enabled   bool      `json:"enabled"`
	Healthy   bool      `json:"healthy"`
	Addr      string    `json:"addr,omitempty"`
	Version   string    `json:"version,omitempty"`
	Role      string    `json:"role,omitempty"`
	UsedBytes int64     `json:"used_bytes,omitempty"`
	Keys      int64     `json:"keys,omitempty"`
	LastError string    `json:"last_error,omitempty"`
	LastOK    time.Time `json:"last_ok,omitempty"`
	Hits      int64     `json:"hits"`
	Misses    int64     `json:"misses"`
	Errors    int64     `json:"errors"`
	Fallbacks int64     `json:"fallbacks"`
}

// Status fragt (falls eingeschaltet) INFO ab. Ohne Zwischenspeicher kostet das nichts.
func (m *Manager) Status(ctx context.Context) Status {
	m.mu.RLock()
	st := Status{Enabled: m.cfg.Enabled && m.cl != nil, Addr: m.cfg.Addr}
	m.mu.RUnlock()
	st.Hits, st.Misses, st.Errors, st.Fallbacks = m.hits.Load(), m.misses.Load(), m.errs.Load(), m.fallbacks.Load()
	if !st.Enabled {
		return st
	}
	v, err := m.run(ctx, "INFO")
	m.mu.RLock()
	st.LastError, st.LastOK = m.lastErr, m.lastOK
	m.mu.RUnlock()
	if err != nil {
		if st.LastError == "" {
			st.LastError = err.Error()
		}
		return st
	}
	st.Healthy = true
	b, _ := v.([]byte)
	for _, line := range strings.Split(string(b), "\n") {
		k, val, ok := strings.Cut(strings.TrimSpace(line), ":")
		if !ok {
			continue
		}
		switch k {
		case "valkey_version", "redis_version":
			if st.Version == "" || k == "valkey_version" {
				st.Version = val
			}
		case "role":
			st.Role = val
		case "used_memory":
			st.UsedBytes, _ = strconv.ParseInt(val, 10, 64)
		}
		if strings.HasPrefix(k, "db") && strings.HasPrefix(val, "keys=") {
			if n, _, _ := strings.Cut(strings.TrimPrefix(val, "keys="), ","); n != "" {
				st.Keys, _ = strconv.ParseInt(n, 10, 64)
			}
		}
	}
	return st
}
