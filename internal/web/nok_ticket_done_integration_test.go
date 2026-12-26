//go:build integration

// nOK am Bauteil wird mit dem Ticket erledigt (Migration 493).
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run NokDone ./internal/web/
package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/archive"
	"pdh/internal/core/synclink"
	"pdh/internal/core/timecheck"
	"pdh/internal/modules/extsync"
	"pdh/internal/modules/tasks"
	"pdh/internal/modules/tickets"
)

type nokEnv struct {
	*matEnv
	kammer, chef string
	rt           http.Handler
	board        string
}

var nokSlot int

type nokState struct {
	NOK                          bool
	Cause, Last, OKBy, OKTicket  string
	OKSet                        bool
}

func newNokEnv(t *testing.T) *nokEnv {
	e := &nokEnv{matEnv: newMatEnv(t)}
	h := e.h
	h.tmpl = loadTestTemplates(t)
	e.kammer = e.plant("NOK-Kammer ", "")
	e.exec(`UPDATE infrastructure SET type = 'drying_chamber' WHERE id = $1::uuid`, e.kammer)
	e.chef = e.person("nokchef", "infrastructure.view", "infrastructure.edit", "tickets.view", "tickets.edit", "tickets.resolve", permWorkBoardMove)
	e.warm()
	e.board = e.id(`INSERT INTO plant_watch_boards (name, created_by) VALUES ('NOK-Board', $1::uuid) RETURNING id::text`, e.chef)
	e.exec(`INSERT INTO plant_watch_items (board_id, infrastructure_id) VALUES ($1::uuid, $2::uuid)`, e.board, e.kammer)
	rt := chi.NewRouter()
	rt.Use(h.authMiddleware)
	rt.Post("/complete/{type}/{id}", h.CompletionWeb)
	rt.Get("/complete/{type}/{id}", h.CompletionInfoWeb)
	rt.Post("/work/{kind}/{id}/move", h.WorkMoveWeb)
	rt.Post("/work/{kind}/move", h.WorkMoveBulkWeb)
	rt.Post("/tickets/{id}/resolve-web", h.TicketResolve)
	rt.Post("/tickets/{id}/status-web", h.TicketStatusWeb)
	rt.Post("/records/{refType}/{id}/archive", h.RecordArchiveWeb)
	rt.Post("/plant-watch/{id}/toggle", h.PlantWatchToggleWeb)
	rt.Post("/infrastructure/{id}/components/{kind}", h.ChamberSaveWeb)
	rt.Post("/infrastructure/{id}/components/{kind}/{pos}/confirm", h.ChamberConfirmWeb)
	e.rt = rt
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM plant_watch_boards WHERE id = $1::uuid`, e.board)
		_, _ = e.pool.Exec(bg, `DELETE FROM infra_components WHERE infrastructure_id = $1::uuid`, e.kammer)
		_, _ = e.pool.Exec(bg, `DELETE FROM record_history WHERE ref_id = $1::uuid OR ref_id IN (SELECT id FROM tickets WHERE infrastructure_id = $1::uuid)`, e.kammer)
		_, _ = e.pool.Exec(bg, `DELETE FROM tickets WHERE id IN (SELECT ticket_id FROM infra_nok_tickets WHERE infrastructure_id = $1::uuid)`, e.kammer)
	})
	return e
}

// part: Bauteil Motor pos anlegen und auf nOK setzen; liefert das Ticket.
func (e *nokEnv) part(pos int) string {
	e.t.Helper()
	e.exec(`INSERT INTO infra_components (infrastructure_id, kind, position) VALUES ($1::uuid, 'motor', $2)
		ON CONFLICT (infrastructure_id, kind, position) DO NOTHING`, e.kammer, pos)
	e.toggle(pos, false)
	return e.ticket(pos)
}

func (e *nokEnv) ticket(pos int) string {
	e.t.Helper()
	return e.id(`SELECT n.ticket_id::text FROM infra_nok_tickets n JOIN tickets t ON t.id = n.ticket_id
		WHERE n.infrastructure_id = $1::uuid AND n.kind = 'motor' AND n.position = $2 ORDER BY t.created_at DESC LIMIT 1`, e.kammer, pos)
}

func (e *nokEnv) form(uid, path string, f url.Values) *httptest.ResponseRecorder {
	r := mwReq(path, f)
	r.AddCookie(e.cookie(uid))
	return doReq(e.rt, r)
}

func (e *nokEnv) toggle(pos int, onlyOK bool) {
	e.t.Helper()
	f := url.Values{"infra": {e.kammer}, "kind": {"motor"}, "pos": {strconv.Itoa(pos)}}
	if onlyOK {
		f.Set("ok", "1")
		f.Set("ticket", e.ticket(pos))
	}
	if w := e.form(e.chef, "/plant-watch/"+e.board+"/toggle", f); w.Code != 200 {
		e.t.Fatalf("umschalten: %d %s %s", w.Code, w.Header().Get("Location"), w.Body.String())
	}
}

func (e *nokEnv) state(pos int) nokState {
	e.t.Helper()
	var s nokState
	if err := e.pool.QueryRow(context.Background(), `SELECT nok, cause, COALESCE(to_char(last_change, 'YYYY-MM-DD'), ''), COALESCE(ok_by::text, ''),
			COALESCE(ok_ticket_id::text, ''), ok_at IS NOT NULL
		FROM infra_components WHERE infrastructure_id = $1::uuid AND kind = 'motor' AND position = $2`, e.kammer, pos).
		Scan(&s.NOK, &s.Cause, &s.Last, &s.OKBy, &s.OKTicket, &s.OKSet); err != nil {
		e.t.Fatal(err)
	}
	return s
}

func (e *nokEnv) done(name string, pos int, tk, by string) {
	e.t.Helper()
	s := e.state(pos)
	if s.NOK || !s.OKSet || s.OKTicket != tk || s.OKBy != by {
		e.t.Errorf("%s: Bauteil nicht bestätigt: %+v (Ticket %s, Person %s)", name, s, tk, by)
	}
}

func (e *nokEnv) outcome(tk string) (out, by, cause string, done bool) {
	e.t.Helper()
	if err := e.pool.QueryRow(context.Background(), `SELECT outcome, COALESCE(done_by::text, ''), cause, done_at IS NOT NULL
		FROM infra_nok_tickets WHERE ticket_id = $1::uuid`, tk).Scan(&out, &by, &cause, &done); err != nil {
		e.t.Fatal(err)
	}
	return
}

func nokToday() string { return time.Now().In(timecheck.Location).Format("2006-01-02") }

func (e *nokEnv) assistant(tk, outcome string) {
	e.t.Helper()
	nokSlot++
	body := map[string]any{"minutes": 5, "comment": "fertig gemacht", "finish": true, "no_parts": true,
		"start": yesterdayAt(nokSlot%24, 0).Format("2006-01-02T15:04")}
	if outcome != "" {
		body["component_outcome"] = outcome
	}
	if w := matSend(e.rt, "", "POST", "/complete/ticket/"+tk, body, e.cookie(e.chef)); w.Code != 200 {
		e.t.Fatalf("Assistent: %d %s", w.Code, w.Body.String())
	}
}

// Jeder Weg, ein Ticket fertig zu melden, setzt das Bauteil auf OK.
func TestNokDoneWays(t *testing.T) {
	e := newNokEnv(t)
	ctx := context.Background()
	action := func(tk string) {
		if _, err := e.h.tickets.AddAction(ctx, tk, "gemacht", e.chef); err != nil {
			t.Fatal(err)
		}
	}
	ways := []struct {
		name string
		by   string // erwartete Person ("" = keine bekannt)
		run  func(tk string)
	}{
		{"Assistent", e.chef, func(tk string) { e.assistant(tk, "") }},
		{"Seite", e.chef, func(tk string) {
			action(tk)
			e.form(e.chef, "/tickets/"+tk+"/resolve-web", url.Values{"resolution": {"x"}, "no_parts_needed": {"on"}})
		}},
		{"Board", e.chef, func(tk string) {
			matSend(e.rt, "", "POST", "/work/ticket/"+tk+"/move", map[string]any{"status": workMoveDone}, e.cookie(e.chef))
		}},
		{"Sammelaktion", e.chef, func(tk string) {
			matSend(e.rt, "", "POST", "/work/ticket/move", map[string]any{"status": workMoveDone, "ids": []string{tk}}, e.cookie(e.chef))
		}},
		{"Schnittstelle Lösen", e.chef, func(tk string) {
			action(tk)
			e.want("API resolve", e.as(e.chef, "POST", "/api/v1/tickets/"+tk+"/resolve", map[string]any{"resolution": "x", "no_parts_needed": true}), 200, "resolved")
		}},
		{"Dienst (Leitstand, App, Terminal)", e.chef, func(tk string) {
			action(tk)
			if err := e.h.tickets.Resolve(ctx, tk, "x", "", e.chef, true); err != nil {
				t.Fatal(err)
			}
		}},
		{"Statusschreiben im Speicher", e.chef, func(tk string) {
			if err := tickets.NewRepository(e.pool).UpdateStatus(ctx, tk, tickets.StatusResolved, e.chef); err != nil {
				t.Fatal(err)
			}
		}},
		{"Schließen in Transaktion", e.chef, func(tk string) {
			tx, err := e.pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback(ctx)
			if err := e.h.tickets.CloseTx(ctx, tx, tk, e.chef); err != nil {
				t.Fatal(err)
			}
			if err := tx.Commit(ctx); err != nil {
				t.Fatal(err)
			}
		}},
		{"verknüpfter Vorgang", e.chef, func(tk string) {
			if err := tickets.NewRepository(e.pool).SetStatusDirect(ctx, tk, "resolved", e.chef); err != nil {
				t.Fatal(err)
			}
		}},
		{"Abgleich", e.admin, func(tk string) {
			if err := extsync.NewTicketTarget(e.pool, e.h.tickets).Apply(ctx, tk, map[string]string{"status": "resolved", "resolution": "fremd"}, nil, e.admin); err != nil {
				t.Fatal(err)
			}
		}},
		{"direkt in der Datenbank", "", func(tk string) {
			e.exec(`UPDATE tickets SET status = 'closed' WHERE id = $1::uuid`, tk)
		}},
	}
	for i, w := range ways {
		pos := i + 1
		tk := e.part(pos)
		e.exec(`UPDATE infra_components SET cause = 'Lagerschaden', last_change = '2020-01-01' WHERE infrastructure_id = $1::uuid AND position = $2`, e.kammer, pos)
		w.run(tk)
		s := e.state(pos)
		if s.NOK || !s.OKSet || s.OKTicket != tk {
			t.Errorf("%s: Bauteil bleibt rot oder ohne Bestätigung: %+v", w.name, s)
			continue
		}
		if w.by != "" && s.OKBy != w.by {
			t.Errorf("%s: bestätigt durch %q statt %q", w.name, s.OKBy, w.by)
		}
		if s.Cause != "" || s.Last != "2020-01-01" {
			t.Errorf("%s: Ursache/Wechsel: %+v", w.name, s)
		}
		out, _, cause, done := e.outcome(tk)
		if out != "repaired" || cause != "Lagerschaden" || !done {
			t.Errorf("%s: Meldung %q %q %v", w.name, out, cause, done)
		}
	}
	if n := e.count(`SELECT COUNT(*) FROM record_history WHERE ref_type = 'infrastructure' AND ref_id = $1::uuid AND message LIKE '%OK bestätigt (Ticket erledigt, repariert)%'`, e.kammer); n != len(ways) {
		t.Errorf("Historie: %d Einträge, erwartet %d", n, len(ways))
	}
}

func TestNokDoneReplacedReopenDiscard(t *testing.T) {
	e := newNokEnv(t)
	ctx := context.Background()
	old := `UPDATE infra_components SET cause = 'Wicklung', last_change = '2020-01-01' WHERE infrastructure_id = $1::uuid AND position = $2`

	// Getauscht im Assistenten: letzter Wechsel = heute.
	t1 := e.part(1)
	e.exec(old, e.kammer, 1)
	w := matSend(e.rt, "", "GET", "/complete/ticket/"+t1, nil, e.cookie(e.chef))
	var info struct {
		Data struct {
			Component string `json:"component"`
		} `json:"data"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &info)
	if info.Data.Component != "Motor 1" {
		t.Errorf("Assistent: Bauteil %q (%s)", info.Data.Component, w.Body.String())
	}
	e.assistant(t1, "replaced")
	e.done("getauscht", 1, t1, e.chef)
	if s := e.state(1); s.Last != nokToday() {
		t.Errorf("getauscht: letzter Wechsel %q", s.Last)
	}
	if out, by, cause, _ := e.outcome(t1); out != "replaced" || by != e.chef || cause != "Wicklung" {
		t.Errorf("getauscht: %q %q %q", out, by, cause)
	}

	// gelöst → geschlossen: Datum und Person der ersten Bestätigung bleiben.
	e.exec(`UPDATE infra_components SET ok_at = '2021-02-03 10:00+01' WHERE infrastructure_id = $1::uuid AND position = 1`, e.kammer)
	if err := tickets.NewRepository(e.pool).UpdateStatus(ctx, t1, tickets.StatusClosed, e.admin); err != nil {
		t.Fatal(err)
	}
	e.done("schließen", 1, t1, e.chef)
	if n := e.count(`SELECT COUNT(*) FROM infra_components WHERE infrastructure_id = $1::uuid AND position = 1 AND ok_at = '2021-02-03 10:00+01'`, e.kammer); n != 1 {
		t.Error("geschlossen hat das Bestätigungsdatum geändert")
	}

	// Wieder geöffnet (Zurückholen aus dem Archiv): wieder nOK, Ursache zurück.
	e.exec(`UPDATE tickets SET archived_at = now() WHERE id = $1::uuid`, t1)
	tx, err := e.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := archive.Reopen(ctx, tx, archive.ReopenInput{Kind: "ticket", ID: t1, Mode: archive.ModeOpen, Status: "open", Reason: "doch nicht", UserID: e.chef}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if s := e.state(1); !s.NOK || s.OKSet || s.OKTicket != "" || s.Cause != "Wicklung" {
		t.Errorf("wieder geöffnet: %+v", s)
	}
	if _, _, _, done := e.outcome(t1); done {
		t.Error("wieder geöffnet: Meldung noch erledigt")
	}

	// Altes Ticket wieder geöffnet, nachdem ein neueres die Stelle erledigt hat: nichts ändern.
	e.exec(`UPDATE tickets SET status = 'resolved' WHERE id = $1::uuid`, t1)
	e.toggle(1, false) // neue Meldung
	t2 := e.ticket(1)
	if t2 == t1 {
		t.Fatal("kein neues Ticket")
	}
	if s := e.state(1); !s.NOK || s.OKSet {
		t.Errorf("neu nOK: Bestätigung nicht entfernt: %+v", s)
	}
	// altes wieder auf und zu, während das neue offen ist: Bauteil bleibt rot
	e.exec(`UPDATE tickets SET status = 'open' WHERE id = $1::uuid`, t1)
	e.exec(`UPDATE tickets SET status = 'resolved' WHERE id = $1::uuid`, t1)
	if s := e.state(1); !s.NOK {
		t.Error("altes Ticket hat die neuere offene Meldung erledigt")
	}
	e.assistant(t2, "")
	e.done("neueres Ticket", 1, t2, e.chef)
	e.exec(`UPDATE tickets SET status = 'open' WHERE id = $1::uuid`, t1)
	if s := e.state(1); s.NOK {
		t.Error("altes Ticket wieder geöffnet macht das über ein neueres erledigte Bauteil rot")
	}

	// Von Hand bestätigt, dann Ticket erledigt und wieder geöffnet: der Handzustand gilt.
	t3 := e.part(3)
	e.toggle(3, false)
	if s := e.state(3); s.NOK || !s.OKSet || s.OKBy != e.chef || s.OKTicket != "" {
		t.Errorf("von Hand OK: %+v", s)
	}
	e.exec(`UPDATE tickets SET status = 'resolved' WHERE id = $1::uuid`, t3)
	e.exec(`UPDATE tickets SET status = 'open' WHERE id = $1::uuid`, t3)
	if s := e.state(3); s.NOK {
		t.Errorf("von Hand OK, Ticket wieder geöffnet: %+v", s)
	}

	// Verwerfen (Archivieren eines offenen Tickets, Leitstand): nichts ändert sich.
	t4 := e.part(4)
	if x := e.form(e.chef, "/records/ticket/"+t4+"/archive", url.Values{}); x.Code != 200 {
		t.Fatalf("archivieren: %d %s", x.Code, x.Body.String())
	}
	if s := e.state(4); !s.NOK || s.OKSet {
		t.Errorf("verworfen: %+v", s)
	}
	if out, _, _, done := e.outcome(t4); out != "discarded" || !done {
		t.Errorf("verworfen: %q %v", out, done)
	}
	t5 := e.part(5)
	if err := e.h.tickets.QuickResolve(ctx, t5, "Verworfen: x", "", e.chef, true); err != nil {
		t.Fatal(err)
	}
	if !e.state(5).NOK {
		t.Error("verworfen (Leitstand): Bauteil OK")
	}
}

