//go:build integration

// Rückbuchen von Reservierungen während einer Inventur (0.82.103, Migration 250) über alle Wege der
// Anwender: abgelehnt mit dem Text des Auslösers und 409, nie mit „SQLSTATE“; danach geht es.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run ReservationReturnWays ./internal/web/
package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"pdh/pkg/testdb"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/golang-jwt/jwt/v5"

	"pdh/internal/core/synclink"
	"pdh/internal/core/users"
	"pdh/internal/modules/faults"
	"pdh/internal/modules/inventory"
	"pdh/internal/modules/maintenance"
	"pdh/internal/modules/tasks"
	"pdh/internal/modules/tickets"
)

// rrEnv: Vorgänge aller Arten mit je einer Reservierung an einem gezählten Ort.
type rrEnv struct {
	*srEnv
	rt         *chi.Mux
	uid        string
	part, node string
	taskRepo   *tasks.Repository
	faultRepo  *faults.Repository
	ticketRepo *tickets.Repository
}

func newRREnv(t *testing.T) *rrEnv {
	e := &rrEnv{srEnv: newSREnv(t), rt: chi.NewRouter()}
	h := e.h
	h.users = users.NewService(users.NewRepository(e.pool), "test-secret", 1)
	e.faultRepo, e.ticketRepo, e.taskRepo = faults.NewRepository(e.pool), tickets.NewRepository(e.pool), tasks.NewRepository(e.pool)
	h.faults, h.tickets, h.tasks = faults.NewService(e.faultRepo, nil), tickets.NewService(e.ticketRepo), tasks.NewService(e.taskRepo)
	h.maint = maintenance.NewService(maintenance.NewRepository(e.pool))
	fh, th, kh, mh := faults.NewHandler(h.faults), tickets.NewHandler(h.tickets), tasks.NewHandler(h.tasks), maintenance.NewHandler(h.maint)
	fh.PendingPartAllowed, th.PendingPartAllowed = h.MaterialAllowed("fault"), h.MaterialAllowed("ticket") // wie in main.go
	kh.PendingPartAllowed, mh.PendingPartAllowed = h.MaterialAllowed("task"), h.MaterialAllowed("maintenance")
	e.rt.Mount("/api/v1/faults", fh.Routes("test-secret"))
	e.rt.Mount("/api/v1/tickets", th.Routes("test-secret"))
	e.rt.Mount("/api/v1/tasks", kh.Routes("test-secret"))
	e.rt.Mount("/api/v1/maintenance", mh.Routes("test-secret"))
	e.rt.Post("/reservations/{kind}/{ref}/{id}/return", h.ReservationReturnWeb)
	e.rt.Post("/maintenance/tasks/{id}/delete-web", h.MaintenanceTaskDeleteWeb)
	e.rt.Post("/records/{refType}/{id}/archive", h.RecordArchiveWeb)
	e.uid = e.person("rrws", "inventory.book", "faults.edit", "tickets.edit", "tasks.edit", "maintenance.edit", "maintenance.admin")
	e.node, e.part = e.srEnv.node("RR-Fach ", "lagerort", "", ""), e.srEnv.part("RR-P ", "")
	e.stock(e.part, e.node, 100)
	e.warm()
	return e
}

