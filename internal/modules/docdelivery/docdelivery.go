// Package docdelivery: Ziele und Zustellungen des gemeinsamen Auslöser-Moduls für
// Dokumente (Anhang, Netzlaufwerk, Mail, Druck). Reine Regeln ohne Datenbank:
// Prüfung der Ziele, Pfadmuster, Wiederholfristen. Die Ausführung liegt in
// internal/web/doc_delivery.go.
package docdelivery

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Ziel-Arten.
const (
	KindAttachment = "attachment" // PDF an die Anlage des Dokuments hängen
	KindDrive      = "drive"      // Netzlaufwerk, Pfad aus festem Muster
	KindMail       = "mail"       // E-Mail an Benutzer und Adressen
	KindPrint      = "print"      // Netzwerkdrucker, nur der festgelegte
)

// Zustände einer Zustellung. „sending“ und „unclear“ wiederholt das Programm nie von selbst.
const (
	StateSending = "sending"
	StateSent    = "sent"
	StateError   = "error"
	StateUnclear = "unclear"
	StateSkipped = "skipped" // übersprungen oder abgelehnt (Grund steht dabei), keine Wiederholung
)

// MaxPrintPerRule: Obergrenze der Druckmenge je Regel und Dokument.
const MaxPrintPerRule = 200

// MaxTargets: höchstens so viele Ziele je Regel.
const MaxTargets = 8

// Target ist ein Ziel einer Regel (als JSON in doc_triggers.targets).
type Target struct {
	Kind    string   `json:"kind"`
	Drive   string   `json:"drive,omitempty"`   // Netzlaufwerk-Kennung
	Pattern string   `json:"pattern,omitempty"` // Pfadmuster, z. B. {Art}/{Jahr}/{Anlage}/{Nummer}.pdf
	Printer string   `json:"printer,omitempty"` // Drucker-Kennung
	Copies  int      `json:"copies,omitempty"`
	Users   []string `json:"users,omitempty"`
	Emails  []string `json:"emails,omitempty"`
}

var errTarget = errors.New("Ungültiges Ziel")

// Key ist der stabile Schlüssel eines Ziels: je Dokument und Regel wird jedes Ziel einmal bedient.
// Der Schlüssel ist die Art plus ein Hash der Angaben – so bleibt er kurz und enthält keine Adressen.
func (t Target) Key() string {
	var raw string
	switch t.Kind {
	case KindDrive:
		raw = t.Drive + "\x00" + t.Pattern
	case KindPrint:
		raw = t.Printer
	case KindMail:
		u, e := append([]string(nil), t.Users...), append([]string(nil), t.Emails...)
		sort.Strings(u)
		for i := range e {
			e[i] = strings.ToLower(e[i])
		}
		sort.Strings(e)
		raw = strings.Join(u, ",") + "|" + strings.Join(e, ",")
	default:
		return t.Kind
	}
	sum := sha256.Sum256([]byte(raw))
	return t.Kind + ":" + hex.EncodeToString(sum[:16])
}

var uuidRe = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// Validate prüft ein Ziel ohne Datenbank (Form, nicht Existenz).
func (t Target) Validate() error {
	switch t.Kind {
	case KindAttachment:
		return nil
	case KindDrive:
		if !uuidRe.MatchString(t.Drive) {
			return errors.New("Bitte ein Netzlaufwerk wählen.")
		}
		return ValidatePattern(t.Pattern)
	case KindPrint:
		if !uuidRe.MatchString(t.Printer) {
			return errors.New("Druck nur mit festem Drucker.")
		}
		if t.Copies < 1 || t.Copies > MaxPrintPerRule {
			return errors.New("Die Druckmenge liegt zwischen 1 und " + strconv.Itoa(MaxPrintPerRule) + ".")
		}
		return nil
	case KindMail:
		if len(t.Users) == 0 && len(t.Emails) == 0 {
			return errors.New("Bitte mindestens einen Empfänger angeben.")
		}
		return nil
	}
	return errTarget
}

// ValidateAll prüft die Liste und die Gesamtmenge je Regel (Druck höchstens MaxPrintPerRule).
func ValidateAll(ts []Target) error {
	if len(ts) > MaxTargets {
		return errors.New("Zu viele Ziele.")
	}
	seen := map[string]bool{}
	print := 0
	for _, t := range ts {
		if err := t.Validate(); err != nil {
			return err
		}
		if seen[t.Key()] {
			return errors.New("Ein Ziel steht doppelt in der Regel.")
		}
		seen[t.Key()] = true
		if t.Kind == KindPrint {
			print += t.Copies
		}
	}
	if print > MaxPrintPerRule {
		return errors.New("Die Druckmenge einer Regel ist auf " + strconv.Itoa(MaxPrintPerRule) + " begrenzt.")
	}
	return nil
}

