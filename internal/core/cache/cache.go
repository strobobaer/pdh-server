// Package cache ist der optionale Zwischenspeicher des PDH (Valkey, Entwurf 2026-12-19-valkey-zwischenspeicher).
//
// REGEL: Im Zwischenspeicher liegen NIE Berechtigungsentscheidungen (Freigaben, Rechte, Sicht auf Dateien, Netzklassifikation
// innen/außen). Deren Antworten kann das PDH nicht unabhängig prüfen; sie kommen aus der Datenbank bzw. dem Speicher des
// Servers. Das Paket ist die Grundlage für unkritische Daten (Wächtertest: TestNoPermissionDecisionsInCache in internal/web).
//
// Grundsätze:
//   - Das PDH läuft ohne Valkey voll. Ist der Zwischenspeicher aus oder gestört, fragen die Aufrufer die Datenbank.
//   - Die Datenbank ist maßgeblich. Valkey hält nur kurze Abschriften; es speichert nichts auf die Festplatte und gehört
//     nicht in die Sicherung.
//   - Jeder Server hat seinen eigenen, unabhängigen Valkey (keine Replikation, kein Sentinel, kein Cluster).
//   - Lokal läuft Valkey nur auf einem Unix-Socket (Config.Socket); extern nur über TCP mit TLS.
//   - Schlüssel: pdh:v1:<Installation>:<Bereich>:<Generation>:<Schlüssel>. Die Generation ist ein zufälliges 128-Bit-Token
//     je Bereich. Ein Bump setzt ein NEUES Token (nie einen Zähler, der nach Verdrängung bei 1 beginnt); fehlt das Token,
//     wird ein neues gesetzt, nie ein altes wiederbelebt. Verdrängung führt so nur zu Fehltreffern.
//   - Scheitert ein Bump, ist der Bereich gesperrt (Fehler statt Treffer), bis ein neues Token gesetzt werden konnte.
//   - Nach jedem Start gilt jeder Bereich als entwertet.
//   - Jeder Eintrag lebt höchstens MaxTTL (5 s).
//   - Ein Aufruf hat ein Gesamtzeitbudget (80 ms inklusive Aufbau, Anmeldung und Austausch). Verspätete Antworten einer
//     alten Konfiguration oder eines älteren Bumps werden verworfen; eine verspätete Antwort schließt den Schutzschalter nicht.
package cache

import (
	"context"
	"crypto/rand"
	"encoding/hex"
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
	// ErrUnavailable: Valkey ist nicht erreichbar (Schutzschalter offen oder Zugriff gescheitert).
	ErrUnavailable = errors.New("Zwischenspeicher nicht erreichbar")
	// ErrTimeout: das Zeitbudget war aufgebraucht.
	ErrTimeout = errors.New("Zwischenspeicher antwortet zu langsam")
	// ErrStale: die Antwort gehört zu einer älteren Konfiguration oder einem älteren Bump und wurde verworfen.
	ErrStale = errors.New("Zwischenspeicher: Ergebnis veraltet, verworfen")
)

const (
	// DefaultBudget: Gesamtzeit je Aufruf.
	DefaultBudget = 80 * time.Millisecond
	// DefaultOpTimeout: Zeitgrenze je Austausch.
	DefaultOpTimeout = DefaultBudget
	// MaxTTL: längste Lebensdauer eines Eintrags.
	MaxTTL      = 5 * time.Second
	breakerOpen = 5 * time.Second
	genTTL      = time.Second // so lange gilt das gelesene Token im Prozess
	maxValue    = 64 << 10
	maxInflight = 16
)

// Config: Verbindung zum Zwischenspeicher.
type Config struct {
	Enabled       bool
	Addr          string // host:port (extern)
	Socket        string // lokaler Modus: Pfad des Unix-Sockets; dann sind Addr, TLS und Zielprüfung ohne Bedeutung
	User          string // leer = nur Kennwort
	Password      string
	TLS           bool
	AllowLoopback bool   // lokaler Modus: nur 127.0.0.1/::1, Klartext erlaubt; sonst Loopback verboten und TLS Pflicht
	Instance      string // Installationskennung im Schlüssel (Pflicht)
	Budget        time.Duration
	OpTimeout     time.Duration
	BreakerFor    time.Duration // 0 = 5 s
}

