//go:build integration

// Nachgebesserte Befunde der Meilenstein-Schnittstelle: Abteilungssperre der Rolle, unbekanntes Projekt, gleichzeitige
// Aufträge, Rückfrage „freier Tag“ bei überholtem Stand, Nullzeichen, Schreibweise von Kennungen, Verlauf, einheitlicher Stand.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run MilestonesAPI ./internal/web/
package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

const msUnknownID = "01900000-0000-7000-8000-00000000aaaa"

// everywhere: Person mit allen Projektrechten überall.
func (e *msAPIEnv) everywhere(name string) string {
	e.t.Helper()
	uid := e.user(name, e.roleTech, false)
	for _, p := range []string{"projects.view", "projects.edit", "projects.admin", permMCPUse} {
		e.grant(uid, p, "", true)
	}
	e.warm()
	return uid
}

// roleDept setzt die Abteilungssperre der Testrolle.
func (e *apiEnv) roleDept(dept string) {
	e.t.Helper()
	e.exec(`UPDATE roles SET department_id = $1::uuid WHERE key = $2`, dept, e.roleTech)
	e.t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `UPDATE roles SET department_id = NULL WHERE key = $1`, e.roleTech)
	})
}

// mcpKey: Schlüssel des KI-Zugangs mit allen Haken.
func (e *apiEnv) mcpKey(uid string) string {
	e.t.Helper()
	k, err := mcpNewSecret()
	e.must(err)
	e.exec(`INSERT INTO mcp_tokens (user_id, name, token_hash, prefix, expires_at, scope, setup) VALUES ($1::uuid, 'ms', $2, 'pdhmcp_m', now() + interval '1 day', 'write', true)`, uid, mcpHash(k))
	e.t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM mcp_calls WHERE user_id = $1::uuid`, uid)
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM mcp_tokens WHERE user_id = $1::uuid`, uid)
	})
	return k
}

