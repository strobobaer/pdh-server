//go:build integration

// Wiedervorlage bei wartenden Vorgängen (wait.go, wait_job.go, Migration 350).
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run Wait ./internal/web/
package web

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/duedate"
	"pdh/internal/core/users"
	"pdh/internal/modules/tickets"
	"pdh/pkg/middleware"
)

func newWaitEnv(t *testing.T) *workMoveEnv {
	e := newWorkMoveEnv(t)
	e.router.Post("/work/{kind}/{id}/wait", e.h.WorkWaitWeb)
	e.router.Get("/work/{kind}/{id}/wait", e.h.WorkWaitBox)
	return e
}

func (e *workMoveEnv) form(u *users.User, path, body string) (int, map[string]any) {
	e.t.Helper()
	req := httptest.NewRequest("POST", path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set(duedate.HeaderAnswer, "keep") // freier Tag: die Rückfrage prüft duedate_kinds
	rec := httptest.NewRecorder()
	e.router.ServeHTTP(rec, withUser(req, u))
	var m map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &m)
	return rec.Code, m
}

func waitDay(days int) string { return time.Now().AddDate(0, 0, days).Format(dayISO) }

// waitWorkday: wie waitDay, aber an einem freien Tag der nächste Arbeitstag
func waitWorkday(e *workMoveEnv, days int) string {
	return dueWorkday(e.t, e.pool, time.Now().AddDate(0, 0, days)).Format(dayISO)
}

func (e *workMoveEnv) waitOf(table, id string) string {
	return e.id(`SELECT COALESCE(to_char(wait_until,'YYYY-MM-DD'),'') || '|' || COALESCE(wait_reason,'') FROM `+table+` WHERE id = $1::uuid`, id)
}

func TestWaitMoveNeedsDateAndKeepsDue(t *testing.T) {
	e := newWaitEnv(t)
	tid := e.ticket("Teil fehlt", "open", "")
	e.exec(`UPDATE tickets SET due_date = '2026-01-10' WHERE id = $1::uuid`, tid)
	code, m := e.post(e.bossU, "/work/ticket/"+tid+"/move", `{"status":"pending"}`)
	if code == 200 && m["ok"] == true {
		t.Fatalf("ohne Datum angenommen: %v", m)
	}
	if s := e.status("tickets", tid); s != "open" {
		t.Fatalf("Status %q", s)
	}
	code, m = e.post(e.bossU, "/work/ticket/"+tid+"/move",
		`{"status":"pending","wait_until":"`+waitDay(7)+`","wait_reason":"Lager bestellt"}`)
	if code != 200 || m["ok"] != true {
		t.Fatalf("verschieben: %d %v", code, m)
	}
	if got := e.waitOf("tickets", tid); got != waitDay(7)+"|Lager bestellt" {
		t.Errorf("Wiedervorlage %q", got)
	}
	if due := e.id(`SELECT to_char(due_date,'YYYY-MM-DD') FROM tickets WHERE id = $1::uuid`, tid); due != "2026-01-10" {
		t.Errorf("Fälligkeit geändert: %s", due)
	}
	if n := e.id(`SELECT count(*)::text FROM record_history WHERE ref_id = $1::uuid AND field_name = 'wait_until'`, tid); n != "1" {
		t.Errorf("Verlauf %s", n)
	}
}

func TestWaitTriggerClears(t *testing.T) {
	e := newWaitEnv(t)
	tid := e.ticket("Aufräumen", "pending", "")
	set := func() {
		e.exec(`UPDATE tickets SET status = 'pending', archived_at = NULL, wait_until = CURRENT_DATE + 3, wait_reason = 'x', wait_notified = CURRENT_DATE WHERE id = $1::uuid`, tid)
	}
	left := func() string {
		return e.id(`SELECT concat(wait_until, wait_reason, wait_notified) FROM tickets WHERE id = $1::uuid`, tid)
	}
	set()
	if left() == "" {
		t.Fatal("Termin nicht gesetzt")
	}
	e.exec(`UPDATE tickets SET status = 'in_progress' WHERE id = $1::uuid`, tid)
	if got := left(); got != "" {
		t.Errorf("nach Statuswechsel noch %q", got)
	}
}

