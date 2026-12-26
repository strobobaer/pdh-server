//go:build integration

// Lesebereich für Rüstzeit, Stillstand, KVP und Projekt (feed_more.go, 0.82.222) gegen die
// Labor-Datenbank: Sicht wie Kurzansicht/Detailseite (fremd = 404), Kommentar schreiben, Archiv,
// Gerätekonto, Projekt ohne Anlage.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run TestFeedMore ./internal/web/
package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"pdh/internal/core/users"
	"pdh/internal/modules/projects"
)

type fmEnv struct {
	*wfEnv
	u                         *users.User
	setupA, setupB            string
	dtA, dtB                  string
	kvpOwn, kvpOther          string
	prjOwn, prjOther, prjNone string
}

func newFMEnv(t *testing.T) *fmEnv {
	e := &fmEnv{wfEnv: newWFEnv(t)}
	e.h.tmpl = loadTestTemplates(t)
	e.h.projects = projects.NewService(projects.NewRepository(e.pool))
	e.u = e.roleUser("fmuser", e.deptA)
	e.grant(e.u.ID, permSetupView, e.deptA, true)
	e.grant(e.u.ID, permDowntimeView, e.deptA, true)
	e.grant(e.u.ID, "infrastructure.view", e.deptA, true) // Anlagen-Kommentar: Recht an der Ziel-Anlage
	e.warm()
	setup := func(infra string) string {
		return e.id(`INSERT INTO setup_times (infrastructure_id, started_at, ended_at, reason_id, origin, status, max_minutes, grace_minutes, created_by, updated_at, note)
			VALUES ($1::uuid, now() - interval '2 hours', now() - interval '1 hour', (SELECT id FROM setup_reasons ORDER BY sort LIMIT 1), 'manual', 'done', 120, 15, $2::uuid, now(), $3)
			RETURNING id::text`, infra, e.other, "Rüstnotiz "+e.sfx)
	}
	e.setupA, e.setupB = setup(e.infraA), setup(e.infraB)
	dt := func(infra string) string {
		return e.id(`INSERT INTO downtimes (infrastructure_id, reason_name, started_at, ended_at, origin, created_by)
			VALUES ($1::uuid, $2, now() - interval '3 hours', now() - interval '2 hours', 'manual', $3::uuid) RETURNING id::text`, infra, "Grund "+e.sfx, e.other)
	}
	e.dtA, e.dtB = dt(e.infraA), dt(e.infraB)
	e.kvpOwn = e.id(`INSERT INTO kvp_ideas (title, submitter_id, created_by) VALUES ($1, $2::uuid, $2::uuid) RETURNING id::text`, "FM KVP eigen "+e.sfx, e.u.ID)
	e.kvpOther = e.id(`INSERT INTO kvp_ideas (title, submitter_id, created_by) VALUES ($1, $2::uuid, $2::uuid) RETURNING id::text`, "FM KVP fremd "+e.sfx, e.other)
	e.prjOwn = e.id(`INSERT INTO projects (name, created_by, responsible_to, infrastructure_id) VALUES ($1, $2::uuid, $3::uuid, $4::uuid) RETURNING id::text`,
		"FM Projekt eigen "+e.sfx, e.other, e.u.ID, e.infraA)
	e.prjNone = e.id(`INSERT INTO projects (name, created_by, responsible_to) VALUES ($1, $2::uuid, $3::uuid) RETURNING id::text`,
		"FM Projekt ohne "+e.sfx, e.other, e.u.ID)
	e.prjOther = e.id(`INSERT INTO projects (name, created_by, infrastructure_id) VALUES ($1, $2::uuid, $3::uuid) RETURNING id::text`,
		"FM Projekt fremd "+e.sfx, e.other, e.infraB)
	t.Cleanup(func() { // vor Benutzern und Anlagen (LIFO)
		bg := context.Background()
		ids := []string{e.setupA, e.setupB, e.dtA, e.dtB, e.kvpOwn, e.kvpOther, e.prjOwn, e.prjOther, e.prjNone}
		_, _ = e.pool.Exec(bg, `DELETE FROM infrastructure_comments WHERE ref_id::text = ANY($1)`, ids)
		_, _ = e.pool.Exec(bg, `DELETE FROM record_history WHERE ref_id::text = ANY($1)`, ids)
		_, _ = e.pool.Exec(bg, `DELETE FROM setup_times WHERE id::text = ANY($1)`, ids)
		_, _ = e.pool.Exec(bg, `DELETE FROM downtimes WHERE id::text = ANY($1)`, ids)
		_, _ = e.pool.Exec(bg, `DELETE FROM kvp_ideas WHERE id::text = ANY($1)`, ids)
		_, _ = e.pool.Exec(bg, `DELETE FROM projects WHERE id::text = ANY($1)`, ids)
	})
	return e
}

