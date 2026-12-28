//go:build integration

// Meilensteine Paket 2: Verknüpfung mit Aufgaben, Automatik in der Datenbank (Migration 355), Zeitplan
// und dessen Rechte, Sicht und Bau-Sperre.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run TestMilestoneAuto\|TestProjectPlan ./internal/web/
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

type msPlanEnv struct {
	*atEnv
	t *testing.T
	h *Handler
}

func newMsPlanEnv(t *testing.T) *msPlanEnv {
	e := newATEnv(t)
	h := &Handler{db: e.pool, rbac: e.rb, users: users.NewService(users.NewRepository(e.pool), cpSecret, 1), jwtSecret: cpSecret,
		projects: projects.NewService(projects.NewRepository(e.pool)), tmpl: loadTestTemplates(t)}
	h.construction = &constructionCache{load: h.loadConstructionSnapshot}
	return &msPlanEnv{atEnv: e, t: t, h: h}
}

func (p *msPlanEnv) userOf(uid string) *users.User {
	p.t.Helper()
	u, err := p.h.users.GetByID(p.ctx, uid)
	p.must(err)
	return u
}

func (p *msPlanEnv) do(h *Handler, uid, method, path string, form url.Values) *httptest.ResponseRecorder {
	p.t.Helper()
	router := chi.NewRouter()
	router.Get("/projects/{id}/plan", h.ProjectPlanWeb)
	router.Get("/projects/{id}/milestones/{mid}/brief", h.MilestoneBriefWeb)
	router.Post("/projects/{id}/milestones/{mid}/status", h.MilestoneStatusWeb)
	router.Post("/projects/{id}/milestones/{mid}/tasks", h.MilestoneTasksWeb)
	req := httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("HX-Request", "true")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, withUser(req, p.userOf(uid)))
	return rec
}

func (p *msPlanEnv) project(owner, name string) string {
	id := p.id(`INSERT INTO projects (name, created_by, responsible_to) VALUES ($1, $2::uuid, $2::uuid) RETURNING id::text`, name+" "+p.sfx, owner)
	p.t.Cleanup(func() {
		bg := context.Background()
		_, _ = p.pool.Exec(bg, `DELETE FROM record_history WHERE ref_id IN (SELECT id::text FROM project_milestones WHERE project_id = $1::uuid) OR ref_id = $1`, id)
		_, _ = p.pool.Exec(bg, `DELETE FROM tasks WHERE project_id = $1::uuid`, id)
		_, _ = p.pool.Exec(bg, `DELETE FROM projects WHERE id = $1::uuid`, id)
	})
	return id
}

func (p *msPlanEnv) task(project, owner, title string) string {
	return p.id(`INSERT INTO tasks (title, project_id, created_by, start_date, due_date) VALUES ($1, $2::uuid, $3::uuid, CURRENT_DATE, CURRENT_DATE + 5) RETURNING id::text`, title, project, owner)
}

func (p *msPlanEnv) milestone(project, owner, name string) string {
	return p.id(`INSERT INTO project_milestones (project_id, name, planned_date, created_by) VALUES ($1::uuid, $2, CURRENT_DATE + 20, $3::uuid) RETURNING id::text`, project, name, owner)
}

func (p *msPlanEnv) state(mid string) (status, reached string) {
	p.t.Helper()
	p.must(p.pool.QueryRow(p.ctx, `SELECT status, COALESCE(to_char(reached_date, 'YYYY-MM-DD'), '') FROM project_milestones WHERE id = $1::uuid`, mid).Scan(&status, &reached))
	return
}

func (p *msPlanEnv) want(mid, status, what string) {
	p.t.Helper()
	got, reached := p.state(mid)
	if got != status {
		p.t.Errorf("%s: Status %q statt %q", what, got, status)
	}
	if (got == msReached) != (reached != "") {
		p.t.Errorf("%s: Status %q mit Erreichtdatum %q", what, got, reached)
	}
}

const (
	sqlTaskDone    = `UPDATE tasks SET status = 'resolved', resolved_at = now() WHERE id = $1::uuid`
	sqlTaskReopen  = `UPDATE tasks SET status = 'open', resolved_at = NULL, archived_at = NULL WHERE id = $1::uuid`
	sqlTaskDiscard = `UPDATE tasks SET status = 'closed', archived_at = now() WHERE id = $1::uuid`
)

