//go:build integration

// Befunde der Gegenprüfung zu 0.82.180: Wettläufe zwischen Prüflauf, Updates und Handeingabe.
// Kein Netzabruf (Attrappe aus legal_updates_integration_test.go).
package web

import (
	"context"
	"net/http"
	"net/url"
	"testing"
	"time"

	"pdh/internal/core/users"
)

// autoSource: automatisch geprüfte Quelle mit eigenem Gesetzeskürzel.
func (e *legalEnv) autoSource(title, slug string) string {
	e.t.Helper()
	return e.str(`INSERT INTO legal_sources (title, url, mark, kind, check_mode, check_url, interval_months)
		VALUES ($1, $2, 'G', 'gesetz', 'auto', $2, 1) RETURNING id::text`, title+" "+e.sfx, "https://www.gesetze-im-internet.de/"+slug+"/")
}

func (e *legalEnv) editorUser(name string) string {
	e.h.users = users.NewService(users.NewRepository(e.pool), "test-secret", 1)
	uid := e.person(name, "legal.edit")
	e.warm()
	return uid
}

// save speichert die Quelle wie das Formular, mit anderem „Ausgabe / Stand“.
func (e *legalEnv) save(editor, id, edition string) {
	e.t.Helper()
	form := url.Values{}
	var title, link, mark, kind, mode string
	e.must(e.pool.QueryRow(e.ctx, `SELECT title, url, mark, kind, check_mode FROM legal_sources WHERE id = $1::uuid`, id).
		Scan(&title, &link, &mark, &kind, &mode))
	form.Set("title", title)
	form.Set("url", link)
	form.Set("mark", mark)
	form.Set("kind", kind)
	form.Set("check_mode", mode)
	form.Set("edition", edition)
	w := e.serve("/rechtsquellen/{id}", http.HandlerFunc(e.h.LegalSaveWeb), e.req("POST", "/rechtsquellen/"+id, editor, form))
	if w.Code != http.StatusSeeOther {
		e.t.Errorf("speichern: HTTP %d", w.Code)
	}
}

// waitBlocked wartet, bis eine Anweisung dieser Datenbank an einer Sperre hängt.
func (e *legalEnv) waitBlocked(done <-chan struct{}) {
	e.t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if e.n(`SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'`) > 0 {
			return
		}
		select {
		case <-done:
			return
		default:
		}
	}
	e.t.Fatal("keine wartende Anweisung")
}

func TestLegalHandEditRestartsCheck(t *testing.T) {
	e := newLegalEnv(t)
	editor := e.editorUser("lhed")
	auto := e.autoSource("LU Stand", "hand_"+e.sfx)
	manual := e.str(`INSERT INTO legal_sources (title, mark, kind, checked_at) VALUES ($1, 'S', 'praxis', now()) RETURNING id::text`, "LU Hand "+e.sfx)
	e.exec(`UPDATE legal_sources SET edition = 'A', seen_state = 'A', checked_at = now(), tried_at = now(), failed_since = now() WHERE id = $1::uuid`, auto)
	e.save(editor, auto, "B")
	e.save(editor, manual, "B")
	if n := e.n(`SELECT count(*) FROM legal_sources WHERE id = $1::uuid AND checked_at IS NULL AND tried_at IS NULL AND failed_since IS NULL AND seen_state = 'A'`, auto); n != 1 {
		t.Error("alter Prüfzeitpunkt oder Fehler bleibt nach Handänderung des Stands")
	}
	if n := e.n(`SELECT count(*) FROM legal_sources WHERE id = $1::uuid AND checked_at IS NOT NULL`, manual); n != 1 {
		t.Error("Prüfung von Hand verloren")
	}
}