func (e *fmEnv) get(u *users.User, kind, id, q string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	feedRouter(e.wfEnv).ServeHTTP(rec, withUser(httptest.NewRequest("GET", "/work/"+kind+"/"+id+"/feed"+q, nil), u))
	return rec
}

func TestFeedMoreSight(t *testing.T) {
	e := newFMEnv(t)
	for _, c := range []struct{ kind, id, want string }{
		{"setup", e.setupA, "Rüstnotiz " + e.sfx},
		{"downtime", e.dtA, "Grund " + e.sfx},
		{"kvp", e.kvpOwn, "KVP-"},
		{"project", e.prjOwn, "Aufgaben"},
	} {
		rec := e.get(e.u, c.kind, c.id, "")
		body := rec.Body.String()
		if rec.Code != http.StatusOK || !strings.Contains(body, "wa-col-msgs") || !strings.Contains(body, c.want) {
			t.Errorf("%s eigen: %d %q fehlt", c.kind, rec.Code, c.want)
		}
		if !strings.Contains(body, `data-wa-feed-kind="`+c.kind+`"`) || !strings.Contains(body, "Neue Meldung") {
			t.Errorf("%s: ohne Art oder ohne „Neue Meldung“", c.kind)
		}
	}
	// fremde Abteilung, fremder Vorschlag/fremdes Projekt, Unbekanntes: 404 ohne Inhalt
	for _, c := range []struct{ kind, id string }{
		{"setup", e.setupB}, {"downtime", e.dtB}, {"kvp", e.kvpOther}, {"project", e.prjOther},
		{"downtime", e.setupA}, {"kvp", e.prjOwn}, {"project", "kein-uuid"},
	} {
		rec := e.get(e.u, c.kind, c.id, "")
		if rec.Code != http.StatusNotFound || strings.Contains(rec.Body.String(), "wa-feed") {
			t.Errorf("%s %s: %d, will 404", c.kind, c.id, rec.Code)
		}
	}
	if rec := e.get(e.u, "setup", e.setupA, "?all=boese"); rec.Code != http.StatusNotFound {
		t.Errorf("?all=boese: %d", rec.Code)
	}
	// ohne Ansichtsrecht der Art: auch die eigene Abteilung ist zu
	none := e.roleUser("fmnone", e.deptA)
	e.warm()
	for _, c := range []struct{ kind, id string }{{"setup", e.setupA}, {"downtime", e.dtA}} {
		if rec := e.get(none, c.kind, c.id, ""); rec.Code != http.StatusNotFound {
			t.Errorf("%s ohne Recht: %d", c.kind, rec.Code)
		}
	}
	// Kurzansicht KVP/Projekt: fremd = 404 wie unbekannt
	for _, c := range []struct {
		fn   http.HandlerFunc
		path string
	}{{e.h.KVPBriefWeb, "/kvp/" + e.kvpOther + "/brief"}, {e.h.ProjectBriefWeb, "/projects/" + e.prjOther + "/brief"}} {
		id := strings.Split(c.path, "/")[2]
		req := withUser(httptest.NewRequest("GET", c.path, nil), e.u)
		req = withChiParam(req, "id", id)
		rec := httptest.NewRecorder()
		c.fn(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s: %d, will 404", c.path, rec.Code)
		}
	}
}

