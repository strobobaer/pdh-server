//go:build integration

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

// Schlussprüfung 0.82.139, Runde 1: Gäste und Störungen, Tafel-Bindung, Begrenzung, Herkunft der
// Anfrage, Warteliste des Abgleichs, Gast-Benutzer.

func guestFault(e *wfEnv, name, status string) string {
	e.t.Helper()
	title := name + " " + e.sfx
	id := e.id(`INSERT INTO faults (title, description, status, created_by) VALUES ($1, 'Beschreibung', $2::fault_status, $3::uuid) RETURNING id::text`,
		title, status, e.other)
	e.t.Cleanup(func() { _, _ = e.pool.Exec(e.ctx, `DELETE FROM faults WHERE id = $1::uuid`, id) })
	return id
}

func guestGet(h http.Handler, path string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", path, nil)
	req.RemoteAddr = "10.10.20.5:4000" // Firmennetz: Gäste sehen die Tafel nur dort (Sicherheitspaket 2)
	h.ServeHTTP(rec, req)
	return rec
}

func guestPostTo(h http.Handler, path string, hdr map[string]string, text string) *httptest.ResponseRecorder {
	form := url.Values{"art": {"comment"}, "text": {text}}
	req := httptest.NewRequest("POST", path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("HX-Request", "true")
	req.RemoteAddr = "10.10.20.5:4000" // Firmennetz (Sicherheitspaket 2), unten überschreibbar
	for k, v := range hdr {
		if k == "RemoteAddr" {
			req.RemoteAddr = v
			continue
		}
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// Kritisch: Gäste sehen und beschreiben auch Störungen (Status des Enums fault_status).
func TestFeedGuestFaultOpenStatuses(t *testing.T) {
	e := newWFEnv(t)
	e.h.tmpl = loadTestTemplates(t)
	e.warm()
	resetGuestLimits(t, 100, 1000)
	h := guestRouter(e)
	for _, st := range []string{"detected", "analyzing", "in_progress", "pending"} {
		id := guestFault(e, "Gast Störung "+st, st)
		if rec := guestGet(h, "/global/feed/fault/"+id); rec.Code != 200 {
			t.Errorf("%s: Lesen %d", st, rec.Code)
		}
		rec := guestPostTo(h, "/global/feed/fault/"+id, nil, "Hinweis "+st)
		if rec.Code != 200 || e.count(`SELECT COUNT(*) FROM fault_comments WHERE fault_id = $1::uuid AND origin = 'guest_link'`, id) != 1 {
			t.Errorf("%s: Schreiben %d", st, rec.Code)
		}
		if rec := guestGet(h, "/global/unseen?r=fault:"+id); !strings.Contains(rec.Body.String(), "fault:"+id) {
			t.Errorf("%s: neu: %s", st, rec.Body.String())
		}
	}
	closed := guestFault(e, "Gast Störung zu", "closed")
	if rec := guestGet(h, "/global/feed/fault/"+closed); rec.Code != 404 {
		t.Errorf("geschlossen: %d", rec.Code)
	}
}

// Gast ist an die Tafel seines Links gebunden: unbekannt oder abgeschaltet ist 404, kein Rückfall.
func TestFeedGuestBoardBinding(t *testing.T) {
	e := newWFEnv(t)
	e.h.tmpl = loadTestTemplates(t)
	e.warm()
	resetGuestLimits(t, 100, 1000)
	id := e.ticket("Gast Tafel", "open", "")
	slug := "off" + strings.ToLower(e.sfx)
	if len(slug) > 50 {
		slug = slug[:50]
	}
	e.exec(`INSERT INTO leitstaende (slug, name, active) VALUES ($1, 'Aus', false)`, slug)
	t.Cleanup(func() { e.exec(`DELETE FROM leitstaende WHERE slug = $1`, slug) })
	h := guestRouter(e)
	for _, b := range []string{"gibt-es-nicht", slug} {
		if rec := guestGet(h, "/global/feed/ticket/"+id+"?b="+b); rec.Code != 404 {
			t.Errorf("Lesen b=%s: %d", b, rec.Code)
		}
		if rec := guestPostTo(h, "/global/feed/ticket/"+id+"?b="+b, nil, "x"); rec.Code != 404 {
			t.Errorf("Schreiben b=%s: %d", b, rec.Code)
		}
		if rec := guestGet(h, "/global/unseen?b="+b+"&r=ticket:"+id); strings.Contains(rec.Body.String(), id) {
			t.Errorf("neu b=%s: %s", b, rec.Body.String())
		}
	}
	if n := e.count(`SELECT COUNT(*) FROM ticket_comments WHERE ticket_id = $1::uuid`, id); n != 0 {
		t.Errorf("gespeichert: %d", n)
	}
}

// Lesegrenze je Adresse; abgelehnte Schreibanfragen belasten das gemeinsame Fenster nicht.
func TestFeedGuestReadLimitAndOrder(t *testing.T) {
	e := newWFEnv(t)
	e.h.tmpl = loadTestTemplates(t)
	e.warm()
	resetGuestLimits(t, 1, 3)
	feedGuestRead = newFeedLimiter(3, time.Minute)
	id := e.ticket("Gast Lesegrenze", "open", "")
	h := guestRouter(e)
	codes := []int{}
	for i := 0; i < 5; i++ {
		codes = append(codes, guestGet(h, "/global/feed/ticket/"+id).Code)
	}
	if codes[2] != 200 || codes[3] != 429 || codes[4] != 429 {
		t.Errorf("Lesen: %v", codes)
	}
	if rec := guestGet(h, "/global/unseen?r=ticket:"+id); rec.Code != 429 {
		t.Errorf("unseen: %d", rec.Code)
	}
	// Schreiben: die zweite Meldung derselben Adresse wird je Adresse abgelehnt und zählt nicht global
	guestPostTo(h, "/global/feed/ticket/"+id, nil, "eins")
	for i := 0; i < 5; i++ {
		guestPostTo(h, "/global/feed/ticket/"+id, nil, "mehr")
	}
	if rec := guestPostTo(h, "/global/feed/ticket/"+id, map[string]string{"RemoteAddr": "198.51.100.7:4000"}, "andere Adresse"); rec.Code != 200 {
		t.Errorf("abgelehnte Anfragen haben das gemeinsame Fenster belastet: %d", rec.Code)
	}
}

// Öffentliche Schreibroute: fremde Seite wird vor dem Speichern abgewiesen (echte Kette mit Mount).
func TestFeedGuestCSRF(t *testing.T) {
	e := newWFEnv(t)
	e.h.tmpl = loadTestTemplates(t)
	e.warm()
	resetGuestLimits(t, 100, 1000)
	id := e.ticket("Gast CSRF", "open", "")
	r := chi.NewRouter()
	r.Mount("/global", e.h.GlobalDashboardRoutes())
	path := "/global/feed/ticket/" + id + "?b=" + guestBoardSlug(e, "gc")
	for name, hdr := range map[string]map[string]string{
		"fremde Herkunft":  {"Origin": "https://boese.example", "Host": "pdh.example"},
		"Sec-Fetch-Site":   {"Sec-Fetch-Site": "cross-site"},
		"fremde Herkunft2": {"Origin": "https://boese.example"},
		"nur Referer":      {"Referer": "https://boese.example/seite"}, // ohne Origin und ohne Sec-Fetch-Site
	} {
		rec := guestPostTo(r, path, hdr, "geschrieben "+name)
		if rec.Code == 200 {
			t.Errorf("%s: angenommen", name)
		}
	}
	if n := e.count(`SELECT COUNT(*) FROM ticket_comments WHERE ticket_id = $1::uuid`, id); n != 0 {
		t.Errorf("fremde Anfrage gespeichert: %d", n)
	}
	if rec := guestPostTo(r, path, map[string]string{"Sec-Fetch-Site": "same-origin"}, "echt"); rec.Code != 200 {
		t.Errorf("eigene Seite: %d %s", rec.Code, rec.Body.String())
	}
}

// Meldungen von Gästen gelangen nie in die Warteliste des Abgleichs; Gast-Benutzer ist gesperrt.
func TestFeedGuestNoSyncOutboxAndUser(t *testing.T) {
	e := newWFEnv(t)
	for _, tr := range []struct{ tb, name string }{
		{"ticket_comments", "trg_pdh_sync_ticket_comments"}, {"fault_comments", "trg_pdh_sync_fault_comments"},
		{"ticket_actions", "trg_pdh_syncback"}, {"fault_actions", "trg_pdh_syncback"},
	} {
		var def string
		e.must(e.pool.QueryRow(e.ctx, `SELECT pg_get_triggerdef(t.oid) FROM pg_trigger t JOIN pg_class c ON c.oid = t.tgrelid WHERE c.relname = $1 AND t.tgname = $2 LIMIT 1`, tr.tb, tr.name).Scan(&def))
		if !strings.Contains(def, "guest_link") {
			t.Errorf("%s.%s ohne Ausnahme für Gäste: %s", tr.tb, tr.name, def)
		}
	}
	var active, bot bool
	var hash string
	e.must(e.pool.QueryRow(e.ctx, `SELECT active, is_bot, password_hash FROM users WHERE id = $1::uuid`, pdhGuestUserID).Scan(&active, &bot, &hash))
	if active || !bot || hash != "!" {
		t.Errorf("Gast-Benutzer: active=%v bot=%v hash=%q", active, bot, hash)
	}
}

// Tabellenzeilen: Anfang mit Formelzeichen wird in der CSV entschärft (writeListCSV).
func TestListCSVCellGuards(t *testing.T) {
	for _, in := range []string{"=1+1", "+x", "-x", "@x", "\tx", "\rx", "\nx", "\x01=1", " =1+1", " @x"} {
		if got := listCSVCell(in); !strings.HasPrefix(got, "'") {
			t.Errorf("%q -> %q", in, got)
		}
	}
}
