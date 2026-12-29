// Package sshnode: SSH-Stand eines Servers im Verbund und Schlüsselaufträge. Gemeinsame Formen von pdh-ha (misst,
// überträgt) und PDH (zeigt an). Alles hier ist öffentlich: nie private Schlüssel, nie Zugangsdaten.
package sshnode

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

const (
	maxKeys     = 40
	maxHostKeys = 3
	maxText     = 60
)

// Info: SSH-Dienst und Schlüssel eines Servers, wie ihn sein Update-Agent meldet.
type Info struct {
	At        time.Time `json:"at"`
	Age       float64   `json:"age,omitempty"`    // Sekunden seit dem Lesen (die Uhren der Server weichen ab)
	Reason    string    `json:"reason,omitempty"` // Dienst nicht lesbar
	Known     bool      `json:"known"`            // Dienststand gelesen
	Installed bool      `json:"installed"`
	Active    bool      `json:"active"`
	Ports     []int     `json:"ports,omitempty"`
	KeysOK    bool      `json:"keys_ok"` // Schlüsselliste gelesen
	Account   string    `json:"account,omitempty"`
	Keys      []Key     `json:"keys,omitempty"`
	More      int       `json:"more,omitempty"` // weitere Schlüssel, die nicht mitreisen
	HostKeys  []HostKey `json:"host_keys,omitempty"`
	Hosts     []string  `json:"hosts,omitempty"` // eigene Adressen
}

// Key: ein zugelassener Schlüssel (nur Fingerabdruck).
type Key struct {
	FP         string `json:"fp"`
	Type       string `json:"type"`
	Comment    string `json:"comment,omitempty"`
	Managed    bool   `json:"managed,omitempty"`
	Restricted bool   `json:"restricted,omitempty"`
}

// HostKey: öffentlicher Host-Schlüssel („<Art> <Base64>“ ohne Kommentar).
type HostKey struct {
	Type string `json:"type"`
	Line string `json:"line"`
	FP   string `json:"fp"`
}

// Find: Schlüssel mit diesem Fingerabdruck.
func (i *Info) Find(fp string) (Key, bool) {
	if i != nil {
		for _, k := range i.Keys {
			if k.FP == fp {
				return k, true
			}
		}
	}
	return Key{}, false
}

// Clip begrenzt Längen und Anzahl. Vom PDH eingetragene Schlüssel gehen vor.
func (i Info) Clip() Info {
	i.Reason, i.Account = clip(i.Reason, 200), clip(i.Account, maxText)
	var own, other []Key
	for _, k := range i.Keys {
		k.FP, k.Type, k.Comment = clip(k.FP, maxText), clip(k.Type, maxText), clip(k.Comment, maxText)
		if k.Managed {
			own = append(own, k)
		} else {
			other = append(other, k)
		}
	}
	i.Keys = append(own, other...)
	if n := len(i.Keys); n > maxKeys {
		i.Keys, i.More = i.Keys[:maxKeys], i.More+n-maxKeys
	}
	i.HostKeys = append([]HostKey(nil), i.HostKeys[:min(len(i.HostKeys), maxHostKeys)]...)
	i.Hosts = append([]string(nil), i.Hosts[:min(len(i.Hosts), 6)]...)
	i.Ports = append([]int(nil), i.Ports[:min(len(i.Ports), 6)]...)
	return i
}

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// ParseHostKey liest eine .pub-Datei: genau ein öffentlicher Schlüssel ohne Optionen; der Kommentar entfällt.
func ParseHostKey(b []byte) (HostKey, bool) {
	pk, _, opts, rest, err := ssh.ParseAuthorizedKey(b)
	if err != nil || len(opts) > 0 || len(strings.TrimSpace(string(rest))) > 0 {
		return HostKey{}, false
	}
	line := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pk)))
	if len(line) > 1200 {
		return HostKey{}, false
	}
	return HostKey{Type: pk.Type(), Line: line, FP: ssh.FingerprintSHA256(pk)}, true
}

