//go:build integration

// Meilensteine im Projekt (Paket 1) und Widget „Projekt-Zeitstrahl“: Rechte (Bearbeiten, Verantwortliche,
// Löschen nur Bereichsadministrator, fremdes Projekt), Statusrechnung und Sicht des Widgets.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run TestMilestones ./internal/web/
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

func TestMilestonesRightsAndWidget(t *testing.T) {
	e := newATEnv(t)
	role := "mstest" + e.sfx
	resp := e.user("msre", role, false)     // verantwortlich für einen Meilenstein, darf nicht bearbeiten
	viewer := e.user("msvi", role, false)   // nur Ansicht
	editor := e.user("msed", role, false)   // projects.edit
	outsider := e.user("msou", role, false) // keine Rechte
	admin := e.user("msad", "admin", false)
	e.grant(resp, "projects.view", "", true)
	e.grant(viewer, "projects.view", "", true)
	e.grant(editor, "projects.view", "", true)
	e.grant(editor, "projects.edit", "", true)
	e.warm()
	project := e.id(`INSERT INTO projects (name, created_by, responsible_to, start_date, end_date) VALUES ($1, $2::uuid, $2::uuid, CURRENT_DATE - 30, CURRENT_DATE + 90) RETURNING id::text`, "MS Projekt "+e.sfx, admin)
	other := e.id(`INSERT INTO projects (name, created_by) VALUES ($1, $2::uuid) RETURNING id::text`, "MS Fremd "+e.sfx, admin)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM record_history WHERE ref_id IN (SELECT id::text FROM project_milestones WHERE project_id = ANY($1::uuid[])) OR ref_id = ANY($2::text[])`, []string{project, other}, []string{project, other})
		_, _ = e.pool.Exec(bg, `DELETE FROM projects WHERE id = ANY($1::uuid[])`, []string{project, other})
	})

	h := &Handler{db: e.pool, rbac: e.rb, users: users.NewService(users.NewRepository(e.pool), cpSecret, 1), jwtSecret: cpSecret,
		projects: projects.NewService(projects.NewRepository(e.pool)), tmpl: loadTestTemplates(t)}
	h.construction = &constructionCache{load: h.loadConstructionSnapshot}
	router := chi.NewRouter()
	router.Post("/projects/{id}/milestones", h.MilestoneCreateWeb)
	router.Post("/projects/{id}/milestones/{mid}", h.MilestoneUpdateWeb)
	router.Post("/projects/{id}/milestones/{mid}/status", h.MilestoneStatusWeb)
	router.Post("/projects/{id}/milestones/{mid}/delete", h.MilestoneDeleteWeb)
	router.Get("/projects/{id}/milestones", h.MilestonesPaneWeb)
	userOf := func(uid string) *users.User {
		t.Helper()
		u, err := h.users.GetByID(e.ctx, uid)
		e.must(err)
		return u
	}
	do := func(uid, method, path string, form url.Values) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("HX-Request", "true")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, withUser(req, userOf(uid)))
		return rec
	}
	count := func(pid string) int {
		var n int
		e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM project_milestones WHERE project_id = $1::uuid`, pid).Scan(&n))
		return n
	}
	day := func(plus int) string { return time.Now().AddDate(0, 0, plus).Format("2006-01-02") }
	form := func(name string, plus int, respID string) url.Values {
		return url.Values{"name": {name}, "phase": {"Bau"}, "planned_date": {day(plus)}, "responsible_id": {respID}}
	}

	// Anlegen: ohne Bearbeiten-Recht nichts, mit Recht ja
	for _, who := range []string{viewer, outsider, resp} {
		do(who, http.MethodPost, "/projects/"+project+"/milestones", form("Soll nicht", 10, ""))
	}
	if n := count(project); n != 0 {
		t.Fatalf("ohne projects.edit entstanden %d Meilensteine", n)
	}
	do(editor, http.MethodPost, "/projects/"+project+"/milestones", form("Fundament", 10, resp))
	do(editor, http.MethodPost, "/projects/"+project+"/milestones", form("Zu spät", -5, ""))
	if n := count(project); n != 2 {
		t.Fatalf("Bearbeiter: %d statt 2 Meilensteine", n)
	}
	mid := e.id(`SELECT id::text FROM project_milestones WHERE project_id = $1::uuid AND name = 'Fundament'`, project)
	late := e.id(`SELECT id::text FROM project_milestones WHERE project_id = $1::uuid AND name = 'Zu spät'`, project)
	stored := func(id string) string {
		var s string
		e.must(e.pool.QueryRow(e.ctx, `SELECT status FROM project_milestones WHERE id = $1::uuid`, id).Scan(&s))
		return s
	}
	// Verantwortlicher Meilenstein: Person darf Status setzen, aber nicht „Entfällt“
	base := "/projects/" + project + "/milestones/" + mid
	do(viewer, http.MethodPost, base+"/status", url.Values{"act": {"risk"}})
	if stored(mid) != msOpen {
		t.Error("Betrachter ohne Verantwortung setzte den Status")
	}
	do(resp, http.MethodPost, base+"/status", url.Values{"act": {"risk"}})
	if stored(mid) != msAtRisk {
		t.Errorf("verantwortliche Person: Status %q statt in Gefahr", stored(mid))
	}
	do(resp, http.MethodPost, base+"/status", url.Values{"act": {"drop"}})
	if stored(mid) == msDropped {
		t.Error("verantwortliche Person darf nicht auf „Entfällt“ setzen")
	}
	do(editor, http.MethodPost, base+"/status", url.Values{"act": {"reach"}, "reached_date": {day(0)}})
	if stored(mid) != msReached {
		t.Errorf("Bearbeiter: Status %q statt erreicht", stored(mid))
	}
	// Erreichtdatum in der Zukunft wird abgelehnt
	do(editor, http.MethodPost, "/projects/"+project+"/milestones/"+late+"/status", url.Values{"act": {"reach"}, "reached_date": {day(5)}})
	if stored(late) == msReached {
		t.Error("Erreichtdatum in der Zukunft angenommen")
	}
	// Meilenstein eines anderen Projekts über die falsche Projektadresse: nichts geändert
	do(editor, http.MethodPost, "/projects/"+other+"/milestones/"+late+"/status", url.Values{"act": {"drop"}})
	if stored(late) == msDropped {
		t.Error("Meilenstein über fremdes Projekt geändert")
	}
	// „Verpasst“ wird gerechnet, nie gespeichert
	if stored(late) != msOpen {
		t.Errorf("verpasster Meilenstein gespeichert als %q", stored(late))
	}
	ms, err := h.milestonesOf(e.ctx, h.constructionSight(withUser(httptest.NewRequest(http.MethodGet, "/", nil), userOf(admin))), project)
	e.must(err)
	states := map[string]string{}
	for _, m := range ms {
		states[m.Name] = m.State
	}
	if states["Zu spät"] != msMissed || states["Fundament"] != msReached {
		t.Errorf("berechnete Status: %v", states)
	}
	// Löschen: Bearbeiter nein, Bereichsadministrator ja
	do(editor, http.MethodPost, "/projects/"+project+"/milestones/"+late+"/delete", url.Values{})
	if count(project) != 2 {
		t.Error("Bearbeiter hat gelöscht")
	}
	do(admin, http.MethodPost, "/projects/"+project+"/milestones/"+late+"/delete", url.Values{})
	if count(project) != 1 {
		t.Error("Administrator konnte nicht löschen")
	}
	// Lesen: ohne Sicht auf das Projekt 403
	if rec := do(outsider, http.MethodGet, "/projects/"+project+"/milestones", nil); rec.Code != http.StatusForbidden {
		t.Errorf("Fremder liest Meilensteine: HTTP %d", rec.Code)
	}
	if rec := do(viewer, http.MethodGet, "/projects/"+project+"/milestones", nil); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Fundament") {
		t.Errorf("Betrachter liest Meilensteine: HTTP %d", rec.Code)
	}

	// Widget: nur sichtbare Projekte; wer nichts sehen darf, sieht keine Zeile
	rows := func(uid string, cfg map[string]string) []tlRow {
		t.Helper()
		ctx := context.WithValue(e.ctx, "user", userOf(uid))
		data, err := loadProjectTimeline(h, ctx, uid, WidgetInstance{Type: "project_timeline", Config: cfg}, nil)
		e.must(err)
		return data.(timelineView).Rows
	}
	if got := rows(outsider, nil); len(got) != 0 {
		t.Errorf("Fremder sieht %d Projekte im Zeitstrahl", len(got))
	}
	var mine *tlRow
	got := rows(viewer, nil)
	for i := range got {
		if got[i].ID == project {
			mine = &got[i]
		}
	}
	if mine == nil || len(mine.Marks)+len(mine.Outside) != 1 {
		t.Fatalf("Betrachter: Zeile des Projekts fehlt oder falsche Zahl Marken: %+v", mine)
	}
	if only := rows(viewer, map[string]string{"scope": project}); len(only) != 1 || only[0].ID != project {
		t.Errorf("Auswahl eines Projekts: %d Zeilen", len(only))
	}
}
