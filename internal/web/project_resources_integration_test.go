//go:build integration

// Generalüberholung Teil 3: Ressourcen am Projekt (project_resources.go, Migration 484).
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

	"pdh/internal/core/masterdata"
)

type resEnv struct {
	*ovEnv
	plant, project, other, task, maint string
	a, b, far, firm                    string // a, b in Abteilung A, far in Abteilung B
	day                                int
}

func newResEnv(t *testing.T) *resEnv {
	e := &resEnv{ovEnv: newOVEnv(t)}
	r := chi.NewRouter()
	r.Use(NonCanonicalUUIDPathMiddleware, e.h.PermissionGateMiddleware, e.h.ArchivedWriteGuard)
	e.h.resourceRoutes(r.With(e.h.authMiddleware, e.h.DepartmentScopeMiddleware))
	e.web = r
	e.plant = e.ovEnv.plant("RES-Anlage ", e.dA)
	e.project = e.proj("RES Projekt", e.plant)
	e.other = e.proj("RES Nebenprojekt", e.plant)
	e.task = e.record(matKinds[2], e.plant, "")
	e.maint = e.record(matKinds[3], e.plant, "")
	e.exec(`UPDATE tasks SET project_id = $2::uuid WHERE id = $1::uuid`, e.task, e.project)
	e.exec(`UPDATE projects SET overhaul_task_id = $2::uuid WHERE id = $1::uuid`, e.project, e.maint)
	e.a, e.b, e.far = e.worker("Anna", e.dA), e.worker("Bodo", e.dA), e.worker("Fremda", e.dB)
	e.firm = e.id(`INSERT INTO business_partners (name, kind, created_by) VALUES ('RES Firma ' || $1::text, 'supplier', $2::uuid) RETURNING id::text`, e.sfx, e.admin)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM time_entries WHERE ref_id = ANY($1::uuid[])`, []string{e.project, e.other, e.task, e.maint})
		_, _ = e.pool.Exec(bg, `DELETE FROM project_resources WHERE project_id = ANY($1::uuid[])`, []string{e.project, e.other})
		_, _ = e.pool.Exec(bg, `DELETE FROM absences WHERE user_id = ANY($1::uuid[])`, []string{e.a, e.b, e.far})
		_, _ = e.pool.Exec(bg, `DELETE FROM project_resources WHERE partner_id = $1::uuid`, e.firm)
		_, _ = e.pool.Exec(bg, `DELETE FROM business_partners WHERE id = $1::uuid`, e.firm)
	})
	return e
}

func (e *resEnv) worker(name, dept string, grants ...string) string {
	e.t.Helper()
	id := e.person("res"+name, grants...)
	e.exec(`UPDATE users SET first_name = $2, last_name = 'Res', department_id = $3::uuid WHERE id = $1::uuid`, id, name, dept)
	return id
}

func (e *resEnv) boss(name, dept string, extra ...string) string {
	e.t.Helper()
	return e.worker(name, dept, append([]string{"projects.view@" + dept, "projects.edit@" + dept, "maintenance.view@" + dept}, extra...)...)
}

// in: Datum in n Tagen (Ortstag).
func resDay(n int) string { return time.Now().In(workLocation).AddDate(0, 0, n).Format(dayISO) }

func resForm(who string, from, to int, hours string) url.Values {
	return url.Values{"who": {who}, "from": {resDay(from)}, "to": {resDay(to)}, "hours": {hours}, "note": {""}}
}

func (e *resEnv) path(project string) string { return "/projects/" + project + "/resources" }

func (e *resEnv) add(uid, project string, f url.Values) string {
	e.t.Helper()
	w := e.post(uid, e.path(project), f)
	if w.Code != http.StatusOK || w.Header().Get("X-PDH-Status") != "" || !strings.Contains(w.Body.String(), "Gespeichert") {
		e.t.Fatalf("anlegen: %d %s", w.Code, w.Body.String())
	}
	return e.id(`SELECT id::text FROM project_resources WHERE project_id = $1::uuid AND removed_at IS NULL ORDER BY created_at DESC, id DESC LIMIT 1`, project)
}

func (e *resEnv) stand(id string) string {
	return e.id(`SELECT `+budgetStandSQL+` FROM project_resources WHERE id = $1::uuid`, id)
}

func (e *resEnv) count(project string) (n int) {
	e.t.Helper()
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM project_resources WHERE project_id = $1::uuid AND removed_at IS NULL`, project).Scan(&n))
	return
}

