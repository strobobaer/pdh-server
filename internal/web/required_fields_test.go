package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"pdh/internal/core/addins"
	"pdh/internal/core/costcenters"
	"pdh/internal/core/infrastructure"
	"pdh/internal/core/shifts"
	"pdh/internal/core/storage"
	"pdh/internal/modules/checklists"
	"pdh/internal/modules/faults"
	"pdh/internal/modules/inventory"
	"pdh/internal/modules/it"
	"pdh/internal/modules/maintenance"
	"pdh/internal/modules/projects"
	"pdh/internal/modules/tasks"
	"pdh/internal/modules/tickets"
)

// Eine leere Pflichtangabe oder ein ungültiges Datum wird an jeder Schnittstelle abgelehnt – mit Fehlerstatus, Feld und
// Grund, nie still verworfen. Die Ablehnung kommt vor jedem Zugriff auf die Datenbank (hier gibt es keine).
func TestRequiredFieldsRefusedByAPI(t *testing.T) {
	task, project, part := tasks.NewHandler(nil), projects.NewHandler(nil), inventory.NewHandler(nil)
	infra, cost, store := infrastructure.NewHandler(nil), costcenters.NewHandler(nil), storage.NewHandler(nil)
	addin, shift, maint := addins.NewHandler(nil, nil), shifts.NewHandler(nil), maintenance.NewHandler(nil)
	for _, c := range []struct {
		name  string
		do    http.HandlerFunc
		body  string
		field string
	}{
		{"Aufgabe ändern, leer", task.Update, `{"title":""}`, "title"},
		{"Aufgabe ändern, Leerzeichen", task.Update, `{"title":"  "}`, "title"},
		{"Aufgabe ändern, andere Schreibweise", task.Update, `{"Title":""}`, "title"},
		{"Aufgabe ändern, Beginn", task.Update, `{"start_date":"31.12.2026"}`, "start_date"},
		{"Aufgabe ändern, Termin", task.Update, `{"due_date":"2026-13-01"}`, "due_date"},
		{"Aufgabe anlegen", task.Create, `{"title":" "}`, "title"},
		{"Aufgabe anlegen, Termin", task.Create, `{"title":"x","due_date":"morgen"}`, "due_date"},
		{"Projekt anlegen", project.Create, `{"name":" "}`, "name"},
		{"Projekt ändern", project.Update, `{"name":""}`, "name"},
		{"Projekt ändern, Ende", project.Update, `{"name":"x","end_date":"1.2.2027"}`, "end_date"},
		{"Ticket", tickets.NewHandler(nil).Create, `{"title":" "}`, "title"},
		{"Störung", faults.NewHandler(nil).Create, `{"title":" "}`, "title"},
		{"IT-Gerät", it.NewHandler(nil).Create, `{"name":" "}`, "name"},
		{"IT-Status", it.NewHandler(nil).UpdateStatus, `{"status":"kaputt"}`, "status"},
		{"Teil anlegen", part.Create, `{"part_number":"1","name":" "}`, "name"},
		{"Teil ändern", part.Update, `{"part_number":" ","name":"x"}`, "part_number"},
		{"Feldsatz", part.CreateFieldSet, `{"name":" "}`, "name"},
		{"Feld im Feldsatz", part.CreateFieldInSet, `{"name":""}`, "name"},
		{"Anlage anlegen", infra.Create, `{"name":""}`, "name"},
		{"Anlage ändern", infra.Update, `{"name":" "}`, "name"},
		{"Kostenstelle anlegen", cost.Create, `{"number":"","name":"x"}`, "number"},
		{"Kostenstelle ändern", cost.Update, `{"number":"1","name":" "}`, "name"},
		{"Lagerort anlegen", store.Create, `{"name":" "}`, "name"},
		{"Lagerort darunter", store.CreateChild, `{"name":" "}`, "name"},
		{"Lagerort ändern", store.Update, `{"name":" "}`, "name"},
		{"Zusatz anlegen", addin.Create, `{"name":" "}`, "name"},
		{"Zusatz ändern", addin.Update, `{"name":" "}`, "name"},
		{"Checkliste", checklists.NewHandler(nil).Create, `{"name":" "}`, "name"},
		{"Team anlegen", shift.CreateTeam, `{"name":" "}`, "name"},
		{"Schichtmodell", shift.CreateModel, `{"name":" "}`, "name"},
		{"Schicht", shift.CreateShift, `{"name":" "}`, "name"},
		{"Schichtplan", shift.CreatePlan, `{"name":" "}`, "name"},
		{"Wartungsplan, Termin", maint.CreatePlan, `{"name":"x","next_due_at":"bald"}`, "next_due_at"},
		{"Wartung, Termin", maint.CreateTask, `{"title":"x","due_date":"bald"}`, "due_date"},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(c.body))
			r.Header.Set("Content-Type", "application/json")
			c.do(w, r)
			why, _ := url.PathUnescape(w.Header().Get("X-PDH-Error"))
			if w.Code != http.StatusBadRequest || w.Header().Get("X-PDH-Field") != c.field || why == "" || !strings.Contains(w.Body.String(), why) {
				t.Errorf("%d, Feld %q, Grund %q: %s", w.Code, w.Header().Get("X-PDH-Field"), why, w.Body)
			}
		})
	}
}
