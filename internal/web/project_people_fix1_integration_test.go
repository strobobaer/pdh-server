//go:build integration

// Projektmodus B1, Korrektur zu Aufgabe 9 (N1): Bei einem Projekt mit Anlagen im Bau ändern nur die
// Projektleitung und das Sonderrecht dort Leitung, Zuständige und Gruppe – Beteiligt-Sein allein
// (zuständig, Gruppenmitglied, Anleger) genügt nicht, sonst verteilte jede beteiligte Person den
// Zugang zur Anlage im Bau. Bei Projekten ohne Bau bleibt alles wie bisher.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration ./internal/web -run TestProjectPeopleFix1
package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/golang-jwt/jwt/v5"

	"pdh/internal/core/users"
	"pdh/internal/modules/projects"
)

func TestProjectPeopleFix1(t *testing.T) {
	e := newATEnv(t)
	role := "ppf" + e.sfx
	lead := e.user("ppfl", role, false)     // Projektleitung
	assignee := e.user("ppfa", role, false) // zuständig
	member := e.user("ppfg", role, false)   // Mitglied der zugewiesenen Gruppe
	creator := e.user("ppfc", role, false)  // Anleger
	other := e.user("ppfo", role, false)    // soll Zugang bekommen
	mgr := e.user("ppfm", role, false)      // Sonderrecht überall und Sicht auf Projekte
	e.grant(mgr, permConstruction, "", true)
	e.grant(mgr, "projects.view", "", true)
	e.grant(mgr, "projects.edit", "", true)
	editor := e.user("ppfe", role, false) // Projekte bearbeiten überall, kein Sonderrecht
	e.grant(editor, "projects.view", "", true)
	e.grant(editor, "projects.edit", "", true)
	group := e.id(`INSERT INTO user_groups (name) VALUES ($1) RETURNING id::text`, "PPF Gruppe "+e.sfx)
	e.exec(`INSERT INTO user_group_members (group_id, user_id) VALUES ($1::uuid, $2::uuid)`, group, member)

	linie := e.infra("PPF Linie ", "", "")
	build := e.id(`INSERT INTO projects (name, created_by, responsible_to, assigned_to, assigned_group_id, infrastructure_id) VALUES ($1, $2::uuid, $3::uuid, $4::uuid, $5::uuid, $6::uuid) RETURNING id::text`,
		"PPF Bauprojekt "+e.sfx, creator, lead, assignee, group, linie)
	plain := e.id(`INSERT INTO projects (name, created_by, responsible_to, assigned_to, assigned_group_id) VALUES ($1, $2::uuid, $3::uuid, $4::uuid, $5::uuid) RETURNING id::text`,
		"PPF Projekt ohne Bau "+e.sfx, creator, lead, assignee, group)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `UPDATE infrastructure SET construction_project_id = NULL, construction_since = NULL WHERE id = $1::uuid`, linie)
		_, _ = e.pool.Exec(bg, `UPDATE projects SET infrastructure_id = NULL WHERE id = ANY($1::uuid[])`, []string{build, plain})
		_, _ = e.pool.Exec(bg, `DELETE FROM record_history WHERE ref_id = ANY($1::text[])`, []string{build, plain, linie})
		_, _ = e.pool.Exec(bg, `DELETE FROM project_members WHERE project_id = ANY($1::uuid[])`, []string{build, plain})
		_, _ = e.pool.Exec(bg, `DELETE FROM projects WHERE id = ANY($1::uuid[])`, []string{build, plain})
		_, _ = e.pool.Exec(bg, `DELETE FROM user_groups WHERE id = $1::uuid`, group)
	})
	e.exec(`UPDATE infrastructure SET construction_project_id = $1::uuid, construction_since = NOW() WHERE id = $2::uuid`, build, linie)
	e.warm()

	h := &Handler{db: e.pool, rbac: e.rb, users: users.NewService(users.NewRepository(e.pool), cpSecret, 1), jwtSecret: cpSecret,
		projects: projects.NewService(projects.NewRepository(e.pool))}
	h.construction = &constructionCache{load: h.loadConstructionSnapshot}

	// Rechte-Sperre wie im Betrieb; dahinter „durch“
	gate := h.PermissionGateMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("durch")) }))
	gated := func(uid, path string) *httptest.ResponseRecorder {
		t.Helper()
		tok, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"sub": uid, "iat": time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix()}).SignedString([]byte(cpSecret))
		e.must(err)
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(url.Values{"responsible_to": {uid}}.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Accept", "application/json")
		req.AddCookie(&http.Cookie{Name: "pdh_token", Value: tok})
		rec := httptest.NewRecorder()
		gate.ServeHTTP(rec, req)
		return rec
	}
	for _, who := range []struct{ name, uid string }{{"Zuständige", assignee}, {"Gruppenmitglied", member}, {"Anleger", creator}, {"Projekte bearbeiten ohne Sonderrecht", editor}} {
		for _, suffix := range []string{"/people", "/group"} {
			if rec := gated(who.uid, "/records/project/"+build+suffix); rec.Code != http.StatusForbidden {
				t.Errorf("%s ändert %s am Bauprojekt: HTTP %d %q, erwartet 403", who.name, suffix, rec.Code, strings.TrimSpace(rec.Body.String()))
			}
			// Gegenprobe: Projekt ohne Bau wie bisher
			if rec := gated(who.uid, "/records/project/"+plain+suffix); rec.Code != http.StatusOK {
				t.Errorf("%s ändert %s am Projekt ohne Bau: HTTP %d %q, erwartet 200", who.name, suffix, rec.Code, strings.TrimSpace(rec.Body.String()))
			}
		}
	}
	for _, who := range []struct{ name, uid string }{{"Projektleitung", lead}, {"Sonderrecht", mgr}} {
		for _, suffix := range []string{"/people", "/group"} {
			if rec := gated(who.uid, "/records/project/"+build+suffix); rec.Code != http.StatusOK {
				t.Errorf("%s ändert %s am Bauprojekt: HTTP %d %q, erwartet 200", who.name, suffix, rec.Code, strings.TrimSpace(rec.Body.String()))
			}
		}
	}

	// Schnittstelle: das Modul fragt vor dem Speichern, ob sich Leitung ändert
	ph := projects.NewHandler(projects.NewService(projects.NewRepository(e.pool)))
	ph.PeopleAllowed = h.MayChangeProjectPeople
	router := chi.NewRouter()
	router.Post("/api/v1/projects/{id}/edit", ph.Update)
	edit := func(uid, project, responsible string) *httptest.ResponseRecorder {
		t.Helper()
		body := `{"name":"PPF","description":"","status":"planning","responsible_to":"` + responsible + `"}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/projects/"+project+"/edit", strings.NewReader(body))
		u, err := h.users.GetByID(e.ctx, uid)
		e.must(err)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, withUser(req, u))
		return rec
	}
	resp := func(project string) string {
		return e.id(`SELECT COALESCE(responsible_to::text, '') FROM projects WHERE id = $1::uuid`, project)
	}
	if rec := edit(assignee, build, other); rec.Code != http.StatusForbidden || resp(build) != lead {
		t.Errorf("Schnittstelle: Zuständige setzt eine andere Leitung am Bauprojekt: HTTP %d, Leitung jetzt %q", rec.Code, resp(build))
	}
	if rec := edit(assignee, build, lead); rec.Code != http.StatusOK {
		t.Errorf("Schnittstelle: Zuständige speichert mit unveränderter Leitung: HTTP %d %s", rec.Code, rec.Body.String())
	}
	if rec := edit(assignee, plain, other); rec.Code != http.StatusOK || resp(plain) != other {
		t.Errorf("Schnittstelle: Projekt ohne Bau: HTTP %d, Leitung jetzt %q", rec.Code, resp(plain))
	}
	if rec := edit(lead, build, other); rec.Code != http.StatusOK || resp(build) != other {
		t.Errorf("Schnittstelle: Projektleitung ändert die Leitung: HTTP %d, Leitung jetzt %q", rec.Code, resp(build))
	}
}
