package web

import (
	"container/heap"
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

// throttleHolder: Speicher mit begrenztem Platz (Spiegel) halten vor dem Vergleich Platz für die
// Schlüssel vor. Die Datenbank braucht das nicht.
type throttleHolder interface {
	// Hold: must braucht Platz (alle oder keiner, sonst errThrottleFull), may bekommt ihn nur, soweit
	// welcher da ist; held nennt die vorgehaltenen Schlüssel aus may. release bekommt die Zeit der
	// Freigabe (dieselbe Zeitquelle wie now): Danach werden die Einträge eingeordnet.
	Hold(ctx context.Context, must, may []string, now time.Time) (held []string, release func(now time.Time), err error)
}

// throttleHold hält Platz vor, wenn der Speicher das braucht; sonst gelten alle Schlüssel als vorgehalten.
func throttleHold(ctx context.Context, store throttleStore, now time.Time, must, may []string) ([]string, func(time.Time), error) {
	if hs, ok := store.(throttleHolder); ok {
		return hs.Hold(ctx, must, may, now)
	}
	return may, func(time.Time) {}, nil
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

// memThrottleMax: höchstens so viele Einträge für Absender und unbekannte Namen im Speicher (Spiegel).
// Für einen neuen Schlüssel fällt der am längsten nicht berührte Eintrag ohne laufende Sperre heraus
// (abgelaufene Sperren zuerst) – laufende Sperren und vorgehaltene Einträge nie, und nur, wenn danach
// der ganze Aufruf Platz hat. Sind alle gesperrt, bekommt ein neuer Schlüssel vorübergehend keinen
// Platz (errThrottleFull): Ein unbekannter Name wird dann ohne Vergleich abgewiesen, eine Karte einer
// neuen Adresse ohne Nachschlagen; beim Passwort wird ein neuer Absender für diesen Versuch nicht gezählt. Schlüssel echter Konten zählen
// nicht mit und bekommen immer Platz (ihre Zahl begrenzen die Benutzer): Echte Konten melden sich auch
// bei vollem Speicher an, und die Konto-Bremse greift weiter.
const (
	memThrottleMax = 10000
	memSweepEvery  = time.Minute // Bereinigung alter Einträge höchstens so oft
)

type memEntry struct {
	key  string
	row  throttleRow
	real bool          // Schlüssel eines echten Kontos (realAccountKey)
	pins int           // von laufenden Anmeldungen vorgehalten (Hold): nie verdrängen, dann nicht in open
	el   *list.Element // in open (ohne laufende Sperre, nicht vorgehalten) bzw. accts (echte Konten)
	hidx int           // Platz im Heap der gesperrten Einträge, −1 = nicht darin
}

// blockHeap: Einträge mit laufender Sperre, die früheste zuerst – abgelaufene wandern ohne Suche
// zurück zu den verdrängbaren.
type blockHeap []*memEntry

func (b blockHeap) Len() int           { return len(b) }
func (b blockHeap) Less(i, j int) bool { return b[i].row.BlockedUntil.Before(b[j].row.BlockedUntil) }
func (b blockHeap) Swap(i, j int) {
	b[i], b[j] = b[j], b[i]
	b[i].hidx, b[j].hidx = i, j
}
func (b *blockHeap) Push(x any) {
	e := x.(*memEntry)
	e.hidx = len(*b)
	*b = append(*b, e)
}
func (b *blockHeap) Pop() any {
	old := *b
	e := old[len(old)-1]
	old[len(old)-1] = nil
	*b = old[:len(old)-1]
	e.hidx = -1
	return e
}

type memThrottle struct {
	mu        sync.Mutex
	max       int // 0 = memThrottleMax (Tests stellen kleiner)
	m         map[string]*memEntry
	open      *list.List // Absender/unbekannte Namen ohne laufende Sperre; vorne der am längsten nicht berührte
	accts     *list.List // echte Konten; vorne der am längsten nicht berührte
	blocked   blockHeap  // Absender/unbekannte Namen mit laufender Sperre
	counted   int        // Einträge außer echten Konten (Grenze max)
	lastSweep time.Time
	lastFull  time.Time // letzte Warnung „Speicher voll“
}

// realAccountKey: Schlüssel eines Kontos, das es gibt (accountKey mit Benutzer-ID).
func realAccountKey(key string) bool {
	return strings.HasPrefix(key, "konto:") && !strings.Contains(key, ":n:")
}

func (m *memThrottle) limit() int {
	if m.max > 0 {
		return m.max
	}
	return memThrottleMax
}

func (m *memThrottle) init() {
	if m.m == nil {
		m.m = map[string]*memEntry{}
		m.open = list.New()
		m.accts = list.New()
	}
}

// place ordnet einen Eintrag nach einer Änderung ein (und markiert ihn als zuletzt berührt).
func (m *memThrottle) place(e *memEntry, now time.Time) {
	switch {
	case e.real:
		if e.el == nil {
			e.el = m.accts.PushBack(e)
		} else {
			m.accts.MoveToBack(e.el)
		}
	case e.row.BlockedUntil.After(now):
		if e.el != nil {
			m.open.Remove(e.el)
			e.el = nil
		}
		if e.hidx < 0 {
			heap.Push(&m.blocked, e)
		} else {
			heap.Fix(&m.blocked, e.hidx)
		}
	default:
		if e.hidx >= 0 {
			heap.Remove(&m.blocked, e.hidx)
		}
		if e.pins > 0 { // vorgehalten: erst nach dem letzten Freigeben wieder verdrängbar (unpin)
			if e.el != nil {
				m.open.Remove(e.el)
				e.el = nil
			}
			return
		}
		if e.el == nil {
			e.el = m.open.PushBack(e)
		} else {
			m.open.MoveToBack(e.el)
		}
	}
}

// drop nimmt einen Eintrag ganz heraus.
func (m *memThrottle) drop(e *memEntry) {
	if e.el != nil {
		if e.real {
			m.accts.Remove(e.el)
		} else {
			m.open.Remove(e.el)
		}
		e.el = nil
	}
	if e.hidx >= 0 {
		heap.Remove(&m.blocked, e.hidx)
	}
	delete(m.m, e.key)
	if !e.real {
		m.counted--
	}
}

// expire legt Einträge, deren Sperre abgelaufen ist, zu den verdrängbaren zurück – vorne, als die
// ältesten (die zuerst abgelaufene ganz vorne): Sie werden zuerst verdrängt. Vorgehaltene ordnet erst
// unpin wieder ein.
func (m *memThrottle) expire(now time.Time) {
	var done []*memEntry
	for m.blocked.Len() > 0 && !m.blocked[0].row.BlockedUntil.After(now) {
		done = append(done, heap.Pop(&m.blocked).(*memEntry))
	}
	for i := len(done) - 1; i >= 0; i-- {
		if e := done[i]; e.pins == 0 {
			e.el = m.open.PushFront(e)
		}
	}
}

// reserve schafft Platz für alle noch fehlenden Schlüssel, bevor gezählt wird – so zählt ein Aufruf
// alle Schlüssel oder keinen. Verdrängt werden nur Einträge ohne laufende Sperre (die ältesten zuerst),
// nie ein vorgehaltener und nie einer der Schlüssel dieses Aufrufs – und nur, wenn danach der ganze
// Aufruf Platz hat; sonst bleibt alles, wie es ist. Echte Konten brauchen keinen Platz.
func (m *memThrottle) reserve(now time.Time, keys ...string) error {
	m.init()
	m.expire(now)
	m.sweep(now)
	need := 0
	for i, k := range keys {
		if k != "" && m.m[k] == nil && !realAccountKey(k) && !containsKey(keys[:i], k) {
			need++
		}
	}
	over := m.counted + need - m.limit()
	if over <= 0 {
		return nil
	}
	victims := make([]*memEntry, 0, over)
	for el := m.open.Front(); el != nil && len(victims) < over; el = el.Next() {
		e := el.Value.(*memEntry)
		if e.pins > 0 || containsKey(keys, e.key) {
			continue
		}
		victims = append(victims, e)
	}
	if len(victims) < over {
		m.warnFull(now)
		return errThrottleFull
	}
	for _, e := range victims {
		m.drop(e)
	}
	return nil
}

// warnFull: höchstens einmal je Minute eine Warnung im Protokoll – ein voller Speicher deutet auf
// einen Angriff mit vielen Absendern.
func (m *memThrottle) warnFull(now time.Time) {
	if !m.lastFull.IsZero() && now.Sub(m.lastFull) < time.Minute {
		return
	}
	m.lastFull = now
	log.Warn().Str("bereich", "auth").Int("eintraege", m.counted).
		Msg("bremse am spiegel: speicher voll mit laufenden sperren – unbekannte namen und karten neuer absender werden abgewiesen, neue absender nicht gezählt")
}

// size: Zahl der Einträge (Tests).
func (m *memThrottle) size() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.m)
}

