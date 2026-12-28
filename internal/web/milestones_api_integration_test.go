//go:build integration

// Meilensteine über /api/v1 und das Werkzeug „milestones“ des KI-Zugangs: Sicht, Rechte, Abteilung, „stand“,
// request_id und Rückfrage „freier Tag“ wie auf der Seite.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run MilestonesAPI ./internal/web/
package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"pdh/internal/core/duedate"
	"pdh/internal/core/users"
	"pdh/pkg/middleware"
)

type msAPIEnv struct {
	*apiEnv
	deptA, deptB, infraA             string
	editor, viewer, person, boss, no string
	project, foreign                 string
}

func newMsAPIEnv(t *testing.T) *msAPIEnv {
	e := &msAPIEnv{apiEnv: newAPIEnv(t)}
	e.deptA, e.deptB = e.dept("MA A "), e.dept("MA B ")
	for name, p := range map[string]struct {
		id    *string
		perms []string
	}{
		"maed": {&e.editor, []string{"projects.view", "projects.edit"}}, "mavw": {&e.viewer, []string{"projects.view"}},
		"mapr": {&e.person, []string{"projects.view"}}, "mabo": {&e.boss, []string{"projects.view", "projects.edit", "projects.admin"}}, "mano": {&e.no, nil},
	} {
		*p.id = e.user(name, e.roleTech, false)
		for _, perm := range p.perms {
			e.grant(*p.id, perm, e.deptA, true)
		}
	}
	e.warm()
	owner := e.user("maow", "admin", false)
	e.infraA = e.infra("MA Linie A ", e.deptA, "")
	proj := func(name, infra string) string {
		id := e.id(`INSERT INTO projects (name, created_by, responsible_to, infrastructure_id) VALUES ($1, $2::uuid, $2::uuid, $3::uuid) RETURNING id::text`, name+e.sfx, owner, infra)
		t.Cleanup(func() {
			bg := context.Background()
			_, _ = e.pool.Exec(bg, `DELETE FROM record_history WHERE ref_id = $1 OR ref_id IN (SELECT id::text FROM project_milestones WHERE project_id = $1::uuid)`, id)
			_, _ = e.pool.Exec(bg, `DELETE FROM tasks WHERE project_id = $1::uuid`, id)
			_, _ = e.pool.Exec(bg, `DELETE FROM projects WHERE id = $1::uuid`, id)
		})
		return id
	}
	e.project, e.foreign = proj("MA Projekt ", e.infraA), proj("MA fremd ", e.infra("MA Linie B ", e.deptB, ""))
	return e
}

func (e *msAPIEnv) do(method, path, uid, body string) *httptest.ResponseRecorder {
	e.t.Helper()
	return e.call(method, path, uid, e.roleTech, body)
}

func (e *msAPIEnv) got(w *httptest.ResponseRecorder) msJSON {
	e.t.Helper()
	var out struct {
		Data msJSON `json:"data"`
	}
	e.must(json.Unmarshal(w.Body.Bytes(), &out))
	return out.Data
}

func (e *msAPIEnv) read(mid string) msJSON {
	e.t.Helper()
	w := e.do("GET", "/milestones/"+mid, e.viewer, "")
	e.want("lesen", w, http.StatusOK)
	return e.got(w)
}

func (e *msAPIEnv) create(req string) msJSON {
	e.t.Helper()
	w := e.do("POST", "/projects/"+e.project+"/milestones", e.editor, `{"request_id":"`+req+e.sfx+`","name":"Rohbau","planned_date":"`+dueFriday+`","responsible_id":"`+e.person+`"}`)
	e.want("anlegen", w, http.StatusCreated)
	return e.got(w)
}

