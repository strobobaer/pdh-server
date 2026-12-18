// Package datakey verschlüsselt gespeicherte Geheimnisse (Kennwörter von Fremdsystemen,
// WLAN-Kennwörter, private Schlüssel …) mit einem Unterschlüssel je Verwendungszweck.
//
// Der Hauptschlüssel ist PDH_SETTINGS_KEY (wird beim ersten Start erzeugt, liegt in der
// Einstellungsdatei und gehört in jede Sicherung; im Verbund muss er auf beiden Servern
// gleich sein). Daraus leitet HKDF-SHA256 je Zweck („pdh/pki“, „pdh/network“ …) einen eigenen
// Schlüssel ab; der Zweck steckt außerdem als zugehörige Daten (AAD) im Geheimtext. Ein
// Geheimtext des einen Zwecks lässt sich daher nie als der eines anderen öffnen.
//
// Format v2: "v2:" + base64(nonce | geheimtext). Das alte Format v1 ("v1:" oder ohne Präfix) wird
// vom Aufrufer mit dem bisherigen, aus dem Anmelde-Schlüssel abgeleiteten Schlüssel gelesen.
// Geschrieben wird v2 erst, wenn der Betreiber die Umstellung freigibt (SetWriteV2), damit ein
// Zurückrollen des Programms oder ein noch alter Server im Verbund nichts unlesbar macht.
package datakey

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"os"
	"strings"
	"sync/atomic"
)

// Prefix kennzeichnet das neue Format.
const Prefix = "v2:"

// MasterEnv: Umgebungsvariable des Hauptschlüssels.
const MasterEnv = "PDH_SETTINGS_KEY"

var (
	// ErrNoKey: kein Hauptschlüssel vorhanden – v2 lässt sich weder schreiben noch lesen.
	ErrNoKey = errors.New("Datenschlüssel (PDH_SETTINGS_KEY) fehlt")
	// ErrWrongKey: der Geheimtext gehört zu einem anderen Hauptschlüssel (oder Zweck).
	ErrWrongKey = errors.New("Geheimnis kann nicht entschlüsselt werden (anderer Datenschlüssel PDH_SETTINGS_KEY?)")
)

var writeV2 atomic.Bool

// SetWriteV2 schaltet das Schreiben im neuen Format ein oder aus.
func SetWriteV2(on bool) { writeV2.Store(on) }

// WriteV2 meldet, ob neu geschriebene Geheimnisse im neuen Format entstehen
// (nur wenn zugleich ein Hauptschlüssel da ist).
func WriteV2() bool { return writeV2.Load() && Available() }

// Master liefert den Hauptschlüssel (mindestens 32 Zeichen).
func Master() ([]byte, bool) {
	k := os.Getenv(MasterEnv)
	if len(k) < 32 {
		return nil, false
	}
	return []byte(k), true
}

// Available: ein Hauptschlüssel ist gesetzt.
func Available() bool { _, ok := Master(); return ok }

// IsV2: der Text hat das neue Format.
func IsV2(enc string) bool { return strings.HasPrefix(enc, Prefix) }

func derive(purpose string) (cipher.AEAD, error) {
	m, ok := Master()
	if !ok {
		return nil, ErrNoKey
	}
	k, err := hkdf.Key(sha256.New, m, []byte("pdh-data-key-v2"), "pdh/"+purpose, 32)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(k)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// SealV2 verschlüsselt im neuen Format für den angegebenen Zweck.
func SealV2(purpose, plain string) (string, error) {
	if purpose == "" {
		return "", errors.New("datakey: Zweck fehlt")
	}
	a, err := derive(purpose)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, a.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	return Prefix + base64.StdEncoding.EncodeToString(a.Seal(nonce, nonce, []byte(plain), []byte("pdh/"+purpose))), nil
}

// OpenV2 öffnet einen Text im neuen Format.
func OpenV2(purpose, enc string) (string, error) {
	a, err := derive(purpose)
	if err != nil {
		return "", err
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(enc, Prefix))
	if err != nil {
		return "", errors.New("ungültiger Schlüsseltext")
	}
	if len(raw) < a.NonceSize() {
		return "", errors.New("ungültiger Schlüsseltext")
	}
	out, err := a.Open(nil, raw[:a.NonceSize()], raw[a.NonceSize():], []byte("pdh/"+purpose))
	if err != nil {
		return "", ErrWrongKey
	}
	return string(out), nil
}

// Fingerprint ist eine kurze Kennung des Hauptschlüssels zum Vergleich zwischen Servern
// (HMAC einer festen Zeichenfolge, nicht umkehrbar; der Schlüssel selbst erscheint nie).
func Fingerprint() string {
	m, ok := Master()
	if !ok {
		return ""
	}
	return fingerprintOf(m)
}

// FingerprintOf: dieselbe Kennung für einen Schlüssel, der nicht aus der Umgebung stammt (der
// Ausfallschutz liest die Einstellungsdatei selbst). Zu kurze Schlüssel ergeben "".
func FingerprintOf(key string) string {
	if len(key) < 32 {
		return ""
	}
	return fingerprintOf([]byte(key))
}

func fingerprintOf(m []byte) string {
	h := hmac.New(sha256.New, m)
	h.Write([]byte("pdh-data-key-fingerprint"))
	return hex.EncodeToString(h.Sum(nil))[:12]
}
