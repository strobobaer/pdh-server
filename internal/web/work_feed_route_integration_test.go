//go:build integration

package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

// Route /work/{art}/{id}/feed: sichtbarer Vorgang 200 mit Fragment, fremde Abteilung,
// ungültige Kennung, Rüstzeit und unbekannter Abschnitt 404 ohne Inhalt.
func TestWorkFeedRoute(t *testing.T) {
	e := newWFEnv(t)
	e.h.tmpl = loadTestTemplates(t)
	u := e.roleUser("wffeedr", e.deptA)
	e.warm()
	inA := e.ticket("Feed Route A", "open", e.other)
	inB := e.ticket("Feed Route B", "open", e.other)
	e.exec(`UPDATE tickets SET infrastructure_id = $2::uuid, description = 'Beschreibung A' WHERE id = $1::uuid`, inA, e.infraA)
	e.exec(`UPDATE tickets SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, inB, e.infraB)
	e.exec(`INSERT INTO ticket_comments (ticket_id, user_id, text) VALUES ($1::uuid, $2::uuid, '<script>x</script>')`, inA, e.other)

	r := chi.NewRouter()
	r.Get("/work/{kind}/{id}/feed", e.h.WorkFeed)
	get := func(path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, withUser(httptest.NewRequest("GET", path, nil), u))
		return rec
	}
	if rec := get("/work/ticket/" + inB + "/feed"); rec.Code != http.StatusNotFound || strings.Contains(rec.Body.String(), "Feed Route B") {
		t.Errorf("fremde Abteilung: %d %s", rec.Code, rec.Body.String())
	}
	rec := get("/work/ticket/" + inA + "/feed")
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("eigener Vorgang: %d %v", rec.Code, rec.Header())
	}
	out := rec.Body.String()
	for _, want := range []string{`data-wa-feed-for="` + inA + `"`, "Beschreibung A", `data-sec="comments"`, "&lt;script&gt;"} {
		if !strings.Contains(out, want) {
			t.Errorf("ohne %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "<script>x") {
		t.Error("Kommentar nicht escaped")
	}
	if sec := get("/work/ticket/" + inA + "/feed?sec=comments&n=20"); sec.Code != http.StatusOK || strings.Contains(sec.Body.String(), "wa-feed-head") || !strings.Contains(sec.Body.String(), `data-sec="comments"`) {
		t.Errorf("Einzelabschnitt: %d %s", sec.Code, sec.Body.String())
	}
	for _, p := range []string{"/work/ticket/kein-uuid/feed", "/work/nix/" + inA + "/feed", "/work/setup/" + inA + "/feed", "/work/ticket/" + inA + "/feed?sec=boese"} {
		if rec := get(p); rec.Code != http.StatusNotFound {
			t.Errorf("%s: %d", p, rec.Code)
		}
	}
}