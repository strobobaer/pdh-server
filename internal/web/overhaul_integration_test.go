//go:build integration

// Generalüberholung Teil 1 (overhaul.go, Migration 474): Wartung und Projekt verbinden und lösen.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run TestOverhaul ./internal/web/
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

type ovEnv struct {
	*matEnv
	web http.Handler
}

func newOVEnv(t *testing.T) *ovEnv {
	e := &ovEnv{matEnv: newMatEnv(t)}
	e.h.projects = projects.NewService(projects.NewRepository(e.pool))
	e.h.tmpl = loadTestTemplates(t)
	r := chi.NewRouter()
	r.Use(NonCanonicalUUIDPathMiddleware, e.h.PermissionGateMiddleware, e.h.ArchivedWriteGuard)
	e.h.overhaulRoutes(r.With(e.h.authMiddleware, e.h.DepartmentScopeMiddleware))
	e.web = r
	return e
}

func (e *ovEnv) post(uid, path string, form url.Values) *httptest.ResponseRecorder {
	e.t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(e.cookie(uid))
	w := httptest.NewRecorder()
	e.web.ServeHTTP(w, req)
	return w
}

func ovLink(target string) url.Values { return url.Values{"on": {"1"}, "target": {target}} }

// proj: Projekt an infra ("" = ohne Anlage).
func (e *ovEnv) proj(name, infra string) string {
	e.t.Helper()
	id := e.id(`INSERT INTO projects (name, infrastructure_id, created_by) VALUES ($1, NULLIF($2,'')::uuid, $3::uuid) RETURNING id::text`, name, infra, e.admin)
	e.cleanProject(id)
	return id
}

func (e *ovEnv) cleanProject(id string) {
	e.t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM record_history WHERE ref_id = $1::uuid`, id)
		_, _ = e.pool.Exec(bg, `DELETE FROM projects WHERE id = $1::uuid`, id)
	})
}

func (e *ovEnv) linked(projectID string) (task string) {
	e.t.Helper()
	e.must(e.pool.QueryRow(e.ctx, `SELECT COALESCE(overhaul_task_id::text, '') FROM projects WHERE id = $1::uuid`, projectID).Scan(&task))
	return
}

func (e *ovEnv) projectOf(task string) (id string) {
	e.t.Helper()
	_ = e.pool.QueryRow(e.ctx, `SELECT id::text FROM projects WHERE overhaul_task_id = $1::uuid`, task).Scan(&id)
	return
}

func (e *ovEnv) request(uid string) *http.Request {
	e.t.Helper()
	u, err := e.h.userByID(e.ctx, uid)
	e.must(err)
	return httptest.NewRequest(http.MethodGet, "/", nil).WithContext(context.WithValue(e.ctx, "user", u))
}

func (e *ovEnv) card(uid, side, id string) (*overhaulView, string) {
	e.t.Helper()
	v := e.h.overhaulFor(e.request(uid), side, id, false)
	var b strings.Builder
	tmpl, err := e.h.tmpl.Clone()
	e.must(err)
	e.must(bindLang(tmpl, "de").ExecuteTemplate(&b, "overhaul-card", v))
	return v, b.String()
}

func (e *ovEnv) rights(dept string) []string {
	return []string{"maintenance.view@" + dept, "maintenance.edit@" + dept, "projects.view@" + dept, "projects.edit@" + dept}
}

func TestOverhaulCreateProjectFromMaintenance(t *testing.T) {
	e := newOVEnv(t)
	plant := e.plant("GUE-A ", e.dA)
	boss := e.person("gueboss", e.rights(e.dA)...)
	lead := e.person("guelead", "maintenance.view@"+e.dA)
	onlyMaint := e.person("guem", "maintenance.view@"+e.dA, "maintenance.edit@"+e.dA)
	foreign := e.person("guef", e.rights(e.dB)...)
	e.warm()
	task := e.record(matKinds[3], plant, "")
	e.exec(`UPDATE maintenance_tasks SET title = 'Presse überholen', responsible_to = $2::uuid,
		stop_from = '2026-03-02 06:00+01', stop_to = '2026-03-06 18:00+01' WHERE id = $1::uuid`, task, lead)
	path := "/maintenance/tasks/" + task + "/overhaul"

	for name, uid := range map[string]string{"ohne Projektrecht": onlyMaint, "fremde Abteilung": foreign} {
		if w := e.post(uid, path, ovLink("new")); w.Code == http.StatusOK {
			t.Errorf("%s: angelegt (%d %s)", name, w.Code, w.Body.String())
		}
	}
	if e.projectOf(task) != "" {
		t.Fatal("trotz fehlendem Recht verbunden")
	}
	if w := e.post(boss, path, ovLink("new")); w.Code != http.StatusOK || w.Header().Get("HX-Refresh") != "true" {
		t.Fatalf("anlegen: %d %s", w.Code, w.Body.String())
	}
	p := e.projectOf(task)
	if p == "" {
		t.Fatal("kein Projekt verbunden")
	}
	e.cleanProject(p)
	var name, infra, start, end, resp string
	e.must(e.pool.QueryRow(e.ctx, `SELECT name, infrastructure_id::text, start_date::text, end_date::text, responsible_to::text
		FROM projects WHERE id = $1::uuid`, p).Scan(&name, &infra, &start, &end, &resp))
	if name != "Presse überholen" || infra != plant || start != "2026-03-02" || end != "2026-03-06" || resp != lead {
		t.Errorf("Projekt: %q %q %q %q %q", name, infra, start, end, resp)
	}
	// ein zweites Projekt für dieselbe Wartung gibt es nicht
	if w := e.post(boss, path, ovLink("new")); w.Code != http.StatusConflict {
		t.Errorf("zweites Projekt: %d %s", w.Code, w.Body.String())
	}
	var n int
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM projects WHERE name = 'Presse überholen'`).Scan(&n))
	if n != 1 {
		t.Errorf("%d Projekte", n)
	}
}