func TestMilestoneAutoFromTasks(t *testing.T) {
	p := newMsPlanEnv(t)
	role := "mp2a" + p.sfx
	editor := p.user("mped", role, false)
	resp := p.user("mpre", role, false)
	viewer := p.user("mpvi", role, false)
	for _, u := range []string{editor, resp, viewer} {
		p.grant(u, "projects.view", "", true)
	}
	p.grant(editor, "projects.edit", "", true)
	p.warm()
	pid := p.project(editor, "Auto")
	other := p.project(editor, "Auto fremd")
	mid := p.milestone(pid, editor, "Fundament")
	p.exec(`UPDATE project_milestones SET responsible_id = $2::uuid WHERE id = $1::uuid`, mid, resp)
	t1, t2 := p.task(pid, editor, "Aushub"), p.task(pid, editor, "Schalung")
	foreign := p.task(other, editor, "Fremde Aufgabe")
	base := "/projects/" + pid + "/milestones/" + mid
	links := func() int {
		var n int
		p.must(p.pool.QueryRow(p.ctx, `SELECT count(*) FROM project_milestone_tasks WHERE milestone_id = $1::uuid`, mid).Scan(&n))
		return n
	}
	link := func(uid string, auto bool, ids ...string) *httptest.ResponseRecorder {
		f := url.Values{"task_id": ids}
		if auto {
			f.Set("auto", "1")
		}
		return p.do(p.h, uid, http.MethodPost, base+"/tasks", f)
	}

	// nur Bearbeiter verknüpfen, nur Aufgaben desselben Projekts
	link(viewer, true, t1)
	link(resp, true, t1)
	if links() != 0 {
		t.Fatalf("ohne projects.edit verknüpft: %d", links())
	}
	link(editor, true, t1, foreign)
	if links() != 0 {
		t.Fatalf("fremde Aufgabe: %d Verknüpfungen", links())
	}
	if rec := link(editor, true, t1, t2); rec.Code != http.StatusOK || links() != 2 {
		t.Fatalf("verknüpfen: HTTP %d, %d Verknüpfungen", rec.Code, links())
	} else if !strings.Contains(rec.Body.String(), "automatisch erreicht") || rec.Header().Get("HX-Trigger") != "ms-changed" {
		t.Errorf("Antwort nach dem Verknüpfen: Trigger %q", rec.Header().Get("HX-Trigger"))
	}
	p.want(mid, msOpen, "nach dem Verknüpfen")

	// Automatik: Handbetrieb für „Erreicht“ gesperrt, Prognose und „In Gefahr“ gehen
	p.do(p.h, editor, http.MethodPost, base+"/status", url.Values{"act": {"reach"}})
	p.want(mid, msOpen, "Erreicht von Hand trotz Automatik")

	p.exec(sqlTaskDone, t1)
	p.want(mid, msOpen, "eine von zwei erledigt")
	p.exec(sqlTaskDone, t2)
	p.want(mid, msReached, "alle erledigt")
	if _, reached := p.state(mid); reached != msToday() {
		t.Errorf("Erreichtdatum %q statt heute", reached)
	}
	p.do(p.h, editor, http.MethodPost, base+"/status", url.Values{"act": {"reopen"}})
	p.want(mid, msReached, "Wieder öffnen von Hand trotz Automatik")
	p.do(p.h, editor, http.MethodPost, base+"/status", url.Values{"act": {"forecast"}, "forecast_date": {"2027-01-05"}})
	var fc string
	p.must(p.pool.QueryRow(p.ctx, `SELECT COALESCE(forecast_date::text, '') FROM project_milestones WHERE id = $1::uuid`, mid).Scan(&fc))
	if fc != "" {
		t.Errorf("Prognose eines erreichten Meilensteins geändert: %q", fc)
	}
	p.exec(sqlTaskReopen, t1)
	p.want(mid, msOpen, "Aufgabe wieder geöffnet")
	// archiviert allein (Tageslauf) ändert nichts
	p.exec(sqlTaskDone, t1)
	p.exec(`UPDATE tasks SET archived_at = now() WHERE id = $1::uuid`, t1)
	p.want(mid, msReached, "erledigt und archiviert")
	p.exec(sqlTaskReopen, t1)
	// verworfen zählt nicht: die übrige erledigte Aufgabe genügt
	p.exec(sqlTaskDiscard, t1)
	p.want(mid, msReached, "offene Aufgabe verworfen")

	// Historie: beide Ansichten, automatische Einträge ohne Person
	var hm, hp int
	p.must(p.pool.QueryRow(p.ctx, `SELECT count(*) FILTER (WHERE ref_type = 'milestone' AND ref_id = $1), count(*) FILTER (WHERE ref_type = 'project' AND ref_id = $2)
		FROM record_history WHERE created_by IS NULL AND message LIKE '%automatisch%'`, mid, pid).Scan(&hm, &hp))
	if hm < 3 || hp != hm {
		t.Errorf("Historie der Automatik: %d am Meilenstein, %d am Projekt", hm, hp)
	}

	// Projektwechsel der Aufgabe löst die Verknüpfung
	p.exec(sqlTaskReopen, t1)
	p.want(mid, msOpen, "verworfene zurückgeholt")
	p.exec(`UPDATE tasks SET project_id = $2::uuid WHERE id = $1::uuid`, t1, other)
	if links() != 1 {
		t.Errorf("nach Projektwechsel %d Verknüpfungen", links())
	}
	p.want(mid, msReached, "offene Aufgabe aus dem Projekt genommen")

	// Handbetrieb: Automatik aus
	link(editor, false, t2)
	p.exec(sqlTaskReopen, t2)
	p.want(mid, msReached, "ohne Automatik bleibt der Status")
	p.do(p.h, editor, http.MethodPost, base+"/status", url.Values{"act": {"reopen"}})
	p.want(mid, msOpen, "ohne Automatik von Hand wieder geöffnet")
	p.exec(sqlTaskDone, t2)
	p.want(mid, msOpen, "ohne Automatik kein Erreichen")
	// Automatik einschalten bei schon erledigten Aufgaben
	link(editor, true, t2)
	p.want(mid, msReached, "Automatik bei erledigten Aufgaben eingeschaltet")
	// Entfällt bleibt; Wiederaufnehmen bewertet neu
	p.do(p.h, editor, http.MethodPost, base+"/status", url.Values{"act": {"drop"}})
	p.exec(sqlTaskReopen, t2)
	p.exec(sqlTaskDone, t2)
	p.want(mid, msDropped, "entfallener Meilenstein")
	p.do(p.h, editor, http.MethodPost, base+"/status", url.Values{"act": {"restore"}})
	p.want(mid, msReached, "wieder aufgenommen")
	// alle gelöst: Handbetrieb
	link(editor, true)
	if links() != 0 {
		t.Errorf("nach dem Abwählen %d Verknüpfungen", links())
	}
	p.do(p.h, editor, http.MethodPost, base+"/status", url.Values{"act": {"reopen"}})
	p.want(mid, msOpen, "ohne verknüpfte Aufgabe von Hand")
}

