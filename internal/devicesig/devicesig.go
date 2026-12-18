// Package devicesig sichert die Anfragen von Geräten (Schoner-PC, Terminal, App, Datenlieferanten) mit einer
// Anfrage-Signatur. Das Gerät besitzt einen Ed25519-Schlüssel, das PDH kennt den Fingerabdruck (aktuell und
// vorher, rollierend). Jede Anfrage trägt Zeit, Einmalwert (Nonce) und eine Signatur über Methode, Pfad samt
// Abfrage, Kennung, Fingerabdruck und Prüfsumme des Körpers. Das funktioniert über jeden Proxy (auch Cloudflare,
// das TLS beendet und kein Client-Zertifikat durchreicht).
//
// Das Paket kennt keine Datenbank: der Server übergibt eine Nachschlagefunktion (Lookup). Dieselben
// Funktionen (Sign, Fingerprint, …) nutzt auch das Windows-Programm des Bildschirmschoners.
package devicesig

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Kopfzeilen einer Geräteanfrage.
const (
	HdrDevice = "X-PDH-Device"
	HdrTime   = "X-PDH-Time"
	HdrNonce  = "X-PDH-Nonce"
	HdrFP     = "X-PDH-Fp"
	HdrSig    = "X-PDH-Sig"
)

const (
	// Version steht als erste Zeile in dem, was signiert wird (verhindert Verwechslung mit anderen Signaturen).
	Version = "PDH-DEVICE-V1"
	// MaxSkew: so weit darf die Uhr des Geräts von der des Servers abweichen.
	MaxSkew = 5 * time.Minute
	// MaxBody: größerer Körper wird nicht geprüft (413).
	MaxBody = 1 << 20

	nonceTTL        = 2*MaxSkew + time.Minute
	nonceMaxTotal   = 200_000
	nonceMaxPerDev  = 2_000
	noncePurgeEvery = time.Minute
)

var (
	nonceRe  = regexp.MustCompile(`^[A-Za-z0-9_-]{16,64}$`)
	fpRe     = regexp.MustCompile(`^[0-9a-f]{64}$`)
	deviceRe = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
)

// Fingerprint ist der SHA-256 (hex, klein) des SubjectPublicKeyInfo – dasselbe, was im Zertifikat steht.
func Fingerprint(pub ed25519.PublicKey) string {
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(der)
	return hex.EncodeToString(sum[:])
}

// NewNonce liefert einen zufälligen Einmalwert (22 Zeichen).
func NewNonce() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic("devicesig: kein Zufall: " + err.Error())
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// Canonical ist genau der Text, der signiert wird.
func Canonical(method, requestURI, deviceID, fp string, unix int64, nonce string, body []byte) []byte {
	sum := sha256.Sum256(body)
	var b bytes.Buffer
	b.WriteString(Version)
	for _, s := range []string{strings.ToUpper(method), requestURI, deviceID, fp, strconv.FormatInt(unix, 10), nonce, hex.EncodeToString(sum[:])} {
		b.WriteByte('\n')
		b.WriteString(s)
	}
	return b.Bytes()
}

// Sign setzt die fünf Kopfzeilen der Anfrage. body muss genau der Körper sein, der gesendet wird.
func Sign(req *http.Request, priv ed25519.PrivateKey, deviceID string, body []byte, now time.Time) {
	fp := Fingerprint(priv.Public().(ed25519.PublicKey))
	nonce := NewNonce()
	msg := Canonical(req.Method, req.URL.RequestURI(), deviceID, fp, now.Unix(), nonce, body)
	req.Header.Set(HdrDevice, deviceID)
	req.Header.Set(HdrFP, fp)
	req.Header.Set(HdrTime, strconv.FormatInt(now.Unix(), 10))
	req.Header.Set(HdrNonce, nonce)
	req.Header.Set(HdrSig, base64.RawURLEncoding.EncodeToString(ed25519.Sign(priv, msg)))
}