func TestFeedMoreWrite(t *testing.T) {
	e := newFMEnv(t)
	h := feedRouter(e.wfEnv)
	comments := func(id string) int {
		return e.count(`SELECT COUNT(*) FROM infrastructure_comments WHERE ref_id = $1::uuid`, id)
	}
	for _, c := range []struct{ kind, id, ref, infra string }{
		{"setup", e.setupA, "setup", e.infraA},
		{"downtime", e.dtA, "downtime", e.infraA},
		{"project", e.prjOwn, "project", e.infraA},
	} {
		rec := feedPost(h, e.u, c.kind, c.id, feedForm("comment", "Notiz <b>"+c.kind+"</b>"), nil)
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Notiz &lt;b&gt;"+c.kind) {
			t.Fatalf("%s: %d %s", c.kind, rec.Code, rec.Body.String())
		}
		var ref, infra string
		e.must(e.pool.QueryRow(e.ctx, `SELECT ref_type, infrastructure_id::text FROM infrastructure_comments WHERE ref_id = $1::uuid`, c.id).Scan(&ref, &infra))
		if ref != c.ref || infra != c.infra {
			t.Errorf("%s: Bezug %s an %s, will %s an %s", c.kind, ref, infra, c.ref, c.infra)
		}
		// nur Kommentar
		if rec := feedPost(h, e.u, c.kind, c.id, feedForm("action", "x"), nil); rec.Code != http.StatusConflict || comments(c.id) != 1 {
			t.Errorf("%s Maßnahme: %d", c.kind, rec.Code)
		}
	}
	// KVP: in die Kommentare des Vorschlags
	if rec := feedPost(h, e.u, "kvp", e.kvpOwn, feedForm("comment", "KVP-Notiz"), nil); rec.Code != 200 || !strings.Contains(rec.Body.String(), "KVP-Notiz") {
		t.Fatalf("kvp: %d", rec.Code)
	}
	if n := e.count(`SELECT COUNT(*) FROM kvp_comments WHERE idea_id = $1::uuid`, e.kvpOwn); n != 1 {
		t.Errorf("kvp_comments: %d", n)
	}
	// fremd: 404, nichts geschrieben
	for _, c := range []struct{ kind, id string }{{"setup", e.setupB}, {"downtime", e.dtB}, {"project", e.prjOther}, {"kvp", e.kvpOther}} {
		if rec := feedPost(h, e.u, c.kind, c.id, feedForm("comment", "x"), nil); rec.Code != http.StatusNotFound {
			t.Errorf("%s fremd: %d", c.kind, rec.Code)
		}
	}
	if comments(e.setupB)+comments(e.dtB)+comments(e.prjOther) != 0 {
		t.Error("fremd geschrieben")
	}
	// Projekt ohne Anlage: kein Ort für den Kommentar
	rec := e.get(e.u, "project", e.prjNone, "")
	if strings.Contains(rec.Body.String(), "Neue Meldung") || !strings.Contains(rec.Body.String(), "das Projekt hat keine") {
		t.Errorf("Projekt ohne Anlage: %s", rec.Body.String())
	}
	if rec := feedPost(h, e.u, "project", e.prjNone, feedForm("comment", "x"), nil); rec.Code != http.StatusConflict {
		t.Errorf("Projekt ohne Anlage schreiben: %d", rec.Code)
	}
	// archiviert: nur lesen, 423
	e.exec(`UPDATE setup_times SET archived_at = now() WHERE id = $1::uuid`, e.setupA)
	if rec := e.get(e.u, "setup", e.setupA, ""); strings.Contains(rec.Body.String(), "Neue Meldung") {
		t.Error("archiviert: „Neue Meldung“ angeboten")
	}
	if rec := feedPost(h, e.u, "setup", e.setupA, feedForm("comment", "y"), nil); rec.Code != http.StatusLocked || comments(e.setupA) != 1 {
		t.Errorf("archiviert: %d, Kommentare %d", rec.Code, comments(e.setupA))
	}
	// Gerätekonto: nur lesen
	dev := &users.User{ID: e.u.ID, Role: e.u.Role, Username: e.u.Username, IsSystemUser: true}
	if rec := e.get(dev, "downtime", e.dtA, ""); rec.Code != 200 || strings.Contains(rec.Body.String(), "Neue Meldung") {
		t.Errorf("Gerät: %d, Neue Meldung angeboten", rec.Code)
	}
	if rec := feedPost(h, dev, "downtime", e.dtA, feedForm("comment", "z"), nil); rec.Code != http.StatusForbidden || comments(e.dtA) != 1 {
		t.Errorf("Gerät schreibt: %d", rec.Code)
	}
}