// record: offener Vorgang mit einer Reservierung von 1.
func (e *rrEnv) record(kind string) (id, res string) {
	e.t.Helper()
	ctx := context.Background()
	table := map[string]string{"fault": "faults", "ticket": "tickets", "task": "tasks", "maintenance_task": "maintenance_tasks"}[kind]
	q := map[string]string{
		"fault":  `INSERT INTO faults (title, description, severity, status, created_by) VALUES ('RR', '', 'medium', 'detected', $1::uuid) RETURNING id::text`,
		"ticket": `INSERT INTO tickets (title, description, created_by) VALUES ('RR', '', $1::uuid) RETURNING id::text`,
		"task":   `INSERT INTO tasks (title, description, priority, status, created_by) VALUES ('RR', 'x', 'medium', 'open', $1::uuid) RETURNING id::text`,
		"maintenance_task": `INSERT INTO maintenance_tasks (title, type, priority, status, due_date, created_by, infrastructure_id)
			VALUES ('RR', 'preventive', 'medium', 'open', NOW(), $1::uuid, $2::uuid) RETURNING id::text`}[kind]
	args := []any{e.uid}
	if kind == "maintenance_task" {
		args = append(args, e.plant("RR-Anlage ", ""))
	}
	e.must(e.pool.QueryRow(ctx, q, args...).Scan(&id))
	e.t.Cleanup(func() { // vor Inventur, Teil und Person
		bg := context.Background()
		col := kind + "_id"
		if kind == "maintenance_task" {
			col = "task_id"
		}
		_, _ = e.pool.Exec(bg, `UPDATE `+kind+`_pending_parts SET reserved = false WHERE `+col+` = $1::uuid`, id)
		_ = testdb.PurgeStock(bg, e.pool, testdb.Scope{Parts: []string{e.part}})
		_, _ = e.pool.Exec(bg, `DELETE FROM record_history WHERE ref_id = $1::uuid`, id)
		_, _ = e.pool.Exec(bg, `DELETE FROM `+table+` WHERE id = $1::uuid`, id)
	})
	res, err := e.h.inv.Reserve(ctx, kind, id, e.part, e.node, 1, e.uid)
	e.must(err)
	return id, res
}

func (e *rrEnv) send(method, path string) *httptest.ResponseRecorder {
	e.t.Helper()
	var form url.Values
	if method == "POST" {
		form = url.Values{}
	}
	r := e.req(method, path, e.uid, form)
	if strings.HasSuffix(path, "/return") { // JSON, ohne Menge = alles
		r = httptest.NewRequest(method, path, nil).WithContext(r.Context())
	}
	tok, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"sub": e.uid, "iat": time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix()}).SignedString([]byte("test-secret"))
	e.must(err)
	r.AddCookie(&http.Cookie{Name: "pdh_token", Value: tok})
	w := httptest.NewRecorder()
	e.rt.ServeHTTP(w, r)
	return w
}

func (e *rrEnv) qty() float64 {
	e.t.Helper()
	var q float64
	e.must(e.pool.QueryRow(context.Background(), `SELECT qty::float8 FROM spare_part_stock WHERE part_id = $1::uuid AND storage_node_id = $2::uuid`, e.part, e.node).Scan(&q))
	return q
}

