// Package messenger ist die Kanal-Schnittstelle für Messenger-Anbieter (Telegram; weitere später).
//
// Die Verteilung im PDH kennt nur die Schnittstelle Channel. Ein Anbieter übersetzt sein Format in neutrale
// Update-Werte und sendet reinen Text. Zugangsdaten stehen nie in Fehlertexten.
package messenger

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"sync"
	"time"
)

// Kennungen der Anbieter.
const KindTelegram = "telegram"

// Ereignisarten, für die eine Person Hinweise einschalten kann.
const (
	EventAssigned = "assigned" // mir zugewiesen
	EventAlarm    = "alarm"    // neue Störung in meinem Bereich
	EventDue      = "due"      // Frist/Wartung fällig
	EventReply    = "reply"    // Antwort auf meine Meldung
)

// EventKinds: feste Reihenfolge der Ereignisarten.
var EventKinds = []string{EventAssigned, EventAlarm, EventDue, EventReply}

// ValidEvent: ist die Ereignisart bekannt?
func ValidEvent(k string) bool {
	for _, e := range EventKinds {
		if e == k {
			return true
		}
	}
	return false
}

// BotInfo: Ergebnis der Verbindungsprüfung.
type BotInfo struct {
	ID       int64
	Username string
}

// Update ist eine neutrale eingehende Nachricht.
type Update struct {
	ID      int64  // Anbieter-Zähler (Telegram: update_id)
	Chat    string // Adresse des Absenders (Telegram: chat_id)
	Private bool   // nur private Chats werden bearbeitet
	FromBot bool
	Text    string // Nachrichtentext, bei Fotos/Dateien deren Bildunterschrift
	ReplyTo string // Kennung der Nachricht, auf die geantwortet wird (leer = keine Antwort)
	Media   bool   // die Nachricht enthält ein Foto oder eine Datei (wird nicht übernommen)
}

// Channel ist ein Messenger-Anbieter.
type Channel interface {
	Kind() string
	// Me prüft die Zugangsdaten.
	Me(ctx context.Context) (BotInfo, error)
	// Send sendet reinen Text an eine Adresse (ohne Linkvorschau) und liefert die Kennung der Nachricht.
	Send(ctx context.Context, to, text string) (string, error)
	// Updates holt neue Nachrichten ab offset (Long-Polling, höchstens waitSec Sekunden).
	Updates(ctx context.Context, offset int64, waitSec int) ([]Update, error)
}

// PhotoSender ist ein Anbieter, der ein Bild senden kann (Telegram: sendPhoto). Optional: wer es nicht kann,
// bekommt nur den Text.
type PhotoSender interface {
	// SendPhoto sendet ein JPEG-Bild still (ohne Ton) an eine Adresse und liefert die Kennung der Nachricht.
	SendPhoto(ctx context.Context, to string, jpeg []byte) (string, error)
}

// SendError beschreibt einen Anbieterfehler ohne Zugangsdaten.
type SendError struct {
	Permanent  bool          // Chat gesperrt/unbekannt: Kopplung lösen, nicht wiederholen
	RetryAfter time.Duration // vom Anbieter verlangte Pause
	Msg        string
}

func (e *SendError) Error() string { return e.Msg }

// Befehl zerlegt „/start@Bot CODE“ in Befehl und Argument. Kein Befehl: cmd "".
func Command(text string) (cmd, arg string) {
	t := strings.TrimSpace(text)
	if !strings.HasPrefix(t, "/") {
		return "", ""
	}
	first, rest, _ := strings.Cut(t, " ")
	first = strings.ToLower(strings.TrimPrefix(first, "/"))
	if i := strings.IndexByte(first, '@'); i >= 0 {
		first = first[:i]
	}
	return first, strings.TrimSpace(rest)
}

// codeAlphabet: 32 Zeichen ohne verwechselbare (0/O, 1/I) – 256 ist durch 32 teilbar, die Wahl ist gleichverteilt.
const codeAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"

// NewCode erzeugt einen Einmal-Code aus 8 Zeichen.
func NewCode() (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	out := make([]byte, 8)
	for i, x := range b {
		out[i] = codeAlphabet[int(x)&31]
	}
	return string(out), nil
}

// FormatCode zeigt den Code als „ABCD-EFGH“.
func FormatCode(c string) string {
	if len(c) == 8 {
		return c[:4] + "-" + c[4:]
	}
	return c
}

// NormalizeCode: Groß-, Trenn- und Leerzeichen zählen nicht. Ungültige Form: ok=false.
func NormalizeCode(in string) (string, bool) {
	var b strings.Builder
	for _, r := range strings.ToUpper(in) {
		switch {
		case r == '-' || r == ' ' || r == '_':
		case strings.ContainsRune(codeAlphabet, r):
			b.WriteRune(r)
		default:
			return "", false
		}
	}
	s := b.String()
	return s, len(s) == 8
}

// CodeHash: nur dieser Hash wird gespeichert.
func CodeHash(code string) string {
	sum := sha256.Sum256([]byte("pdh-messenger-code:" + code))
	return hex.EncodeToString(sum[:])
}

// AddrHash: eindeutiger Fingerabdruck einer Adresse (HMAC mit Schlüssel der Installation).
func AddrHash(key []byte, kind, addr string) string {
	m := hmac.New(sha256.New, key)
	m.Write([]byte("pdh-messenger-addr:" + kind + ":" + addr))
	return hex.EncodeToString(m.Sum(nil))
}

// Limiter sperrt einen Schlüssel nach max Fehlversuchen innerhalb von per.
type Limiter struct {
	mu   sync.Mutex
	hits map[string][]time.Time
	max  int
	per  time.Duration
}

func NewLimiter(max int, per time.Duration) *Limiter {
	return &Limiter{hits: map[string][]time.Time{}, max: max, per: per}
}

func (l *Limiter) recent(key string, now time.Time) []time.Time {
	hs := l.hits[key]
	i := 0
	for i < len(hs) && !hs[i].After(now.Add(-l.per)) {
		i++
	}
	hs = hs[i:]
	if len(hs) == 0 {
		delete(l.hits, key)
	} else {
		l.hits[key] = hs
	}
	return hs
}

// Blocked: ist der Schlüssel gesperrt?
func (l *Limiter) Blocked(key string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.recent(key, now)) >= l.max
}

// Fail zählt einen Fehlversuch.
func (l *Limiter) Fail(key string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.hits[key] = append(l.recent(key, now), now)
	if len(l.hits) > 10000 {
		for k := range l.hits {
			l.recent(k, now)
		}
	}
}

// Reset löscht die Zählung eines Schlüssels.
func (l *Limiter) Reset(key string) {
	l.mu.Lock()
	delete(l.hits, key)
	l.mu.Unlock()
}
