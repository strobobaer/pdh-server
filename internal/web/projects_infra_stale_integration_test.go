//go:build integration

// Anlage eines Projekts: ändert jemand die Anlage zwischen Prüfung und
// Speichern, wird nichts gespeichert („Inzwischen geändert – bitte neu laden“).
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run TestProjectInfraWebStale ./internal/web/
package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
	"pdh/internal/modules/projects"
)

func TestProjectInfraWebStale(t *testing.T) {
	e := newATEnv(t)
	deptA, deptB := e.dept("PSA"), e.dept("PSB")
	infraA, infraA2, infraB := e.infra("PSIA ", deptA, ""), e.infra("PSIA2 ", deptA, ""), e.infra("PSIB ", deptB, "")
	mgr := e.user("psm", "viewer", false)
	e.grant(mgr, "projects.edit", deptA, true)
	e.warm()
	pid := e.id(`INSERT INTO projects (id, name, infrastructure_id, created_by)
		VALUES (pdh_uuid_v7(), 'PS '||$1::text, $2::uuid, $3::uuid) RETURNING id::text`, e.sfx, infraA, mgr)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM record_history WHERE ref_type = 'project' AND ref_id::text = $1`, pid)
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM projects WHERE id = $1::uuid`, pid)
	})

	h := &Handler{db: e.pool, rbac: e.rb, projects: projects.NewService(projects.NewRepository(e.pool))}
	// Während der Prüfung der neuen Anlage hängt jemand anderes das Projekt in
	// Abteilung B um – die Prüfung galt dem alten Stand.
	h.assetGuardHook = func(_ *http.Request, _, _ string) bool {
		e.exec(`UPDATE projects SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, pid, infraB)
		return true
	}
	r := chi.NewRouter()
	r.Post("/projects/{id}/infrastructure", h.ProjectInfraWeb)
	req := withUser(httptest.NewRequest(http.MethodPost, "/projects/"+pid+"/infrastructure",
		strings.NewReader(url.Values{"infrastructure_id": {infraA2}}.Encode())), &users.User{ID: mgr, Role: users.Role("viewer")})
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "Inzwischen geändert") {
		t.Errorf("geänderte Anlage: %d %s", rec.Code, rec.Body.String())
	}
	var got string
	e.must(e.pool.QueryRow(e.ctx, `SELECT COALESCE(infrastructure_id::text,'') FROM projects WHERE id = $1::uuid`, pid).Scan(&got))
	if got != infraB {
		t.Errorf("Anlage %q überschrieben, erwartet %q (Änderung des anderen bleibt)", got, infraB)
	}
	var n int
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM record_history WHERE ref_type = 'project' AND ref_id::text = $1`, pid).Scan(&n))
	if n != 0 {
		t.Errorf("Historie trotz Ablehnung geschrieben: %d Einträge", n)
	}
}