// openLen: Zahl der verdrängbaren Einträge (Tests).
func (m *memThrottle) openLen() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.init()
	return m.open.Len()
}

// sweep räumt Einträge ohne Bewegung seit throttleKeepRows – höchstens einmal je memSweepEvery und
// nur von vorne (die ältesten), bis zum ersten frischen oder vorgehaltenen; kein voller Durchlauf.
func (m *memThrottle) sweep(now time.Time) {
	if !m.lastSweep.IsZero() && now.Sub(m.lastSweep) < memSweepEvery {
		return
	}
	m.lastSweep = now
	for _, l := range []*list.List{m.open, m.accts} {
		for el := l.Front(); el != nil; {
			e := el.Value.(*memEntry)
			if e.pins > 0 || now.Sub(e.row.UpdatedAt) <= throttleKeepRows {
				break
			}
			el = el.Next()
			m.drop(e)
		}
	}
}

func containsKey(keys []string, k string) bool {
	for _, x := range keys {
		if x == k {
			return true
		}
	}
	return false
}

// entry liefert den Eintrag zum Schlüssel; fehlt er, wird er angelegt – Platz hat reserve geschaffen.
func (m *memThrottle) entry(key string, now time.Time) *memEntry {
	if e := m.m[key]; e != nil {
		return e
	}
	e := &memEntry{key: key, row: throttleRow{WindowStart: now}, real: realAccountKey(key), hidx: -1}
	m.m[key] = e
	if !e.real {
		m.counted++
	}
	m.place(e, now)
	return e
}