// Sonderfälle: Bauteil gelöscht, keine Trockenkammer mehr, verschoben, Fehler am Bauteil.
func TestNokDoneEdges(t *testing.T) {
	e := newNokEnv(t)
	resolve := func(tk string) {
		t.Helper()
		e.exec(`UPDATE tickets SET status = 'resolved' WHERE id = $1::uuid`, tk)
		if n := e.count(`SELECT COUNT(*) FROM tickets WHERE id = $1::uuid AND status = 'resolved'`, tk); n != 1 {
			t.Fatal("Ticket nicht erledigt")
		}
	}
	t1 := e.part(1)
	e.exec(`DELETE FROM infra_components WHERE infrastructure_id = $1::uuid AND position = 1`, e.kammer)
	resolve(t1)

	t2 := e.part(2)
	e.exec(`UPDATE tickets SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, t2, e.plain)
	resolve(t2)
	if !e.state(2).NOK {
		t.Error("an fremde Anlage verschoben: Bauteil geändert")
	}

	t3 := e.part(3)
	e.exec(`UPDATE infrastructure SET type = 'building' WHERE id = $1::uuid`, e.kammer)
	resolve(t3)
	if !e.state(3).NOK {
		t.Error("keine Trockenkammer mehr: Bauteil geändert")
	}
	e.exec(`UPDATE infrastructure SET type = 'drying_chamber' WHERE id = $1::uuid`, e.kammer)

}

// Fehler am Bauteil: Ticket und Bauteil bleiben gemeinsam, wie sie waren (auch im Abgleich).
func TestNokDoneError(t *testing.T) {
	e := newNokEnv(t)
	ctx := context.Background()
	done := e.part(1)
	e.exec(`UPDATE tickets SET status = 'resolved' WHERE id = $1::uuid`, done)
	tk := e.part(2)
	name := "nok_fail_" + e.sfx
	e.exec(`CREATE FUNCTION ` + name + `() RETURNS trigger LANGUAGE plpgsql AS $f$ BEGIN RAISE EXCEPTION 'kaputt'; END $f$`)
	e.exec(`CREATE TRIGGER ` + name + ` BEFORE UPDATE ON infra_components FOR EACH ROW WHEN (NEW.infrastructure_id = '` + e.kammer + `') EXECUTE FUNCTION ` + name + `()`)
	defer e.exec(`DROP FUNCTION ` + name + `() CASCADE`)
	status := func(id string) string { return e.id(`SELECT status::text FROM tickets WHERE id = $1::uuid`, id) }
	if err := e.h.tickets.QuickResolve(ctx, tk, "x", "", e.chef, false); err == nil || status(tk) != "open" {
		t.Errorf("abschließen: %v, Status %s", err, status(tk))
	}
	if err := extsync.NewTicketTarget(e.pool, e.h.tickets).Apply(ctx, tk, map[string]string{"status": "resolved", "resolution": "fremd"}, nil, e.admin); err == nil || status(tk) != "open" {
		t.Errorf("Abgleich: %v, Status %s", err, status(tk))
	}
	if _, err := e.pool.Exec(ctx, `UPDATE tickets SET status = 'open' WHERE id = $1::uuid`, done); err == nil || status(done) != "resolved" {
		t.Errorf("wieder öffnen: %v, Status %s", err, status(done))
	}
	if _, _, _, d := e.outcome(tk); d || !e.state(2).NOK {
		t.Error("Meldung oder Bauteil trotz Fehler geändert")
	}
}

// Verwerfen über die verknüpfte Aufgabe lässt das Bauteil rot.
func TestNokDoneDiscardLinkedTask(t *testing.T) {
	e := newNokEnv(t)
	ctx := context.Background()
	svc := tasks.NewService(tasks.NewRepository(e.pool))
	link := synclink.New()
	tickets.SetLinker(link)
	tasks.SetLinker(link)
	t.Cleanup(func() { l := synclink.New(); tickets.SetLinker(l); tasks.SetLinker(l) })
	tk := e.part(1)
	task := e.id(`INSERT INTO tasks (title, created_by, linked_ticket_id) VALUES ('NOK-Aufgabe', $1::uuid, $2::uuid) RETURNING id::text`, e.chef, tk)
	t.Cleanup(func() { e.exec(`DELETE FROM tasks WHERE id = $1::uuid`, task) })
	if err := svc.Discard(ctx, task, e.chef); err != nil {
		t.Fatal(err)
	}
	if st := e.id(`SELECT status::text FROM tickets WHERE id = $1::uuid`, tk); st != "closed" {
		t.Fatalf("verknüpftes Ticket: %s", st)
	}
	if s := e.state(1); !s.NOK || s.OKSet {
		t.Errorf("verworfene Aufgabe: %+v", s)
	}
	if out, _, _, _ := e.outcome(tk); out != "discarded" {
		t.Errorf("Meldung: %q", out)
	}
}

// Angaben eines früheren Abschlusses derselben Transaktion gelten nicht für den nächsten.
func TestNokDoneNoStaleChoice(t *testing.T) {
	e := newNokEnv(t)
	ctx := context.Background()
	tk := e.part(1)
	tx, err := e.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SELECT set_config('pdh.nok_outcome', 'replaced', true), set_config('pdh.nok_discard', '1', true)`); err != nil {
		t.Fatal(err)
	}
	if err := e.h.tickets.CloseTx(ctx, tx, tk, e.chef); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if out, _, _, _ := e.outcome(tk); out != "repaired" || e.state(1).NOK {
		t.Errorf("alte Angaben übernommen: %q %+v", out, e.state(1))
	}
}

