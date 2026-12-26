//go:build integration

// Prüfpflicht erzeugt Wartungsauftrag (Betriebsmittel Teil 2): Erzeuger, Fertigstellen mit
// Nachweis, direktes „Erledigt“.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration ./internal/web -run ObligationOrder
package web

import (
	"context"
	"net/url"
	"testing"
	"time"

	"pdh/internal/modules/maintenance"
)

type ooEnv struct {
	*obEnv
	h *Handler
}

func newOOEnv(t *testing.T) *ooEnv {
	t.Helper()
	e := newObEnv(t)
	h := &Handler{db: e.pool, rbac: e.rb, jwtSecret: "test-geheim"}
	h.maint = maintenance.NewService(maintenance.NewRepository(e.pool))
	return &ooEnv{obEnv: e, h: h}
}

// cleanupOrders: Aufträge vor Benutzern und Anlagen wegräumen (nach cleanupObligations registrieren).
func (e *ooEnv) cleanupOrders(infras ...string) {
	e.t.Cleanup(func() {
		bg := context.Background()
		for _, i := range infras {
			_, _ = e.pool.Exec(bg, `DELETE FROM record_history WHERE ref_type = 'maintenance_task'
				AND ref_id IN (SELECT id::text FROM maintenance_tasks WHERE infrastructure_id = $1::uuid)`, i)
			_, _ = e.pool.Exec(bg, `DELETE FROM maintenance_tasks WHERE infrastructure_id = $1::uuid`, i)
		}
	})
}

// due legt eine Pflicht an, die heute fällig ist.
func (e *ooEnv) due(infra, kind, title, resp string, createTask bool) string {
	e.t.Helper()
	id := e.obligation(infra, kind, title, "")
	e.exec(`UPDATE infra_obligations SET next_due = CURRENT_DATE, remind_days = 10, interval_months = 12,
		create_task = $2, responsible_to = NULLIF($3, '')::uuid WHERE id = $1::uuid`, id, createTask, resp)
	return id
}

func (e *ooEnv) orders(oid string) int {
	e.t.Helper()
	return e.count(`SELECT count(*) FROM maintenance_tasks WHERE obligation_id = $1::uuid`, oid)
}

func (e *ooEnv) generate() {
	e.t.Helper()
	_, err := e.h.runObligationOrders(e.ctx)
	e.must(err)
}

func TestObligationOrderGenerator(t *testing.T) {
	e := newOOEnv(t)
	dept := e.dept("OO")
	infra := e.infra("OO-Anlage", dept, "")
	uid := e.user("oor", "viewer", false)
	e.cleanupObligations(infra)
	e.cleanupOrders(infra)

	insp := e.due(infra, "inspection", "OO-Sicht", uid, true)
	repl := e.due(infra, "replacement", "OO-Wechsel", uid, true)
	off := e.due(infra, "inspection", "OO-Aus", uid, false)
	risk := e.due(infra, "risk_assessment", "OO-GBU", uid, true)
	later := e.due(infra, "inspection", "OO-Spaeter", uid, true)
	e.exec(`UPDATE infra_obligations SET next_due = CURRENT_DATE + 100 WHERE id = $1::uuid`, later)

	e.generate()
	e.generate()

	if n := e.orders(insp); n != 1 {
		t.Fatalf("Prüfung: %d Aufträge, erwartet 1", n)
	}
	for _, o := range []string{off, risk, later} {
		if n := e.orders(o); n != 0 {
			t.Errorf("Pflicht %s: %d Aufträge, erwartet keinen", o, n)
		}
	}
	var title, typ, status, assigned, resp, infraID string
	var due time.Time
	e.must(e.pool.QueryRow(e.ctx, `SELECT title, type::text, status::text, COALESCE(assigned_to::text,''), COALESCE(responsible_to::text,''),
		infrastructure_id::text, due_date FROM maintenance_tasks WHERE obligation_id = $1::uuid`, insp).
		Scan(&title, &typ, &status, &assigned, &resp, &infraID, &due))
	if title != "Prüfung: OO-Sicht"+e.sfx || typ != "inspection" || status != "open" || assigned != uid || resp != uid || infraID != infra {
		t.Errorf("Auftrag: %q %q %q %q %q %q", title, typ, status, assigned, resp, infraID)
	}
	// heute oder, an einem freien Tag, der nächste Arbeitstag
	if due.Local().Format("2006-01-02") != dueWorkday(t, e.pool, time.Now()).Format("2006-01-02") {
		t.Errorf("fällig %s", due)
	}
	if s := e.id(`SELECT title || '|' || type::text FROM maintenance_tasks WHERE obligation_id = $1::uuid`, repl); s != "Wechsel: OO-Wechsel"+e.sfx+"|preventive" {
		t.Errorf("Wechselauftrag: %q", s)
	}
	// Die Auftragsmeldung ersetzt die Vorlauf-Erinnerung.
	if n := e.count(`SELECT count(*) FROM infra_obligations WHERE id = $1::uuid AND reminded_due = next_due AND task_due = next_due`, insp); n != 1 {
		t.Errorf("Merker reminded_due/task_due fehlen")
	}
	// Gelöschter Auftrag kommt für denselben Termin nicht wieder.
	e.exec(`DELETE FROM maintenance_tasks WHERE obligation_id = $1::uuid`, insp)
	e.generate()
	if n := e.orders(insp); n != 0 {
		t.Errorf("gelöschter Auftrag neu erzeugt")
	}
}

