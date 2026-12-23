package messenger

import (
	"net/url"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"rsc.io/qr"
)

// Befehle des Bots (nur Telegram, Stufe 2). Der Parser ist streng: nur diese Namen (und ihre englischen
// Kurzformen) sind Befehle; alles andere ist kein Befehl und wird nie als solcher behandelt.
const (
	CmdStart    = "start"
	CmdHelp     = "hilfe"
	CmdStop     = "stopp"
	CmdReport   = "melden"
	CmdStatus   = "status"
	CmdCancel   = "abbrechen"
	MaxInputLen = 1000 // Zeichen je Eingabe im Chat (Kurztext der Meldung, Kommentar)
	MaxTextLen  = 4000 // Telegram erlaubt 4096; Sicherheitsabstand für die Zählung in UTF-16
)

var cmdAlias = map[string]string{
	"start": CmdStart, "hilfe": CmdHelp, "help": CmdHelp, "stopp": CmdStop, "stop": CmdStop,
	"melden": CmdReport, "report": CmdReport, "status": CmdStatus, "abbrechen": CmdCancel, "cancel": CmdCancel,
}

// ParseCommand zerlegt „/melden@Bot“ streng: name ist der Befehl in Grundform, known = false bei jedem anderen
// Befehl („/foo“). Kein Schrägstrich am Anfang: name "" und known = false (kein Befehl).
func ParseCommand(text string) (name, arg string, known bool) {
	raw, arg := Command(text)
	if raw == "" {
		return "", "", false
	}
	name, known = cmdAlias[raw]
	if !known {
		return "", "", false // ein unbekannter Befehl trägt nie ein Argument weiter
	}
	return name, arg, true
}

// CleanInput macht aus einer Eingabe im Chat einen sicheren Text: Steuerzeichen und Umkehrzeichen der
// Schreibrichtung werden zu Leerzeichen, Zeilenumbrüche bleiben, am Rand wird gekürzt. Es ist immer reiner Text
// (Telegram bekommt nie parse_mode), daher muss nichts maskiert werden.
func CleanInput(s string, max int) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case r == '\n':
			return '\n'
		case r == '\r' || r == '\t':
			return ' '
		case unicode.IsControl(r), r >= 0x202A && r <= 0x202E, r >= 0x2066 && r <= 0x2069, r == 0xFEFF:
			return ' '
		}
		return r
	}, s)
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) > max {
		s = string([]rune(s)[:max])
	}
	return s
}

// Clip kürzt eine Antwort auf die Grenze von Telegram (mit „…“).
func Clip(s string, max int) string {
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	return string([]rune(s)[:max-1]) + "…"
}

// Bot-Namen bei Telegram: 5–32 Zeichen, Buchstaben, Ziffern, Unterstrich, beginnt mit einem Buchstaben.
var botNameRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{4,31}$`)

// ValidBotName prüft die Form des Bot-Namens (ohne @).
func ValidBotName(n string) bool { return botNameRe.MatchString(n) }

// StartLink ist der Telegram-Link, der den Bot mit dem Einmal-Code öffnet (https://t.me/<Bot>?start=<Code>).
// Im Link steht nur der Einmal-Code, nie ein Token. Ohne gültigen Bot-Namen oder Code: "".
func StartLink(bot, code string) string {
	code, ok := NormalizeCode(code)
	if !ok || !ValidBotName(bot) {
		return ""
	}
	return "https://t.me/" + url.PathEscape(bot) + "?start=" + code
}

// QRSVG zeichnet den Text als QR-Code in einer SVG-Grafik (schwarz auf weißem Grund mit Ruhezone – bleibt in
// jedem Farbschema lesbar). Das Ergebnis enthält nur Zahlen und feste Wörter, nie den Text selbst.
func QRSVG(text string) (string, error) {
	c, err := qr.Encode(text, qr.M)
	if err != nil {
		return "", err
	}
	const quiet = 4
	n := c.Size
	var b strings.Builder
	total := n + 2*quiet
	b.WriteString(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 `)
	b.WriteString(itoa(total) + " " + itoa(total))
	b.WriteString(`" shape-rendering="crispEdges" role="img" aria-label="QR">`)
	b.WriteString(`<rect width="` + itoa(total) + `" height="` + itoa(total) + `" fill="#fff"/><path fill="#000" d="`)
	for y := 0; y < n; y++ {
		for x := 0; x < n; {
			if !c.Black(x, y) {
				x++
				continue
			}
			start := x
			for x < n && c.Black(x, y) {
				x++
			}
			b.WriteString("M" + itoa(start+quiet) + " " + itoa(y+quiet) + "h" + itoa(x-start) + "v1h-" + itoa(x-start) + "z")
		}
	}
	b.WriteString(`"/></svg>`)
	return b.String(), nil
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var d [20]byte
	i := len(d)
	for n > 0 {
		i--
		d[i] = byte('0' + n%10)
		n /= 10
	}
	return string(d[i:])
}