// ProofOfPossession: Beweis, dass der Bewerber den privaten Schlüssel zum öffentlichen besitzt (Koppeln, Erneuern).
func ProofOfPossession(priv ed25519.PrivateKey, purpose, deviceID string) string {
	fp := Fingerprint(priv.Public().(ed25519.PublicKey))
	return base64.RawURLEncoding.EncodeToString(ed25519.Sign(priv, popMessage(purpose, deviceID, fp)))
}

// PrevBinding bindet den Beweis der früheren Identität beim erneuten Koppeln an den neuen Schlüssel und den
// Verteilcode: ein abgefangener Beweis taugt weder für einen anderen Schlüssel noch für einen anderen Code.
func PrevBinding(prevID, newFP, code string) string {
	sum := sha256.Sum256([]byte(code))
	return strings.ToLower(prevID) + "|" + newFP + "|" + hex.EncodeToString(sum[:])
}

// CheckProof prüft einen Besitzbeweis.
func CheckProof(pub ed25519.PublicKey, purpose, deviceID, proof string) bool {
	sig, err := base64.RawURLEncoding.DecodeString(proof)
	if err != nil || len(sig) != ed25519.SignatureSize || len(pub) != ed25519.PublicKeySize {
		return false
	}
	return ed25519.Verify(pub, popMessage(purpose, deviceID, Fingerprint(pub)), sig)
}

func popMessage(purpose, deviceID, fp string) []byte {
	return []byte("PDH-POP-V1\n" + purpose + "\n" + deviceID + "\n" + fp)
}

// ParsePublicKey liest einen öffentlichen Ed25519-Schlüssel (32 Byte, base64url ohne Auffüllung).
func ParsePublicKey(s string) (ed25519.PublicKey, error) {
	b, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(s))
	if err != nil || len(b) != ed25519.PublicKeySize {
		return nil, errors.New("öffentlicher Schlüssel ungültig")
	}
	return ed25519.PublicKey(b), nil
}

// EncodePublicKey: Gegenstück zu ParsePublicKey.
func EncodePublicKey(pub ed25519.PublicKey) string { return base64.RawURLEncoding.EncodeToString(pub) }

// Identity ist, was der Server zu einer Kennung weiß.
type Identity struct {
	ID, Art, Name, RefID, DepartmentID string
	PubCur, PubPrev                    ed25519.PublicKey
	FPCur, FPPrev                      string
	PrevValidUntil, ExpiresAt          time.Time
	Revoked                            bool
	// CurUsed: der aktuelle Schlüssel wurde schon einmal für eine Anfrage benutzt
	CurUsed bool
	// UsedFP: mit welchem Fingerabdruck die Anfrage kam (Verify setzt es)
	UsedFP string
}

// Lookup liefert die Identität zur Kennung; (nil, nil) = unbekannt.
type Lookup func(ctx context.Context, id string) (*Identity, error)

// Failure beschreibt eine abgewiesene Anfrage.
type Failure struct {
	Status int
	Kind   string // unbekannt | zeit | wiederholt | gesperrt | abgelaufen | art | zu-gross | voll | intern
	Msg    string
}

func (f *Failure) Error() string { return f.Msg }

// Verifier prüft Geräteanfragen.
type Verifier struct {
	Lookup Lookup
	Nonces *NonceStore
	Now    func() time.Time
	// Started: Beginn dieses Nonce-Speichers. Der Speicher liegt im RAM und ist nach einem Neustart leer – eine vor
	// dem Start signierte Anfrage könnte also eine schon benutzte Nonce wiederholen. Solche Anfragen werden
	// abgewiesen (Art „neustart“, zählt nicht als Fehlversuch); das Gerät signiert mit neuem Zeitstempel erneut.
	Started time.Time
	// Known: schnelle Vorprüfung im Speicher (Kennung, Fingerabdruck, jetzt) ohne Datenbank; nil = keine.
	Known func(id, fp string, now time.Time) bool
}

// NewVerifier legt einen Prüfer mit eigenem Nonce-Speicher an (je Server einer).
func NewVerifier(l Lookup) *Verifier {
	return &Verifier{Lookup: l, Nonces: NewNonceStore(), Started: time.Now().Truncate(time.Second)}
}