// Bestätigen nur für das Ticket, das die Person gesehen hat; nie auf ein altes zurückfallen.
func TestNokDoneStaleConfirm(t *testing.T) {
	e := newNokEnv(t)
	ctx := context.Background()
	red := func() {
		e.exec(`UPDATE infra_components SET nok = true, ok_at = NULL, ok_by = NULL, ok_ticket_id = NULL WHERE infrastructure_id = $1::uuid AND position = 1`, e.kammer)
	}
	hint := func() string {
		g, _ := e.h.chamberGroups(ctx, e.kammer)
		return g[0].Slots[0].DoneTicketID
	}
	confirm := func(tk string) int {
		return e.form(e.chef, "/plant-watch/"+e.board+"/toggle",
			url.Values{"infra": {e.kammer}, "kind": {"motor"}, "pos": {"1"}, "ok": {"1"}, "ticket": {tk}}).Code
	}
	old := e.part(1)
	e.exec(`UPDATE infra_components SET cause = 'erste' WHERE infrastructure_id = $1::uuid`, e.kammer)
	e.exec(`UPDATE tickets SET status = 'resolved' WHERE id = $1::uuid`, old)
	red()
	if hint() != old {
		t.Fatal("Hinweis fehlt")
	}
	// erneut nOK gemeldet, Klick im alten Fenster
	e.toggle(1, false)
	e.toggle(1, false)
	second := e.ticket(1)
	if second == old {
		t.Fatal("kein neues Ticket")
	}
	if code := confirm(old); code != http.StatusConflict || !e.state(1).NOK {
		t.Errorf("altes Fenster, neue Meldung offen: %d %+v", code, e.state(1))
	}
	x := e.form(e.chef, "/infrastructure/"+e.kammer+"/components/motor/1/confirm", url.Values{"ticket": {old}})
	if !e.state(1).NOK || !strings.Contains(x.Header().Get("Location"), "err=") {
		t.Errorf("Reiter, altes Fenster: %d %s", x.Code, x.Header().Get("Location"))
	}
	// neueste Meldung verworfen: kein Rückfall auf die alte
	if err := e.h.tickets.QuickResolve(ctx, second, "Verworfen: x", "", e.chef, true); err != nil {
		t.Fatal(err)
	}
	if h := hint(); h != "" {
		t.Errorf("verworfen: Hinweis auf %s", h)
	}
	if code := confirm(old); code != http.StatusConflict || !e.state(1).NOK {
		t.Errorf("verworfen: %d %+v", code, e.state(1))
	}
	// von Hand OK: verknüpft weder das verworfene noch das alte Ticket, alte Ursache bleibt
	e.toggle(1, false)
	if s := e.state(1); s.NOK || s.OKTicket != "" {
		t.Errorf("von Hand nach verworfen: %+v", s)
	}
	if _, _, cause, _ := e.outcome(old); cause != "erste" {
		t.Errorf("Ursache des alten Tickets: %q", cause)
	}
	// neueste Meldung gelöscht: ebenfalls kein Rückfall
	red()
	e.exec(`DELETE FROM tickets WHERE id = $1::uuid`, second)
	if h := hint(); h != "" {
		t.Errorf("gelöscht: Hinweis auf %s", h)
	}
	// eine vorhandene Ursache wird beim Bestätigen nie überschrieben
	third := e.part(2)
	e.exec(`UPDATE tickets SET status = 'resolved' WHERE id = $1::uuid`, third)
	e.exec(`UPDATE infra_nok_tickets SET cause = 'bleibt' WHERE ticket_id = $1::uuid`, third)
	e.exec(`UPDATE infra_components SET nok = true, cause = 'neu', ok_at = NULL, ok_by = NULL, ok_ticket_id = NULL WHERE infrastructure_id = $1::uuid AND position = 2`, e.kammer)
	e.toggle(2, true)
	if _, _, cause, _ := e.outcome(third); cause != "bleibt" || e.state(2).NOK {
		t.Errorf("Ursache: %q %+v", cause, e.state(2))
	}
}

