package web

import (
	"strings"
	"testing"
)

// Die fortlaufende Vorgangsnummer steht im Kopf des Stamms (neuer und klassischer Rahmen) vor dem Titel.
func TestWorkDetailShowsVorgangsnummer(t *testing.T) {
	cases := workDetailCasesNewFrame(t)
	want := map[string]string{"fault_detail": "ST-0012", "ticket_detail": "TK-0007", "task_detail": "AU-0031", "maintenance_detail": "WA-0004"}
	for page, nr := range want {
		var d any
		switch v := cases[page].(type) {
		case FaultDetailData:
			v.Fault.Number = 12
			d = v
		case TicketDetailData:
			v.Ticket.Number = 7
			d = v
		case TaskDetailData:
			v.Task.Number = 31
			d = v
		case MaintenanceTaskDetailData:
			v.Task.Number = 4
			d = v
		default:
			t.Fatalf("%s: %T", page, cases[page])
		}
		out := workContentRender(t, page, d)
		if !strings.Contains(out, `<span class="rec-nr">`+nr+`</span>`) {
			t.Errorf("%s: Nummer %s fehlt im Kopf", page, nr)
		}
		// ohne Nummer (0) kein leeres Kennzeichen
		if strings.Contains(workContentRender(t, page, cases[page]), `class="rec-nr"`) {
			t.Errorf("%s: Kennzeichen ohne Nummer", page)
		}
	}
}

func TestVorgNrHelpers(t *testing.T) {
	if vorgNr("fault", 5) != "ST-0005" || vorgNr("maintenance_task", 5) != "WA-0005" || vorgNr("setup", 5) != "" || vorgNr("ticket", 0) != "" {
		t.Error("vorgNr")
	}
	if vorgNrOf("task", "AU-0001") != "AU-0001" || vorgNrOf("setup", "RZ-0001") != "" {
		t.Error("vorgNrOf")
	}
	if got := vorgNrTitle("project", 3, "Umbau"); got != "PR-0003 · Umbau" {
		t.Errorf("vorgNrTitle = %q", got)
	}
}