func (v *Verifier) now() time.Time {
	if v.Now != nil {
		return v.Now()
	}
	return time.Now()
}

// Verify prüft Kopfzeilen, Zeit, Signatur, Sperre, Ablauf und Art und merkt sich erst danach die Nonce. Der Körper
// wird gelesen (höchstens MaxBody) und für den Handler wieder eingesetzt. arts leer = jede Art.
func (v *Verifier) Verify(r *http.Request, arts ...string) (*Identity, *Failure) {
	bad := func(kind, msg string) (*Identity, *Failure) {
		st := http.StatusUnauthorized
		if kind == "art" {
			st = http.StatusForbidden
		}
		return nil, &Failure{Status: st, Kind: kind, Msg: msg}
	}
	id := strings.ToLower(strings.TrimSpace(r.Header.Get(HdrDevice)))
	fp := strings.ToLower(strings.TrimSpace(r.Header.Get(HdrFP)))
	nonce := strings.TrimSpace(r.Header.Get(HdrNonce))
	ts, terr := strconv.ParseInt(strings.TrimSpace(r.Header.Get(HdrTime)), 10, 64)
	sig, serr := base64.RawURLEncoding.DecodeString(strings.TrimSpace(r.Header.Get(HdrSig)))
	if !deviceRe.MatchString(id) || !fpRe.MatchString(fp) || !nonceRe.MatchString(nonce) || terr != nil || serr != nil || len(sig) != ed25519.SignatureSize {
		return bad("unbekannt", "Gerät nicht erkannt.")
	}
	now := v.now()
	if d := now.Sub(time.Unix(ts, 0)); d > MaxSkew || d < -MaxSkew {
		return bad("zeit", "Die Uhr des Geräts weicht zu stark von der des Servers ab.")
	}
	if !v.Started.IsZero() && !v.Started.After(now) && time.Unix(ts, 0).Before(v.Started) {
		return bad("neustart", "Der Server wurde gerade neu gestartet – bitte die Anfrage erneut senden.")
	}
	// Billige Vorprüfung ohne Datenbank und ohne den Körper zu lesen: eine unbekannte Kennung oder ein unbekannter
	// Fingerabdruck wird sofort abgewiesen (Flut mit erfundenen Kennungen kostet fast nichts).
	if v.Known != nil && !v.Known(id, fp, now) {
		return bad("unbekannt", "Gerät nicht erkannt.")
	}
	if r.ContentLength > MaxBody {
		return nil, &Failure{Status: http.StatusRequestEntityTooLarge, Kind: "zu-gross", Msg: "Anfrage zu groß."}
	}
	ident, err := v.Lookup(r.Context(), id)
	if err != nil {
		return nil, &Failure{Status: http.StatusServiceUnavailable, Kind: "intern", Msg: "Derzeit nicht möglich."}
	}
	if ident == nil {
		return bad("unbekannt", "Gerät nicht erkannt.")
	}
	var pub ed25519.PublicKey
	switch {
	case fp == ident.FPCur:
		pub = ident.PubCur
	case ident.FPPrev != "" && fp == ident.FPPrev && now.Before(ident.PrevValidUntil):
		pub = ident.PubPrev
	default:
		return bad("unbekannt", "Gerät nicht erkannt.")
	}
	if len(pub) != ed25519.PublicKeySize || Fingerprint(pub) != fp {
		return bad("unbekannt", "Gerät nicht erkannt.")
	}
	// erst jetzt, nach bestandener Kennung und Fingerabdruck, den Körper lesen
	var body []byte
	if r.Body != nil {
		var err error
		body, err = io.ReadAll(io.LimitReader(r.Body, MaxBody+1))
		if err != nil || len(body) > MaxBody {
			return nil, &Failure{Status: http.StatusRequestEntityTooLarge, Kind: "zu-gross", Msg: "Anfrage zu groß oder nicht lesbar."}
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
	}
	if !ed25519.Verify(pub, Canonical(r.Method, r.URL.RequestURI(), id, fp, ts, nonce, body), sig) {
		return bad("unbekannt", "Gerät nicht erkannt.")
	}
	// ab hier ist die Anfrage echt: Sperre, Ablauf und Art sagen wir dem Gerät offen
	if ident.Revoked {
		return bad("gesperrt", "Dieses Gerät wurde gesperrt.")
	}
	if !now.Before(ident.ExpiresAt) {
		return bad("abgelaufen", "Die Geräteidentität ist abgelaufen.")
	}
	if len(arts) > 0 {
		ok := false
		for _, a := range arts {
			if a == ident.Art {
				ok = true
			}
		}
		if !ok {
			return bad("art", "Diese Geräteart darf diesen Weg nicht nutzen.")
		}
	}
	switch v.Nonces.Use(id, nonce, time.Unix(ts, 0).Add(nonceTTL), now) {
	case nonceReplay:
		return bad("wiederholt", "Anfrage schon verarbeitet.")
	case nonceFull:
		return nil, &Failure{Status: http.StatusServiceUnavailable, Kind: "voll", Msg: "Derzeit nicht möglich."}
	}
	cp := *ident
	cp.UsedFP = fp
	return &cp, nil
}

type ctxKey struct{}

// WithIdentity / FromContext: die geprüfte Identität steht im Kontext der Anfrage.
func WithIdentity(ctx context.Context, i *Identity) context.Context {
	return context.WithValue(ctx, ctxKey{}, i)
}

func FromContext(ctx context.Context) *Identity {
	i, _ := ctx.Value(ctxKey{}).(*Identity)
	return i
}

// Middleware verlangt eine gültige Signatur der genannten Arten. fail schreibt die Fehlerantwort im Format des Aufrufers.
func (v *Verifier) Middleware(fail func(w http.ResponseWriter, f *Failure), arts ...string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ident, f := v.Verify(r, arts...)
			if f != nil {
				fail(w, f)
				return
			}
			next.ServeHTTP(w, r.WithContext(WithIdentity(r.Context(), ident)))
		})
	}
}