func TestLegalSaveClosesConcurrentFind(t *testing.T) {
	e := newLegalEnv(t)
	editor := e.editorUser("lcon")
	id := e.autoSource("LU Lauf", "lauf_"+e.sfx)
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer tx.Rollback(context.Background())
	// wie der Prüflauf: Quelle sperren, Fund anlegen
	_, err = tx.Exec(e.ctx, `SELECT 1 FROM legal_sources WHERE id = $1::uuid FOR UPDATE`, id)
	e.must(err)
	_, err = tx.Exec(e.ctx, `INSERT INTO legal_proposals (source_id, kind, origin, title, new_state) VALUES ($1::uuid, 'change', 'check', $2, 'neu')`,
		id, "LU Lauf "+e.sfx)
	e.must(err)
	done := make(chan struct{})
	go func() { defer close(done); e.save(editor, id, "von Hand") }()
	e.waitBlocked(done)
	e.must(tx.Commit(e.ctx))
	<-done
	if e.open("LU Lauf "+e.sfx) != "" {
		t.Error("während des Speicherns angelegter Fund bleibt offen")
	}
}

func TestLegalStaleFetchDiscarded(t *testing.T) {
	e := newLegalEnv(t)
	editor := e.editorUser("lsta")
	slug := "0alt_" + e.sfx
	id := e.autoSource("LU Alt", slug)
	e.exec(`UPDATE legal_sources SET edition = 'Stand 1', seen_state = 'Stand 1' WHERE id = $1::uuid`, id)
	e.states[slug] = "Stand 2"
	transport := e.h.legalTransport
	e.h.legalTransport = legalRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/"+slug+"/xml.zip" {
			e.save(editor, id, "Stand 2 laut Blatt")
		}
		return transport.RoundTrip(r)
	})
	e.must(e.h.runLegalChecks(e.ctx, time.Now()))
	if n := e.n(`SELECT count(*) FROM legal_sources WHERE id = $1::uuid AND checked_at IS NULL AND tried_at IS NULL`, id); n != 1 {
		t.Error("Ergebnis eines vor dem Speichern gestarteten Abrufs übernommen")
	}
	if e.open("LU Alt "+e.sfx) != "" {
		t.Error("Fund aus überholtem Abruf")
	}
}

func (e *legalEnv) shipped(key, title, edition string) legalShipped {
	return legalShipped{Key: key + "-" + e.sfx, Rev: 1, Title: title + " " + e.sfx, Citation: "Fundstelle", URL: "https://example.org/" + key,
		Edition: edition, Retrieved: "2026-12-14", Mark: "S", Kind: "praxis"}
}

func (e *legalEnv) syncShipped(list ...legalShipped) {
	e.t.Helper()
	e.h.legalShippedList = list
	e.must(e.h.legalSyncShipped(e.ctx))
}

func TestLegalShippedKeepsConcurrentDecision(t *testing.T) {
	e := newLegalEnv(t)
	a := e.shipped("z", "LU Zugleich", "Ausgabe 1")
	e.syncShipped(a)
	prop := e.open(a.Title)
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer tx.Rollback(context.Background())
	_, err = tx.Exec(e.ctx, `UPDATE legal_proposals SET status = 'rejected', decided_at = now() WHERE id = $1::uuid`, prop)
	e.must(err)
	a.Rev, a.Edition = 2, "Ausgabe 2"
	e.h.legalShippedList = []legalShipped{a}
	done := make(chan struct{})
	var syncErr error
	go func() { defer close(done); syncErr = e.h.legalSyncShipped(context.Background()) }()
	e.waitBlocked(done)
	e.must(tx.Commit(e.ctx))
	<-done
	e.must(syncErr)
	if e.open(a.Title) != "" {
		t.Error("gleichzeitig Verworfenes erneut angeboten")
	}
}