func TestMilestonesAPISightAndRights(t *testing.T) {
	e := newMsAPIEnv(t)
	list := "/projects/" + e.project + "/milestones"
	body := `{"request_id":"r","name":"X","planned_date":"` + dueFriday + `"}`
	e.want("anlegen nur mit Ansicht", e.do("POST", list, e.viewer, body), http.StatusForbidden)
	e.want("anlegen in fremder Abteilung", e.do("POST", "/projects/"+e.foreign+"/milestones", e.editor, body), http.StatusForbidden)
	e.want("ohne Anmeldung", e.do("GET", list, "", ""), http.StatusUnauthorized)
	e.want("Liste ohne Recht", e.do("GET", list, e.no, ""), http.StatusForbidden)

	m := e.create("a")
	if m.State != msOpen || m.PlannedDate != dueFriday || m.ResponsibleID != e.person || m.Stand == "" || m.ProjectID != e.project {
		t.Fatalf("angelegt: %+v", m)
	}
	w := e.do("GET", list, e.viewer, "")
	e.want("Liste", w, http.StatusOK)
	if !strings.Contains(w.Body.String(), m.ID) || !strings.Contains(w.Body.String(), m.Stand) {
		t.Errorf("Liste ohne den Meilenstein: %s", w.Body.String())
	}
	one := "/milestones/" + m.ID
	e.want("einzeln ohne Recht", e.do("GET", one, e.no, ""), http.StatusNotFound)
	e.want("unbekannt", e.do("GET", "/milestones/01900000-0000-7000-8000-00000000aaaa", e.viewer, ""), http.StatusNotFound)
	st := `"stand":"` + m.Stand + `"`
	e.want("ändern nur mit Ansicht", e.do("PUT", one, e.viewer, `{`+st+`,"name":"Y"}`), http.StatusForbidden)
	e.want("ändern als Verantwortliche", e.do("PUT", one, e.person, `{`+st+`,"name":"Y"}`), http.StatusForbidden)
	e.want("Aufgaben als Verantwortliche", e.do("POST", one+"/tasks", e.person, `{`+st+`,"task_ids":[]}`), http.StatusForbidden)
	e.want("erreicht nur mit Ansicht", e.do("POST", one+"/reach", e.viewer, `{`+st+`}`), http.StatusForbidden)
	e.want("entfällt als Verantwortliche", e.do("POST", one+"/status", e.person, `{`+st+`,"status":"dropped"}`), http.StatusForbidden)
	e.want("löschen ohne Bereichsadministration", e.do("DELETE", one+"?stand="+m.Stand, e.editor, ""), http.StatusForbidden)

	// Meilenstein eines Projekts der Abteilung B: für Personen der Abteilung A wie unbekannt
	far := e.id(`INSERT INTO project_milestones (project_id, name, planned_date) VALUES ($1::uuid, 'Fremd', '2027-03-05') RETURNING id::text`, e.foreign)
	for _, c := range [][3]string{{"GET", "", ""}, {"PUT", "", `{"stand":"x","name":"Y"}`}, {"POST", "/reach", `{"stand":"x"}`}, {"POST", "/status", `{"stand":"x","status":"at_risk"}`},
		{"POST", "/tasks", `{"stand":"x","task_ids":[]}`}, {"DELETE", "?stand=x", ""}} {
		e.want("fremd "+c[0]+c[1], e.do(c[0], "/milestones/"+far+c[1], e.boss, c[2]), http.StatusNotFound)
	}

	// verantwortliche Person: Status, Prognose und Erreichen
	w = e.do("POST", one+"/status", e.person, `{`+st+`,"status":"at_risk","forecast_date":"2027-03-10"}`)
	e.want("in Gefahr", w, http.StatusOK)
	m = e.got(w)
	if m.State != msAtRisk || m.ForecastDate != "2027-03-10" || m.DeltaDays != 5 {
		t.Errorf("in Gefahr: %+v", m)
	}
	w = e.do("POST", one+"/reach", e.person, `{"stand":"`+m.Stand+`"}`)
	e.want("erreicht", w, http.StatusOK)
	if m = e.got(w); m.State != msReached || m.ReachedDate != msToday() {
		t.Errorf("erreicht: %+v", m)
	}
	w = e.do("POST", one+"/status", e.editor, `{"stand":"`+m.Stand+`","status":"open"}`)
	e.want("wieder offen", w, http.StatusOK)
	m = e.got(w)
	e.want("löschen", e.do("DELETE", one+"?stand="+m.Stand, e.boss, ""), http.StatusOK)
	e.want("danach weg", e.do("GET", one, e.viewer, ""), http.StatusNotFound)
	if n := e.id(`SELECT count(*)::text FROM record_history WHERE ref_type = 'project' AND ref_id = $1 AND message LIKE '%gelöscht'`, e.project); n != "1" {
		t.Errorf("Verlauf am Projekt: %s", n)
	}
}

