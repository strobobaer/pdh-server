package web

import (
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/rs/zerolog/log"
)

// Bremse gegen das Raten von Zugangsdaten. Je Konto (innen und außen getrennt)
// wächst die Wartezeit mit jedem Fehlversuch, je Absenderadresse gilt ein
// grobes Fenster. Beide Server teilen sich die Zähler in auth_throttle; ein
// Spiegel (nur lesen) zählt im eigenen Speicher.
const (
	throttleFreeFails   = 5
	throttleFirstWait   = 30 * time.Second
	throttleMaxWait     = 15 * time.Minute
	throttleForget      = 24 * time.Hour
	senderMaxFails      = 20
	senderNetMaxFails   = 100 // zweite Stufe: /64 einer öffentlichen IPv6-Adresse (auth_origin.go)
	senderWindow        = 10 * time.Minute
	senderBlock         = 15 * time.Minute
	throttleNotifyEvery = time.Hour
	throttleKeepRows    = 48 * time.Hour // Zeilen ohne Bewegung werden aufgeräumt
	// throttleCleanupTimeout: so lange darf das Zurückrollen einer gescheiterten Zählung dauern.
	throttleCleanupTimeout = 2 * time.Second
)

// senderLimit: Fehlversuche je Fenster für diesen Absender-Schlüssel.
func senderLimit(key string) int {
	if strings.HasPrefix(key, senderNetPrefix) {
		return senderNetMaxFails
	}
	return senderMaxFails
}

// errThrottleFull: Der Speicher am Spiegel ist voll mit laufenden Sperren – ein neuer Schlüssel hat
// gerade keinen Platz. Die Anmeldung antwortet wie bei voller Warteschlange.
var errThrottleFull = errors.New("bremse: speicher voll mit laufenden sperren")

// throttleCleanupCtx: eigener, kurzer Kontext fürs Aufräumen (Rollback) – unabhängig vom Abbruch
// der Anfrage, aber nie ohne Frist.
func throttleCleanupCtx(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), throttleCleanupTimeout)
}

// accountWait: Wartezeit nach dem n-ten Fehlversuch hintereinander.
func accountWait(fails int) time.Duration {
	if fails < throttleFreeFails {
		return 0
	}
	w := throttleFirstWait
	for i := throttleFreeFails; i < fails; i++ {
		w *= 2
		if w >= throttleMaxWait {
			return throttleMaxWait
		}
	}
	if w > throttleMaxWait {
		return throttleMaxWait
	}
	return w
}

// accountKey: Schlüssel der Bremse je Konto und Zone ("innen"/"aussen").
// Ohne bekanntes Konto zählt der eingegebene, normalisierte Name – als SHA-256 (feste Länge, kein
// Anmeldename im Klartext in der Tabelle).
func accountKey(zone, userID, identifier string) string {
	if userID != "" {
		return "konto:" + zone + ":" + userID
	}
	sum := sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(identifier))))
	return "konto:" + zone + ":n:" + hex.EncodeToString(sum[:])
}

// throttleState: Stand nach einem Fehlversuch. Notify ist wahr, wenn dieser
// Aufruf die Sperre meldet (höchstens einmal je Stunde und Schlüssel, auch
// über beide Server).
type throttleState struct {
	Fails        int
	BlockedUntil time.Time
	Notify       bool
}

type throttleStore interface {
	// Blocked liefert das Ende der Sperre, sonst den Nullwert.
	Blocked(ctx context.Context, key string, now time.Time) (time.Time, error)
	FailAccount(ctx context.Context, key string, now time.Time) (throttleState, error)
	FailSender(ctx context.Context, key string, now time.Time) (throttleState, error)
	// FailBoth zählt einen Fehlversuch am Konto (akey, "" = keines) und an allen Absender-Schlüsseln
	// zusammen (Datenbank: eine Transaktion). snd: Fehlversuche des ersten Schlüssels, Sperre bis zum
	// spätesten Ende aller Absender-Schlüssel.
	FailBoth(ctx context.Context, akey string, skeys []string, now time.Time) (acc, snd throttleState, err error)
	Reset(ctx context.Context, key string) error
}

