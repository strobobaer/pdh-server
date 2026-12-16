//go:build integration

// Meilensteine: Bau-Sperre, Abteilung und Spiegel. Wer das Projekt nicht sehen darf, sieht weder die
// Meilensteine noch den Zeitstrahl; am Spiegel wird nicht geschrieben.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run TestMilestonesConstruction ./internal/web/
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

func TestMilestonesConstructionDeptMirror(t *testing.T) {
	e := newATEnv(t)
	role := "mstest2" + e.sfx
	member := e.user("msmb", role, false)   // nur Mitglied des Projekts im Bau, ohne projects.view
	viewer := e.user("msvw", role, false)   // kein Recht, kein Mitglied
	deptOnly := e.user("msdp", role, false) // Ansicht nur in Abteilung A
	editor := e.user("msed", role, false)
	admin := e.user("msad", "admin", false)
	deptA, deptB := e.dept("MS A "), e.dept("MS B ")
	e.grant(deptOnly, "projects.view", deptA, true)
	e.grant(editor, "projects.view", "", true)
	e.grant(editor, "projects.edit", "", true)
	e.warm()
	anlageB := e.infra("MS Linie B ", deptB, "")
	anlageBau := e.infra("MS Linie Bau ", "", "")
	build := e.id(`INSERT INTO projects (name, created_by, responsible_to, infrastructure_id, start_date, end_date) VALUES ($1, $2::uuid, $2::uuid, $3::uuid, CURRENT_DATE, CURRENT_DATE + 60) RETURNING id::text`, "MS Bau "+e.sfx, admin, anlageBau)
	foreign := e.id(`INSERT INTO projects (name, created_by, responsible_to, infrastructure_id) VALUES ($1, $2::uuid, $2::uuid, $3::uuid) RETURNING id::text`, "MS Abt B "+e.sfx, admin, anlageB)
	e.exec(`INSERT INTO project_members (project_id, user_id) VALUES ($1::uuid, $2::uuid)`, build, member)
	e.exec(`UPDATE infrastructure SET construction_project_id = $1::uuid, construction_since = NOW() WHERE id = $2::uuid`, build, anlageBau)
	for _, p := range []string{build, foreign} {
		e.exec(`INSERT INTO project_milestones (project_id, name, planned_date, created_by) VALUES ($1::uuid, 'Meilenstein', CURRENT_DATE + 20, $2::uuid)`, p, admin)
	}
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `UPDATE infrastructure SET construction_project_id = NULL, construction_since = NULL WHERE id = $1::uuid`, anlageBau)
		_, _ = e.pool.Exec(bg, `DELETE FROM record_history WHERE ref_id = ANY($1::text[])`, []string{build, foreign})
		_, _ = e.pool.Exec(bg, `DELETE FROM project_members WHERE project_id = $1::uuid`, build)
		_, _ = e.pool.Exec(bg, `DELETE FROM projects WHERE id = ANY($1::uuid[])`, []string{build, foreign})
	})
	newH := func(mirror bool) *Handler {
		h := &Handler{db: e.pool, rbac: e.rb, users: users.NewService(users.NewRepository(e.pool), cpSecret, 1), jwtSecret: cpSecret,
			projects: projects.NewService(projects.NewRepository(e.pool)), tmpl: loadTestTemplates(t)}
		h.construction = &constructionCache{load: h.loadConstructionSnapshot}
		h.mirror = MirrorInfo{On: mirror}
		return h
	}
	h := newH(false)
	userOf := func(uid string) *users.User {
		t.Helper()
		u, err := h.users.GetByID(e.ctx, uid)
		e.must(err)
		return u
	}
	serve := func(hh *Handler, uid, method, path string, form url.Values) *httptest.ResponseRecorder {
		router := chi.NewRouter()
		router.Get("/projects/{id}/milestones", hh.MilestonesPaneWeb)
		router.Post("/projects/{id}/milestones", hh.MilestoneCreateWeb)
		router.Post("/projects/{id}/milestones/{mid}/status", hh.MilestoneStatusWeb)
		req := httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("HX-Request", "true")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, withUser(req, userOf(uid)))
		return rec
	}
	// Bau-Sperre: Nicht-Mitglied bekommt 403, Mitglied sieht den Meilenstein
	if rec := serve(h, viewer, http.MethodGet, "/projects/"+build+"/milestones", nil); rec.Code != http.StatusForbidden {
		t.Errorf("Nicht-Mitglied liest Meilensteine im Bau: HTTP %d", rec.Code)
	}
	if rec := serve(h, member, http.MethodGet, "/projects/"+build+"/milestones", nil); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Meilenstein") {
		t.Errorf("Mitglied liest Meilensteine im Bau: HTTP %d", rec.Code)
	}
	if rec := serve(h, deptOnly, http.MethodGet, "/projects/"+foreign+"/milestones", nil); rec.Code != http.StatusForbidden {
		t.Errorf("Abteilung A liest Meilensteine eines Projekts in Abteilung B: HTTP %d", rec.Code)
	}
	// Widget: Sicht je Person, auch mit scope=<fremdes Projekt>
	rows := func(uid string, cfg map[string]string) map[string]tlRow {
		t.Helper()
		ctx := context.WithValue(e.ctx, "user", userOf(uid))
		data, err := loadProjectTimeline(h, ctx, uid, WidgetInstance{Type: "project_timeline", Config: cfg}, nil)
		e.must(err)
		out := map[string]tlRow{}
		for _, r := range data.(timelineView).Rows {
			out[r.ID] = r
		}
		return out
	}
	if got := rows(viewer, map[string]string{"scope": build}); len(got) != 0 {
		t.Errorf("Nicht-Mitglied sieht das Projekt im Bau über scope: %d Zeilen", len(got))
	}
	if got := rows(viewer, nil); got[build].ID != "" {
		t.Error("Nicht-Mitglied sieht das Projekt im Bau im Zeitstrahl")
	}
	if got := rows(member, map[string]string{"scope": build}); len(got) != 0 {
		t.Errorf("das Widget braucht projects.view – Mitglied ohne dieses Recht sieht %d Zeilen", len(got))
	}
	if got := rows(editor, map[string]string{"scope": build}); len(got) != 1 || len(got[build].Marks) != 1 {
		t.Errorf("Bearbeiter: Zeitstrahl des Projekts im Bau: %+v", got)
	}
	if got := rows(deptOnly, map[string]string{"scope": foreign}); len(got) != 0 {
		t.Errorf("Abteilung A sieht über scope ein Projekt der Abteilung B: %d Zeilen", len(got))
	}
	if got := rows(deptOnly, nil); got[foreign].ID != "" {
		t.Error("Abteilung A sieht ein Projekt der Abteilung B im Zeitstrahl")
	}
	if got := rows(editor, nil); got[foreign].ID == "" {
		t.Error("Bearbeiter (überall) sieht das Projekt nicht")
	}
	// Spiegel: Schreibwege lehnen ab, nichts ändert sich
	hm := newH(true)
	count := func() int {
		var c int
		e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM project_milestones WHERE project_id = $1::uuid`, foreign).Scan(&c))
		return c
	}
	before := count()
	serve(hm, editor, http.MethodPost, "/projects/"+foreign+"/milestones", url.Values{"name": {"Am Spiegel"}, "planned_date": {time.Now().Format("2006-01-02")}})
	mid := e.id(`SELECT id::text FROM project_milestones WHERE project_id = $1::uuid LIMIT 1`, foreign)
	serve(hm, editor, http.MethodPost, "/projects/"+foreign+"/milestones/"+mid+"/status", url.Values{"act": {"drop"}})
	var st string
	e.must(e.pool.QueryRow(e.ctx, `SELECT status FROM project_milestones WHERE id = $1::uuid`, mid).Scan(&st))
	if count() != before || st == msDropped {
		t.Errorf("am Spiegel wurde geschrieben: %d statt %d Meilensteine, Status %q", count(), before, st)
	}
}
