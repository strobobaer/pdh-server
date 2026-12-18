//go:build integration

// Projektmodus B1, Korrekturrunde 1 zu Aufgabe 9:
//   - W1 „Mitgliedschaft gibt Sicht, keine Rechte“: Ein Mitglied ohne „Projekte bearbeiten“ ändert
//     weder Beteiligte noch Stammdaten des Projekts (Rechte-Sperre, beide Wege 403), sieht aber
//     Projekt und Anlage im Bau; wer das Sonderrecht hat und sich selbst aufnimmt, gewinnt kein
//     Bearbeiten; Leitung und Zuständige behalten ihre Beteiligung.
//   - W2: Systembenutzer (Terminals, Fremdprogramme) und Bots sind keine Mitglieder – weder in der
//     Auswahl noch am Server.
//   - W3: Die Projektseite nennt Aufgaben an Anlagen im Bau nur mit der Sichtregel (Titel und Zahl).
//   - K2: Wer zugleich zuständig und Mitglied ist, bleibt entfernbar.
//   - K7: Das Sonderrecht pflegt Mitglieder nur an Projekten, die die Person sehen darf.
//
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run TestProjectMembersFix1 ./internal/web/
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
	"pdh/internal/modules/tasks"
)

func TestProjectMembersFix1(t *testing.T) {
	e := newATEnv(t)
	tmpl := loadTestTemplates(t)
	role := "pmfx" + e.sfx
	lead := e.user("pmfl", role, false)     // Projektleitung (responsible_to)
	assignee := e.user("pmfa", role, false) // zuständig (assigned_to), später auch Mitglied
	creator := e.user("pmfc", role, false)  // hat das Projekt angelegt
	m := e.user("pmfm", role, false)        // Mitglied ohne jedes Recht
	s := e.user("pmfs", role, false)        // Sonderrecht und „Projekte ansehen“, kein Bearbeiten
	e.grant(s, permConstruction, "", true)
	e.grant(s, "projects.view", "", true)
	blind := e.user("pmfb", role, false) // Sonderrecht ohne Sicht auf das Projekt
	e.grant(blind, permConstruction, "", true)
	n := e.user("pmfn", role, false) // „Projekte ansehen“, kein Mitglied
	e.grant(n, "projects.view", "", true)
	sys := e.user("pmfy", role, true) // Systembenutzer (Terminal)
	bot := e.user("pmfo", role, false)
	e.exec(`UPDATE users SET is_bot = true WHERE id = $1::uuid`, bot)

	linie := e.infra("PMF Linie ", "", "")
	presse := e.infra("PMF Presse ", "", linie)
	project := e.id(`INSERT INTO projects (name, created_by, responsible_to, assigned_to, infrastructure_id) VALUES ($1, $2::uuid, $3::uuid, $4::uuid, $5::uuid) RETURNING id::text`,
		"PMF Projekt "+e.sfx, creator, lead, assignee, linie)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `UPDATE infrastructure SET construction_project_id = NULL, construction_since = NULL WHERE id = $1::uuid`, linie)
		_, _ = e.pool.Exec(bg, `DELETE FROM tasks WHERE project_id = $1::uuid`, project)
		_, _ = e.pool.Exec(bg, `DELETE FROM record_history WHERE ref_id = ANY($1::text[])`, []string{project, linie})
		_, _ = e.pool.Exec(bg, `DELETE FROM project_members WHERE project_id = $1::uuid`, project)
		_, _ = e.pool.Exec(bg, `DELETE FROM projects WHERE id = $1::uuid`, project)
	})
	fault := e.id(`INSERT INTO faults (title, description, severity, status, infrastructure_id, created_by)
		VALUES ($1, '', 'low', 'detected', $2::uuid, $3::uuid) RETURNING id::text`, "PMF Störung "+e.sfx, presse, creator)
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM faults WHERE id = $1::uuid`, fault) })
	hiddenTask, freeTask := "PMF Aufgabe Presse "+e.sfx, "PMF Aufgabe frei "+e.sfx
	e.exec(`INSERT INTO tasks (title, status, priority, project_id, infrastructure_id, created_by) VALUES ($1, 'open', 'medium', $2::uuid, $3::uuid, $4::uuid)`,
		hiddenTask, project, presse, creator)
	e.exec(`INSERT INTO tasks (title, status, priority, project_id, created_by) VALUES ($1, 'open', 'medium', $2::uuid, $3::uuid)`,
		freeTask, project, creator)
	e.exec(`INSERT INTO project_members (project_id, user_id) VALUES ($1::uuid, $2::uuid), ($1::uuid, $3::uuid)`, project, m, assignee)
	e.exec(`UPDATE infrastructure SET construction_project_id = $1::uuid, construction_since = NOW() WHERE id = $2::uuid`, project, linie)
	e.warm()

	h := &Handler{db: e.pool, rbac: e.rb, users: users.NewService(users.NewRepository(e.pool), cpSecret, 1), jwtSecret: cpSecret,
		projects: projects.NewService(projects.NewRepository(e.pool)), tasks: tasks.NewService(tasks.NewRepository(e.pool)), tmpl: tmpl}
	h.construction = &constructionCache{load: h.loadConstructionSnapshot}
	userOf := func(uid string) *users.User {
		t.Helper()
		u, err := h.users.GetByID(e.ctx, uid)
		e.must(err)
		return u
	}
	reqAs := func(uid string) *http.Request {
		return withUser(httptest.NewRequest(http.MethodGet, "/", nil), userOf(uid))
	}

	// Rechte-Sperre wie im Betrieb (Anmeldung über das Token); dahinter „durch“
	gate := h.PermissionGateMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("durch")) }))
	gated := func(uid, path string) *httptest.ResponseRecorder {
		t.Helper()
		tok, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"sub": uid, "iat": time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix()}).SignedString([]byte(cpSecret))
		e.must(err)
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(url.Values{"responsible_to": {uid}}.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Accept", "application/json")
		req.AddCookie(&http.Cookie{Name: "pdh_token", Value: tok})
		if strings.HasPrefix(path, "/api/") {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		rec := httptest.NewRecorder()
		gate.ServeHTTP(rec, req)
		return rec
	}
	peoplePath, apiEdit := "/records/project/"+project+"/people", "/api/v1/projects/"+project+"/edit"
	expectGate := func(name, uid string, want int) {
		t.Helper()
		for _, p := range []string{peoplePath, apiEdit} {
			if rec := gated(uid, p); rec.Code != want {
				t.Errorf("%s %s: HTTP %d %q, erwartet %d", name, p, rec.Code, strings.TrimSpace(rec.Body.String()), want)
			}
		}
	}

	// W1: Mitglied ohne Recht – sieht Projekt und Anlage im Bau, ändert aber nichts am Projekt
	if !h.canViewRec(reqAs(m), "project", project) || !h.canViewRec(reqAs(m), "fault", fault) {
		t.Error("Mitglied sieht Projekt oder Störung an der Anlage im Bau nicht")
	}
	expectGate("Mitglied ohne projects.edit", m, http.StatusForbidden)
	// Leitung und Zuständige: wie vor dem Paket beteiligt
	expectGate("Projektleitung", lead, http.StatusOK)
	// Zuständige: Leitung, Zuständige und Gruppe ändern am Projekt mit Anlage im Bau nur Projektleitung
	// und Sonderrecht (A9 N1, perm_gate.go) – die Schnittstelle fragt beim Speichern der Leitung
	// selbst nach (TestProjectPeopleFix1), das Tor lässt sie durch
	if rec := gated(assignee, peoplePath); rec.Code != http.StatusForbidden {
		t.Errorf("Zuständige (auch Mitglied) %s: HTTP %d %q, erwartet 403", peoplePath, rec.Code, strings.TrimSpace(rec.Body.String()))
	}
	if rec := gated(assignee, apiEdit); rec.Code != http.StatusOK {
		t.Errorf("Zuständige (auch Mitglied) %s: HTTP %d %q, erwartet 200", apiEdit, rec.Code, strings.TrimSpace(rec.Body.String()))
	}

	// Sonderrecht nimmt sich selbst auf – danach weiter kein Bearbeiten des Projekts
	router := chi.NewRouter()
	router.Post("/projects/{id}/members", h.ProjectMemberAddWeb)
	addAs := func(actor, uid string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/projects/"+project+"/members", strings.NewReader(url.Values{"user_id": {uid}}.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, withUser(req, userOf(actor)))
		return rec
	}
	isMember := func(uid string) bool {
		var k int
		e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM project_members WHERE project_id = $1::uuid AND user_id = $2::uuid`, project, uid).Scan(&k))
		return k == 1
	}
	if rec := addAs(s, s); rec.Code != http.StatusSeeOther || !isMember(s) {
		t.Fatalf("Sonderrecht nimmt sich auf: HTTP %d %q", rec.Code, rec.Body.String())
	}
	expectGate("Sonderrecht als Mitglied", s, http.StatusForbidden)

	// K7: Sonderrecht ohne Sicht auf das Projekt pflegt keine Mitglieder
	if h.mayManageMembers(reqAs(blind), project) {
		t.Error("Sonderrecht ohne Sicht auf das Projekt darf Mitglieder pflegen")
	}
	if rec := addAs(blind, blind); rec.Code != http.StatusForbidden || isMember(blind) {
		t.Errorf("Sonderrecht ohne Sicht nimmt sich auf: HTTP %d", rec.Code)
	}

	// W2: Systembenutzer und Bots weder in der Auswahl noch am Server
	opts, err := h.memberCandidates(e.ctx)
	e.must(err)
	for _, o := range opts {
		if strings.EqualFold(o.ID, sys) || strings.EqualFold(o.ID, bot) {
			t.Errorf("Auswahl „Aufnehmen“ enthält %s", o.Name)
		}
	}
	for name, uid := range map[string]string{"Systembenutzer": sys, "Bot": bot} {
		if rec := addAs(lead, uid); rec.Code != http.StatusBadRequest || isMember(uid) {
			t.Errorf("%s aufnehmen: HTTP %d, Mitglied %v", name, rec.Code, isMember(uid))
		}
	}

	// K2: zuständig und Mitglied – entfernbar, mit Schild „Mitglied“
	people, err := h.projectPeople(e.ctx, project)
	e.must(err)
	for _, p := range people {
		if strings.EqualFold(p.UserID, assignee) && (p.Source != projectSourceAssigned || !p.Removable) {
			t.Errorf("Zuständige und Mitglied: %+v", p)
		}
		if strings.EqualFold(p.UserID, lead) && p.Removable {
			t.Errorf("Leitung entfernbar: %+v", p)
		}
	}

	// W3: Projektseite – Nichtmitglied mit „Projekte ansehen“ sieht die Aufgabe an der Presse nicht
	// (weder Titel noch Zahl), das Mitglied schon
	t.Chdir("../..") // Seitenvorlagen per ParseFiles
	page := chi.NewRouter()
	page.Get("/projects/{id}", h.ProjectDetail)
	view := func(uid string) string {
		t.Helper()
		rec := httptest.NewRecorder()
		page.ServeHTTP(rec, withUser(httptest.NewRequest(http.MethodGet, "/projects/"+project, nil), userOf(uid)))
		if rec.Code != http.StatusOK {
			t.Fatalf("Projektseite: HTTP %d %.300s", rec.Code, rec.Body.String())
		}
		return rec.Body.String()
	}
	if body := view(n); strings.Contains(body, hiddenTask) || !strings.Contains(body, freeTask) || !strings.Contains(body, "0 von 1 erledigt") {
		t.Errorf("Nichtmitglied: Aufgabe an der Presse sichtbar oder Zahl falsch (Presse %v, frei %v, „0 von 1“ %v)",
			strings.Contains(body, hiddenTask), strings.Contains(body, freeTask), strings.Contains(body, "0 von 1 erledigt"))
	}
	if body := view(m); !strings.Contains(body, hiddenTask) || !strings.Contains(body, "0 von 2 erledigt") {
		t.Errorf("Mitglied: Aufgabe an der Presse fehlt oder Zahl falsch (Presse %v, „0 von 2“ %v)",
			strings.Contains(body, hiddenTask), strings.Contains(body, "0 von 2 erledigt"))
	}
	views := []ProjectView{{ID: project, TaskCount: 99}}
	h.projectTaskStats(e.ctx, h.constructionSight(reqAs(n)), views)
	if views[0].TaskCount != 1 || views[0].TasksOpen != 1 {
		t.Errorf("Projektliste, Nichtmitglied: %d Aufgaben, %d offen – erwartet 1/1", views[0].TaskCount, views[0].TasksOpen)
	}
}
