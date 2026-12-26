//go:build integration

// Vorgänge-Board per Ziehen (work_move.go) gegen die Labor-Datenbank.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run WorkMove ./internal/web/
package web

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/duedate"
	"pdh/internal/core/users"
	"pdh/internal/modules/faults"
	"pdh/internal/modules/maintenance"
	"pdh/internal/modules/tasks"
	"pdh/internal/modules/tickets"
)

type workMoveEnv struct {
	*atEnv
	h              *Handler
	router         chi.Router
	boss, worker   string // mit work.board_move / ohne
	other          string // legt die Vorgänge an
	bossU, workerU *users.User
}

func newWorkMoveEnv(t *testing.T) *workMoveEnv {
	e := &workMoveEnv{atEnv: newATEnv(t)}
	e.other = e.user("wmo", "worker", false)
	e.boss = e.user("wmb", "worker", false)
	e.worker = e.user("wmw", "worker", false)
	for _, uid := range []string{e.boss, e.worker} {
		e.grant(uid, "tickets.edit", "", true)
	}
	e.grant(e.boss, permWorkBoardMove, "", true)
	// ohne Abfrage braucht es zusätzlich Bearbeiten und (nach Erledigt) Abschließen der Art
	for _, p := range []string{"tickets.resolve", "faults.edit", "faults.resolve", "tasks.edit", "maintenance.edit", "maintenance.complete"} {
		e.grant(e.boss, p, "", true)
	}
	e.warm()
	e.bossU = &users.User{ID: e.boss, Role: "worker", FirstName: "Bea", LastName: "Boss"}
	e.workerU = &users.User{ID: e.worker, Role: "worker", Username: "wmw"}
	e.h = &Handler{db: e.pool, rbac: e.rb}
	e.h.faults = faults.NewService(faults.NewRepository(e.pool), nil)
	e.h.tickets = tickets.NewService(tickets.NewRepository(e.pool))
	e.h.tasks = tasks.NewService(tasks.NewRepository(e.pool))
	e.h.maint = maintenance.NewService(maintenance.NewRepository(e.pool))
	r := chi.NewRouter()
	r.Post("/work/{kind}/move", e.h.WorkMoveBulkWeb)
	r.Post("/work/{kind}/{id}/move", e.h.WorkMoveWeb)
	e.router = r
	// läuft vor dem Aufräumen der Benutzer (LIFO)
	t.Cleanup(func() {
		bg := context.Background()
		for _, uid := range []string{e.boss, e.worker, e.other} {
			_, _ = e.pool.Exec(bg, `DELETE FROM time_entries WHERE user_id = $1::uuid`, uid)
			_, _ = e.pool.Exec(bg, `DELETE FROM record_history WHERE created_by = $1::uuid`, uid)
			_, _ = e.pool.Exec(bg, `DELETE FROM user_permissions WHERE user_id = $1::uuid`, uid)
		}
		_, _ = e.pool.Exec(bg, `DELETE FROM tasks WHERE title LIKE '%'||$1`, e.sfx)
		_, _ = e.pool.Exec(bg, `DELETE FROM maintenance_tasks WHERE title LIKE '%'||$1`, e.sfx)
		_, _ = e.pool.Exec(bg, `DELETE FROM tickets WHERE title LIKE '%'||$1`, e.sfx)
		_, _ = e.pool.Exec(bg, `DELETE FROM faults WHERE title LIKE '%'||$1`, e.sfx)
	})
	return e
}

func (e *workMoveEnv) ticket(name, status, assigned string) string {
	return e.id(`INSERT INTO tickets (title, priority, status, assigned_to, created_by) VALUES ($1, 'medium', $2, NULLIF($3,'')::uuid, $4::uuid) RETURNING id::text`,
		name+" "+e.sfx, status, assigned, e.other)
}

func (e *workMoveEnv) post(u *users.User, path, body string) (int, map[string]any) {
	e.t.Helper()
	req := httptest.NewRequest("POST", path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(duedate.HeaderAnswer, "keep") // freier Tag: die Rückfrage prüft duedate_kinds
	req = withUser(req, u)
	rec := httptest.NewRecorder()
	e.router.ServeHTTP(rec, req)
	var m map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &m)
	return rec.Code, m
}

