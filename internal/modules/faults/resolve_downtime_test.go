package faults

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

// Ohne verdrahteten Haken wird eine Stillstandszeit abgelehnt (400) statt stillschweigend verworfen,
// und zwar vor jedem Schreiben (der Dienst ist hier nil und wird nicht erreicht).
func TestResolveDowntimeWithoutHookRejected(t *testing.T) {
	h := &Handler{}
	r := chi.NewRouter()
	r.Post("/{id}/resolve", h.Resolve)
	req := httptest.NewRequest(http.MethodPost, "/x/resolve", strings.NewReader(`{"resolution":"ok","downtime_minutes":30}`))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Errorf("%d %s", w.Code, w.Body.String())
	}
}

// Eine Ablehnung der Prüfung wird mit ihrem Code und ihrer Meldung weitergegeben.
func TestResolveDowntimeCheckRefusal(t *testing.T) {
	h := &Handler{Downtime: DowntimeHook{
		Check: func(*http.Request, string, int, string) (any, int, string) {
			return nil, http.StatusForbidden, "Keine Berechtigung, eine Stillstandszeit zu erfassen."
		},
		Create: func(_ context.Context, _ *http.Request, _ any, _, _ string) (bool, string) { return false, "" },
	}}
	r := chi.NewRouter()
	r.Post("/{id}/resolve", h.Resolve)
	req := httptest.NewRequest(http.MethodPost, "/x/resolve", strings.NewReader(`{"downtime_minutes":30}`))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "Keine Berechtigung") {
		t.Errorf("%d %s", w.Code, w.Body.String())
	}
}
