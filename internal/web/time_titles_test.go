package web

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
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