func TestMilestonesAPIStandAndRequest(t *testing.T) {
	e := newMsAPIEnv(t)
	m := e.create("b")
	path, one := "/projects/"+e.project+"/milestones", "/milestones/"+m.ID
	again := `{"request_id":"b` + e.sfx + `","name":" Rohbau ","planned_date":"` + dueFriday + `","responsible_id":"` + e.person + `"}`
	w := e.do("POST", path, e.editor, again)
	e.want("wiederholt", w, http.StatusOK)
	if e.got(w).ID != m.ID {
		t.Error("Wiederholung liefert einen anderen Meilenstein")
	}
	e.want("gleiche Kennung, anderer Inhalt", e.do("POST", path, e.editor, strings.Replace(again, "Rohbau", "Dach", 1)), http.StatusConflict)
	e.want("ohne request_id", e.do("POST", path, e.editor, `{"name":"X","planned_date":"2027-03-05"}`), http.StatusBadRequest)
	e.want("unbekanntes Feld", e.do("POST", path, e.editor, `{"request_id":"z","name":"X","planned_date":"2027-03-05","status":"reached"}`), http.StatusBadRequest)
	// gleichzeitig: genau einer
	var wg sync.WaitGroup
	tok := e.token(e.editor, e.roleTech)
	codes := make([]int, 6)
	for i := range codes {
		wg.Go(func() {
			r := httptest.NewRequest("POST", "/api/v1"+path, strings.NewReader(`{"request_id":"par`+e.sfx+`","name":"Parallel","planned_date":"2027-03-05"}`))
			r.Header.Set("Authorization", "Bearer "+tok)
			rec := httptest.NewRecorder()
			e.root.ServeHTTP(rec, r)
			codes[i] = rec.Code
		})
	}
	wg.Wait()
	created := 0
	for _, c := range codes {
		if c == http.StatusCreated {
			created++
		} else if c != http.StatusOK {
			t.Errorf("gleichzeitig: %v", codes)
		}
	}
	if n := e.id(`SELECT count(*)::text FROM project_milestones WHERE project_id = $1::uuid AND name = 'Parallel'`, e.project); n != "1" || created < 1 {
		t.Errorf("gleichzeitig angelegt: %s, Codes %v", n, codes)
	}

	e.want("ohne stand", e.do("PUT", one, e.editor, `{"name":"Neu"}`), http.StatusBadRequest)
	w = e.do("PUT", one, e.editor, `{"stand":"`+m.Stand+`","phase":"Bau","description":"D"}`)
	e.want("ändern", w, http.StatusOK)
	n := e.got(w)
	if n.Name != "Rohbau" || n.Phase != "Bau" || n.PlannedDate != dueFriday || n.ResponsibleID != e.person || n.Stand == m.Stand {
		t.Errorf("nur genannte Felder: %+v", n)
	}
	for _, c := range [][3]string{{"PUT", "", `{"stand":"` + m.Stand + `","name":"Alt"}`}, {"POST", "/reach", `{"stand":"` + m.Stand + `"}`},
		{"POST", "/status", `{"stand":"` + m.Stand + `","status":"dropped"}`}, {"POST", "/tasks", `{"stand":"` + m.Stand + `","task_ids":[]}`}, {"DELETE", "?stand=" + m.Stand, ""}} {
		e.want("überholter stand "+c[0]+c[1], e.do(c[0], one+c[1], e.boss, c[2]), http.StatusConflict)
	}
	w = e.do("PUT", one, e.editor, `{"stand":"`+n.Stand+`","responsible_id":null,"description":null}`)
	e.want("leeren", w, http.StatusOK)
	if n = e.got(w); n.ResponsibleID != "" || n.Description != "" || n.Phase != "Bau" {
		t.Errorf("null leert: %+v", n)
	}
	// Erinnerungen und Reihenfolge ändern den Stand nicht
	e.exec(`UPDATE project_milestones SET notified_due_at = now(), sort_order = 990, updated_at = now() WHERE id = $1::uuid`, m.ID)
	if got := e.read(m.ID).Stand; got != n.Stand {
		t.Error("Stand hängt an Erinnerung oder Reihenfolge")
	}
	// festgesetzter Termin: Verschieben nur mit Grund
	e.exec(`UPDATE project_milestones SET baseline_date = planned_date WHERE id = $1::uuid`, m.ID)
	n = e.read(m.ID)
	e.want("ohne Grund", e.do("PUT", one, e.editor, `{"stand":"`+n.Stand+`","planned_date":"2027-03-09"}`), http.StatusBadRequest)
	w = e.do("PUT", one, e.editor, `{"stand":"`+n.Stand+`","planned_date":"2027-03-09","reason":"Lieferung"}`)
	e.want("mit Grund", w, http.StatusOK)
	if n = e.got(w); n.ShiftReason != "Lieferung" || n.BaselineDate != dueFriday {
		t.Errorf("Grund: %+v", n)
	}
}

