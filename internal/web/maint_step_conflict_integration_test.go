//go:build integration

// Prüfung je Punkt: Wer auf einem alten Stand speichert, bekommt 409 mit dem jetzigen Stand statt still zu
// überschreiben – im Assistenten, in der App und an der Schnittstelle. Abgewiesene Versuche legen die Liste
// nicht an.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run "StepConflict" ./internal/web/ -timeout 30m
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

	"pdh/internal/modules/maintenance"
)

// stepPost: POST /complete/maintenance/{task}/steps/{ref} als uid mit JSON body.
func (e *mstEnv) stepPost(uid, ref string, body map[string]any) (*httptest.ResponseRecorder, map[string]any) {
	e.t.Helper()
	b, _ := json.Marshal(body)
	r := e.req("POST", "/complete/maintenance/"+e.task+"/steps/"+ref, uid, nil)
	r.Body = io.NopCloser(bytes.NewReader(b))
	r.ContentLength = int64(len(b))
	r.Header.Set("Content-Type", "application/json")
	w := e.serve("/complete/{type}/{id}/steps/{stepID}", e.h.CompletionStepWeb, r)
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w, out
}

// photoPost: Foto (name, Inhalt) an ref; png = ein kleines Bild.
func (e *mstEnv) photoPost(uid, ref, name string, png bool) *httptest.ResponseRecorder {
	e.t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, _ := mw.CreateFormFile("files", name)
	if png {
		_ = pngEncode(fw)
	} else {
		_, _ = fw.Write([]byte("MZ kein Bild"))
	}
	_ = mw.Close()
	r := e.req("POST", "/complete/maintenance/"+e.task+"/steps/"+ref+"/photo", uid, nil)
	r.ContentLength = int64(body.Len())
	r.Body = io.NopCloser(&body)
	r.Header.Set("Content-Type", mw.FormDataContentType())
	return e.serve("/complete/{type}/{id}/steps/{stepID}/photo", e.h.CompletionStepPhotoWeb, r)
}

func pngEncode(w io.Writer) error { return png.Encode(w, image.NewRGBA(image.Rect(0, 0, 4, 4))) }

func (e *mstEnv) stepVersion(id string) (int, bool) {
	e.t.Helper()
	var v int
	var done bool
	e.must(e.pool.QueryRow(e.ctx, `SELECT version, done FROM maintenance_task_steps WHERE id = $1::uuid`, id).Scan(&v, &done))
	return v, done
}

func dataOf(out map[string]any) map[string]any { m, _ := out["data"].(map[string]any); return m }