// Ohne Sicht auf das Ticket weder Hinweis noch Knopf; der normale Klick bleibt.
func TestNokDoneNoSight(t *testing.T) {
	e := newNokEnv(t)
	ctx := context.Background()
	tk := e.part(1)
	e.exec(`UPDATE tickets SET status = 'resolved' WHERE id = $1::uuid`, tk)
	e.exec(`UPDATE infra_components SET nok = true, ok_at = NULL, ok_by = NULL, ok_ticket_id = NULL WHERE infrastructure_id = $1::uuid`, e.kammer)
	viewer := e.person("nokblind", "infrastructure.view")
	e.exec(`INSERT INTO plant_watch_access (board_id, user_id) VALUES ($1::uuid, $2::uuid)`, e.board, viewer)
	e.warm()
	const hint = "Ticket erledigt, bitte bestätigen"
	widget := func(uid string) bool {
		v, err := loadPlantWatch(e.h, ctx, uid, WidgetInstance{Config: map[string]string{"board": e.board}}, func(string) bool { return true })
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range v.(watchWidget).Cards {
			for _, g := range c.Chamber {
				for _, s := range g.Slots {
					if s.Waiting {
						return true
					}
				}
			}
		}
		return false
	}
	if !widget(e.chef) || widget(viewer) {
		t.Errorf("Widget: Hinweis chef=%v viewer=%v", widget(e.chef), widget(viewer))
	}
	f := url.Values{"infra": {e.kammer}, "kind": {"motor"}, "pos": {"1"}, "ok": {"1"}, "ticket": {tk}}
	if w := e.form(viewer, "/plant-watch/"+e.board+"/toggle", f); w.Code != http.StatusForbidden || !e.state(1).NOK {
		t.Errorf("Bestätigen ohne Ticket-Sicht: %d", w.Code)
	}
	f.Del("ok")
	f.Del("ticket")
	w := e.form(viewer, "/plant-watch/"+e.board+"/toggle", f)
	if w.Code != 200 || strings.Contains(w.Body.String(), hint) || e.state(1).NOK {
		t.Errorf("normaler Klick: %d %+v", w.Code, e.state(1))
	}
}

