//go:build integration

// Wartungsauftrag bearbeiten: Wechsel der Anlage nur an eine Anlage, für die
// das Recht in deren Abteilung gilt; Beteiligte ohne maintenance.edit werden
// nicht ausgesperrt, dürfen aber nicht in fremde Abteilungen verschieben.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run TestMaintenanceTaskEditInfra ./internal/web/
package web

import (
	"context"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
	"pdh/internal/modules/maintenance"
)

func TestMaintenanceTaskEditInfraDepartment(t *testing.T) {
	e := newATEnv(t)
	h := &Handler{db: e.pool, rbac: e.rb, maint: maintenance.NewService(maintenance.NewRepository(e.pool))}
	router := chi.NewRouter()
	router.Post("/maintenance/tasks/{id}/edit-web", h.MaintenanceTaskEditWeb)

	editor := &users.User{ID: e.user("mteditor", "viewer", false), Role: "viewer"}
	involved := &users.User{ID: e.user("mtbeteiligt", "viewer", false), Role: "viewer"}
	closer := &users.User{ID: e.user("mtabschluss", "viewer", false), Role: "viewer"}
	deptA, deptB := e.dept("MTA"), e.dept("MTB")
	e.grant(editor.ID, "maintenance.edit", deptA, true)
	e.grant(closer.ID, "maintenance.complete", deptB, true)
	a1 := e.infra("MTA1 ", deptA, "")
	a2 := e.infra("MTA2 ", deptA, "")
	b1 := e.infra("MTB1 ", deptB, "")
	task := e.id(`INSERT INTO maintenance_tasks (title, infrastructure_id, priority, status, due_date, assigned_to, created_by)
		VALUES ($1, $2::uuid, 'low', 'open', now() + interval '1 day', $3::uuid, $4::uuid) RETURNING id::text`,
		"MT Auftrag "+e.sfx, a1, involved.ID, editor.ID)
	e.t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM maintenance_tasks WHERE id = $1::uuid`, task) })
	e.warm()

	save := func(u *users.User, infra string) *httptest.ResponseRecorder {
		form := url.Values{"title": {"MT Auftrag " + e.sfx}, "infrastructure_id": {infra}, "priority": {"low"}}
		req := withUser(httptest.NewRequest("POST", "/maintenance/tasks/"+task+"/edit-web", strings.NewReader(form.Encode())), u)
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}
	infraOf := func() string {
		return e.id(`SELECT infrastructure_id::text FROM maintenance_tasks WHERE id = $1::uuid`, task)
	}
	denied := func(name string, rec *httptest.ResponseRecorder, want string) {
		t.Helper()
		if !strings.Contains(rec.Body.String(), "Keine Berechtigung für diese Anlage") || rec.Header().Get("HX-Refresh") != "" {
			t.Errorf("%s: nicht abgewiesen: %s", name, rec.Body.String())
		}
		if got := infraOf(); got != want {
			t.Errorf("%s: Anlage trotzdem gespeichert: %s", name, got)
		}
	}
	saved := func(name string, rec *httptest.ResponseRecorder, want string) {
		t.Helper()
		if !strings.Contains(rec.Body.String(), "Gespeichert") || rec.Header().Get("HX-Refresh") != "true" {
			t.Errorf("%s: nicht gespeichert: %s", name, rec.Body.String())
		}
		if got := infraOf(); got != want {
			t.Errorf("%s: Anlage %s statt %s", name, got, want)
		}
	}

	// Recht maintenance.edit nur in A: Wechsel nach B abgewiesen, innerhalb A gespeichert
	denied("Bearbeiter nach B", save(editor, b1), a1)
	saved("Bearbeiter unverändert", save(editor, a1), a1)
	saved("Bearbeiter nach A2", save(editor, a2), a2)
	saved("Bearbeiter zurück nach A1", save(editor, a1), a1)

	// Beteiligter ohne jedes Wartungsrecht: in derselben Abteilung erlaubt (nicht
	// ausgesperrt), in eine fremde Abteilung nicht
	denied("Beteiligter nach B", save(involved, b1), a1)
	saved("Beteiligter nach A2", save(involved, a2), a2)

	// Beteiligter mit maintenance.complete in B: darf nach B
	e.exec(`UPDATE maintenance_tasks SET assigned_to = $2::uuid WHERE id = $1::uuid`, task, closer.ID)
	saved("Abschließender nach B", save(closer, b1), b1)

	// maintenance.edit nur in einer dritten Abteilung C: Der Weg der
	// Beteiligten gilt trotzdem (nie strenger als jeder Weg für sich).
	deptC := e.dept("MTC")
	third := &users.User{ID: e.user("mtdritte", "viewer", false), Role: "viewer"}
	e.grant(third.ID, "maintenance.edit", deptC, true)
	e.grant(third.ID, "maintenance.complete", deptB, true)
	outsider := &users.User{ID: e.user("mtfremd", "viewer", false), Role: "viewer"}
	e.grant(outsider.ID, "maintenance.edit", deptC, true)
	e.grant(outsider.ID, "maintenance.view", deptA, true)
	e.exec(`UPDATE maintenance_tasks SET infrastructure_id = $2::uuid, assigned_to = $3::uuid WHERE id = $1::uuid`, task, a1, third.ID)
	e.warm()
	// Nicht beteiligt: Ansichtsrecht an der Ziel-Anlage reicht nicht
	denied("Nicht Beteiligter mit Recht in C nach A2", save(outsider, a2), a1)
	// Beteiligt: dieselbe Abteilung wie bisher, und B über maintenance.complete
	saved("Beteiligter mit Recht in C nach A2", save(third, a2), a2)
	saved("Beteiligter mit Recht in C nach B", save(third, b1), b1)
	// Fremde Abteilung ohne jedes Recht dort bleibt gesperrt
	c1 := e.infra("MTC1 ", deptC, "")
	e.exec(`UPDATE maintenance_tasks SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, task, a1)
	d1 := e.infra("MTD1 ", e.dept("MTD"), "")
	e.warm()
	denied("Beteiligter mit Recht in C nach D", save(third, d1), a1)
	// Bearbeiten-Weg allein: Recht in C genügt für eine Anlage in C
	saved("Beteiligter mit Recht in C nach C", save(third, c1), c1)

	// Unbekannter Auftrag: nicht gespeichert, keine stille Prüfungslücke
	form := url.Values{"title": {"x"}, "infrastructure_id": {a1}, "priority": {"low"}}
	req := withUser(httptest.NewRequest("POST", "/maintenance/tasks/00000000-0000-0000-0000-000000000000/edit-web", strings.NewReader(form.Encode())), editor)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if !strings.Contains(rec.Body.String(), "Wartungsauftrag nicht gefunden") || rec.Header().Get("HX-Refresh") != "" {
		t.Errorf("unbekannter Auftrag: %s", rec.Body.String())
	}
}
