//go:build integration

// „Neu“ auf Kacheln (feed_seen.go) und Gäste (feed_guest.go) gegen die Labor-Datenbank.
package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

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

// guestBoardSlug legt eine aktive Tafel ohne Abteilung an (zeigt alles Offene) und liefert ihre Kennung.
func guestBoardSlug(e *wfEnv, prefix string) string {
	e.t.Helper()
	slug := strings.ToLower(prefix + e.sfx)
	if len(slug) > 50 {
		slug = slug[:50]
	}
	e.exec(`INSERT INTO leitstaende (slug, name, active) VALUES ($1, $1, true)`, slug)
	e.t.Cleanup(func() { e.exec(`DELETE FROM leitstaende WHERE slug = $1`, slug) })
	return slug
}

// guestRouter: wie die echte Kette (Schreibtor, Einmal-Kennung); ohne eigenes ?b= gilt eine
// eigens angelegte Tafel – die Gast-Wege verlangen ?b= immer.
func guestRouter(e *wfEnv) http.Handler {
	slug := guestBoardSlug(e, "gt")
	r := chi.NewRouter()
	r.Get("/global/feed/{kind}/{id}", e.h.GlobalFeed)
	r.With(e.h.guestWriteGate, e.h.RequestOnceMiddleware).Post("/global/feed/{kind}/{id}", e.h.GlobalFeedAdd)
	r.Get("/global/unseen", e.h.GlobalUnseen)
	return withDefaultBoard(r, slug)
}

func withDefaultBoard(next http.Handler, slug string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		q := req.URL.Query()
		if q.Get("b") == "" {
			q.Set("b", slug)
			req.URL.RawQuery = q.Encode()
		}
		next.ServeHTTP(w, req)
	})
}

