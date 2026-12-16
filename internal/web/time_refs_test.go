package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"pdh/internal/core/users"
)

func TestTimeRefLabelTask(t *testing.T) {
	if got := timeRefLabel("task"); got != "Aufgabe" {
		t.Errorf("task: %q", got)
	}
	if got := timeRefLabel("ticket"); got != "Ticket" {
		t.Errorf("ticket: %q", got)
	}
}

func TestTimeRefsQueryTooLong(t *testing.T) {
	h := &Handler{}
	req := httptest.NewRequest("GET", "/time/refs?q="+strings.Repeat("a", 81), nil)
	req = withUserCtx(req, &users.User{ID: "u1"})
	rec := httptest.NewRecorder()
	h.TimeRefsWeb(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("81 Zeichen: %d %s", rec.Code, rec.Body.String())
	}
	if _, ok := timeRefsQuery(strings.Repeat("ä", 80)); !ok {
		t.Error("80 Zeichen abgelehnt")
	}
}
