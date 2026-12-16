//go:build integration

// Zeit 1 (Aufgabe 7): Das Board bucht die Zeit des Verschiebens über timecheck auf die freie Lücke (FitGap). Ist
// nichts frei, ist das kein Fehler: verschoben, keine Zeit, ein Hinweis statt der Warnung „Zeit nicht gebucht“.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run 'Board' ./internal/web/
package web

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

// Keine andere Zeit: die volle Stunde, kein Hinweis.
func TestBoardFullGap(t *testing.T) {
	e := newWorkMoveEnv(t)
	tid := e.ticket("Lücke voll", "open", "")
	code, m := e.post(e.bossU, "/work/ticket/"+tid+"/move", `{"status":"pending","wait_until":"2099-01-01"}`)
	if code != 200 || m["ok"] != true || m["warning"] != nil {
		t.Fatalf("verschieben: %d %v", code, m)
	}
	if n := e.minutes(e.boss, "ticket", tid); n != 60 {
		t.Errorf("Zeit %d, erwartet 60", n)
	}
	if msg, _ := m["message"].(string); strings.Contains(msg, "Gebucht wurden nur") || strings.Contains(msg, "Keine Zeit gebucht") {
		t.Errorf("Hinweis ohne Grund: %q", msg)
	}
}

// Laufende Zeit auf einem anderen Vorgang seit 30 min: gebucht werden die 30 min davor, mit Hinweis; die laufende
// Zeit läuft weiter.
func TestBoardHalfGap(t *testing.T) {
	e := newWorkMoveEnv(t)
	tid := e.ticket("Lücke halb", "open", "")
	run := e.id(`INSERT INTO time_entries (id, user_id, ref_type, ref_id, description, started_at)
		VALUES (pdh_uuid_v7(), $1::uuid, 'ticket', gen_random_uuid(), 'läuft', now() - interval '30 minutes' + interval '2 seconds') RETURNING id::text`, e.boss)
	code, m := e.post(e.bossU, "/work/ticket/"+tid+"/move", `{"status":"pending","wait_until":"2099-01-01"}`)
	if code != 200 || m["ok"] != true || m["warning"] != nil {
		t.Fatalf("verschieben: %d %v", code, m)
	}
	if n := e.minutes(e.boss, "ticket", tid); n != 30 {
		t.Errorf("Zeit %d, erwartet 30", n)
	}
	if msg, _ := m["message"].(string); !strings.Contains(msg, "Gebucht wurden nur 30 Minuten") {
		t.Errorf("Meldung %q ohne „Gebucht wurden nur 30 Minuten“", msg)
	}
	if n := e.id(`SELECT COUNT(*)::text FROM time_entries WHERE id = $1::uuid AND ended_at IS NULL`, run); n != "1" {
		t.Error("die laufende Zeit wurde beendet")
	}
}

// Die ganze Stunde ist schon gebucht: verschoben, keine Zeitbuchung, Hinweis „Keine Zeit gebucht – …“, kein Fehler
// (keine Warnung, nichts im Protokoll).
func TestBoardNoGap(t *testing.T) {
	e := newWorkMoveEnv(t)
	tid := e.ticket("Lücke keine", "open", "")
	e.exec(`INSERT INTO time_entries (id, user_id, ref_type, ref_id, description, started_at, ended_at, duration_min)
		VALUES (pdh_uuid_v7(), $1::uuid, 'ticket', gen_random_uuid(), 'belegt', now() - interval '61 minutes', now() + interval '2 minutes', 63)`, e.boss)
	var buf bytes.Buffer
	old := log.Logger
	log.Logger = zerolog.New(&buf)
	code, m := e.post(e.bossU, "/work/ticket/"+tid+"/move", `{"status":"pending","wait_until":"2099-01-01"}`)
	log.Logger = old
	if code != 200 || m["ok"] != true || m["warning"] != nil || m["timeBooked"] != nil {
		t.Fatalf("verschieben: %d %v", code, m)
	}
	if s := e.status("tickets", tid); s != "pending" {
		t.Errorf("Status %q, erwartet pending", s)
	}
	if n := e.id(`SELECT COUNT(*)::text FROM time_entries WHERE ref_id = $1::uuid`, tid); n != "0" {
		t.Errorf("%s Zeitbuchungen, erwartet keine", n)
	}
	if msg, _ := m["message"].(string); !strings.Contains(msg, "Keine Zeit gebucht – ") {
		t.Errorf("Meldung %q ohne „Keine Zeit gebucht – …“", msg)
	}
	if strings.Contains(buf.String(), `"level":"error"`) || strings.Contains(buf.String(), "Zeit nicht gebucht") {
		t.Errorf("Fehler im Protokoll: %s", buf.String())
	}
}