type genEntry struct {
	val string
	at  time.Time
}

// Manager verwaltet die Verbindung, den Schutzschalter und die Generationen.
type Manager struct {
	mu        sync.RWMutex // nie während Netzzugriffen gehalten
	cfg       Config
	run_      string // zufällige Läufer-Kennung: jeder Start und jede Neueinrichtung bekommt einen eigenen Namensraum
	cl        *client
	epoch     uint64 // zählt Konfigurationen
	tripSeq   uint64 // zählt das Öffnen des Schutzschalters
	tripped   bool
	openUntil time.Time
	probing   atomic.Bool
	inflight  atomic.Int32 // gleichzeitige Zugriffe auf den Dienst (begrenzt)
	lastErr   string
	lastOK    time.Time
	gens      map[string]genEntry
	fresh     map[string]bool   // Token dieses Bereichs wurde in dieser Konfiguration gesetzt/gelesen
	bumpN     map[string]uint64 // zählt Bumps je Bereich

	hits, misses, errs, fallbacks atomic.Int64
}

var def = New()

// Default: der Zwischenspeicher dieses Prozesses (ausgeschaltet, bis ihn das PDH einrichtet).
func Default() *Manager { return def }

// New liefert einen ausgeschalteten Manager.
func New() *Manager {
	return &Manager{gens: map[string]genEntry{}, fresh: map[string]bool{}, bumpN: map[string]uint64{}}
}

// Configure setzt die Verbindung neu. Eine Änderung verwirft Verbindungen, Schutzschalter und alle gemerkten Token;
// jeder Bereich wird beim nächsten Zugriff mit einem neuen Token entwertet. Ohne Installationskennung bleibt der
// Zwischenspeicher aus (keine gemeinsame Vorgabe).
func (m *Manager) Configure(cfg Config) {
	if cfg.Budget <= 0 {
		cfg.Budget = DefaultBudget
	}
	if cfg.OpTimeout <= 0 {
		cfg.OpTimeout = cfg.Budget
	}
	if strings.TrimSpace(cfg.Instance) == "" {
		cfg.Enabled = false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cl != nil {
		m.cl.close()
		m.cl = nil
	}
	m.cfg = cfg
	m.run_ = newToken()[:16] // eigener Namensraum je Konfiguration (siehe prefix)
	m.epoch++
	m.tripped, m.openUntil = false, time.Time{}
	m.lastErr = ""
	m.gens = map[string]genEntry{}
	m.fresh = map[string]bool{}
	m.bumpN = map[string]uint64{}
	if cfg.Enabled && (strings.TrimSpace(cfg.Addr) != "" || cfg.Socket != "") {
		m.cl = newClient(cfg)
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

func (m *Manager) budget(ctx context.Context) (context.Context, context.CancelFunc) {
	m.mu.RLock()
	b := m.cfg.Budget
	m.mu.RUnlock()
	if b <= 0 {
		b = DefaultBudget
	}
	return context.WithTimeout(ctx, b)
}

// classify macht aus jedem Fehler einen festen, ungefährlichen Text (nie rohe Dienst- oder Netztexte).
func classify(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ErrTarget), errors.Is(err, ErrPlain), errors.Is(err, ErrAuth), errors.Is(err, ErrProtocol),
		errors.Is(err, ErrDisabled), errors.Is(err, ErrUnavailable), errors.Is(err, ErrStale), errors.Is(err, ErrTimeout):
		return err
	case IsServerError(err):
		low := strings.ToLower(err.Error())
		if strings.Contains(low, "auth") || strings.Contains(low, "wrongpass") || strings.Contains(low, "noperm") {
			return ErrAuth
		}
		return ErrProtocol
	case errors.Is(err, context.DeadlineExceeded):
		return ErrTimeout
	}
	var ne interface{ Timeout() bool }
	if errors.As(err, &ne) && ne.Timeout() {
		return ErrTimeout
	}
	return ErrUnavailable
}

// run führt einen Befehl aus und pflegt den Schutzschalter. Der Schalter öffnet bei jedem Fehler (auch Anmelde- und
// Protokollfehlern); ist er offen, darf nach Ablauf nur ein Zugriff gleichzeitig prüfen. Kein Netzzugriff unter dem Mutex.
func (m *Manager) run(ctx context.Context, args ...string) (any, error) {
	m.mu.RLock()
	cl, ep, on, tripped, until, seq := m.cl, m.epoch, m.cfg.Enabled, m.tripped, m.openUntil, m.tripSeq
	m.mu.RUnlock()
	if !on || cl == nil {
		return nil, ErrDisabled
	}
	if tripped {
		if time.Now().Before(until) || !m.probing.CompareAndSwap(false, true) {
			return nil, ErrUnavailable
		}
		defer m.probing.Store(false)
	}
	if m.inflight.Add(1) > maxInflight {
		m.inflight.Add(-1)
		return nil, ErrUnavailable // überlastet: lieber Datenbank als Warteschlange vor dem Zwischenspeicher
	}
	v, err := cl.do(ctx, args...)
	m.inflight.Add(-1)
	err = classify(err)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cl != cl || m.epoch != ep { // zwischendurch neu eingerichtet: das Ergebnis gehört zur alten Konfiguration
		return nil, ErrStale
	}
	late := seq < m.tripSeq // gestartet, bevor der Schalter zuletzt öffnete: eine verspätete Antwort
	if err == nil {
		if !late { // nur eine Antwort, die nach dem Öffnen angefragt wurde, schließt den Schalter
			m.tripped, m.openUntil, m.lastOK, m.lastErr = false, time.Time{}, time.Now(), ""
		}
		return v, nil
	}
	m.errs.Add(1)
	m.lastErr = err.Error()
	if late {
		return nil, err // gestartet, bevor der Schalter zuletzt öffnete: ein verspäteter Fehler öffnet ihn nie (neu)
	}
	m.tripSeq++
	m.tripped = true
	bf := m.cfg.BreakerFor
	if bf <= 0 {
		bf = breakerOpen
	}
	m.openUntil = time.Now().Add(bf)
	return nil, err
}

func (m *Manager) prefix() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return "pdh:v1:" + m.cfg.Instance + ":" + m.run_ + ":"
}

