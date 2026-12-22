// Package vorgnr formatiert und liest die fortlaufende Vorgangsnummer (Migration 447).
//
// Jede Vorgangsart hat einen eigenen Zähler (Sequenz in der Datenbank, Spalte „number“,
// Vorgabewert nextval): Störung ST-, Ticket TK-, Aufgabe AU-, Wartungsauftrag WA-,
// Projekt PR-. Die Nummer vergibt die Datenbank beim Anlegen – jeder Anlegeweg (Web,
// Schnittstelle, App, Abgleich, Mail, Telegram, Wartungspläne, Assistenten) bekommt sie
// dadurch ohne eigenen Code; sie wird nie wiederverwendet. Rüstvorgänge (RZ-, ruesten.Number)
// und KVP-Ideen haben schon eine eigene Nummer und bleiben unverändert.
package vorgnr

import (
	"fmt"
	"strconv"
	"strings"
)

// Art ist die Vorgangsart im Sinne der Nummernkreise.
type Art string

const (
	Stoerung Art = "fault"
	Ticket   Art = "ticket"
	Aufgabe  Art = "task"
	Wartung  Art = "maintenance"
	Projekt  Art = "project"
)

// Arten in fester Reihenfolge (Suche, Tests).
var Arten = []Art{Stoerung, Ticket, Aufgabe, Wartung, Projekt}

// Tabelle je Art (für Suche und Prüfungen).
var Tabelle = map[Art]string{
	Stoerung: "faults", Ticket: "tickets", Aufgabe: "tasks", Wartung: "maintenance_tasks", Projekt: "projects",
}

var prefix = map[Art]string{Stoerung: "ST", Ticket: "TK", Aufgabe: "AU", Wartung: "WA", Projekt: "PR"}

// Prefix liefert „ST“, „TK“ … (leer bei unbekannter Art).
func Prefix(a Art) string { return prefix[a] }

// Format formatiert die Nummer, z. B. „ST-0012“. Nummern ab 10000 wachsen weiter („ST-12345“);
// n <= 0 (noch nicht gelesen) ergibt einen leeren Text.
func Format(a Art, n int) string {
	p := prefix[a]
	if p == "" || n <= 0 {
		return ""
	}
	return fmt.Sprintf("%s-%04d", p, n)
}

// Parse liest „ST-0012“, „st 12“, „ST12“ (Groß-/Kleinschreibung egal). ok ist nur wahr, wenn der Text
// ganz aus Kürzel und Zahl besteht.
func Parse(s string) (a Art, n int, ok bool) {
	s = strings.ToUpper(strings.TrimSpace(s))
	if len(s) < 3 {
		return "", 0, false
	}
	for art, p := range prefix {
		if !strings.HasPrefix(s, p) {
			continue
		}
		rest := strings.TrimLeft(strings.TrimPrefix(s, p), "-– ")
		if rest == "" || len(rest) > 9 {
			continue
		}
		v, err := strconv.Atoi(rest)
		if err != nil || v <= 0 {
			continue
		}
		return art, v, true
	}
	return "", 0, false
}

// ArtOf ordnet die im PDH üblichen Art-Namen („fault“, „ticket“, „task“, „maintenance“,
// „maintenance_task“, „project“) einer Nummernart zu.
func ArtOf(kind string) (Art, bool) {
	switch kind {
	case "fault":
		return Stoerung, true
	case "ticket":
		return Ticket, true
	case "task":
		return Aufgabe, true
	case "maintenance", "maintenance_task":
		return Wartung, true
	case "project":
		return Projekt, true
	}
	return "", false
}

// SQL liefert den SQL-Ausdruck der formatierten Nummer („ST-0012“) für die Tabelle mit dem Alias
// alias (leer = ohne Alias); gleiche Schreibweise wie bei Rüstzeiten und KVP (mindestens vier Stellen).
func SQL(a Art, alias string) string {
	col := "number"
	if alias != "" {
		col = alias + ".number"
	}
	return "'" + prefix[a] + "-' || lpad(" + col + "::text, greatest(4, length(" + col + "::text)), '0')"
}

// SQLTitle liefert „ST-0012 · Titel“ als SQL-Ausdruck; titleCol ist die Titelspalte samt Alias.
func SQLTitle(a Art, alias, titleCol string) string {
	return SQL(a, alias) + " || ' · ' || " + titleCol
}

// Prefixes liefert alle Kürzel („ST“, „TK“ …) in fester Reihenfolge.
func Prefixes() []string {
	out := make([]string, 0, len(Arten))
	for _, a := range Arten {
		out = append(out, prefix[a])
	}
	return out
}
