// Package urgency ist die eine Regel „Dringlichkeit“ für alle Listen mit Vorgängen
// (Störungen, Tickets, Aufgaben, Wartungen, Rüstzeiten …) – Anwender 23.12.2026:
// „Die Listen mit Vorgängen egal wo brauchen alle eine Sortierung: Schweregrad,
// Priorität hoch bzw. high immer oben, anschließend nach Fälligkeit.“
//
//  1. „Hoch“ steht vor allem anderen. Als hoch gilt dasselbe wie bei der Zeilenfarbe
//     (sev-high-row): Schweregrad bzw. Priorität „high“ oder „critical“.
//  2. Danach nach Fälligkeit aufsteigend: Überfälliges zuerst, ohne Fälligkeit zuletzt.
//  3. Danach nach Anlagedatum aufsteigend (älteste zuerst) und Kennung – damit die
//     Reihenfolge stabil ist und beim Blättern nichts doppelt oder gar nicht erscheint.
//
// Das ist die Vorgabe. Wählt jemand per Spaltenkopf oder Sortier-Auswahl etwas anderes,
// gilt seine Wahl (Choose); die Regel greift nur ohne ausdrückliche Sortierung.
// Seitenweise Listen (LIMIT/OFFSET) sortieren mit OrderBy in SQL, bereits geladene
// Listen mit Sort bzw. Less – beide meinen dasselbe.
package urgency

import (
	"sort"
	"strings"
	"time"
)

// High: gilt der Wert (Schweregrad einer Störung oder Priorität der übrigen Arten)
// als „hoch“? Genau die Definition der Zeilenfarbe: high oder critical.
func High(prio string) bool {
	switch strings.ToLower(strings.TrimSpace(prio)) {
	case "high", "critical":
		return true
	}
	return false
}

// highSQLList: dieselbe Menge für SQL – nur an einer Stelle gepflegt.
const highSQLList = "'high','critical'"

// OrderBy liefert den ORDER-BY-Ausdruck (ohne das Wort ORDER BY).
//
//	prio:    Spalte des Schweregrads/der Priorität (z. B. "r.priority", "r.severity"); "" = keine Spalte
//	due:     Fälligkeit (z. B. "r.due_date"); "" = keine
//	created: Anlagedatum (z. B. "r.created_at"); "" = entfällt
//	id:      Kennung für die Stabilität (z. B. "r.id"); "" = entfällt
//
// Die Ausdrücke sind feste Quelltext-Texte der Aufrufer, nie Eingaben von Anwendern.
func OrderBy(prio, due, created, id string) string {
	var parts []string
	if prio != "" {
		parts = append(parts, "(COALESCE(("+prio+")::text, '') IN ("+highSQLList+")) DESC")
	}
	if due != "" {
		parts = append(parts, "("+due+") ASC NULLS LAST")
	}
	if created != "" {
		parts = append(parts, "("+created+") ASC")
	}
	if id != "" {
		parts = append(parts, "("+id+") ASC")
	}
	return strings.Join(parts, ", ")
}

// Choose: eine ausdrücklich gewählte Sortierung (Spaltenkopf, Auswahl) gewinnt,
// sonst gilt die Dringlichkeit.
func Choose(explicit, def string) string {
	if strings.TrimSpace(explicit) != "" {
		return explicit
	}
	return def
}

// Item: die für den Vergleich nötigen Angaben eines Vorgangs. Zeit-Null heißt „fehlt“.
type Item struct {
	Prio    string
	Due     time.Time
	Created time.Time
	ID      string
}

// Less: steht a vor b? Dieselbe Reihenfolge wie OrderBy.
func Less(a, b Item) bool {
	if ha, hb := High(a.Prio), High(b.Prio); ha != hb {
		return ha
	}
	if az, bz := a.Due.IsZero(), b.Due.IsZero(); az != bz {
		return !az // ohne Fälligkeit zuletzt
	} else if !az && !a.Due.Equal(b.Due) {
		return a.Due.Before(b.Due)
	}
	if !a.Created.Equal(b.Created) {
		if a.Created.IsZero() != b.Created.IsZero() {
			return !a.Created.IsZero() // NULL steht in SQL (ASC) zuletzt
		}
		return a.Created.Before(b.Created)
	}
	return a.ID < b.ID
}

// Sort ordnet eine geladene Liste stabil nach der Regel (bei völligem Gleichstand
// bleibt die bisherige Reihenfolge).
func Sort[T any](list []T, key func(T) Item) {
	sort.SliceStable(list, func(i, j int) bool { return Less(key(list[i]), key(list[j])) })
}