func (e *resEnv) get(uid, project string) (int, string) {
	e.t.Helper()
	req := httptest.NewRequest(http.MethodGet, e.path(project), nil)
	req.AddCookie(e.cookie(uid))
	w := httptest.NewRecorder()
	e.web.ServeHTTP(w, req)
	return w.Code, w.Body.String()
}

func (e *resEnv) view(uid string) *resourceView {
	e.t.Helper()
	v := e.h.resourceViewFor(e.request(uid), e.project)
	if v.Failed {
		e.t.Fatal("Ressourcen nicht geladen")
	}
	return v
}

func (v *resourceView) entry(id string) *resourceRow {
	for i := range v.Rows {
		if v.Rows[i].ID == id {
			return &v.Rows[i]
		}
	}
	return nil
}

func (v *resourceView) sum(name string) *resourceSum {
	for i := range v.Sums {
		if strings.HasPrefix(v.Sums[i].Name, name) {
			return &v.Sums[i]
		}
	}
	return nil
}

func (e *resEnv) time(uid, ref, id string, min int) {
	e.t.Helper()
	e.day += 2
	q := `INSERT INTO time_entries (user_id, ref_type, ref_id, started_at, ended_at, duration_min) VALUES ($1::uuid, $2::time_ref_type, $3::uuid,
		now() - make_interval(days => $5::int), now() - make_interval(days => $5::int) + make_interval(mins => $4::int), $4::int)`
	if ref == "task" {
		q = strings.Replace(q, "$2::time_ref_type", "$2", 1)
	}
	e.exec(q, uid, ref, id, min, e.day)
}

func (e *resEnv) absence(uid, typ string, from, to int) {
	e.t.Helper()
	e.exec(`INSERT INTO absences (user_id, type, status, start_date, end_date, days) VALUES ($1::uuid, $2::text::absence_type, 'approved', $3::date, $4::date, 1)`,
		uid, typ, resDay(from), resDay(to))
}