// ── Nonce-Speicher ──────────────────────────────────────────────

type nonceResult int

const (
	nonceNew nonceResult = iota
	nonceReplay
	nonceFull
)

// NonceStore merkt sich benutzte Einmalwerte bis zum Ende des Zeitfensters. Er liegt im Speicher je Server: ein
// Wiederholen genau derselben Anfrage beim anderen Server des Verbunds innerhalb des Zeitfensters fängt er nicht
// (bekannte Grenze). Ist er voll, wird abgewiesen (nie unbegrenzt wachsen, nie stillschweigend annehmen).
type NonceStore struct {
	mu    sync.Mutex
	seen  map[string]time.Time
	per   map[string]int
	purge time.Time
}

func NewNonceStore() *NonceStore {
	return &NonceStore{seen: map[string]time.Time{}, per: map[string]int{}}
}

// Use trägt die Nonce ein; until = bis wann sie gemerkt wird.
func (s *NonceStore) Use(device, nonce string, until, now time.Time) nonceResult {
	s.mu.Lock()
	defer s.mu.Unlock()
	// Aufräumen höchstens einmal je Minute (voll: höchstens einmal je Sekunde) – nie bei jeder Anfrage über alle Einträge
	if now.Sub(s.purge) > noncePurgeEvery || (len(s.seen) >= nonceMaxTotal && now.Sub(s.purge) > time.Second) {
		for k, t := range s.seen {
			if !now.Before(t) {
				delete(s.seen, k)
				if i := strings.IndexByte(k, '|'); i > 0 {
					if s.per[k[:i]]--; s.per[k[:i]] <= 0 {
						delete(s.per, k[:i])
					}
				}
			}
		}
		s.purge = now
	}
	key := device + "|" + nonce
	if t, ok := s.seen[key]; ok && now.Before(t) {
		return nonceReplay
	}
	if len(s.seen) >= nonceMaxTotal || s.per[device] >= nonceMaxPerDev {
		return nonceFull
	}
	s.seen[key] = until
	s.per[device]++
	return nonceNew
}

// Len: Anzahl gemerkter Einmalwerte (Tests).
func (s *NonceStore) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.seen)
}