// Platzhalter des Pfadmusters: nur dieser feste Katalog.
var Placeholders = []string{"Art", "Jahr", "Monat", "Anlage", "Nummer"}

var phRe = regexp.MustCompile(`\{([^{}]*)\}`)

// ValidatePattern prüft ein Pfadmuster: feste Platzhalter, kein „..“, kein absoluter Pfad,
// keine Laufwerksangabe, keine Steuerzeichen, endet auf eine .pdf-Datei.
func ValidatePattern(p string) error {
	bad := errors.New("Ungültiges Pfadmuster. Erlaubt: Ordner und Dateiname mit {Art}, {Jahr}, {Monat}, {Anlage}, {Nummer}; der Dateiname endet auf .pdf.")
	if p == "" || len([]rune(p)) > 200 || strings.ContainsAny(p, ":*?\"<>|") {
		return bad
	}
	for _, r := range p {
		if unicode.IsControl(r) {
			return bad
		}
	}
	if strings.HasPrefix(p, "/") || strings.HasPrefix(p, `\`) || strings.HasPrefix(p, "~") {
		return bad
	}
	for _, m := range phRe.FindAllStringSubmatch(p, -1) {
		ok := false
		for _, n := range Placeholders {
			ok = ok || m[1] == n
		}
		if !ok {
			return bad
		}
	}
	rest := phRe.ReplaceAllString(p, "")
	if strings.ContainsAny(rest, "{}") {
		return bad
	}
	parts := strings.Split(strings.ReplaceAll(p, `\`, "/"), "/")
	for _, s := range parts {
		if strings.Contains(s, "..") {
			return bad
		}
	}
	if !strings.HasSuffix(strings.ToLower(parts[len(parts)-1]), ".pdf") || len(parts[len(parts)-1]) <= 4 {
		return bad
	}
	return nil
}

// Expand setzt die Werte ein. safe macht jeden Wert dateinamensicher (Aufrufer: driveSafeName);
// ein Wert ohne Inhalt wird „_“. Liefert Unterordner (ohne Dateiname) und Dateiname.
func Expand(pattern string, values map[string]string, safe func(string) string) (dir, name string, err error) {
	if err := ValidatePattern(pattern); err != nil {
		return "", "", err
	}
	out := phRe.ReplaceAllStringFunc(pattern, func(m string) string {
		v := safe(values[m[1:len(m)-1]])
		if v == "" {
			v = "_"
		}
		return v
	})
	parts := strings.Split(strings.ReplaceAll(out, `\`, "/"), "/")
	var keep []string
	for _, s := range parts {
		s = strings.TrimSpace(s)
		if s == "" || s == "." {
			continue
		}
		if s == ".." {
			return "", "", errors.New("Ungültiger Pfad.")
		}
		keep = append(keep, s)
	}
	if len(keep) == 0 {
		return "", "", errors.New("Ungültiger Pfad.")
	}
	return strings.Join(keep[:len(keep)-1], "/"), keep[len(keep)-1], nil
}

// Window: Gültigkeitsfenster einer Regel (Tage und Wochentage 1 = Montag … 7 = Sonntag; leer = alle).
type Window struct {
	From, To *time.Time
	Weekdays []int
}

// Allows: gilt die Regel an diesem Tag? Vergleich nach Kalendertag der Ortszeit von t.
func (w Window) Allows(t time.Time) bool {
	day := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
	if w.From != nil && day.Before(time.Date(w.From.Year(), w.From.Month(), w.From.Day(), 0, 0, 0, 0, time.UTC)) {
		return false
	}
	if w.To != nil && day.After(time.Date(w.To.Year(), w.To.Month(), w.To.Day(), 0, 0, 0, 0, time.UTC)) {
		return false
	}
	if len(w.Weekdays) == 0 {
		return true
	}
	wd := int(t.Weekday())
	if wd == 0 {
		wd = 7
	}
	for _, d := range w.Weekdays {
		if d == wd {
			return true
		}
	}
	return false
}

// retry: Wartezeit nach dem n-ten eindeutigen Fehlschlag: 15 min, 1 h, 6 h, 24 h, danach Schluss.
var retry = []time.Duration{15 * time.Minute, time.Hour, 6 * time.Hour, 24 * time.Hour}

// NextTry liefert den nächsten Versuch nach attempts Versuchen; ok = false: Schluss.
func NextTry(attempts int, now time.Time) (time.Time, bool) {
	if attempts < 1 {
		attempts = 1
	}
	if attempts > len(retry) {
		return time.Time{}, false
	}
	return now.Add(retry[attempts-1]), true
}