func TestLegalAcceptClosesOtherProposals(t *testing.T) {
	e := newLegalEnv(t)
	editor := e.person("loth", "legal.edit")
	setup := func(key, citation string) (legalShipped, string, string, string) {
		a := e.shipped(key, "LU "+key, "Ausgabe 1")
		a.Auto, a.URL = true, "https://www.gesetze-im-internet.de/"+key+"_"+e.sfx+"/"
		e.syncShipped(a)
		e.must(e.h.legalDecide(e.ctx, e.open(a.Title), true, editor))
		id := e.str(`SELECT id::text FROM legal_sources WHERE key = $1`, a.Key)
		a.Rev, a.Edition, a.Citation = 2, "Ausgabe 2", citation
		e.syncShipped(a)
		update := e.open(a.Title)
		check := e.str(`INSERT INTO legal_proposals (source_id, kind, origin, title, old_state, new_state)
			VALUES ($1::uuid, 'change', 'check', $2, 'Ausgabe 1', 'Ausgabe 3') RETURNING id::text`, id, a.Title)
		return a, id, update, check
	}
	status := func(id string) string { return e.str(`SELECT status FROM legal_proposals WHERE id = $1::uuid`, id) }
	edition := func(id string) string { return e.str(`SELECT edition FROM legal_sources WHERE id = $1::uuid`, id) }

	// Stand der Quelle übernommen: der ältere Stand aus dem Update darf ihn nicht überschreiben.
	a, id, update, check := setup("nur", "Fundstelle")
	e.must(e.h.legalDecide(e.ctx, check, true, editor))
	if status(update) != "superseded" || e.open(a.Title) != "" {
		t.Errorf("Vorschlag aus dem Update bleibt offen: %s", status(update))
	}

	// Bringt das Update mehr als den Stand, bleibt das angeboten – mit dem bestätigten Stand.
	a, id, update, check = setup("mehr", "Neue Fundstelle")
	e.must(e.h.legalDecide(e.ctx, check, true, editor))
	next := e.open(a.Title)
	if status(update) != "superseded" || next == "" {
		t.Fatalf("Fundstelle aus dem Update verloren oder alter Vorschlag offen: %s %q", status(update), next)
	}
	e.must(e.h.legalDecide(e.ctx, next, true, editor))
	if got := e.str(`SELECT edition || '|' || citation FROM legal_sources WHERE id = $1::uuid`, id); got != "Ausgabe 3|Neue Fundstelle" {
		t.Errorf("übernommen: %s", got)
	}

	// Bestätigt der Fund denselben Stand wie das Update, bietet dieses nichts mehr an.
	a, id, update, check = setup("gleich", "Fundstelle")
	e.exec(`UPDATE legal_proposals SET new_state = 'Ausgabe 2' WHERE id = $1::uuid`, check)
	e.must(e.h.legalDecide(e.ctx, check, true, editor))
	if status(update) != "superseded" || e.open(a.Title) != "" {
		t.Errorf("gleicher Stand aus dem Update bleibt offen: %s", status(update))
	}

	// Umgekehrt: Vorschlag aus dem Update übernommen, der Fund ist zu; die Quelle wird neu geprüft.
	a, id, update, check = setup("rueck", "Fundstelle")
	e.exec(`UPDATE legal_sources SET tried_at = now(), checked_at = now() WHERE id = $1::uuid`, id)
	e.must(e.h.legalDecide(e.ctx, update, true, editor))
	if status(check) != "superseded" || edition(id) != "Ausgabe 2" {
		t.Errorf("Fund bleibt offen: %s, %s", status(check), edition(id))
	}
	if n := e.n(`SELECT count(*) FROM legal_sources WHERE id = $1::uuid AND tried_at IS NULL AND checked_at IS NULL`, id); n != 1 {
		t.Error("Quelle wird nach verworfenem Fund nicht neu geprüft")
	}
}

func TestLegalSwitchedOffWritesNothing(t *testing.T) {
	e := newLegalEnv(t)
	slug := "0aus_" + e.sfx
	id := e.autoSource("LU Aus", slug)
	e.states[slug] = "Stand 1"
	untouched := func() bool {
		return e.n(`SELECT count(*) FROM legal_sources WHERE id = $1::uuid AND tried_at IS NULL AND failed_since IS NULL`, id) == 1
	}

	// schon ausgeschaltet bzw. Wartung: auch der erste Abruf startet nicht
	e.must(e.h.setAppSetting(e.ctx, keyLegalAuto, "0"))
	e.must(e.h.runLegalChecks(e.ctx, time.Now()))
	e.must(e.h.setAppSetting(e.ctx, keyLegalAuto, "1"))
	e.h.mlock.locked = true
	e.must(e.h.runLegalChecks(e.ctx, time.Now()))
	e.h.mlock.locked = false
	if len(e.calls) != 0 || !untouched() {
		t.Errorf("trotz Abschaltung/Wartung abgerufen: %d", len(e.calls))
	}

	// während des Abrufs ausgeschaltet: nichts mehr schreiben
	transport := e.h.legalTransport
	e.h.legalTransport = legalRoundTrip(func(r *http.Request) (*http.Response, error) {
		e.must(e.h.setAppSetting(e.ctx, keyLegalAuto, "0"))
		return transport.RoundTrip(r)
	})
	e.must(e.h.runLegalChecks(e.ctx, time.Now()))
	if len(e.calls) != 1 || !untouched() {
		t.Errorf("nach dem Ausschalten geschrieben (%d Abrufe)", len(e.calls))
	}
}

