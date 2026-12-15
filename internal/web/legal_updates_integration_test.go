//go:build integration

// Aktualisierung der Vorschriften (Migration 310) gegen die Datenbank. Kein Netzabruf: eine
// Attrappe antwortet anstelle von gesetze-im-internet.de.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run Legal ./internal/web/
package web

import (
	"context"
	"errors"
	"html"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"pdh/internal/core/users"
)

type legalEnv struct {
	*srEnv
	states map[string]string // Kürzel → Stand; fehlt = HTTP 404
	calls  []string
	msgs   map[string][]string // Empfänger → Meldungen
}

func newLegalEnv(t *testing.T) *legalEnv {
	s := newSREnv(t)
	e := &legalEnv{srEnv: s, states: map[string]string{}, msgs: map[string][]string{}}
	pause := legalFetchPause
	legalFetchPause = 0
	e.h.legalTransport = legalRoundTrip(func(r *http.Request) (*http.Response, error) {
		slug := strings.Split(r.URL.Path, "/")[1]
		e.calls = append(e.calls, slug)
		state, ok := e.states[slug]
		if !ok {
			return nil, errors.New("keine Verbindung")
		}
		return legalReply(200, giiZip(t, "1", "Stand", state)), nil
	})
	e.h.legalNotifyHook = func(uid, body string) { e.msgs[uid] = append(e.msgs[uid], body) }
	e.h.legalShippedList = []legalShipped{}
	t.Cleanup(func() {
		legalFetchPause = pause
		bg := context.Background()
		like := "%" + e.sfx + "%"
		_, _ = e.pool.Exec(bg, `DELETE FROM record_history WHERE ref_type = 'legal_source' AND message LIKE $1`, like)
		_, _ = e.pool.Exec(bg, `DELETE FROM legal_proposals WHERE title LIKE $1`, like)
		_, _ = e.pool.Exec(bg, `DELETE FROM legal_sources WHERE title LIKE $1`, like)
		_, _ = e.pool.Exec(bg, `DELETE FROM legal_shipped WHERE key LIKE $1`, like)
		// Startbestand: Prüfspuren dieses Laufs zurücknehmen
		_, _ = e.pool.Exec(bg, `UPDATE legal_sources SET tried_at = NULL, failed_since = NULL, checked_at = NULL, reminded_on = NULL,
			seen_state = '', edition = '' WHERE key IS NOT NULL`)
		_, _ = e.pool.Exec(bg, `DELETE FROM app_settings WHERE key = $1`, keyLegalAuto)
	})
	return e
}

func (e *legalEnv) str(sql string, args ...any) (s string) {
	e.t.Helper()
	e.must(e.pool.QueryRow(e.ctx, sql, args...).Scan(&s))
	return s
}

func (e *legalEnv) n(sql string, args ...any) (n int) {
	e.t.Helper()
	e.must(e.pool.QueryRow(e.ctx, sql, args...).Scan(&n))
	return n
}

// open: offener Vorschlag zum Titel.
func (e *legalEnv) open(title string) string {
	e.t.Helper()
	return e.str(`SELECT COALESCE((SELECT id::text FROM legal_proposals WHERE title = $1 AND status = 'open' LIMIT 1), '')`, title)
}

func (e *legalEnv) got(uid, part string) (n int) {
	for _, m := range e.msgs[uid] {
		if strings.Contains(m, part) {
			n++
		}
	}
	return n
}

func TestLegalUpdatesMigration(t *testing.T) {
	e := newLegalEnv(t)
	if n := e.n(`SELECT count(*) FROM legal_sources WHERE key IS NOT NULL AND url LIKE 'https://www.gesetze-im-internet.de/%'
		AND (check_mode <> 'auto' OR check_url <> url OR interval_months <> 1)`); n != 0 {
		t.Errorf("%d Gesetze des Startbestands nicht automatisch", n)
	}
	if n := e.n(`SELECT count(*) FROM legal_sources WHERE key IS NOT NULL AND url NOT LIKE 'https://www.gesetze-im-internet.de/%'
		AND (check_mode <> 'manual' OR interval_months <> 12)`); n != 0 {
		t.Errorf("%d fremde Quellen nicht auf Prüfung von Hand", n)
	}
}