func TestResourceAddChangeRemove(t *testing.T) {
	e := newResEnv(t)
	boss := e.boss("Chef", e.dA)
	reader := e.worker("Lese", e.dA, "projects.view@"+e.dA)
	stranger := e.boss("Weit", e.dB)
	e.warm()

	id := e.add(boss, e.project, resForm("u:"+e.a, 1, 5, "40"))
	e.add(boss, e.project, resForm("d:"+e.dA, 1, 5, "12,5"))
	e.add(boss, e.project, resForm("p:"+e.firm, 1, 5, "8"))
	if n := e.count(e.project); n != 3 {
		t.Fatalf("%d Einträge", n)
	}
	for name, f := range map[string]url.Values{
		"ohne Wer":          resForm("", 1, 5, "8"),
		"zwei in einem":     resForm("u:"+e.a+",d:"+e.dA, 1, 5, "8"),
		"Ende vor Beginn":   resForm("u:"+e.b, 5, 1, "8"),
		"ohne Stunden":      resForm("u:"+e.b, 1, 5, ""),
		"null Stunden":      resForm("u:"+e.b, 1, 5, "0"),
		"negativ":           resForm("u:"+e.b, 1, 5, "-4"),
		"doppelt geschickt": resForm("u:"+e.a, 1, 5, "40"),
		"Firma unbekannt":   resForm("p:"+e.project, 1, 5, "8"),
		"Person unbekannt":  resForm("u:"+e.project, 1, 5, "8"),
		"Person fremd":      resForm("u:"+e.far, 1, 5, "8"),
		"Abteilung fremd":   resForm("d:"+e.dB, 1, 5, "8"),
	} {
		w := e.post(boss, e.path(e.project), f)
		if !strings.Contains(w.Body.String(), `data-act-result="err"`) || strings.Contains(w.Body.String(), "Fremda") {
			t.Errorf("%s: angenommen oder Name verraten: %s", name, w.Body.String())
		}
	}
	// fremde und unbekannte Person: dieselbe Meldung
	far := e.post(boss, e.path(e.project), resForm("u:"+e.far, 1, 5, "8")).Body.String()
	unknown := e.post(boss, e.path(e.project), resForm("u:"+e.project, 1, 5, "8")).Body.String()
	if far != unknown {
		t.Errorf("Meldungen unterscheiden sich: %q %q", far, unknown)
	}
	for _, uid := range []string{reader, stranger} {
		e.post(uid, e.path(e.project), resForm("u:"+e.b, 1, 5, "8"))
		e.post(uid, e.path(e.project)+"/"+id+"/remove", url.Values{"stand": {e.stand(id)}})
	}
	if n := e.count(e.project); n != 3 {
		t.Fatalf("ohne Recht geschrieben: %d Einträge", n)
	}
	if code, _ := e.get(reader, e.project); code != http.StatusOK {
		t.Errorf("lesen: %d", code)
	}
	if code, body := e.get(stranger, e.project); code != http.StatusForbidden || strings.Contains(body, "Anna") {
		t.Errorf("fremde Abteilung liest: %d", code)
	}
	// Auswahlliste: nur die eigene Abteilung
	if _, body := e.get(boss, e.project); !strings.Contains(body, "Bodo Res") || strings.Contains(body, "Fremda") || strings.Contains(body, `value="d:`+e.dB) {
		t.Errorf("Auswahlliste:\n%s", body)
	}
	if _, body := e.get(reader, e.project); strings.Contains(body, `name="who"`) {
		t.Error("Formular ohne Recht")
	}

	// Ändern mit altem Stand: abgelehnt
	old := e.stand(id)
	f := resForm("u:"+e.a, 2, 6, "16")
	f.Set("stand", old)
	w := e.post(boss, e.path(e.project)+"/"+id, f)
	if !strings.Contains(w.Body.String(), "Gespeichert") || !strings.Contains(w.Body.String(), "<details open") {
		t.Fatalf("ändern: %d %s", w.Code, w.Body.String())
	}
	f.Set("hours", "99")
	w = e.post(boss, e.path(e.project)+"/"+id, f)
	if !strings.Contains(w.Body.String(), "inzwischen geändert") || w.Header().Get("X-PDH-Status") == "" && w.Code != http.StatusConflict {
		t.Errorf("alter Stand: %d %s", w.Code, w.Body.String())
	}
	if h := e.id(`SELECT hours::text FROM project_resources WHERE id = $1::uuid`, id); h != "16.00" {
		t.Errorf("Stunden %s", h)
	}
	e.post(boss, e.path(e.project)+"/"+id+"/remove", url.Values{"stand": {old}})
	if e.count(e.project) != 3 {
		t.Error("mit altem Stand entfernt")
	}
	// ein Eintrag eines anderen Projekts ist über diesen Weg nicht erreichbar
	e.post(boss, e.path(e.other)+"/"+id+"/remove", url.Values{"stand": {e.stand(id)}})
	if e.count(e.project) != 3 {
		t.Error("über fremdes Projekt entfernt")
	}
	e.post(boss, e.path(e.project)+"/"+id+"/remove", url.Values{"stand": {e.stand(id)}})
	if e.count(e.project) != 2 {
		t.Error("nicht entfernt")
	}
	var names int
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM record_history WHERE ref_id = $1::uuid AND message ILIKE '%Anna%'`, e.project).Scan(&names))
	if names != 0 {
		t.Error("Verlauf nennt Namen")
	}
}

func TestResourceBookedHoursCountOnce(t *testing.T) {
	e := newResEnv(t)
	boss := e.boss("Chef", e.dA, "timetracking.view_all@"+e.dA, "projects.budget_view@"+e.dA)
	reader := e.worker("Lese", e.dA, "projects.view@"+e.dA, "maintenance.view@"+e.dA)
	e.warm()
	e.add(boss, e.project, resForm("u:"+e.a, 1, 5, "10"))
	e.add(boss, e.project, resForm("u:"+e.a, 8, 9, "6"))
	e.add(boss, e.project, resForm("d:"+e.dA, 1, 5, "20"))
	e.time(e.a, "project", e.project, 90)
	e.time(e.a, "task", e.task, 30)
	e.time(e.b, "maintenance", e.maint, 60) // ohne eigenen Eintrag: zählt bei der Abteilung
	e.time(e.far, "project", e.project, 45) // nicht verplant, fremde Abteilung
	v := e.view(boss)
	if v.Minutes != 225 {
		t.Errorf("Summe %d min, erwartet 225", v.Minutes)
	}
	budget := e.h.budgetSums(e.request(boss), []string{e.project})[e.project]
	if budget == nil || budget.Minutes != v.Minutes {
		t.Errorf("Budget rechnet anders: %+v", budget)
	}
	if s := v.sum("Anna"); s == nil || s.Planned != "16,00 h" || s.Booked != "2,00 h" {
		t.Errorf("Anna: %+v", s)
	}
	dept := ""
	e.must(e.pool.QueryRow(e.ctx, `SELECT name FROM departments WHERE id = $1::uuid`, e.dA).Scan(&dept))
	if s := v.sum(dept); s == nil || s.Booked != "1,00 h" {
		t.Errorf("Abteilung: %+v", s)
	}
	if v.Unplanned != "0,75 h" {
		t.Errorf("ohne Eintrag: %q", v.Unplanned)
	}
	// ohne „Zeiten aller sehen“: Gesamtsumme ja, fremde Einzelstunden nein
	r := e.view(reader)
	if r.Minutes != 225 {
		t.Errorf("Leser: Summe %d", r.Minutes)
	}
	if s := r.sum("Anna"); s == nil || s.Booked != "–" || s.Planned != "16,00 h" {
		t.Errorf("Leser sieht Stunden: %+v", s)
	}
	// nichts einzeln sichtbar: alles steht in der einen Restzeile
	if s := r.sum(dept); s == nil || s.Booked != "–" || r.Unplanned != "3,75 h" {
		t.Errorf("Leser Abteilung: %+v, Rest %q", s, r.Unplanned)
	}
	if _, body := e.get(reader, e.project); !strings.Contains(body, "Übrige und nicht einzeln sichtbare Buchungen") {
		t.Error("Restzeile fehlt")
	}

	// Eintrag außerhalb der eigenen Abteilungsgrenze: ohne Name, Notiz und gebuchte Stunden, nicht änderbar
	hidden := e.id(`INSERT INTO project_resources (project_id, user_id, from_date, to_date, hours, note) VALUES ($1::uuid, $2::uuid, $3::date, $4::date, 4, 'Fremdnotiz') RETURNING id::text`,
		e.project, e.far, resDay(1), resDay(2))
	v = e.view(boss)
	row := v.entry(hidden)
	if row == nil || !row.Hidden || row.MayEdit || strings.Contains(row.Name, "Fremda") || row.Note != "" {
		t.Errorf("fremder Eintrag: %+v", row)
	}
	_, body := e.get(boss, e.project)
	if strings.Contains(body, "Fremda") || strings.Contains(body, "Fremdnotiz") || strings.Contains(body, e.far) {
		t.Errorf("fremde Person verraten:\n%s", body)
	}
	f := resForm("u:"+e.a, 1, 2, "1")
	f.Set("stand", e.stand(hidden))
	e.post(boss, e.path(e.project)+"/"+hidden, f)
	e.post(boss, e.path(e.project)+"/"+hidden+"/remove", url.Values{"stand": {e.stand(hidden)}})
	if h := e.id(`SELECT hours::text || COALESCE(removed_at::text, '') FROM project_resources WHERE id = $1::uuid`, hidden); h != "4.00" {
		t.Errorf("fremder Eintrag geändert: %s", h)
	}
}

func TestResourceHints(t *testing.T) {
	e := newResEnv(t)
	boss := e.boss("Chef", e.dA, "shifts.view@"+e.dA, "absences.view_all@"+e.dA)
	planner := e.boss("Plan", e.dA, "shifts.view@"+e.dA)
	bare := e.boss("Ohne", e.dA)
	e.warm()
	mine := e.add(boss, e.project, resForm("u:"+e.a, 1, 10, "40"))
	vac := e.add(boss, e.project, resForm("u:"+e.b, 1, 10, "40"))
	free := e.add(boss, e.project, resForm("u:"+e.a, 20, 21, "8"))
	e.add(boss, e.other, resForm("u:"+e.a, 5, 12, "8"))
	e.absence(e.a, "sick", 3, 4)
	e.absence(e.b, "vacation", 3, 4)

	hints := func(uid, id string) string {
		row := e.view(uid).entry(id)
		if row == nil {
			t.Fatal("Eintrag fehlt")
		}
		return strings.Join(row.Hints, " | ")
	}
	if h := hints(boss, mine); !strings.Contains(h, "Doppelbelegung") || !strings.Contains(h, "RES Nebenprojekt") || !strings.Contains(h, "Krank") {
		t.Errorf("Hinweise: %s", h)
	}
	if h := hints(boss, free); h != "" {
		t.Errorf("ohne Überschneidung: %s", h)
	}
	for name, uid := range map[string]string{"ohne Grundrecht": planner, "ohne Planer": bare} {
		if h := hints(uid, mine); strings.Contains(h, "Krank") || !strings.Contains(h, "abwesend") {
			t.Errorf("%s: %s", name, h)
		}
	}
	// ohne Recht an Abwesenheiten auch mit Schichtplan kein Grund
	if h := hints(planner, vac); strings.Contains(h, "Urlaub") || !strings.Contains(h, "abwesend") {
		t.Errorf("Urlaub mit Schichtplan: %s", h)
	}
	if h := hints(bare, vac); strings.Contains(h, "Urlaub") || !strings.Contains(h, "abwesend") {
		t.Errorf("Urlaub ohne Planer: %s", h)
	}
	// verborgenes Projekt: ohne Namen
	e.exec(`UPDATE projects SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, e.other, e.ovEnv.plant("RES-Fremd ", e.dB))
	e.warm()
	scoped := e.boss("Grenze", e.dA, "shifts.view@"+e.dA)
	e.warm()
	if code, _ := e.get(scoped, e.other); code == http.StatusForbidden {
		if h := hints(scoped, mine); !strings.Contains(h, "in einem anderen Projekt") || strings.Contains(h, "Nebenprojekt") {
			t.Errorf("verborgenes Projekt: %s", h)
		}
	} else {
		t.Fatalf("Aufbau: Nebenprojekt sollte verborgen sein (%d)", code)
	}
	// erledigte Projekte zählen nicht als Doppelbelegung
	e.exec(`UPDATE projects SET status = 'completed' WHERE id = $1::uuid`, e.other)
	if h := hints(boss, mine); strings.Contains(h, "Doppelbelegung") {
		t.Errorf("erledigt: %s", h)
	}
}

