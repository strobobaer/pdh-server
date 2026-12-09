//go:build integration

// „Neu“ auf Kacheln (feed_seen.go) und Gäste (feed_guest.go) gegen die Labor-Datenbank.
package web

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
)

func TestFeedUnseenMarkers(t *testing.T) {
	e := newWFEnv(t)
	u := e.roleUser("wfseen", e.deptA)
	e.warm()
	foreign := e.ticket("Seen fremd", "open", "")
	own := e.ticket("Seen eigen", "open", "")
	e.exec(`UPDATE tickets SET created_by = $2::uuid WHERE id = $1::uuid`, own, u.ID)
	k := workKinds["ticket"]
	ids := []string{foreign, own}

	m, err := e.h.feedUnseen(e.ctx, u.ID, k, ids)
	e.must(err)
	if !m["ticket:"+foreign] || m["ticket:"+own] {
		t.Fatalf("fremder neu, eigener nicht: %v", m)
	}
	// Nach dem Öffnen nicht mehr neu.
	e.h.markSeen(e.ctx, u.ID, k.Module, foreign)
	m, err = e.h.feedUnseen(e.ctx, u.ID, k, ids)
	e.must(err)
	if len(m) != 0 {
		t.Fatalf("nach dem Öffnen: %v", m)
	}
	// Eine fremde Meldung danach macht ihn wieder neu, eine eigene nicht.
	e.exec(`INSERT INTO ticket_comments (ticket_id, user_id, text) VALUES ($1::uuid, $2::uuid, 'fremd')`, foreign, e.other)
	e.exec(`INSERT INTO ticket_comments (ticket_id, user_id, text) VALUES ($1::uuid, $2::uuid, 'eigen')`, own, u.ID)
	m, err = e.h.feedUnseen(e.ctx, u.ID, k, ids)
	e.must(err)
	if !m["ticket:"+foreign] || m["ticket:"+own] {
		t.Fatalf("neue fremde Meldung: %v", m)
	}
	// Gerätekonto: jünger als 30 Minuten gilt als neu, ohne Speicher.
	m, err = e.h.feedUnseen(e.ctx, "", k, ids)
	e.must(err)
	if !m["ticket:"+foreign] {
		t.Fatalf("Gerät: %v", m)
	}
	e.exec(`UPDATE tickets SET created_at = now() - interval '2 hours' WHERE id = ANY($1::uuid[])`, ids)
	e.exec(`UPDATE ticket_comments SET created_at = now() - interval '2 hours' WHERE ticket_id = ANY($1::uuid[])`, ids)
	m, err = e.h.feedUnseen(e.ctx, "", k, ids)
	e.must(err)
	if len(m) != 0 {
		t.Fatalf("Gerät, alt: %v", m)
	}
}

func TestFeedGuestNotVisible404(t *testing.T) {
	e := newWFEnv(t)
	e.h.tmpl = loadTestTemplates(t)
	e.warm()
	id := e.ticket("Gast unsichtbar", "closed", "")
	r := chi.NewRouter()
	r.Get("/global/feed/{kind}/{id}", e.h.GlobalFeed)
	r.Post("/global/feed/{kind}/{id}", e.h.GlobalFeedAdd)
	for _, m := range []string{"GET", "POST"} {
		req := httptest.NewRequest(m, "/global/feed/ticket/"+id, nil)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s: %d", m, rec.Code)
		}
	}
}