func (e *apiEnv) tool(key, name, args string) string {
	e.t.Helper()
	return mcpCall(e.h, key, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"`+name+`","arguments":`+args+`}}`).Body.String()
}

// Abteilung der Rolle (roles.department_id): fremde Meilensteine bleiben auch mit Projektrechten überall verborgen.
func TestMilestonesAPIRoleDepartment(t *testing.T) {
	e := newMsAPIEnv(t)
	uid := e.everywhere("maglob")
	far := e.id(`INSERT INTO project_milestones (project_id, name, planned_date) VALUES ($1::uuid, 'Fremdstein', '2027-03-05') RETURNING id::text`, e.foreign)
	key := e.mcpKey(uid)
	one := "/milestones/" + far
	e.want("ohne Abteilungssperre", e.do("GET", one, uid, ""), http.StatusOK)
	stands, err := msStands(e.ctx, e.pool, []string{far})
	e.must(err)
	e.roleDept(e.deptA)
	st := `"stand":"` + stands[far] + `"`
	for _, c := range [][3]string{{"GET", "", ""}, {"PUT", "", `{` + st + `,"name":"Gekapert"}`}, {"POST", "/reach", `{` + st + `}`}, {"POST", "/status", `{` + st + `,"status":"at_risk"}`},
		{"POST", "/tasks", `{` + st + `,"task_ids":[]}`}, {"DELETE", "?stand=" + stands[far], ""}} {
		w := e.do(c[0], one+c[1], uid, c[2])
		e.want("fremd "+c[0]+c[1], w, http.StatusNotFound)
		if strings.Contains(w.Body.String(), "Fremdstein") {
			t.Errorf("%s%s nennt den fremden Meilenstein: %s", c[0], c[1], w.Body.String())
		}
	}
	if got := e.id(`SELECT COALESCE((SELECT name || status FROM project_milestones WHERE id = $1::uuid), 'weg')`, far); got != "Fremdsteinopen" {
		t.Errorf("fremder Meilenstein geändert: %s", got)
	}
	list := "/projects/" + e.foreign + "/milestones"
	e.want("fremde Liste", e.do("GET", list, uid, ""), http.StatusForbidden)
	e.want("fremd anlegen", e.do("POST", list, uid, `{"request_id":"r","name":"X","planned_date":"`+dueFriday+`"}`), http.StatusForbidden)
	for _, args := range []string{`{}`, `{"project_id":"` + e.foreign + `"}`} {
		if out := e.tool(key, "milestones", args); strings.Contains(out, "Fremdstein") || args != `{}` && !strings.Contains(out, `"isError":true`) {
			t.Errorf("KI-Zugang %s: %s", args, out)
		}
	}
	// eigene Abteilung unverändert
	m := e.create("rd")
	e.want("eigener", e.do("GET", "/milestones/"+m.ID, uid, ""), http.StatusOK)
	e.want("eigene Liste", e.do("GET", "/projects/"+e.project+"/milestones", uid, ""), http.StatusOK)
	if out := e.tool(key, "milestones", `{"project_id":"`+e.project+`"}`); !strings.Contains(out, m.ID) {
		t.Errorf("KI-Zugang eigenes Projekt: %s", out)
	}
}

func TestMilestonesAPIUnknownProject(t *testing.T) {
	e := newMsAPIEnv(t)
	uid := e.everywhere("maunb")
	path := "/projects/" + msUnknownID + "/milestones"
	e.want("Liste", e.do("GET", path, uid, ""), http.StatusNotFound)
	e.want("anlegen", e.do("POST", path, uid, `{"request_id":"n","name":"X","planned_date":"`+dueFriday+`"}`), http.StatusNotFound)
}

func TestMilestonesAPIParallelCreated(t *testing.T) {
	e := newMsAPIEnv(t)
	tok := e.token(e.editor, e.roleTech)
	for round := range 8 {
		var wg sync.WaitGroup
		codes := make([]int, 8)
		for i := range codes {
			wg.Go(func() {
				r := httptest.NewRequest("POST", "/api/v1/projects/"+e.project+"/milestones", strings.NewReader(`{"request_id":"pc`+itoa(round)+e.sfx+`","name":"P","planned_date":"2027-03-05"}`))
				r.Header.Set("Authorization", "Bearer "+tok)
				rec := httptest.NewRecorder()
				e.root.ServeHTTP(rec, r)
				codes[i] = rec.Code
			})
		}
		wg.Wait()
		n := map[int]int{}
		for _, c := range codes {
			n[c]++
		}
		if n[http.StatusCreated] != 1 || n[http.StatusOK] != len(codes)-1 {
			t.Fatalf("Runde %d: %v", round, n)
		}
	}
}

func TestMilestonesAPIStaleBeforeFreeDay(t *testing.T) {
	e := newMsAPIEnv(t)
	m := e.create("sf")
	w := e.do("POST", "/milestones/"+m.ID+"/status", e.editor, `{"stand":"alt","forecast_date":"2027-03-13"}`)
	e.want("überholt und Samstag", w, http.StatusConflict)
	if strings.Contains(w.Body.String(), "free_day") {
		t.Errorf("fragt nach dem freien Tag, obwohl der Stand überholt ist: %s", w.Body.String())
	}
}

func TestMilestonesAPINulCharacter(t *testing.T) {
	e := newMsAPIEnv(t)
	m := e.create("nu")
	e.exec(`UPDATE project_milestones SET baseline_date = planned_date WHERE id = $1::uuid`, m.ID)
	m = e.read(m.ID)
	one, st := "/milestones/"+m.ID, `{"stand":"`+m.Stand+`",`
	const nul = `"a\u0000b"`
	for _, f := range []string{`"name":` + nul, `"description":` + nul, `"phase":` + nul, `"planned_date":"2027-03-09","reason":` + nul} {
		e.want("ändern "+f, e.do("PUT", one, e.editor, st+f+`}`), http.StatusBadRequest)
	}
	e.want("Status", e.do("POST", one+"/status", e.editor, st+`"forecast_date":"2027-03-09","reason":`+nul+`}`), http.StatusBadRequest)
	path := "/projects/" + e.project + "/milestones"
	e.want("request_id", e.do("POST", path, e.editor, `{"request_id":`+nul+`,"name":"X","planned_date":"2027-03-05"}`), http.StatusBadRequest)
	e.want("anlegen", e.do("POST", path, e.editor, `{"request_id":"nul`+e.sfx+`","name":`+nul+`,"planned_date":"2027-03-05"}`), http.StatusBadRequest)
}

func (e *msAPIEnv) history(mid, field string) string {
	e.t.Helper()
	return e.id(`SELECT count(*)::text FROM record_history WHERE ref_type = 'milestone' AND ref_id = $1::uuid AND field_name = $2`, mid, field)
}

func TestMilestonesAPIUpperCaseID(t *testing.T) {
	e := newMsAPIEnv(t)
	m := e.create("up")
	w := e.do("PUT", "/milestones/"+m.ID, e.editor, `{"stand":"`+m.Stand+`","responsible_id":"`+strings.ToUpper(e.person)+`"}`)
	e.want("gleiche Person groß geschrieben", w, http.StatusOK)
	if n := e.history(m.ID, "responsible"); n != "0" {
		t.Errorf("Verlauf meldet %s Wechsel der Person", n)
	}
	w = e.do("POST", "/projects/"+e.project+"/milestones", e.editor, `{"request_id":"up`+e.sfx+`","name":"Rohbau","planned_date":"`+dueFriday+`","responsible_id":"`+strings.ToUpper(e.person)+`"}`)
	e.want("derselbe Auftrag groß geschrieben", w, http.StatusOK)
}

func TestMilestonesAPIStatusAndForecastHistory(t *testing.T) {
	e := newMsAPIEnv(t)
	m := e.create("hf")
	e.want("in Gefahr mit Prognose", e.do("POST", "/milestones/"+m.ID+"/status", e.editor, `{"stand":"`+m.Stand+`","status":"at_risk","forecast_date":"2027-03-10"}`), http.StatusOK)
	if s, f := e.history(m.ID, "status"), e.history(m.ID, "forecast"); s != "1" || f != "1" {
		t.Errorf("Verlauf: Status %s, Prognose %s, erwartet je 1", s, f)
	}
}

// Ohne auto_from_tasks bleibt eine zwischen Lesen und Sperre umgestellte Automatik stehen.
func TestMilestonesAPITasksKeepAuto(t *testing.T) {
	e := newMsAPIEnv(t)
	m := e.create("ka")
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer func() { _ = tx.Rollback(context.Background()) }()
	_, err = tx.Exec(e.ctx, `UPDATE project_milestones SET auto_from_tasks = true WHERE id = $1::uuid`, m.ID)
	e.must(err)
	var pid int
	e.must(tx.QueryRow(e.ctx, `SELECT pg_backend_pid()`).Scan(&pid))
	done := make(chan error, 1)
	go func() {
		done <- e.h.msSetTasks(e.ctx, constructionSight{}, e.project, m.ID, nil, nil, msOp{Actor: e.editor})
	}()
	for i := 0; ; i++ {
		if e.id(`SELECT count(*)::text FROM pg_stat_activity WHERE $1::int = ANY(pg_blocking_pids(pid))`, pid) != "0" {
			break
		}
		if i > 200 {
			t.Fatal("msSetTasks wartet nicht auf die Sperre")
		}
		time.Sleep(25 * time.Millisecond)
	}
	e.must(tx.Commit(e.ctx))
	e.must(<-done)
	if got := e.id(`SELECT auto_from_tasks::text FROM project_milestones WHERE id = $1::uuid`, m.ID); got != "true" {
		t.Error("Automatik zurückgesetzt")
	}
	if n := e.history(m.ID, "auto"); n != "0" {
		t.Errorf("Verlauf meldet %s Umstellungen der Automatik", n)
	}
}

// „stand“ und Angaben einer Antwort gehören zusammen, auch während jemand laufend ändert.
func TestMilestonesAPIConsistentAnswer(t *testing.T) {
	e := newMsAPIEnv(t)
	m := e.create("co")
	names := map[string]string{m.Stand: m.Name} // stand → Name
	stop, finished := make(chan struct{}), make(chan error, 1)
	go func() {
		for i := 0; ; i++ {
			select {
			case <-stop:
				finished <- nil
				return
			default:
			}
			name := "N" + itoa(i)
			_, err := e.pool.Exec(e.ctx, `UPDATE project_milestones SET name = $2 WHERE id = $1::uuid`, m.ID, name)
			if err == nil {
				var st map[string]string
				if st, err = msStands(e.ctx, e.pool, []string{m.ID}); err == nil {
					names[st[m.ID]] = name
				}
			}
			if err != nil {
				finished <- err
				return
			}
		}
	}()
	var seen []msJSON
	for range 150 {
		seen = append(seen, e.read(m.ID))
		w := e.do("GET", "/projects/"+e.project+"/milestones", e.viewer, "")
		for st := range strings.SplitSeq(w.Body.String(), `"name":"`) {
			if name, rest, ok := strings.Cut(st, `"`); ok {
				if _, after, ok := strings.Cut(rest, `"stand":"`); ok {
					seen = append(seen, msJSON{Name: name, Stand: after[:32]})
				}
			}
		}
	}
	close(stop)
	e.must(<-finished)
	bad := 0
	for _, s := range seen {
		if names[s.Stand] != s.Name {
			bad++
		}
	}
	if bad > 0 || len(seen) < 300 {
		t.Errorf("%d von %d Antworten mit stand eines anderen Zustands", bad, len(seen))
	}
}