func (e *workMoveEnv) status(table, id string) string {
	return e.id(`SELECT status::text FROM `+table+` WHERE id = $1::uuid`, id)
}

func (e *workMoveEnv) minutes(uid, ref, id string) int {
	var n int
	e.must(e.pool.QueryRow(e.ctx, `SELECT COALESCE(SUM(duration_min),0)::int FROM time_entries WHERE user_id = $1::uuid AND ref_type::text = $2 AND ref_id = $3::uuid`, uid, ref, id).Scan(&n))
	return n
}

func TestWorkMoveWithRight(t *testing.T) {
	e := newWorkMoveEnv(t)
	tid := e.ticket("Ziehen", "open", "")
	code, m := e.post(e.bossU, "/work/ticket/"+tid+"/move", `{"status":"pending","wait_until":"2099-01-01"}`)
	if code != 200 || m["ok"] != true {
		t.Fatalf("verschieben: %d %v", code, m)
	}
	if s := e.status("tickets", tid); s != "pending" {
		t.Errorf("Status %q", s)
	}
	if n := e.minutes(e.boss, "ticket", tid); n != 60 {
		t.Errorf("Zeit %d, erwartet 60", n)
	}
	var hist int
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM record_history WHERE ref_id = $1::uuid AND new_value = 'pending'`, tid).Scan(&hist))
	if hist == 0 {
		t.Error("kein Verlaufseintrag")
	}
	// Zeit 1: dieselbe Person darf sich nicht überschneiden – die eben gebuchte Stunde liegt auf „jetzt“, die
	// laufende Uhr seit 10 min läge darin (der Auslöser lehnt das zu Recht ab). Die Stunde wandert auf gestern.
	e.exec(`UPDATE time_entries SET started_at = started_at - interval '1 day', ended_at = ended_at - interval '1 day'
		WHERE user_id = $1::uuid AND ref_id = $2::uuid`, e.boss, tid)
	// laufende Uhr wird gestoppt statt 1 h zusätzlich
	e.exec(`INSERT INTO time_entries (id, user_id, ref_type, ref_id, description, started_at) VALUES (pdh_uuid_v7(), $1::uuid, 'ticket', $2::uuid, 'Uhr', now() - interval '10 minutes')`, e.boss, tid)
	// nach Erledigt: Maßnahme, Abschluss
	code, m = e.post(e.bossU, "/work/ticket/"+tid+"/move", `{"status":"done"}`)
	if code != 200 || m["closed"] != true {
		t.Fatalf("erledigt: %d %v", code, m)
	}
	if s := e.status("tickets", tid); s != "resolved" {
		t.Errorf("Status %q", s)
	}
	if n := e.minutes(e.boss, "ticket", tid); n < 69 || n > 71 {
		t.Errorf("Zeit %d, erwartet 60 + gestoppte 10", n)
	}
	var open int
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM time_entries WHERE ref_id = $1::uuid AND ended_at IS NULL`, tid).Scan(&open))
	if open != 0 {
		t.Error("Uhr läuft noch")
	}
	var action string
	e.must(e.pool.QueryRow(e.ctx, `SELECT description FROM ticket_actions WHERE ticket_id = $1::uuid`, tid).Scan(&action))
	if action != "Auf dem Board nach Erledigt verschoben (Bea Boss)" {
		t.Errorf("Maßnahme %q", action)
	}
	// schon erledigt: nicht mehr offen
	if code, _ := e.post(e.bossU, "/work/ticket/"+tid+"/move", `{"status":"open"}`); code != 409 {
		t.Errorf("erledigt verschieben: %d", code)
	}
	// unbekannte Spalte
	if code, _ := e.post(e.bossU, "/work/ticket/"+e.ticket("Spalte", "open", "")+"/move", `{"status":"resolved"}`); code != 400 {
		t.Errorf("Spalte resolved: %d", code)
	}
}

