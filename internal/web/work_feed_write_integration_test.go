//go:build integration

// „Meldung ergänzen“ (work_feed_write.go) gegen die Labor-Datenbank.
package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
)

func feedRouter(e *wfEnv) http.Handler {
	r := chi.NewRouter()
	r.Use(e.h.RequestOnceMiddleware)
	r.Get("/work/{kind}/{id}/feed", e.h.WorkFeed)
	r.Post("/work/{kind}/{id}/feed", e.h.WorkFeedAdd)
	return r
}

func feedPost(h http.Handler, u *users.User, kind, id string, form url.Values, hdr map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", "/work/"+kind+"/"+id+"/feed", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, withUser(req, u))
	return rec
}

func feedForm(art, text string) url.Values { return url.Values{"art": {art}, "text": {text}} }

func (e *wfEnv) count(q string, args ...any) int {
	e.t.Helper()
	var n int
	e.must(e.pool.QueryRow(e.ctx, q, args...).Scan(&n))
	return n
}

func TestWorkFeedAddCommentAndAction(t *testing.T) {
	e := newWFEnv(t)
	e.h.tmpl = loadTestTemplates(t)
	u := e.roleUser("wfadd", e.deptA)
	e.grant(u.ID, "tickets.edit", e.deptA, true)
	e.warm()
	id := e.ticket("Add A", "open", e.other)
	e.exec(`UPDATE tickets SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, id, e.infraA)
	h := feedRouter(e)

	rec := feedPost(h, u, "ticket", id, feedForm("comment", "Kommentar <b>eins</b>"), nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Kommentar &lt;b&gt;eins&lt;/b&gt;") {
		t.Fatalf("Kommentar: %d %s", rec.Code, rec.Body.String())
	}
	rec = feedPost(h, u, "ticket", id, feedForm("action", "Teil getauscht"), nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Teil getauscht") {
		t.Fatalf("Maßnahme: %d %s", rec.Code, rec.Body.String())
	}
	if n := e.count(`SELECT COUNT(*) FROM ticket_comments WHERE ticket_id = $1::uuid`, id); n != 1 {
		t.Errorf("Kommentare: %d", n)
	}
	if n := e.count(`SELECT COUNT(*) FROM ticket_actions WHERE ticket_id = $1::uuid`, id); n != 1 {
		t.Errorf("Maßnahmen: %d", n)
	}
}

func TestWorkFeedAddCauseTwoPeople(t *testing.T) {
	e := newWFEnv(t)
	e.h.tmpl = loadTestTemplates(t)
	u1 := e.roleUser("wfcau1", e.deptA)
	u2 := e.roleUser("wfcau2", e.deptA)
	for _, u := range []*users.User{u1, u2} {
		e.grant(u.ID, "tickets.edit", e.deptA, true)
	}
	e.warm()
	id := e.ticket("Add Ursache", "open", e.other)
	e.exec(`UPDATE tickets SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, id, e.infraA)
	h := feedRouter(e)

	var wg sync.WaitGroup
	for i, u := range []*users.User{u1, u2} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			txt := []string{"Dichtung porös", "Sensor defekt"}[i]
			if rec := feedPost(h, u, "ticket", id, feedForm("cause", txt), nil); rec.Code != 200 {
				t.Errorf("Ursache %d: %d %s", i, rec.Code, rec.Body.String())
			}
		}()
	}
	wg.Wait()
	var cause string
	e.must(e.pool.QueryRow(e.ctx, `SELECT COALESCE(root_cause,'') FROM tickets WHERE id = $1::uuid`, id).Scan(&cause))
	if !strings.Contains(cause, "Dichtung porös") || !strings.Contains(cause, "Sensor defekt") {
		t.Fatalf("beide Texte müssen bleiben: %q", cause)
	}
	if n := e.count(`SELECT COUNT(*) FROM record_history WHERE ref_id = $1::uuid AND field_name = 'root_cause'`, id); n != 2 {
		t.Errorf("Verlaufszeilen: %d", n)
	}
	// Lösung wie Ursache; die Einträge erscheinen einzeln im Baustein
	if rec := feedPost(h, u1, "ticket", id, feedForm("solution", "Dichtung ersetzt"), nil); rec.Code != 200 {
		t.Fatalf("Lösung: %d", rec.Code)
	}
	var res string
	e.must(e.pool.QueryRow(e.ctx, `SELECT COALESCE(resolution,'') FROM tickets WHERE id = $1::uuid`, id).Scan(&res))
	if !strings.Contains(res, "Dichtung ersetzt") {
		t.Errorf("Lösung: %q", res)
	}
	req := withUser(httptest.NewRequest("GET", "/work/ticket/"+id+"/feed", nil), u1)
	d, err := e.h.loadWorkFeed(req, workKinds["ticket"], id, nil)
	if err != nil {
		t.Fatal(err)
	}
	if c := feedSec(d, "cause"); len(c.Entries) != 3 || c.Entries[0].Who == "" {
		t.Errorf("Ursache/Lösung im Baustein: %+v", c.Entries)
	}
}

