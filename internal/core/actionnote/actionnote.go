// Package actionnote: was der Fertigstellen-Assistent von selbst an den Kommentar einer
// Maßnahme hängt. Der Abgleich erkennt daran, dass eine Maßnahme nur die Lösung wiederholt
// (internal/modules/extsync, foldsInto) – deshalb stehen Anhängen und Erkennen zusammen.
package actionnote

import "strings"

// ViaTerminal: Die Person wurde am Terminal nur gewählt (ohne Karte, ohne Kennwort).
const ViaTerminal = "am Terminal gewählt, nicht selbst angemeldet"

const people = "Beteiligt:"

// Append hängt an, wie die Person angemeldet war (via, leer = selbst) und wer beteiligt
// war – je ein eigener Absatz, in dieser Reihenfolge.
func Append(text, via string, names []string) string {
	if via != "" {
		text += "\n\n" + via
	}
	if len(names) > 0 {
		text += "\n\n" + people + " " + strings.Join(names, ", ")
	}
	return text
}

// IsAddition: Besteht text nur aus dem, was Append anhängt (mindestens einem der Absätze)?
// Jeder andere Absatz ist eigener Inhalt der Maßnahme.
func IsAddition(text string) bool {
	var paras []string
	open := false
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(line)
		switch {
		case line == "":
			open = false
		case open:
			paras[len(paras)-1] += "\n" + line
		default:
			paras, open = append(paras, line), true
		}
	}
	if len(paras) == 0 {
		return false
	}
	if paras[0] == ViaTerminal {
		paras = paras[1:]
	}
	return len(paras) == 0 || len(paras) == 1 && strings.HasPrefix(paras[0], people)
}
