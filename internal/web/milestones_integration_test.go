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
	router.Get("/projects/{id}/milestones/{mid}/brief", h.MilestoneBriefWeb)
	router.Post("/projects/{id}/milestones/{mid}/move", h.MilestoneMoveWeb)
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
		// der Tag kann auf einen freien Tag fallen: so lassen statt Rückfrage (409)
		return url.Values{"name": {name}, "phase": {"Bau"}, "planned_date": {day(plus)}, "responsible_id": {respID}, "confirm_due": {"1"}}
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
	// Verschieben tauscht die Reihenfolge
	order := func() string {
		return e.id(`SELECT string_agg(name, ',' ORDER BY sort_order) FROM project_milestones WHERE project_id = $1::uuid`, project)
	}
	first := order()
	id1 := map[bool]string{true: mid, false: late}[strings.HasPrefix(first, "Fundament")]
	do(editor, http.MethodPost, "/projects/"+project+"/milestones/"+id1+"/move", url.Values{"dir": {"down"}})
	if order() == first {
		t.Errorf("Verschieben ändert die Reihenfolge nicht: %s", first)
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
	// W1: ein entfallener Meilenstein bleibt der Projektbearbeitung vorbehalten (auch für die verantwortliche Person)
	do(editor, http.MethodPost, base+"/status", url.Values{"act": {"drop"}})
	if stored(mid) != msDropped {
		t.Fatalf("Bearbeiter: Status %q statt entfällt", stored(mid))
	}
	for _, act := range []string{"open", "reopen", "risk", "reach", "forecast", "restore"} {
		do(resp, http.MethodPost, base+"/status", url.Values{"act": {act}, "forecast_date": {day(30)}, "reached_date": {day(0)}})
		if stored(mid) != msDropped {
			t.Errorf("verantwortliche Person hat „Entfällt“ mit act=%s verändert: %q", act, stored(mid))
		}
	}
	do(editor, http.MethodPost, base+"/status", url.Values{"act": {"restore"}})
	if stored(mid) != msOpen {
		t.Errorf("Bearbeiter holt zurück: Status %q statt offen", stored(mid))
	}
	// Verantwortliche Person löscht: nein; Meilenstein bleibt
	do(resp, http.MethodPost, base+"/delete", url.Values{})
	if count(project) != 1 {
		t.Error("verantwortliche Person hat gelöscht")
	}
	// Brief, Ändern, Reihenfolge und Status über die Adresse eines fremden Projekts
	if rec := do(editor, http.MethodGet, "/projects/"+other+"/milestones/"+mid+"/brief", nil); rec.Code != http.StatusNotFound {
		t.Errorf("Kurzansicht über fremdes Projekt: HTTP %d statt 404", rec.Code)
	}
	if rec := do(editor, http.MethodGet, "/projects/"+project+"/milestones/"+mid+"/brief", nil); rec.Code != http.StatusOK {
		t.Errorf("Kurzansicht: HTTP %d", rec.Code)
	}
	var before string
	e.must(e.pool.QueryRow(e.ctx, `SELECT name || sort_order::text FROM project_milestones WHERE id = $1::uuid`, mid).Scan(&before))
	do(editor, http.MethodPost, "/projects/"+other+"/milestones/"+mid, form("Gekapert", 3, ""))
	do(editor, http.MethodPost, "/projects/"+other+"/milestones/"+mid+"/move", url.Values{"dir": {"down"}})
	var afterv string
	e.must(e.pool.QueryRow(e.ctx, `SELECT name || sort_order::text FROM project_milestones WHERE id = $1::uuid`, mid).Scan(&afterv))
	if afterv != before {
		t.Errorf("Meilenstein über fremdes Projekt verändert: %q -> %q", before, afterv)
	}
	// Löschen entfernt auch die Meilenstein-Historie
	var hist int
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM record_history WHERE ref_type = 'milestone' AND ref_id = $1`, mid).Scan(&hist))
	if hist == 0 {
		t.Error("keine Meilenstein-Historie angelegt")
	}
	// K4: Historie nennt den gespeicherten Status (nicht den gerechneten)
	var oldV, newV string
	e.must(e.pool.QueryRow(e.ctx, `SELECT COALESCE(old_value,''), COALESCE(new_value,'') FROM record_history WHERE ref_type = 'milestone' AND ref_id = $1 AND field_name = 'status' ORDER BY created_at DESC, id DESC LIMIT 1`, mid).Scan(&oldV, &newV))
	if oldV != msDropped || newV != msOpen {
		t.Errorf("Historie Status: %q -> %q, erwartet %q -> %q", oldV, newV, msDropped, msOpen)
	}
	do(admin, http.MethodPost, base+"/delete", url.Values{})
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM record_history WHERE ref_type = 'milestone' AND ref_id = $1`, mid).Scan(&hist))
	if hist != 0 || count(project) != 0 {
		t.Errorf("nach dem Löschen: %d Verlaufszeilen, %d Meilensteine", hist, count(project))
	}
	// Wieder einen anlegen, damit die folgenden Prüfungen etwas sehen
	do(editor, http.MethodPost, "/projects/"+project+"/milestones", form("Fundament", 10, resp))
	mid = e.id(`SELECT id::text FROM project_milestones WHERE project_id = $1::uuid AND name = 'Fundament'`, project)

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
	if mine == nil || len(mine.Marks) != 1 {
		t.Fatalf("Betrachter: Zeile des Projekts fehlt oder falsche Zahl Marken: %+v", mine)
	}
	if only := rows(viewer, map[string]string{"scope": project}); len(only) != 1 || only[0].ID != project {
		t.Errorf("Auswahl eines Projekts: %d Zeilen", len(only))
	}
	// W3: Meilensteine außerhalb des Zeitraums sind nie unsichtbar – als Randmarken geklemmt, verpasste gemeldet
	e.exec(`INSERT INTO project_milestones (project_id, name, planned_date, created_by) VALUES ($1::uuid, 'Uralt', CURRENT_DATE - 200, $2::uuid), ($1::uuid, 'Fern', CURRENT_DATE + 400, $2::uuid)`, project, admin)
	edge := rows(viewer, map[string]string{"scope": project})[0]
	if edge.Before != 1 || edge.After != 1 || !edge.MissedBefore || len(edge.Marks) != 3 {
		t.Fatalf("Randmarken: vor %d, nach %d, verpasst %v, Marken %d", edge.Before, edge.After, edge.MissedBefore, len(edge.Marks))
	}
	for _, m := range edge.Marks {
		if (m.Name == "Uralt" && (m.Edge != "l" || m.State != msMissed || m.Pct > 10)) || (m.Name == "Fern" && (m.Edge != "r" || m.Pct < 90)) || (m.Name == "Fundament" && m.Edge != "") {
			t.Errorf("Marke %s: Rand %q, Status %s, Lage %.1f", m.Name, m.Edge, m.State, m.Pct)
		}
	}
}
