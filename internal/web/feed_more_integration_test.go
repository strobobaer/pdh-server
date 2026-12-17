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