func TestWorkMoveAlarmTicketNeedsRootCause(t *testing.T) {
	e := newWorkMoveEnv(t)
	tid := e.ticket("Alarm", "open", "")
	e.exec(`UPDATE tickets SET requires_root_cause = true WHERE id = $1::uuid`, tid)
	code, m := e.post(e.bossU, "/work/ticket/"+tid+"/move", `{"status":"done"}`)
	if code != 400 || m["success"] != false {
		t.Fatalf("Alarm: %d %v", code, m)
	}
	if s := e.status("tickets", tid); s != "open" {
		t.Errorf("Status %q", s)
	}
	if n := e.minutes(e.boss, "ticket", tid); n != 0 {
		t.Errorf("Zeit gebucht trotz Ablehnung: %d", n)
	}
}

func TestWorkMoveWithoutRight(t *testing.T) {
	e := newWorkMoveEnv(t)
	mine := e.ticket("Meins", "open", e.worker)
	code, m := e.post(e.workerU, "/work/ticket/"+mine+"/move", `{"status":"done"}`)
	if code != 200 || m["needWizard"] != true || m["target"] != "done" || m["kind"] != "ticket" || m["id"] != mine {
		t.Fatalf("eigener: %d %v", code, m)
	}
	if s := e.status("tickets", mine); s != "open" {
		t.Errorf("Status ohne Assistent geändert: %q", s)
	}
	if n := e.minutes(e.worker, "ticket", mine); n != 0 {
		t.Errorf("Zeit ohne Assistent: %d", n)
	}
	// selbst angelegt allein zählt nicht, fremd: abgelehnt
	foreign := e.ticket("Fremd", "open", e.other)
	if code, _ := e.post(e.workerU, "/work/ticket/"+foreign+"/move", `{"status":"pending","wait_until":"2099-01-01"}`); code != 403 {
		t.Errorf("fremd: %d", code)
	}
	// mehrere nur mit Recht
	if code, _ := e.post(e.workerU, "/work/ticket/move", `{"status":"pending","wait_until":"2099-01-01","ids":["`+mine+`"]}`); code != 403 {
		t.Errorf("Sammel ohne Recht: %d", code)
	}
}

func TestWorkMoveBulk(t *testing.T) {
	e := newWorkMoveEnv(t)
	a, b := e.ticket("A", "open", ""), e.ticket("B", "pending", "")
	alarm := e.ticket("Alarm", "open", "")
	e.exec(`UPDATE tickets SET requires_root_cause = true WHERE id = $1::uuid`, alarm)
	body := `{"status":"done","ids":["` + a + `","` + b + `","` + alarm + `","kein-uuid"]}`
	code, m := e.post(e.bossU, "/work/ticket/move", body)
	if code != 200 || m["moved"] != float64(2) || m["failed"] != float64(2) {
		t.Fatalf("Sammel: %d %v", code, m)
	}
	res := m["results"].([]any)
	if len(res) != 4 || res[2].(map[string]any)["ok"] != false || res[2].(map[string]any)["error"] == "" {
		t.Errorf("Ergebnisse %v", res)
	}
	for _, id := range []string{a, b} {
		if s := e.status("tickets", id); s != "resolved" {
			t.Errorf("%s: %q", id, s)
		}
	}
}

// Wettlauf: das bedingte Update auf den alten Status meldet „Inzwischen geändert“.
func TestWorkMoveChangedMeanwhile(t *testing.T) {
	e := newWorkMoveEnv(t)
	tid := e.ticket("Wettlauf", "open", "")
	k := workKinds["ticket"]
	rec, err := e.h.workMoveLoad(e.ctx, k, tid)
	e.must(err)
	e.exec(`UPDATE tickets SET status = 'in_progress' WHERE id = $1::uuid`, tid)
	if _, err := e.h.workMoveStatus(e.ctx, k, tid, rec, "pending", waitSpec{}, e.boss); err != errWorkMoveChanged {
		t.Fatalf("erwartet errWorkMoveChanged, erhalten %v", err)
	}
	if s := e.status("tickets", tid); s != "in_progress" {
		t.Errorf("Status %q", s)
	}
}

