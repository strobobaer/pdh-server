package web

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const mrUUID = "019a0b1c-2d3e-7f40-8a5b-6c7d8e9f0a1b"

// Alle Texte, die das Programm an eine Bewegung schreibt, und freier Text – mit verknüpftem Vorgang, ohne
// ihn und mit einer Anlage, je mit und ohne Sicht.
func TestMovementRefText(t *testing.T) {
	for _, c := range []struct{ name, ref, kind, title, visible, hidden string }{
		// verknüpft
		{"Reservierung", "Reservierung Störung " + mrUUID, "Störung", "Presse klemmt", "Reservierung · Störung: Presse klemmt", "Reservierung · Störung"},
		{"Reservierung Ticket", "Reservierung Ticket " + mrUUID, "Ticket", "T", "Reservierung · Ticket: T", "Reservierung · Ticket"},
		{"Reservierung Aufgabe", "Reservierung Aufgabe " + mrUUID, "Aufgabe", "A", "Reservierung · Aufgabe: A", "Reservierung · Aufgabe"},
		{"Reservierung Wartung", "Reservierung Wartung " + mrUUID, "Wartung", "W", "Reservierung · Wartung: W", "Reservierung · Wartung"},
		{"Reservierung Anlage", "Reservierung Anlage " + mrUUID, "Anlage", "Presse 3", "Reservierung · Anlage: Presse 3", "Reservierung · Anlage"},
		{"inzwischen umgewandelt", "Reservierung Störung " + mrUUID, "Ticket", "Presse klemmt", "Reservierung · Ticket: Presse klemmt", "Reservierung · Ticket"},
		{"Abschluss Störung", "Störung " + mrUUID, "Störung", "Presse klemmt", "Störung: Presse klemmt", "Störung"},
		{"Abschluss Ticket", "Ticket " + mrUUID, "Ticket", "T", "Ticket: T", "Ticket"},
		{"Abschluss Aufgabe", "Aufgabe " + mrUUID, "Aufgabe", "A", "Aufgabe: A", "Aufgabe"},
		{"Abschluss Wartung", "Wartungsauftrag " + mrUUID, "Wartung", "W", "Wartung: W", "Wartung"},
		{"Entnahme", "Entnahme · Störung: Presse klemmt", "Störung", "Presse klemmt", "Entnahme · Störung: Presse klemmt", "Entnahme · Störung"},
		{"Ausbuchung (bis 0.82.96)", "Ausbuchung · Ticket: T", "Ticket", "T", "Ausbuchung · Ticket: T", "Ausbuchung · Ticket"},
		{"Rückgabe", "Rückgabe · Anlage: Presse 3", "Anlage", "Presse 3", "Rückgabe · Anlage: Presse 3", "Rückgabe · Anlage"},
		{"Rückbuchung", "Rückbuchung Reservierung", "Störung", "Presse klemmt", "Rückbuchung Reservierung · Störung: Presse klemmt", "Rückbuchung Reservierung · Störung"},
		{"freier Text", "Ersatz für Lager Müller", "Störung", "Presse klemmt", "Ersatz für Lager Müller", "Störung"},
		{"freier Text, beginnt wie eine Buchung", "Entnahme für Müller", "Störung", "Presse klemmt", "Entnahme für Müller", "Entnahme · Störung"},
		{"freier Text mit Kennung", "siehe Störung " + mrUUID, "Störung", "Presse klemmt", "siehe Störung " + mrUUID, "Störung"},
		{"leer", "", "Störung", "Presse klemmt", "", ""},
		{"ohne Titel", "Störung " + mrUUID, "Störung", "", "Störung", "Störung"},
		// Vorgang gelöscht oder nie einer verknüpft (hidden = die Person sieht die Art nicht überall)
		{"Kennung, gelöscht", "Reservierung Störung " + mrUUID, "", "", "Reservierung · Störung", "Reservierung · Störung"},
		{"Abschluss, gelöscht", "Wartungsauftrag " + mrUUID, "", "", "Wartung", "Wartung"},
		{"Titel, gelöscht", "Entnahme · Störung: Presse klemmt", "", "", "Entnahme · Störung: Presse klemmt", "Entnahme · Störung"},
		{"Anlage, gelöscht", "Rückgabe · Anlage: Presse 3", "", "", "Rückgabe · Anlage: Presse 3", "Rückgabe · Anlage"},
		{"Rückbuchung, gelöscht", "Rückbuchung Reservierung", "", "", "Rückbuchung Reservierung", "Rückbuchung Reservierung"},
		{"Zugang", "Zugang", "", "", "Zugang", "Zugang"},
		{"Korrektur", "Korrektur: Zählfehler", "", "", "Korrektur: Zählfehler", "Korrektur: Zählfehler"},
		{"Inventur", "Inventur 019a0b1c", "", "", "Inventur 019a0b1c", "Inventur 019a0b1c"},
		{"Bestellung", "Wareneingang B-1 · LS 7", "", "", "Wareneingang B-1 · LS 7", "Wareneingang B-1 · LS 7"},
		{"freier Text, beginnt mit der Art", "Störung: Pumpe geliefert", "", "", "Störung: Pumpe geliefert", "Störung: Pumpe geliefert"},
	} {
		if got := movementRefText(c.ref, c.kind, c.title, true); got != c.visible {
			t.Errorf("%s, sichtbar: %q, erwartet %q", c.name, got, c.visible)
		}
		if got := movementRefText(c.ref, c.kind, c.title, false); got != c.hidden {
			t.Errorf("%s, nicht sichtbar: %q, erwartet %q", c.name, got, c.hidden)
		}
	}
}