var hostRe = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]{0,251}[A-Za-z0-9])?$`)

// KnownHosts: fertige Zeilen für known_hosts. names gelten mit dem Port des Dienstes, plain ohne Port
// (Cloudflare-Name). Die Schlüssel werden erneut geprüft, Unlesbares entfällt.
func KnownHosts(names, plain []string, port int, keys []HostKey) []string {
	var hosts []string
	seen := map[string]bool{}
	add := func(h string, p int) {
		h = strings.TrimSpace(h)
		if a, err := netip.ParseAddr(h); err == nil {
			h = a.Unmap().WithZone("").String()
		} else if !hostRe.MatchString(h) {
			return
		}
		if p != 22 && p > 0 {
			h = "[" + h + "]:" + strconv.Itoa(p)
		}
		if !seen[h] {
			seen[h] = true
			hosts = append(hosts, h)
		}
	}
	for _, n := range names {
		add(n, port)
	}
	for _, n := range plain {
		add(n, 22)
	}
	if len(hosts) == 0 {
		return nil
	}
	var out []string
	for _, k := range keys {
		if hk, ok := ParseHostKey([]byte(k.Line)); ok {
			out = append(out, strings.Join(hosts, ",")+" "+hk.Line)
		}
	}
	return out
}

// HostOnly: Adresse ohne Port.
func HostOnly(s string) string {
	if h, _, err := net.SplitHostPort(s); err == nil {
		return h
	}
	return strings.Trim(s, "[]")
}

// ── Aufträge ────────────────────────────────────────────────────────────────

const (
	Present = "present" // Schlüssel soll dort stehen
	Absent  = "absent"  // Schlüssel darf dort nicht stehen
)

// OrderView: Stand eines Schlüsselauftrags für die Anzeige.
type OrderView struct {
	FP       string    `json:"fp"`
	Want     string    `json:"want"`
	Label    string    `json:"label,omitempty"`
	Direct   bool      `json:"direct,omitempty"`
	By       string    `json:"by,omitempty"`
	At       time.Time `json:"at"`
	SelfDone bool      `json:"self_done"`
	SelfErr  string    `json:"self_err,omitempty"`
	PeerDone bool      `json:"peer_done"`
	PeerErr  string    `json:"peer_err,omitempty"`
	PeerAt   time.Time `json:"peer_at,omitzero"`
	Expired  bool      `json:"expired,omitempty"` // Eintragen aus einer früheren Amtszeit: wird nicht nachgeholt
}

// ── Aufruf „SSH-Zugang schließen“ (pdh-ha → PDH am selben Server) ───────────

const (
	CloseGive = "abgeben"    // dieser Server gibt die Rolle gleich ab
	CloseTake = "uebernahme" // dieser Server hat übernommen
	// ClosePath und CloseHeader: Weg und Nachweis des Aufrufs.
	ClosePath   = "/ha/ssh-close"
	CloseHeader = "X-Pdh-Ha-Sign"
	// CloseReply: Kennzeichen jeder Antwort des PDH auf einen Aufruf mit gültigem Nachweis. Ohne es hat etwas anderes geantwortet.
	CloseReply = "X-Pdh-Ssh-Close"

	closeSkew = 5 * time.Minute
)

func closeMAC(token, why string, ts int64) string {
	m := hmac.New(sha256.New, []byte(token))
	m.Write([]byte("pdh-ha ssh-close\n" + why + "\n" + strconv.FormatInt(ts, 10)))
	return hex.EncodeToString(m.Sum(nil))
}

// CloseSign: Nachweis mit dem gemeinsamen Geheimnis des Servers; das Geheimnis selbst wird nie gesendet.
func CloseSign(token, why string, now time.Time) string {
	return strconv.FormatInt(now.Unix(), 10) + ":" + closeMAC(token, why, now.Unix())
}

// CloseVerify prüft den Nachweis (höchstens 5 Minuten alt).
func CloseVerify(token, why, sign string, now time.Time) bool {
	ts, mac, ok := strings.Cut(sign, ":")
	if !ok || token == "" || (why != CloseGive && why != CloseTake) {
		return false
	}
	n, err := strconv.ParseInt(ts, 10, 64)
	if err != nil {
		return false
	}
	if d := now.Sub(time.Unix(n, 0)); d > closeSkew || d < -closeSkew {
		return false
	}
	return hmac.Equal([]byte(mac), []byte(closeMAC(token, why, n)))
}

// FPRe: SHA256-Fingerabdruck wie von ssh-keygen.
var FPRe = regexp.MustCompile(`^SHA256:[A-Za-z0-9+/]{43}$`)

// PublicFP prüft eine öffentliche Schlüsselzeile (eine Zeile, keine Optionen, keine Steuerzeichen) und liefert
// Zeile ohne Kommentar samt Fingerabdruck.
func PublicFP(raw string) (line, fp string, ok bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 8<<10 || strings.ContainsFunc(raw, func(r rune) bool { return r < 0x20 && r != '\t' || r == 0x7f }) {
		return "", "", false
	}
	pk, _, opts, rest, err := ssh.ParseAuthorizedKey([]byte(raw))
	if err != nil || len(opts) > 0 || len(rest) > 0 {
		return "", "", false
	}
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pk))), ssh.FingerprintSHA256(pk), true
}
