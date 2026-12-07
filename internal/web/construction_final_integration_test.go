//go:build integration

// Schlusskorrektur Projektmodus B1 (Punkte C1–C3, W1–W15 aus final-fixes.md).
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run 'TestConstructionFinal' ./internal/web/
package web

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/infrastructure"
	"pdh/internal/core/users"
	"pdh/internal/modules/faults"
	"pdh/internal/modules/maintenance"
	"pdh/internal/modules/tasks"
	"pdh/internal/modules/tickets"
)

// newFinalEnv: Halle (sichtbar) › Linie (im Bau) › Presse; ein Nicht-Mitglied mit Rechten überall.
func newFinalEnv(t *testing.T) (*b5Env, *Handler, string) {
	t.Helper()
	e := newB5Env(t)
	out := e.user("fnout", "viewer", false)
	for _, p := range []string{"infrastructure.view", "tickets.view", "faults.view", "tasks.view", "maintenance.view", "projects.view"} {
		e.grant(out, p, "", true)
	}
	e.build()
	e.warm()
	h := &Handler{db: e.pool, rbac: e.rb, users: users.NewService(users.NewRepository(e.pool), cpSecret, 1), jwtSecret: cpSecret,
		infra:   infrastructure.NewService(infrastructure.NewRepository(e.pool)),
		tickets: tickets.NewService(tickets.NewRepository(e.pool)), tasks: tasks.NewService(tasks.NewRepository(e.pool)),
		faults: faults.NewService(faults.NewRepository(e.pool), nil), maint: maintenance.NewService(maintenance.NewRepository(e.pool))}
	h.construction = &constructionCache{load: h.loadConstructionSnapshot}
	return e, h, out
}

// C1: Beteiligung (hier: Ersteller) hebt die Bau-Sperre in der Historie nie auf – auch nicht bei
// einer sichtbaren Elternanlage mit Unteranlagen und nicht im CSV-Export.
func TestConstructionFinalHistoryParens(t *testing.T) {
	e, h, out := newFinalEnv(t)
	title := "FinalC1 " + e.sfx
	tk := e.id(`INSERT INTO tickets (title, description, priority, status, created_by, infrastructure_id)
		VALUES ($1, '', 'medium', 'open', $2::uuid, $3::uuid) RETURNING id::text`, title, out, e.presse)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM record_history WHERE ref_id = $1`, tk)
		_, _ = e.pool.Exec(bg, `DELETE FROM tickets WHERE id = $1::uuid`, tk)
	})
	u, err := h.users.GetByID(e.ctx, out)
	e.must(err)
	req := withUser(httptest.NewRequest("GET", "/infrastructure/"+e.halle+"/history", nil), u)
	res, err := h.loadInfraHistory(e.ctx, req, e.halle, parseInfraHistoryFilter(req), 50)
	e.must(err)
	for _, en := range res.Entries {
		if strings.Contains(en.Title, title) || strings.Contains(en.DetailURL, tk) {
			t.Errorf("Historie zeigt Vorgang im Bau: %+v", en)
		}
	}
	rt := chi.NewRouter()
	rt.Get("/infrastructure/{id}/history.csv", h.InfraHistoryCSV)
	creq := withUser(httptest.NewRequest("GET", "/infrastructure/"+e.halle+"/history.csv", nil), u)
	rec := httptest.NewRecorder()
	rt.ServeHTTP(rec, creq)
	if strings.Contains(rec.Body.String(), title) {
		t.Errorf("CSV zeigt Vorgang im Bau: %s", rec.Body.String())
	}
}

// C2: die öffentliche Tafel (ohne Anmeldung) zeigt keinen Vorgang an einer Anlage im Bau – weder in
// der Liste noch im Zeitstrahl.
func TestConstructionFinalPublicBoard(t *testing.T) {
	e, h, _ := newFinalEnv(t)
	title := "FinalC2 " + e.sfx
	tk := e.id(`INSERT INTO tickets (title, description, priority, status, created_by, infrastructure_id, due_date)
		VALUES ($1, '', 'medium', 'open', $2::uuid, $3::uuid, now() + interval '1 day') RETURNING id::text`, title, e.creator, e.presse)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM record_history WHERE ref_id = $1`, tk)
		_, _ = e.pool.Exec(bg, `DELETE FROM tickets WHERE id = $1::uuid`, tk)
	})
	rec := httptest.NewRecorder()
	h.GlobalDashboardData(rec, httptest.NewRequest("GET", "/global/data", nil))
	if rec.Code != 200 {
		t.Fatalf("HTTP %d: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), title) || strings.Contains(rec.Body.String(), tk) {
		t.Errorf("öffentliche Tafel zeigt Vorgang im Bau")
	}
}