func TestMovementNotes(t *testing.T) {
	for _, c := range []struct {
		notes        string
		visible, own bool
		want         string
	}{
		{"Welle gebrochen", true, false, "Welle gebrochen"},
		{"Welle gebrochen", false, true, "Welle gebrochen"}, // eigene Buchung
		{"Welle gebrochen", false, false, ""},
		{"Welle gebrochen · aus Reservierung", false, false, "aus Reservierung"},
		{"aus Reservierung", false, false, "aus Reservierung"},
		{"Vorgang gelöscht", false, false, "Vorgang gelöscht"},
		{"", false, false, ""},
	} {
		if got := movementNotes(c.notes, c.visible, c.own); got != c.want {
			t.Errorf("%+v: %q", c, got)
		}
	}
}

// Nullwert (Rechte nicht lesbar): nichts sichtbar, auch nicht „überall“.
func TestMovesRefSightArgs(t *testing.T) {
	a := movesRefSight{}.args()
	if len(a) != movesRefArgs || len(a[2].([]string)) != 0 || len(a[8].([]string)) != 0 || a[2].([]string) == nil || a[8].([]string) == nil {
		t.Errorf("Nullwert: %+v", a)
	}
	s := movesRefSight{uid: "u", refKinds: []string{"fault", "ticket", "maintenance"}, infra: true, infraDeps: []string{"d"}}
	s.refPermDeps = map[string][]string{"ticket": {"d"}} // Tickets nur in einer Abteilung
	a = s.args()
	if got := strings.Join(a[2].([]string), ","); got != "fault,ticket,maintenance,infrastructure" {
		t.Errorf("Arten: %s", got)
	}
	if got := a[8].([]string); !slices.Equal(got, []string{"Störung", "Wartung", "Wartungsauftrag"}) {
		t.Errorf("überall: %v", got)
	}
	s.refDeps = []string{} // Rolle mit Abteilung: kein Vorgang „überall“
	s.infraDeps = nil
	if got := s.args()[8].([]string); !slices.Equal(got, []string{"Anlage"}) {
		t.Errorf("mit Abteilungssicht: %v", got)
	}
	checkPlaceholders(t, movesRefColsSQL(4), 12, 4)
}

// Ein Text für dasselbe, in der Sprache der Person.
func TestMovesLink(t *testing.T) {
	i18nDir = filepath.Join("..", "..", "web", "i18n")
	for _, c := range []struct{ lang, kind, title, href, wantHref, want string }{
		{"de", "Störung", "Presse klemmt", "/faults/1", "/faults/1", "Störung: Presse klemmt"},
		{"de", "Störung", "", "", "", "Störung (kein Zugriff)"},
		{"de", "Anlage", "", "", "", "Anlage einer anderen Abteilung"},
		{"de", "", "", "", "", ""},
		{"en", "Störung", "Presse klemmt", "/faults/1", "/faults/1", "Fault: Presse klemmt"},
		{"en", "Störung", "", "", "", "Fault (no access)"},
		{"en", "Anlage", "", "", "", "Asset of another department"},
	} {
		if href, label := movesLink(c.lang, c.kind, c.title, c.href); href != c.wantHref || label != c.want {
			t.Errorf("%+v: %q %q", c, href, label)
		}
	}
}