func TestWaitWebRightsAndAgain(t *testing.T) {
	e := newWaitEnv(t)
	stranger := e.ticket("Fremd", "open", "")
	tid := e.ticket("Weiter warten", "open", e.boss)
	path := func(id string) string { return "/work/ticket/" + id + "/wait" }
	guest := &users.User{ID: e.user("wmx", "viewer", false), Role: "viewer"}
	if code, _ := e.form(guest, path(stranger), "wait_until="+waitDay(1)); code == 200 {
		t.Errorf("ohne Recht und unbeteiligt angenommen")
	}
	form := func(until, reason string) (int, map[string]any) {
		return e.form(e.bossU, path(tid), "wait_until="+until+"&wait_reason="+reason)
	}
	if code, m := form("", ""); code == 200 {
		t.Errorf("ohne Datum: %d %v", code, m)
	}
	if code, m := form(waitDay(-1), ""); code == 200 {
		t.Errorf("Vergangenheit: %d %v", code, m)
	}
	if code, m := form(waitDay(1), "Angebot"); code != 200 {
		t.Fatalf("warten: %d %v", code, m)
	}
	if s := e.status("tickets", tid); s != "pending" {
		t.Fatalf("Status %q", s)
	}
	if code, m := form(waitDay(14), "Angebot"); code != 200 {
		t.Fatalf("weiter warten: %d %v", code, m)
	}
	if got := e.waitOf("tickets", tid); got != waitDay(14)+"|Angebot" {
		t.Errorf("Wiedervorlage %q", got)
	}
}

func TestWaitNotifyOncePerDate(t *testing.T) {
	e := newWaitEnv(t)
	tid := e.ticket("Erinnern", "pending", e.worker)
	sent := func() string {
		return e.id(`SELECT count(*)::text FROM chat_messages WHERE body LIKE '%Wiedervorlage fällig%' AND body LIKE '%'||$1||'%'`, "Erinnern "+e.sfx)
	}
	e.exec(`UPDATE tickets SET wait_until = $2::date WHERE id = $1::uuid`, tid, waitDay(1))
	e.h.waitNotifyDue(e.ctx)
	if n := sent(); n != "0" {
		t.Fatalf("vor dem Termin %s", n)
	}
	e.exec(`UPDATE tickets SET wait_until = $2::date WHERE id = $1::uuid`, tid, waitDay(0))
	e.h.waitNotifyDue(e.ctx)
	e.h.waitNotifyDue(e.ctx)
	if n := sent(); n != "1" {
		t.Errorf("am Termin %s Hinweise, erwartet 1", n)
	}
	e.exec(`UPDATE tickets SET wait_until = $2::date WHERE id = $1::uuid`, tid, waitDay(-1))
	e.h.waitNotifyDue(e.ctx)
	if n := sent(); n != "2" {
		t.Errorf("neuer Termin: %s Hinweise, erwartet 2", n)
	}
}

func TestWaitRecipients(t *testing.T) {
	e := newWaitEnv(t)
	tid := e.ticket("Empfänger", "pending", e.worker)
	only := func(want string) {
		t.Helper()
		got, err := e.h.waitRecipients(e.ctx, "ticket", tid)
		e.must(err)
		if strings.Join(got, ",") != want {
			t.Errorf("Empfänger %v, erwartet %q", got, want)
		}
	}
	e.exec(`UPDATE tickets SET responsible_to = $2::uuid WHERE id = $1::uuid`, tid, e.boss)
	only(e.worker)
	e.exec(`UPDATE tickets SET assigned_to = NULL WHERE id = $1::uuid`, tid)
	only(e.boss)
	e.exec(`UPDATE tickets SET responsible_to = NULL WHERE id = $1::uuid`, tid)
	only("")
}

func TestWaitQueriesAndCalendarMove(t *testing.T) {
	e := newWaitEnv(t)
	tid := e.ticket("Alt", "pending", e.worker)
	e.exec(`UPDATE tickets SET due_date = '2020-01-01' WHERE id = $1::uuid`, tid)
	count := func(cond string) string {
		return e.id(`SELECT count(*)::text FROM tickets r WHERE r.id = $1::uuid AND `+cond, tid)
	}
	if count(`r.due_date < CURRENT_DATE AND `+sqlNotWaiting("r")) != "0" {
		t.Error("wartend zählt als überfällig")
	}
	e.exec(`UPDATE tickets SET wait_until = CURRENT_DATE - 5 WHERE id = $1::uuid`, tid)
	day := e.id(`SELECT to_char(`+sqlPlanDay("r", "r.due_date")+`, 'YYYY-MM-DD') FROM tickets r WHERE r.id = $1::uuid`, tid)
	if day != waitDay(0) {
		t.Errorf("Plantag %s, erwartet heute", day)
	}
	waitDue := 0
	req := withUser(httptest.NewRequest("GET", "/tickets?chip=waitdue", nil), e.bossU)
	for _, c := range e.h.workOpenCards(req, workKinds["ticket"]) {
		if c.ID == tid && chipMatch("waitdue", c) {
			waitDue++
		}
		if c.ID == tid && c.Overdue {
			t.Error("Wartender ist überfällig")
		}
	}
	if waitDue != 1 {
		t.Error("Filter Wiedervorlage fällig findet den Vorgang nicht")
	}
	// im Kalender verschieben ändert die Wiedervorlage, nicht die Fälligkeit
	handled, err := e.h.moveWaitDate(e.ctx, "ticket", tid, time.Now().AddDate(0, 0, 3), e.boss, duedate.Answer{Keep: true})
	if !handled || err != nil {
		t.Fatalf("verschieben: %v %v", handled, err)
	}
	if got := e.waitOf("tickets", tid); got != waitDay(3)+"|" {
		t.Errorf("Wiedervorlage %q", got)
	}
	if due := e.id(`SELECT to_char(due_date,'YYYY-MM-DD') FROM tickets WHERE id = $1::uuid`, tid); due != "2020-01-01" {
		t.Errorf("Fälligkeit geändert: %s", due)
	}
}