func TestLegalReplacedNotOfferedAgain(t *testing.T) {
	e := newLegalEnv(t)
	editor := e.person("lrep", "legal.edit")
	a := e.shipped("alt", "LU Alte", "Ausgabe 1")
	e.syncShipped(a)
	e.must(e.h.legalDecide(e.ctx, e.open(a.Title), true, editor))
	c := e.shipped("nachf", "LU Nachfolger", "Ausgabe 1")
	c.Replaces = a.Key
	e.syncShipped(a, c)
	e.must(e.h.legalDecide(e.ctx, e.open(c.Title), true, editor))
	a.Rev, a.Edition = 2, "Ausgabe 2"
	e.syncShipped(a, c)
	if e.open(a.Title) != "" {
		t.Error("ersetzte Vorschrift erneut vorgeschlagen")
	}
	// eine weitere Nachfolgerin der schon ersetzten ist nur noch „neu“
	d := e.shipped("noch", "LU Weitere", "Ausgabe 1")
	d.Replaces = a.Key
	e.syncShipped(a, c, d)
	if got := e.str(`SELECT kind FROM legal_proposals WHERE title = $1 AND status = 'open'`, d.Title); got != "new" {
		t.Errorf("Art: %s", got)
	}
}

func TestLegalCatalogCorrectionOffered(t *testing.T) {
	e := newLegalEnv(t)
	editor := e.person("lcor", "legal.edit")
	for i, change := range []func(*legalShipped){
		func(x *legalShipped) { x.Title = "LU berichtigt " + e.sfx },
		func(x *legalShipped) { x.Mark = "U" },
		func(x *legalShipped) { x.Kind = "verwaltung" },
	} {
		a := e.shipped([]string{"t", "m", "k"}[i], "LU Korrektur "+[]string{"t", "m", "k"}[i], "Ausgabe 1")
		e.syncShipped(a)
		e.must(e.h.legalDecide(e.ctx, e.open(a.Title), true, editor))
		a.Rev = 2
		change(&a)
		e.syncShipped(a)
		prop := e.open(a.Title)
		if prop == "" {
			t.Errorf("Korrektur %d nicht vorgeschlagen", i)
			continue
		}
		e.must(e.h.legalDecide(e.ctx, prop, true, editor))
		if got := e.str(`SELECT title || '|' || mark || '|' || kind FROM legal_sources WHERE key = $1`, a.Key); got != a.Title+"|"+a.Mark+"|"+a.Kind {
			t.Errorf("Korrektur %d: %s", i, got)
		}
	}
}

// Beginnt die Abschaltung, während das Ergebnis auf die Quellensperre wartet, wird nichts geschrieben.
func TestLegalSwitchedOffWhileWaiting(t *testing.T) {
	e := newLegalEnv(t)
	slug := "0warte_" + e.sfx
	id := e.autoSource("LU Warte", slug)
	e.states[slug] = "Stand 1"
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer tx.Rollback(context.Background())
	_, err = tx.Exec(e.ctx, `SELECT 1 FROM legal_sources WHERE id = $1::uuid FOR UPDATE`, id)
	e.must(err)
	done := make(chan struct{})
	var runErr error
	go func() { defer close(done); runErr = e.h.runLegalChecks(context.Background(), time.Now()) }()
	e.waitBlocked(done)
	e.must(e.h.setAppSetting(e.ctx, keyLegalAuto, "0"))
	e.must(tx.Commit(e.ctx))
	<-done
	e.must(runErr)
	if n := e.n(`SELECT count(*) FROM legal_sources WHERE id = $1::uuid AND tried_at IS NULL`, id); n != 1 {
		t.Error("nach dem Ausschalten noch geschrieben")
	}
}