func TestOverhaulLinkExistingAndUnlink(t *testing.T) {
	e := newOVEnv(t)
	plant, other := e.plant("GUE-B ", e.dA), e.plant("GUE-C ", e.dA)
	boss := e.person("guel", e.rights(e.dA)...)
	onlyMaint := e.person("guelm", "maintenance.view@"+e.dA, "maintenance.edit@"+e.dA)
	onlyProj := e.person("guelp", "projects.view@"+e.dA, "projects.edit@"+e.dA)
	e.warm()
	k := matKinds[3]
	task, second := e.record(k, plant, ""), e.record(k, plant, "")
	p, elsewhere, p2 := e.proj("GUE Projekt", plant), e.proj("GUE woanders", other), e.proj("GUE zwei", plant)
	path := "/maintenance/tasks/" + task + "/overhaul"

	if w := e.post(boss, path, ovLink(elsewhere)); w.Code == http.StatusOK || e.linked(elsewhere) != "" {
		t.Errorf("Projekt einer anderen Anlage: %d", w.Code)
	}
	if w := e.post(onlyMaint, path, ovLink(p)); w.Code == http.StatusOK || e.linked(p) != "" {
		t.Errorf("ohne Projektrecht verbunden: %d", w.Code)
	}
	if w := e.post(onlyProj, "/projects/"+p+"/overhaul", ovLink(task)); w.Code == http.StatusOK || e.linked(p) != "" {
		t.Errorf("ohne Wartungsrecht verbunden: %d", w.Code)
	}
	if w := e.post(boss, path, ovLink(p)); w.Code != http.StatusOK || e.linked(p) != task {
		t.Fatalf("verbinden: %d %s", w.Code, w.Body.String())
	}
	if w := e.post(boss, path, ovLink(p2)); w.Code != http.StatusConflict || e.linked(p2) != "" {
		t.Errorf("Wartung zweimal: %d %s", w.Code, w.Body.String())
	}
	if w := e.post(boss, "/projects/"+p+"/overhaul", ovLink(second)); w.Code != http.StatusConflict || e.linked(p) != task {
		t.Errorf("Projekt zweimal: %d %s", w.Code, w.Body.String())
	}

	// Lösen nur mit beiden Rechten; gelöscht wird nichts
	for _, uid := range []string{onlyMaint, onlyProj} {
		e.post(uid, path, url.Values{"was": {p}})
		e.post(uid, "/projects/"+p+"/overhaul", url.Values{"was": {task}})
		if e.linked(p) != task {
			t.Fatalf("mit nur einem Recht gelöst")
		}
	}
	// veraltete Seite (anderes Gegenstück): nichts lösen
	if w := e.post(boss, path, url.Values{"was": {p2}}); w.Code != http.StatusConflict || e.linked(p) != task {
		t.Errorf("veraltet: %d", w.Code)
	}
	if w := e.post(boss, "/projects/"+p+"/overhaul", url.Values{"was": {task}}); w.Code != http.StatusOK || e.linked(p) != "" {
		t.Fatalf("lösen: %d %s", w.Code, w.Body.String())
	}
	var n int
	e.must(e.pool.QueryRow(e.ctx, `SELECT (SELECT count(*) FROM projects WHERE id = $1::uuid) + (SELECT count(*) FROM maintenance_tasks WHERE id = $2::uuid)`, p, task).Scan(&n))
	if n != 2 {
		t.Error("beim Lösen gelöscht")
	}

	// archivierte Wartung: kein Verbinden, kein Lösen
	e.exec(`UPDATE maintenance_tasks SET status = 'done', archived_at = now() WHERE id = $1::uuid`, second)
	if w := e.post(boss, "/projects/"+p2+"/overhaul", ovLink(second)); w.Code == http.StatusOK || e.linked(p2) != "" {
		t.Errorf("archiviert verbunden: %d", w.Code)
	}
	e.exec(`UPDATE projects SET overhaul_task_id = $2::uuid WHERE id = $1::uuid`, p2, second)
	if w := e.post(boss, "/projects/"+p2+"/overhaul", url.Values{"was": {second}}); w.Code == http.StatusOK || e.linked(p2) != second {
		t.Errorf("archiviert gelöst: %d", w.Code)
	}
}