func TestLegalShippedProposals(t *testing.T) {
	e := newLegalEnv(t)
	editor := e.person("lued", "legal.edit")
	title := func(x string) string { return "LU " + x + " " + e.sfx }
	entry := func(key, name, edition string) legalShipped {
		return legalShipped{Key: key + "-" + e.sfx, Rev: 1, Title: title(name), Citation: "Fundstelle", URL: "https://example.org/" + key,
			Edition: edition, Retrieved: "2026-12-14", Mark: "S", Kind: "praxis"}
	}
	a, b := entry("a", "A", "Ausgabe 1"), entry("b", "B", "Ausgabe 1")
	sync := func(list ...legalShipped) {
		e.t.Helper()
		e.h.legalShippedList = list
		e.must(e.h.legalSyncShipped(e.ctx))
	}
	decide := func(name string, accept bool) {
		e.t.Helper()
		id := e.open(title(name))
		if id == "" {
			e.t.Fatalf("%s: kein offener Vorschlag", name)
		}
		e.must(e.h.legalDecide(e.ctx, id, accept, editor))
	}
	sync(a, b)
	sync(a, b)
	if n := e.n(`SELECT count(*) FROM legal_proposals WHERE title LIKE '%' || $1 AND kind = 'new' AND status = 'open'`, e.sfx); n != 2 {
		t.Fatalf("neue Vorschläge: %d statt 2", n)
	}
	if n := e.n(`SELECT count(*) FROM legal_sources WHERE title LIKE '%' || $1`, e.sfx); n != 0 {
		t.Fatalf("ohne Bestätigung übernommen: %d", n)
	}
	decide("A", true)
	decide("B", false)
	id := e.str(`SELECT id::text FROM legal_sources WHERE title = $1`, title("A"))
	if got := e.str(`SELECT edition || '|' || mark || '|' || check_mode FROM legal_sources WHERE id = $1::uuid`, id); got != "Ausgabe 1|S|manual" {
		t.Errorf("übernommen: %s", got)
	}
	if err := e.h.legalDecide(e.ctx, e.str(`SELECT id::text FROM legal_proposals WHERE title = $1`, title("B")), true, editor); err == nil {
		t.Error("zweimal entschieden")
	}

	// Verworfenes kommt auch mit neuer Fassung nicht wieder.
	b.Rev, b.Edition = 2, "Ausgabe 2"
	sync(a, b)
	if e.open(title("B")) != "" {
		t.Error("verworfene Vorschrift erneut angeboten")
	}

	// Neue Ausgabe: Vorschlag, Eintrag bleibt; unverändert übernommen.
	a.Rev, a.Edition, a.Citation = 2, "Ausgabe 2", "Neue Fundstelle"
	sync(a)
	if got := e.str(`SELECT edition FROM legal_sources WHERE id = $1::uuid`, id); got != "Ausgabe 1" {
		t.Errorf("ohne Bestätigung geändert: %s", got)
	}
	decide("A", true)
	if got := e.str(`SELECT edition || '|' || citation FROM legal_sources WHERE id = $1::uuid`, id); got != "Ausgabe 2|Neue Fundstelle" {
		t.Errorf("Änderung: %s", got)
	}

	// Von Hand geändert: nur der Stand kommt dazu.
	e.exec(`UPDATE legal_sources SET citation = 'Unsere Notiz', hand_edited = TRUE WHERE id = $1::uuid`, id)
	a.Rev, a.Edition = 3, "Ausgabe 3"
	sync(a)
	decide("A", true)
	if got := e.str(`SELECT edition || '|' || citation FROM legal_sources WHERE id = $1::uuid`, id); got != "Ausgabe 3|Unsere Notiz" {
		t.Errorf("von Hand geändert: %s", got)
	}

	// Neue Fassung bei offenem Vorschlag: neue Kennung, die alte Seite bestätigt nichts mehr.
	a.Rev, a.Edition = 4, "Ausgabe 4"
	sync(a)
	stale := e.open(title("A"))
	a.Rev, a.Edition = 5, "Ausgabe 5"
	sync(a)
	if next := e.open(title("A")); next == "" || next == stale {
		t.Errorf("Vorschlag nicht ersetzt: %q → %q", stale, next)
	}
	if err := e.h.legalDecide(e.ctx, stale, true, editor); err == nil {
		t.Error("überholten Vorschlag übernommen")
	}
	// Entspricht die Fassung wieder dem Eintrag, ist nichts mehr offen.
	a.Rev, a.Edition = 6, "Ausgabe 3"
	sync(a)
	if e.open(title("A")) != "" {
		t.Error("überholter Vorschlag bleibt offen")
	}

	// Dasselbe bei einer noch nicht angenommenen neuen Vorschrift.
	d := entry("d", "D", "Ausgabe 1")
	sync(a, d)
	stale = e.open(title("D"))
	d.Rev, d.Edition = 2, "Ausgabe 2"
	sync(a, d)
	if next := e.open(title("D")); next == "" || next == stale {
		t.Errorf("neuer Vorschlag nicht ersetzt: %q → %q", stale, next)
	}

	// Ersetzt: neuer Eintrag, der alte verweist darauf und wird nicht mehr geprüft.
	c := entry("c", "C", "Ausgabe 1")
	c.Replaces = a.Key
	sync(a, c)
	if got := e.str(`SELECT kind FROM legal_proposals WHERE title = $1 AND status = 'open'`, title("C")); got != "replaced" {
		t.Fatalf("Art: %s", got)
	}
	decide("C", true)
	if n := e.n(`SELECT count(*) FROM legal_sources o JOIN legal_sources n ON n.id = o.replaced_by WHERE o.id = $1::uuid AND n.title = $2`, id, title("C")); n != 1 {
		t.Error("alte Vorschrift nicht als ersetzt gekennzeichnet")
	}

	// Gelöschtes wird nicht wiederbelebt.
	e.exec(`DELETE FROM legal_sources WHERE id = $1::uuid`, id)
	a.Rev, a.Edition = 7, "Ausgabe 7"
	sync(a, c)
	if e.open(title("A")) != "" {
		t.Error("gelöschte Vorschrift erneut angeboten")
	}
	if n := e.n(`SELECT count(*) FROM record_history WHERE ref_type = 'legal_source' AND created_by = $1::uuid AND message LIKE '%' || $2`, editor, e.sfx); n != 5 {
		t.Errorf("Verlauf: %d Einträge statt 5", n)
	}
}