// Echte Admin-Rolle und Person mit Rechten überall: andere SQL-Zweige als mit Abteilungsrecht.
func TestResourceGlobalAndAdmin(t *testing.T) {
	e := newResEnv(t)
	global := e.worker("Global", e.dA, "projects.view", "projects.edit", "timetracking.view_all", "shifts.view", "absences.view_all")
	admin := e.user("resadmin", "admin", false)
	e.warm()
	for _, uid := range []string{global, admin} {
		id := e.add(uid, e.project, resForm("u:"+e.far, 1, 3, "8"))
		e.time(e.far, "project", e.project, 30)
		v := e.view(uid)
		if row := v.entry(id); row == nil || row.Hidden || !strings.HasPrefix(row.Name, "Fremda") {
			t.Fatalf("Eintrag: %+v", row)
		}
		if s := v.sum("Fremda"); s == nil || s.Booked == "–" {
			t.Errorf("gebucht: %+v", s)
		}
		if code, _ := e.get(uid, e.project); code != http.StatusOK {
			t.Errorf("Reiter: %d", code)
		}
		if p := e.h.resourcePlanFor(e.request(uid), ""); p.Failed || len(p.Rows) == 0 {
			t.Errorf("Planer: %+v", p)
		}
		ctx := context.WithValue(e.ctx, "user", e.request(uid).Context().Value("user"))
		if _, err := loadListResources(e.h, ctx, uid, WidgetInstance{}, nil); err != nil {
			t.Errorf("Widget: %v", err)
		}
		e.exec(`UPDATE project_resources SET removed_at = now() WHERE id = $1::uuid`, id)
	}
}

