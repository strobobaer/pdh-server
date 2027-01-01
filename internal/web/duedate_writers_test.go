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
		"internal/web/tooling_job.go":                  {1, "Apply nach dem Anlegen"},
		"internal/web/tooling_orders.go":               {1, "Handeingabe: askISO davor und Merker; sonst Apply nach dem Anlegen"},
		"internal/web/mcp_work.go":                     {2, "Hand vor der Transaktion"},
		"internal/web/mcp_maint.go":                    {1, "Hand vor der Transaktion, Merker in derselben"},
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

// Dieselbe Regel für die übrigen Arten (duedate/kinds.go): Spalte je Tabelle.
func TestDueDateKindWriters(t *testing.T) {
	literal := regexp.MustCompile("`[^`]*`|\"(?:[^\"\\\\\n]|\\\\.)*\"")
	tables := []struct{ table, cols string }{
		{"infra_obligations", "next_due"}, {"gauges", "next_due"}, {"bm_loans", "due_on"},
		{"project_milestones", "planned_date|forecast_date"}, {"kvp_ideas", "due_date|feedback_due"},
		{"kvp_actions", "due_date"}, {"ms_documents", "next_review"},
		{"tooling_orders", "expected_on"}, {"lab_orders", "due_on"},
		{"legal_duties", "next_due"}, {"tickets", "wait_until"}, {"tasks", "wait_until"}, {"maintenance_tasks", "wait_until"},
	}
	// zusammengesetztes SQL ohne Tabellenname im selben Stück
	set := regexp.MustCompile(`(?is)\b(next_due|due_on|forecast_date|planned_date|feedback_due|next_review|wait_until)\s*=\s*(\$|CASE\b|NULL\b)`)
	allowed := map[string]struct {
		n   int
		why string
	}{
		"internal/core/duedate/kinds.go":                {6, "die Regel selbst"},
		"internal/web/lab_flow.go":                      {1, "Anlegen: labAskDue davor, rememberDay in derselben Transaktion; automatisch: Apply danach (labFire)"},
		"internal/core/tooling/orders.go":               {2, "Versand und Ändern: askISO davor, Remember in derselben Transaktion beim Aufrufer"},
		"internal/web/tooling_orders_job.go":            {1, "nur Erinnerungsmerker (overdue_for)"},
		"internal/core/recmove/recmove.go":              {1, "Umwandeln: Wiedervorlage wird übernommen, Nachlauf über due_dirty"},
		"internal/modules/inventory/bm_issue.go":        {1, "Confirm oder Apply in derselben Transaktion; Handeingabe: bmAskDueDays"},
		"internal/modules/inventory/bm_loan.go":         {1, "BMExtend: askDay und Remember beim Aufrufer"},
		"internal/modules/inventory/campaign_finish.go": {1, "Inventurkampagne (eigene Art, nicht erfasst)"},
		"internal/modules/maintenance/obligation.go":    {1, "gerechnete Frist (RhythmBase), Termin davor über den Nachlauf"},
		"internal/web/bm_loan.go":                       {2, "nur Erinnerungsmerker"},
		"internal/web/gauges_detail.go":                 {1, "Anlegen: askDay davor; Nachlauf über due_dirty"},
		"internal/web/gauges_ops.go":                    {1, "gerechnete Frist (RhythmBase), Termin davor über den Nachlauf"},
		"internal/web/hoses.go":                         {2, "gerechnete Fristen, Termin davor über den Nachlauf"},
		"internal/web/infra_obligation_rights.go":       {1, "neue Fassung übernimmt die Frist, Nachlauf über due_dirty"},
		"internal/web/infra_obligations.go":             {2, "askDay davor, Remember in derselben Transaktion"},
		"internal/web/kvp.go":                           {3, "Planen und Maßnahme: kvpAskDay; Rückmeldung: Apply nach dem Anlegen"},
		"internal/web/legal_apply.go":                   {1, "askDay davor, Remember in derselben Transaktion; gerechnete Frist: Nachlauf über due_dirty"},
		"internal/web/legal_company_done.go":            {1, "gerechnete Frist (RhythmBase), Apply danach"},
		"internal/web/legal_company_remind.go":          {1, "nur Erinnerungsmerker"},
		"internal/web/legal_company_write.go":           {2, "askISO davor, rememberDay in derselben Transaktion, Apply danach"},
		"internal/web/milestones.go":                    {5, "msAskDay/askISO davor; Umsortieren ändert kein Datum"},
		"internal/web/ms.go":                            {2, "gerechnet: Apply nach Freigabe und Stammdaten"},
		"internal/web/obligation_orders.go":             {1, "nur Merker des Auftragslaufs"},
		"internal/web/protocol_project.go":              {1, "Festsetzen bei der Freigabe: liest die Termine nur (baseline_date), ändert keinen"},
		"internal/web/terminal_vorgaenge.go":            {1, "Vorgabe: ApplyDefault danach"},
		"internal/web/terminal_zeit_weiter.go":          {1, "Vorgabe: ApplyDefault danach"},
		"internal/web/wait.go":                          {1, "askWait/waitHand davor, Remember in derselben Transaktion"},
	}
	found := map[string]int{}
	scanGoSources(t, func(rel string, src []byte) {
		for _, s := range literal.FindAllString(string(src), -1) {
			hit := set.MatchString(s)
			for _, x := range tables {
				hit = hit || (regexp.MustCompile(`(?is)\b(INSERT\s+INTO|UPDATE(\s+ONLY)?)\s+`+x.table+`\b`).MatchString(s) &&
					regexp.MustCompile(`\b(`+x.cols+`)\b`).MatchString(s))
			}
			if hit {
				found[rel]++
			}
		}
	})
	for rel, n := range found {
		if a, ok := allowed[rel]; !ok || n != a.n {
			t.Errorf("%s: %d Schreibstellen für eine Fälligkeit, erwartet %d – neue Stellen müssen internal/core/duedate beachten", rel, n, a.n)
		}
	}
	for rel := range allowed {
		if found[rel] == 0 {
			t.Errorf("%s: keine Schreibstelle mehr gefunden – Ausnahme streichen bzw. Suchmuster prüfen", rel)
		}
	}
}