func TestWorkFeedAddRefusals(t *testing.T) {
	e := newWFEnv(t)
	e.h.tmpl = loadTestTemplates(t)
	u := e.roleUser("wfref", e.deptA)
	e.grant(u.ID, "tickets.edit", e.deptA, true)
	nobody := e.roleUser("wfrefn", e.deptA) // sieht, darf nicht schreiben
	e.warm()
	id := e.ticket("Add Abweisung", "open", e.other)
	e.exec(`UPDATE tickets SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, id, e.infraA)
	inB := e.ticket("Add Fremd", "open", e.other)
	e.exec(`UPDATE tickets SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, inB, e.infraB)
	h := feedRouter(e)
	none := func() int { return e.count(`SELECT COUNT(*) FROM ticket_comments WHERE ticket_id = $1::uuid`, id) }

	for name, txt := range map[string]string{"leer": "   ", "lang": strings.Repeat("ä", 4001)} {
		if rec := feedPost(h, u, "ticket", id, feedForm("comment", txt), nil); rec.Code != http.StatusBadRequest || none() != 0 {
			t.Errorf("%s: %d, Einträge %d", name, rec.Code, none())
		}
	}
	// htmx: der Baustein kommt mit der Meldung zurück
	if rec := feedPost(h, u, "ticket", id, feedForm("comment", " "), map[string]string{"HX-Request": "true"}); rec.Code != 200 || !strings.Contains(rec.Body.String(), "wa-feed-err") {
		t.Errorf("htmx leer: %d %s", rec.Code, rec.Body.String())
	}
	if rec := feedPost(h, nobody, "ticket", id, feedForm("comment", "x"), nil); rec.Code != http.StatusForbidden || none() != 0 {
		t.Errorf("ohne Recht: %d", rec.Code)
	}
	if rec := feedPost(h, u, "ticket", inB, feedForm("comment", "x"), nil); rec.Code != http.StatusNotFound {
		t.Errorf("fremde Abteilung: %d", rec.Code)
	}
	if rec := feedPost(h, u, "ticket", id, feedForm("kaputt", "x"), nil); rec.Code != http.StatusConflict {
		t.Errorf("unbekannte Art: %d", rec.Code)
	}
	if rec := feedPost(h, u, "setup", id, feedForm("comment", "x"), nil); rec.Code != http.StatusNotFound {
		t.Errorf("Rüstzeit: %d", rec.Code)
	}
	e.exec(`UPDATE tickets SET status = 'closed' WHERE id = $1::uuid`, id)
	if rec := feedPost(h, u, "ticket", id, feedForm("comment", "x"), nil); rec.Code != http.StatusConflict || none() != 0 {
		t.Errorf("erledigt: %d", rec.Code)
	}
	e.exec(`UPDATE tickets SET status = 'closed', archived_at = now() WHERE id = $1::uuid`, id)
	if rec := feedPost(h, u, "ticket", id, feedForm("comment", "x"), nil); rec.Code != http.StatusLocked || none() != 0 {
		t.Errorf("archiviert: %d", rec.Code)
	}
}

