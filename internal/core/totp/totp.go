// Package totp: zeitbasierte Einmalcodes (RFC 6238, SHA-1, 6 Stellen, 30 s – wie Microsoft Authenticator)
// und Ersatzcodes. Ohne Netz, ohne fremden Dienst.
package totp

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"
)

const (
	period = 30
	digits = 6
	// Skew: so viele Schritte davor und danach gelten noch (Uhr des Telefons).
	skew = 1
)

var b32 = base32.StdEncoding.WithPadding(base32.NoPadding)

// NewSecret: 160 Bit Zufall.
func NewSecret() ([]byte, error) {
	s := make([]byte, 20)
	_, err := rand.Read(s)
	return s, err
}

// EncodeSecret: Base32 zum Abtippen und für die otpauth-Adresse.
func EncodeSecret(s []byte) string { return b32.EncodeToString(s) }

// DecodeSecret: Gegenstück zu EncodeSecret.
func DecodeSecret(s string) ([]byte, error) { return b32.DecodeString(strings.ToUpper(strings.TrimSpace(s))) }

// Step: Zeitschritt zu t.
func Step(t time.Time) int64 { return t.Unix() / period }

// Code: Einmalcode zum Zeitschritt (RFC 4226, dynamisches Abschneiden).
func Code(secret []byte, step int64) string {
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], uint64(step))
	m := hmac.New(sha1.New, secret)
	m.Write(msg[:])
	sum := m.Sum(nil)
	off := sum[len(sum)-1] & 0x0f
	v := binary.BigEndian.Uint32(sum[off:off+4]) & 0x7fffffff
	return fmt.Sprintf("%0*d", digits, v%1000000)
}

// Normalize: Leerzeichen entfernen; "" wenn keine 6 Ziffern.
func Normalize(code string) string {
	code = strings.ReplaceAll(strings.TrimSpace(code), " ", "")
	if len(code) != digits || strings.Trim(code, "0123456789") != "" {
		return ""
	}
	return code
}

// Verify: passt code zum Zeitpunkt now? Nur Schritte nach lastStep und keiner aus used (jeder Code gilt einmal).
// Liegt lastStep weiter in der Zukunft, als das Fenster reicht, ging die Uhr des Servers einmal vor: Dann entscheidet
// allein die Liste used – richtige Codes bleiben brauchbar, benutzte bleiben verbraucht. Liefert den Schritt.
func Verify(secret []byte, code string, now time.Time, lastStep int64, used []int64) (int64, bool) {
	code = Normalize(code)
	if code == "" || len(secret) == 0 {
		return 0, false
	}
	cur, found := Step(now), int64(0)
	if lastStep > cur+skew {
		lastStep = 0
	}
	for s := cur - skew; s <= cur+skew; s++ {
		if subtle.ConstantTimeCompare([]byte(Code(secret, s)), []byte(code)) == 1 && s > lastStep && !slices.Contains(used, s) {
			found = s
		}
	}
	return found, found != 0
}

// usedKeep: so viele Schritte vor dem Fenster bleiben gemerkt – falls die Uhr des Servers gerade vorging und
// zurückgestellt wird.
const usedKeep = 20

// Remember: die Liste der benutzten Schritte mit step, ohne längst abgelaufene.
func Remember(used []int64, step int64, now time.Time) []int64 {
	out := append(slices.Clone(used), step)
	slices.Sort(out)
	out = slices.Compact(out)
	old, _ := slices.BinarySearch(out, Step(now)-skew)
	return out[max(0, old-usedKeep):]
}

// URI: otpauth-Adresse für den QR-Code.
func URI(issuer, account string, secret []byte) string {
	v := url.Values{"secret": {EncodeSecret(secret)}, "issuer": {issuer}}
	return "otpauth://totp/" + url.PathEscape(issuer+":"+account) + "?" + v.Encode()
}

// NewBackupCodes: 10 Ersatzcodes zu je 50 Bit, Form „abcde-fghij“.
func NewBackupCodes() ([]string, error) {
	out := make([]string, 10)
	for i := range out {
		b := make([]byte, 7)
		if _, err := rand.Read(b); err != nil {
			return nil, err
		}
		s := strings.ToLower(b32.EncodeToString(b))[:10]
		out[i] = s[:5] + "-" + s[5:]
	}
	return out, nil
}

// NormalizeBackup: Schreibweise egal (Groß/klein, Bindestrich, Leerzeichen).
func NormalizeBackup(c string) string {
	return strings.ToLower(strings.NewReplacer(" ", "", "-", "").Replace(c))
}

// HashBackup: Prüfsumme eines Ersatzcodes, je Person verschieden.
func HashBackup(userID, code string) string {
	sum := sha256.Sum256([]byte("pdh/totp-backup/" + userID + "/" + NormalizeBackup(code)))
	return hex.EncodeToString(sum[:])
}
