//go:build integration

// Zuständige Paket 2 (Wartung, Rüstzeit, Projekt, IT-Gerät) in der Oberfläche: Speichern, Rechte,
// Beteiligung und Sicht, „meine“, Hinweise, Annehmen, Terminal und Projektmodus.
package web

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/golang-jwt/jwt/v5"

	"pdh/internal/core/assignees"
	"pdh/internal/modules/it"
	"pdh/internal/modules/maintenance"
)

type asgMore struct {
	*asgEnv
	dep, plant                           string
	task, plan, setup, project, itDevice string
}

func newAsgMore(t *testing.T) *asgMore {
	e := &asgMore{asgEnv: newAsgEnv(t)}
	e.h.maint = maintenance.NewService(maintenance.NewRepository(e.pool))
	e.h.it = it.NewService(it.NewRepository(e.pool))
	e.dep = e.dept("AsgM ")
	e.plant = e.infra("AsgMAnl ", e.dep, "")
	name := "Zuständige " + e.sfx
	e.plan = e.id(`INSERT INTO maintenance_plans (name, type, infrastructure_id, next_due_at, created_by) VALUES ($1, 'preventive', $2::uuid, NOW() + INTERVAL '30 days', $3::uuid) RETURNING id::text`, name, e.plant, e.other)
	e.task = e.id(`INSERT INTO maintenance_tasks (title, infrastructure_id, due_date, created_by) VALUES ($1, $2::uuid, NOW(), $3::uuid) RETURNING id::text`, name, e.plant, e.other)
	reason := e.id(`SELECT id::text FROM setup_reasons ORDER BY name LIMIT 1`)
	e.setup = e.id(`INSERT INTO setup_times (infrastructure_id, reason_id, origin, status, max_minutes, grace_minutes, created_by, started_at)
		VALUES ($1::uuid, $2::uuid, 'manual', 'running', 60, 10, $3::uuid, NOW()) RETURNING id::text`, e.plant, reason, e.other)
	e.project = e.id(`INSERT INTO projects (name, infrastructure_id, created_by) VALUES ($1, $2::uuid, $3::uuid) RETURNING id::text`, name, e.plant, e.other)
	e.itDevice = e.id(`INSERT INTO it_assets (name, type, infrastructure_id, created_by) VALUES ($1, 'other', $2::uuid, $3::uuid) RETURNING id::text`, name, e.plant, e.other)
	t.Cleanup(func() {
		bg := context.Background()
		for table, id := range map[string]string{"maintenance_tasks": e.task, "maintenance_plans": e.plan, "setup_times": e.setup, "projects": e.project, "it_assets": e.itDevice} {
			if _, err := e.pool.Exec(bg, `DELETE FROM `+table+` WHERE id = $1::uuid`, id); err != nil {
				t.Errorf("aufräumen %s: %v", table, err)
			}
		}
	})
	r := chi.NewRouter()
	r.Post("/records/{refType}/{id}/people", e.h.RecordPeopleWeb)
	r.Post("/setup/{id}/people-web", e.h.SetupPeopleWeb)
	r.Post("/it/{id}/edit-web", e.h.ITEditWeb)
	// Hinweise wie in NewHandler angemeldet
	assignees.SetRemovedHook(e.h.notifyUnassigned)
	assignees.SetAddedHook(e.h.notifyAssigned)
	t.Cleanup(func() {
		none := func(context.Context, string, string, []string, string) {}
		assignees.SetRemovedHook(none)
		assignees.SetAddedHook(none)
	})
	e.srv = e.h.PermissionGateMiddleware(r)
	return e
}

func (e *asgMore) refs() map[string]string {
	return map[string]string{assignees.Maintenance: e.task, assignees.MaintPlan: e.plan, assignees.Setup: e.setup,
		assignees.Project: e.project, assignees.ITAsset: e.itDevice}
}