func TestLegalAutomaticCheck(t *testing.T) {
	e := newLegalEnv(t)
	editor := e.person("lace", "legal.edit")
	boss := e.person("lacb", "legal.admin")
	slug := "muster_" + e.sfx
	title := "LU Gesetz " + e.sfx
	link := "https://www.gesetze-im-internet.de/" + slug + "/"
	id := e.str(`INSERT INTO legal_sources (title, url, mark, kind, check_mode, check_url, interval_months, responsible_id)
		VALUES ($1, $2, 'G', 'gesetz', 'auto', $2, 1, $3::uuid) RETURNING id::text`, title, link, editor)
	e.states[slug] = "Stand 1"
	now := time.Now()
	run := func(after time.Duration) {
		e.t.Helper()
		now = now.Add(after)
		e.must(e.h.runLegalUpdates(e.ctx, now))
	}
	const month = 32 * 24 * time.Hour
	mine := func() (n int) {
		for _, c := range e.calls {
			if c == slug {
				n++
			}
		}
		return n
	}
	col := func(c string) string {
		e.t.Helper()
		return e.str(`SELECT COALESCE(`+c+`::text, '') FROM legal_sources WHERE id = $1::uuid`, id)
	}

	run(0)
	if col("edition") != "" || col("seen_state") != "Stand 1" || col("checked_at") == "" || e.open(title) != "" {
		t.Fatalf("Ausgangsstand: %q %q", col("edition"), col("seen_state"))
	}
	run(time.Hour) // noch nicht fällig
	if mine() != 1 {
		t.Fatalf("Abrufe: %d statt 1", mine())
	}

	e.states[slug] = "Stand 2"
	run(month)
	prop := e.open(title)
	if prop == "" || col("edition") != "" {
		t.Fatalf("Änderung nur vormerken: %q %q", prop, col("edition"))
	}
	run(month)
	if n := e.n(`SELECT count(*) FROM legal_proposals WHERE title = $1`, title); n != 1 || e.got(editor, title+" – geändert") != 1 || e.got(boss, title) != 0 {
		t.Errorf("Wiederholung: %d Vorschläge, %d Meldungen", n, e.got(editor, title))
	}
	e.must(e.h.legalDecide(e.ctx, prop, true, editor))
	if col("edition") != "Stand 2" || col("seen_state") != "Stand 2" {
		t.Errorf("übernommen: %q %q", col("edition"), col("seen_state"))
	}

	e.states[slug] = "Stand 3"
	run(month)
	e.must(e.h.legalDecide(e.ctx, e.open(title), false, editor))
	run(month)
	if e.open(title) != "" || col("edition") != "Stand 2" {
		t.Errorf("verworfen: erneut gemeldet oder geändert (%q)", col("edition"))
	}

	// Abruf schlägt fehl: Stand bleibt, „nicht prüfbar seit“; nächster Versuch nach einem Tag.
	delete(e.states, slug)
	run(month)
	since := col("failed_since")
	if since == "" || col("edition") != "Stand 2" {
		t.Fatalf("Fehlschlag: %q %q", since, col("edition"))
	}
	before := mine()
	run(time.Hour)
	run(24 * time.Hour)
	if mine() != before+1 || col("failed_since") != since {
		t.Errorf("erneuter Versuch: %d Abrufe, seit %q", mine()-before, col("failed_since"))
	}
	e.states[slug] = "Stand 3"
	run(24 * time.Hour)
	if col("failed_since") != "" || e.open(title) != "" {
		t.Errorf("wieder erreichbar: %q", col("failed_since"))
	}

	// Ausgeschaltet und während der Wartung wird nichts abgerufen.
	e.states[slug] = "Stand 4"
	e.must(e.h.setAppSetting(e.ctx, keyLegalAuto, "0"))
	before = len(e.calls)
	run(month)
	e.must(e.h.setAppSetting(e.ctx, keyLegalAuto, "1"))
	e.h.mlock.locked = true
	run(month)
	e.h.mlock.locked = false
	if len(e.calls) != before || e.open(title) != "" {
		t.Errorf("trotz Abschaltung/Wartung abgerufen: %d", len(e.calls)-before)
	}
}

