package web

import (
	"strings"
	"testing"
	"time"

	"pdh/internal/modules/timetracking"
)

// Detailseiten im KVP-/Windows-11-Aufbau: Reiter „Bearbeiten“ mit Einstellungs-Zeilen,
// Reiter „Zeit“, gemeinsamer Ersatzteil-Dialog – mit gefuellten Daten gerendert.
func TestDetailEditTabs(t *testing.T) {
	tmpl := loadTestTemplates(t)
	d := 42
	run := &timetracking.TimeEntry{ID: "r1", Description: "läuft", StartedAt: time.Now()}
	entries := []*timetracking.TimeEntry{{ID: "e1", Description: "Montage", DurationMin: &d, UserName: "Max"}, {ID: "e2"}}
	users := []UserOption{{ID: "u1", Name: "Max"}}

	mat := BaseData{Material: materialView{Reserve: true, Remove: true}}
	out := renderPage(t, tmpl, "ticket_detail", TicketDetailData{
		BaseData: mat,
		Ticket:   TicketView{ID: "t1", Title: "T", Status: "open", DueDate: "01.01.2027", DueDateISO: "2027-01-01", CostCenterNumber: "4711", CostCenterName: "Fertigung", RecordImageURL: "/x.png", ResponsibleID: "u1"},
		Users:    users, RunningTime: run, TimeEntries: entries,
		StatusOptions: []StatusOption{{"open", "Offen"}, {"resolved", "Gelöst"}},
	})
	for _, w := range []string{`data-save="/records/ticket/t1/people"`, "4711 – Fertigung", `hx-get="/time/ziel/ticket/t1"`, "Zeit stoppen", `id="material-dialog"`, `data-material="ticket:t1" data-remove`, "pdhRecSave(this)"} {
		if !strings.Contains(out, w) {
			t.Errorf("ticket: %q fehlt", w)
		}
	}
	if strings.Contains(out, `value="resolved"`) {
		t.Error("ticket: Gelöst ohne Assistent wählbar")
	}

	out = renderPage(t, tmpl, "fault_detail", FaultDetailData{
		BaseData: mat,
		Fault:    FaultDetailView{ID: "f1", Title: "F", Status: "detected", TicketPending: true, CostCenterNumber: "1", DueDate: "x"},
		Users:    users, TimeEntries: entries,
	})
	for _, w := range []string{`data-save="/faults/f1/infrastructure-web"`, "w11-infobar warning", `hx-get="/time/ziel/fault/f1"`, "Zeit erfassen", `data-material="fault:f1" data-remove`, `data-mod="fault"`} {
		if !strings.Contains(out, w) {
			t.Errorf("fault: %q fehlt", w)
		}
	}

	out = renderPage(t, tmpl, "task_detail", TaskDetailData{
		BaseData: mat,
		Task:     TaskView{ID: "k1", Title: "K", CanResolve: true, AssignedIDSet: map[string]bool{"u1": true}, ProjectID: "p1", ProjectName: "P"},
		Users:    users, RunningTime: run, TimeEntries: entries,
	})
	for _, w := range []string{`data-clear="infrastructure_id:clear_infrastructure"`, `name="assigned_to_ids"`, `href="/projects/p1"`, `data-material="task:k1" data-remove`, `name="color"`, `hx-get="/time/ziel/task/k1"`, "stopTaskTime("} {
		if !strings.Contains(out, w) {
			t.Errorf("task: %q fehlt", w)
		}
	}
}

// Kommentare erscheinen nach dem Neuladen (vorher wurde die Liste nie gefüllt).
func TestTicketDetailShowsComments(t *testing.T) {
	tmpl := loadTestTemplates(t)
	out := renderPage(t, tmpl, "ticket_detail", TicketDetailData{
		Ticket:       TicketView{ID: "t1", Title: "T", Status: "open"},
		CommentCount: 2,
	})
	// die Liste kommt über den Baustein „Meldungen“ (work_feed.go, ?view=msgs, 0.82.309);
	// die Seite zeigt nur den Reiter und den Platzhalter, der den Baustein nachlädt
	for _, w := range []string{`data-tab="msgs"`, `hx-get="/work/ticket/t1/feed?view=msgs"`} {
		if !strings.Contains(out, w) {
			t.Errorf("%q fehlt", w)
		}
	}
}