func TestCompletionStepConflict409(t *testing.T) {
	e := newMstEnv(t)
	e.exec(`UPDATE users SET first_name = 'Eva', last_name = 'Muster' WHERE id = $1::uuid`, e.uid)
	other := e.person("mst2", "maintenance.view", "maintenance.edit")
	e.warm() // die Rechte der zweiten Person wirken erst nach dem Neuladen
	view, err := e.h.maint.Steps(e.ctx, e.task)
	e.must(err)
	refs := []string{view[0].ID, view[1].ID, view[2].ID}
	dir := t.TempDir()
	cwd, _ := os.Getwd()
	e.must(os.Chdir(dir)) // Fotos landen unter uploads/
	defer os.Chdir(cwd)

	// abgewiesene Versuche legen die Liste nicht an: Datei nicht erlaubt …
	if w := e.photoPost(e.uid, refs[0], "virus.exe", false); w.Code != 400 {
		t.Fatalf("nicht erlaubte Datei: %d %s", w.Code, w.Body.String())
	}
	if n := e.stepRows(); n != 0 {
		t.Fatalf("abgewiesenes Foto hat %d Punkte angelegt", n)
	}
	// … ein inzwischen entfernter Punkt (Foto und Wert) …
	_, item2, _ := maintenance.ParseStepRef(refs[2])
	e.must(e.h.maint.Repo().DeleteTemplateItem(e.ctx, item2))
	if w := e.photoPost(e.uid, refs[2], "gitter.png", true); w.Code != 409 {
		t.Fatalf("Foto an entferntem Punkt: %d %s", w.Code, w.Body.String())
	}
	if w, _ := e.stepPost(e.uid, refs[2], map[string]any{"done": true, "version": 0}); w.Code != 409 {
		t.Fatalf("Wert an entferntem Punkt: %d %s", w.Code, w.Body.String())
	}
	if n := e.stepRows(); n != 0 {
		t.Fatalf("abgewiesener Punkt hat %d Punkte angelegt", n)
	}

	// Eva speichert auf Stand 0 → Stand 1
	w, out := e.stepPost(e.uid, refs[0], map[string]any{"done": true, "version": 0})
	d := dataOf(out)
	if w.Code != 200 || d == nil || d["version"] != float64(1) {
		t.Fatalf("erstes Speichern: %d %s", w.Code, w.Body.String())
	}
	id := d["id"].(string)
	// ein Foto ändert den Stand nicht
	if w := e.photoPost(e.uid, id, "oel.png", true); w.Code != 200 {
		t.Fatalf("Foto: %d %s", w.Code, w.Body.String())
	}
	if v, _ := e.stepVersion(id); v != 1 {
		t.Fatalf("Foto hat den Stand auf %d gesetzt", v)
	}

	// die zweite Person auf dem alten Stand 0 mit anderem Wert: 409 mit dem jetzigen Stand
	w, out = e.stepPost(other, refs[0], map[string]any{"done": false, "version": 0})
	d = dataOf(out)
	msg, _ := out["error"].(string)
	if w.Code != 409 || out["conflict"] != true || out["success"] != false || d == nil || d["version"] != float64(1) || d["done"] != true || d["id"] != id {
		t.Fatalf("Konflikt: %d %s", w.Code, w.Body.String())
	}
	if !strings.HasPrefix(msg, "Inzwischen von Eva Muster erfasst: erledigt (") {
		t.Fatalf("Satz: %q", msg)
	}
	if v, done := e.stepVersion(id); v != 1 || !done {
		t.Fatalf("Konflikt hat geschrieben: Stand %d, done %v", v, done)
	}
	// derselbe Wert auf altem Stand: gilt, nichts geschrieben
	if w, out := e.stepPost(other, refs[0], map[string]any{"done": true, "version": 0}); w.Code != 200 || dataOf(out)["version"] != float64(1) {
		t.Fatalf("gleicher Wert: %d %s", w.Code, w.Body.String())
	}
	// „Meinen Wert speichern“: mit dem neuen Stand → Stand 2
	if w, out := e.stepPost(other, id, map[string]any{"done": false, "version": 1}); w.Code != 200 || dataOf(out)["version"] != float64(2) {
		t.Fatalf("mit neuem Stand: %d %s", w.Code, w.Body.String())
	}
	// ohne Stand (vor dem Update geöffnete Seite): Ein leerer Punkt nimmt den Wert an, auch wenn ihn vorher
	// eine andere Person geleert hat; den Wert oder Haken einer anderen Person überschreibt der Assistent nicht
	// still – 409 mit dem jetzigen Stand (die eigene Berichtigung ohne Stand prüft der Modultest).
	if w, out := e.stepPost(e.uid, id, map[string]any{"done": true}); w.Code != 200 || dataOf(out)["version"] != float64(3) {
		t.Fatalf("ohne Stand, leerer Punkt: %d %s", w.Code, w.Body.String())
	}
	if w, out := e.stepPost(other, id, map[string]any{"done": false}); w.Code != 409 || out["conflict"] != true || dataOf(out)["version"] != float64(3) {
		t.Fatalf("ohne Stand, Haken einer anderen Person: %d %s", w.Code, w.Body.String())
	}

	// erledigt, nicht archiviert: nachtragen geht (Wert und Foto), veralteter Stand gibt 409 wie bei offenen
	e.exec(`UPDATE maintenance_tasks SET status = 'done', completed_at = NOW() WHERE id = $1::uuid`, e.task)
	if w, out := e.stepPost(other, id, map[string]any{"done": false, "version": 3}); w.Code != 200 || dataOf(out)["version"] != float64(4) || dataOf(out)["updated_by"] == "Eva Muster" {
		t.Fatalf("erledigt, nachtragen: %d %s", w.Code, w.Body.String())
	}
	if w := e.photoPost(e.uid, id, "nachtrag.png", true); w.Code != 200 {
		t.Fatalf("erledigt, Foto: %d %s", w.Code, w.Body.String())
	}
	if w, out := e.stepPost(e.uid, id, map[string]any{"done": true, "version": 3}); w.Code != 409 || out["conflict"] != true || dataOf(out)["version"] != float64(4) {
		t.Fatalf("erledigt, veralteter Stand: %d %s", w.Code, w.Body.String())
	}
	// archiviert: weder Wert noch Foto, nichts geschrieben
	e.exec(`UPDATE maintenance_tasks SET archived_at = NOW() WHERE id = $1::uuid`, e.task)
	if w, _ := e.stepPost(e.uid, id, map[string]any{"done": true, "version": 4}); w.Code != 423 || !strings.Contains(w.Body.String(), "Archiv") {
		t.Fatalf("archiviert, Wert: %d %s", w.Code, w.Body.String())
	}
	if w := e.photoPost(e.uid, id, "spaet.png", true); w.Code != 423 {
		t.Fatalf("archiviert, Foto: %d %s", w.Code, w.Body.String())
	}
	var photos int
	e.must(e.pool.QueryRow(e.ctx, `SELECT COUNT(*) FROM attachments WHERE ref_type = $1 AND ref_id = $2::uuid`, maintenance.RefChecklistResultImage, id).Scan(&photos))
	if v, done := e.stepVersion(id); v != 4 || done || photos != 2 {
		t.Fatalf("archivierter Auftrag verändert: Stand %d, done %v, %d Fotos", v, done, photos)
	}
}