func TestReservationReturnWays(t *testing.T) {
	e := newRREnv(t)
	ctx := context.Background()
	viaHTTP := func(method, path string) func() error {
		return func() error {
			w := e.send(method, path)
			if w.Code < 400 {
				return nil
			}
			return fmt.Errorf("HTTP %d %s", w.Code, w.Body.String())
		}
	}
	type way struct {
		name string
		http bool
		do   func() error
	}
	var ways []way
	add := func(name, kind string, http bool, do func(id, res string) func() error) {
		id, res := e.record(kind)
		ways = append(ways, way{name, http, do(id, res)})
	}
	for _, k := range []struct{ kind, api string }{{"fault", "/api/v1/faults/"}, {"ticket", "/api/v1/tickets/"}, {"task", "/api/v1/tasks/"}, {"maintenance_task", "/api/v1/maintenance/tasks/"}} {
		add("Zurückbuchen "+k.kind, k.kind, true, func(id, res string) func() error {
			return viaHTTP("POST", "/reservations/"+k.kind+"/"+id+"/"+res+"/return")
		})
		add("aus der Merkliste entfernen "+k.kind, k.kind, true, func(id, res string) func() error {
			return viaHTTP("DELETE", k.api+id+"/pending-parts/"+res)
		})
	}
	add("Aufgabe löschen", "task", true, func(id, _ string) func() error { return viaHTTP("DELETE", "/api/v1/tasks/"+id) })
	add("Wartungsauftrag löschen", "maintenance_task", true, func(id, _ string) func() error {
		return viaHTTP("POST", "/maintenance/tasks/"+id+"/delete-web")
	})
	add("Störung ohne Material schließen", "fault", true, func(id, _ string) func() error { return viaHTTP("POST", "/records/fault/"+id+"/archive") })
	add("Ticket ohne Material schließen", "ticket", true, func(id, _ string) func() error { return viaHTTP("POST", "/records/ticket/"+id+"/archive") })
	discard := func(typ string) func(id, _ string) func() error {
		return func(id, _ string) func() error {
			return func() error {
				r := e.req("POST", "/global/board/action", e.uid, nil)
				return e.h.applyGlobalBoardAction(r, GlobalBoardActionInput{Type: typ, ID: id, Action: "discard", Comment: "x"}, e.uid, nil)
			}
		}
	}
	add("Leitstand: Störung verwerfen", "fault", false, discard("fault"))
	add("Leitstand: Ticket verwerfen", "ticket", false, discard("ticket"))
	add("Leitstand: Aufgabe verwerfen", "task", false, discard("task"))
	add("Leitstand: Wartung überspringen", "maintenance_task", false, discard("maintenance"))
	add("App-Anfrage: Ticket schließen", "ticket", false, func(id, _ string) func() error {
		return func() error {
			tx, err := e.pool.Begin(ctx)
			e.must(err)
			defer tx.Rollback(ctx)
			if err := e.h.tickets.CloseTx(ctx, tx, id, e.uid); err != nil {
				return err
			}
			return tx.Commit(ctx)
		}
	})

	before := e.qty()
	s, _, err := e.h.inv.CreateStocktake(ctx, &inventory.CreateStocktakeInput{FromNodeID: e.node, ToNodeID: e.node}, e.uid, stAllNodes)
	e.must(err)
	for _, w := range ways {
		err := w.do()
		if err == nil {
			t.Errorf("%s: während der Inventur gebucht", w.name)
			continue
		}
		msg := err.Error()
		if !strings.Contains(msg, "Am Lagerort „RR-Fach") || !strings.Contains(msg, "die Rückbuchung geht erst danach") || strings.Contains(msg, "SQLSTATE") || strings.Contains(msg, "ERROR") {
			t.Errorf("%s: %s", w.name, msg)
		}
		if w.http && !strings.HasPrefix(msg, "HTTP 409 ") {
			t.Errorf("%s: %s, erwartet 409", w.name, msg)
		}
	}
	if q := e.qty(); q != before {
		t.Errorf("Bestand während der Inventur %v, erwartet %v", q, before)
	}
	e.must(e.h.inv.CancelStocktake(ctx, s.ID, e.uid, "nur zum Testen angelegt", func(inventory.StocktakeCancelInfo) error { return nil }))
	for _, w := range ways {
		if err := w.do(); err != nil {
			t.Errorf("%s nach der Inventur: %v", w.name, err)
		}
	}
	if q, want := e.qty(), before+float64(len(ways)); q != want {
		t.Errorf("Bestand nach allen Rückbuchungen %v, erwartet %v", q, want)
	}
}