// Der Haken „automatisch“ ist nur bei aktiver Automatik oder bei offenem Meilenstein ohne jede
// Verknüpfung vorgesetzt.
func TestMilestoneAutoSuggestion(t *testing.T) {
	p := newMsPlanEnv(t)
	u := p.user("mpsu", "mp2s"+p.sfx, false)
	p.grant(u, "projects.view", "", true)
	p.grant(u, "projects.edit", "", true)
	p.warm()
	pid := p.project(u, "Vorschlag")
	mid := p.milestone(pid, u, "Übergabe")
	t1 := p.task(pid, u, "A")
	checked := func() bool {
		body := p.do(p.h, u, http.MethodGet, "/projects/"+pid+"/milestones/"+mid+"/brief", nil).Body.String()
		if !strings.Contains(body, `name="auto" value="1"`) {
			t.Fatalf("Haken fehlt:\n%s", body)
		}
		return strings.Contains(body, `name="auto" value="1" checked`)
	}
	if !checked() {
		t.Error("offen ohne Verknüpfung: nicht vorgeschlagen")
	}
	p.exec(`UPDATE project_milestones SET status = 'reached', reached_date = CURRENT_DATE - 3 WHERE id = $1::uuid`, mid)
	if checked() {
		t.Error("von Hand erreicht: trotzdem vorgehakt")
	}
	p.exec(`UPDATE project_milestones SET status = 'open', reached_date = NULL WHERE id = $1::uuid`, mid)
	p.exec(`INSERT INTO project_milestone_tasks (milestone_id, task_id) VALUES ($1::uuid, $2::uuid)`, mid, t1)
	if checked() {
		t.Error("Handbetrieb mit Verknüpfung: trotzdem vorgehakt")
	}
	// verworfene (nicht angezeigte) Verknüpfung zählt auch
	p.exec(sqlTaskDiscard, t1)
	p.task(pid, u, "B")
	if checked() {
		t.Error("verborgene Verknüpfung: trotzdem vorgehakt")
	}
	p.exec(`UPDATE project_milestones SET auto_from_tasks = true WHERE id = $1::uuid`, mid)
	if !checked() {
		t.Error("Automatik aktiv: Haken fehlt")
	}
}