func TestMilestonesAPIFreeDay(t *testing.T) {
	e := newMsAPIEnv(t)
	path := "/projects/" + e.project + "/milestones"
	body := func(extra string) string {
		return `{"request_id":"f` + e.sfx + `","name":"Abnahme","planned_date":"` + dueSaturday + `"` + extra + `}`
	}
	w := e.do("POST", path, e.editor, body(""))
	e.want("Samstag", w, http.StatusConflict)
	if !strings.Contains(w.Body.String(), `"suggest":"`+dueFriday+`"`) {
		t.Errorf("Vorschlag fehlt: %s", w.Body.String())
	}
	w = e.do("POST", path, e.editor, body(`,"confirm_due":true`))
	e.want("bestätigt", w, http.StatusCreated)
	m := e.got(w)
	if m.PlannedDate != dueSaturday {
		t.Errorf("Termin: %s", m.PlannedDate)
	}
	marked := func() string {
		return e.id(`SELECT count(*)::text FROM due_shifts WHERE ref_type = $1 AND ref_id = $2::uuid`, duedate.Milestone, m.ID)
	}
	if marked() != "1" {
		t.Error("bestätigter freier Tag nicht gemerkt")
	}
	one := "/milestones/" + m.ID
	e.want("Prognose Samstag", e.do("POST", one+"/status", e.editor, `{"stand":"`+m.Stand+`","forecast_date":"2027-03-13"}`), http.StatusConflict)
	r := httptest.NewRequest("POST", "/api/v1"+one+"/status", strings.NewReader(`{"stand":"`+m.Stand+`","forecast_date":"2027-03-13"}`))
	r.Header.Set("Authorization", "Bearer "+e.token(e.editor, e.roleTech))
	r.Header.Set(duedate.HeaderAnswer, "use=2027-03-12")
	w = httptest.NewRecorder()
	e.root.ServeHTTP(w, r)
	e.want("Vorschlag genommen", w, http.StatusOK)
	if got := e.got(w).ForecastDate; got != "2027-03-12" {
		t.Errorf("Prognose: %s", got)
	}
}

func TestMilestonesAPITasks(t *testing.T) {
	e := newMsAPIEnv(t)
	m := e.create("t")
	one := "/milestones/" + m.ID
	task := func(project, status string) string {
		return e.id(`INSERT INTO tasks (title, description, project_id, infrastructure_id, created_by, status) VALUES ('MA Aufgabe', '', $1::uuid, $2::uuid, $3::uuid, $4) RETURNING id::text`,
			project, e.infraA, e.editor, status)
	}
	mine, far := task(e.project, "open"), task(e.foreign, "open")
	e.want("fremde Aufgabe", e.do("POST", one+"/tasks", e.editor, `{"stand":"`+m.Stand+`","task_ids":["`+far+`"]}`), http.StatusBadRequest)
	e.want("task_ids fehlt", e.do("POST", one+"/tasks", e.editor, `{"stand":"`+m.Stand+`"}`), http.StatusBadRequest)
	w := e.do("POST", one+"/tasks", e.editor, `{"stand":"`+m.Stand+`","task_ids":["`+mine+`"],"auto_from_tasks":true}`)
	e.want("verknüpfen", w, http.StatusOK)
	m = e.got(w)
	if !m.AutoFromTasks || m.TasksTotal != 1 || len(m.Tasks) != 1 || m.Tasks[0].ID != mine {
		t.Fatalf("verknüpft: %+v", m)
	}
	e.want("Automatik verbietet Erreichen von Hand", e.do("POST", one+"/reach", e.editor, `{"stand":"`+m.Stand+`"}`), http.StatusConflict)
	w = e.do("POST", one+"/tasks", e.editor, `{"stand":"`+m.Stand+`","task_ids":[]}`)
	e.want("lösen", w, http.StatusOK)
	if m = e.got(w); !m.AutoFromTasks || m.TasksTotal != 0 {
		t.Errorf("gelöst: %+v", m)
	}
}

