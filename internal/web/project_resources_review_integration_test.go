//go:build integration

// Prüfbefunde zu den Projektressourcen (0.82.431).
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run TestResource ./internal/web/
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
)

func (e *resEnv) hints(uid, id string) string {
	e.t.Helper()
	row := e.view(uid).entry(id)
	if row == nil {
		e.t.Fatal("Eintrag fehlt")
	}
	return strings.Join(row.Hints, " | ")
}

func (e *resEnv) planHTML(uid, week string) string {
	e.t.Helper()
	var b strings.Builder
	tmpl, err := e.h.tmpl.Clone()
	e.must(err)
	plan := e.h.resourcePlanFor(e.request(uid), week)
	e.must(bindLang(tmpl, "de").ExecuteTemplate(&b, "planner-resources", &PlannerData{BaseData: BaseData{Lang: "de"}, Res: plan}))
	return b.String()
}

// widget: Treffer dieser beiden Projekte
func (e *resEnv) widget(uid string) []listItem {
	e.t.Helper()
	ctx := context.WithValue(e.ctx, "user", e.request(uid).Context().Value("user"))
	v, err := loadListResources(e.h, ctx, uid, WidgetInstance{}, nil)
	e.must(err)
	items, _ := v.([]listItem)
	var out []listItem
	for _, it := range items {
		if strings.Contains(it.URL, e.project) || strings.Contains(it.URL, e.other) {
			out = append(out, it)
		}
	}
	return out
}

func (e *resEnv) widgetText(uid string) string {
	e.t.Helper()
	var b strings.Builder
	for _, it := range e.widget(uid) {
		b.WriteString(it.Title + " " + it.Sub + " " + it.Badge + "\n")
	}
	return b.String()
}

