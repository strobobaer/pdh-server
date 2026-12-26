// Package redact macht Kennwörter, Schlüssel und Token in Protokollzeilen unkenntlich. Gemeinsam für die
// Dienst-Protokolle (Update-Agent) und die Meldungen der Geräte im Netz.
package redact

import (
	"regexp"
	"slices"
)

var (
	// „token=…“, „password: …“, „PASSWORD '…'“, „Bearer …“, Kennwort in Adressen (://user:pass@)
	secretKV     = regexp.MustCompile(`(?i)((?:password|passwd|kennwort|passwort|secret|token|api[_-]?key|authorization|cookie|auth[_-]?key|encryption[_-]?key)["']?(?:\s*[=:]\s*|\s+')["']?)(?:bearer\s+|basic\s+)?[^\s"'&;,]+`)
	secretBearer = regexp.MustCompile(`(?i)\b(bearer|basic)\s+[A-Za-z0-9._~+/=-]{8,}`)
	secretURL    = regexp.MustCompile(`(://[^/\s:@]+:)[^/\s@]+@`)
	secretJWT    = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9._-]+`)

	// Werte in Anführungszeichen ganz, auch mit Leerzeichen: „password="zwei wörter"“
	secretQuoted = regexp.MustCompile(`(?i)((?:password|passwd|kennwort|passwort|secret|token|api[_-]?key|authorization|cookie|auth[_-]?key|encryption[_-]?key)["']?(?:\s*[=:]\s*|\s+))(?:"(?:[^"\\]|\\.)+"?|'[^']+'?)`)
)

// value: Wert nach einem Schlüsselwort, in Anführungszeichen samt Leerzeichen.
const value = `(?:"(?:[^"\\]|\\.)+"?|'[^']+'?|[^\s"'&;,]+)`

// cmdValue: Wert eines Befehls – bis zum nächsten Leerraum, Satzzeichen gehören dazu.
const cmdValue = `(?:(?:"(?:[^"\\]|\\.)+"|'[^']+')\S*|\S+)`

// deviceRules: Schreibweisen von Switches, Routern und Firewalls. Gruppe 1 bleibt stehen, der Wert danach wird
// ersetzt. Die Reihenfolge zählt: erst die genauen Befehle, dann die allgemeinen (sonst schwärzt eine
// allgemeine Regel das Typwort und der Wert bleibt stehen).
var deviceRules = slices.Concat(compile(value,
	// „psk=…“, „wpa_passphrase=…“, „community name: …“, JSON „"x_passphrase":"…"“
	`(?:[\w-]*(?:password|passwd|kennwort|passwort|secret|token|passphrase|psksecret|psk|community|community name|pwd|pre-shared-key|key-string)["']?\s*[=:]\s*)`,
	`(?:["'](?:[\w-]*[_-])?key["']\s*:\s*|\b(?:[\w-]*[_-])?key\s*=\s*)`,
), compile(cmdValue,
	// Cisco: „username bob secret …“, „enable password …“
	`\busername\s+\S+(?:\s+\S+){0,4}?\s+(?:password|secret)\s+(?:[0-9]\s+)?`,
	`\benable\s+(?:password|secret)\s+(?:level\s+\d+\s+)?(?:[0-9]\s+)?`,
	// „tacacs-server key …“, „radius server x key …“, „crypto isakmp key …“
	`\b(?:tacacs|radius)(?:-server|\s+server)\b[^,;]{0,80}?\skey\s+(?:[0-9]\s+)?`,
	`\bcrypto\s+(?:isakmp|ikev2)\s+key\s+(?:[0-9]\s+)?`,
	`\bkey-string\s+(?:[0-9]\s+)?`,
	// SNMP: Community bzw. Benutzer am Trap-Ziel, v3-Kennwörter
	`\bsnmp-server\s+host\s+\S+(?:\s+\S+){0,4}?\s+version\s+(?:1|2c|3\s+(?:auth|noauth|priv))\s+`,
	// ohne „version“ steht die Community direkt nach dem Ziel („version“ selbst bleibt stehen, siehe Device)
	`\bsnmp-server\s+host\s+\S+\s+(?:vrf\s+\S+\s+)?(?:(?:traps|informs)\s+)?`,
	`\bauth\s+(?:md5|sha-?(?:224|256|384|512)?)\s+`,
	`\bpriv\s+(?:des|3des|aes(?:[\s-]*(?:128|192|256))?)\s+`,
	`\b(?:authentication-key|message-digest-key)\s+(?:(?:\d+|md5|sha-?(?:1|256)?|hmac-[\w-]+)\s+)*`,
	// „password 7 …“, „community …“, „wpa-psk ascii 0 …“
	`\b(?:password|passwd|secret|key)\s+[0-9]\s+`,
	`\b(?:community(?:\s+name)?|psksecret|pre-shared-key|wpa-psk|passphrase)\s+(?:(?:ascii-text|ascii|hexadecimal|hex|local|remote|[0-9])\s+)*`,
), compile(value,
	`\bpwd\s*=\s*`,
))

func compile(value string, prefixes ...string) []*regexp.Regexp {
	out := make([]*regexp.Regexp, len(prefixes))
	for i, p := range prefixes {
		out[i] = regexp.MustCompile(`(?i)(` + p + `)` + value)
	}
	return out
}

// Secrets macht Kennwörter, Schlüssel und Token unkenntlich.
func Secrets(s string) string {
	s = secretQuoted.ReplaceAllStringFunc(s, func(m string) string {
		p := secretQuoted.FindStringSubmatch(m)[1]
		return p + masked(m[len(p):])
	})
	s = secretKV.ReplaceAllString(s, "${1}***")
	s = secretBearer.ReplaceAllString(s, "${1} ***")
	s = secretURL.ReplaceAllString(s, "${1}***@")
	return secretJWT.ReplaceAllString(s, "***")
}

// masked: „***“, ein Anführungszeichen um den Wert bleibt erhalten.
func masked(v string) string {
	if v != "" && (v[0] == '"' || v[0] == '\'') {
		return v[:1] + "***" + v[:1]
	}
	return "***"
}

// Device: wie Secrets, dazu die Schreibweisen von Switches, Routern und Firewalls.
func Device(s string) string {
	for _, re := range deviceRules {
		s = re.ReplaceAllStringFunc(s, func(m string) string {
			p := re.FindStringSubmatch(m)[1]
			if v := m[len(p):]; v == "version" || v == "vrf" { // Schlüsselwort, kein Wert
				return m
			}
			return p + masked(m[len(p):])
		})
	}
	return Secrets(s)
}
