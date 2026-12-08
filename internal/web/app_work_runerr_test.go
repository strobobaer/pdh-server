package web

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"pdh/internal/modules/maintenance"
)

// Wird ein Wartungsauftrag zwischen der Prüfung der App und dem Speichern archiviert, antwortet die App-
// Schnittstelle wie die übrigen Wege mit 423 (nicht 409 – das hieße „Konflikt, neu laden“).
func TestAppWorkRunErrArchived(t *testing.T) {
	w := httptest.NewRecorder()
	(&Handler{}).appWorkRunErr(w, fmt.Errorf("speichern: %w", maintenance.ErrTaskArchived), "maintenance", "x")
	if w.Code != http.StatusLocked || !strings.Contains(w.Body.String(), `"app_archived"`) || !strings.Contains(w.Body.String(), "Archiv") {
		t.Fatalf("archiviert: %d %s", w.Code, w.Body.String())
	}
}