// Lässt sich der Verlauf nicht schreiben, bleibt auch die Änderung aus.
func TestMilestonesAPIHistoryInTransaction(t *testing.T) {
	e := newMsAPIEnv(t)
	m := e.create("hi")
	fn := "ms_hist_" + e.sfx
	e.exec(`CREATE FUNCTION ` + fn + `() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
		IF NEW.ref_id IN ('` + m.ID + `', '` + e.project + `') THEN RAISE EXCEPTION 'verlauf gesperrt' USING ERRCODE = 'data_exception'; END IF; RETURN NEW; END $$`)
	e.exec(`CREATE TRIGGER ` + fn + ` BEFORE INSERT ON record_history FOR EACH ROW EXECUTE FUNCTION ` + fn + `()`)
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DROP FUNCTION `+fn+`() CASCADE`) })
	task := e.id(`INSERT INTO tasks (title, description, project_id, infrastructure_id, created_by) VALUES ('MA', '', $1::uuid, $2::uuid, $3::uuid) RETURNING id::text`, e.project, e.infraA, e.editor)
	one, st := "/milestones/"+m.ID, `{"stand":"`+m.Stand+`"`
	for _, c := range [][3]string{{"PUT", one, st + `,"name":"Neu"}`}, {"POST", one + "/status", st + `,"status":"at_risk"}`}, {"POST", one + "/reach", st + `}`},
		{"POST", one + "/tasks", st + `,"task_ids":["` + task + `"]}`}, {"DELETE", one + "?stand=" + m.Stand, ""},
		{"POST", "/projects/" + e.project + "/milestones", `{"request_id":"hx` + e.sfx + `","name":"Ohne","planned_date":"2027-03-05"}`}} {
		w := e.do(c[0], c[1], e.boss, c[2])
		e.want(c[0]+" "+c[1], w, http.StatusInternalServerError)
		if strings.Contains(w.Body.String(), "verlauf gesperrt") {
			t.Errorf("Datenbanktext in der Antwort: %s", w.Body.String())
		}
	}
	if n := e.id(`SELECT count(*)::text FROM project_milestones WHERE project_id = $1::uuid`, e.project); n != "1" {
		t.Fatalf("%s Meilensteine, erwartet 1", n)
	}
	if got := e.read(m.ID); got.Stand != m.Stand {
		t.Errorf("trotz Fehler geändert: %+v", got)
	}
}
