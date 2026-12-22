package extsync

import (
	"regexp"
)

// setupWordRe erkennt „Umbau“ im Meldetext einer importierten Zeile (auch als
// Wortteil: „Umbauarbeiten“, „Maschinenumbau“). Solche Zeilen gelten als
// Rüstzeit (Anwender 22.12.2026).
var setupWordRe = regexp.MustCompile(`(?i)umbau`)

// maintenanceWordRe erkennt die Zuordnung zur Instandhaltung (elektrisch oder
// mechanisch, auch „Elektrik“, „Elektriker“, „Mechanik“, „Mechaniker“). Solche
// Meldungen bleiben Störung bzw. Ticket, auch wenn „Umbau“ im Text steht.
var maintenanceWordRe = regexp.MustCompile(`(?i)instandhaltung|elektri|mechani`)

// SetupWordNote ist die Begründung, die der Probelauf nennt.
const SetupWordNote = "Wort „Umbau“ im Meldetext"

// mentionsSetup meldet, ob einer der Texte „Umbau“ enthält.
func mentionsSetup(texts ...string) bool {
	for _, t := range texts {
		if setupWordRe.MatchString(t) {
			return true
		}
	}
	return false
}

// isMaintenanceText meldet, ob einer der Texte die Instandhaltung nennt.
func isMaintenanceText(texts ...string) bool {
	for _, t := range texts {
		if maintenanceWordRe.MatchString(t) {
			return true
		}
	}
	return false
}

// umbauKind entscheidet über die Zielart einer Zeile, die die Regeln zur Störmeldung
// oder zum Ticket machen: Nennt der Meldetext „Umbau“ und ist die Zeile nicht der
// Instandhaltung zugeordnet (assign), wird sie zur Rüstzeit. Alle anderen Arten
// (ausdrückliche Regel auf Rüstzeit, Ordnung & Sauberkeit, Stillstand) bleiben.
func umbauKind(kind string, report, assign []string) (string, bool) {
	if kind != RefFault && kind != RefTicket {
		return kind, false
	}
	if !mentionsSetup(report...) || isMaintenanceText(assign...) {
		return kind, false
	}
	return RefSetup, true
}