// genKeyTTL: so lange lebt das Token eines Bereichs im Dienst. Fehlt es danach, wird ein NEUES gesetzt (nie ein altes
// wiederbelebt); so bleiben auch die Token früherer Läufe nicht liegen.
const genKeyTTL = 2 * time.Hour

var genTTLSeconds = strconv.Itoa(int(genKeyTTL / time.Second))

func newToken() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic("zufallsquelle nicht verfügbar: " + err.Error())
	}
	return hex.EncodeToString(b)
}

// invalidate: der Bereich gilt lokal sofort als entwertet und gesperrt, bis ein neues Token steht.
func (m *Manager) invalidate(area string) {
	m.mu.Lock()
	m.bumpN[area]++
	delete(m.gens, area)
	m.fresh[area] = false
	m.mu.Unlock()
}

// setGenIf übernimmt ein Token nur, wenn sich seit dem Beginn der Operation weder Konfiguration noch Bump geändert haben.
func (m *Manager) setGenIf(area, val string, ep, bn uint64) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.epoch != ep || m.bumpN[area] != bn {
		return "", ErrStale
	}
	m.gens[area] = genEntry{val: val, at: time.Now()}
	m.fresh[area] = true
	return val, nil
}

// generation liefert das Token des Bereichs. Beim ersten Zugriff nach (Neu-)Konfiguration oder nach einem Bump wird ein
// NEUES Token gesetzt; scheitert das, gibt es einen Fehler (Bereich gesperrt).
func (m *Manager) generation(ctx context.Context, area string) (string, error) {
	m.mu.RLock()
	e, have := m.gens[area]
	fresh, ep, bn := m.fresh[area], m.epoch, m.bumpN[area]
	m.mu.RUnlock()
	if fresh && have && time.Since(e.at) < genTTL {
		return e.val, nil
	}
	gkey := m.prefix() + "g:" + area
	if !fresh {
		tok := newToken()
		if _, err := m.run(ctx, "SET", gkey, tok, "EX", genTTLSeconds); err != nil {
			return "", err
		}
		return m.setGenIf(area, tok, ep, bn)
	}
	v, err := m.run(ctx, "GET", gkey)
	if err != nil {
		return "", err
	}
	if b, _ := v.([]byte); len(b) > 0 {
		return m.setGenIf(area, string(b), ep, bn)
	}
	// Token fehlt (verdrängt oder geleert): ein NEUES setzen, nie ein altes wiederbeleben
	tok := newToken()
	if _, err := m.run(ctx, "SET", gkey, tok, "NX", "EX", genTTLSeconds); err != nil {
		return "", err
	}
	v, err = m.run(ctx, "GET", gkey)
	if err != nil {
		return "", err
	}
	b, _ := v.([]byte)
	if len(b) == 0 {
		return "", ErrUnavailable
	}
	return m.setGenIf(area, string(b), ep, bn)
}