// Störung, Aufgabe, Wartung: offene Spalte und Erledigt; anstehende Wartung bleibt.
func TestWorkMoveOtherKinds(t *testing.T) {
	e := newWorkMoveEnv(t)
	// Zeit 1: Jedes Verschieben bucht die Stunde vor „jetzt“ auf die freie Lücke. Damit jedes seine volle Stunde
	// bekommt (die Wartung 2 × 60 = 120), wandert die eben gebuchte Stunde danach um einen Tag mehr zurück –
	// vorher lagen alle sechs übereinander.
	shift := 0
	move := func(path, body string) (int, map[string]any) {
		code, m := e.post(e.bossU, path, body)
		shift++
		e.exec(`UPDATE time_entries SET started_at = started_at - make_interval(days => $2::int), ended_at = ended_at - make_interval(days => $2::int)
			WHERE user_id = $1::uuid AND ended_at > now() - interval '2 hours'`, e.boss, shift)
		return code, m
	}
	fid := e.id(`INSERT INTO faults (title, description, severity, status, created_by) VALUES ($1, '', 'low', 'detected', $2::uuid) RETURNING id::text`, "S "+e.sfx, e.other)
	if code, m := move("/work/fault/"+fid+"/move", `{"status":"in_progress"}`); code != 200 {
		t.Fatalf("Störung: %d %v", code, m)
	}
	if code, m := move("/work/fault/"+fid+"/move", `{"status":"done"}`); code != 200 || m["closed"] != true {
		t.Fatalf("Störung erledigt: %d %v", code, m)
	}
	if s := e.status("faults", fid); s != "resolved" {
		t.Errorf("Störung %q", s)
	}
	kid := e.id(`INSERT INTO tasks (title, status, created_by) VALUES ($1, 'open', $2::uuid) RETURNING id::text`, "A "+e.sfx, e.other)
	if code, m := move("/work/task/"+kid+"/move", `{"status":"done"}`); code != 200 || m["closed"] != true {
		t.Fatalf("Aufgabe: %d %v", code, m)
	}
	if s := e.status("tasks", kid); s != "resolved" {
		t.Errorf("Aufgabe %q", s)
	}
	infra := e.infra("WM ", "", "")
	t.Cleanup(func() { // vor dem Löschen der Anlage (LIFO)
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM maintenance_tasks WHERE infrastructure_id = $1::uuid`, infra)
	})
	mid := e.id(`INSERT INTO maintenance_tasks (title, infrastructure_id, priority, status, due_date, created_by) VALUES ($1, $3::uuid, 'low', 'open', now(), $2::uuid) RETURNING id::text`, "W "+e.sfx, e.other, infra)
	if code, m := move("/work/maintenance/"+mid+"/move", `{"status":"pending","wait_until":"2099-01-01"}`); code != 200 {
		t.Fatalf("Wartung: %d %v", code, m)
	}
	if code, m := move("/work/maintenance/"+mid+"/move", `{"status":"done"}`); code != 200 || m["closed"] != true {
		t.Fatalf("Wartung erledigt: %d %v", code, m)
	}
	if s := e.status("maintenance_tasks", mid); s != "done" {
		t.Errorf("Wartung %q", s)
	}
	if n := e.minutes(e.boss, "maintenance", mid); n != 120 {
		t.Errorf("Wartung Zeit %d, erwartet 120", n)
	}
	later := e.id(`INSERT INTO maintenance_tasks (title, infrastructure_id, priority, status, due_date, created_by) VALUES ($1, $3::uuid, 'low', 'open', now() + interval '30 days', $2::uuid) RETURNING id::text`, "WL "+e.sfx, e.other, infra)
	if code, _ := e.post(e.bossU, "/work/maintenance/"+later+"/move", `{"status":"in_progress"}`); code != 409 {
		t.Errorf("anstehende Wartung: %d", code)
	}
}

// work.board_move allein schließt nicht ab: nach „Erledigt“ zählt das Abschluss-Recht der
// Art in der Abteilung des Vorgangs (wie der Assistent mit canFinish).
func TestWorkMoveNeedsCloseRight(t *testing.T) {
	e := newWorkMoveEnv(t)
	da, db := e.dept("wmrA"), e.dept("wmrB")
	ia, ib := e.infra("wmrIA", da, ""), e.infra("wmrIB", db, "")
	mgr := e.user("wmr", "worker", false)
	e.grant(mgr, permWorkBoardMove, "", true)
	e.grant(mgr, "tickets.edit", "", true)
	e.grant(mgr, "tickets.resolve", da, true)
	e.warm()
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM time_entries WHERE user_id = $1::uuid`, mgr)
		_, _ = e.pool.Exec(bg, `DELETE FROM record_history WHERE created_by = $1::uuid`, mgr)
		_, _ = e.pool.Exec(bg, `DELETE FROM user_permissions WHERE user_id = $1::uuid`, mgr)
	})
	mgrU := &users.User{ID: mgr, Role: "worker", Username: "wmr"}
	at := func(name, infra, assigned string) string {
		id := e.ticket(name, "open", assigned)
		e.exec(`UPDATE tickets SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, id, infra)
		return id
	}
	inA, inB := at("Recht A", ia, ""), at("Recht B", ib, "")
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM tickets WHERE infrastructure_id = ANY($1::uuid[])`, []string{ia, ib})
	})
	// offene Spalte: Bearbeiten reicht
	if code, m := e.post(mgrU, "/work/ticket/"+inB+"/move", `{"status":"pending","wait_until":"2099-01-01"}`); code != 200 || m["ok"] != true {
		t.Fatalf("B nach pending: %d %v", code, m)
	}
	// Erledigt in B: kein Abschluss-Recht dort
	if code, m := e.post(mgrU, "/work/ticket/"+inB+"/move", `{"status":"done"}`); code != 403 {
		t.Fatalf("B erledigt: %d %v", code, m)
	}
	if s := e.status("tickets", inB); s != "pending" {
		t.Errorf("B Status %q", s)
	}
	// auch nicht als Sammel-Verschiebung
	if code, m := e.post(mgrU, "/work/ticket/move", `{"status":"done","ids":["`+inB+`","`+inA+`"]}`); code != 200 || m["moved"] != float64(1) || m["failed"] != float64(1) {
		t.Fatalf("Sammel: %d %v", code, m)
	}
	if s := e.status("tickets", inB); s != "pending" {
		t.Errorf("B nach Sammel %q", s)
	}
	if s := e.status("tickets", inA); s != "resolved" {
		t.Errorf("A nach Sammel %q", s)
	}
	// eigener Vorgang in B: Assistent statt Abschluss ohne Abfrage
	mineB := at("Recht B eigen", ib, mgr)
	if code, m := e.post(mgrU, "/work/ticket/"+mineB+"/move", `{"status":"done"}`); code != 200 || m["needWizard"] != true {
		t.Fatalf("eigener in B: %d %v", code, m)
	}
	if s := e.status("tickets", mineB); s != "open" {
		t.Errorf("eigener in B %q", s)
	}
}