func TestWorkFeedAddMaintenance(t *testing.T) {
	e := newWFEnv(t)
	e.h.tmpl = loadTestTemplates(t)
	u := e.roleUser("wfmai", e.deptA)
	e.grant(u.ID, "maintenance.edit", e.deptA, true)
	e.warm()
	id := e.id(`INSERT INTO maintenance_tasks (title, infrastructure_id, priority, status, due_date, assigned_to, created_by)
		VALUES ($1, $2::uuid, 'low', 'open', now() + interval '1 day', $3::uuid, $3::uuid) RETURNING id::text`, "Add Wartung "+e.sfx, e.infraA, e.other)
	h := feedRouter(e)
	if rec := feedPost(h, u, "maintenance", id, feedForm("cause", "x"), nil); rec.Code != http.StatusConflict {
		t.Errorf("Wartung mit Ursache: %d", rec.Code)
	}
	if rec := feedPost(h, u, "maintenance", id, feedForm("comment", "Wartungskommentar"), nil); rec.Code != 200 {
		t.Errorf("Wartung Kommentar: %d %s", rec.Code, rec.Body.String())
	}
	if rec := feedPost(h, u, "maintenance", id, feedForm("action", "Filter gewechselt"), nil); rec.Code != 200 || !strings.Contains(rec.Body.String(), "Filter gewechselt") {
		t.Errorf("Wartung Maßnahme: %d %s", rec.Code, rec.Body.String())
	}
}

// Nach einer Lösung kommt die Frage „Vorgang jetzt beenden?“ nur mit Recht zum Fertigstellen
// (Bearbeiten-Recht in der Abteilung oder beteiligt), nur bei offenem, nicht archiviertem Vorgang.
func TestWorkFeedAskCanComplete(t *testing.T) {
	e := newWFEnv(t)
	e.h.tmpl = loadTestTemplates(t)
	editor := e.roleUser("wfaske", e.deptA)
	e.grant(editor.ID, "tickets.edit", e.deptA, true)
	viewer := e.roleUser("wfaskv", e.deptA) // sieht nur
	e.warm()
	id := e.ticket("Frage beenden", "open", e.other)
	e.exec(`UPDATE tickets SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, id, e.infraA)
	h := feedRouter(e)
	get := func(u *users.User) string {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, withUser(httptest.NewRequest("GET", "/work/ticket/"+id+"/feed", nil), u))
		return rec.Body.String()
	}

	rec := feedPost(h, editor, "ticket", id, feedForm("resolution", "Filter getauscht"), nil)
	for _, want := range []string{`data-can-complete="1"`, `data-posted="resolution"`, `wa-feed-ask`, `data-text="Filter getauscht"`} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("Lösung mit Recht: ohne %q", want)
		}
	}
	if b := feedPost(h, editor, "ticket", id, feedForm("comment", "nur Kommentar"), nil).Body.String(); strings.Contains(b, "wa-feed-ask") || !strings.Contains(b, `data-can-complete="1"`) {
		t.Error("Kommentar: keine Frage, aber Fertigstellen bleibt möglich")
	}
	if b := get(editor); strings.Contains(b, "data-posted") || strings.Contains(b, "wa-feed-ask") {
		t.Error("beim Laden gibt es nie die Frage")
	}
	if b := get(viewer); strings.Contains(b, "data-can-complete") {
		t.Error("Betrachter darf nicht fertig melden")
	}
	e.exec(`UPDATE tickets SET status = 'closed' WHERE id = $1::uuid`, id)
	if b := get(editor); strings.Contains(b, "data-can-complete") {
		t.Error("erledigt: keine Frage")
	}
	e.exec(`UPDATE tickets SET archived_at = now() WHERE id = $1::uuid`, id)
	if b := get(editor); strings.Contains(b, "data-can-complete") || strings.Contains(b, "Meldung ergänzen") {
		t.Error("erledigt und archiviert: keine Frage, kein Feld")
	}
}

func TestWorkFeedAddOnce(t *testing.T) {
	e := newWFEnv(t)
	e.h.tmpl = loadTestTemplates(t)
	u := e.roleUser("wfonce", e.deptA)
	e.grant(u.ID, "tickets.edit", e.deptA, true)
	e.warm()
	id := e.ticket("Add Einmal", "open", e.other)
	e.exec(`UPDATE tickets SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, id, e.infraA)
	h := feedRouter(e)
	tok := e.id(`SELECT gen_random_uuid()::text`)
	e.t.Cleanup(func() { _, _ = e.pool.Exec(e.ctx, `DELETE FROM request_once WHERE token = $1::uuid`, tok) })
	for i := 0; i < 2; i++ {
		feedPost(h, u, "ticket", id, feedForm("comment", "einmal"), map[string]string{"X-PDH-Once": tok})
	}
	if n := e.count(`SELECT COUNT(*) FROM ticket_comments WHERE ticket_id = $1::uuid`, id); n != 1 {
		t.Errorf("doppelt abgesendet: %d Kommentare", n)
	}
}