// 1: Buchungen rechnen im selben Stand wie im Budget – was nach der Rechteprüfung umzieht, zählt nicht.
func TestResourceBookingsRecheckTargets(t *testing.T) {
	e := newResEnv(t)
	boss := e.boss("Chef", e.dA, "timetracking.view_all@"+e.dA)
	e.warm()
	e.time(e.a, "project", e.project, 90)
	e.time(e.a, "maintenance", e.maint, 60)
	moved := e.ovEnv.plant("RES-Umzug ", e.dB)
	old := budgetAfterPrepare
	t.Cleanup(func() { budgetAfterPrepare = old })
	budgetAfterPrepare = func() {
		e.exec(`UPDATE maintenance_tasks SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, e.maint, moved)
	}
	v := e.view(boss)
	if v.Minutes != 90 || !v.HiddenMaint {
		t.Errorf("Summe %d min, HiddenMaint %v", v.Minutes, v.HiddenMaint)
	}
}

// 3: Abwesenheiten ohne Recht; Hinweise nur im Fenster und nur die Überschneidung.
func TestResourceAbsenceWithoutRight(t *testing.T) {
	e := newResEnv(t)
	boss := e.boss("Chef", e.dA, "shifts.view@"+e.dA, "absences.view_all@"+e.dA)
	planner := e.boss("Plan", e.dA, "shifts.view@"+e.dA)
	e.warm()
	long := e.add(boss, e.project, resForm("u:"+e.a, 1, 400, "400"))
	asked := e.add(boss, e.project, resForm("u:"+e.b, 1, 10, "40"))
	e.absence(e.a, "vacation", -30, 300)
	e.absence(e.b, "vacation", 3, 4)
	e.exec(`UPDATE absences SET status = 'pending' WHERE user_id = $1::uuid`, e.b)

	if h := e.hints(planner, asked); h != "" {
		t.Errorf("offener Antrag ohne Recht sichtbar: %s", h)
	}
	if h := e.hints(boss, asked); !strings.Contains(h, "beantragt") || !strings.Contains(h, "Urlaub") {
		t.Errorf("mit Recht: %s", h)
	}
	last := resourceWeeks*7 - 1
	for name, uid := range map[string]string{"ohne Recht": planner, "mit Recht": boss} {
		h := e.hints(uid, long)
		// nur die Überschneidung mit Einsatz und Fenster, nie der volle Zeitraum
		if !strings.Contains(h, isoDay(resDay(1))+" – "+isoDay(resDay(last))) || strings.Contains(h, isoDay(resDay(300))) || strings.Contains(h, isoDay(resDay(-30))) {
			t.Errorf("%s: %s", name, h)
		}
	}
	if h := e.hints(planner, long); strings.Contains(h, "Urlaub") || !strings.Contains(h, "abwesend") {
		t.Errorf("genehmigt ohne Recht: %s", h)
	}
	for _, out := range []string{e.planHTML(planner, ""), e.widgetText(planner)} {
		if strings.Contains(out, "beantragt") || strings.Contains(out, "Urlaub") || strings.Contains(out, isoDay(resDay(300))) {
			t.Errorf("Planer/Widget zeigt zu viel: %s", out)
		}
	}
	// jenseits des Fensters kein Hinweis
	later := e.add(boss, e.project, resForm("u:"+e.a, 100, 110, "8"))
	if h := e.hints(planner, later); h != "" {
		t.Errorf("außerhalb des Fensters: %s", h)
	}
}

// 6: Ein Konflikt, der erst nach dem Fenster liegt, gehört nicht ins Widget.
func TestResourceWidgetOnlyWindow(t *testing.T) {
	e := newResEnv(t)
	boss := e.boss("Chef", e.dA)
	e.warm()
	e.add(boss, e.project, resForm("u:"+e.a, 1, 100, "100"))
	e.add(boss, e.other, resForm("u:"+e.a, 70, 80, "8"))
	if got := e.widget(boss); len(got) != 0 {
		t.Errorf("Widget: %+v", got)
	}
}

// 4: Verborgene Projekte: ein einziger Hinweis ohne Zeitraum und Anzahl.
func TestResourceHiddenProjectOneHint(t *testing.T) {
	e := newResEnv(t)
	boss := e.boss("Chef", e.dA)
	e.warm()
	mine := e.add(boss, e.project, resForm("u:"+e.a, 1, 10, "40"))
	e.add(boss, e.other, resForm("u:"+e.a, 2, 3, "8"))
	e.add(boss, e.other, resForm("u:"+e.a, 5, 6, "8"))
	e.exec(`UPDATE projects SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, e.other, e.ovEnv.plant("RES-Fremd ", e.dB))
	scoped := e.boss("Grenze", e.dA)
	e.warm()
	if code, _ := e.get(scoped, e.other); code != http.StatusForbidden {
		t.Fatalf("Aufbau: Nebenprojekt sollte verborgen sein (%d)", code)
	}
	if h := e.hints(scoped, mine); h != "auch in einem anderen Projekt eingeplant" {
		t.Errorf("Hinweis: %q", h)
	}
}

// 5 und 7: Planer ohne „Schichtplan ansehen“ und beim Zurückblättern.
func TestResourcePlannerNoRightAndPast(t *testing.T) {
	e := newResEnv(t)
	boss := e.boss("Chef", e.dA, "shifts.view@"+e.dA)
	bare := e.boss("Ohne", e.dA)
	e.warm()
	e.add(boss, e.project, resForm("u:"+e.a, -70, -60, "10"))
	e.add(boss, e.other, resForm("u:"+e.a, -65, -62, "10"))
	html := e.planHTML(bare, "")
	if !strings.Contains(html, "Schichtplan ansehen") || strings.Contains(html, "nichts geplant") {
		t.Errorf("ohne Recht:\n%s", html)
	}
	if html := e.planHTML(boss, resDay(-70)); !strings.Contains(html, "Doppelbelegung") {
		t.Errorf("Vergangenheit:\n%s", html)
	}
}

// 9: Wird das Projekt während des Speicherns fremd, wird nichts geschrieben.
func TestResourceRightsRecheckedBeforeWrite(t *testing.T) {
	e := newResEnv(t)
	boss := e.boss("Chef", e.dA)
	e.warm()
	id := e.add(boss, e.project, resForm("u:"+e.a, 1, 5, "10"))
	away := e.ovEnv.plant("RES-Weg ", e.dB)
	old := resourceBeforeWrite
	t.Cleanup(func() { resourceBeforeWrite = old })
	change := resForm("u:"+e.a, 1, 5, "99")
	change.Set("stand", e.stand(id))
	for name, call := range map[string]struct {
		path string
		form url.Values
	}{
		"anlegen":   {e.path(e.project), resForm("u:"+e.b, 1, 5, "8")},
		"ändern":    {e.path(e.project) + "/" + id, change},
		"entfernen": {e.path(e.project) + "/" + id + "/remove", url.Values{"stand": {e.stand(id)}}},
	} {
		resourceBeforeWrite = func() {
			e.exec(`UPDATE projects SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, e.project, away)
		}
		w := e.post(boss, call.path, call.form)
		if !strings.Contains(w.Body.String(), "Keine Berechtigung") {
			t.Errorf("%s: %s", name, w.Body.String())
		}
		resourceBeforeWrite = old
		e.exec(`UPDATE projects SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, e.project, e.plant)
	}
	if got := e.id(`SELECT count(*)::text || ' ' || sum(hours)::text FROM project_resources WHERE project_id = $1::uuid AND removed_at IS NULL`, e.project); got != "1 10.00" {
		t.Errorf("geschrieben: %s", got)
	}
}

// 10: Abteilung löschen – die Planzeile verschwindet nicht spurlos.
func TestResourceDepartmentDeleteLeavesHistory(t *testing.T) {
	e := newResEnv(t)
	admin := e.user("resdeptadmin", "admin", false)
	dept := e.id(`INSERT INTO departments (name) VALUES ('RES Weg ' || $1::text) RETURNING id::text`, e.sfx+time.Now().Format("150405.000000"))
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM departments WHERE id = $1::uuid`, dept) })
	e.warm()
	e.exec(`INSERT INTO project_resources (project_id, department_id, from_date, to_date, hours) VALUES ($1::uuid, $2::uuid, $3::date, $3::date, 1)`, e.project, dept, resDay(1))
	r := chi.NewRouter()
	r.Post("/admin/departments/{id}/delete", e.h.DepartmentDeleteWeb)
	del := httptest.NewRequest(http.MethodPost, "/admin/departments/"+dept+"/delete", nil).WithContext(e.request(admin).Context())
	r.ServeHTTP(httptest.NewRecorder(), del)
	var left, noted int
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM departments WHERE id = $1::uuid`, dept).Scan(&left))
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM record_history WHERE ref_id = $1::uuid AND message = 'Ressource entfernt: Abteilung gelöscht'`, e.project).Scan(&noted))
	if left != 0 || noted != 1 {
		t.Errorf("Abteilung noch da: %d, Verlauf: %d", left, noted)
	}
}
