package web

import (
	"regexp"
	"testing"
)

// Fälligkeiten nur an Arbeitstagen (internal/core/duedate): Jede Stelle, die due_date von Tickets, Aufgaben oder
// Wartungsaufträgen schreibt, muss die Regel beachten – Handeingaben mit duedate.Hand/CheckDue, gerechnete
// Termine mit duedate.Apply. Eine neue Schreibstelle hier erst eintragen, wenn das erledigt ist; die Zahl je
// Datei hält auch neue Stellen in bekannten Dateien fest.
func TestDueDateWriters(t *testing.T) {
	literal := regexp.MustCompile("`[^`]*`|\"(?:[^\"\\\\\n]|\\\\.)*\"")
	write := regexp.MustCompile(`(?is)\b(INSERT\s+INTO|UPDATE(\s+ONLY)?)\s+(tickets|tasks|maintenance_tasks)\b`)
	// zusammengesetztes SQL: „due_date = …“ ohne Tabellenname im selben Stück
	set := regexp.MustCompile(`(?is)\bdue_date\s*=\s*(\$|CASE\b|NULL\b)`)
	other := regexp.MustCompile(`(?is)\bUPDATE\s+(faults|kvp_ideas|kvp_actions)\b`) // nicht von der Regel erfasst
	allowed := map[string]struct {
		n   int
		why string
	}{
		"internal/core/duedate/store.go":               {2, "die Regel selbst (SetDue, Kalibrieraufgabe in Follow)"},
		"internal/core/duedate/kinds.go":               {1, "die Regel selbst (KVP-Maßnahme)"},
		"internal/core/recmove/recmove.go":             {1, "Umwandeln: Datum wird übernommen, Merker der Störung entfällt bzw. Nachlauf über due_dirty"},
		"internal/modules/extsync/target.go":           {1, "Fremdsystem: nie verlegt"},
		"internal/modules/maintenance/measure_auto.go": {1, "Apply nach dem Anlegen"},
		"internal/modules/maintenance/obligation.go":   {1, "Apply nach dem Anlegen"},
		"internal/modules/maintenance/repo_plans.go":   {1, "applyPlanTaskTx nach der Planänderung"},
		"internal/modules/maintenance/repo_tasks.go":   {3, "Service.CreateTask: Apply; Handwege prüfen mit CheckTaskDue"},
		"internal/modules/maintenance/schedule.go":     {1, "applyPlanTaskTx nach dem Anlegen"},
		"internal/modules/tasks/model.go":              {2, "Service.Create: Apply; Handler prüfen mit Hand"},
		"internal/modules/tickets/tickets.go":          {3, "Service.workday: Apply; Handler prüfen mit Hand (updateDueDateHand: Datum und Merker gemeinsam)"},
		"internal/web/duedate_web.go":                  {1, "moveDueDay: Handverschiebung nach Prüfung (Kalender, Zurücksetzen)"},
		"internal/web/gauges_job.go":                   {1, "Kalibrieraufgaben folgen der Frist des Messmittels (Paket 2)"},
		"internal/web/mcp_work.go":                     {2, "Hand vor der Transaktion"},
		"internal/web/planner_maint.go":                {1, "Hand vor dem Speichern; ein unveränderter Tag wird nicht geschrieben"},
	}
	found := map[string]int{}
	scanGoSources(t, func(rel string, src []byte) {
		for _, s := range literal.FindAllString(string(src), -1) {
			if !regexp.MustCompile(`\bdue_date\b`).MatchString(s) || other.MatchString(s) {
				continue
			}
			if write.MatchString(s) || set.MatchString(s) {
				found[rel]++
			}
		}
	})
	for rel, n := range found {
		if a, ok := allowed[rel]; !ok || n != a.n {
			t.Errorf("%s: %d Schreibstellen für due_date, erwartet %d – neue Stellen müssen internal/core/duedate beachten", rel, n, a.n)
		}
	}
	for rel := range allowed {
		if found[rel] == 0 {
			t.Errorf("%s: keine Schreibstelle mehr gefunden – Ausnahme streichen bzw. Suchmuster prüfen", rel)
		}
	}
}