// mergeSender fasst die Stände der Absender-Schlüssel zusammen.
func mergeSender(states []throttleState) throttleState {
	var out throttleState
	for i, st := range states {
		if i == 0 {
			out.Fails = st.Fails
		}
		if st.BlockedUntil.After(out.BlockedUntil) {
			out.BlockedUntil = st.BlockedUntil
		}
	}
	return out
}

// throttle wählt den Speicher: am Spiegel (darf nicht schreiben) und ohne
// Datenbank der gemeinsame Speicher dieses Servers, sonst die Datenbank.
func (h *Handler) throttle() throttleStore {
	if h.Mirror().On || h.db == nil {
		h.throttleOnce.Do(func() { h.throttleMem = &memThrottle{} })
		return h.throttleMem
	}
	return &dbThrottle{db: h.db}
}

// ---- Speicher ----

type throttleRow struct {
	Fails        int
	WindowStart  time.Time
	BlockedUntil time.Time
	NotifiedAt   time.Time
	UpdatedAt    time.Time
}

// memThrottleMax: höchstens so viele Einträge im Speicher (Spiegel). Für einen neuen Schlüssel fällt
// der am längsten nicht berührte Eintrag ohne laufende Sperre heraus – laufende Sperren nie. Sind
// alle gesperrt, bekommt ein neuer Schlüssel vorübergehend keinen Platz (errThrottleFull).
const (
	memThrottleMax = 10000
	memSweepEvery  = time.Minute // Bereinigung alter Einträge höchstens so oft
)

type memEntry struct {
	key string
	row throttleRow
}

type memThrottle struct {
	mu        sync.Mutex
	max       int                      // 0 = memThrottleMax (Tests stellen kleiner)
	m         map[string]*list.Element // Wert: *memEntry
	lru       *list.List               // vorne der am längsten nicht berührte Eintrag
	lastSweep time.Time
}

func (m *memThrottle) limit() int {
	if m.max > 0 {
		return m.max
	}
	return memThrottleMax
}

func (m *memThrottle) init() {
	if m.m == nil {
		m.m = map[string]*list.Element{}
		m.lru = list.New()
	}
}

// reserve schafft Platz für alle noch fehlenden Schlüssel, bevor gezählt wird – so zählt ein Aufruf
// alle Schlüssel oder keinen. Verdrängt werden nur Einträge ohne laufende Sperre (die ältesten zuerst)
// und nie einer der Schlüssel dieses Aufrufs.
func (m *memThrottle) reserve(now time.Time, keys ...string) error {
	m.init()
	m.sweep(now)
	missing := 0
	for _, k := range keys {
		if k != "" && m.m[k] == nil {
			missing++
		}
	}
	for len(m.m)+missing > m.limit() {
		if !m.evict(now, keys) {
			return errThrottleFull
		}
	}
	return nil
}

// size: Zahl der Einträge (Tests).
func (m *memThrottle) size() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.m)
}

// sweep räumt Einträge ohne Bewegung seit throttleKeepRows – höchstens einmal je memSweepEvery und
// nur von vorne (die ältesten), bis zum ersten frischen; kein voller Durchlauf.
func (m *memThrottle) sweep(now time.Time) {
	if !m.lastSweep.IsZero() && now.Sub(m.lastSweep) < memSweepEvery {
		return
	}
	m.lastSweep = now
	for el := m.lru.Front(); el != nil; {
		e := el.Value.(*memEntry)
		if now.Sub(e.row.UpdatedAt) <= throttleKeepRows {
			break
		}
		next := el.Next()
		m.lru.Remove(el)
		delete(m.m, e.key)
		el = next
	}
}

