//go:build integration

// „Meldung ergänzen“ (work_feed_write.go) gegen die Labor-Datenbank.
package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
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
	// Maßnahme und Ursache brauchen das Recht; ein Kommentar an Ticket (und Störung) darf jeder, der den Vorgang sieht –
	// dieselbe Regel wie in der Karte „Kommentare“ der Detailseite (commentModules).
	if rec := feedPost(h, nobody, "ticket", id, feedForm("action", "x"), nil); rec.Code != http.StatusConflict || none() != 0 {
		t.Errorf("Maßnahme ohne Recht: %d", rec.Code)
	}
	if rec := feedPost(h, nobody, "ticket", id, feedForm("cause", "x"), nil); rec.Code != http.StatusConflict { // Art wird ohne Recht nicht angeboten
		t.Errorf("Ursache ohne Recht: %d", rec.Code)
	}
	if rec := feedPost(h, nobody, "ticket", id, feedForm("comment", "x"), nil); rec.Code != http.StatusOK || none() != 1 {
		t.Errorf("Kommentar der Person, die den Vorgang sieht: %d, Einträge %d", rec.Code, none())
	}
	e.exec(`DELETE FROM ticket_comments WHERE ticket_id = $1::uuid`, id)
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

// W1 der Schlussprüfung: der Abschluss über den Assistenten überschreibt eine im Lesebereich
// ergänzte Ursache und Lösung nicht (Störung, Ticket, Aufgabe). Gleicher Text wie der letzte
// Eintrag (der Assistent öffnet vorbelegt) bleibt einmal stehen, ein anderer wird angehängt.
func TestWorkFeedCloseKeepsCauseAndResolution(t *testing.T) {
	e := newWFEnv(t)
	e.h.tmpl = loadTestTemplates(t)
	u := e.roleUser("wfclose", e.deptA)
	for _, p := range []string{"tickets.edit", "faults.edit", "tasks.edit"} {
		e.grant(u.ID, p, e.deptA, true)
	}
	e.warm()
	h := feedRouter(e)
	kinds := []struct {
		kind, table string
		id          string
		resolve     func(id, res, cause string) error
	}{
		{"ticket", "tickets", e.ticket("Abschluss T", "open", e.other),
			func(id, res, cause string) error { return e.h.tickets.Resolve(e.ctx, id, res, cause, u.ID, true) }},
		{"fault", "faults", e.id(`INSERT INTO faults (title, description, severity, status, created_by) VALUES ($1, '', 'low', 'detected', $2::uuid) RETURNING id::text`, "Abschluss S "+e.sfx, e.other),
			func(id, res, cause string) error { return e.h.faults.Resolve(e.ctx, id, res, cause, u.ID, true) }},
		{"task", "tasks", e.id(`INSERT INTO tasks (title, status, created_by) VALUES ($1, 'open', $2::uuid) RETURNING id::text`, "Abschluss A "+e.sfx, e.other),
			func(id, res, cause string) error { return e.h.tasks.Resolve(e.ctx, id, res, cause, u.ID, true) }},
	}
	for _, k := range kinds {
		e.exec(`UPDATE `+k.table+` SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, k.id, e.infraA)
		for _, f := range []url.Values{feedForm("cause", "Dichtung porös"), feedForm("resolution", "Dichtung ersetzt"), feedForm("action", "Dichtung getauscht")} {
			if rec := feedPost(h, u, k.kind, k.id, f, nil); rec.Code != 200 {
				t.Fatalf("%s %v: %d %s", k.kind, f, rec.Code, rec.Body.String())
			}
		}
		// der Assistent schickt den vorbelegten Text und eine leere Ursache
		if err := k.resolve(k.id, "Dichtung ersetzt", ""); err != nil {
			t.Fatalf("%s abschließen: %v", k.kind, err)
		}
		var cause, res string
		e.must(e.pool.QueryRow(e.ctx, `SELECT COALESCE(root_cause,''), COALESCE(resolution,'') FROM `+k.table+` WHERE id = $1::uuid`, k.id).Scan(&cause, &res))
		if !strings.Contains(cause, "Dichtung porös") {
			t.Errorf("%s: Ursache verloren: %q", k.kind, cause)
		}
		if strings.Count(res, "Dichtung ersetzt") != 1 {
			t.Errorf("%s: gleicher Text darf nicht doppelt stehen: %q", k.kind, res)
		}
	}
	// anderer Text: wird als neuer Eintrag angehängt, der alte bleibt
	id := e.ticket("Abschluss T2", "open", e.other)
	e.exec(`UPDATE tickets SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, id, e.infraA)
	for _, f := range []url.Values{feedForm("resolution", "Erste Lösung"), feedForm("action", "Teil getauscht")} {
		if rec := feedPost(h, u, "ticket", id, f, nil); rec.Code != 200 {
			t.Fatalf("%v: %d", f, rec.Code)
		}
	}
	if err := e.h.tickets.Resolve(e.ctx, id, "Zweite Lösung", "", u.ID, true); err != nil {
		t.Fatal(err)
	}
	var res string
	e.must(e.pool.QueryRow(e.ctx, `SELECT COALESCE(resolution,'') FROM tickets WHERE id = $1::uuid`, id).Scan(&res))
	if !strings.Contains(res, "Erste Lösung") || !strings.Contains(res, ": Zweite Lösung") {
		t.Errorf("beide Lösungen müssen bleiben: %q", res)
	}
	req := withUser(httptest.NewRequest("GET", "/work/ticket/"+id+"/feed", nil), u)
	d, err := e.h.loadWorkFeed(req, workKinds["ticket"], id, nil)
	if err != nil {
		t.Fatal(err)
	}
	if c := feedSec(d, "cause"); len(c.Entries) != 2 {
		t.Errorf("Einträge: %+v", c.Entries)
	}
}

// Schlusskorrektur: htmx-Antwort auf einen archivierten Vorgang zeigt die Meldung (Codex 4),
// Verweis „Öffnen“ bleibt beim Absenden (Codex 7), Wartungs-Maßnahme schreibt eine Verlaufszeile (K3),
// englische Fehlermeldung ohne htmx (W4).
func TestWorkFeedSchlusskorrektur(t *testing.T) {
	e := newWFEnv(t)
	e.h.tmpl = loadTestTemplates(t)
	oldDir := i18nDir
	t.Cleanup(func() { i18nDir = oldDir })
	i18nDir = filepath.Join("..", "..", "web", "i18n")
	u := e.roleUser("wfsk", e.deptA)
	e.grant(u.ID, "tickets.edit", e.deptA, true)
	e.grant(u.ID, "maintenance.edit", e.deptA, true)
	e.warm()
	id := e.ticket("Schlusskorrektur", "open", e.other)
	e.exec(`UPDATE tickets SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, id, e.infraA)
	h := feedRouter(e)

	// abgewiesene Eingabe: das Fenster „Neue Meldung“ bleibt (wird wieder geöffnet) und nennt den Grund
	req := httptest.NewRequest("POST", "/work/ticket/"+id+"/feed", strings.NewReader(feedForm("comment", " ").Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("HX-Request", "true")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, withUser(req, u))
	if b := rec.Body.String(); rec.Code != 200 || !strings.Contains(b, `data-reopen="1"`) || !strings.Contains(b, "Bitte eine Meldung eingeben.") || !strings.Contains(b, "wa-new-dlg") {
		t.Errorf("Fenster bleibt mit Grund: %d %s", rec.Code, rec.Body.String())
	}

	// W4: englische Meldung ohne htmx
	e.exec(`UPDATE users SET language = 'en' WHERE id = $1::uuid`, u.ID) // die Sprache der Person gilt vor dem Cookie
	req = httptest.NewRequest("POST", "/work/ticket/"+id+"/feed", strings.NewReader(feedForm("comment", " ").Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(&http.Cookie{Name: "pdh_lang", Value: "en"})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, withUser(req, u))
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "Please enter a report.") || strings.Contains(rec.Body.String(), "Bitte eine Meldung") {
		t.Errorf("leer: %d %q", rec.Code, rec.Body.String())
	}

	e.exec(`UPDATE users SET language = 'de' WHERE id = $1::uuid`, u.ID)

	// K3: Maßnahme am Wartungsauftrag schreibt eine Verlaufszeile
	mid := e.id(`INSERT INTO maintenance_tasks (title, infrastructure_id, priority, status, due_date, assigned_to, created_by)
		VALUES ($1, $2::uuid, 'low', 'open', now() + interval '1 day', $3::uuid, $3::uuid) RETURNING id::text`, "SK Wartung "+e.sfx, e.infraA, e.other)
	if rec := feedPost(h, u, "maintenance", mid, feedForm("action", "Filter gewechselt"), nil); rec.Code != 200 {
		t.Fatalf("Wartung Maßnahme: %d", rec.Code)
	}
	if n := e.count(`SELECT COUNT(*) FROM record_history WHERE ref_id = $1::uuid AND message = 'Maßnahme ergänzt'`, mid); n != 1 {
		t.Errorf("Verlaufszeile der Maßnahme: %d", n)
	}

	// Codex 3/4: archiviert - auch mit htmx nichts geschrieben, Meldung sichtbar
	e.exec(`UPDATE tickets SET status = 'closed', archived_at = now() WHERE id = $1::uuid`, id)
	rec = feedPost(h, u, "ticket", id, feedForm("comment", "zu spät"), map[string]string{"HX-Request": "true"})
	if b := rec.Body.String(); rec.Code != 200 || !strings.Contains(b, "wa-feed-err") || !strings.Contains(b, "Archiviert") || strings.Contains(b, "wa-feed-add") || strings.Contains(b, "<textarea") {
		t.Errorf("htmx archiviert: genau 200, Meldung, kein Formular erwartet: %d %s", rec.Code, b)
	}
	if rec = feedPost(h, u, "ticket", id, feedForm("comment", "zu spät"), nil); rec.Code != http.StatusLocked {
		t.Errorf("ohne htmx archiviert: %d, erwartet 423", rec.Code)
	}
	if n := e.count(`SELECT COUNT(*) FROM ticket_comments WHERE ticket_id = $1::uuid`, id); n != 0 {
		t.Errorf("archiviert beschrieben: %d", n)
	}
}

// Codex Runde 2, Punkt 3: wird der Vorgang zwischen der Prüfung der Anfrage und der Zeilensperre
// archiviert oder abgeschlossen, zeigt die Ablehnung den frischen Stand – ohne Eingabeformular –
// und es wird nichts geschrieben.
func TestWorkFeedRefusalReloadsAfterLock(t *testing.T) {
	e := newWFEnv(t)
	e.h.tmpl = loadTestTemplates(t)
	u := e.roleUser("wflock", e.deptA)
	e.grant(u.ID, "tickets.edit", e.deptA, true)
	e.warm()
	h := feedRouter(e)
	t.Cleanup(func() { feedBeforeLock = nil })
	for _, tc := range []struct {
		name, set string
		code      int
		msg       string
	}{
		{"archiviert", `status = 'closed', archived_at = now()`, http.StatusLocked, "Archiviert"},
		{"abgeschlossen", `status = 'closed'`, http.StatusConflict, "abgeschlossen"},
	} {
		id := e.ticket("Sperre "+tc.name, "open", e.other)
		e.exec(`UPDATE tickets SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, id, e.infraA)
		feedBeforeLock = func(x string) {
			if x != id {
				return
			}
			feedBeforeLock = nil
			e.exec(`UPDATE tickets SET `+tc.set+` WHERE id = $1::uuid`, id)
		}
		rec := feedPost(h, u, "ticket", id, feedForm("cause", "zu spät"), map[string]string{"HX-Request": "true"})
		b := rec.Body.String()
		if rec.Code != 200 || !strings.Contains(b, "wa-feed-err") || !strings.Contains(b, tc.msg) || strings.Contains(b, "wa-feed-add") || strings.Contains(b, "<textarea") {
			t.Errorf("%s (htmx): %d %s", tc.name, rec.Code, b)
		}
		if n := e.count(`SELECT COUNT(*) FROM tickets WHERE id = $1::uuid AND COALESCE(root_cause,'') <> ''`, id); n != 0 {
			t.Errorf("%s: trotzdem geschrieben", tc.name)
		}
		// ohne htmx: Statuscode der Ablehnung
		id2 := e.ticket("Sperre2 "+tc.name, "open", e.other)
		e.exec(`UPDATE tickets SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, id2, e.infraA)
		feedBeforeLock = func(x string) {
			if x != id2 {
				return
			}
			feedBeforeLock = nil
			e.exec(`UPDATE tickets SET `+tc.set+` WHERE id = $1::uuid`, id2)
		}
		if rec := feedPost(h, u, "ticket", id2, feedForm("cause", "zu spät"), nil); rec.Code != tc.code {
			t.Errorf("%s (ohne htmx): %d, erwartet %d", tc.name, rec.Code, tc.code)
		}
	}
}

// Codex Runde 3: wird der Vorgang zwischen Prüfung und Sperre archiviert UND in eine Abteilung ohne
// Sicht der Person verschoben, zeigt die Ablehnung keinen Feed-Inhalt (kein Titel, kein alter Stand).
func TestWorkFeedRefusalNoSightAfterLock(t *testing.T) {
	e := newWFEnv(t)
	e.h.tmpl = loadTestTemplates(t)
	u := e.roleUser("wfnosight", e.deptA)
	e.grant(u.ID, "tickets.edit", e.deptA, true)
	e.warm()
	h := feedRouter(e)
	t.Cleanup(func() { feedBeforeLock = nil })
	title := "GeheimTitel"
	id := e.ticket(title, "open", e.other)
	e.exec(`UPDATE tickets SET infrastructure_id = $2::uuid, description = 'GeheimBeschreibung' WHERE id = $1::uuid`, id, e.infraA)
	feedBeforeLock = func(x string) {
		if x != id {
			return
		}
		feedBeforeLock = nil
		e.exec(`UPDATE tickets SET status = 'closed', archived_at = now(), infrastructure_id = $2::uuid WHERE id = $1::uuid`, id, e.infraB)
	}
	rec := feedPost(h, u, "ticket", id, feedForm("cause", "zu spät"), map[string]string{"HX-Request": "true"})
	b := rec.Body.String()
	if rec.Code != 200 || !strings.Contains(b, "wa-feed-err") || strings.Contains(b, title) || strings.Contains(b, "GeheimBeschreibung") || strings.Contains(b, "<textarea") || strings.Contains(b, "wa-feed-head") {
		t.Errorf("htmx ohne Sicht: %d %s", rec.Code, b)
	}
	id2 := e.ticket(title+"2", "open", e.other)
	e.exec(`UPDATE tickets SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, id2, e.infraA)
	feedBeforeLock = func(x string) {
		if x != id2 {
			return
		}
		feedBeforeLock = nil
		e.exec(`UPDATE tickets SET status = 'closed', archived_at = now(), infrastructure_id = $2::uuid WHERE id = $1::uuid`, id2, e.infraB)
	}
	if rec := feedPost(h, u, "ticket", id2, feedForm("cause", "zu spät"), nil); rec.Code != http.StatusForbidden || strings.Contains(rec.Body.String(), title) {
		t.Errorf("ohne htmx ohne Sicht: %d %s", rec.Code, rec.Body.String())
	}
}