func TestOverhaulCreateMaintenanceFromProject(t *testing.T) {
	e := newOVEnv(t)
	plant := e.plant("GUE-D ", e.dA)
	boss := e.person("guep", e.rights(e.dA)...)
	onlyProj := e.person("guepp", "projects.view@"+e.dA, "projects.edit@"+e.dA)
	e.warm()
	bare := e.proj("GUE ohne Anlage", "")
	p := e.proj("GUE Neubau Antrieb", plant)
	e.exec(`UPDATE projects SET start_date = '2026-04-07', responsible_to = $2::uuid WHERE id = $1::uuid`, p, boss)
	e.t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM maintenance_tasks WHERE title LIKE 'GUE %'`)
	})

	if w := e.post(boss, "/projects/"+bare+"/overhaul", ovLink("new")); w.Code == http.StatusOK || e.linked(bare) != "" {
		t.Errorf("ohne Anlage: %d %s", w.Code, w.Body.String())
	}
	if w := e.post(onlyProj, "/projects/"+p+"/overhaul", ovLink("new")); w.Code == http.StatusOK || e.linked(p) != "" {
		t.Errorf("ohne Wartungsrecht: %d", w.Code)
	}
	if w := e.post(boss, "/projects/"+p+"/overhaul", ovLink("new")); w.Code != http.StatusOK {
		t.Fatalf("anlegen: %d %s", w.Code, w.Body.String())
	}
	task := e.linked(p)
	if task == "" {
		t.Fatal("keine Wartung verbunden")
	}
	var title, infra, due, resp string
	e.must(e.pool.QueryRow(e.ctx, `SELECT title, infrastructure_id::text, (due_date AT TIME ZONE 'Europe/Berlin')::date::text, COALESCE(responsible_to::text,'')
		FROM maintenance_tasks WHERE id = $1::uuid`, task).Scan(&title, &infra, &due, &resp))
	if title != "GUE Neubau Antrieb" || infra != plant || due != "2026-04-07" || resp != boss {
		t.Errorf("Wartung: %q %q %q %q", title, infra, due, resp)
	}
}

func TestOverhaulCardAndWidgetSight(t *testing.T) {
	e := newOVEnv(t)
	plant := e.plant("GUE-E ", e.dA)
	both := e.person("guev", e.rights(e.dA)...)
	onlyMaint := e.person("guevm", "maintenance.view@"+e.dA, "maintenance.edit@"+e.dA)
	onlyProj := e.person("guevp", "projects.view@"+e.dA)
	foreign := e.person("guevf", e.rights(e.dB)...)
	e.warm()
	task := e.record(matKinds[3], plant, "")
	e.exec(`UPDATE maintenance_tasks SET title = 'GeheimWartung' WHERE id = $1::uuid`, task)
	p := e.proj("GeheimProjekt", plant)

	if v, html := e.card(both, "maintenance", task); v == nil || v.Linked || !v.MayEdit || !strings.Contains(html, "GeheimProjekt") {
		t.Fatalf("Auswahl: %+v\n%s", v, html)
	}
	if v, html := e.card(onlyMaint, "maintenance", task); v != nil || strings.TrimSpace(html) != "" {
		t.Errorf("ohne Projektrecht: %+v\n%s", v, html)
	}
	e.exec(`UPDATE projects SET overhaul_task_id = $2::uuid WHERE id = $1::uuid`, p, task)

	v, html := e.card(both, "maintenance", task)
	if v == nil || !v.Visible || v.URL != "/projects/"+p || !strings.Contains(html, "GeheimProjekt") {
		t.Errorf("beide: %+v\n%s", v, html)
	}
	v, html = e.card(onlyMaint, "maintenance", task)
	if v == nil || !v.Linked || v.Visible || v.MayEdit || v.Title != "" || v.Status != "" ||
		strings.Contains(html, "GeheimProjekt") || strings.Contains(html, p) || !strings.Contains(html, "verbunden") {
		t.Errorf("Gegenseite verborgen: %+v\n%s", v, html)
	}
	v, html = e.card(onlyProj, "project", p)
	if v == nil || v.Visible || strings.Contains(html, "GeheimWartung") || strings.Contains(html, task) {
		t.Errorf("Wartung verborgen: %+v\n%s", v, html)
	}

	widget := func(uid string) string {
		var role string
		e.must(e.pool.QueryRow(e.ctx, `SELECT COALESCE(role::text, '') FROM users WHERE id = $1::uuid`, uid).Scan(&role))
		ctx := context.WithValue(e.ctx, "user", &users.User{ID: uid, Role: users.Role(role), Active: true})
		got, err := loadListOverhauls(e.h, ctx, uid, WidgetInstance{}, nil)
		e.must(err)
		var b strings.Builder
		items, _ := got.([]listItem)
		for _, it := range items {
			if it.URL == "/projects/"+p || it.URL == "/maintenance/tasks/"+task {
				b.WriteString(it.Title + "|" + it.Sub + "|" + it.URL)
			}
		}
		return b.String()
	}
	if s := widget(both); !strings.Contains(s, "GeheimProjekt") || !strings.Contains(s, "/projects/"+p) {
		t.Errorf("Widget beide: %q", s)
	}
	if s := widget(onlyMaint); !strings.Contains(s, "GeheimWartung") || strings.Contains(s, "GeheimProjekt") || !strings.Contains(s, "Projekt verbunden") {
		t.Errorf("Widget nur Wartung: %q", s)
	}
	if s := widget(onlyProj); !strings.Contains(s, "GeheimProjekt") || strings.Contains(s, "GeheimWartung") || !strings.Contains(s, "Wartung verbunden") {
		t.Errorf("Widget nur Projekt: %q", s)
	}
	if s := widget(foreign); s != "" {
		t.Errorf("Widget fremde Abteilung: %q", s)
	}

	// Hinweis beim Abschluss nur, solange das Projekt offen und sichtbar ist
	if !e.h.overhaulProjectOpen(e.request(both), task) || e.h.overhaulProjectOpen(e.request(onlyMaint), task) {
		t.Error("Hinweis „Projekt noch offen“: Sicht falsch")
	}
	e.exec(`UPDATE projects SET status = 'completed' WHERE id = $1::uuid`, p)
	if e.h.overhaulProjectOpen(e.request(both), task) {
		t.Error("Hinweis trotz abgeschlossenem Projekt")
	}
}

// Prüfbefunde: Speichern im Menüband, abweichende Anlage, Hinweistext je Seite, Widget und Aufräumen.
func TestOverhaulReviewFindings(t *testing.T) {
	e := newOVEnv(t)
	plant, other := e.plant("GUE-F ", e.dA), e.plant("GUE-G ", e.dA)
	far := e.plant("GUE-H ", e.dB)
	both := e.person("guer", e.rights(e.dA)...)
	e.warm()
	task := e.record(matKinds[3], plant, "")
	p := e.proj("GUE Befunde", plant)
	path := "/maintenance/tasks/" + task + "/overhaul"

	// unverbunden: kein Pflichthaken; Speichern ohne Haken (nur Auswahl geändert) ist kein Fehler
	if _, html := e.card(both, "maintenance", task); strings.Contains(html, "required") || strings.Contains(html, "data-band-save") {
		t.Errorf("unverbunden:\n%s", html)
	}
	if w := e.post(both, path, url.Values{"target": {p}}); w.Code != http.StatusOK || strings.Contains(w.Body.String(), `data-act-result="err"`) || e.linked(p) != "" {
		t.Errorf("ohne Haken: %d %s", w.Code, w.Body.String())
	}
	e.exec(`UPDATE projects SET overhaul_task_id = $2::uuid WHERE id = $1::uuid`, p, task)
	// ohne Haken von einer veralteten, unverbundenen Seite: nichts lösen
	if w := e.post(both, path, url.Values{"target": {"new"}}); w.Code != http.StatusOK || e.linked(p) != task {
		t.Errorf("veraltet unverbunden: %d", w.Code)
	}
	v, html := e.card(both, "maintenance", task)
	if !strings.Contains(html, "data-band-save") || v.InfraDiffers || strings.Contains(html, "nicht mehr dieselbe Anlage") {
		t.Errorf("verbunden:\n%s", html)
	}

	// abweichende Anlage: Hinweis auf beiden Seiten
	e.exec(`UPDATE projects SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, p, other)
	for side, id := range map[string]string{"maintenance": task, "project": p} {
		if _, html := e.card(both, side, id); !strings.Contains(html, "nicht mehr dieselbe Anlage") {
			t.Errorf("%s: ohne Hinweis zur Anlage:\n%s", side, html)
		}
	}

	// Hinweis zum offenen Projekt passt zur Seite
	e.exec(`UPDATE maintenance_tasks SET status = 'done' WHERE id = $1::uuid`, task)
	if _, html := e.card(both, "maintenance", task); !strings.Contains(html, "bitte dort von Hand abschließen") {
		t.Errorf("Wartungsseite:\n%s", html)
	}
	if _, html := e.card(both, "project", p); strings.Contains(html, "bitte dort") || !strings.Contains(html, "bitte das Projekt von Hand abschließen") {
		t.Errorf("Projektseite:\n%s", html)
	}

	// Widget: archivierte, erledigte Wartung mit offenem Projekt bleibt; viele fremde davor schneiden nichts ab
	e.exec(`UPDATE maintenance_tasks SET archived_at = now() WHERE id = $1::uuid`, task)
	e.t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM projects WHERE name = 'GUE fremd'`)
		_, _ = e.pool.Exec(bg, `DELETE FROM maintenance_tasks WHERE title = 'GUE fremd'`)
	})
	e.exec(`WITH m AS (INSERT INTO maintenance_tasks (title, type, priority, status, due_date, infrastructure_id, created_by)
			SELECT 'GUE fremd', 'preventive', 'medium', 'open', '2000-01-01', $1::uuid, $2::uuid FROM generate_series(1, 205) RETURNING id)
		INSERT INTO projects (name, infrastructure_id, created_by, overhaul_task_id) SELECT 'GUE fremd', $1::uuid, $2::uuid, id FROM m`, far, e.admin)
	shown := func() bool {
		var role string
		e.must(e.pool.QueryRow(e.ctx, `SELECT COALESCE(role::text, '') FROM users WHERE id = $1::uuid`, both).Scan(&role))
		ctx := context.WithValue(e.ctx, "user", &users.User{ID: both, Role: users.Role(role), Active: true})
		got, err := loadListOverhauls(e.h, ctx, both, WidgetInstance{}, nil)
		e.must(err)
		items, _ := got.([]listItem)
		for _, it := range items {
			if it.URL == "/projects/"+p {
				return true
			}
		}
		return false
	}
	if !shown() {
		t.Error("Widget: archivierte Wartung mit offenem Projekt fehlt")
	}
	e.exec(`UPDATE projects SET status = 'completed' WHERE id = $1::uuid`, p)
	if shown() {
		t.Error("Widget: abgeschlossen und archiviert noch sichtbar")
	}

	// Aufräumen nach gescheitertem Anlegen: nur eine Wartung ohne Projekt wird gelöscht
	loose := e.record(matKinds[3], plant, "")
	count := func(id string) (n int) {
		e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM maintenance_tasks WHERE id = $1::uuid`, id).Scan(&n))
		return
	}
	e.h.overhaulDropNew(e.ctx, task)
	e.h.overhaulDropNew(e.ctx, loose)
	if count(task) != 1 || e.linked(p) != task || count(loose) != 0 {
		t.Errorf("Aufräumen: verbunden %d, lose %d", count(task), count(loose))
	}
}
