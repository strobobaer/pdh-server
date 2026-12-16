package recmove

import "testing"

// Zeitbuchungen und Arbeitssitzungen stehen in polyRefs und sind als Tabellen mit Personensperre markiert:
// lockPeople liest die Personen nur aus polyRefs-Tabellen, die in personLocked stehen (Zeit 1).
func TestPersonLockedTables(t *testing.T) {
	inPoly := map[string]bool{}
	for _, p := range polyRefs {
		inPoly[p.Table] = true
	}
	for _, table := range []string{"time_entries", "work_sessions"} {
		if !personLocked[table] {
			t.Errorf("%s fehlt in personLocked – Umwandeln würde die Zeilen ohne Sperre der Person umhängen", table)
		}
	}
	for table := range personLocked {
		if !inPoly[table] {
			t.Errorf("%s steht in personLocked, aber nicht in polyRefs", table)
		}
	}
}