// Generation liefert das aktuelle Token des Bereichs. Wer einen Wert aus der Datenbank liest und danach
// zwischenspeichert, holt es VOR dem Lesen und schreibt mit SetAt.
func (m *Manager) Generation(ctx context.Context, area string) (string, error) {
	ctx, cancel := m.budget(ctx)
	defer cancel()
	return m.generation(ctx, area)
}

func (m *Manager) get(ctx context.Context, area, key string) ([]byte, bool, error) {
	g, err := m.generation(ctx, area)
	if err != nil {
		return nil, false, err
	}
	v, err := m.run(ctx, "GET", m.prefix()+area+":"+g+":"+key)
	if err != nil {
		return nil, false, err
	}
	// Das Token darf sich während des Lesens nicht geändert haben (Bump zwischendurch = kein Treffer)
	m.mu.RLock()
	cur, ok := m.gens[area]
	m.mu.RUnlock()
	if !ok || cur.val != g {
		return nil, false, ErrStale
	}
	b, _ := v.([]byte)
	if b == nil {
		m.misses.Add(1)
		return nil, false, nil
	}
	m.hits.Add(1)
	return b, true, nil
}

// Get liest einen Eintrag. ok=false ohne Fehler = nicht vorhanden; mit Fehler = nicht lesbar (der Aufrufer
// behandelt beides gleich: Datenbank fragen).
func (m *Manager) Get(ctx context.Context, area, key string) ([]byte, bool, error) {
	ctx, cancel := m.budget(ctx)
	defer cancel()
	return m.get(ctx, area, key)
}

func (m *Manager) setAt(ctx context.Context, area, gen, key string, val []byte, ttl time.Duration) error {
	if ttl <= 0 {
		return errors.New("Zwischenspeicher: Ablaufzeit fehlt")
	}
	if ttl > MaxTTL {
		ttl = MaxTTL
	}
	if len(val) > maxValue {
		return errors.New("Zwischenspeicher: Wert zu groß")
	}
	// ein Ergebnis, das zu einem älteren Token gelesen wurde, wird nie abgelegt
	m.mu.RLock()
	cur, ok := m.gens[area]
	fresh := m.fresh[area]
	m.mu.RUnlock()
	if !ok || !fresh || cur.val != gen {
		return ErrStale
	}
	ms := ttl.Milliseconds()
	if ms < 1 {
		ms = 1
	}
	_, err := m.run(ctx, "SET", m.prefix()+area+":"+gen+":"+key, string(val), "PX", strconv.FormatInt(ms, 10))
	return err
}

// SetAt schreibt unter dem vorher mit Generation gelesenen Token (Lebensdauer höchstens MaxTTL). Hat sich das Token seither
// geändert, wird nichts abgelegt (ErrStale).
func (m *Manager) SetAt(ctx context.Context, area, gen, key string, val []byte, ttl time.Duration) error {
	ctx, cancel := m.budget(ctx)
	defer cancel()
	return m.setAt(ctx, area, gen, key, val, ttl)
}

// Set: Generation holen und schreiben.
func (m *Manager) Set(ctx context.Context, area, key string, val []byte, ttl time.Duration) error {
	ctx, cancel := m.budget(ctx)
	defer cancel()
	g, err := m.generation(ctx, area)
	if err != nil {
		return err
	}
	return m.setAt(ctx, area, g, key, val, ttl)
}