func TestFeedMoreColumnsAndMore(t *testing.T) {
	e := newFMEnv(t)
	for i := 0; i < 7; i++ {
		e.exec(`INSERT INTO infrastructure_comments (infrastructure_id, ref_type, ref_id, text, created_by) VALUES ($1::uuid, 'downtime', $2::uuid, $3, $4::uuid)`,
			e.infraA, e.dtA, "DTK"+string(rune('a'+i)), e.other)
	}
	body := e.get(e.u, "downtime", e.dtA, "").Body.String()
	if !strings.Contains(body, `data-wa-all="msgs"`) {
		t.Errorf("Stillstand: „…“ lädt nicht nach (keine Detailseite):\n%s", body)
	}
	if strings.Contains(body, "Stammdaten") {
		t.Error("Stillstand: Taste Stammdaten ohne Detailseite")
	}
	all := e.get(e.u, "downtime", e.dtA, "?all=msgs").Body.String()
	if strings.Count(all, "DTK") != 7 {
		t.Errorf("ganze Spalte: %d Einträge", strings.Count(all, "DTK"))
	}
	// KVP: „…“ führt in die Reiter der Detailseite, Rüstzeit: Verlauf in die Historie
	kv := e.get(e.u, "kvp", e.kvpOwn, "").Body.String()
	if !strings.Contains(kv, `href="/kvp/`+e.kvpOwn+`"`) || strings.Contains(kv, ">Bearbeiten<") {
		t.Errorf("KVP: Stammdaten fehlt oder Bearbeiten angeboten")
	}
	st := e.get(e.u, "setup", e.setupA, "").Body.String()
	if !strings.Contains(st, `href="/setup/`+e.setupA+`"`) {
		t.Errorf("Rüstzeit: Stammdaten fehlt")
	}
	if !strings.Contains(st, "Bearbeiten") || !strings.Contains(st, `disabled aria-disabled="true"`) {
		t.Error("Rüstzeit ohne setup.edit: Bearbeiten nicht grau")
	}
}

