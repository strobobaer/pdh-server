package web

import (
	"regexp"
	"strings"
	"testing"
)

// Die Liste der Zuständigen (record_assignees) schreibt nur internal/core/assignees – dort liegen
// Sperre, Höchstzahl, Prüfung der Personen und Verlauf. Spalte assigned_to und Liste halten die
// Auslöser aus Migration 349 gleich.
func TestRecordAssigneesSingleWriter(t *testing.T) {
	re := sqlWriteRe("record_assignees")
	const allowedDir = "internal/core/assignees/"
	seen := 0
	scanGoSources(t, func(rel string, src []byte) {
		if !re.Match(src) {
			return
		}
		if strings.HasPrefix(rel, allowedDir) {
			seen++
			return
		}
		t.Errorf("%s schreibt record_assignees selbst – nur über internal/core/assignees", rel)
	})
	if seen == 0 {
		t.Errorf("keine Schreibstelle in %s gefunden – stimmt das Suchmuster noch?", allowedDir)
	}
}

// Wege, die nur EINE Person setzen (Übernehmen, Zuweisung, Anlegen). Sie ersetzen bzw. setzen den
// Hauptzuständigen; von Hand ergänzte Personen bleiben (Auslöser). Ein neuer Weg für Tickets,
// Störungen oder Aufgaben nimmt internal/core/assignees – oder wird hier mit Grund eingetragen.
func TestSingleAssigneeWritersKnown(t *testing.T) {
	writers := map[string]*regexp.Regexp{
		"assigned_to":    regexp.MustCompile("(?is)(\\bUPDATE\\s+(tickets|faults|tasks|%s|`\\s*\\+[^+]*\\+\\s*`)\\s+SET\\s[^`]{0,80}?\\bassigned_to\\s*=|\\bINSERT\\s+INTO\\s+(tickets|faults|tasks)\\s*\\([^)]*\\bassigned_to\\b)"),
		"task_assignees": sqlWriteRe("task_assignees"),
	}
	allowed := map[string]map[string]string{
		"assigned_to": {
			"internal/modules/extsync/assign.go":       "Abgleich: füllt nur ein leeres Feld, von Hand ergänzte Personen bleiben",
			"internal/core/recmove/recmove.go":         "Umwandeln: neuer Datensatz übernimmt die erste Person, der Rest folgt mit assignees.Copy",
			"internal/modules/faults/repository.go":    "Anlegen (auch das verknüpfte Ticket): erste Person",
			"internal/modules/tickets/tickets.go":      "Anlegen: erste Person, weitere schreibt assignees.Save",
			"internal/web/app_work_actions.go":         "App „Übernehmen“: nur freie Vorgänge (Paket 3: hinzufügen)",
			"internal/web/assignment_board.go":         "Zuweisung durch den Broker: nur freie Vorgänge",
			"internal/web/global_dashboard_actions.go": "Leitstand „Annehmen“ (Paket 3: hinzufügen)",
			"internal/web/handler.go":                  "Personen-Formular ohne Liste (Wartung, Projekt; Ticket/Störung ohne assignees_sent)",
			"internal/web/push.go":                     "Annehmen aus der Benachrichtigung (Paket 3: hinzufügen)",
			"internal/web/terminal_vorgaenge.go":       "Terminal „Weitermachen“ an freien Vorgängen (Paket 3)",
		},
		"task_assignees": {
			"internal/web/app_work_actions.go":         "App „Übernehmen“ (Sicht mit Schreib-Auslöser)",
			"internal/web/assignment_board.go":         "Zuweisung durch den Broker",
			"internal/web/global_dashboard_actions.go": "Leitstand „Annehmen“",
			"internal/web/terminal_vorgaenge.go":       "Terminal „Weitermachen“",
		},
	}
	for what, re := range writers {
		found := map[string]bool{}
		scanGoSources(t, func(rel string, src []byte) {
			if !re.Match(src) || strings.HasPrefix(rel, "internal/core/assignees/") {
				return
			}
			found[rel] = true
			if allowed[what][rel] == "" {
				t.Errorf("%s schreibt %s – Zuständige über internal/core/assignees (oder hier mit Grund eintragen)", rel, what)
			}
		})
		for rel := range allowed[what] {
			if !found[rel] {
				t.Errorf("%s steht als Ausnahme für %s, schreibt es aber nicht (mehr)", rel, what)
			}
		}
	}
}