func TestObligationOrderSkipsConstruction(t *testing.T) {
	e := newOOEnv(t)
	infra := e.infra("OOB-Anlage", "", "")
	kid := e.infra("OOB-Teil", "", infra)
	uid := e.user("oob", "viewer", false)
	e.cleanupObligations(kid)
	e.cleanupOrders(kid)
	proj := e.id(`INSERT INTO projects (name, created_by) VALUES ($1, $2::uuid) RETURNING id::text`, "OOB "+e.sfx, uid)
	e.exec(`UPDATE infrastructure SET construction_project_id = $1::uuid, construction_since = NOW() WHERE id = $2::uuid`, proj, infra)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `UPDATE infrastructure SET construction_project_id = NULL, construction_since = NULL WHERE id = $1::uuid`, infra)
		_, _ = e.pool.Exec(bg, `DELETE FROM projects WHERE id = $1::uuid`, proj)
	})
	oid := e.due(kid, "inspection", "OOB", uid, true)
	e.generate()
	if n := e.orders(oid); n != 0 {
		t.Errorf("Auftrag für Anlage im Bau erzeugt")
	}
}

func TestObligationOrderCompleteRecordsProof(t *testing.T) {
	e := newOOEnv(t)
	infra := e.infra("OOC-Anlage", "", "")
	uid := e.user("ooc", "viewer", false)
	e.cleanupObligations(infra)
	e.cleanupOrders(infra)
	oid := e.due(infra, "inspection", "OOC", uid, true)
	e.exec(`UPDATE infra_obligations SET month_end = TRUE WHERE id = $1::uuid`, oid)
	e.generate()
	task := e.id(`SELECT id::text FROM maintenance_tasks WHERE obligation_id = $1::uuid`, oid)
	_, err := e.h.maint.AddAction(e.ctx, task, "geprüft", uid)
	e.must(err)

	err = e.h.maint.CompleteTaskValidated(e.ctx, task, uid, &maintenance.CompleteTaskInput{}, true)
	if err == nil || !maintenance.IsInputError(err) {
		t.Fatalf("Abschluss ohne Ergebnis: %v", err)
	}
	if n := e.count(`SELECT count(*) FROM maintenance_tasks WHERE id = $1::uuid AND status = 'open'`, task); n != 1 {
		t.Fatalf("Auftrag trotz Ablehnung nicht offen")
	}

	e.must(e.h.maint.CompleteTaskValidated(e.ctx, task, uid, &maintenance.CompleteTaskInput{CheckResult: "defects", CheckNote: "Riss"}, true))
	if n := e.count(`SELECT count(*) FROM infra_obligation_log WHERE obligation_id = $1::uuid AND task_id = $2::uuid
		AND result = 'defects' AND note = 'Riss' AND done_by = $3::uuid AND done_on = CURRENT_DATE`, oid, task, uid); n != 1 {
		t.Errorf("Nachweis fehlt")
	}
	want := maintenance.ObligationNextDue(localDate(time.Now()), 12, true).Format("2006-01-02")
	if got := e.id(`SELECT to_char(next_due, 'YYYY-MM-DD') FROM infra_obligations WHERE id = $1::uuid AND last_done = CURRENT_DATE`, oid); got != want {
		t.Errorf("nächste Fälligkeit %s, erwartet %s", got, want)
	}
}