// Schreibregeln (Prüfung 0.82.222): Recht an der Ziel-Anlage (W1), geprüfte Anlage unter der Sperre
// (W2), Archiv und Wettläufe (K1), Leitstand-Token, Bau-Sperre, KVP nur über Beteiligung.
func TestFeedMoreWriteRules(t *testing.T) {
	e := newFMEnv(t)
	h := feedRouter(e.wfEnv)
	comments := func(id string) int {
		return e.count(`SELECT COUNT(*) FROM infrastructure_comments WHERE ref_id = $1::uuid`, id)
	}
	defer func() { feedBeforeLock = nil }()

	// W1: Ansichtsrecht der Art ohne „Infrastruktur ansehen“ → nur lesen, Schreiben 403
	noInfra := e.roleUser("fmnoinf", e.deptA)
	e.grant(noInfra.ID, permSetupView, e.deptA, true)
	e.grant(noInfra.ID, permDowntimeView, e.deptA, true)
	e.warm()
	for _, c := range []struct{ kind, id string }{{"setup", e.setupA}, {"downtime", e.dtA}} {
		rec := e.get(noInfra, c.kind, c.id, "")
		if rec.Code != 200 || strings.Contains(rec.Body.String(), "Neue Meldung") || !strings.Contains(rec.Body.String(), "Infrastruktur ansehen") {
			t.Errorf("%s ohne infrastructure.view: %d, Neue Meldung angeboten oder Hinweis fehlt", c.kind, rec.Code)
		}
		if rec := feedPost(h, noInfra, c.kind, c.id, feedForm("comment", "x"), nil); rec.Code != http.StatusForbidden || comments(c.id) != 0 {
			t.Errorf("%s ohne infrastructure.view schreibt: %d, Kommentare %d", c.kind, rec.Code, comments(c.id))
		}
	}
	// infrastructure.view nur in der fremden Abteilung genügt nicht
	e.grant(noInfra.ID, "infrastructure.view", e.deptB, true)
	e.warm()
	if rec := feedPost(h, noInfra, "downtime", e.dtA, feedForm("comment", "x"), nil); rec.Code != http.StatusForbidden || comments(e.dtA) != 0 {
		t.Errorf("infrastructure.view nur fremd: %d", rec.Code)
	}

	// W2: zwischen Prüfung und Sperre an eine andere Anlage gehängt → 409, nichts geschrieben
	infraA2 := e.infra("wfIA2", e.deptA, "")
	feedBeforeLock = func(id string) {
		if id == e.dtA {
			e.exec(`UPDATE downtimes SET infrastructure_id = $1::uuid WHERE id = $2::uuid`, infraA2, e.dtA)
		}
	}
	rec := feedPost(h, e.u, "downtime", e.dtA, feedForm("comment", "Wettlauf"), map[string]string{"HX-Request": "true"})
	feedBeforeLock = nil
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "bitte neu laden") || !strings.Contains(rec.Body.String(), "Wettlauf") || comments(e.dtA) != 0 {
		t.Errorf("umgehängt: %d, Kommentare %d\n%s", rec.Code, comments(e.dtA), rec.Body.String())
	}
	if rec := feedPost(h, e.u, "downtime", e.dtA, feedForm("comment", "Wettlauf"), nil); rec.Code != 200 { // neu geladen: geht an die neue Anlage
		t.Errorf("nach Neuladen: %d", rec.Code)
	}
	var at string
	e.must(e.pool.QueryRow(e.ctx, `SELECT infrastructure_id::text FROM infrastructure_comments WHERE ref_id = $1::uuid`, e.dtA).Scan(&at))
	if at != infraA2 {
		t.Errorf("Kommentar an %s, will %s", at, infraA2)
	}
	e.exec(`DELETE FROM infrastructure_comments WHERE ref_id = $1::uuid`, e.dtA)
	e.exec(`UPDATE downtimes SET infrastructure_id = $1::uuid WHERE id = $2::uuid`, e.infraA, e.dtA)

	// ohne htmx: 409
	feedBeforeLock = func(id string) {
		if id == e.setupA {
			e.exec(`UPDATE setup_times SET infrastructure_id = $1::uuid WHERE id = $2::uuid`, infraA2, e.setupA)
		}
	}
	rec = feedPost(h, e.u, "setup", e.setupA, feedForm("comment", "x"), nil)
	feedBeforeLock = nil
	if rec.Code != http.StatusConflict || comments(e.setupA) != 0 {
		t.Errorf("Rüstzeit umgehängt: %d", rec.Code)
	}
	e.exec(`UPDATE setup_times SET infrastructure_id = $1::uuid WHERE id = $2::uuid`, e.infraA, e.setupA)

	// K1 ohne Sicht: zwischen Prüfung und Sperre in eine fremde Abteilung gehängt → nur die Meldung,
	// kein Inhalt des Datensatzes (htmx) bzw. 403
	moveB := func(id string) {
		if id == e.dtA {
			e.exec(`UPDATE downtimes SET infrastructure_id = $1::uuid WHERE id = $2::uuid`, e.infraB, e.dtA)
		}
	}
	feedBeforeLock = moveB
	rec = feedPost(h, e.u, "downtime", e.dtA, feedForm("comment", "weg"), map[string]string{"HX-Request": "true"})
	feedBeforeLock = nil
	if body := rec.Body.String(); rec.Code != 200 || !strings.Contains(body, "wa-feed-err") || !strings.Contains(body, "Berechtigung") ||
		strings.Contains(body, "Grund "+e.sfx) || strings.Contains(body, "wa-col-msgs") || strings.Contains(body, "weg") || comments(e.dtA) != 0 {
		t.Errorf("ohne Sicht (htmx): %d\n%s", rec.Code, body)
	}
	e.exec(`UPDATE downtimes SET infrastructure_id = $1::uuid WHERE id = $2::uuid`, e.infraA, e.dtA)
	feedBeforeLock = moveB
	rec = feedPost(h, e.u, "downtime", e.dtA, feedForm("comment", "weg"), nil)
	feedBeforeLock = nil
	if rec.Code != http.StatusForbidden || strings.Contains(rec.Body.String(), "Grund "+e.sfx) || comments(e.dtA) != 0 {
		t.Errorf("ohne Sicht: %d %s", rec.Code, rec.Body.String())
	}
	e.exec(`UPDATE downtimes SET infrastructure_id = $1::uuid WHERE id = $2::uuid`, e.infraA, e.dtA)

	// Projekt: Anlage zwischen Prüfung und Sperre entfernt → 409
	feedBeforeLock = func(id string) {
		if id == e.prjOwn {
			e.exec(`UPDATE projects SET infrastructure_id = NULL WHERE id = $1::uuid`, e.prjOwn)
		}
	}
	rec = feedPost(h, e.u, "project", e.prjOwn, feedForm("comment", "x"), nil)
	feedBeforeLock = nil
	if rec.Code != http.StatusConflict || comments(e.prjOwn) != 0 {
		t.Errorf("Projekt ohne Anlage im Wettlauf: %d", rec.Code)
	}
	e.exec(`UPDATE projects SET infrastructure_id = $1::uuid WHERE id = $2::uuid`, e.infraA, e.prjOwn)

	// K1: zwischen Prüfung und Sperre archiviert → 423 (KVP), neuer Stand ohne Eingabeformular
	feedBeforeLock = func(id string) {
		if id == e.kvpOwn {
			e.exec(`UPDATE kvp_ideas SET archived_at = now() WHERE id = $1::uuid`, e.kvpOwn)
		}
	}
	rec = feedPost(h, e.u, "kvp", e.kvpOwn, feedForm("comment", "x"), map[string]string{"HX-Request": "true"})
	feedBeforeLock = nil
	if rec.Code != 200 || strings.Contains(rec.Body.String(), "Neue Meldung") || e.count(`SELECT COUNT(*) FROM kvp_comments WHERE idea_id = $1::uuid`, e.kvpOwn) != 0 {
		t.Errorf("KVP im Wettlauf archiviert: %d\n%s", rec.Code, rec.Body.String())
	}
	if rec := feedPost(h, e.u, "kvp", e.kvpOwn, feedForm("comment", "x"), nil); rec.Code != http.StatusLocked {
		t.Errorf("KVP archiviert: %d", rec.Code)
	}
	e.exec(`UPDATE kvp_ideas SET archived_at = NULL WHERE id = $1::uuid`, e.kvpOwn)
	// Stillstand archiviert: 423
	e.exec(`UPDATE downtimes SET archived_at = now() WHERE id = $1::uuid`, e.dtA)
	if rec := feedPost(h, e.u, "downtime", e.dtA, feedForm("comment", "x"), nil); rec.Code != http.StatusLocked || comments(e.dtA) != 0 {
		t.Errorf("Stillstand archiviert: %d", rec.Code)
	}
	e.exec(`UPDATE downtimes SET archived_at = NULL WHERE id = $1::uuid`, e.dtA)

	// KVP nur über Beteiligung: e.u hat kein kvp.view, ist aber Ideengeber
	if e.h.hasPerm(withUser(httptest.NewRequest("GET", "/", nil), e.u), "kvp.view") {
		t.Fatal("Testaufbau: fmuser hat kvp.view")
	}
	if rec := feedPost(h, e.u, "kvp", e.kvpOwn, feedForm("comment", "beteiligt"), nil); rec.Code != 200 {
		t.Errorf("KVP über Beteiligung: %d", rec.Code)
	}

	// Leitstand-Token: lesen ja, schreiben 403
	e.h.jwtSecret = boardTestSecret
	tok := boardTestToken(t, jwt.MapClaims{"sub": e.u.ID, "scope": boardCompleteScope, "ref": "downtime:" + e.dtA, "exp": time.Now().Add(time.Minute).Unix()})
	auth := map[string]string{"Authorization": "Bearer " + tok}
	greq := withUser(httptest.NewRequest("GET", "/work/downtime/"+e.dtA+"/feed", nil), e.u)
	greq.Header.Set("Authorization", "Bearer "+tok)
	grec := httptest.NewRecorder()
	h.ServeHTTP(grec, greq)
	if grec.Code != 200 || strings.Contains(grec.Body.String(), "Neue Meldung") {
		t.Errorf("Leitstand lesen: %d, Neue Meldung angeboten", grec.Code)
	}
	if rec := feedPost(h, e.u, "downtime", e.dtA, feedForm("comment", "x"), auth); rec.Code != http.StatusForbidden || comments(e.dtA) != 0 {
		t.Errorf("Leitstand schreibt: %d", rec.Code)
	}

	// Bau-Sperre: Projekt an einer Anlage im Bau – Mitglied (Projektleitung) darf, andere nicht
	infraC := e.infra("wfIBau", e.deptA, "")
	prjBau := e.id(`INSERT INTO projects (name, created_by, responsible_to, infrastructure_id) VALUES ($1, $2::uuid, $3::uuid, $4::uuid) RETURNING id::text`,
		"FM Projekt Bau "+e.sfx, e.other, e.u.ID, infraC)
	e.exec(`UPDATE infrastructure SET construction_project_id = $1::uuid, construction_since = now() WHERE id = $2::uuid`, prjBau, infraC)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM infrastructure_comments WHERE ref_id = $1::uuid OR infrastructure_id = $2::uuid`, prjBau, infraC)
		_, _ = e.pool.Exec(bg, `UPDATE infrastructure SET construction_project_id = NULL, construction_since = NULL WHERE id = $1::uuid`, infraC)
		_, _ = e.pool.Exec(bg, `DELETE FROM record_history WHERE ref_id = $1::uuid`, prjBau)
		_, _ = e.pool.Exec(bg, `DELETE FROM projects WHERE id = $1::uuid`, prjBau)
	})
	if rec := feedPost(h, e.u, "project", prjBau, feedForm("comment", "Mitglied"), nil); rec.Code != 200 || comments(prjBau) != 1 {
		t.Errorf("Mitglied im Bau: %d %s", rec.Code, rec.Body.String())
	}
	outsider := e.roleUser("fmbau", e.deptA)
	e.grant(outsider.ID, "projects.view", e.deptA, true)
	e.grant(outsider.ID, "infrastructure.view", e.deptA, true)
	e.grant(outsider.ID, permDowntimeView, e.deptA, true)
	e.warm()
	// Nicht-Mitglied mit projects.view: das Projekt bleibt sichtbar (wie in der Projektliste), die
	// gesperrte Anlage nicht (hideLockedInfra); kein „Neue Meldung“, Hinweis auf den Bau, Schreiben 409
	rec = e.get(outsider, "project", prjBau, "")
	if body := rec.Body.String(); rec.Code != 200 || strings.Contains(body, "Neue Meldung") || !strings.Contains(body, "im Bau") ||
		strings.Contains(body, "wfIBau"+e.sfx) {
		t.Errorf("Nicht-Mitglied im Bau: %d\n%s", rec.Code, body)
	}
	if rec := feedPost(h, outsider, "project", prjBau, feedForm("comment", "fremd"), nil); rec.Code != http.StatusConflict || comments(prjBau) != 1 {
		t.Errorf("Nicht-Mitglied im Bau schreibt: %d, will 409", rec.Code)
	}
	// K5: Kommentare an einer gesperrten Anlage stehen nicht in den Meldungen von Nicht-Mitgliedern
	e.exec(`INSERT INTO infrastructure_comments (infrastructure_id, ref_type, ref_id, text, created_by) VALUES ($1::uuid, 'downtime', $2::uuid, $3, $4::uuid)`,
		infraC, e.dtA, "BAUGEHEIM", e.other)
	if body := e.get(outsider, "downtime", e.dtA, "").Body.String(); strings.Contains(body, "BAUGEHEIM") {
		t.Error("Kommentar an Anlage im Bau für Nicht-Mitglied sichtbar")
	}
	if body := e.get(e.u, "downtime", e.dtA, "").Body.String(); !strings.Contains(body, "BAUGEHEIM") {
		t.Error("Kommentar an Anlage im Bau für Mitglied nicht sichtbar")
	}
}

// Nur Ansichtsrecht-Einschränkung (keine Abteilung, kein Bau): die Kommentare bleiben sichtbar.
func TestFeedMoreSightViewLimited(t *testing.T) {
	e := newFMEnv(t)
	u := e.roleUser("fmviews", "")
	for _, p := range []string{permSetupView, permDowntimeView, "infrastructure.view"} {
		e.grant(u.ID, p, "", true)
	}
	e.grant(u.ID, "faults.view", "", false) // eine Art eingeschränkt
	e.warm()
	e.exec(`INSERT INTO infrastructure_comments (infrastructure_id, ref_type, ref_id, text, created_by) VALUES ($1::uuid, 'downtime', $2::uuid, 'DTSICHT', $3::uuid)`,
		e.infraA, e.dtA, e.other)
	sc := e.h.deptScopeFor(e.ctx, u.ID, string(u.Role))
	if sc == nil || len(sc.Views) == 0 || sc.limitsSight() {
		t.Fatalf("Sicht: %+v", sc)
	}
	if body := e.get(u, "downtime", e.dtA, "").Body.String(); !strings.Contains(body, "DTSICHT") {
		t.Errorf("Kommentar fehlt:\n%s", body)
	}
}