// evict nimmt den am längsten nicht berührten Eintrag ohne laufende Sperre heraus (keiner aus keep).
// false: Es gibt keinen solchen Eintrag.
func (m *memThrottle) evict(now time.Time, keep []string) bool {
	for el := m.lru.Front(); el != nil; el = el.Next() {
		e := el.Value.(*memEntry)
		if e.row.BlockedUntil.After(now) || containsKey(keep, e.key) {
			continue
		}
		m.lru.Remove(el)
		delete(m.m, e.key)
		return true
	}
	return false
}

func containsKey(keys []string, k string) bool {
	for _, x := range keys {
		if x == k {
			return true
		}
	}
	return false
}

// row liefert die Zeile zum Schlüssel; fehlt sie, wird sie angelegt – Platz hat reserve geschaffen.
func (m *memThrottle) row(key string, now time.Time) *throttleRow {
	if el := m.m[key]; el != nil {
		m.lru.MoveToBack(el)
		return &el.Value.(*memEntry).row
	}
	e := &memEntry{key: key, row: throttleRow{WindowStart: now}}
	m.m[key] = m.lru.PushBack(e)
	return &e.row
}

func (m *memThrottle) Blocked(_ context.Context, key string, now time.Time) (time.Time, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if el := m.m[key]; el != nil {
		if r := &el.Value.(*memEntry).row; r.BlockedUntil.After(now) {
			return r.BlockedUntil, nil
		}
	}
	return time.Time{}, nil
}

func (m *memThrottle) FailAccount(_ context.Context, key string, now time.Time) (throttleState, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.reserve(now, key); err != nil {
		return throttleState{}, err
	}
	return m.failAccount(key, now), nil
}

func (m *memThrottle) failAccount(key string, now time.Time) throttleState {
	r := m.row(key, now)
	if !r.UpdatedAt.IsZero() && now.Sub(r.UpdatedAt) > throttleForget {
		*r = throttleRow{WindowStart: now}
	}
	r.Fails++
	r.UpdatedAt = now
	st := throttleState{Fails: r.Fails}
	if w := accountWait(r.Fails); w > 0 {
		r.BlockedUntil = now.Add(w)
		st.BlockedUntil = r.BlockedUntil
		if r.NotifiedAt.IsZero() || now.Sub(r.NotifiedAt) > throttleNotifyEvery {
			r.NotifiedAt = now
			st.Notify = true
		}
	} else {
		r.BlockedUntil = time.Time{}
	}
	return st
}

func (m *memThrottle) FailSender(_ context.Context, key string, now time.Time) (throttleState, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.reserve(now, key); err != nil {
		return throttleState{}, err
	}
	return m.failSender(key, now), nil
}

func (m *memThrottle) failSender(key string, now time.Time) throttleState {
	r := m.row(key, now)
	if r.Fails == 0 || now.Sub(r.WindowStart) > senderWindow {
		r.Fails, r.WindowStart = 0, now
		r.BlockedUntil = time.Time{}
	}
	r.Fails++
	r.UpdatedAt = now
	if r.Fails >= senderLimit(key) {
		r.BlockedUntil = now.Add(senderBlock)
	}
	return throttleState{Fails: r.Fails, BlockedUntil: r.BlockedUntil}
}

// FailBoth zählt Konto und Absender unter einer Sperre – alle oder keinen.
func (m *memThrottle) FailBoth(_ context.Context, akey string, skeys []string, now time.Time) (throttleState, throttleState, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.reserve(now, append([]string{akey}, skeys...)...); err != nil {
		return throttleState{}, throttleState{}, err
	}
	var acc throttleState
	if akey != "" {
		acc = m.failAccount(akey, now)
	}
	snd := make([]throttleState, 0, len(skeys))
	for _, k := range skeys {
		snd = append(snd, m.failSender(k, now))
	}
	return acc, mergeSender(snd), nil
}

func (m *memThrottle) Reset(_ context.Context, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if el := m.m[key]; el != nil {
		m.lru.Remove(el)
		delete(m.m, key)
	}
	return nil
}

// ---- Datenbank (gemeinsam für beide Server) ----

type dbThrottle struct{ db *pgxpool.Pool }