// Del löscht einen einzelnen Eintrag.
func (m *Manager) Del(ctx context.Context, area, key string) error {
	ctx, cancel := m.budget(ctx)
	defer cancel()
	g, err := m.generation(ctx, area)
	if err != nil {
		return err
	}
	_, err = m.run(ctx, "DEL", m.prefix()+area+":"+g+":"+key)
	return err
}

// Bump entwertet alle Einträge des Bereichs: zuerst lokal sperren, dann ein neues Token setzen. Gelingt das nicht, bleibt der
// Bereich gesperrt (Get/Set melden Fehler), bis ein späterer Zugriff ein neues Token setzen konnte.
func (m *Manager) Bump(ctx context.Context, area string) error {
	if !m.Enabled() {
		return ErrDisabled
	}
	ctx, cancel := m.budget(ctx)
	defer cancel()
	m.invalidate(area)
	_, err := m.generation(ctx, area)
	return err
}

// Ping prüft die Verbindung.
func (m *Manager) Ping(ctx context.Context) error {
	ctx, cancel := m.budget(ctx)
	defer cancel()
	_, err := m.run(ctx, "PING")
	return err
}

// SelfTest: schreiben, lesen, ablaufen lassen – bevor „PDH nutzt Valkey“ eingeschaltet wird. Läuft mit der Frist des
// Aufrufers (nicht mit dem knappen Budget des Betriebs).
func (m *Manager) SelfTest(ctx context.Context) error {
	if _, err := m.run(ctx, "PING"); err != nil {
		return err
	}
	const area = "selftest"
	g, err := m.generation(ctx, area)
	if err != nil {
		return err
	}
	if err := m.setAt(ctx, area, g, "probe", []byte("ok"), 300*time.Millisecond); err != nil {
		return err
	}
	b, ok, err := m.get(ctx, area, "probe")
	if err != nil {
		return err
	}
	if !ok || string(b) != "ok" {
		return ErrProtocol
	}
	time.Sleep(400 * time.Millisecond)
	if _, ok, err := m.get(ctx, area, "probe"); err != nil {
		return err
	} else if ok {
		return ErrProtocol
	}
	return nil
}

// HealthWord: Zustand für /health ohne Netzzugriff: "aus", "ok" oder "gestört".
func (m *Manager) HealthWord() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	switch {
	case !m.cfg.Enabled || m.cl == nil:
		return "aus"
	case m.tripped || m.lastErr != "":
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
	LastError string    `json:"last_error,omitempty"` // fester Text, nie roh vom Dienst
	LastOK    time.Time `json:"last_ok,omitempty"`
	Hits      int64     `json:"hits"`
	Misses    int64     `json:"misses"`
	Errors    int64     `json:"errors"`
	Fallbacks int64     `json:"fallbacks"`
	// Werte des Dienstes aus INFO (Serverauslastung); Zähler gelten seit seinem Start
	MaxBytes     int64         `json:"max_bytes,omitempty"`
	Policy       string        `json:"policy,omitempty"`
	Evicted      int64         `json:"evicted"`
	ServerHits   int64         `json:"server_hits"`
	ServerMisses int64         `json:"server_misses"`
	Latency      time.Duration `json:"latency,omitempty"` // Antwortzeit dieser Abfrage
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
	ctx, cancel := m.budget(ctx)
	defer cancel()
	start := time.Now()
	v, err := m.run(ctx, "INFO")
	st.Latency = time.Since(start)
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
		case "maxmemory":
			st.MaxBytes, _ = strconv.ParseInt(val, 10, 64)
		case "maxmemory_policy":
			st.Policy = val
		case "evicted_keys":
			st.Evicted, _ = strconv.ParseInt(val, 10, 64)
		case "keyspace_hits":
			st.ServerHits, _ = strconv.ParseInt(val, 10, 64)
		case "keyspace_misses":
			st.ServerMisses, _ = strconv.ParseInt(val, 10, 64)
		}
		if strings.HasPrefix(k, "db") && strings.HasPrefix(val, "keys=") {
			if n, _, _ := strings.Cut(strings.TrimPrefix(val, "keys="), ","); n != "" {
				st.Keys, _ = strconv.ParseInt(n, 10, 64)
			}
		}
	}
	return st
}