// Anlage im Bau: Das Projekt bleibt mit seinem Recht sichtbar (constructionExempt), Aufgaben an der gesperrten Anlage
// nicht – sie fehlen in Liste und Zahlen, lassen sich nicht verknüpfen, und ihre Verknüpfung bleibt.
func TestMilestonesAPIConstructionTasks(t *testing.T) {
	e := newMsAPIEnv(t)
	m := e.create("l")
	one := "/milestones/" + m.ID
	depts, err := e.h.recordDepartmentsErr(e.ctx, "milestone", m.ID)
	e.must(err)
	if len(depts) != 1 || depts[0] != e.deptA {
		t.Errorf("Abteilung des Meilensteins: %v", depts)
	}
	task := e.id(`INSERT INTO tasks (title, description, project_id, infrastructure_id, created_by) VALUES ('Geheimbau', '', $1::uuid, $2::uuid, $3::uuid) RETURNING id::text`,
		e.project, e.infraA, e.boss)
	w := e.do("POST", one+"/tasks", e.editor, `{"stand":"`+m.Stand+`","task_ids":["`+task+`"]}`)
	e.want("verknüpfen", w, http.StatusOK)

	e.exec(`UPDATE infrastructure SET construction_project_id = $1::uuid, construction_since = NOW() WHERE id = $2::uuid`, e.project, e.infraA)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `UPDATE infrastructure SET construction_project_id = NULL, construction_since = NULL WHERE id = $1::uuid`, e.infraA)
	})
	e.h.construction = &constructionCache{load: e.h.loadConstructionSnapshot}
	w = e.do("GET", one, e.editor, "")
	e.want("lesen", w, http.StatusOK)
	if m = e.got(w); m.TasksTotal != 0 || strings.Contains(w.Body.String(), "Geheimbau") || strings.Contains(w.Body.String(), task) {
		t.Errorf("Aufgabe an der Anlage im Bau sichtbar: %s", w.Body.String())
	}
	e.want("verborgene Aufgabe verknüpfen", e.do("POST", one+"/tasks", e.editor, `{"stand":"`+m.Stand+`","task_ids":["`+task+`"]}`), http.StatusBadRequest)
	e.want("alle lösen", e.do("POST", one+"/tasks", e.editor, `{"stand":"`+m.Stand+`","task_ids":[]}`), http.StatusOK)
	if n := e.id(`SELECT count(*)::text FROM project_milestone_tasks WHERE milestone_id = $1::uuid`, m.ID); n != "1" {
		t.Error("verborgene Verknüpfung gelöst")
	}
}

