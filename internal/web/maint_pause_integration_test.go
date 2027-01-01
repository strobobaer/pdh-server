//go:build integration

// Wartung unterbrechen und weitermachen: Zeit genau einmal, Abschnitte, Rückfrage beim Abschluss, vergessene Abschnitte.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run "TestPause|TestMaintSession|TestFinish|TestMaintComplete" ./internal/web/
package web

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"pdh/internal/modules/maintenance"
)

// pauseEnv: Rundgang mit zwei Stationen zu je drei Punkten, Abteilung A; Max und Eva dürfen nur abschließen.
type pauseEnv struct {
	*mstEnv
	max, eva, st1, st2 string
	steps              []string
	n                  int
}

func newPauseEnv(t *testing.T) *pauseEnv {
	e := &pauseEnv{mstEnv: newMstEnv(t)}
	e.st1, e.st2 = e.plant("Station Eins ", e.dA), e.plant("Station Zwei ", e.dA)
	e.exec(`UPDATE infrastructure SET department_id = $2::uuid WHERE id = (SELECT infrastructure_id FROM maintenance_plans WHERE id = $1::uuid)`, e.plan, e.dA)
	p, err := e.h.maint.Repo().GetPlan(e.ctx, e.plan)
	e.must(err)
	e.must(e.h.maint.Repo().UpdatePlan(e.ctx, e.plan, &maintenance.PlanInput{Name: p.Name, InfrastructureID: p.InfrastructureID, IsRound: true,
		IntervalUnit: p.IntervalUnit, IntervalCount: p.IntervalCount, Checklists: []maintenance.PlanChecklistInput{
			{TemplateID: e.tpl, InfrastructureID: e.st1}, {TemplateID: e.tpl, InfrastructureID: e.st2}}}))
	e.must(e.h.maint.Repo().EnsureSteps(e.ctx, e.task))
	e.max = e.person("pzmax", "maintenance.view", "maintenance.complete@"+e.dA)
	e.eva = e.person("pzeva", "maintenance.view", "maintenance.complete@"+e.dA)
	e.exec(`UPDATE users SET first_name = 'Max', last_name = 'Muster' WHERE id = $1::uuid`, e.max)
	e.exec(`UPDATE users SET first_name = 'Eva', last_name = 'Muster' WHERE id = $1::uuid`, e.eva)
	// zugewiesen an eine dritte Person: „ohne Zuständige darf jeder“ greift nicht
	e.exec(`UPDATE maintenance_tasks SET assigned_to = $2::uuid WHERE id = $1::uuid`, e.task, e.uid)
	steps, err := e.h.maint.Repo().Steps(e.ctx, e.task)
	e.must(err)
	for _, s := range steps {
		e.steps = append(e.steps, s.ID)
	}
	if len(e.steps) != 6 {
		t.Fatalf("%d Punkte statt 6", len(e.steps))
	}
	e.warm()
	t.Cleanup(func() {
		bg := context.Background()
		for _, q := range []string{`DELETE FROM work_sessions WHERE user_id = ANY($1::uuid[])`, `DELETE FROM time_entries WHERE user_id = ANY($1::uuid[])`,
			`DELETE FROM request_once WHERE user_id = ANY($1::uuid[])`} {
			_, _ = e.pool.Exec(bg, q, []string{e.max, e.eva, e.uid})
		}
	})
	return e
}

