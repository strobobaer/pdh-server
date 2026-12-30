//go:build integration

// Wiedervorlage: Fertigstellen und Rücknahme, verknüpfte Vorgänge, Übernahme der alten
// Leitstand-Termine (Migration 350), Empfänger bei Anlagen im Bau, Jahresplan, Leitstand ohne
// Kommentar, Rücknahme beim Verschieben und die Teilangaben der Schnittstelle.
package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/modules/tickets"
	"pdh/pkg/middleware"
)

// failWaitTrigger: Testauslöser, der das Speichern des genannten Ereignisses scheitern lässt.
func (e *workMoveEnv) failTrigger(table, event, when string) {
	e.t.Helper()
	fn := "wv_fail_" + strings.ReplaceAll(e.sfx, "-", "")
	e.exec(`CREATE FUNCTION ` + fn + `() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'Testfehler'; END $$`)
	e.exec(`CREATE TRIGGER ` + fn + ` BEFORE ` + event + ` ON ` + table + ` FOR EACH ROW WHEN (` + when + `) EXECUTE FUNCTION ` + fn + `()`)
	e.t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DROP TRIGGER IF EXISTS `+fn+` ON `+table)
		_, _ = e.pool.Exec(context.Background(), `DROP FUNCTION IF EXISTS `+fn+`()`)
	})
}

func TestWaitCompletionSetsDate(t *testing.T) {
	e := newWaitEnv(t)
	tid := e.ticket("Fertigstellen", "open", e.boss)
	e.cleanTicket(tid)
	body := `{"comment":"Teil fehlt","minutes":10,"target":"pending","wait_until":"` + waitDay(5) + `","wait_reason":"Lieferung"}`
	if code := e.complete(e.bossU, "ticket", tid, body); code != http.StatusOK {
		t.Fatalf("Assistent: %d", code)
	}
	if got := e.waitOf("tickets", tid); got != waitDay(5)+"|Lieferung" {
		t.Errorf("Wiedervorlage %q", got)
	}
}

func TestWaitCompletionUndoClearsDate(t *testing.T) {
	e := newWaitEnv(t)
	tid := e.ticket("Rücknahme", "open", e.boss)
	e.cleanTicket(tid)
	e.failTrigger("ticket_actions", "INSERT", `NEW.ticket_id = '`+tid+`'::uuid`)
	body := `{"comment":"Teil fehlt","minutes":10,"target":"pending","wait_until":"` + waitDay(5) + `"}`
	if code := e.complete(e.bossU, "ticket", tid, body); code != http.StatusInternalServerError {
		t.Fatalf("Assistent: %d, erwartet 500", code)
	}
	if s := e.status("tickets", tid); s != "open" {
		t.Errorf("Status %q, erwartet zurück auf open", s)
	}
	if got := e.waitOf("tickets", tid); got != "|" {
		t.Errorf("Wiedervorlage blieb stehen: %q", got)
	}
}

// Lässt sich der Termin nicht speichern, bleibt der Vorgang, wie er war, und es wird nichts gebucht.
func TestWaitSaveFailureRevertsMove(t *testing.T) {
	e := newWaitEnv(t)
	tid := e.ticket("Scheitert", "open", e.boss)
	e.cleanTicket(tid)
	e.failTrigger("tickets", "UPDATE", `NEW.id = '`+tid+`'::uuid AND NEW.wait_until IS NOT NULL`)
	code, m := e.post(e.bossU, "/work/ticket/"+tid+"/move", `{"status":"pending","wait_until":"`+waitDay(3)+`"}`)
	if code == http.StatusOK {
		t.Fatalf("verschieben trotz Fehler: %v", m)
	}
	if code, _ := e.form(e.bossU, "/work/ticket/"+tid+"/wait", "wait_until="+waitDay(3)); code == http.StatusOK {
		t.Error("Warten trotz Fehler")
	}
	if s := e.status("tickets", tid); s != "open" {
		t.Errorf("Status %q, erwartet open", s)
	}
	if n := e.minutes(e.boss, "ticket", tid); n != 0 {
		t.Errorf("%d Minuten gebucht", n)
	}
}

func TestWaitLinkedRecords(t *testing.T) {
	e := newWaitEnv(t)
	waiting := e.ticket("Verknüpft wartet", "pending", "")
	active := e.ticket("Verknüpft offen", "open", "")
	fault := func(name, ticket string) string {
		return e.id(`INSERT INTO faults (title, status, created_by, linked_ticket_id) VALUES ($1, 'pending', $2::uuid, $3::uuid) RETURNING id::text`,
			name+" "+e.sfx, e.other, ticket)
	}
	spec := waitSpec{Until: localDate(time.Now()).AddDate(0, 0, 4), Reason: "Ersatzteil"}
	e.must(e.h.setWait(e.ctx, "fault", fault("A", waiting), spec, e.boss))
	e.must(e.h.setWait(e.ctx, "fault", fault("B", active), spec, e.boss))
	if got := e.waitOf("tickets", waiting); got != waitDay(4)+"|Ersatzteil" {
		t.Errorf("verknüpftes wartendes Ticket %q", got)
	}
	if got := e.waitOf("tickets", active); got != "|" {
		t.Errorf("verknüpftes offenes Ticket %q", got)
	}
}

// Übernahme der Migration 350: in einer Transaktion nachgestellt und zurückgerollt.
func TestWaitMigrationBackfill(t *testing.T) {
	e := newWaitEnv(t)
	past, future := e.ticket("Alt", "pending", ""), e.ticket("Neu", "pending", "")
	changed, later := e.ticket("Geändert", "pending", ""), e.ticket("Angenommen", "pending", "")
	src, err := os.ReadFile("../../migrations/350_wait_until.up.sql")
	e.must(err)
	i := strings.Index(string(src), "-- Bestand:")
	if i < 0 {
		t.Fatal("Abschnitt Bestand fehlt")
	}
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer func() { _ = tx.Rollback(context.Background()) }()
	action := func(id, name, day string, ago string) {
		_, err := tx.Exec(e.ctx, `INSERT INTO global_dashboard_actions (ref_type, ref_id, action, comment, action_user_id, follow_up_date, created_at)
			VALUES ('ticket', $1::uuid, $2, 'Am Leitstand', $3::uuid, NULLIF($4,'')::date, NOW() - $5::interval)`, id, name, e.boss, day, ago)
		e.must(err)
	}
	action(past, "wait", waitDay(-10), "2 days")
	action(future, "wait", waitDay(10), "2 days")
	action(changed, "wait", waitDay(10), "2 days")
	action(later, "wait", waitDay(10), "2 days")
	action(later, "done", "", "1 day")
	_, err = tx.Exec(e.ctx, `INSERT INTO record_history (ref_type, ref_id, action, field_name, message, created_by)
		VALUES ('ticket', $1::uuid, 'status', 'status', 'x', $2::uuid)`, changed, e.boss)
	e.must(err)
	_, err = tx.Exec(e.ctx, string(src[i:]))
	e.must(err)
	for id, want := range map[string]string{
		past:    waitDay(-10) + "|" + waitDay(-10),
		future:  waitDay(10) + "|",
		changed: "|",
		later:   "|",
	} {
		var got string
		e.must(tx.QueryRow(e.ctx, `SELECT COALESCE(to_char(wait_until,'YYYY-MM-DD'),'') || '|' || COALESCE(to_char(wait_notified,'YYYY-MM-DD'),'')
			FROM tickets WHERE id = $1::uuid`, id).Scan(&got))
		if got != want {
			t.Errorf("Übernahme %q, erwartet %q", got, want)
		}
	}
}

// Anlage im Bau: der Hinweis geht nur an Personen, die den Vorgang sehen dürfen.
func TestWaitNotifyConstruction(t *testing.T) {
	b := newB5Env(t)
	h := newB6Handler(b)
	role := "wvb" + b.sfx
	member, outsider := b.user("wvbm", role, false), b.user("wvbx", role, false)
	b.member(member)
	b.build()
	ticket := func(name, assigned string) string {
		id := b.id(`INSERT INTO tickets (title, priority, status, infrastructure_id, assigned_to, created_by, wait_until)
			VALUES ($1, 'medium', 'pending', $2::uuid, $3::uuid, $4::uuid, CURRENT_DATE) RETURNING id::text`, name+" "+b.sfx, b.presse, assigned, b.creator)
		b.t.Cleanup(func() { _, _ = b.pool.Exec(context.Background(), `DELETE FROM tickets WHERE id = $1::uuid`, id) })
		return id
	}
	ticket("Bau Mitglied", member)
	ticket("Bau Fremd", outsider)
	h.waitNotifyDue(b.ctx)
	got := func(uid, title string) string {
		return b.id(`SELECT count(*)::text FROM chat_messages m JOIN chat_members c ON c.conversation_id = m.conversation_id
			WHERE c.user_id = $1::uuid AND m.body LIKE '%Wiedervorlage fällig%' AND m.body LIKE '%'||$2||'%'`, uid, title+" "+b.sfx)
	}
	if n := got(member, "Bau Mitglied"); n != "1" {
		t.Errorf("Mitglied: %s Hinweise", n)
	}
	if n := got(outsider, "Bau Fremd"); n != "0" {
		t.Errorf("Nicht-Mitglied: %s Hinweise", n)
	}
}

func TestWaitYearPlanNotOverdue(t *testing.T) {
	e := newWaitEnv(t)
	today := time.Now()
	due := today.AddDate(0, 0, -3)
	if due.Year() != today.Year() || today.AddDate(0, 0, 7).Year() != today.Year() {
		t.Skip("Jahreswechsel")
	}
	plan := e.id(`INSERT INTO maintenance_plans (name, infrastructure_id, created_by) VALUES ($1, $2::uuid, $3::uuid) RETURNING id::text`,
		"WV Plan "+e.sfx, e.infra("WV Anlage ", "", ""), e.boss)
	infra := e.id(`SELECT infrastructure_id::text FROM maintenance_plans WHERE id = $1::uuid`, plan)
	task := e.id(`INSERT INTO maintenance_tasks (title, type, priority, status, due_date, created_by, plan_id, infrastructure_id)
		VALUES ($1, 'preventive', 'medium', 'pending', $2::date, $3::uuid, $4::uuid, $5::uuid) RETURNING id::text`,
		"WV Auftrag "+e.sfx, due.Format(dayISO), e.boss, plan, infra)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM maintenance_tasks WHERE id = $1::uuid`, task)
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM maintenance_plans WHERE id = $1::uuid`, plan)
	})
	mark := func() yearMark {
		data := &MaintenancePageData{Year: today.Year()}
		e.h.maintYearRows(e.ctx, data, nil)
		for _, row := range data.YearRows {
			for _, month := range row.Months {
				for _, m := range month {
					if m.TaskID == task {
						return m
					}
				}
			}
		}
		t.Fatal("Auftrag fehlt im Jahresplan")
		return yearMark{}
	}
	e.exec(`UPDATE maintenance_tasks SET wait_until = $2::date WHERE id = $1::uuid`, task, waitDay(7))
	if m := mark(); m.Kind != "open" || !strings.Contains(m.Note, "wartet") || m.Date != today.AddDate(0, 0, 7).Format("02.01.") {
		t.Errorf("wartend: %+v", m)
	}
	e.exec(`UPDATE maintenance_tasks SET status = 'open' WHERE id = $1::uuid`, task)
	if m := mark(); m.Kind != "overdue" {
		t.Errorf("offen und alt: %+v", m)
	}
}

// „Warten“ am Leitstand ohne Kommentar: der automatische Text ist kein Wartegrund.
func TestWaitLeitstandAutoComment(t *testing.T) {
	e := newWaitEnv(t)
	tid := e.ticket("Ohne Kommentar", "open", e.worker)
	r := withUser(httptest.NewRequest("POST", "/global/actions", nil), e.bossU)
	act := func(days int) {
		until := localDate(time.Now()).AddDate(0, 0, days)
		e.must(e.h.applyGlobalBoardAction(r, GlobalBoardActionInput{Type: "ticket", ID: tid, Action: "wait",
			Comment: "Am Leitstand (Bea): Warten", autoComment: true}, e.boss, &until))
	}
	act(2)
	if got := e.waitOf("tickets", tid); got != waitDay(2)+"|" {
		t.Errorf("neu: %q", got)
	}
	e.exec(`UPDATE tickets SET wait_reason = 'Angebot' WHERE id = $1::uuid`, tid)
	act(6)
	if got := e.waitOf("tickets", tid); got != waitDay(6)+"|Angebot" {
		t.Errorf("weiter warten: %q", got)
	}
}

// Schnittstelle: ein fehlendes Feld löscht nichts, jede Änderung steht im Verlauf.
func TestWaitRESTKeepsMissingFields(t *testing.T) {
	e := newWaitEnv(t)
	tid := e.ticket("REST Felder", "open", "")
	api := chi.NewRouter()
	api.Post("/{id}/status", tickets.NewHandler(e.h.tickets).UpdateStatus)
	send := func(body string) {
		t.Helper()
		req := httptest.NewRequest("POST", "/"+tid+"/status", strings.NewReader(body))
		req = req.WithContext(context.WithValue(req.Context(), middleware.UserIDKey, e.boss))
		rec := httptest.NewRecorder()
		api.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", body, rec.Code, rec.Body.String())
		}
	}
	day, later := waitWorkday(e, 2), waitWorkday(e, 9)
	send(`{"status":"pending","wait_until":"` + day + `","wait_reason":"Rückruf"}`)
	send(`{"status":"pending","wait_reason":"Angebot"}`)
	if got := e.waitOf("tickets", tid); got != day+"|Angebot" {
		t.Errorf("nur Grund: %q", got)
	}
	send(`{"status":"pending","wait_until":"` + later + `"}`)
	if got := e.waitOf("tickets", tid); got != later+"|Angebot" {
		t.Errorf("nur Datum: %q", got)
	}
	send(`{"status":"pending","wait_until":"` + later + `"}`)
	if n := e.id(`SELECT count(*)::text FROM record_history WHERE ref_id = $1::uuid AND field_name = 'wait_until'`, tid); n != "3" {
		t.Errorf("Verlauf %s Einträge, erwartet 3", n)
	}
}
