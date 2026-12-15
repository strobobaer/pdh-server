//go:build integration

// Projektmitglieder (Projektmodus B1, Aufgabe 9): Aufnehmen und Entfernen über die Projektseite,
// Mitglieder sehen das Projekt ohne „Projekte ansehen“, die Sperre der Anlagen im Bau folgt sofort,
// beim Entfernen bleiben Zuweisungen und die Projektleitung bekommt einen Hinweis; Projekt mit
// Anlage im Bau lässt sich nicht löschen.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run TestProjectMembers ./internal/web/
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

	"pdh/internal/core/users"
	"pdh/internal/modules/projects"
)

func TestProjectMembers(t *testing.T) {
	e := newATEnv(t)
	start := time.Now().Add(-time.Second)
	role := "pmtest" + e.sfx
	lead := e.user("pmle", role, false)    // Projektleitung (responsible_to)
	creator := e.user("pmcr", role, false) // hat das Projekt angelegt
	y := e.user("pmyy", role, false)       // wird Mitglied; ohne projects.view
	editor := e.user("pmed", role, false)  // projects.edit überall, kein Sonderrecht, nicht Leitung
	e.grant(editor, "projects.edit", "", true)
	e.grant(editor, "projects.view", "", true)
	admin := e.user("pmad", "admin", false)
	t.Cleanup(func() { // vor dem Löschen der Personen (Cleanup läuft rückwärts)
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM chat_messages WHERE conversation_id IN (SELECT conversation_id FROM chat_members WHERE user_id = $1::uuid)`, lead)
		_, _ = e.pool.Exec(bg, `DELETE FROM chat_conversations WHERE id IN (SELECT conversation_id FROM chat_members WHERE user_id = $1::uuid)`, lead)
	})
	linie := e.infra("PM Linie ", "", "")
	presse := e.infra("PM Presse ", "", linie)
	project := e.id(`INSERT INTO projects (name, created_by, responsible_to, infrastructure_id) VALUES ($1, $2::uuid, $3::uuid, $4::uuid) RETURNING id::text`,
		"PM Projekt "+e.sfx, creator, lead, linie)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `UPDATE infrastructure SET construction_project_id = NULL, construction_since = NULL WHERE id = $1::uuid`, linie)
		_, _ = e.pool.Exec(bg, `DELETE FROM record_history WHERE ref_id = ANY($1::text[])`, []string{project, linie})
		_, _ = e.pool.Exec(bg, `DELETE FROM project_members WHERE project_id = $1::uuid`, project)
		_, _ = e.pool.Exec(bg, `DELETE FROM projects WHERE id = $1::uuid`, project)
	})
	var faults []string
	for i := 0; i < 2; i++ {
		faults = append(faults, e.id(`INSERT INTO faults (title, description, severity, status, infrastructure_id, created_by, assigned_to)
			VALUES ($1, '', 'low', 'detected', $2::uuid, $3::uuid, $4::uuid) RETURNING id::text`, "PM Störung "+e.sfx, presse, creator, y))
	}
	// erledigt: zählt im Hinweis nicht mit
	done := e.id(`INSERT INTO faults (title, description, severity, status, infrastructure_id, created_by, assigned_to)
		VALUES ($1, '', 'low', 'resolved', $2::uuid, $3::uuid, $4::uuid) RETURNING id::text`, "PM Störung erledigt "+e.sfx, presse, creator, y)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM faults WHERE id = ANY($1::uuid[])`, append(faults, done))
	})
	e.exec(`UPDATE infrastructure SET construction_project_id = $1::uuid, construction_since = NOW() WHERE id = $2::uuid`, project, linie)
	e.warm()

	h := &Handler{db: e.pool, rbac: e.rb, users: users.NewService(users.NewRepository(e.pool), cpSecret, 1), jwtSecret: cpSecret}
	h.construction = &constructionCache{load: h.loadConstructionSnapshot}
	router := chi.NewRouter()
	router.Post("/projects/{id}/members", h.ProjectMemberAddWeb)
	router.Post("/projects/{id}/members/{uid}/delete", h.ProjectMemberRemoveWeb)
	userOf := func(uid string) *users.User {
		t.Helper()
		u, err := h.users.GetByID(e.ctx, uid)
		e.must(err)
		return u
	}
	do := func(uid, path string, form url.Values) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, withUser(req, userOf(uid)))
		return rec
	}
	sees := func(uid, refType, id string) bool {
		return h.canViewRec(withUser(httptest.NewRequest(http.MethodGet, "/", nil), userOf(uid)), refType, id)
	}
	isMember := func(uid string) bool {
		var n int
		e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM project_members WHERE project_id = $1::uuid AND user_id = $2::uuid`, project, uid).Scan(&n))
		return n == 1
	}
	history := func(ref, like string) int {
		var n int
		e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM record_history WHERE ref_id = $1 AND message LIKE $2`, ref, like).Scan(&n))
		return n
	}
	addPath, removeY := "/projects/"+project+"/members", "/projects/"+project+"/members/"+y+"/delete"

	// vorher: Y sieht weder das Projekt noch die Störungen an der Anlage im Bau (Stand im Zwischenspeicher)
	if sees(y, "project", project) || sees(y, "fault", faults[0]) {
		t.Fatal("vorher: Y sieht Projekt oder Störung")
	}

	// Mitglieder pflegen: Leitung ja, projects.edit ohne Sonderrecht nein, Admin ja
	ry := userOf(y)
	if !h.mayManageMembers(withUser(httptest.NewRequest(http.MethodGet, "/", nil), userOf(lead)), project) ||
		h.mayManageMembers(withUser(httptest.NewRequest(http.MethodGet, "/", nil), userOf(editor)), project) ||
		h.mayManageMembers(withUser(httptest.NewRequest(http.MethodGet, "/", nil), ry), project) ||
		!h.mayManageMembers(withUser(httptest.NewRequest(http.MethodGet, "/", nil), userOf(admin)), project) {
		t.Error("mayManageMembers: falsche Entscheidung (Leitung ja, Bearbeiter nein, Y nein, Admin ja)")
	}

	// Projektleitung nimmt Y auf
	if rec := do(lead, addPath, url.Values{"user_id": {y}}); rec.Code != http.StatusSeeOther {
		t.Fatalf("Leitung nimmt Y auf: HTTP %d %q", rec.Code, rec.Body.String())
	}
	if !isMember(y) {
		t.Fatal("Y steht nicht in project_members")
	}
	if history(project, "%aufgenommen%") != 1 || history(linie, "%aufgenommen%") != 1 {
		t.Errorf("Historie aufgenommen: Projekt %d, Anlage %d", history(project, "%aufgenommen%"), history(linie, "%aufgenommen%"))
	}
	if !sees(y, "project", project) {
		t.Error("Mitglied Y sieht das Projekt ohne projects.view nicht")
	}
	if !sees(y, "fault", faults[0]) {
		t.Error("Mitglied Y sieht die Störung an der Anlage im Bau nicht (Stand nicht neu geladen?)")
	}
	people, err := h.projectPeople(e.ctx, project)
	e.must(err)
	src := map[string]projectPerson{}
	for _, p := range people {
		src[p.UserID] = p
	}
	if src[lead].Source != "Projektleitung" || src[lead].Removable || src[creator].Source != "Angelegt" || src[y].Source != "Mitglied" || !src[y].Removable || len(people) != 3 {
		t.Errorf("projectPeople: %+v", people)
	}

	// projects.edit überall, aber weder Leitung noch Sonderrecht → 403, nichts geändert
	if rec := do(editor, addPath, url.Values{"user_id": {editor}}); rec.Code != http.StatusForbidden {
		t.Errorf("Bearbeiter nimmt auf: HTTP %d", rec.Code)
	}
	if isMember(editor) {
		t.Error("Bearbeiter hat sich aufgenommen")
	}
	if rec := do(editor, removeY, nil); rec.Code != http.StatusForbidden || !isMember(y) {
		t.Errorf("Bearbeiter entfernt Y: HTTP %d, Mitglied %v", rec.Code, isMember(y))
	}

	// Leitung lässt sich nicht entfernen (sie steht nicht in der Liste)
	if rec := do(admin, "/projects/"+project+"/members/"+lead+"/delete", nil); rec.Code != http.StatusNotFound {
		t.Errorf("Leitung entfernen: HTTP %d", rec.Code)
	}
	if !sees(lead, "project", project) {
		t.Error("Leitung sieht das Projekt nicht mehr")
	}

	// am Spiegel: abgelehnt, nichts geändert
	h.SetMirror(MirrorInfo{On: true})
	if rec := do(admin, removeY, nil); rec.Code != http.StatusConflict || !isMember(y) {
		t.Errorf("Spiegel entfernen: HTTP %d, Mitglied %v", rec.Code, isMember(y))
	}
	// die Leitung ist keine Administratorin: der Spiegel lässt sie gar nicht herein (Weiterleitung)
	if rec := do(lead, addPath, url.Values{"user_id": {editor}}); rec.Code != http.StatusFound || rec.Header().Get("Location") != mirrorLoginURL || isMember(editor) {
		t.Errorf("Spiegel aufnehmen: HTTP %d %q", rec.Code, rec.Header().Get("Location"))
	}
	h.SetMirror(MirrorInfo{})

	// Admin entfernt Y: Zeile weg, Zuweisung bleibt, Y sieht sofort nichts mehr, Hinweis an die Leitung mit „2“
	if rec := do(admin, removeY, nil); rec.Code != http.StatusSeeOther {
		t.Fatalf("Admin entfernt Y: HTTP %d %q", rec.Code, rec.Body.String())
	}
	if isMember(y) {
		t.Fatal("Y steht noch in project_members")
	}
	var assigned int
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM faults WHERE id = ANY($1::uuid[]) AND assigned_to = $2::uuid`, faults, y).Scan(&assigned))
	if assigned != 2 {
		t.Errorf("Zuweisung an Y: %d von 2", assigned)
	}
	if sees(y, "fault", faults[0]) || sees(y, "project", project) {
		t.Error("nach dem Entfernen sieht Y Störung oder Projekt noch")
	}
	if history(project, "%entfernt%") != 1 || history(linie, "%entfernt%") != 1 {
		t.Errorf("Historie entfernt: Projekt %d, Anlage %d", history(project, "%entfernt%"), history(linie, "%entfernt%"))
	}
	var hint string
	e.must(e.pool.QueryRow(e.ctx, `SELECT COALESCE(string_agg(m.body, ' | '), '') FROM chat_messages m
		  JOIN chat_members cm ON cm.conversation_id = m.conversation_id AND cm.user_id = $1::uuid
		 WHERE m.user_id = $2::uuid AND m.created_at >= $3`, lead, pdhSystemUserID, start).Scan(&hint))
	if !strings.Contains(hint, " 2 ") || !strings.Contains(hint, "PM Projekt "+e.sfx) {
		t.Errorf("Hinweis an die Leitung: %q", hint)
	}
	if rec := do(admin, removeY, nil); rec.Code != http.StatusNotFound {
		t.Errorf("zweites Entfernen: HTTP %d", rec.Code)
	}

	// Projekt mit Anlage im Bau löschen: Meldung, Projekt bleibt
	ph := projects.NewHandler(projects.NewService(projects.NewRepository(e.pool)))
	dr := chi.NewRouter()
	dr.Delete("/{id}", ph.Delete)
	rec := httptest.NewRecorder()
	dr.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/"+project, nil))
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "Das Projekt hat Anlagen im Bau – erst den Projektmodus beenden.") {
		t.Errorf("Projekt löschen: HTTP %d %q", rec.Code, rec.Body.String())
	}
	var exists bool
	e.must(e.pool.QueryRow(e.ctx, `SELECT EXISTS (SELECT 1 FROM projects WHERE id = $1::uuid)`, project).Scan(&exists))
	if !exists {
		t.Error("Projekt mit Anlage im Bau wurde gelöscht")
	}
}