func (d *dbThrottle) Blocked(ctx context.Context, key string, now time.Time) (time.Time, error) {
	var until time.Time
	err := d.db.QueryRow(ctx,
		`SELECT blocked_until FROM auth_throttle WHERE key = $1 AND blocked_until > $2`, key, now).Scan(&until)
	if errors.Is(err, pgx.ErrNoRows) {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, err
	}
	return until, nil
}

// Zählen und Sperren in einer Anweisung: Zwei Server und parallele Aufrufe
// verlieren keine Zählung, und notified_at wird nur einmal gesetzt. Die Zeit
// kommt aus dem Aufruf ($2), nicht aus der Datenbank. Notify steht fest, wenn
// notified_at genau diesem Aufruf gehört (Mikrosekunden); Aufrufe brauchen
// daher verschiedene Zeiten, was echte Uhren erfüllen.
const (
	// n = Fehlversuche nach diesem Aufruf
	accNew = `(CASE WHEN auth_throttle.updated_at < $2::timestamptz - make_interval(secs => $3::float8)
	               THEN 1 ELSE auth_throttle.fails + 1 END)`
	// Wartezeit in Sekunden nach n Fehlversuchen
	accWait = `(CASE WHEN ` + accNew + ` < $4 THEN 0
	               ELSE LEAST($5::float8 * power(2, LEAST(` + accNew + ` - $4, 30)), $6::float8) END)`
	sqlFailAccount = `
INSERT INTO auth_throttle (key, fails, window_start, blocked_until, notified_at, updated_at)
VALUES ($1, 1, $2, NULL, NULL, $2)
ON CONFLICT (key) DO UPDATE SET
  fails = ` + accNew + `,
  window_start = CASE WHEN auth_throttle.updated_at < $2::timestamptz - make_interval(secs => $3::float8)
                      THEN $2 ELSE auth_throttle.window_start END,
  blocked_until = CASE WHEN ` + accWait + ` > 0
                       THEN $2::timestamptz + make_interval(secs => ` + accWait + `) ELSE NULL END,
  notified_at = CASE
      WHEN ` + accWait + ` > 0 AND (
           auth_throttle.updated_at < $2::timestamptz - make_interval(secs => $3::float8)
           OR auth_throttle.notified_at IS NULL
           OR auth_throttle.notified_at < $2::timestamptz - make_interval(secs => $7::float8))
      THEN $2
      WHEN auth_throttle.updated_at < $2::timestamptz - make_interval(secs => $3::float8) THEN NULL
      ELSE auth_throttle.notified_at END,
  updated_at = $2
RETURNING fails, blocked_until, notified_at`

	sqlFailSender = `
INSERT INTO auth_throttle (key, fails, window_start, blocked_until, notified_at, updated_at)
VALUES ($1, 1, $2, NULL, NULL, $2)
ON CONFLICT (key) DO UPDATE SET
  fails = CASE WHEN auth_throttle.window_start < $2::timestamptz - make_interval(secs => $3::float8)
               THEN 1 ELSE auth_throttle.fails + 1 END,
  window_start = CASE WHEN auth_throttle.window_start < $2::timestamptz - make_interval(secs => $3::float8)
                      THEN $2 ELSE auth_throttle.window_start END,
  blocked_until = CASE
      WHEN (CASE WHEN auth_throttle.window_start < $2::timestamptz - make_interval(secs => $3::float8)
                 THEN 1 ELSE auth_throttle.fails + 1 END) >= $4
        THEN $2::timestamptz + make_interval(secs => $5::float8)
      WHEN auth_throttle.window_start < $2::timestamptz - make_interval(secs => $3::float8) THEN NULL
      ELSE auth_throttle.blocked_until END,
  updated_at = $2
RETURNING fails, blocked_until`
)

// rowQuerier (app_admin.go): Pool oder Transaktion.

