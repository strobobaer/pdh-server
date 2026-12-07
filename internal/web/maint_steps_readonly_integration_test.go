//go:build integration

// Ansehen eines Wartungsauftrags schreibt nichts (Spiegel), Vorschau-Kennungen bis zum ersten Punkt.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run "ViewsReadOnly|PhotoWithRef|AppStepAcceptsRef" ./internal/web/
package web

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/png"
	"io"
	"mime/multipart"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	"pdh/internal/core/infrastructure"
	"pdh/internal/core/storage"
	"pdh/internal/core/users"
	"pdh/internal/modules/inventory"
	"pdh/internal/modules/maintenance"
)

// mstEnv: Plan mit einer Checkliste und sein frischer Auftrag (noch kein Punkt gespeichert).
type mstEnv struct {
	*srEnv
	uid, task, plan, tpl string
	labels               []string
}

func newMstEnv(t *testing.T) *mstEnv {
	e := &mstEnv{srEnv: newSREnv(t)}
	e.h.maint = maintenance.NewService(maintenance.NewRepository(e.pool))
	e.h.users, e.h.jwtSecret = users.NewService(users.NewRepository(e.pool), matSecret, 1), matSecret
	e.uid = e.person("mst", "maintenance.view", "maintenance.edit")
	plant := e.plant("MST-Anlage ", "")
	repo := e.h.maint.Repo()
	tpl, err := repo.CreateTemplate(e.ctx, "MST-Prüfung "+e.sfx, "", e.uid)
	e.must(err)
	e.tpl = tpl.ID
	for _, l := range []string{"Ölstand", "Riemen", "Schutzgitter"} {
		l += " " + e.sfx
		_, err := repo.AddTemplateItem(e.ctx, tpl.ID, &maintenance.ChecklistItemInput{Label: l, ItemType: "checkbox", Required: true})
		e.must(err)
		e.labels = append(e.labels, l)
	}
	e.plan, err = e.h.maint.CreatePlan(e.ctx, &maintenance.PlanInput{Name: "MST-Plan " + e.sfx, InfrastructureID: plant,
		IntervalUnit: maintenance.UnitWeek, IntervalCount: 1, NextDueAt: time.Now().Format("2006-01-02"),
		Checklists: []maintenance.PlanChecklistInput{{TemplateID: tpl.ID}}}, e.uid)
	e.must(err)
	t.Cleanup(func() { // vor Anlage und Person
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM attachments WHERE ref_type = $1 AND created_by = $2::uuid`, maintenance.RefChecklistResultImage, e.uid)
		_, _ = e.pool.Exec(bg, `DELETE FROM record_history WHERE ref_id IN (SELECT id FROM maintenance_tasks WHERE plan_id = $1::uuid)`, e.plan)
		_, _ = e.pool.Exec(bg, `DELETE FROM maintenance_tasks WHERE plan_id = $1::uuid`, e.plan)
		_, _ = e.pool.Exec(bg, `DELETE FROM maintenance_plans WHERE id = $1::uuid`, e.plan)
		_, _ = e.pool.Exec(bg, `DELETE FROM maintenance_checklist_templates WHERE id = $1::uuid`, e.tpl)
	})
	e.task = e.id(`SELECT id::text FROM maintenance_tasks WHERE plan_id = $1::uuid`, e.plan)
	e.warm()
	return e
}

func (e *mstEnv) stepRows() int {
	e.t.Helper()
	var n int
	e.must(e.pool.QueryRow(e.ctx, `SELECT COUNT(*) FROM maintenance_task_steps WHERE task_id = $1::uuid`, e.task).Scan(&n))
	return n
}

// roHandler: derselbe Handler über einen Pool, der nur lesen darf (wie am Spiegel).
func (e *mstEnv) roHandler() *Handler {
	e.t.Helper()
	cfg := e.pool.Config().Copy()
	cfg.ConnConfig.RuntimeParams["default_transaction_read_only"] = "on"
	pool, err := pgxpool.NewWithConfig(e.ctx, cfg)
	e.must(err)
	e.t.Cleanup(pool.Close)
	h := &Handler{db: pool, rbac: e.rb, tmpl: e.h.tmpl, jwtSecret: matSecret,
		users:   users.NewService(users.NewRepository(pool), matSecret, 1),
		storage: storage.NewService(storage.NewRepository(pool)),
		inv:     inventory.NewService(inventory.NewRepository(pool)),
		infra:   infrastructure.NewService(infrastructure.NewRepository(pool)),
		maint:   maintenance.NewService(maintenance.NewRepository(pool))}
	return h
}

// wantRefs: Punkte (id, label) sind alle Vorschau-Kennungen der drei Punkte.
func (e *mstEnv) wantRefs(where string, steps []map[string]any) {
	e.t.Helper()
	if len(steps) != 3 {
		e.t.Fatalf("%s: %d Punkte, erwartet 3: %v", where, len(steps), steps)
	}
	for _, s := range steps {
		id, _ := s["id"].(string)
		if _, _, ok := maintenance.ParseStepRef(id); !ok {
			e.t.Fatalf("%s: keine Vorschau-Kennung: %v", where, s)
		}
	}
}

func jsonSteps(t *testing.T, raw any) []map[string]any {
	t.Helper()
	list, _ := raw.([]any)
	out := []map[string]any{}
	for _, x := range list {
		m, _ := x.(map[string]any)
		out = append(out, m)
	}
	return out
}

// Am Spiegel: Assistent, Auftragsseite, App-Einzelansicht und Schnittstelle zeigen den frischen Auftrag
// mit allen Punkten – ohne eine Zeile anzulegen und ohne Schreibfehler (25006) im Protokoll.
func TestCompletionViewsReadOnly(t *testing.T) {
	e := newMstEnv(t)
	ro := e.roHandler()
	t.Chdir("../..") // render liest web/templates relativ zum Arbeitsordner
	var logs bytes.Buffer
	old := log.Logger
	log.Logger = zerolog.New(&logs)
	defer func() { log.Logger = old }()

	// Assistent
	w := e.serve("/complete/{type}/{id}", ro.CompletionInfoWeb, e.req("GET", "/complete/maintenance/"+e.task, e.uid, nil))
	var info struct {
		Success bool
		Data    struct {
			Checklist []map[string]any `json:"checklist"`
		}
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &info) != nil || !info.Success {
		t.Fatalf("Assistent: %d %s", w.Code, w.Body.String())
	}
	e.wantRefs("Assistent", info.Data.Checklist)

	// Auftragsseite
	w = e.serve("/maintenance/tasks/{id}", ro.MaintenanceTaskDetail, e.req("GET", "/maintenance/tasks/"+e.task, e.uid, nil))
	if w.Code != 200 {
		t.Fatalf("Auftragsseite: %d %.400s", w.Code, w.Body.String())
	}
	for _, l := range e.labels {
		if !strings.Contains(w.Body.String(), l) {
			t.Fatalf("Auftragsseite ohne Punkt %q", l)
		}
	}

	// App-Einzelansicht
	rec := httptest.NewRecorder()
	ro.appWorkRespond(rec, e.req("GET", "/api/app/v1/work/maintenance/"+e.task, e.uid, nil), "maintenance", e.task, appWorkPerms{Access: appWorkOK})
	var app map[string]any
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &app) != nil {
		t.Fatalf("App: %d %s", rec.Code, rec.Body.String())
	}
	e.wantRefs("App", jsonSteps(t, app["steps"]))

	// Schnittstelle
	srv := matServer(t, ro, matSecret, nil)
	w = matSend(srv, matSign(t, matSecret, map[string]any{"sub": e.uid}), "GET", "/api/v1/maintenance/tasks/"+e.task+"/steps", nil)
	var api struct {
		Data []map[string]any `json:"data"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &api) != nil {
		t.Fatalf("Schnittstelle: %d %s", w.Code, w.Body.String())
	}
	e.wantRefs("Schnittstelle", api.Data)

	if n := e.stepRows(); n != 0 {
		t.Fatalf("Ansehen hat %d Punkte angelegt", n)
	}
	if s := logs.String(); strings.Contains(s, "25006") || strings.Contains(s, "read-only") {
		t.Fatalf("Schreibfehler im Protokoll: %s", s)
	}
}

// Ein Foto an einer Vorschau-Kennung legt die Liste an und hängt am echten Punkt.
func TestStepPhotoWithRef(t *testing.T) {
	e := newMstEnv(t)
	view, err := e.h.maint.Steps(e.ctx, e.task)
	e.must(err)
	ref := view[1].ID
	pcl, item, ok := maintenance.ParseStepRef(ref)
	if !ok {
		t.Fatalf("keine Vorschau-Kennung: %s", ref)
	}
	dir := t.TempDir()
	cwd, _ := os.Getwd()
	e.must(os.Chdir(dir)) // Fotos landen unter uploads/
	defer os.Chdir(cwd)

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, _ := mw.CreateFormFile("files", "riemen.png")
	_ = png.Encode(fw, image.NewRGBA(image.Rect(0, 0, 4, 4)))
	_ = mw.Close()
	r := e.req("POST", "/complete/maintenance/"+e.task+"/steps/"+ref+"/photo", e.uid, nil)
	r.ContentLength = int64(body.Len())
	r.Body = io.NopCloser(&body)
	r.Header.Set("Content-Type", mw.FormDataContentType())
	w := e.serve("/complete/{type}/{id}/steps/{stepID}/photo", e.h.CompletionStepPhotoWeb, r)
	var out struct {
		Success bool
		StepID  string `json:"step_id"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil || !out.Success {
		t.Fatalf("Foto: %d %s", w.Code, w.Body.String())
	}
	stepID := e.id(`SELECT id::text FROM maintenance_task_steps WHERE task_id = $1::uuid AND plan_checklist_id = $2::uuid AND template_item_id = $3::uuid`,
		e.task, pcl, item)
	if out.StepID != stepID {
		t.Fatalf("Antwort nennt %q, Punkt ist %s", out.StepID, stepID)
	}
	if n := e.stepRows(); n != 3 {
		t.Fatalf("%d Punkte angelegt, erwartet 3", n)
	}
	var photos int
	e.must(e.pool.QueryRow(e.ctx, `SELECT COUNT(*) FROM attachments WHERE ref_type = $1 AND ref_id = $2::uuid`, maintenance.RefChecklistResultImage, stepID).Scan(&photos))
	if photos != 1 {
		t.Fatalf("Fotos am Punkt: %d", photos)
	}
	// fremde Kennung: 404, entfernter Punkt bleibt abgewiesen
	r = e.req("POST", "/complete/maintenance/"+e.task+"/steps/0190f5a3-0000-7000-8000-000000000001/photo", e.uid, nil)
	if w := e.serve("/complete/{type}/{id}/steps/{stepID}/photo", e.h.CompletionStepPhotoWeb, r); w.Code != 404 {
		t.Fatalf("fremder Punkt: %d %s", w.Code, w.Body.String())
	}
}

// Ältere App-Stände schicken die Vorschau-Kennung aus der Einzelansicht zurück: gespeichert wird am echten
// Punkt; ein inzwischen entfernter Punkt gibt 409.
func TestAppStepAcceptsRef(t *testing.T) {
	e := newAppActEnv(t)
	m := maintenance.NewRepository(e.pool)
	tpl, err := m.CreateTemplate(e.ctx, "App-Prüfung "+e.sfx, "", e.uid)
	e.must(err)
	var items []string
	for _, l := range []string{"Öl", "Filter"} {
		id, err := m.AddTemplateItem(e.ctx, tpl.ID, &maintenance.ChecklistItemInput{Label: l, ItemType: "checkbox", Required: true})
		e.must(err)
		items = append(items, id)
	}
	planID, err := e.h.maint.CreatePlan(e.ctx, &maintenance.PlanInput{Name: "App-Plan " + e.sfx, InfrastructureID: e.infra,
		IntervalUnit: maintenance.UnitWeek, IntervalCount: 1, NextDueAt: time.Now().Format("2006-01-02"), AssignedTo: &e.uid,
		Checklists: []maintenance.PlanChecklistInput{{TemplateID: tpl.ID}}}, e.uid)
	e.must(err)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM record_history WHERE ref_id IN (SELECT id FROM maintenance_tasks WHERE plan_id = $1::uuid)`, planID)
		_, _ = e.pool.Exec(bg, `DELETE FROM maintenance_tasks WHERE plan_id = $1::uuid`, planID)
		_, _ = e.pool.Exec(bg, `DELETE FROM maintenance_plans WHERE id = $1::uuid`, planID)
		_, _ = e.pool.Exec(bg, `DELETE FROM maintenance_checklist_templates WHERE id = $1::uuid`, tpl.ID)
	})
	task := e.id(`SELECT id::text FROM maintenance_tasks WHERE plan_id = $1::uuid`, planID)
	e.exec(`UPDATE maintenance_tasks SET assigned_to = $2::uuid WHERE id = $1::uuid`, task, e.uid)

	rec := e.call("GET", "/api/app/v1/work/maintenance/"+task, nil, e.key, e.token, "1.0.0")
	if rec.Code != 200 {
		t.Fatalf("Einzelansicht: %d %s", rec.Code, rec.Body.String())
	}
	ref := map[string]string{}
	for _, s := range jsonSteps(t, appJSON(t, rec)["steps"]) {
		id, _ := s["id"].(string)
		_, item, ok := maintenance.ParseStepRef(id)
		if !ok {
			t.Fatalf("keine Vorschau-Kennung: %v", s)
		}
		ref[item] = id
	}
	e.must(m.DeleteTemplateItem(e.ctx, items[1])) // „Filter“ entfällt, bevor die App speichert

	rec, out := e.post("/api/app/v1/work/maintenance/"+task+"/steps/"+ref[items[0]], map[string]any{"done": true}, "")
	if rec.Code != 200 {
		t.Fatalf("Vorschau-Kennung: %d %s", rec.Code, rec.Body.String())
	}
	steps := jsonSteps(t, out["steps"])
	saved := e.id(`SELECT id::text FROM maintenance_task_steps WHERE task_id = $1::uuid AND template_item_id = $2::uuid AND done`, task, items[0])
	if len(steps) != 1 || steps[0]["id"] != saved || steps[0]["done"] != true {
		t.Fatalf("Stand nach dem Speichern: %v (Punkt %s)", steps, saved)
	}
	rec, out = e.post("/api/app/v1/work/maintenance/"+task+"/steps/"+ref[items[1]], map[string]any{"done": true}, "")
	e.wantCode(rec, out, 409, "app_conflict")
	if !strings.Contains(out["error"].(string), "bitte neu laden") {
		t.Fatalf("Meldung: %v", out["error"])
	}
}