func (e *asgMore) post(uid, path string, form url.Values) *httptest.ResponseRecorder {
	e.t.Helper()
	u, err := e.h.users.GetByID(e.ctx, uid)
	e.must(err)
	r := httptest.NewRequest("POST", path, strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.AddCookie(&http.Cookie{Name: "pdh_token", Value: matSign(e.t, matSecret, jwt.MapClaims{"sub": uid})})
	w := httptest.NewRecorder()
	e.srv.ServeHTTP(w, withUser(r, u))
	return w
}

func (e *asgMore) who(ref, id string) string {
	e.t.Helper()
	ids, err := assignees.List(e.ctx, e.pool, ref, id)
	e.must(err)
	return strings.Join(ids, ",")
}

func (e *asgMore) set(ref, id string, ids ...string) {
	e.t.Helper()
	_, err := assignees.Save(e.ctx, e.pool, ref, id, ids, e.other)
	e.must(err)
}

func (e *asgMore) chat(uid string) string {
	return e.id(`SELECT COALESCE(string_agg(m.body, ' | '), '') FROM chat_messages m
		JOIN chat_members p ON p.conversation_id = m.conversation_id AND p.user_id = $1::uuid`, uid)
}

func TestAssigneesMoreInvolvedAndSight(t *testing.T) {
	e := newAsgMore(t)
	own := e.dept("AsgMO ")
	for ref, id := range e.refs() {
		e.set(ref, id, e.anna, e.bert)
		scope := func(uid string) bool {
			return e.h.recordInScope(e.ctx, &deptScope{UserID: uid, Departments: []string{own}}, ref, id)
		}
		for _, uid := range []string{e.anna, e.bert} {
			if !e.h.recordInvolved(e.ctx, uid, ref, id) {
				t.Errorf("%s: Zuständige nicht beteiligt", ref)
			}
			if !scope(uid) {
				t.Errorf("%s: Zuständige der fremden Abteilung sehen den Datensatz nicht", ref)
			}
		}
		if e.h.recordInvolved(e.ctx, e.clara, ref, id) || scope(e.clara) {
			t.Errorf("%s: Unbeteiligte beteiligt oder sichtbar", ref)
		}
	}
	// Mitglied des Projekts ist nicht zuständig: Sicht ja, Rechte nein
	e.exec(`INSERT INTO project_members (project_id, user_id) VALUES ($1::uuid, $2::uuid)`, e.project, e.clara)
	if e.h.recordInvolved(e.ctx, e.clara, "project", e.project) {
		t.Error("Mitglied gilt als zuständig")
	}
	list, err := e.h.projectPeople(e.ctx, e.project)
	e.must(err)
	src := map[string]string{}
	for _, p := range list {
		src[p.UserID] = p.Source
	}
	if src[e.bert] != projectSourceAssigned || src[e.clara] != projectSourceMember {
		t.Errorf("Personen des Projekts: %v", src)
	}
}

func TestAssigneesMoreMine(t *testing.T) {
	e := newAsgMore(t)
	for ref, id := range e.refs() {
		e.set(ref, id, e.anna, e.bert)
	}
	rows, err := e.h.myOpenWork(e.ctx, e.bert, []string{"maintenance", setupRef}, 50)
	e.must(err)
	got := map[string]bool{}
	for _, r := range rows {
		got[r.ID] = true
	}
	if !got[e.task] || !got[e.setup] {
		t.Errorf("App „meine“ ohne Wartung oder Rüstzeit: %v", got)
	}
	for kind, id := range map[string]string{"maintenance": e.task, "setup": e.setup} {
		var who string
		var mine bool
		rs, err := e.pool.Query(e.ctx, e.h.workBaseSQL(workKinds[kind])+` WHERE r.id = $2::uuid`, e.bert, id)
		e.must(err)
		for rs.Next() {
			v, err := rs.Values()
			e.must(err)
			who, _ = v[8].(string)
			mine, _ = v[9].(bool)
		}
		rs.Close()
		e.must(rs.Err())
		if !mine || !strings.HasSuffix(who, " +1") {
			t.Errorf("Board %s: meine %v, Anzeige %q", kind, mine, who)
		}
		if kind != "setup" && !e.h.workMoveMine(e.ctx, workKinds[kind], id, e.bert) {
			t.Errorf("%s: Verschieben kennt die weitere Person nicht", kind)
		}
		peek, err := e.h.workPeekRow(httptest.NewRequest("GET", "/", nil), workKinds[kind], id)
		e.must(err)
		if !strings.HasSuffix(peek.Who, " +1") {
			t.Errorf("Vorschau %s: %q", kind, peek.Who)
		}
	}
	// Wiedervorlage und Hinweise an alle
	to, err := e.h.waitRecipients(e.ctx, "maintenance", e.task)
	e.must(err)
	if len(to) != 2 {
		t.Errorf("Wiedervorlage: %v", to)
	}
	if to := e.h.planTaskRecipients(e.ctx, e.task, e.anna); len(to) != 1 || to[0] != e.bert {
		t.Errorf("Hinweis neuer Auftrag: %v", to)
	}
	e.exec(`UPDATE users SET change_notifications = true WHERE id = $1::uuid`, e.bert)
	for _, m := range []string{"maintenance_task", "project"} {
		if to := e.h.changeRecipients(e.ctx, m, e.refs()[m]); !strings.Contains(strings.Join(to, ","), e.bert) {
			t.Errorf("Änderungshinweis %s: %v", m, to)
		}
	}
}

func TestAssigneesMoreSaveMaintenanceAndProject(t *testing.T) {
	e := newAsgMore(t)
	for _, c := range []struct{ ref, id, table, perm string }{
		{assignees.Maintenance, e.task, "maintenance_tasks", "maintenance.edit"}, {assignees.Project, e.project, "projects", "projects.edit"}} {
		path := "/records/" + c.ref + "/" + c.id + "/people"
		if w := e.post(e.clara, path, people(e.anna)); w.Code != http.StatusForbidden || e.who(c.ref, c.id) != "" {
			t.Fatalf("%s ohne Recht: %d %s", c.ref, w.Code, w.Body)
		}
		e.grant(e.clara, c.perm, e.dep, true)
		e.warm()
		if w := e.post(e.clara, path, people(e.anna, e.bert)); w.Code != http.StatusOK || e.who(c.ref, c.id) != e.anna+","+e.bert {
			t.Fatalf("%s speichern: %d %s %q", c.ref, w.Code, w.Body, e.who(c.ref, c.id))
		}
		// das klassische Formular ändert nur die Hauptperson
		if w := e.post(e.clara, path, url.Values{"assigned_to": {e.resp}}); w.Code != http.StatusOK || e.who(c.ref, c.id) != e.resp+","+e.bert {
			t.Fatalf("%s Einzelfeld: %d %q", c.ref, w.Code, e.who(c.ref, c.id))
		}
		if got := e.id(`SELECT assigned_to::text FROM `+c.table+` WHERE id = $1::uuid`, c.id); got != e.resp {
			t.Errorf("%s Spalte %q", c.ref, got)
		}
		// nur „Verantwortlich“ (Assistent „Neu anlegen“): Zuständige bleiben
		if w := e.post(e.clara, path, url.Values{"responsible_to": {e.resp}}); w.Code != http.StatusOK || e.who(c.ref, c.id) != e.resp+","+e.bert {
			t.Errorf("%s nur Verantwortlich: %d %q", c.ref, w.Code, e.who(c.ref, c.id))
		}
		if w := e.post(e.clara, path, people(e.resp)); w.Code != http.StatusOK || !strings.Contains(e.chat(e.bert), "nicht mehr zuständig") {
			t.Errorf("%s herausnehmen: %d %q", c.ref, w.Code, e.chat(e.bert))
		}
	}
	if got := e.id(`SELECT staff_manual::text FROM maintenance_tasks WHERE id = $1::uuid`, e.task); got != "true" {
		t.Error("von Hand besetzter Auftrag folgt weiter dem Plan")
	}
}

func TestAssigneesMoreSetup(t *testing.T) {
	e := newAsgMore(t)
	path := "/setup/" + e.setup + "/people-web"
	e.set(assignees.Setup, e.setup, e.anna)
	// beteiligt genügt nicht: Rüstzeiten ändert nur setup.edit
	if w := e.post(e.anna, path, people(e.anna, e.bert)); w.Code != http.StatusForbidden {
		t.Fatalf("beteiligt ohne Recht: %d", w.Code)
	}
	e.grant(e.clara, permSetupEdit, e.dep, true)
	e.warm()
	if w := e.post(e.clara, path, url.Values{}); w.Code != http.StatusBadRequest || e.who(assignees.Setup, e.setup) != e.anna {
		t.Fatalf("leeres Formular: %d", w.Code)
	}
	if w := e.post(e.clara, path, people(e.bert, e.anna)); w.Code != http.StatusOK || e.who(assignees.Setup, e.setup) != e.bert+","+e.anna {
		t.Fatalf("speichern: %d %s", w.Code, w.Body)
	}
	if got := e.chat(e.bert); !strings.Contains(got, "Du bist jetzt zuständig: Rüstzeit") {
		t.Errorf("Hinweis: %q", got)
	}
	// der Sammelweg nimmt keine Rüstzeiten an
	if w := e.post(e.clara, "/records/setup/"+e.setup+"/people", people(e.resp)); w.Code == http.StatusOK || e.who(assignees.Setup, e.setup) != e.bert+","+e.anna {
		t.Errorf("Sammelweg: %d", w.Code)
	}
	// archiviert: gesperrt
	e.exec(`UPDATE setup_times SET status = 'done', ended_at = NOW(), archived_at = NOW() WHERE id = $1::uuid`, e.setup)
	if w := e.post(e.clara, path, people(e.resp)); w.Code == http.StatusOK || e.who(assignees.Setup, e.setup) != e.bert+","+e.anna {
		t.Errorf("archiviert: %d", w.Code)
	}
}

func TestAssigneesMoreIT(t *testing.T) {
	e := newAsgMore(t)
	path := "/it/" + e.itDevice + "/edit-web"
	form := func(extra url.Values) url.Values {
		f := url.Values{"name": {"Zuständige " + e.sfx}, "type": {"other"}, "infrastructure_id": {e.plant}}
		for k, v := range extra {
			f[k] = v
		}
		return f
	}
	if w := e.post(e.clara, path, form(people(e.anna))); w.Code != http.StatusForbidden {
		t.Fatalf("ohne Recht: %d", w.Code)
	}
	e.grant(e.clara, "it.edit", e.dep, true)
	e.warm()
	if w := e.post(e.clara, path, form(people(e.anna, e.bert))); w.Code != http.StatusFound || e.who(assignees.ITAsset, e.itDevice) != e.anna+","+e.bert {
		t.Fatalf("speichern: %d %s", w.Code, w.Body)
	}
	if got := e.chat(e.bert); !strings.Contains(got, "Du bist jetzt zuständig: IT-Gerät") {
		t.Errorf("Hinweis: %q", got)
	}
	if w := e.post(e.clara, path, form(url.Values{"assigned_to": {e.resp}})); w.Code != http.StatusFound || e.who(assignees.ITAsset, e.itDevice) != e.resp+","+e.bert {
		t.Errorf("klassisches Formular: %d %q", w.Code, e.who(assignees.ITAsset, e.itDevice))
	}
	if w := e.post(e.clara, path, form(people("00000000-0000-7000-8000-000000000001"))); w.Code != http.StatusBadRequest {
		t.Errorf("unbekannte Person: %d %s", w.Code, w.Body)
	}
}

func TestAssigneesMoreAcceptMaintenance(t *testing.T) {
	e := newAsgMore(t)
	e.set(assignees.Maintenance, e.task, e.anna, e.clara)
	r := httptest.NewRequest("POST", "/", nil)
	e.must(e.h.applyGlobalBoardAction(r, GlobalBoardActionInput{Action: "accept", Type: "maintenance", ID: e.task, AssignedTo: e.bert}, e.bert, nil))
	if got := e.who(assignees.Maintenance, e.task); got != e.bert+","+e.anna+","+e.clara {
		t.Fatalf("Liste %q", got)
	}
	if got := e.chat(e.anna); !strings.Contains(got, "hauptzuständig ist jetzt") {
		t.Errorf("Hinweis: %q", got)
	}
}

// Terminal: der Start macht die erste gewählte Person hauptzuständig, verliert niemanden und
// scheitert nicht an der Höchstzahl.
func TestAssigneesMoreTerminalStart(t *testing.T) {
	e := newAsgMore(t)
	e.set(assignees.Maintenance, e.task, e.anna)
	start := func(ids ...string) assignees.Change {
		tx, err := e.pool.Begin(e.ctx)
		e.must(err)
		defer tx.Rollback(e.ctx)
		ch, err := maintStartPeople(e.ctx, tx, e.task, ids, e.bert)
		e.must(err)
		e.must(tx.Commit(e.ctx))
		return ch
	}
	ch := start(e.bert, e.clara)
	if got := e.who(assignees.Maintenance, e.task); got != e.bert+","+e.anna+","+e.clara || len(ch.Added) != 2 {
		t.Fatalf("Liste %q, %+v", got, ch)
	}
	ids := []string{e.bert, e.anna}
	for i := 0; i < 8; i++ {
		ids = append(ids, e.user(fmt.Sprintf("asgv%d", i), "viewer", false))
	}
	e.set(assignees.Maintenance, e.task, ids...)
	start(e.clara, e.resp)
	got := strings.Split(e.who(assignees.Maintenance, e.task), ",")
	if len(got) != assignees.Max || got[0] != e.clara {
		t.Errorf("volle Liste: %v", got)
	}
	e.set(assignees.Maintenance, e.task) // die Zusatzpersonen räumt e.user auf
}

// Projektmodus: Zuweisen an einer Anlage im Bau verlangt die Mitgliedschaft – auch über die Liste
// der Rüstzeit und über die JSON-Form [{"id":…}].
func TestAssigneesMoreConstruction(t *testing.T) {
	e := newAsgMore(t)
	e.exec(`UPDATE infrastructure SET construction_project_id = $1::uuid, construction_since = NOW() WHERE id = $2::uuid`, e.project, e.plant)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `UPDATE infrastructure SET construction_project_id = NULL, construction_since = NULL WHERE id = $1::uuid`, e.plant)
	})
	e.set(assignees.Project, e.project, e.resp, e.anna)
	e.grant(e.resp, permSetupEdit, "", true)
	e.warm()
	e.srv = e.h.constructionAssignNext(e.srv)
	path := "/setup/" + e.setup + "/people-web"
	if w := e.post(e.resp, path, people(e.bert)); w.Code != http.StatusConflict || e.who(assignees.Setup, e.setup) != "" {
		t.Fatalf("Nichtmitglied: %d %s", w.Code, w.Body)
	}
	// weitere Zuständige des Projekts gehören zu seinen Personen
	if w := e.post(e.resp, path, people(e.anna)); w.Code != http.StatusOK {
		t.Fatalf("Zuständige des Projekts: %d %s", w.Code, w.Body)
	}
	r := httptest.NewRequest("POST", "/api/v1/maintenance/tasks/", strings.NewReader(`{"assignees":[{"id":"`+e.bert+`","name":"x"},"`+e.anna+`"]}`))
	r.Header.Set("Content-Type", "application/json")
	in, ok := constructionRequestValues(r, constructionAssignFields, "")
	if !ok || len(in.ids) != 2 {
		t.Errorf("Personen aus JSON: %v %v", ok, in.ids)
	}
}