// Sammel-Verschiebung prüft das Bearbeiten-Recht der Art je Vorgang (wie einzeln das Gate).
func TestWorkMoveBulkNeedsEdit(t *testing.T) {
	e := newWorkMoveEnv(t)
	da, db := e.dept("wmeA"), e.dept("wmeB")
	ia, ib := e.infra("wmeIA", da, ""), e.infra("wmeIB", db, "")
	mgr := e.user("wme", "worker", false)
	e.grant(mgr, permWorkBoardMove, "", true)
	e.grant(mgr, "tickets.edit", da, true)
	e.warm()
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM time_entries WHERE user_id = $1::uuid`, mgr)
		_, _ = e.pool.Exec(bg, `DELETE FROM record_history WHERE created_by = $1::uuid`, mgr)
		_, _ = e.pool.Exec(bg, `DELETE FROM user_permissions WHERE user_id = $1::uuid`, mgr)
	})
	mgrU := &users.User{ID: mgr, Role: "worker", Username: "wme"}
	inA, inB := e.ticket("Edit A", "open", ""), e.ticket("Edit B", "open", "")
	e.exec(`UPDATE tickets SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, inA, ia)
	e.exec(`UPDATE tickets SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, inB, ib)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM tickets WHERE infrastructure_id = ANY($1::uuid[])`, []string{ia, ib})
	})
	code, m := e.post(mgrU, "/work/ticket/move", `{"status":"pending","wait_until":"2099-01-01","ids":["`+inA+`","`+inB+`"]}`)
	if code != 200 || m["moved"] != float64(1) || m["failed"] != float64(1) {
		t.Fatalf("Sammel: %d %v", code, m)
	}
	if s := e.status("tickets", inA); s != "pending" {
		t.Errorf("A %q", s)
	}
	if s := e.status("tickets", inB); s != "open" {
		t.Errorf("B ohne Bearbeiten-Recht verschoben: %q", s)
	}
}