func TestLegalStopsWhenSwitchedOff(t *testing.T) {
	e := newLegalEnv(t)
	for _, n := range []string{"eins", "zwei"} {
		link := "https://www.gesetze-im-internet.de/" + n + "_" + e.sfx + "/"
		e.exec(`INSERT INTO legal_sources (title, url, mark, kind, check_mode, check_url, interval_months)
			VALUES ($1, $2, 'G', 'gesetz', 'auto', $2, 1)`, "LU "+n+" "+e.sfx, link)
	}
	transport := e.h.legalTransport
	e.h.legalTransport = legalRoundTrip(func(r *http.Request) (*http.Response, error) {
		e.must(e.h.setAppSetting(e.ctx, keyLegalAuto, "0"))
		return transport.RoundTrip(r)
	})
	e.must(e.h.runLegalUpdates(e.ctx, time.Now()))
	if len(e.calls) != 1 {
		t.Errorf("nach dem Ausschalten weiter abgerufen: %d Abrufe", len(e.calls))
	}
}

func TestLegalReminder(t *testing.T) {
	e := newLegalEnv(t)
	resp := e.person("lrre", "legal.view")
	boss := e.person("lrbo", "legal.admin")
	add := func(name, who string) string {
		return e.str(`INSERT INTO legal_sources (title, mark, kind, retrieved_on, responsible_id)
			VALUES ($1, 'S', 'praxis', '2020-01-15', NULLIF($2, '')::uuid) RETURNING id::text`, name+" "+e.sfx, who)
	}
	mine := add("LU Mit", resp)
	add("LU Ohne", "")
	e.must(e.h.runLegalUpdates(e.ctx, time.Now()))
	e.must(e.h.runLegalUpdates(e.ctx, time.Now()))
	if e.got(resp, "LU Mit "+e.sfx) != 1 || e.got(boss, "LU Ohne "+e.sfx) != 1 || e.got(boss, "LU Mit "+e.sfx) != 0 {
		t.Errorf("Erinnerungen: verantwortlich %d, Bereichsadministrator %d", e.got(resp, "LU Mit "+e.sfx), e.got(boss, "LU Ohne "+e.sfx))
	}
	// geprüft: erst zur nächsten Fälligkeit wieder
	e.exec(`UPDATE legal_sources SET checked_at = now(), reminded_on = NULL WHERE id = $1::uuid`, mine)
	e.must(e.h.runLegalUpdates(e.ctx, time.Now()))
	if e.got(resp, "LU Mit "+e.sfx) != 1 {
		t.Error("nach der Prüfung erneut erinnert")
	}
	e.must(e.h.runLegalUpdates(e.ctx, time.Now().AddDate(1, 0, 2)))
	if e.got(resp, "LU Mit "+e.sfx) != 2 {
		t.Error("zur nächsten Fälligkeit nicht erinnert")
	}
}