// Broker und Gruppenwahl besetzen einen Wartungsauftrag von Hand: der Plan überschreibt ihn danach nicht.
func TestAssigneesMoreStaffManual(t *testing.T) {
	e := newAsgMore(t)
	admin := e.user("asgadm", "admin", false)
	group := e.id(`INSERT INTO user_groups (name) VALUES ('AsgM '||$1::text) RETURNING id::text`, e.sfx)
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM user_groups WHERE id = $1::uuid`, group) })
	manual := func() string {
		return e.id(`SELECT staff_manual::text FROM maintenance_tasks WHERE id = $1::uuid`, e.task)
	}
	reset := func() {
		e.exec(`UPDATE maintenance_tasks SET staff_manual = false, assigned_to = NULL, assigned_group_id = NULL WHERE id = $1::uuid`, e.task)
	}
	r := chi.NewRouter()
	r.Post("/records/{refType}/{id}/people", e.h.RecordPeopleWeb)
	r.Put("/records/{refType}/{id}/group", e.h.RecordGroupWeb)
	r.Post("/assignments/{ref}/{id}", e.h.AssignmentBoardAssign)
	e.srv = r
	for _, target := range []string{"u:" + e.bert, "g:" + group} {
		reset()
		if w := e.post(admin, "/assignments/maintenance_task/"+e.task, url.Values{"target": {target}}); !strings.Contains(w.Body.String(), "Zugewiesen an") || manual() != "true" {
			t.Errorf("Broker %s: %d %s, von Hand %s", target[:1], w.Code, w.Body, manual())
		}
	}
	reset()
	if w := e.post(admin, "/records/maintenance_task/"+e.task+"/people", url.Values{"assigned_group_id": {group}}); w.Code != http.StatusOK || manual() != "true" {
		t.Errorf("Personen und Gruppe: %d, von Hand %s", w.Code, manual())
	}
	reset()
	if w := e.post(admin, "/records/maintenance_task/"+e.task+"/people", url.Values{"assigned_group_id": {""}, "responsible_to": {e.resp}}); w.Code != http.StatusOK || manual() != "false" {
		t.Errorf("Besetzung unverändert: %d, von Hand %s", w.Code, manual())
	}
	// Person und Kennzeichen in einem Schritt: dazwischen könnte sonst eine Planänderung greifen
	name := "zz_asg_" + strings.ReplaceAll(e.task, "-", "")
	e.exec(`CREATE FUNCTION ` + name + `() RETURNS trigger LANGUAGE plpgsql AS $f$ BEGIN RAISE EXCEPTION 'Person ohne Kennzeichen'; END $f$`)
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DROP FUNCTION IF EXISTS `+name+`() CASCADE`) })
	e.exec(`CREATE TRIGGER ` + name + ` BEFORE UPDATE ON maintenance_tasks FOR EACH ROW
		WHEN (NEW.id = '` + e.task + `' AND NEW.assigned_to IS NOT NULL AND NOT NEW.staff_manual) EXECUTE FUNCTION ` + name + `()`)
	if w := e.post(admin, "/records/maintenance_task/"+e.task+"/people", url.Values{"assigned_to": {e.bert}}); w.Code != http.StatusOK || manual() != "true" || e.who(assignees.Maintenance, e.task) != e.bert {
		t.Errorf("Einzelfeld: %d %s", w.Code, w.Body)
	}
}