func guestPost(h http.Handler, id, art, text string) *httptest.ResponseRecorder {
	form := url.Values{"art": {art}, "text": {text}}
	req := httptest.NewRequest("POST", "/global/feed/ticket/"+id, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("HX-Request", "true")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// resetGuestLimits setzt die Grenzen zurück und stellt sie nach dem Test wieder her.
func resetGuestLimits(t *testing.T, minute, hourly int) {
	om, oh, or := feedGuestMinute, feedGuestHourly, feedGuestRead
	feedGuestMinute, feedGuestHourly, feedGuestRead = newFeedLimiter(minute, time.Minute), newFeedLimiter(hourly, time.Hour), newFeedLimiter(1000, time.Minute)
	t.Cleanup(func() { feedGuestMinute, feedGuestHourly, feedGuestRead = om, oh, or })
}

func TestFeedGuestWritesAsGuest(t *testing.T) {
	e := newWFEnv(t)
	e.h.tmpl = loadTestTemplates(t)
	e.warm()
	resetGuestLimits(t, 100, 1000)
	id := e.ticket("Gast schreibt", "open", e.other) // zugewiesen: der Autor bleibt trotzdem "Gast"
	h := guestRouter(e)

	rec := guestPost(h, id, "comment", "Pumpe läuft wieder")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Pumpe läuft wieder") {
		t.Fatalf("Kommentar: %d %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, "über Link, ohne Anmeldung") || !strings.Contains(body, "Gast") {
		t.Errorf("Kennzeichen oder Autor fehlt: %s", body)
	}
	if n := e.count(`SELECT COUNT(*) FROM ticket_comments WHERE ticket_id = $1::uuid AND origin = 'guest_link' AND text = 'Pumpe läuft wieder'`, id); n != 1 {
		t.Errorf("Herkunft guest_link: %d", n)
	}
	if n := e.count(`SELECT COUNT(*) FROM ticket_comments WHERE ticket_id = $1::uuid AND user_id = $2::uuid`, id, e.other); n != 0 {
		t.Errorf("nie die zugewiesene Person als Autor: %d", n)
	}
	rec = guestPost(h, id, "action", "Filter getauscht")
	if rec.Code != 200 || e.count(`SELECT COUNT(*) FROM ticket_actions WHERE ticket_id = $1::uuid AND origin = 'guest_link'`, id) != 1 {
		t.Fatalf("Maßnahme: %d", rec.Code)
	}
	// Herkunft entsteht mit der Zeile selbst (ein Schritt): jede Zeile des Gast-Benutzers
	// hat die Herkunft, und jede Gast-Zeile gehört dem Gast-Benutzer, nie dem System.
	for tb, col := range map[string]string{"ticket_comments": "user_id", "ticket_actions": "created_by"} {
		if n := e.count(`SELECT COUNT(*) FROM `+tb+` WHERE ticket_id = $1::uuid AND `+col+` = $2::uuid AND COALESCE(origin,'') <> 'guest_link'`, id, pdhGuestUserID); n != 0 {
			t.Errorf("%s: Gast-Zeile ohne Herkunft: %d", tb, n)
		}
		if n := e.count(`SELECT COUNT(*) FROM `+tb+` WHERE ticket_id = $1::uuid AND origin = 'guest_link' AND `+col+` <> $2::uuid`, id, pdhGuestUserID); n != 0 {
			t.Errorf("%s: Herkunft Gast, aber anderer Benutzer: %d", tb, n)
		}
		if n := e.count(`SELECT COUNT(*) FROM `+tb+` WHERE ticket_id = $1::uuid AND `+col+` = $2::uuid`, id, pdhGuestUserID); n != 1 {
			t.Errorf("%s: Zeile des Gast-Benutzers: %d", tb, n)
		}
	}
	// neu für Gäste (jünger als 30 Minuten)
	req := httptest.NewRequest("GET", "/global/unseen?r=ticket:"+id, nil)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if !strings.Contains(rr.Body.String(), "ticket:"+id) {
		t.Errorf("neu: %s", rr.Body.String())
	}
	// Ursache und Lösung nie ohne Anmeldung
	for _, art := range []string{"cause", "resolution"} {
		if rec := guestPost(h, id, art, "Ursache"); !strings.Contains(rec.Body.String(), "nur mit Anmeldung") {
			t.Errorf("%s: %d", art, rec.Code)
		}
	}
	if n := e.count(`SELECT COUNT(*) FROM tickets WHERE id = $1::uuid AND COALESCE(root_cause,'') <> ''`, id); n != 0 {
		t.Errorf("Ursache geschrieben")
	}
}

func TestFeedGuestSwitchOffAndLimits(t *testing.T) {
	e := newWFEnv(t)
	e.h.tmpl = loadTestTemplates(t)
	e.warm()
	id := e.ticket("Gast Grenze", "open", "")
	h := guestRouter(e)

	// 10 je Minute und Absender
	resetGuestLimits(t, 10, 1000)
	for i := 0; i < 10; i++ {
		if rec := guestPost(h, id, "comment", "m"+string(rune('a'+i))); rec.Code != 200 {
			t.Fatalf("%d: %d", i, rec.Code)
		}
	}
	if rec := guestPost(h, id, "comment", "zu viel"); !strings.Contains(rec.Body.String(), "Zu viele") && rec.Code != 429 {
		t.Errorf("11. Meldung: %d", rec.Code)
	}
	if n := e.count(`SELECT COUNT(*) FROM ticket_comments WHERE ticket_id = $1::uuid AND text = 'zu viel'`, id); n != 0 {
		t.Errorf("11. Meldung gespeichert")
	}
	// 200 je Stunde für alle Gäste zusammen (hier 2)
	resetGuestLimits(t, 100, 2)
	guestPost(h, id, "comment", "h1")
	guestPost(h, id, "comment", "h2")
	guestPost(h, id, "comment", "h3")
	if n := e.count(`SELECT COUNT(*) FROM ticket_comments WHERE ticket_id = $1::uuid AND text = 'h3'`, id); n != 0 {
		t.Errorf("stündliche Grenze greift nicht")
	}
	// Schalter aus
	resetGuestLimits(t, 100, 1000)
	e.exec(`INSERT INTO app_settings (key, value) VALUES ($1, '0') ON CONFLICT (key) DO UPDATE SET value = '0'`, keyDefaultGuestFeed)
	t.Cleanup(func() { e.exec(`DELETE FROM app_settings WHERE key = $1`, keyDefaultGuestFeed) })
	if rec := guestPost(h, id, "comment", "bei Schalter aus"); e.count(`SELECT COUNT(*) FROM ticket_comments WHERE ticket_id = $1::uuid AND text = 'bei Schalter aus'`, id) != 0 {
		t.Errorf("Schalter aus: %d", rec.Code)
	}
}

func TestFeedDeviceAuthorAndLimit(t *testing.T) {
	e := newWFEnv(t)
	e.h.tmpl = loadTestTemplates(t)
	u := e.roleUser("wfdev", e.deptA)
	e.grant(u.ID, "tickets.edit", e.deptA, true)
	u.IsSystemUser = true
	e.warm()
	id := e.ticket("Gerät schreibt", "open", e.other)
	e.exec(`UPDATE tickets SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, id, e.infraA)
	h := feedRouter(e)
	old := feedDeviceLimit
	feedDeviceLimit = newFeedLimiter(2, time.Minute)
	t.Cleanup(func() { feedDeviceLimit = old })

	hdr := map[string]string{"HX-Request": "true"}
	rec := feedPost(h, u, "ticket", id, feedForm("comment", "vom Gerät"), hdr)
	if rec.Code != 200 {
		t.Fatalf("Kommentar: %d %s", rec.Code, rec.Body.String())
	}
	if n := e.count(`SELECT COUNT(*) FROM ticket_comments WHERE ticket_id = $1::uuid AND user_id = $2::uuid AND text LIKE 'vom Gerät (am Gerät %'`, id, u.ID); n != 1 {
		t.Errorf("Autor = das Gerät, nicht die zugewiesene Person, mit Zusatz: %d", n)
	}
	for _, art := range []string{"cause", "resolution"} {
		if rec := feedPost(h, u, "ticket", id, feedForm(art, "x"), hdr); !strings.Contains(rec.Body.String(), "nur mit Anmeldung") {
			t.Errorf("%s: %d %s", art, rec.Code, rec.Body.String())
		}
	}
	feedPost(h, u, "ticket", id, feedForm("comment", "zwei"), hdr)
	rec = feedPost(h, u, "ticket", id, feedForm("comment", "drei"), hdr)
	if e.count(`SELECT COUNT(*) FROM ticket_comments WHERE ticket_id = $1::uuid AND text LIKE 'drei%'`, id) != 0 || !strings.Contains(rec.Body.String(), "Zu viele") {
		t.Errorf("Gerät 429: %d %s", rec.Code, rec.Body.String())
	}
}