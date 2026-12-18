package web

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// Ohne „Formulare drucken“ (hier: ohne Datenbank/Anmeldung) antworten alle vier Scheine mit 403.
func TestFormHandlersRefuseWithoutRight(t *testing.T) {
	h := &Handler{}
	for name, fn := range map[string]http.HandlerFunc{
		"bm": h.FormBMIssueWeb, "messmittel": h.FormGaugeIssueWeb, "arbeit": h.FormWorkOrderWeb, "pruef": h.FormInspectionWeb,
	} {
		w := httptest.NewRecorder()
		fn(w, httptest.NewRequest(http.MethodGet, "/forms/x", nil))
		if w.Code != http.StatusForbidden {
			t.Errorf("%s: Status %d statt 403", name, w.Code)
		}
	}
}