// Sammel-Verschiebung: die erste Karte bekommt die Stunde, die zweite keine Lücke mehr – Hinweis je Vorgang, kein
// Fehler.
func TestBoardBulkNotice(t *testing.T) {
	e := newWorkMoveEnv(t)
	a, b := e.ticket("Sammel A", "open", ""), e.ticket("Sammel B", "open", "")
	code, m := e.post(e.bossU, "/work/ticket/move", `{"status":"pending","wait_until":"2099-01-01","ids":["`+a+`","`+b+`"]}`)
	if code != 200 || m["moved"] != float64(2) || m["failed"] != float64(0) || m["timeFailed"] != nil {
		t.Fatalf("Sammel: %d %v", code, m)
	}
	if e.minutes(e.boss, "ticket", a)+e.minutes(e.boss, "ticket", b) != 60 {
		t.Errorf("Zeit A %d + B %d, erwartet zusammen 60", e.minutes(e.boss, "ticket", a), e.minutes(e.boss, "ticket", b))
	}
	notices := 0
	for _, r := range m["results"].([]any) {
		rm := r.(map[string]any)
		if rm["warning"] != nil {
			t.Errorf("Warnung trotz Erfolg: %v", rm)
		}
		if n, _ := rm["notice"].(string); strings.Contains(n, "Keine Zeit gebucht") {
			notices++
		}
	}
	if notices != 1 {
		t.Errorf("%d Hinweise „Keine Zeit gebucht“ je Vorgang, erwartet 1: %v", notices, m["results"])
	}
	if msg, _ := m["message"].(string); !strings.Contains(msg, "Keine Zeit gebucht") {
		t.Errorf("Meldung %q ohne Hinweis", msg)
	}
}

// Sperrreihenfolge: Das Board beendet die laufende Uhr, während am Terminal für dieselbe Person Arbeit beginnt.
// Erst die Sperre der Person, dann die Zeile – sonst verklemmen sie sich (40P01).
func TestBoardLockOrder(t *testing.T) {
	z := newZeitEnv(t, true)
	for _, p := range []string{permWorkBoardMove, "tickets.edit"} {
		z.e.grant(z.anna, p, "", true)
	}
	z.e.warm()
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = z.e.pool.Exec(bg, `DELETE FROM work_sessions WHERE user_id = $1::uuid`, z.anna)
		_, _ = z.e.pool.Exec(bg, `DELETE FROM user_permissions WHERE user_id = $1::uuid`, z.anna)
		_, _ = z.e.pool.Exec(bg, `DELETE FROM time_entries WHERE ref_id IN (SELECT id FROM tickets WHERE title LIKE 'Board-Sperre %' || $1)`, z.e.sfx)
		_, _ = z.e.pool.Exec(bg, `DELETE FROM record_history WHERE ref_id IN (SELECT id FROM tickets WHERE title LIKE 'Board-Sperre %' || $1)`, z.e.sfx)
		_, _ = z.e.pool.Exec(bg, `DELETE FROM tickets WHERE title LIKE 'Board-Sperre %' || $1`, z.e.sfx)
	})
	c := z.pdhCookie(z.anna, "technician")
	r := chi.NewRouter()
	r.Use(z.h.authMiddleware)
	r.Post("/work/{kind}/{id}/move", z.h.WorkMoveWeb)
	for i := 0; i < 10; i++ {
		tk := z.e.id(`INSERT INTO tickets (title, description, status, infrastructure_id, created_by) VALUES ($1, 'x', 'open'::ticket_status, $2::uuid, $3::uuid) RETURNING id::text`,
			"Board-Sperre "+time.Now().Format("150405.000000")+" "+z.e.sfx, z.sub, z.person)
		a, _ := z.lockOrderRound(t, i, tk, func() *httptest.ResponseRecorder {
			req := httptest.NewRequest("POST", "/work/ticket/"+tk+"/move", strings.NewReader(`{"status":"in_progress"}`))
			req.Header.Set("Content-Type", "application/json")
			req.AddCookie(c)
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			return rec
		})
		if a.Code != http.StatusOK || !strings.Contains(a.Body.String(), `"ok":true`) || strings.Contains(a.Body.String(), "warning") {
			t.Fatalf("%d Board: %d %s", i, a.Code, a.Body.String())
		}
	}
}
