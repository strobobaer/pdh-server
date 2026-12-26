// Package redact macht Kennwörter, Schlüssel und Token in Protokollzeilen unkenntlich. Gemeinsam für die
// Dienst-Protokolle (Update-Agent) und die Meldungen der Geräte im Netz.
package redact

import "regexp"

var (
	// „token=…“, „password: …“, „PASSWORD '…'“, „Bearer …“, Kennwort in Adressen (://user:pass@)
	secretKV     = regexp.MustCompile(`(?i)((?:password|passwd|kennwort|passwort|secret|token|api[_-]?key|authorization|cookie|auth[_-]?key|encryption[_-]?key)["']?(?:\s*[=:]\s*|\s+')["']?)(?:bearer\s+|basic\s+)?[^\s"'&;,]+`)
	secretBearer = regexp.MustCompile(`(?i)\b(bearer|basic)\s+[A-Za-z0-9._~+/=-]{8,}`)
	secretURL    = regexp.MustCompile(`(://[^/\s:@]+:)[^/\s@]+@`)
	secretJWT    = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9._-]+`)

	// Schreibweisen von Netzwerkgeräten: „password 7 …“, „community …“, „psksecret …“, „key=…“
	deviceTyped = regexp.MustCompile(`(?i)\b((?:password|passwd|secret|key)\s+[0-9]\s+)\S+`)
	deviceWord  = regexp.MustCompile(`(?i)\b((?:community|psksecret|pre-shared-key|wpa-psk|passphrase)\s+)[^\s=:]\S*`)
	deviceKV    = regexp.MustCompile(`(?i)\b((?:key|psk|community|pwd|passphrase|psksecret)\s*=\s*["']?)[^\s"'&;,]+`)
)

// Secrets macht Kennwörter, Schlüssel und Token unkenntlich.
func Secrets(s string) string {
	s = secretKV.ReplaceAllString(s, "${1}***")
	s = secretBearer.ReplaceAllString(s, "${1} ***")
	s = secretURL.ReplaceAllString(s, "${1}***@")
	return secretJWT.ReplaceAllString(s, "***")
}

// Device: wie Secrets, dazu die Schreibweisen von Switches, Routern und Firewalls.
func Device(s string) string {
	s = deviceTyped.ReplaceAllString(s, "${1}***")
	s = deviceWord.ReplaceAllString(s, "${1}***")
	s = deviceKV.ReplaceAllString(s, "${1}***")
	return Secrets(s)
}