func TestResourcePlannerAndWidget(t *testing.T) {
	e := newResEnv(t)
	boss := e.boss("Chef", e.dA, "shifts.view@"+e.dA)
	foreign := e.boss("Weit", e.dB, "shifts.view@"+e.dB)
	nothing := e.worker("Nix", e.dA)
	e.warm()
	e.add(boss, e.project, resForm("u:"+e.a, 1, 5, "10"))
	e.add(boss, e.other, resForm("u:"+e.a, 2, 6, "10"))
	e.add(boss, e.project, resForm("u:"+e.b, 1, 5, "10"))
	e.add(boss, e.project, resForm("p:"+e.firm, 1, 5, "10"))
	e.absence(e.b, "sick", 2, 3)

	plan := e.h.resourcePlanFor(e.request(boss), "")
	var own []resourcePlanRow
	for _, r := range plan.Rows {
		if r.ProjectID == e.project || r.ProjectID == e.other {
			own = append(own, r)
		}
	}
	if len(own) != 4 {
		t.Fatalf("Planer: %+v", plan.Rows)
	}
	var b strings.Builder
	tmpl, err := e.h.tmpl.Clone()
	e.must(err)
	e.must(bindLang(tmpl, "de").ExecuteTemplate(&b, "planner-resources", &PlannerData{BaseData: BaseData{Lang: "de"}, Res: plan}))
	if !strings.Contains(b.String(), "Doppelbelegung") || !strings.Contains(b.String(), "abwesend") || strings.Contains(b.String(), "Krank") {
		t.Errorf("Planer-Ansicht:\n%s", b.String())
	}
	for _, r := range e.h.resourcePlanFor(e.request(foreign), "").Rows {
		if r.ProjectID == e.project || r.ProjectID == e.other {
			t.Errorf("fremde Abteilung sieht im Planer: %+v", r)
		}
	}

	load := func(uid string) []listItem {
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
	got := load(boss)
	if len(got) != 3 { // Anna in beiden Projekten, Bodo abwesend; die Firma hat keinen Engpass
		t.Errorf("Widget: %+v", got)
	}
	for _, it := range got {
		if strings.Contains(it.Sub+it.Title+it.Badge, "Krank") {
			t.Errorf("Widget nennt den Grund: %+v", it)
		}
	}
	for _, uid := range []string{foreign, nothing} {
		if got := load(uid); len(got) != 0 {
			t.Errorf("Widget ohne Sicht: %+v", got)
		}
	}
}

func TestResourceMergePartner(t *testing.T) {
	e := newResEnv(t)
	boss := e.boss("Chef", e.dA)
	e.warm()
	id := e.add(boss, e.project, resForm("p:"+e.firm, 1, 5, "10"))
	dst := e.id(`INSERT INTO business_partners (name, kind, created_by) VALUES ('RES Ziel ' || $1::text, 'supplier', $2::uuid) RETURNING id::text`, e.sfx, e.admin)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM project_resources WHERE partner_id = $1::uuid`, dst)
		_, _ = e.pool.Exec(bg, `UPDATE business_partners SET merged_into_id = NULL WHERE merged_into_id = $1::uuid`, dst)
		_, _ = e.pool.Exec(bg, `DELETE FROM business_partners WHERE id = $1::uuid`, dst)
	})
	_, err := masterdata.Merge(e.ctx, e.pool, masterdata.Partner, e.firm, dst, "Test", e.admin, "Test")
	e.must(err)
	if got := e.id(`SELECT partner_id::text FROM project_resources WHERE id = $1::uuid`, id); got != dst {
		t.Errorf("nicht umgehängt: %s", got)
	}
}