// Ohne Recht am Vorgang: 403 vor jeder Status-Prüfung (nicht 409 oder „unverändert“).
func TestWorkMoveRightBeforeStatus(t *testing.T) {
	e := newWorkMoveEnv(t)
	closed := e.ticket("Zu", "resolved", e.other)
	e.exec(`UPDATE tickets SET archived_at = now() WHERE id = $1::uuid`, closed)
	if code, _ := e.post(e.workerU, "/work/ticket/"+closed+"/move", `{"status":"open"}`); code != 403 {
		t.Errorf("fremd und erledigt: %d", code)
	}
	same := e.ticket("Gleich", "pending", e.other)
	if code, _ := e.post(e.workerU, "/work/ticket/"+same+"/move", `{"status":"pending","wait_until":"2099-01-01"}`); code != 403 {
		t.Errorf("fremd, gleiche Spalte: %d", code)
	}
}

// Scheitert der Abschluss nach der Maßnahme, bleibt nichts zurück: keine Maßnahme, keine
// Zeit, die laufende Uhr läuft weiter – ein neuer Versuch bucht nichts doppelt.
func TestWorkMoveFinishRollback(t *testing.T) {
	e := newWorkMoveEnv(t)
	tid := e.ticket("Rücknahme", "in_progress", "")
	fn := "pdh_test_wm_block_" + e.sfx
	e.exec(`CREATE FUNCTION ` + fn + `() RETURNS trigger LANGUAGE plpgsql AS $f$ BEGIN
		IF NEW.id = '` + tid + `'::uuid AND NEW.status::text = 'resolved' THEN RAISE EXCEPTION 'Testsperre'; END IF;
		RETURN NEW; END $f$`)
	e.exec(`CREATE TRIGGER ` + fn + ` BEFORE UPDATE ON tickets FOR EACH ROW EXECUTE FUNCTION ` + fn + `()`)
	dropped := false
	drop := func() {
		if dropped {
			return
		}
		dropped = true
		_, _ = e.pool.Exec(context.Background(), `DROP TRIGGER IF EXISTS `+fn+` ON tickets`)
		_, _ = e.pool.Exec(context.Background(), `DROP FUNCTION IF EXISTS `+fn+`()`)
	}
	t.Cleanup(drop)
	e.exec(`INSERT INTO time_entries (id, user_id, ref_type, ref_id, description, started_at) VALUES (pdh_uuid_v7(), $1::uuid, 'ticket', $2::uuid, 'Uhr', now() - interval '10 minutes')`, e.boss, tid)
	actions := func() int {
		var n int
		e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM ticket_actions WHERE ticket_id = $1::uuid`, tid).Scan(&n))
		return n
	}
	running := func() int {
		var n int
		e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM time_entries WHERE ref_id = $1::uuid AND ended_at IS NULL`, tid).Scan(&n))
		return n
	}
	for i := 0; i < 2; i++ {
		if code, m := e.post(e.bossU, "/work/ticket/"+tid+"/move", `{"status":"done"}`); code == 200 {
			t.Fatalf("Abschluss trotz Sperre: %v", m)
		}
	}
	if n := actions(); n != 0 {
		t.Errorf("Maßnahmen nach gescheitertem Abschluss: %d", n)
	}
	if n := e.minutes(e.boss, "ticket", tid); n != 0 {
		t.Errorf("Zeit nach gescheitertem Abschluss: %d", n)
	}
	if running() != 1 {
		t.Error("die laufende Uhr wurde gestoppt")
	}
	drop()
	if code, m := e.post(e.bossU, "/work/ticket/"+tid+"/move", `{"status":"done"}`); code != 200 || m["closed"] != true {
		t.Fatalf("Abschluss ohne Sperre: %d %v", code, m)
	}
	if n := actions(); n != 1 {
		t.Errorf("Maßnahmen %d, erwartet 1", n)
	}
	if n := e.minutes(e.boss, "ticket", tid); n < 9 || n > 11 {
		t.Errorf("Zeit %d, erwartet die gestoppten 10", n)
	}
	if running() != 0 {
		t.Error("Uhr läuft noch")
	}
}