// Ziehen und gleichzeitiges „erreicht“: die Prognose überschreibt Status und Datum nicht.
func TestMilestoneForecastKeepsReached(t *testing.T) {
	p := newMsPlanEnv(t)
	u := p.user("mpfo", "mp2f"+p.sfx, false)
	p.grant(u, "projects.view", "", true)
	p.grant(u, "projects.edit", "", true)
	p.warm()
	pid := p.project(u, "Wettlauf")
	mid := p.milestone(pid, u, "Richtfest")
	tx, err := p.pool.Begin(p.ctx)
	p.must(err)
	defer tx.Rollback(p.ctx)
	_, err = tx.Exec(p.ctx, `UPDATE project_milestones SET status = 'reached', reached_date = CURRENT_DATE WHERE id = $1::uuid`, mid)
	p.must(err)
	done := make(chan string, 1)
	go func() { // liest noch „offen“ und wartet dann auf die Zeile
		done <- p.do(p.h, u, http.MethodPost, "/projects/"+pid+"/milestones/"+mid+"/status",
			url.Values{"act": {"forecast"}, "forecast_date": {"2027-03-01"}, "view": {"plan"}}).Body.String()
	}()
	time.Sleep(500 * time.Millisecond)
	p.must(tx.Commit(p.ctx))
	body := <-done
	p.want(mid, msReached, "Prognose nach gleichzeitigem Erreichen")
	var fc string
	p.must(p.pool.QueryRow(p.ctx, `SELECT COALESCE(forecast_date::text, '') FROM project_milestones WHERE id = $1::uuid`, mid).Scan(&fc))
	if fc != "" || !strings.Contains(body, "nur bei einem offenen Meilenstein") {
		t.Errorf("Prognose %q, Antwort ohne Ablehnung: %v", fc, !strings.Contains(body, "nur bei einem offenen Meilenstein"))
	}
}

// „In Gefahr“ und „Nicht mehr in Gefahr“ überschreiben ein gleichzeitiges „erreicht“ nicht.
func TestMilestoneForecastRiskOpenKeepReached(t *testing.T) {
	p := newMsPlanEnv(t)
	u := p.user("mprk", "mp2k"+p.sfx, false)
	p.grant(u, "projects.view", "", true)
	p.grant(u, "projects.edit", "", true)
	p.warm()
	pid := p.project(u, "Wettlauf Status")
	for _, act := range []string{"risk", "open"} {
		mid := p.milestone(pid, u, "Abnahme "+act)
		base := "/projects/" + pid + "/milestones/" + mid + "/status"
		p.do(p.h, u, http.MethodPost, base, url.Values{"act": {act}})
		if st, _ := p.state(mid); st != map[string]string{"risk": msAtRisk, "open": msOpen}[act] {
			t.Errorf("%s bei offenem Meilenstein: Status %q", act, st)
		}
		tx, err := p.pool.Begin(p.ctx)
		p.must(err)
		defer tx.Rollback(p.ctx)
		_, err = tx.Exec(p.ctx, `UPDATE project_milestones SET status = 'reached', reached_date = CURRENT_DATE WHERE id = $1::uuid`, mid)
		p.must(err)
		done := make(chan string, 1)
		go func() {
			done <- p.do(p.h, u, http.MethodPost, base, url.Values{"act": {act}}).Body.String()
		}()
		time.Sleep(500 * time.Millisecond)
		p.must(tx.Commit(p.ctx))
		if body := <-done; !strings.Contains(body, "nur bei einem offenen Meilenstein") {
			t.Errorf("%s: keine Ablehnung", act)
		}
		p.want(mid, msReached, act+" nach gleichzeitigem Erreichen")
	}
}