func TestWaitJobSkippedWhenLocked(t *testing.T) {
	e := newWaitEnv(t)
	tid := e.ticket("Gesperrt", "pending", e.worker)
	e.exec(`UPDATE tickets SET wait_until = $2::date WHERE id = $1::uuid`, tid, waitDay(0))
	e.h.mlock.mu.Lock()
	e.h.mlock.locked = true
	e.h.mlock.mu.Unlock()
	e.h.waitTick(e.ctx)
	if got := e.id(`SELECT COALESCE(wait_notified::text,'') FROM tickets WHERE id = $1::uuid`, tid); got != "" {
		t.Errorf("trotz Sperre benachrichtigt: %s", got)
	}
}

// „Warten“ am Leitstand setzt die Wiedervorlage und lässt die Fälligkeit stehen.
func TestWaitLeitstandKeepsDue(t *testing.T) {
	e := newWaitEnv(t)
	tid := e.ticket("Leitstand", "open", e.worker)
	e.exec(`UPDATE tickets SET due_date = '2026-01-10' WHERE id = $1::uuid`, tid)
	until := localDate(time.Now()).AddDate(0, 0, 5)
	r := withUser(httptest.NewRequest("POST", "/global/actions", nil), e.bossU)
	e.must(e.h.applyGlobalBoardAction(r, GlobalBoardActionInput{Type: "ticket", ID: tid, Action: "wait", Comment: "Teil\nfehlt"}, e.boss, &until))
	if got := e.waitOf("tickets", tid); got != waitDay(5)+"|Teil fehlt" {
		t.Errorf("Wiedervorlage %q", got)
	}
	if due := e.id(`SELECT to_char(due_date,'YYYY-MM-DD') FROM tickets WHERE id = $1::uuid`, tid); due != "2026-01-10" {
		t.Errorf("Fälligkeit geändert: %s", due)
	}
}

// Schnittstelle: Datum freiwillig, ein falsches wird abgelehnt.
func TestWaitRESTOptional(t *testing.T) {
	e := newWaitEnv(t)
	tid := e.ticket("REST", "open", "")
	api := chi.NewRouter()
	api.Post("/{id}/status", tickets.NewHandler(e.h.tickets).UpdateStatus)
	send := func(body string) int {
		req := httptest.NewRequest("POST", "/"+tid+"/status", strings.NewReader(body))
		req = req.WithContext(context.WithValue(req.Context(), middleware.UserIDKey, e.boss))
		rec := httptest.NewRecorder()
		api.ServeHTTP(rec, req)
		return rec.Code
	}
	day := waitWorkday(e, 2) // die Schnittstelle fragt bei freien Tagen (Neujahr) nach
	if code := send(`{"status":"pending","wait_until":"2000-01-01"}`); code != 400 || e.status("tickets", tid) != "open" {
		t.Errorf("Vergangenheit: %d %s", code, e.status("tickets", tid))
	}
	if code := send(`{"status":"pending"}`); code != 200 || e.waitOf("tickets", tid) != "|" {
		t.Errorf("ohne Datum: %d %q", code, e.waitOf("tickets", tid))
	}
	if code := send(`{"status":"pending","wait_until":"` + day + `","wait_reason":"Rückruf"}`); code != 200 || e.waitOf("tickets", tid) != day+"|Rückruf" {
		t.Errorf("mit Datum: %d %q", code, e.waitOf("tickets", tid))
	}
}