// Mit der echten Rolle admin: Assistent und Übersicht.
func TestNokDoneAdminRole(t *testing.T) {
	e := newNokEnv(t)
	adm := e.user("nokadmin", "admin", false)
	e.warm()
	e.chef = adm
	tk := e.part(1)
	e.assistant(tk, "replaced")
	e.done("Admin", 1, tk, adm)
	if w := e.form(adm, "/plant-watch/"+e.board+"/toggle", url.Values{"infra": {e.kammer}, "kind": {"motor"}, "pos": {"1"}, "ok": {"1"}}); w.Code != 200 || !strings.Contains(w.Body.String(), "OK bestätigt am ") {
		t.Errorf("Admin-Übersicht: %d %s %.300s", w.Code, w.Header().Get("Location"), w.Body.String())
	}
}

// Bestand, Bestätigen, Anzeige mit Sicht auf das Ticket, veraltetes Formular.
func TestNokDoneConfirmAndShow(t *testing.T) {
	e := newNokEnv(t)
	ctx := context.Background()
	t1 := e.part(1)
	// Bestand: Ticket erledigt, Bauteil rot (ohne Auslöser).
	e.exec(`UPDATE tickets SET status = 'resolved' WHERE id = $1::uuid`, t1)
	e.exec(`UPDATE infra_components SET nok = true, ok_at = NULL, ok_by = NULL, ok_ticket_id = NULL, cause = 'alt' WHERE infrastructure_id = $1::uuid`, e.kammer)
	slot := func() chamberSlot {
		g, _ := e.h.chamberGroups(ctx, e.kammer)
		return g[0].Slots[0]
	}
	if s := slot(); s.DoneTicketID != t1 {
		t.Fatalf("Hinweis fehlt: %+v", s)
	}
	body := e.form(e.chef, "/plant-watch/"+e.board+"/toggle", url.Values{"infra": {e.kammer}, "kind": {"motor"}, "pos": {"1"}, "ok": {"1"}, "ticket": {t1}}).Body.String()
	e.done("Knopf in der Übersicht", 1, t1, e.chef)
	if e.state(1).Cause != "" {
		t.Error("Ursache bleibt stehen")
	}
	if !strings.Contains(body, "OK bestätigt am ") {
		t.Error("Übersicht: Tooltip ohne Bestätigung")
	}
	e.toggle(1, true) // zweiter Klick schaltet nicht zurück
	if e.state(1).NOK {
		t.Error("zweites Bestätigen schaltet auf nOK")
	}
	// Ohne Ticket-Recht keine Nummer und kein Link.
	viewer := e.person("nokview", "infrastructure.view")
	e.warm()
	number := vorgNr("ticket", e.count(`SELECT number FROM tickets WHERE id = $1::uuid`, t1))
	w := e.form(viewer, "/plant-watch/"+e.board+"/toggle", url.Values{"infra": {e.kammer}, "kind": {"motor"}, "pos": {"1"}, "ok": {"1"}})
	if w.Code == 200 && (strings.Contains(w.Body.String(), number) || strings.Contains(w.Body.String(), t1)) {
		t.Errorf("Ticket %s ohne Recht sichtbar", number)
	}

	// Reiter „Bauteile“: Knopf dort.
	t2 := e.part(2)
	e.exec(`UPDATE tickets SET status = 'resolved' WHERE id = $1::uuid`, t2)
	e.exec(`UPDATE infra_components SET nok = true, ok_at = NULL, ok_by = NULL, ok_ticket_id = NULL WHERE infrastructure_id = $1::uuid AND position = 2`, e.kammer)
	if x := e.form(e.chef, "/infrastructure/"+e.kammer+"/components/motor/2/confirm", url.Values{"ticket": {t2}}); x.Code != http.StatusSeeOther {
		t.Fatalf("bestätigen: %d %s", x.Code, x.Body.String())
	}
	e.done("Knopf im Reiter", 2, t2, e.chef)
	nobody := e.person("noknobody")
	e.warm()
	if x := e.form(nobody, "/infrastructure/"+e.kammer+"/components/motor/2/confirm", url.Values{}); x.Code != http.StatusForbidden {
		t.Errorf("bestätigen ohne Recht: %d", x.Code)
	}

	// Veraltetes Formular (zeigt noch nOK) legt nach dem Erledigen kein neues Ticket an.
	t3 := e.part(3)
	e.assistant(t3, "replaced")
	f := url.Values{}
	for p, nok := range map[string]string{"1": "", "2": "", "3": "1"} {
		f.Set("was_nok_"+p, nok)
		f.Set("nok_"+p, nok)
		f.Set("was_last_"+p, "")
		f.Set("last_"+p, "")
		f.Set("was_cause_"+p, "")
		f.Set("cause_"+p, "")
	}
	if x := e.form(e.chef, "/infrastructure/"+e.kammer+"/components/motor", f); x.Code != http.StatusSeeOther {
		t.Fatalf("speichern: %d", x.Code)
	}
	e.done("veraltetes Formular", 3, t3, e.chef)
	if e.state(3).Last != nokToday() {
		t.Error("veraltetes Formular hat den letzten Wechsel zurückgesetzt")
	}

	// Von Hand im Formular auf OK: Bestätigung mit Person.
	e.part(4)
	f = url.Values{"was_nok_4": {"1"}}
	if x := e.form(e.chef, "/infrastructure/"+e.kammer+"/components/motor", f); x.Code != http.StatusSeeOther {
		t.Fatalf("speichern: %d", x.Code)
	}
	if s := e.state(4); s.NOK || !s.OKSet || s.OKBy != e.chef || s.OKTicket != "" {
		t.Errorf("Formular OK: %+v", s)
	}
}

// Gleichzeitig abschließen und umschalten: keine Verklemmung.
func TestNokDoneConcurrent(t *testing.T) {
	e := newNokEnv(t)
	ctx := context.Background()
	for i := 0; i < 15; i++ {
		tk := e.part(1)
		var wg sync.WaitGroup
		var rerr error
		var code int
		var text string
		wg.Add(2)
		go func() {
			defer wg.Done()
			rerr = e.h.tickets.QuickResolve(ctx, tk, "x", "", e.chef, false)
		}()
		go func() {
			defer wg.Done()
			w := e.form(e.chef, "/plant-watch/"+e.board+"/toggle", url.Values{"infra": {e.kammer}, "kind": {"motor"}, "pos": {"1"}})
			code, text = w.Code, w.Body.String()
		}()
		wg.Wait()
		if rerr != nil || code != 200 {
			t.Fatalf("Runde %d: %v / %d %.200s", i, rerr, code, text)
		}
		e.exec(`UPDATE tickets SET status = 'closed' WHERE infrastructure_id = $1::uuid`, e.kammer)
		if e.state(1).NOK {
			e.toggle(1, true)
		}
	}
}