// Ein nachgetragener alter Nachweis einer einmaligen Pflicht lässt den Auftrag stehen; ein
// Nachweis, der den Termin nicht vorschiebt, auch (Sommertermin, im Winter geprüft).
func TestObligationOrderKeptByOldProof(t *testing.T) {
	e := newOOEnv(t)
	infra := e.infra("OOE-Anlage", "", "")
	uid := e.user("ooe", "viewer", false)
	e.grant(uid, "infrastructure.view", "", true)
	e.grant(uid, "infrastructure.obligations", "", true)
	e.warm()
	e.cleanupObligations(infra)
	e.cleanupOrders(infra)
	once := e.due(infra, "inspection", "OOE-einmal", uid, true)
	e.exec(`UPDATE infra_obligations SET interval_months = 0 WHERE id = $1::uuid`, once)
	summer := e.due(infra, "inspection", "OOE-sommer", uid, true)
	e.generate()

	em, _ := e.post(uid, "/infrastructure/"+infra+"/obligations/"+once+"/done",
		url.Values{"done_on": {time.Now().AddDate(-1, 0, 0).Format("2006-01-02")}})
	if em != "" {
		t.Fatalf("erledigen: %s", em)
	}
	if n := e.count(`SELECT count(*) FROM maintenance_tasks WHERE obligation_id = $1::uuid AND status = 'open'`, once); n != 1 {
		t.Errorf("alter Nachweis hat den Auftrag geschlossen")
	}

	e.exec(`UPDATE infra_obligations SET next_due = DATE '2027-06-15' WHERE id = $1::uuid`, summer)
	e.exec(`UPDATE maintenance_tasks SET due_date = $2 WHERE obligation_id = $1::uuid`, summer,
		time.Date(2027, 6, 15, 0, 0, 0, 0, time.Local))
	logID := e.id(`INSERT INTO infra_obligation_log (obligation_id, done_on, result) VALUES ($1::uuid, CURRENT_DATE, 'ok') RETURNING id::text`, summer)
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer tx.Rollback(e.ctx)
	task, _, err := closeObligationOrder(e.ctx, tx, summer, logID)
	e.must(err)
	if task != "" {
		t.Errorf("Auftrag zum selben Termin geschlossen")
	}
}

func TestObligationOrderClosedByDirectDone(t *testing.T) {
	e := newOOEnv(t)
	infra := e.infra("OOD-Anlage", "", "")
	uid := e.user("ood", "viewer", false)
	e.grant(uid, "infrastructure.view", "", true)
	e.grant(uid, "infrastructure.obligations", "", true)
	e.warm()
	e.cleanupObligations(infra)
	e.cleanupOrders(infra)
	oid := e.due(infra, "inspection", "OOD", uid, true)
	e.generate()
	task := e.id(`SELECT id::text FROM maintenance_tasks WHERE obligation_id = $1::uuid`, oid)

	em, _ := e.post(uid, "/infrastructure/"+infra+"/obligations/"+oid+"/done", url.Values{"done_on": {time.Now().Format("2006-01-02")}})
	if em != "" {
		t.Fatalf("erledigen: %s", em)
	}
	if n := e.count(`SELECT count(*) FROM maintenance_tasks WHERE id = $1::uuid AND status = 'done' AND notes LIKE 'Erledigt durch Nachweis%'`, task); n != 1 {
		t.Errorf("Auftrag nicht geschlossen")
	}
	if n := e.count(`SELECT count(*) FROM infra_obligation_log WHERE obligation_id = $1::uuid AND task_id = $2::uuid`, oid, task); n != 1 {
		t.Errorf("Nachweis verweist nicht auf den Auftrag")
	}
}
