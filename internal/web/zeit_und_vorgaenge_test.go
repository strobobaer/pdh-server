package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"pdh/internal/core/users"
)

// Fenster „Eintrag bearbeiten“ der Zeiterfassung: Anlage-Auswahl (Infra-Picker) für
// Buchungen auf eine Anlage und Kostenstelle für die übrigen, samt Ausgangswerten.
func TestTimeEditDialogHasInfraPicker(t *testing.T) {
	tmpl := loadTestTemplates(t)
	d := TimePageData{
		Entries: []TimeEntryView{
			{ID: "e-plant", Title: "Anlage: Werk › Presse", TargetKind: "plant", InfraID: "11111111-1111-4111-8111-111111111111", InfraName: "Presse"},
			{ID: "e-ticket", Title: "Ticket", InfraID: "", InfraName: ""},
		},
	}
	out := renderPage(t, tmpl, "timetracking", d)
	for _, want := range []string{
		`id="edit-plant-grp"`, `id="edit-plant-id"`, `data-target="edit-plant-id"`,
		`id="edit-cc-grp"`, `id="edit-infra-id"`, `data-target="edit-infra-id"`,
		"teEditInfraOpen(id)", "teEditInfraAppend(fd)", "window.teInfra",
		`"e-plant": {k: "plant", i: "11111111-1111-4111-8111-111111111111", n: "Presse"}`,
		`"e-ticket": {k: "", i: "", n: ""}`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("Zeiterfassung: %q fehlt", want)
		}
	}
	// nur bei Änderung mitschicken, damit Verschieben im Zeitstrahl die Anlage nie anfasst
	if !strings.Contains(out, "t.value !== (t.dataset.initial || '')") {
		t.Error("Anlage wird auch unverändert mitgeschickt")
	}
}

func TestTimeInfraChangeDescription(t *testing.T) {
	c := &timeInfraChange{Kind: "plant", OldID: "a", NewID: "b", OldPath: "Werk › Presse 1", NewPath: "Werk › Presse 2", OldDesc: "Anlage: Werk › Presse 1 – Öl"}
	if got := c.description("Anlage: Werk › Presse 1 – Werkzeug"); got != "Anlage: Werk › Presse 2 – Werkzeug" {
		t.Errorf("Beschreibung: %q", got)
	}
	if got := c.description(""); got != "Anlage: Werk › Presse 2 – Öl" {
		t.Errorf("leere Beschreibung: %q", got)
	}
	if got := c.description("Eigener Text"); got != "Eigener Text" {
		t.Errorf("eigener Text verändert: %q", got)
	}
	other := &timeInfraChange{Kind: "", OldID: "a", NewID: "b", OldPath: "X"}
	if got := other.description("Anlage: X"); got != "Anlage: X" {
		t.Errorf("Vorgang: Beschreibung verändert: %q", got)
	}
}

// Ohne Bearbeiten-Recht in der Abteilung der neuen Anlage und ohne Sicht auf sie
// darf ein Vorgang nicht dorthin verschoben werden.
func TestMayAssignInfraGuard(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/tickets/x/infrastructure-web", nil)
	req = req.WithContext(context.WithValue(req.Context(), "user", &users.User{ID: "u1", Role: "worker"}))
	allowed := map[string]map[string]bool{
		"tickets.edit":        {"edit-ok": true},
		"infrastructure.view": {"edit-ok": true, "view-ok": true},
	}
	h := &Handler{assetGuardHook: func(_ *http.Request, perm, infra string) bool { return allowed[perm][infra] }}
	if !h.mayAssignInfra(req, "ticket", "rec", "edit-ok") {
		t.Error("Anlage mit Bearbeiten-Recht abgelehnt")
	}
	// ohne Recht am Vorgang (Beteiligter): Anlagen, die man sehen darf
	if !h.mayAssignInfra(req, "ticket", "rec", "view-ok") {
		t.Error("Beteiligter: sichtbare Anlage abgelehnt")
	}
	if h.mayAssignInfra(req, "ticket", "rec", "fremd") {
		t.Error("fremde Anlage erlaubt")
	}
	if h.mayAssignInfra(req, "unbekannt", "rec", "edit-ok") {
		t.Error("unbekannter Datensatztyp erlaubt")
	}
}