// Ein Administrator mit Stammabteilung erreicht über das Zugangs-Token nur deren Meilensteine.
func TestMilestonesAPIAdminHome(t *testing.T) {
	a := newATEnv(t)
	_, u, _, _, infA, infB := a.adminHome(t)
	h, root, _ := newAPIV1(a.pool, a.rb)
	t.Cleanup(func() { middleware.SetAccountCheck(nil) })
	tok, err := h.users.IssueToken(&users.User{ID: u.ID, Role: users.Role("admin")}, time.Hour, nil)
	a.must(err)
	stone := func(infra string) string {
		p := a.id(`INSERT INTO projects (name, created_by, responsible_to, infrastructure_id) VALUES ($1, $2::uuid, $2::uuid, $3::uuid) RETURNING id::text`, "MA Heim "+a.sfx, u.ID, infra)
		t.Cleanup(func() { _, _ = a.pool.Exec(context.Background(), `DELETE FROM projects WHERE id = $1::uuid`, p) })
		return a.id(`INSERT INTO project_milestones (project_id, name, planned_date) VALUES ($1::uuid, 'Heim', '2027-03-05') RETURNING id::text`, p)
	}
	for _, c := range []struct {
		infra string
		code  int
	}{{infA, http.StatusOK}, {infB, http.StatusForbidden}} {
		id := stone(c.infra)
		stands, err := msStands(a.ctx, a.pool, []string{id})
		a.must(err)
		for _, call := range [][3]string{{"GET", "", ""}, {"POST", "/reach", `{"stand":"` + stands[id] + `"}`}} {
			r := httptest.NewRequest(call[0], "/api/v1/milestones/"+id+call[1], strings.NewReader(call[2]))
			r.Header.Set("Authorization", "Bearer "+tok)
			w := httptest.NewRecorder()
			root.ServeHTTP(w, r)
			if w.Code != c.code || c.code == http.StatusForbidden && !strings.Contains(w.Body.String(), "Stammabteilung") {
				t.Errorf("%s%s: %d, erwartet %d: %s", call[0], call[1], w.Code, c.code, w.Body.String())
			}
		}
	}
}

func TestMilestonesAPIMCPTool(t *testing.T) {
	e := newMsAPIEnv(t)
	m := e.create("m")
	e.exec(`INSERT INTO project_milestones (project_id, name, planned_date) VALUES ($1::uuid, 'Verpasst', CURRENT_DATE - 5), ($1::uuid, 'Entfallen', CURRENT_DATE)`, e.project)
	e.exec(`UPDATE project_milestones SET status = 'dropped' WHERE project_id = $1::uuid AND name = 'Entfallen'`, e.project)
	e.exec(`INSERT INTO project_milestones (project_id, name, planned_date) VALUES ($1::uuid, 'Fremdstein', CURRENT_DATE)`, e.foreign)
	key := func(uid string) string {
		k, err := mcpNewSecret()
		e.must(err)
		e.exec(`INSERT INTO mcp_tokens (user_id, name, token_hash, prefix, expires_at) VALUES ($1::uuid, 'ms', $2, 'pdhmcp_m', now() + interval '1 day')`, uid, mcpHash(k))
		t.Cleanup(func() {
			_, _ = e.pool.Exec(context.Background(), `DELETE FROM mcp_tokens WHERE user_id = $1::uuid`, uid)
		})
		return k
	}
	for _, uid := range []string{e.viewer, e.no} {
		e.grant(uid, permMCPUse, "", true)
	}
	e.warm()
	vk, nk := key(e.viewer), key(e.no)
	tool := func(k, args string) string {
		return mcpCall(e.h, k, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"milestones","arguments":`+args+`}}`).Body.String()
	}
	out := tool(vk, `{}`)
	if !strings.Contains(out, m.ID) || !strings.Contains(out, "Verpasst") || strings.Contains(out, "Entfallen") || strings.Contains(out, "Fremdstein") {
		t.Errorf("offene: %s", out)
	}
	if out = tool(vk, `{"project_id":"`+e.project+`","state":"missed"}`); strings.Contains(out, m.ID) || !strings.Contains(out, "- Verpasst") {
		t.Errorf("verpasste: %s", out)
	}
	if out = tool(vk, `{"project_id":"`+e.project+`","state":"all"}`); !strings.Contains(out, "Entfallen") {
		t.Errorf("alle: %s", out)
	}
	if out = tool(vk, `{"project_id":"`+e.foreign+`"}`); strings.Contains(out, "Fremdstein") || !strings.Contains(out, `"isError":true`) {
		t.Errorf("fremdes Projekt: %s", out)
	}
	if out = tool(nk, `{}`); strings.Contains(out, m.ID) || strings.Contains(out, "Verpasst [") {
		t.Errorf("ohne Recht: %s", out)
	}
}