func failAccountQ(ctx context.Context, q rowQuerier, key string, now time.Time) (throttleState, error) {
	var fails int
	var blocked, notified *time.Time
	err := q.QueryRow(ctx, sqlFailAccount, key, now, throttleForget.Seconds(), throttleFreeFails,
		throttleFirstWait.Seconds(), throttleMaxWait.Seconds(), throttleNotifyEvery.Seconds()).
		Scan(&fails, &blocked, &notified)
	if err != nil {
		return throttleState{}, err
	}
	st := throttleState{Fails: fails}
	if blocked != nil && blocked.After(now) {
		st.BlockedUntil = *blocked
	}
	st.Notify = !st.BlockedUntil.IsZero() && notified != nil && notified.Equal(now)
	return st, nil
}

func failSenderQ(ctx context.Context, q rowQuerier, key string, now time.Time) (throttleState, error) {
	var fails int
	var blocked *time.Time
	err := q.QueryRow(ctx, sqlFailSender, key, now, senderWindow.Seconds(), senderLimit(key),
		senderBlock.Seconds()).Scan(&fails, &blocked)
	if err != nil {
		return throttleState{}, err
	}
	st := throttleState{Fails: fails}
	if blocked != nil && blocked.After(now) {
		st.BlockedUntil = *blocked
	}
	return st, nil
}

func (d *dbThrottle) FailAccount(ctx context.Context, key string, now time.Time) (throttleState, error) {
	now = now.UTC().Truncate(time.Microsecond)
	st, err := failAccountQ(ctx, d.db, key, now)
	if err != nil {
		return throttleState{}, err
	}
	d.sweep(ctx)
	return st, nil
}

func (d *dbThrottle) FailSender(ctx context.Context, key string, now time.Time) (throttleState, error) {
	now = now.UTC().Truncate(time.Microsecond)
	st, err := failSenderQ(ctx, d.db, key, now)
	if err != nil {
		return throttleState{}, err
	}
	d.sweep(ctx)
	return st, nil
}

// FailBoth zählt Konto und Absender in einer Transaktion: alle oder keiner. Reihenfolge immer erst
// Konto, dann die Absender-Schlüssel (volle Adresse vor /64) – so warten zwei Server nie über Kreuz
// aufeinander. Das Zurückrollen hat eine eigene, kurze Frist (throttleCleanupCtx).
func (d *dbThrottle) FailBoth(ctx context.Context, akey string, skeys []string, now time.Time) (throttleState, throttleState, error) {
	now = now.UTC().Truncate(time.Microsecond)
	tx, err := d.db.Begin(ctx)
	if err != nil {
		return throttleState{}, throttleState{}, err
	}
	defer func() {
		rctx, cancel := throttleCleanupCtx(ctx)
		defer cancel()
		_ = tx.Rollback(rctx)
	}()
	var acc throttleState
	if akey != "" {
		if acc, err = failAccountQ(ctx, tx, akey, now); err != nil {
			return throttleState{}, throttleState{}, err
		}
	}
	snd := make([]throttleState, 0, len(skeys))
	for _, k := range skeys {
		st, err := failSenderQ(ctx, tx, k, now)
		if err != nil {
			return throttleState{}, throttleState{}, err
		}
		snd = append(snd, st)
	}
	if err := tx.Commit(ctx); err != nil {
		return throttleState{}, throttleState{}, err
	}
	d.sweep(ctx)
	return acc, mergeSender(snd), nil
}
func (d *dbThrottle) Reset(ctx context.Context, key string) error {
	_, err := d.db.Exec(ctx, `DELETE FROM auth_throttle WHERE key = $1`, key)
	return err
}

// sweep räumt Zeilen ohne Bewegung auf. Ein Fehler hier darf den Aufruf nicht
// scheitern lassen; der Schlüssel kommt nie ins Protokoll (kann einen
// Anmeldenamen enthalten).
func (d *dbThrottle) sweep(ctx context.Context) {
	if _, err := d.db.Exec(ctx, `DELETE FROM auth_throttle WHERE updated_at < now() - interval '2 days'`); err != nil {
		log.Warn().Err(err).Str("bereich", "auth").Msg("bremse: alte zeilen nicht aufgeräumt")
	}
}