// Schnittstelle /api/v1: mit Stand wird geprüft (409 mit conflict), ohne Stand wie bisher.
func TestRESTStepConflict(t *testing.T) {
	e := newMstEnv(t)
	srv := matServer(t, e.h, matSecret, nil)
	tok := matSign(t, matSecret, map[string]any{"sub": e.uid})
	view, err := e.h.maint.Steps(e.ctx, e.task)
	e.must(err)
	path := "/api/v1/maintenance/tasks/" + e.task + "/steps/"

	w := matSend(srv, tok, "POST", path+view[0].ID, map[string]any{"done": true})
	var out struct {
		Success  bool
		Conflict bool
		Error    string
		Data     maintenance.TaskStep
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil || out.Data.Version != 1 {
		t.Fatalf("ohne Stand: %d %s", w.Code, w.Body.String())
	}
	id := out.Data.ID
	w = matSend(srv, tok, "POST", path+id, map[string]any{"done": false, "version": 0})
	out.Data = maintenance.TaskStep{}
	if w.Code != 409 || json.Unmarshal(w.Body.Bytes(), &out) != nil || !out.Conflict || out.Data.Version != 1 || !strings.HasPrefix(out.Error, "Inzwischen") {
		t.Fatalf("alter Stand: %d %s", w.Code, w.Body.String())
	}
	if w = matSend(srv, tok, "POST", path+id, map[string]any{"done": false}); w.Code != 200 {
		t.Fatalf("ohne Stand danach: %d %s", w.Code, w.Body.String())
	}
	if w = matSend(srv, tok, "POST", path+"0190f5a3-0000-7000-8000-000000000001", map[string]any{"done": true}); w.Code != 404 {
		t.Fatalf("fremder Punkt: %d %s", w.Code, w.Body.String())
	}
	// kaputte Kennung des Auftrags: 404, kein Datenbankfehler (500)
	for _, c := range []struct{ method, path string }{
		{"POST", "/api/v1/maintenance/tasks/kaputt/steps/" + id},
		{"GET", "/api/v1/maintenance/tasks/kaputt/steps"},
		{"POST", "/api/v1/maintenance/tasks/kaputt/checklists"},
	} {
		if w = matSend(srv, tok, c.method, c.path, map[string]any{"done": true, "template_id": "kaputt", "remove": true}); w.Code != 404 {
			t.Fatalf("%s %s: %d %s", c.method, c.path, w.Code, w.Body.String())
		}
	}
	// erledigt: nachtragen wie auf main; archiviert: 423
	e.exec(`UPDATE maintenance_tasks SET status = 'done', completed_at = NOW() WHERE id = $1::uuid`, e.task)
	if w = matSend(srv, tok, "POST", path+id, map[string]any{"done": true}); w.Code != 200 {
		t.Fatalf("erledigt: %d %s", w.Code, w.Body.String())
	}
	e.exec(`UPDATE maintenance_tasks SET archived_at = NOW() WHERE id = $1::uuid`, e.task)
	if w = matSend(srv, tok, "POST", path+id, map[string]any{"done": false}); w.Code != 423 {
		t.Fatalf("archiviert: %d %s", w.Code, w.Body.String())
	}
}

// App: die Einzelansicht nennt den Stand je Punkt; mit veraltetem Stand 409 app_conflict, ohne Stand 200.
func TestAppStepConflict(t *testing.T) {
	e := newAppActEnv(t)
	m := maintenance.NewRepository(e.pool)
	tpl, err := m.CreateTemplate(e.ctx, "App-Konflikt "+e.sfx, "", e.uid)
	e.must(err)
	_, err = m.AddTemplateItem(e.ctx, tpl.ID, &maintenance.ChecklistItemInput{Label: "Druck", ItemType: "number", Unit: "bar"})
	e.must(err)
	planID, err := e.h.maint.CreatePlan(e.ctx, &maintenance.PlanInput{Name: "App-Konflikt " + e.sfx, InfrastructureID: e.infra,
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
	steps := jsonSteps(t, appJSON(t, rec)["steps"])
	if rec.Code != 200 || len(steps) != 1 || steps[0]["version"] != float64(0) {
		t.Fatalf("Einzelansicht: %d %s", rec.Code, rec.Body.String())
	}
	ref := steps[0]["id"].(string)

	rec, out := e.post("/api/app/v1/work/maintenance/"+task+"/steps/"+ref, map[string]any{"value": "12,4", "version": 0}, "")
	steps = jsonSteps(t, out["steps"])
	if rec.Code != 200 || len(steps) != 1 || steps[0]["version"] != float64(1) {
		t.Fatalf("Speichern: %d %s", rec.Code, rec.Body.String())
	}
	id := steps[0]["id"].(string)
	rec, out = e.post("/api/app/v1/work/maintenance/"+task+"/steps/"+id, map[string]any{"value": "13", "version": 0}, "")
	e.wantCode(rec, out, 409, "app_conflict")
	if msg, _ := out["error"].(string); !strings.Contains(msg, "erfasst: 12,4 bar (") {
		t.Fatalf("Meldung: %q", msg)
	}
	// ältere App ohne Stand: überschreibt wie bisher
	rec, out = e.post("/api/app/v1/work/maintenance/"+task+"/steps/"+id, map[string]any{"value": "13"}, "")
	steps = jsonSteps(t, out["steps"])
	if rec.Code != 200 || steps[0]["value"] != "13" || steps[0]["version"] != float64(2) {
		t.Fatalf("ohne Stand: %d %s", rec.Code, rec.Body.String())
	}
	// erledigt: die App lässt an geschlossenen Aufträgen keine Punkte zu – wie auf main (appWorkCan)
	e.exec(`UPDATE maintenance_tasks SET status = 'done', completed_at = NOW() WHERE id = $1::uuid`, task)
	rec, out = e.post("/api/app/v1/work/maintenance/"+task+"/steps/"+id, map[string]any{"value": "14", "version": 2}, "")
	e.wantCode(rec, out, 403, "app_no_permission")
}