// Hold hält vor dem Vergleich Platz vor (throttleHolder), damit das Zählen danach nie an fehlendem
// Platz scheitert – sonst verriete die Antwort bei vollem Speicher, ob ein Passwort stimmt (nur ein
// falsches bräuchte Platz).
//   - must (Schlüssel eines unbekannten Namens): alle oder keiner; ohne Platz errThrottleFull, und die
//     Anmeldung wird ohne Vergleich abgewiesen.
//   - may (Absender): vorhandene Einträge immer (sie werden für must nicht verdrängt), neue nur, soweit
//     Platz ist – ein Absender ohne Platz wird bei diesem Versuch nicht gezählt; eine laufende Sperre
//     gilt trotzdem (Blocked liest sie ohne Platz).
//
// Vorgehaltene Einträge stehen nicht in der Liste der verdrängbaren. release gibt den Platz frei; ein
// Eintrag ohne Fehlversuch verschwindet dann wieder, die übrigen werden neu eingeordnet.
func (m *memThrottle) Hold(_ context.Context, must, may []string, now time.Time) ([]string, func(time.Time), error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.init()
	var pinned []*memEntry
	held := make([]string, 0, len(may))
	pin := func(k string) {
		e := m.entry(k, now)
		if e.pins == 0 && !e.real && e.el != nil {
			m.open.Remove(e.el)
			e.el = nil
		}
		e.pins++
		pinned = append(pinned, e)
	}
	skip := func(i int, k string) bool {
		return k == "" || containsKey(may[:i], k) || containsKey(must, k) || containsKey(held, k)
	}
	// 1. vorhandene Absender-Einträge zuerst festhalten: Für must werden sie nicht verdrängt.
	for i, k := range may {
		if !skip(i, k) && (m.m[k] != nil || realAccountKey(k)) {
			pin(k)
			held = append(held, k)
		}
	}
	// 2. must: alle oder keiner
	if err := m.reserve(now, must...); err != nil {
		m.unpin(pinned, now)
		return nil, nil, err
	}
	for i, k := range must {
		if k == "" || containsKey(must[:i], k) {
			continue
		}
		pin(k)
		if containsKey(may, k) {
			held = append(held, k)
		}
	}
	// 3. neue Absender einzeln, soweit Platz ist
	for i, k := range may {
		if skip(i, k) {
			continue
		}
		if m.reserve(now, k) != nil {
			continue // ohne Platz: bei diesem Versuch nicht gezählt (warnFull hat gewarnt)
		}
		pin(k)
		held = append(held, k)
	}
	return held, func(at time.Time) {
		m.mu.Lock()
		defer m.mu.Unlock()
		m.unpin(pinned, at) // mit der Zeit der Freigabe: Eine inzwischen abgelaufene Sperre wird verdrängbar
	}, nil
}

// unpin gibt vorgehaltene Einträge frei: Ohne Fehlversuch fallen sie weg, sonst werden sie wieder
// eingeordnet (verdrängbar oder gesperrt).
func (m *memThrottle) unpin(es []*memEntry, now time.Time) {
	for _, e := range es {
		e.pins--
		if e.pins > 0 || m.m[e.key] != e {
			continue
		}
		if e.row.Fails == 0 {
			m.drop(e)
			continue
		}
		m.place(e, now)
	}
}

func (m *memThrottle) Blocked(_ context.Context, key string, now time.Time) (time.Time, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if e := m.m[key]; e != nil && e.row.BlockedUntil.After(now) {
		return e.row.BlockedUntil, nil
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
	e := m.entry(key, now)
	defer m.place(e, now)
	r := &e.row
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
	e := m.entry(key, now)
	defer m.place(e, now)
	r := &e.row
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
	if e := m.m[key]; e != nil {
		m.drop(e)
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