func (e *pauseEnv) post(path, pattern string, fn http.HandlerFunc, uid string, body map[string]any) (int, map[string]any) {
	e.t.Helper()
	b, _ := json.Marshal(body)
	r := e.req("POST", path, uid, nil)
	r.Body, r.ContentLength = io.NopCloser(bytes.NewReader(b)), int64(len(b))
	r.Header.Set("Content-Type", "application/json")
	w := e.serve(pattern, fn, r)
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

func (e *pauseEnv) step(uid string, i int) {
	e.t.Helper()
	if w, _ := e.stepPost(uid, e.steps[i], map[string]any{"done": true}); w.Code != 200 {
		e.t.Fatalf("Punkt %d: %d %s", i, w.Code, w.Body.String())
	}
}

func (e *pauseEnv) pause(uid string, body map[string]any) (int, map[string]any) {
	e.t.Helper()
	if body["once"] == nil {
		e.n++
		body["once"] = fmt.Sprintf("einmal-%s-%d", e.sfx, e.n)
	}
	return e.post("/complete/maintenance/"+e.task+"/pause", "/complete/{type}/{id}/pause", e.h.MaintPauseWeb, uid, body)
}

func (e *pauseEnv) finish(uid string, body map[string]any) (int, map[string]any) {
	e.t.Helper()
	return e.post("/complete/maintenance/"+e.task, "/complete/{type}/{id}", e.h.CompletionWeb, uid, body)
}

func (e *pauseEnv) num(q string, args ...any) int {
	e.t.Helper()
	var n int
	e.must(e.pool.QueryRow(e.ctx, q, args...).Scan(&n))
	return n
}

func (e *pauseEnv) entries(uid string) int {
	return e.num(`SELECT COUNT(*) FROM time_entries WHERE user_id = $1::uuid AND ref_id = $2::uuid`, uid, e.task)
}

func (e *pauseEnv) taskStatus() string {
	return e.id(`SELECT status::text FROM maintenance_tasks WHERE id = $1::uuid`, e.task)
}

func (e *pauseEnv) last(uid string) *maintenance.Session {
	e.t.Helper()
	list, err := e.h.maint.Repo().Sessions(e.ctx, e.task)
	e.must(err)
	for _, s := range list {
		if s.UserID == uid {
			return s
		}
	}
	e.t.Fatal("kein Abschnitt")
	return nil
}

func TestPauseBooksOnce(t *testing.T) {
	e := newPauseEnv(t)
	e.step(e.max, 0)
	in := map[string]any{"once": "doppelklick-" + e.sfx, "minutes": 30, "note": "Kran gesperrt", "colleagues": []string{e.eva}}
	code, out := e.pause(e.max, in)
	if code != 200 || dataOf(out)["already"] != false || dataOf(out)["waiting"] != true {
		t.Fatalf("Unterbrechen: %d %v", code, out)
	}
	s := e.last(e.max)
	if s.EndKind != maintenance.EndPaused || s.TimeEntryID == "" || s.Note != "Kran gesperrt" || s.StationInfraID != e.st1 || s.OriginVia != zeitViaPDH {
		t.Fatalf("Abschnitt: %+v", s)
	}
	if n := e.num(`SELECT COUNT(*) FROM time_entries WHERE user_id = $1::uuid AND ref_type::text = 'maintenance' AND duration_min = 30 AND NOT pending`, e.max); n != 1 {
		t.Fatalf("%d eigene Einträge", n)
	}
	if n := e.num(`SELECT COUNT(*) FROM time_entries WHERE user_id = $1::uuid AND pending AND pending_from = $2::uuid`, e.eva, e.max); n != 1 {
		t.Fatalf("%d gelbe Einträge für Eva", n)
	}
	if e.taskStatus() != "pending" {
		t.Fatal("der Auftrag muss warten")
	}
	msg := e.id(`SELECT message FROM record_history WHERE ref_id = $1::uuid AND action = 'paused'`, e.task)
	if msg != "Unterbrochen bei Station 1 von 2 – 1 von 6 Punkten. Notiz: Kran gesperrt" {
		t.Fatalf("Verlauf: %q", msg)
	}
	if n := e.num(`SELECT COUNT(*) FROM maintenance_task_actions WHERE task_id = $1::uuid`, e.task); n != 0 {
		t.Fatal("Unterbrechen ist keine Maßnahme")
	}
	if code, out = e.pause(e.max, in); code != 200 || dataOf(out)["already"] != true || e.entries(e.max) != 1 {
		t.Fatalf("zweites Absenden: %d %v", code, out)
	}
}

func TestPauseSecondDevice(t *testing.T) {
	e := newPauseEnv(t)
	opened := time.Now().Add(-10 * time.Minute).Format(time.RFC3339)
	e.step(e.max, 0)
	if code, out := e.pause(e.max, map[string]any{"minutes": 5, "opened_at": opened}); code != 200 {
		t.Fatalf("%d %v", code, out)
	}
	code, out := e.pause(e.max, map[string]any{"minutes": 5, "opened_at": opened, "start": time.Now().Add(-3 * time.Hour).Format("2006-01-02T15:04")})
	if code != 409 || !strings.HasPrefix(fmt.Sprint(out["error"]), "Schon unterbrochen um ") || e.entries(e.max) != 1 {
		t.Fatalf("zweites Gerät: %d %v", code, out)
	}
}

func TestPauseStopsClock(t *testing.T) {
	e := newPauseEnv(t)
	e.step(e.max, 0)
	run := e.id(`INSERT INTO time_entries (user_id, ref_type, ref_id, started_at) VALUES ($1::uuid, 'maintenance', $2::uuid, now() - interval '40 minutes') RETURNING id::text`, e.max, e.task)
	code, out := e.pause(e.max, map[string]any{"minutes": 5})
	if code != 200 || dataOf(out)["stopped"] != "clock" || e.entries(e.max) != 1 || e.last(e.max).TimeEntryID != run {
		t.Fatalf("%d %v", code, out)
	}
	if n := e.num(`SELECT duration_min FROM time_entries WHERE id = $1::uuid`, run); n != 40 {
		t.Fatalf("%d min", n)
	}
}

// Läuft die Uhr an einem anderen Vorgang, endet sie beim Unterbrechen (Entscheidung B) und überschneidet nichts.
func TestPauseStopsOtherClock(t *testing.T) {
	e := newPauseEnv(t)
	e.step(e.max, 0)
	other := e.id(`INSERT INTO maintenance_tasks (title, infrastructure_id, due_date, status, created_by) SELECT 'Andere ' || $2::text, infrastructure_id, due_date, 'open', created_by
		FROM maintenance_tasks WHERE id = $1::uuid RETURNING id::text`, e.task, e.sfx)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM maintenance_tasks WHERE id = $1::uuid`, other)
	})
	run := e.id(`INSERT INTO time_entries (user_id, ref_type, ref_id, started_at) VALUES ($1::uuid, 'maintenance', $2::uuid, now() - interval '60 minutes') RETURNING id::text`, e.max, other)
	code, out := e.pause(e.max, map[string]any{"minutes": 20})
	if code != 200 || dataOf(out)["stopped"] != "" {
		t.Fatalf("%d %v", code, out)
	}
	if n := e.num(`SELECT duration_min FROM time_entries WHERE id = $1::uuid`, run); n < 39 || n > 41 {
		t.Fatalf("die andere Zeit endet am Beginn der gebuchten: %d min", n)
	}
	if !strings.Contains(fmt.Sprint(dataOf(out)["note_text"]), "wurde beendet") {
		t.Fatalf("Hinweis fehlt: %v", out)
	}
}

func TestPauseStopsTerminalWork(t *testing.T) {
	e := newPauseEnv(t)
	e.step(e.max, 0)
	e.exec(`INSERT INTO work_sessions (user_id, ref_type, ref_id, title, started_at, origin_via) VALUES ($1::uuid, 'maintenance', $2::uuid, 'Rundgang', now() - interval '25 minutes', 'terminal_karte')`, e.max, e.task)
	code, out := e.pause(e.max, map[string]any{})
	if code != 200 || dataOf(out)["stopped"] != "work" || e.entries(e.max) != 1 || e.last(e.max).TimeEntryID == "" {
		t.Fatalf("%d %v", code, out)
	}
	if n := e.num(`SELECT COUNT(*) FROM work_sessions WHERE user_id = $1::uuid AND ended_at IS NULL`, e.max); n != 0 {
		t.Fatal("die Arbeit am Terminal läuft noch")
	}
}

func TestPauseRefusals(t *testing.T) {
	e := newPauseEnv(t)
	e.step(e.max, 0)
	if code, out := e.pause(e.max, map[string]any{}); code != 400 || out["error"] != "Bitte die Zeit angeben." {
		t.Fatalf("ohne Zeit: %d %v", code, out)
	}
	if code, _ := e.pause(e.max, map[string]any{"minutes": 5, "station_id": e.task}); code != 400 {
		t.Fatalf("fremde Station: %d", code)
	}
	if code, _ := e.pause(e.max, map[string]any{"minutes": 5, "note": strings.Repeat("x", 501)}); code != 400 {
		t.Fatalf("lange Notiz: %d", code)
	}
	e.exec(`INSERT INTO time_entries (user_id, ref_type, ref_id, started_at, ended_at, duration_min) VALUES ($1::uuid, 'maintenance', gen_random_uuid(), now() - interval '30 minutes', now() - interval '10 minutes', 20)`, e.max)
	once := "ueberschneidung-" + e.sfx
	code, out := e.pause(e.max, map[string]any{"minutes": 20, "once": once})
	if code != 409 || out["error"] == "" {
		t.Fatalf("Überschneidung: %d %v", code, out)
	}
	if s := e.last(e.max); s.EndedAt != nil || e.taskStatus() != "in_progress" || e.entries(e.max) != 0 {
		t.Fatal("nach einer Ablehnung darf nichts geändert sein")
	}
	// dieselbe Kennung gilt nach der Ablehnung weiter
	if code, out := e.pause(e.max, map[string]any{"minutes": 5, "once": once}); code != 200 || dataOf(out)["already"] != false {
		t.Fatalf("nach der Korrektur: %d %v", code, out)
	}
}

func TestPauseOthersWorking(t *testing.T) {
	e := newPauseEnv(t)
	e.step(e.max, 0)
	e.step(e.eva, 3)
	if code, out := e.pause(e.max, map[string]any{"minutes": 5}); code != 200 || dataOf(out)["waiting"] != false || e.taskStatus() != "in_progress" {
		t.Fatalf("%d %v %s", code, out, e.taskStatus())
	}
	if code, _ := e.pause(e.eva, map[string]any{"minutes": 5}); code != 200 || e.taskStatus() != "pending" {
		t.Fatal("nach der letzten Person wartet der Auftrag")
	}
}

func TestPauseWithoutSession(t *testing.T) {
	e := newPauseEnv(t)
	opened := time.Now().Add(-20 * time.Minute)
	if code, out := e.pause(e.max, map[string]any{"minutes": 20, "opened_at": opened.Format(time.RFC3339)}); code != 200 {
		t.Fatalf("%d %v", code, out)
	}
	if s := e.last(e.max); s.EndKind != maintenance.EndPaused || s.StartedAt.Unix() != opened.Unix() {
		t.Fatalf("%+v", s)
	}
}

func TestPauseTokenScopeAndVia(t *testing.T) {
	e := newPauseEnv(t)
	tok := boardTestToken(t, jwt.MapClaims{"sub": e.max, "scope": boardCompleteScope, "ref": "maintenance:" + e.task, "exp": time.Now().Add(time.Minute).Unix()})
	e.h.jwtSecret = boardTestSecret
	req := func(path string) *http.Request {
		r := httptest.NewRequest("POST", path, nil)
		r.Header.Set("Authorization", "Bearer "+tok)
		return r
	}
	own := req("/complete/maintenance/" + e.task + "/pause")
	if e.h.boardCompleteClaims(own) == nil || e.h.completionVia(own) != vorgViaLeitstand {
		t.Fatal("das Token des Leitstands gilt für das Unterbrechen dieses Auftrags")
	}
	if e.h.boardCompleteClaims(req("/complete/maintenance/"+e.st1+"/pause")) != nil {
		t.Fatal("das Token gilt für keinen anderen Auftrag")
	}
	if v := e.h.completionVia(httptest.NewRequest("POST", "/complete/maintenance/"+e.task+"/pause", nil)); v != zeitViaPDH {
		t.Fatalf("ohne Token: %s", v)
	}
}

// Unterbrechen und „Arbeit beenden“ am Terminal derselben Person zugleich: keine gegenseitige Blockade.
func TestPauseLockOrder(t *testing.T) {
	e := newPauseEnv(t)
	for i := 0; i < 10; i++ {
		e.exec(`DELETE FROM time_entries WHERE user_id = $1::uuid`, e.max)
		e.exec(`INSERT INTO work_sessions (user_id, ref_type, ref_id, title, started_at, origin_via) VALUES ($1::uuid, 'maintenance', $2::uuid, 'Rundgang', now() - interval '5 minutes', 'terminal_karte')`, e.max, e.task)
		done := make(chan error, 2)
		go func() {
			code, out := e.pause(e.max, map[string]any{"minutes": 1, "start": time.Now().Add(-3 * time.Hour).Format("2006-01-02T15:04"), "once": fmt.Sprintf("sperre-%s-%d", e.sfx, i)})
			if code >= 500 {
				done <- fmt.Errorf("%d %v", code, out)
				return
			}
			done <- nil
		}()
		go func() {
			tx, err := e.pool.Begin(e.ctx)
			if err == nil {
				defer tx.Rollback(e.ctx)
				if err = timeLockPeople(e.ctx, tx, []string{e.max}); err == nil {
					if _, err = e.h.workStopTx(e.ctx, tx, e.max, time.Now()); err == nil {
						err = tx.Commit(e.ctx)
					}
				}
			}
			done <- err
		}()
		for k := 0; k < 2; k++ {
			select {
			case err := <-done:
				if err != nil {
					t.Fatalf("Lauf %d: %v", i, err)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("Blockade")
			}
		}
	}
}

func TestMaintCompleteRightContinues(t *testing.T) {
	e := newPauseEnv(t)
	viewer := e.person("pzview", "maintenance.view")
	wrong := e.person("pzwrong", "maintenance.view", "maintenance.complete@"+e.dB)
	e.warm()
	get := func(uid string) int {
		return e.serve("/complete/{type}/{id}", e.h.CompletionInfoWeb, e.req("GET", "/complete/maintenance/"+e.task, uid, nil)).Code
	}
	if get(e.max) != 200 {
		t.Fatal("„Wartung abschließen“ in der Abteilung genügt zum Weitermachen")
	}
	for _, uid := range []string{viewer, wrong} {
		if get(uid) != 403 {
			t.Fatal("ohne Recht in der Abteilung bleibt der Auftrag zu")
		}
		if code, _ := e.pause(uid, map[string]any{"minutes": 5}); code != 403 {
			t.Fatalf("Unterbrechen ohne Recht: %d", code)
		}
	}
}

func TestFinishClosesSessions(t *testing.T) {
	e := newPauseEnv(t)
	for i := 0; i < 3; i++ {
		e.step(e.max, i)
		e.step(e.eva, i+3)
	}
	e.exec(`UPDATE maintenance_task_sessions SET started_at = now() - interval '50 minutes' WHERE task_id = $1::uuid AND user_id = $2::uuid`, e.task, e.eva)
	// ein Teil von Evas Zeit ist schon gebucht: ihr Vorschlag wird gekürzt, nie abgelehnt
	e.exec(`INSERT INTO time_entries (user_id, ref_type, ref_id, started_at, ended_at, duration_min) VALUES ($1::uuid, 'maintenance', gen_random_uuid(), now() - interval '60 minutes', now() - interval '30 minutes', 30)`, e.eva)
	in := map[string]any{"finish": true, "minutes": 20, "comment": "Alles geprüft", "no_parts": true}
	code, out := e.finish(e.max, in)
	others, _ := out["others_open"].([]any)
	if code != 409 || len(others) != 1 || others[0] != "Eva Muster (Station 2)" || strings.Contains(fmt.Sprint(out["error"]), "Eva") {
		t.Fatalf("Rückfrage: %d %v", code, out)
	}
	if e.entries(e.max) != 0 || e.last(e.eva).EndedAt != nil {
		t.Fatal("die Rückfrage darf nichts speichern")
	}
	in["close_others"] = true
	if code, out = e.finish(e.max, in); code != 200 || out["closed"] != true {
		t.Fatalf("Abschluss: %d %v", code, out)
	}
	if s := e.last(e.max); s.EndKind != maintenance.EndFinished || s.TimeEntryID == "" {
		t.Fatalf("Max: %+v", s)
	}
	s := e.last(e.eva)
	if s.EndKind != maintenance.EndClosedByOther || s.TimeEntryID == "" {
		t.Fatalf("Eva: %+v", s)
	}
	if n := e.num(`SELECT duration_min FROM time_entries WHERE id = $1::uuid AND pending AND pending_from = $2::uuid`, s.TimeEntryID, e.max); n < 29 || n > 31 {
		t.Fatalf("Vorschlag für Eva: %d min", n)
	}
}

func TestFinishAfterPause(t *testing.T) {
	e := newPauseEnv(t)
	for i := 0; i < 3; i++ {
		e.step(e.max, i)
	}
	// fehlende Pflichtpunkte: der Abschluss scheitert, der Abschnitt bleibt offen
	if code, _ := e.finish(e.max, map[string]any{"finish": true, "minutes": 5, "comment": "Fertig", "no_parts": true}); code != 400 || e.last(e.max).EndedAt != nil {
		t.Fatal("Abschluss ohne Pflichtpunkte")
	}
	if code, out := e.pause(e.max, map[string]any{"minutes": 30}); code != 200 {
		t.Fatalf("%v", out)
	}
	for i := 3; i < 6; i++ {
		e.step(e.eva, i)
	}
	if code, out := e.finish(e.eva, map[string]any{"finish": true, "minutes": 20, "comment": "Rest geprüft", "no_parts": true}); code != 200 || out["closed"] != true {
		t.Fatalf("%d %v", code, out)
	}
	if e.entries(e.max) != 1 || e.entries(e.eva) != 1 {
		t.Fatal("jede Person hat genau eine Zeitbuchung")
	}
}

func TestPauseReplacesMoreOnChecklist(t *testing.T) {
	e := newPauseEnv(t)
	code, out := e.finish(e.max, map[string]any{"minutes": 5, "comment": "Geht weiter"})
	if code != 400 || !strings.Contains(fmt.Sprint(out["error"]), "Unterbrechen") || e.entries(e.max) != 0 {
		t.Fatalf("mit Checkliste: %d %v", code, out)
	}
	e.exec(`DELETE FROM maintenance_task_steps WHERE task_id = $1::uuid`, e.task)
	e.exec(`UPDATE maintenance_tasks SET plan_id = NULL WHERE id = $1::uuid`, e.task)
	defer e.exec(`UPDATE maintenance_tasks SET plan_id = $2::uuid WHERE id = $1::uuid`, e.task, e.plan)
	if code, out := e.finish(e.max, map[string]any{"minutes": 5, "comment": "Geht weiter"}); code != 200 {
		t.Fatalf("ohne Checkliste wie bisher: %d %v", code, out)
	}
	if code, _ := e.pause(e.max, map[string]any{"minutes": 5, "start": time.Now().Add(-3 * time.Hour).Format("2006-01-02T15:04")}); code != 400 {
		t.Fatalf("Unterbrechen ohne Checkliste: %d", code)
	}
}

func TestMaintSessionAutoClose(t *testing.T) {
	e := newPauseEnv(t)
	e.step(e.max, 0)
	e.step(e.eva, 3)
	now := time.Now()
	set := func(uid string, start, last time.Duration) {
		e.exec(`UPDATE maintenance_task_sessions SET started_at = $3, last_step_at = $4 WHERE task_id = $1::uuid AND user_id = $2::uuid AND ended_at IS NULL`, e.task, uid, now.Add(-start), now.Add(-last))
	}
	set(e.max, 3*time.Hour, 2*time.Hour+time.Minute)
	set(e.eva, 3*time.Hour, 2*time.Hour-time.Minute)
	tick := func() {
		t.Helper()
		if _, err := e.h.maintSessionTick(e.ctx, now); err != nil {
			t.Fatal(err)
		}
	}
	tick()
	s := e.last(e.max)
	if s.EndKind != maintenance.EndAuto || s.TimeEntryID == "" || e.last(e.eva).EndedAt != nil || e.taskStatus() != "in_progress" {
		t.Fatalf("Max vergessen, Eva arbeitet: %+v %s", s, e.taskStatus())
	}
	if n := e.num(`SELECT duration_min FROM time_entries WHERE id = $1::uuid AND pending AND pending_from IS NULL`, s.TimeEntryID); n != 59 {
		t.Fatalf("Vorschlag: %d min", n)
	}
	tick()
	if e.entries(e.max) != 1 {
		t.Fatal("zweiter Lauf bucht doppelt")
	}
	// kein Zeitraum (Beginn = letzter Punkt): kein Eintrag, der Abschnitt endet trotzdem
	set(e.eva, 3*time.Hour, 3*time.Hour)
	tick()
	if s := e.last(e.eva); s.EndKind != maintenance.EndAuto || s.TimeEntryID != "" || e.taskStatus() != "pending" {
		t.Fatalf("Eva: %+v %s", s, e.taskStatus())
	}
	info, err := e.h.maint.Repo().PauseInfos(e.ctx, []string{e.task})
	e.must(err)
	if p := info[e.task]; !p.Paused || !p.Auto {
		t.Fatalf("Schild: %+v", p)
	}
	// Auftrag auf einem anderen Weg abgeschlossen: der Lauf räumt den offenen Abschnitt nach 10 Minuten auf
	e.step(e.max, 1)
	e.exec(`UPDATE maintenance_tasks SET status = 'done', completed_at = now() - interval '11 minutes', updated_at = now() - interval '11 minutes' WHERE id = $1::uuid`, e.task)
	tick()
	if e.last(e.max).EndedAt == nil || e.taskStatus() != "done" {
		t.Fatal("Abschnitt an einem abgeschlossenen Auftrag")
	}
}

// info: GET /complete/maintenance/{id} bzw. …/pause, wie Assistent und Fenster sie laden.
func (e *pauseEnv) info(uid, path, pattern string, fn http.HandlerFunc) map[string]any {
	e.t.Helper()
	w := e.serve(pattern, fn, e.req("GET", "/complete/maintenance/"+e.task+path, uid, nil))
	if w.Code != 200 {
		e.t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
	}
	var out map[string]any
	e.must(json.Unmarshal(w.Body.Bytes(), &out))
	return dataOf(out)
}

func TestCompletionInfoPauseBlock(t *testing.T) {
	e := newPauseEnv(t)
	wiz := func(uid string) map[string]any {
		return e.info(uid, "", "/complete/{type}/{id}", e.h.CompletionInfoWeb)
	}
	box := func(uid string) map[string]any {
		return e.info(uid, "/pause", "/complete/{type}/{id}/pause", e.h.MaintPauseInfoWeb)
	}
	if d := wiz(e.max); d["can_pause"] != true || d["pause"] != nil || d["working"] != nil {
		t.Fatalf("frischer Auftrag: %v %v %v", d["can_pause"], d["pause"], d["working"])
	}
	e.step(e.max, 0)
	if d := wiz(e.max); d["working"] != nil {
		t.Fatalf("sich selbst nennt niemand: %v", d["working"])
	}
	working := fmt.Sprint(wiz(e.eva)["working"])
	if !strings.Contains(working, "Max Muster") || !strings.Contains(working, "station_no:1") {
		t.Fatalf("wer ist wo: %s", working)
	}
	// Vorschlag: Beginn des Abschnitts, nie vor dem Ende des letzten eigenen Eintrags
	now := time.Now()
	e.exec(`UPDATE maintenance_task_sessions SET started_at = now() - interval '50 minutes' WHERE task_id = $1::uuid`, e.task)
	if d := box(e.max); d["suggest_start"] != now.Add(-50*time.Minute).Format("2006-01-02T15:04") || d["station_id"] != e.st1 || d["other"] != nil || len(d["stations"].([]any)) != 2 {
		t.Fatalf("Vorschlag: %v", d)
	}
	e.exec(`INSERT INTO time_entries (user_id, ref_type, ref_id, started_at, ended_at, duration_min) VALUES ($1::uuid, 'maintenance', gen_random_uuid(), now() - interval '60 minutes', now() - interval '20 minutes', 40)`, e.max)
	d := box(e.max)
	start, err := time.ParseInLocation("2006-01-02T15:04", fmt.Sprint(d["suggest_start"]), time.Local)
	e.must(err)
	if start.Before(now.Add(-20 * time.Minute)) {
		t.Fatalf("Vorschlag überschneidet den letzten Eintrag: %v", start)
	}
	if code, out := e.pause(e.max, map[string]any{"start": d["suggest_start"], "minutes": d["suggest_min"], "note": "Kran gesperrt"}); code != 200 {
		t.Fatalf("der Vorschlag muss sich buchen lassen: %d %v", code, out)
	}
	p, _ := wiz(e.eva)["pause"].(map[string]any)
	if p["by"] != "Max Muster" || p["note"] != "Kran gesperrt" || p["station_no"] != float64(1) || p["station_count"] != float64(2) {
		t.Fatalf("Übergabe: %v", p)
	}
	// 20 Minuten ohne Punkt: arbeitet nicht mehr „gerade“
	e.step(e.eva, 3)
	e.exec(`UPDATE maintenance_task_sessions SET started_at = now() - interval '30 minutes', last_step_at = now() - interval '20 minutes' WHERE task_id = $1::uuid AND ended_at IS NULL`, e.task)
	if d := wiz(e.max); d["working"] != nil {
		t.Fatalf("zu lange her: %v", d["working"])
	}
	// eine Uhr an einem anderen Vorgang wird vorher genannt
	e.exec(`INSERT INTO time_entries (user_id, ref_type, ref_id, started_at) VALUES ($1::uuid, 'maintenance', gen_random_uuid(), now())`, e.eva)
	if d := box(e.eva); d["other"] == nil || d["stops"] != nil {
		t.Fatalf("andere Uhr: %v", d)
	}
	e.exec(`UPDATE maintenance_tasks SET status = 'done' WHERE id = $1::uuid`, e.task)
	if w := e.serve("/complete/{type}/{id}/pause", e.h.MaintPauseInfoWeb, e.req("GET", "/complete/maintenance/"+e.task+"/pause", e.max, nil)); w.Code != 409 {
		t.Fatalf("erledigt: %d", w.Code)
	}
}
