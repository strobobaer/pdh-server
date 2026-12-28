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
// Störungen, Aufgaben, Wartung (Auftrag, Plan), Rüstzeiten, Projekte oder IT-Geräte nimmt internal/core/assignees – oder wird hier mit Grund eingetragen.
func TestSingleAssigneeWritersKnown(t *testing.T) {
	writers := map[string]*regexp.Regexp{
		"assigned_to":    regexp.MustCompile("(?is)(\\bUPDATE\\s+(tickets|faults|tasks|maintenance_tasks|maintenance_plans|setup_times|projects|it_assets|%s|`\\s*\\+[^+]*\\+\\s*`)\\s+SET\\s[^`]{0,800}?\\bassigned_to\\s*=|\\bINSERT\\s+INTO\\s+(tickets|faults|tasks|maintenance_tasks|maintenance_plans|setup_times|projects|it_assets)\\s*\\([^)]*\\bassigned_to\\b)"),
		"task_assignees": sqlWriteRe("task_assignees"),
	}
	allowed := map[string]map[string]string{
		"assigned_to": {
			"internal/modules/extsync/assign.go":    "Abgleich: füllt nur ein leeres Feld, von Hand ergänzte Personen bleiben",
			"internal/core/recmove/recmove.go":      "Umwandeln: neuer Datensatz übernimmt die erste Person, der Rest folgt mit assignees.Copy",
			"internal/modules/faults/repository.go": "Anlegen (auch das verknüpfte Ticket): erste Person",
			"internal/modules/tickets/tickets.go":   "Anlegen: erste Person, weitere schreibt assignees.Save",
			"internal/web/app_work_actions.go":      "App „Übernehmen“: nur freie Vorgänge (Paket 3: hinzufügen)",
			"internal/web/assignment_board.go":      "Zuweisung durch den Broker: nur freie Vorgänge",
			"internal/web/handler.go":               "Personen-Formular ohne Liste (klassischer Rahmen, ohne assignees_sent)",

			"internal/modules/maintenance/repo_plans.go": "Wartungsplan anlegen und speichern: Hauptperson, die Liste schreibt assignees.Set",
			"internal/modules/maintenance/repo_tasks.go": "Auftrag anlegen: Hauptperson, weitere schreibt assignees.Set",
			"internal/modules/maintenance/schedule.go":   "Auftrag aus dem Plan: Hauptperson des Termins, weitere mit assignees.CopyOthers",
			"internal/modules/maintenance/obligation.go": "Auftrag aus einer Prüfpflicht: verantwortliche Person",
			"internal/modules/projects/model.go":         "Projekt anlegen: Hauptperson, weitere schreibt assignees.Set",
			"internal/modules/it/it.go":                  "IT-Gerät: Hauptperson, die Liste schreibt assignees.Set",
			"internal/modules/ruesten/store.go":          "Rüstzeit starten und nachtragen: Schichtführer der Anlage",
			"internal/web/planner_maint.go":              "Planer Wartung: nur die Hauptperson, die übrigen bleiben (Paket 3)",
		},
		"task_assignees": {
			"internal/web/app_work_actions.go": "App „Übernehmen“ (Sicht mit Schreib-Auslöser)",
			"internal/web/assignment_board.go": "Zuweisung durch den Broker",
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

// Beteiligung („meine“, „darf“) fragt bei allen Arten aus internal/core/assignees alle Zuständigen
// (assignees.Cond), nicht nur die Spalte assigned_to (Hauptperson). Wer assigned_to mit
// einer Person vergleicht, ohne in der Nähe assignees.Cond zu nennen, steht hier mit Anzahl
// und Grund. Ein neuer Treffer heißt: Cond ergänzen.
func TestAssignedToConditionsKnown(t *testing.T) {
	re := regexp.MustCompile(`(?is)\bassigned_to(::text)?\s*=\s*\$(\d+|%(\[\d\])?d)|\$(\d+|%(\[\d\])?d)(::uuid)?\s+IN\s*\([^)]*\bassigned_to\b`)
	type known struct {
		n   int
		why string
	}
	allowed := map[string]known{
		"internal/modules/it/it.go":                  {1, "IT-Gerät (Schreiben)"},
		"internal/modules/maintenance/repo_plans.go": {2, "Wartungsplan und Termine (Schreiben)"},
		"internal/modules/maintenance/visits.go":     {2, "Wartungstermin (Schreiben: StaffVisit und MoveStaffVisit)"},
		"internal/web/app_work_actions.go":           {1, "App „Übernehmen“: Schreiben an freien Vorgängen"},
		"internal/web/assignment_board.go":           {1, "Broker: Schreiben an freien Vorgängen"},
		"internal/web/dashboard_widgets_calendar.go": {1, "Wartungstermine"},
		"internal/web/handler.go":                    {1, "Personen-Formular ohne Liste (Schreiben)"},
		"internal/web/microsoft_calendar.go":         {1, "Wartungstermine"},
		"internal/web/planned_stop.go":               {1, "Wartung und Aufgabe in einer Abfrage; record_assignees und task_assignees stehen direkt daneben"},
		"internal/web/planner_maint.go":              {1, "Planer Wartung (Schreiben)"},
		"internal/web/work_board.go":                 {1, "assignees.Cond folgt nach der Fallunterscheidung"},
	}
	found := map[string]int{}
	scanGoSources(t, func(rel string, src []byte) {
		for _, m := range re.FindAllIndex(src, -1) {
			from, to := max(0, m[0]-400), min(len(src), m[1]+400)
			near := string(src[from:to])
			if strings.Contains(near, "assignees.Cond(") || strings.Contains(near, "userExtraAssignee(") {
				continue
			}
			found[rel]++
		}
	})
	for rel, n := range found {
		if n != allowed[rel].n {
			t.Errorf("%s: %d Bedingung(en) nur auf assigned_to, bekannt sind %d – assignees.Cond ergänzen oder hier mit Grund eintragen", rel, n, allowed[rel].n)
		}
	}
	for rel, k := range allowed {
		if found[rel] == 0 {
			t.Errorf("%s steht als Ausnahme (%s), hat aber keinen Treffer mehr", rel, k.why)
		}
	}
}