func TestLegalUpdatePages(t *testing.T) {
	e := newLegalEnv(t)
	e.inRepoRoot()
	e.h.users = users.NewService(users.NewRepository(e.pool), "test-secret", 1)
	reader := e.person("lpre", "legal.view")
	editor := e.person("lped", "legal.edit")
	boss := e.person("lpbo", "legal.admin")
	e.warm()

	title := "LU Seite " + e.sfx
	call := func(uid, pattern, path string, fn http.HandlerFunc, form url.Values) (int, string) {
		method := "POST"
		if form == nil {
			method = "GET"
		}
		w := e.serve(pattern, fn, e.req(method, path, uid, form))
		return w.Code, html.UnescapeString(w.Body.String())
	}
	form := url.Values{"title": {title}, "url": {"https://publikationen.dguv.de/x"}, "mark": {"S"}, "kind": {"praxis"},
		"check_mode": {"auto"}, "edition": {"Ausgabe 1"}, "responsible_id": {reader}}
	if code, body := call(editor, "/rechtsquellen", "/rechtsquellen", e.h.LegalSaveWeb, form); code != http.StatusBadRequest || !strings.Contains(body, "gesetze-im-internet.de") {
		t.Errorf("automatisch bei fremder Stelle: HTTP %d", code)
	}
	form.Set("check_mode", "manual")
	form.Set("interval_months", "6")
	if code, body := call(editor, "/rechtsquellen", "/rechtsquellen", e.h.LegalSaveWeb, form); code != http.StatusSeeOther {
		t.Fatalf("anlegen: HTTP %d %.600s", code, body)
	}
	id := e.str(`SELECT id::text FROM legal_sources WHERE title = $1`, title)
	form.Set("edition", "Ausgabe 2")
	if code, body := call(editor, "/rechtsquellen/{id}", "/rechtsquellen/"+id, e.h.LegalSaveWeb, form); code != http.StatusSeeOther {
		t.Fatalf("ändern: HTTP %d %.600s", code, body)
	}
	if got := e.str(`SELECT edition || '|' || interval_months || '|' || responsible_id::text || '|' || hand_edited FROM legal_sources WHERE id = $1::uuid`, id); got != "Ausgabe 2|6|"+reader+"|true" {
		t.Errorf("gespeichert: %s", got)
	}

	if code, _ := call(reader, "/rechtsquellen/{id}/geprueft", "/rechtsquellen/"+id+"/geprueft", e.h.LegalCheckedWeb, url.Values{}); code != http.StatusForbidden {
		t.Errorf("geprüft ohne Recht: HTTP %d", code)
	}
	if code, _ := call(editor, "/rechtsquellen/{id}/geprueft", "/rechtsquellen/"+id+"/geprueft", e.h.LegalCheckedWeb, url.Values{}); code != http.StatusSeeOther {
		t.Errorf("geprüft: HTTP %d", code)
	}

	// Stand von Hand nachgetragen: der offene Fund dazu ist überholt.
	old := e.str(`INSERT INTO legal_proposals (source_id, kind, origin, title, old_state, new_state, link)
		VALUES ($1::uuid, 'change', 'check', $2, 'Ausgabe 2', 'Ausgabe 2b', 'https://example.org') RETURNING id::text`, id, "LU alt "+e.sfx)
	form.Set("edition", "Ausgabe 2c")
	call(editor, "/rechtsquellen/{id}", "/rechtsquellen/"+id, e.h.LegalSaveWeb, form)
	if got := e.str(`SELECT status FROM legal_proposals WHERE id = $1::uuid`, old); got != "superseded" {
		t.Errorf("Fund nach Handänderung: %s", got)
	}
	// Neue Prüfadresse: noch nicht geprüft.
	form.Set("url", "https://www.gesetze-im-internet.de/neu_"+e.sfx+"/")
	form.Set("check_mode", "auto")
	call(editor, "/rechtsquellen/{id}", "/rechtsquellen/"+id, e.h.LegalSaveWeb, form)
	if n := e.n(`SELECT count(*) FROM legal_sources WHERE id = $1::uuid AND checked_at IS NULL`, id); n != 1 {
		t.Error("nach Wechsel der Prüfadresse noch als geprüft geführt")
	}

	prop := e.str(`INSERT INTO legal_proposals (source_id, kind, origin, title, old_state, new_state, link)
		VALUES ($1::uuid, 'change', 'check', $2, 'Ausgabe 2', 'Ausgabe 3', 'https://example.org') RETURNING id::text`, id, title)
	code, out := call(reader, "/rechtsquellen", "/rechtsquellen", e.h.LegalPage, nil)
	for _, want := range []string{"Ausgabe 3", "Änderung gefunden", "Von Hand geprüft: " + title, "Bearbeitet: " + title} {
		if code != http.StatusOK || !strings.Contains(out, want) {
			t.Errorf("Seite (HTTP %d) ohne %q", code, want)
		}
	}
	accept := "/rechtsquellen/vorschlag/{id}/uebernehmen"
	if code, _ := call(reader, accept, "/rechtsquellen/vorschlag/"+prop+"/uebernehmen", e.h.LegalProposalAcceptWeb, url.Values{}); code != http.StatusForbidden {
		t.Errorf("übernehmen ohne Recht: HTTP %d", code)
	}
	if code, body := call(editor, accept, "/rechtsquellen/vorschlag/"+prop+"/uebernehmen", e.h.LegalProposalAcceptWeb, url.Values{}); code != http.StatusSeeOther {
		t.Fatalf("übernehmen: HTTP %d %.600s", code, body)
	}
	if code, body := call(editor, accept, "/rechtsquellen/vorschlag/"+prop+"/uebernehmen", e.h.LegalProposalAcceptWeb, url.Values{}); code != http.StatusConflict || !strings.Contains(body, "schon entschieden") {
		t.Errorf("zweimal übernehmen: HTTP %d", code)
	}

	if code, _ := call(editor, "/rechtsquellen/pruefung", "/rechtsquellen/pruefung", e.h.LegalAutoWeb, url.Values{"aktiv": {"0"}}); code != http.StatusForbidden {
		t.Errorf("schalten ohne legal.admin: HTTP %d", code)
	}
	if code, _ := call(boss, "/rechtsquellen/pruefung", "/rechtsquellen/pruefung", e.h.LegalAutoWeb, url.Values{"aktiv": {"0"}}); code != http.StatusSeeOther || e.h.legalAutoOn(e.ctx) {
		t.Errorf("ausschalten: HTTP %d", code)
	}
	if _, out := call(reader, "/rechtsquellen", "/rechtsquellen", e.h.LegalPage, nil); !strings.Contains(out, "gesetze-im-internet.de: ausgeschaltet") {
		t.Error("Schalterstand nicht angezeigt")
	}
}