// Zwei Aufgaben werden gleichzeitig erledigt: die zweite Transaktion wartet auf den Meilenstein und
// sieht danach die erste.
func TestMilestoneAutoConcurrent(t *testing.T) {
	p := newMsPlanEnv(t)
	u := p.user("mpco", "mp2c"+p.sfx, false)
	pid := p.project(u, "Gleichzeitig")
	mid := p.milestone(pid, u, "Abnahme")
	t1, t2 := p.task(pid, u, "A"), p.task(pid, u, "B")
	p.exec(`UPDATE project_milestones SET auto_from_tasks = true WHERE id = $1::uuid`, mid)
	p.exec(`INSERT INTO project_milestone_tasks (milestone_id, task_id) VALUES ($1::uuid, $2::uuid), ($1::uuid, $3::uuid)`, mid, t1, t2)
	tx1, err := p.pool.Begin(p.ctx)
	p.must(err)
	defer tx1.Rollback(p.ctx)
	_, err = tx1.Exec(p.ctx, sqlTaskDone, t1)
	p.must(err)
	done := make(chan error, 1)
	go func() {
		_, err := p.pool.Exec(p.ctx, sqlTaskDone, t2)
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("zweite Aufgabe wartete nicht auf den Meilenstein (%v)", err)
	case <-time.After(300 * time.Millisecond):
	}
	p.must(tx1.Commit(p.ctx))
	p.must(<-done)
	p.want(mid, msReached, "gleichzeitig erledigt")
}

