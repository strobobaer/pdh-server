//go:build integration

// Projekt- und Meilensteinprotokoll gegen die Datenbank: Sicht je Aufgabe, Auszug, Zeitsumme,
// Festsetzen mit der Freigabe, Pflichtgrund beim Verschieben, Texte und Zeitplan.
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

	"pdh/internal/modules/projects"
	"pdh/internal/modules/protocol"
)

type projectFixture struct {
	*protoEnv
	boss, clerk, outsider            string
	project, ms, taskA, taskB, deptA string
}

func newProjectFixture(t *testing.T) *projectFixture {
	t.Helper()
	e := newProtoEnv(t)
	e.h.projects = projects.NewService(projects.NewRepository(e.pool))
	f := &projectFixture{protoEnv: e, deptA: e.dept("PrA")}
	deptB := e.dept("PrB")
	infraA, infraB := e.infra("PrAnlageA ", f.deptA, ""), e.infra("PrAnlageB ", deptB, "")
	f.boss = e.person("pboss", "", permFormsView, permFormsCreate, permFormsRelease, permFormsAdmin,
		"projects.view", "projects.edit", "tasks.view", "maintenance.view")
	f.clerk = e.person("pclerk", f.deptA)
	for _, p := range []string{permFormsView, permFormsCreate, "projects.view", "tasks.view"} {
		e.grant(f.clerk, p, f.deptA, true)
	}
	f.outsider = e.person("pout", "")
	e.warm()
	f.project = e.id(`INSERT INTO projects (name, description, created_by, responsible_to, infrastructure_id, start_date)
		VALUES ($1, 'Halle erweitern', $2::uuid, $2::uuid, $3::uuid, CURRENT_DATE - 30) RETURNING id::text`, "PP Projekt "+e.sfx, f.boss, infraA)
	task := func(title, infra, status string) string {
		return e.id(`INSERT INTO tasks (title, description, project_id, infrastructure_id, created_by, status, resolved_at)
			VALUES ($1, '', $2::uuid, $3::uuid, $4::uuid, $5::varchar, CASE WHEN $5::text = 'resolved' THEN now() END) RETURNING id::text`,
			title+e.sfx, f.project, infra, f.boss, status)
	}
	f.taskA, f.taskB = task("Plan gezeichnet ", infraA, "resolved"), task("Kran bestellen ", infraB, "open")
	e.exec(`INSERT INTO time_entries (user_id, ref_type, ref_id, infrastructure_id, started_at, ended_at, duration_min)
		VALUES ($1::uuid, 'task', $2::uuid, $3::uuid, now() - interval '2 hours', now() - interval '1 hour', 60)`, f.boss, f.taskA, infraA)
	f.ms = e.id(`INSERT INTO project_milestones (project_id, name, planned_date, created_by)
		VALUES ($1::uuid, $2, CURRENT_DATE + 10, $3::uuid) RETURNING id::text`, f.project, "Fundament "+e.sfx, f.boss)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM protocols WHERE subject_id = $1::uuid AND state = 'draft'`, f.project)
		_, _ = e.pool.Exec(bg, `DELETE FROM doc_schedules WHERE subject_id = $1::uuid`, f.project)
		_, _ = e.pool.Exec(bg, `DELETE FROM time_entries WHERE ref_id = ANY($1::uuid[])`, []string{f.taskA, f.taskB})
		_, _ = e.pool.Exec(bg, `DELETE FROM tasks WHERE project_id = $1::uuid`, f.project)
		_, _ = e.pool.Exec(bg, `DELETE FROM projects WHERE id = $1::uuid`, f.project)
	})
	return f
}

func (f *projectFixture) post(uid string) *http.Request {
	return f.req(uid, "POST", "/", url.Values{})
}

func (f *projectFixture) create(uid string, types ...string) *protocol.Protocol {
	f.t.Helper()
	id, err := f.h.createProjectProtocolBy(f.post(uid), projectSel{ID: f.project, Types: types, Participants: "Team Nord"})
	f.must(err)
	p, err := f.h.protoStore().Get(f.ctx, id)
	f.must(err)
	return p
}

func (f *projectFixture) text(sql string) string { return f.id(sql, f.ms) }

func TestProtocolProjectSightAndFixIntegration(t *testing.T) {
	f := newProjectFixture(t)

	if _, err := f.h.createProjectProtocolBy(f.post(f.outsider), projectSel{ID: f.project}); err == nil {
		t.Error("ohne Recht erstellt")
	}
	// Abteilung A: die Aufgabe der Abteilung B fehlt, der Stand heißt „Auszug“
	part := f.create(f.clerk)
	if got := tableText(part, "done") + tableText(part, "open"); !part.Partial || strings.Contains(got, "Kran bestellen") || !strings.Contains(got, "Plan gezeichnet") {
		t.Errorf("Abteilung A: Auszug %v, %q", part.Partial, got)
	}
	f.exec(`DELETE FROM protocols WHERE id = $1::uuid`, part.ID)

	p := f.create(f.boss)
	if p.Partial || !strings.HasPrefix(p.Number, "PP") || p.SubjectType != scopeProject || p.SubjectID != f.project {
		t.Fatalf("Kopf: %q Auszug %v %q", p.Number, p.Partial, p.SubjectType)
	}
	if got := tableText(p, "open"); !strings.Contains(got, "Kran bestellen") {
		t.Errorf("offen: %q", got)
	}
	if got := tableText(p, "times"); !strings.Contains(got, durationText(60)) {
		t.Errorf("Zeiten: %q", got)
	}
	if got := tableText(p, "milestones"); !strings.Contains(got, "Fundament") {
		t.Errorf("Meilensteine: %q", got)
	}
	// wer eine enthaltene Aufgabe nicht sieht, öffnet das Protokoll nicht
	if f.h.protoCanView(f.post(f.clerk), p) {
		t.Error("Abteilung A öffnet ein Protokoll mit Aufgaben der Abteilung B")
	}
	if !f.h.protoCanView(f.post(f.boss), p) {
		t.Error("Leitung darf nicht öffnen")
	}

	// geänderter Meilenstein nach dem Erzeugen: nicht festsetzen
	f.exec(`UPDATE project_milestones SET planned_date = CURRENT_DATE + 12 WHERE id = $1::uuid`, f.ms)
	if err := f.h.releaseProtocol(f.post(f.boss), p.ID); err == nil {
		t.Fatal("Freigabe trotz geändertem Meilenstein")
	}
	f.must(f.h.regenerateProtocol(f.post(f.boss), p.ID))
	f.must(f.h.releaseProtocol(f.post(f.boss), p.ID))
	baseline := f.text(`SELECT COALESCE(baseline_date::text, '') || '|' || baseline_protocol FROM project_milestones WHERE id = $1::uuid`)
	if want := time.Now().AddDate(0, 0, 12).Format("2006-01-02") + "|" + p.Number; baseline != want {
		t.Fatalf("festgesetzt: %q statt %q", baseline, want)
	}

	// Verschieben eines festgesetzten Termins: ohne Grund nicht
	router := chi.NewRouter()
	router.Post("/projects/{id}/milestones/{mid}/status", f.h.MilestoneStatusWeb)
	router.Post("/projects/{id}/milestones/{mid}", f.h.MilestoneUpdateWeb)
	do := func(path string, form url.Values) {
		// der Termin kann je nach Ausführungstag auf ein Wochenende fallen: so lassen statt Rückfrage (409)
		form.Set("confirm_due", "1")
		req := f.req(f.boss, "POST", path, form)
		req.Header.Set("HX-Request", "true")
		router.ServeHTTP(httptest.NewRecorder(), req.WithContext(context.WithValue(req.Context(), "user", getUser(req))))
	}
	base := "/projects/" + f.project + "/milestones/" + f.ms
	later := time.Now().AddDate(0, 0, 20).Format("2006-01-02")
	do(base+"/status", url.Values{"act": {"forecast"}, "forecast_date": {later}})
	do(base, url.Values{"name": {"Fundament " + f.sfx}, "planned_date": {later}})
	if got := f.text(`SELECT planned_date::text || COALESCE(forecast_date::text, '') FROM project_milestones WHERE id = $1::uuid`); strings.Contains(got, later) {
		t.Fatalf("ohne Grund verschoben: %q", got)
	}
	do(base+"/status", url.Values{"act": {"forecast"}, "forecast_date": {later}, "reason": {"Lieferung verspätet"}})
	if got := f.text(`SELECT COALESCE(forecast_date::text, '') || '|' || shift_reason FROM project_milestones WHERE id = $1::uuid`); got != later+"|Lieferung verspätet" {
		t.Fatalf("mit Grund: %q", got)
	}

	// nur Meilensteine: Meilensteinprotokoll mit Abweichung und Grund, ohne Vorgänge
	m := f.create(f.boss, secMilestones)
	if !strings.HasPrefix(m.Title, "Meilensteinprotokoll ") || len(m.Records) != 0 {
		t.Errorf("Titel %q, %d Vorgänge", m.Title, len(m.Records))
	}
	row := m.Data.Tables["milestones"].Rows
	if len(row) != 1 || row[0].Cells["delta"] != "+8 Tage" || !strings.Contains(row[0].Sub, "Lieferung verspätet") {
		t.Fatalf("Zeile: %+v", row)
	}

	// Texte am Entwurf ändern; sie überstehen das Neu-Erzeugen
	if err := f.h.saveProtocolTexts(f.post(f.outsider), m.ID, "x", "y"); err == nil {
		t.Error("Texte ohne Recht geändert")
	}
	f.must(f.h.saveProtocolTexts(f.post(f.boss), m.ID, "Team Süd", "Kran wird gemietet"))
	f.must(f.h.regenerateProtocol(f.post(f.boss), m.ID))
	got, err := f.h.protoStore().Get(f.ctx, m.ID)
	f.must(err)
	if got.Data.Fields["participants"] != "Team Süd" || got.Data.Fields["decisions"] != "Kran wird gemietet" {
		t.Errorf("Texte: %q / %q", got.Data.Fields["participants"], got.Data.Fields["decisions"])
	}
	if err := f.h.saveProtocolTexts(f.post(f.boss), p.ID, "x", "y"); err == nil {
		t.Error("Texte eines freigegebenen Protokolls geändert")
	}
}

func TestProtocolProjectScheduleIntegration(t *testing.T) {
	f := newProjectFixture(t)
	x := protoRule{Name: "Projektbericht " + f.sfx, Active: true, Kind: string(protocol.KindProject), SubjectType: scopeProject,
		SubjectID: f.project, Frequency: protocol.FreqDaily, Clock: "00:00", Period: protocol.PeriodWeek}
	if err := f.h.saveProtocolSchedule(f.post(f.clerk), x); err == nil {
		t.Error("Regel ohne Verwaltungsrecht gespeichert")
	}
	f.must(f.h.saveProtocolSchedule(f.post(f.boss), x))
	rule := f.id(`SELECT id::text FROM doc_schedules WHERE name = $1`, x.Name)
	f.exec(`UPDATE doc_schedules SET last_slot = now() - interval '3 days' WHERE id = $1::uuid`, rule)
	f.must(f.h.runProtocolSchedule(f.ctx, rule, time.Now()))
	if n := f.count(`SELECT count(*) FROM protocols WHERE rule_id = $1::uuid AND kind = 'project'`, rule); n != 1 {
		t.Fatalf("Protokolle: %d (%s)", n, f.id(`SELECT last_result || ' ' || last_error FROM doc_schedules WHERE id = $1::uuid`, rule))
	}
}
