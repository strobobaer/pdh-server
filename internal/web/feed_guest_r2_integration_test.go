//go:build integration

package web

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
)

// Schlussprüfung 0.82.139, Runde 2 gegen die Labor-Datenbank.

func guestPostArt(h http.Handler, path, art, text string) *httptest.ResponseRecorder {
	form := url.Values{"art": {art}, "text": {text}}
	req := httptest.NewRequest("POST", path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("HX-Request", "true")
	req.RemoteAddr = "10.10.20.5:4000" // Firmennetz (Sicherheitspaket 2)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// ?b= ist Pflicht: ohne Tafel kein Rückfall auf Cookie oder Standard – Lesen, Schreiben und Neu-Abfrage 404.
func TestGuestBoardRequired(t *testing.T) {
	e := newWFEnv(t)
	e.h.tmpl = loadTestTemplates(t)
	e.warm()
	resetGuestLimits(t, 100, 1000)
	id := e.ticket("Gast ohne Tafel", "open", "")
	r := chi.NewRouter()
	r.Mount("/global", e.h.GlobalDashboardRoutes())
	if rec := guestGet(r, "/global/feed/ticket/"+id); rec.Code != 404 {
		t.Errorf("Lesen ohne ?b=: %d", rec.Code)
	}
	if rec := guestPostTo(r, "/global/feed/ticket/"+id, nil, "x"); rec.Code != 404 {
		t.Errorf("Schreiben ohne ?b=: %d", rec.Code)
	}
	if rec := guestGet(r, "/global/unseen?r=ticket:"+id); strings.Contains(rec.Body.String(), id) {
		t.Errorf("neu ohne ?b=: %s", rec.Body.String())
	}
	if n := e.count(`SELECT COUNT(*) FROM ticket_comments WHERE ticket_id = $1::uuid`, id); n != 0 {
		t.Errorf("gespeichert: %d", n)
	}
	slug := guestBoardSlug(e, "gm")
	if rec := guestPostTo(r, "/global/feed/ticket/"+id+"?b="+slug, nil, "mit Tafel"); rec.Code != 200 {
		t.Errorf("mit ?b=: %d %s", rec.Code, rec.Body.String())
	}
}

// Zwei aktive Tafeln verschiedener Abteilungen: ein Gast sieht und beschreibt auf Tafel A nur, was A zeigt.
func TestGuestTwoBoardsSeparated(t *testing.T) {
	e := newWFEnv(t)
	e.h.tmpl = loadTestTemplates(t)
	e.warm()
	resetGuestLimits(t, 100, 1000)
	slugA, slugB := strings.ToLower("ga"+e.sfx), strings.ToLower("gb"+e.sfx)
	e.exec(`INSERT INTO leitstaende (slug, name, department_id, active) VALUES ($1, $1, $2::uuid, true)`, slugA, e.deptA)
	e.exec(`INSERT INTO leitstaende (slug, name, department_id, active) VALUES ($1, $1, $2::uuid, true)`, slugB, e.deptB)
	t.Cleanup(func() { e.exec(`DELETE FROM leitstaende WHERE slug = ANY($1)`, []string{slugA, slugB}) })
	inA := e.ticket("Gast Tafel A", "open", "")
	inB := e.ticket("Gast Tafel B", "open", "")
	e.exec(`UPDATE tickets SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, inA, e.infraA)
	e.exec(`UPDATE tickets SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, inB, e.infraB)
	h := guestRouter(e)
	for _, c := range []struct {
		slug, id string
		want     int
	}{{slugA, inA, 200}, {slugA, inB, 404}, {slugB, inB, 200}, {slugB, inA, 404}} {
		if rec := guestGet(h, "/global/feed/ticket/"+c.id+"?b="+c.slug); rec.Code != c.want {
			t.Errorf("Lesen %s auf %s: %d, erwartet %d", c.id, c.slug, rec.Code, c.want)
		}
		rec := guestPostTo(h, "/global/feed/ticket/"+c.id+"?b="+c.slug, nil, "Hinweis")
		if rec.Code != c.want {
			t.Errorf("Schreiben %s auf %s: %d, erwartet %d", c.id, c.slug, rec.Code, c.want)
		}
	}
	if n := e.count(`SELECT COUNT(*) FROM ticket_comments WHERE ticket_id = $1::uuid`, inB); n != 1 {
		t.Errorf("Kommentare an B: %d (erwartet 1, nur über Tafel B)", n)
	}
	rec := guestGet(h, "/global/unseen?b="+slugA+"&r=ticket:"+inA+"&r=ticket:"+inB)
	if strings.Contains(rec.Body.String(), inB) {
		t.Errorf("neu auf Tafel A nennt Vorgang von B: %s", rec.Body.String())
	}
}

// Gäste sehen Namen nur als „Vorname + Initiale“; angemeldete Benutzer sehen sie ganz (anderer Weg).
func TestGuestSeesShortNames(t *testing.T) {
	e := newWFEnv(t)
	e.h.tmpl = loadTestTemplates(t)
	e.warm()
	resetGuestLimits(t, 100, 1000)
	e.exec(`UPDATE users SET first_name = 'Anna', last_name = 'Müllerstein' WHERE id = $1::uuid`, e.other)
	id := e.ticket("Gast Namen", "open", e.other)
	e.exec(`INSERT INTO ticket_comments (ticket_id, user_id, text) VALUES ($1::uuid, $2::uuid, 'Kommentar von Anna')`, id, e.other)
	e.exec(`INSERT INTO ticket_actions (ticket_id, created_by, description) VALUES ($1::uuid, $2::uuid, 'Maßnahme von Anna')`, id, e.other)
	h := guestRouter(e)
	rec := guestGet(h, "/global/feed/ticket/"+id)
	body := rec.Body.String()
	if rec.Code != 200 || strings.Contains(body, "Müllerstein") || !strings.Contains(body, "Anna M.") {
		t.Errorf("Namen im Feed: %d, Nachname sichtbar=%v, gekürzt=%v", rec.Code, strings.Contains(body, "Müllerstein"), strings.Contains(body, "Anna M."))
	}
}

// Wird der Vorgang zwischen Prüfung und Schreiben archiviert oder abgeschlossen, schreiben die Dienste nichts.
func TestGuestWriteRecheckBeforeService(t *testing.T) {
	e := newWFEnv(t)
	e.h.tmpl = loadTestTemplates(t)
	e.warm()
	resetGuestLimits(t, 100, 1000)
	h := guestRouter(e)
	t.Cleanup(func() { feedBeforeLock = nil })
	for _, tc := range []struct{ name, set string }{
		{"archiviert", `status = 'closed', archived_at = now()`},
		{"abgeschlossen", `status = 'closed'`},
	} {
		for _, art := range []string{"comment", "action"} {
			id := e.ticket("Gast Sperre "+tc.name+art, "open", "")
			set := tc.set
			feedBeforeLock = func(x string) {
				if x != id {
					return
				}
				feedBeforeLock = nil
				e.exec(`UPDATE tickets SET `+set+` WHERE id = $1::uuid`, id)
			}
			rec := guestPostArt(h, "/global/feed/ticket/"+id, art, "zu spät")
			if rec.Code == 200 && !strings.Contains(rec.Body.String(), "wa-feed-err") {
				t.Errorf("%s/%s: angenommen: %d", tc.name, art, rec.Code)
			}
			if n := e.count(`SELECT (SELECT COUNT(*) FROM ticket_comments WHERE ticket_id = $1::uuid) + (SELECT COUNT(*) FROM ticket_actions WHERE ticket_id = $1::uuid)`, id); n != 0 {
				t.Errorf("%s/%s: trotzdem geschrieben (%d)", tc.name, art, n)
			}
		}
	}
}

// „Neu“ für Gäste: höchstens 50 Verweise, Doppelte zählen einmal; jede Abfrage zählt zur Grenze je Adresse.
func TestGuestUnseenCap(t *testing.T) {
	e := newWFEnv(t)
	e.h.tmpl = loadTestTemplates(t)
	e.warm()
	resetGuestLimits(t, 100, 1000)
	h := guestRouter(e)
	id := e.ticket("Gast Neu-Grenze", "open", "")
	q := "/global/unseen?"
	for i := 0; i < 50; i++ { // 50 bekannte Unbekannte füllen die Grenze
		q += fmt.Sprintf("r=ticket:00000000-0000-4000-8000-%012d&", i+1)
	}
	q += "r=ticket:" + id // der 51. Verweis fällt weg
	rec := guestGet(h, q)
	if rec.Code != 200 || strings.Contains(rec.Body.String(), id) {
		t.Errorf("51. Verweis ausgewertet: %d %s", rec.Code, rec.Body.String())
	}
	dup := "/global/unseen?r=ticket:" + id + "&r=ticket:" + id
	if rec := guestGet(h, dup); strings.Count(rec.Body.String(), id) != 1 {
		t.Errorf("Doppelte: %s", rec.Body.String())
	}
	feedGuestRead = newFeedLimiter(2, time.Minute)
	for i, want := range []int{200, 200, 429} {
		if rec := guestGet(h, dup); rec.Code != want {
			t.Errorf("Abfrage %d: %d, erwartet %d", i+1, rec.Code, want)
		}
	}
}

// Kennzeichen „über Link, ohne Anmeldung“ auch in den Karten der Detailseiten (Kommentare und Maßnahmen).
func TestGuestMarkerInDetailRows(t *testing.T) {
	e := newWFEnv(t)
	id := e.ticket("Gast Kennzeichen", "open", "")
	e.exec(`INSERT INTO ticket_comments (ticket_id, user_id, text, origin) VALUES ($1::uuid, $2::uuid, 'vom Gast', 'guest_link')`, id, pdhGuestUserID)
	e.exec(`INSERT INTO ticket_comments (ticket_id, user_id, text) VALUES ($1::uuid, $2::uuid, 'von Person')`, id, e.other)
	e.exec(`INSERT INTO ticket_actions (ticket_id, created_by, description, origin) VALUES ($1::uuid, $2::uuid, 'Gast-Maßnahme', 'guest_link')`, id, pdhGuestUserID)
	e.exec(`INSERT INTO ticket_actions (ticket_id, created_by, description) VALUES ($1::uuid, $2::uuid, 'Personen-Maßnahme')`, id, e.other)
	for _, c := range []struct{ table, fk, text, user string }{
		{"ticket_comments", "ticket_id", "text", "user_id"}, {"ticket_actions", "ticket_id", "description", "created_by"},
	} {
		rec := httptest.NewRecorder()
		rows, ok := e.h.loadBlockRows(rec, httptest.NewRequest("GET", "/", nil), "test", "ticket", id, c.table, c.fk, c.text, c.user)
		if !ok || len(rows) != 2 {
			t.Fatalf("%s: %v %d", c.table, ok, len(rows))
		}
		guests := 0
		for _, r := range rows {
			if r.Guest {
				guests++
				if !strings.Contains(r.Text, "Gast") {
					t.Errorf("%s: falsche Zeile als Gast gekennzeichnet: %q", c.table, r.Text)
				}
			}
		}
		if guests != 1 {
			t.Errorf("%s: %d Gast-Zeilen, erwartet 1", c.table, guests)
		}
	}
}

// Wiederherstellung: das Gast-Konto kommt immer im gesperrten Sollzustand; ein fremdes Konto mit seinem Namen
// bricht klar ab.
func TestRestoreEnsuresGuestUser(t *testing.T) {
	e := newWFEnv(t)
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer tx.Rollback(e.ctx) //nolint:errcheck
	// der Test verstellt das Konto selbst: Datenbankschutz für diese Transaktion freigeben
	_, err = tx.Exec(e.ctx, `SELECT set_config('pdh.allow_guest_change', 'on', true)`)
	e.must(err)
	_, err = tx.Exec(e.ctx, `UPDATE users SET active = true, password_hash = 'x', role = 'admin', is_bot = false WHERE id = $1::uuid`, pdhGuestUserID)
	e.must(err)
	e.must(ensurePdhSystemUser(e.ctx, tx))
	var active, bot bool
	var hash, role string
	e.must(tx.QueryRow(e.ctx, `SELECT active, is_bot, password_hash, role::text FROM users WHERE id = $1::uuid`, pdhGuestUserID).Scan(&active, &bot, &hash, &role))
	if active || !bot || hash != "!" || role == "admin" {
		t.Errorf("Gast-Konto nicht gesperrt: active=%v bot=%v hash=%q role=%s", active, bot, hash, role)
	}
	// ein anderes Konto belegt den Namen
	_, err = tx.Exec(e.ctx, `UPDATE users SET username = 'pdh-guest-alt', email = 'pdh-guest-alt@localhost' WHERE id = $1::uuid`, pdhGuestUserID)
	e.must(err)
	_, err = tx.Exec(e.ctx, `INSERT INTO users (username, email, password_hash, first_name, last_name, role) VALUES ('pdh-guest', 'pdh-guest@localhost', 'x', 'F', 'remd', 'worker')`)
	e.must(err)
	if err := ensurePdhSystemUser(e.ctx, tx); err == nil || !strings.Contains(err.Error(), "pdh-guest") {
		t.Errorf("Namenskonflikt ohne klare Meldung: %v", err)
	}
}
