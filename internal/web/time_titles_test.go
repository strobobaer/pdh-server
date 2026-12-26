package web

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"pdh/internal/modules/timetracking"
)

// Bekannte Vorgangsart ohne gültige Kennung: nicht prüfbar, also verborgen.
func TestHiddenTimeRefsInvalidID(t *testing.T) {
	h := &Handler{db: &pgxpool.Pool{}} // bei ungültiger Kennung wird nichts abgefragt
	r := httptest.NewRequest(http.MethodGet, "/time", nil)
	refs := []timeRecRef{{"fault", ""}, {"ticket", "kaputt"}, {"project", ""}, {"maintenance", "1"}}
	got := h.hiddenTimeRefs(r, append(refs, timeRecRef{"production", ""}))
	for _, x := range refs {
		if !got[x] {
			t.Errorf("%s %q: nicht verborgen", x.kind, x.id)
		}
	}
	if got[timeRecRef{"production", ""}] {
		t.Error("Zeit ohne Vorgang darf nicht verborgen werden")
	}
}

// Ein leeres Element in der Liste darf die Maskierung nicht abbrechen.
func TestMaskTimeEntriesNil(t *testing.T) {
	h := &Handler{}
	r := httptest.NewRequest(http.MethodGet, "/api/v1/time", nil)
	h.apiTimeMask(r, []*timetracking.TimeEntry{nil, {Pending: true}})
	h.maskTimeEntries(r, []*timetracking.TimeEntry{nil})
}