// Ein verknüpfter Vorgang mit Reservierung am gezählten Ort wird nicht mit abgeschlossen. Der
// auslösende Vorgang ist da schon erledigt – der Grund steht deshalb im Verlauf des verknüpften.
func TestReservationReturnLinked(t *testing.T) {
	e := newRREnv(t)
	ctx := context.Background()
	task, _ := e.record("task")
	fault, _ := e.record("fault")
	ticket, _ := e.record("ticket")
	s, _, err := e.h.inv.CreateStocktake(ctx, &inventory.CreateStocktakeInput{FromNodeID: e.node, ToNodeID: e.node}, e.uid, stAllNodes)
	e.must(err)
	link := synclink.New()
	get := func(id string) func(context.Context, string) (string, error) {
		return func(context.Context, string) (string, error) { return id, nil }
	}
	link.RegisterFault(e.faultRepo.SetStatusDirect, nil, get(ticket), get(task))
	link.RegisterTicket(e.ticketRepo.SetStatusDirect, nil, get(fault), get(task))
	link.RegisterTask(e.taskRepo.SetStatusDirect, nil, get(fault), get(ticket))
	link.OnFaultStatusChanged(ctx, fault, "resolved", e.uid)
	link.OnTaskStatusChanged(ctx, task, "resolved", e.uid)
	for _, x := range []struct{ kind, table, id string }{{"task", "tasks", task}, {"ticket", "tickets", ticket}, {"fault", "faults", fault}} {
		var status, note string
		e.must(e.pool.QueryRow(ctx, `SELECT status::text FROM `+x.table+` WHERE id = $1::uuid`, x.id).Scan(&status))
		err := e.pool.QueryRow(ctx, `SELECT message FROM record_history WHERE ref_type = $1 AND ref_id = $2::uuid AND action = 'still_open' LIMIT 1`, x.kind, x.id).Scan(&note)
		if status == "resolved" || err != nil || !strings.Contains(note, "läuft die Inventur") || strings.Contains(note, "SQLSTATE") {
			t.Errorf("%s: Status %s, Verlauf %q (%v)", x.kind, status, note, err)
		}
	}
	e.must(e.h.inv.CancelStocktake(ctx, s.ID, e.uid, "nur zum Testen angelegt", func(inventory.StocktakeCancelInfo) error { return nil }))
	link.OnFaultStatusChanged(ctx, fault, "resolved", e.uid)
	var n int
	e.must(e.pool.QueryRow(ctx, `SELECT COUNT(*) FROM tasks t, tickets k WHERE t.id = $1::uuid AND k.id = $2::uuid AND t.status = 'resolved' AND k.status = 'resolved'`, task, ticket).Scan(&n))
	if n != 1 {
		t.Error("nach der Inventur werden die verknüpften Vorgänge nicht mit abgeschlossen")
	}
	if err := e.taskRepo.SetStatusDirect(ctx, "keine-kennung", "resolved", e.uid); err == nil || errors.Is(err, context.Canceled) {
		t.Errorf("technischer Fehler: %v", err)
	}
}

// Die Zählliste zeigt, was am Lagerort reserviert ist – es ist schon abgebucht und wird nicht mitgezählt.
func TestReservationInCountList(t *testing.T) {
	e := newRREnv(t)
	x := &stWeb{srEnv: e.srEnv, rt: chi.NewRouter()}
	x.inRepoRoot()
	x.rt.Get("/inventory/stocktake", e.h.StocktakeListPage)
	x.rt.Get("/inventory/stocktake/{id}", e.h.StocktakePage)
	e.record("task")
	e.record("fault")
	s, _, err := e.h.inv.CreateStocktake(context.Background(), &inventory.CreateStocktakeInput{FromNodeID: e.node, ToNodeID: e.node}, e.uid, stAllNodes)
	e.must(err)
	const hint = "Reservierte Teile nicht mitzählen"
	if html := x.page(e.uid, "/inventory/stocktake", 200); !strings.Contains(html, hint) {
		t.Error("Übersicht ohne Hinweis")
	}
	if html := x.page(e.uid, "/inventory/stocktake/"+s.ID, 200); !strings.Contains(html, hint) || !strings.Contains(html, "reserviert: 2</small>") || !strings.Contains(html, `data-soll="98"`) {
		t.Error("Zählliste ohne Hinweis, reservierte Menge oder mit falschem Soll")
	}
	e.must(e.h.inv.CancelStocktake(context.Background(), s.ID, e.uid, "nur zum Testen angelegt", func(inventory.StocktakeCancelInfo) error { return nil }))
	if html := x.page(e.uid, "/inventory/stocktake/"+s.ID, 200); strings.Contains(html, "reserviert: 2</small>") { // heutige Reservierungen sagen nichts über damals
		t.Error("geschlossene Inventur zeigt heutige Reservierungen")
	}
	if items, err := e.h.inv.GetStocktakeItems(context.Background(), s.ID); err != nil || items[0].ReservedQty != 0 { // auch an der Schnittstelle
		t.Errorf("geschlossen: reserviert %v (%v)", items[0].ReservedQty, err)
	}
}