func TestProjectPlanRightsAndConstruction(t *testing.T) {
	p := newMsPlanEnv(t)
	role := "mp2p" + p.sfx
	editor := p.user("mpe2", role, false)
	resp := p.user("mpr2", role, false)
	viewer := p.user("mpv2", role, false)
	outsider := p.user("mpo2", role, false)
	member := p.user("mpm2", role, false)
	admin := p.user("mpa2", "admin", false)
	for _, u := range []string{editor, resp, viewer, member} {
		p.grant(u, "projects.view", "", true)
	}
	p.grant(editor, "projects.edit", "", true)
	p.grant(member, "projects.edit", "", true)
	p.warm()
	anlage := p.infra("MP Bau ", "", "")
	pid := p.project(admin, "Plan")
	p.exec(`INSERT INTO project_members (project_id, user_id) VALUES ($1::uuid, $2::uuid)`, pid, member)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = p.pool.Exec(bg, `UPDATE infrastructure SET construction_project_id = NULL, construction_since = NULL WHERE id = $1::uuid`, anlage)
		_, _ = p.pool.Exec(bg, `DELETE FROM project_members WHERE project_id = $1::uuid`, pid)
	})
	p.task(pid, admin, "Offene Aufgabe")
	secret := p.task(pid, admin, "Geheime Aufgabe")
	p.exec(`UPDATE tasks SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, secret, anlage)
	p.exec(`UPDATE infrastructure SET construction_project_id = $1::uuid, construction_since = NOW() WHERE id = $2::uuid`, pid, anlage)
	p.id(`INSERT INTO tasks (title, project_id, created_by) VALUES ('Ohne Termin', $1::uuid, $2::uuid) RETURNING id::text`, pid, admin)
	mid := p.milestone(pid, admin, "Richtfest")
	p.exec(`UPDATE project_milestones SET responsible_id = $2::uuid, forecast_date = CURRENT_DATE + 30 WHERE id = $1::uuid`, mid, resp)
	plan := "/projects/" + pid + "/plan"
	drag := `data-msp-url="/projects/` + pid + `/milestones/` + mid + `/status"`

	if rec := p.do(p.h, outsider, http.MethodGet, plan, nil); rec.Code != http.StatusForbidden {
		t.Errorf("ohne Sicht: HTTP %d", rec.Code)
	}
	for uid, may := range map[string]bool{editor: true, resp: true, viewer: false} {
		body := p.do(p.h, uid, http.MethodGet, plan, nil).Body.String()
		if !strings.Contains(body, "Richtfest") || !strings.Contains(body, "Offene Aufgabe") || !strings.Contains(body, "Ohne Termin") || !strings.Contains(body, "msp-planned") {
			t.Fatalf("Zeitplan unvollständig:\n%s", body)
		}
		if strings.Contains(body, drag) != may {
			t.Errorf("Raute ziehbar=%v erwartet", may)
		}
		if strings.Contains(body, "Geheime Aufgabe") {
			t.Error("Aufgabe an der Anlage im Bau für Nicht-Mitglied sichtbar")
		}
	}
	if body := p.do(p.h, member, http.MethodGet, plan, nil).Body.String(); !strings.Contains(body, "Geheime Aufgabe") {
		t.Error("Mitglied sieht die Aufgabe im Bau nicht")
	}

	// Ziehen: Prognose ändern, Antwort ist der Zeitplan
	// (Arbeitstag – an einem freien Tag fragt der Server erst nach, das prüft duedate_kinds_integration_test.go)
	target := dueWorkday(t, p.pool, time.Now().In(workLocation).AddDate(0, 0, 40)).Format(msDateLayout)
	form := url.Values{"act": {"forecast"}, "forecast_date": {target}, "view": {"plan"}}
	forecast := func() string {
		var s string
		p.must(p.pool.QueryRow(p.ctx, `SELECT forecast_date::text FROM project_milestones WHERE id = $1::uuid`, mid).Scan(&s))
		return s
	}
	before := forecast()
	if rec := p.do(p.h, viewer, http.MethodPost, "/projects/"+pid+"/milestones/"+mid+"/status", form); forecast() != before || !strings.Contains(rec.Body.String(), "Keine Berechtigung") || rec.Header().Get("HX-Trigger") != "" {
		t.Errorf("Betrachter: %q, Trigger %q", forecast(), rec.Header().Get("HX-Trigger"))
	}
	rec := p.do(p.h, resp, http.MethodPost, "/projects/"+pid+"/milestones/"+mid+"/status", form)
	if forecast() != target || rec.Header().Get("HX-Trigger") != "ms-plan-changed" || !strings.Contains(rec.Body.String(), `id="ms-plan"`) {
		t.Errorf("Verantwortliche: %q statt %q, Trigger %q", forecast(), target, rec.Header().Get("HX-Trigger"))
	}
	var hist int
	p.must(p.pool.QueryRow(p.ctx, `SELECT count(*) FROM record_history WHERE ref_type = 'milestone' AND ref_id = $1 AND field_name = 'forecast'`, mid).Scan(&hist))
	if hist != 1 {
		t.Errorf("Historie der Prognose: %d Einträge", hist)
	}

	// Verknüpfen im Bau: Nicht-Mitglied sieht die verborgene Aufgabe nicht, kann sie weder verknüpfen noch lösen
	base := "/projects/" + pid + "/milestones/" + mid
	p.do(p.h, editor, http.MethodPost, base+"/tasks", url.Values{"task_id": {secret}})
	links := func() int {
		var n int
		p.must(p.pool.QueryRow(p.ctx, `SELECT count(*) FROM project_milestone_tasks WHERE milestone_id = $1::uuid`, mid).Scan(&n))
		return n
	}
	if links() != 0 {
		t.Fatal("verborgene Aufgabe verknüpft")
	}
	p.do(p.h, member, http.MethodPost, base+"/tasks", url.Values{"task_id": {secret}, "auto": {"1"}})
	p.do(p.h, editor, http.MethodPost, base+"/tasks", url.Values{"auto": {"1"}})
	if links() != 1 {
		t.Errorf("verborgene Verknüpfung gelöst: %d", links())
	}
	if body := p.do(p.h, editor, http.MethodGet, base+"/brief", nil).Body.String(); strings.Contains(body, "Geheime Aufgabe") || !strings.Contains(body, "Offene Aufgabe") {
		t.Error("Kurzansicht: Sicht auf die Aufgaben falsch")
	}
	// verborgene Aufgabe zählt für die Automatik: Erreicht von Hand bleibt gesperrt
	p.do(p.h, editor, http.MethodPost, base+"/status", url.Values{"act": {"reach"}})
	p.want(mid, msOpen, "Automatik mit verborgener Aufgabe")

	// Spiegel: Raute nicht ziehbar, nichts wird geschrieben
	mirror := newMsPlanEnv(t).h
	mirror.mirror = MirrorInfo{On: true}
	if body := p.do(mirror, editor, http.MethodGet, plan, nil).Body.String(); strings.Contains(body, drag) {
		t.Error("am Spiegel ziehbar")
	}
	p.do(mirror, editor, http.MethodPost, base+"/tasks", url.Values{})
	if links() != 1 {
		t.Error("am Spiegel Verknüpfung geändert")
	}
}