// Neues IT-Gerät: alle gesetzten Personen erfahren es, wer selbst anlegt nicht.
func TestAssigneesMoreITCreateNotifies(t *testing.T) {
	e := newAsgMore(t)
	for _, in := range []*it.CreateAssetInput{
		{Assignees: assignees.IDs{e.anna, e.bert, e.clara}},
		{AssignedTo: &e.resp},
		{AssignedTo: &e.clara},
	} {
		in.Name, in.Type, in.InfrastructureID = "Zuständige "+e.sfx, "other", &e.plant
		a, err := e.h.it.Create(e.ctx, in, e.clara)
		e.must(err)
		t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM it_assets WHERE id = $1::uuid`, a.ID) })
	}
	for uid, want := range map[string]int{e.anna: 1, e.bert: 1, e.resp: 1, e.clara: 0} {
		if got := strings.Count(e.chat(uid), "Du bist jetzt zuständig: IT-Gerät"); got != want {
			t.Errorf("Hinweise %d, erwartet %d: %q", got, want, e.chat(uid))
		}
	}
	in := &it.CreateAssetInput{Name: "Zuständige " + e.sfx, Type: "other", AssignedTo: &e.bert, Assignees: assignees.IDs{e.anna}}
	a, err := e.h.it.Create(e.ctx, in, e.clara)
	e.must(err)
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM it_assets WHERE id = $1::uuid`, a.ID) })
	if got := e.who(assignees.ITAsset, a.ID); got != e.bert+","+e.anna {
		t.Errorf("Einzelangabe gegen Liste: %q", got)
	}
}

// Der Hinweis nennt, wer mit dieser Änderung hauptzuständig wurde – auch wenn es inzwischen jemand anderes ist.
func TestAssigneesMoreDemotedName(t *testing.T) {
	e := newAsgMore(t)
	e.exec(`UPDATE users SET last_name = 'Neuhaupt' WHERE id = $1::uuid`, e.bert)
	e.exec(`UPDATE users SET last_name = 'Danach' WHERE id = $1::uuid`, e.clara)
	e.set(assignees.Maintenance, e.task, e.clara, e.bert, e.anna)
	e.h.notifyDemoted(e.ctx, assignees.Maintenance, e.task, assignees.Change{Before: []string{e.anna}, After: []string{e.bert, e.anna}}, e.bert)
	if got := e.chat(e.anna); !strings.Contains(got, "Neuhaupt") || strings.Contains(got, "Danach") {
		t.Errorf("Hinweis: %q", got)
	}
}
