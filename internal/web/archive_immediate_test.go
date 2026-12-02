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
	"github.com/jackc/pgx/v5/pgxpool"

	"pdh/internal/core/users"
	"pdh/internal/modules/faults"
	"pdh/internal/modules/tasks"
	"pdh/internal/modules/tickets"
)

// 0.82.102: Erledigen archiviert nicht mehr sofort – nur die Taste „Archivieren“
// (RecordArchiveWeb) und das Verwerfen im Leitstand archivieren weiter sofort.

type aiEnv struct {
	t    *testing.T
	ctx  context.Context
	pool *pgxpool.Pool
	h    *Handler
	uid  string
	sfx  string
}

func aiSetup(t *testing.T) *aiEnv {
	t.Helper()
	dsn := os.Getenv("PDH_TEST_DSN")
	if dsn == "" {
		t.Skip("PDH_TEST_DSN nicht gesetzt")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	e := &aiEnv{t: t, ctx: ctx, pool: pool, sfx: strings.ReplaceAll(time.Now().Format("150405.000000"), ".", "")}
	e.h = &Handler{db: pool, users: users.NewService(users.NewRepository(pool), "test-secret", 1),
		tickets: tickets.NewService(tickets.NewRepository(pool)),
		faults:  faults.NewService(faults.NewRepository(pool), nil),
		tasks:   tasks.NewService(tasks.NewRepository(pool))}
	e.uid = e.id(`INSERT INTO users (username, email, password_hash, first_name, last_name, role, department, phone)
		VALUES ($1::text, $1::text || '@x', 'x', 'Ida', 'Imarchiv', 'technician', 'Instandhaltung', '') RETURNING id::text`, "ai"+e.sfx)
	t.Cleanup(func() {
		bg := context.Background()
		for _, tbl := range []string{"tickets", "faults", "tasks"} {
			_, _ = pool.Exec(bg, `DELETE FROM record_history WHERE ref_id IN (SELECT id FROM `+tbl+` WHERE created_by = $1::uuid)`, e.uid)
		}
		_, _ = pool.Exec(bg, `DELETE FROM ticket_actions WHERE ticket_id IN (SELECT id FROM tickets WHERE created_by = $1::uuid)`, e.uid)
		_, _ = pool.Exec(bg, `DELETE FROM fault_actions WHERE fault_id IN (SELECT id FROM faults WHERE created_by = $1::uuid)`, e.uid)
		for _, tbl := range []string{"tickets", "faults", "tasks"} {
			_, _ = pool.Exec(bg, `DELETE FROM `+tbl+` WHERE created_by = $1::uuid`, e.uid)
		}
		_, _ = pool.Exec(bg, `DELETE FROM users WHERE id = $1::uuid`, e.uid)
	})
	return e
}

func (e *aiEnv) id(q string, args ...any) string {
	e.t.Helper()
	var s string
	if err := e.pool.QueryRow(e.ctx, q, args...).Scan(&s); err != nil {
		e.t.Fatal(err)
	}
	return s
}

func (e *aiEnv) record(table, status string) string {
	e.t.Helper()
	extra := map[string]string{"tickets": "priority", "faults": "severity", "tasks": "priority"}[table]
	return e.id(`INSERT INTO `+table+` (title, description, `+extra+`, status, created_by)
		VALUES ($1, '', 'medium', $2, $3::uuid) RETURNING id::text`, "Archiv "+table+" "+e.sfx, status, e.uid)
}

// state: Status, archiviert, Lösung.
func (e *aiEnv) state(table, id string) (st string, archived bool, res string) {
	e.t.Helper()
	if err := e.pool.QueryRow(e.ctx, `SELECT status::text, archived_at IS NOT NULL, COALESCE(resolution, '') FROM `+table+` WHERE id = $1::uuid`, id).
		Scan(&st, &archived, &res); err != nil {
		e.t.Fatal(err)
	}
	return
}

func (e *aiEnv) request(params map[string]string) *http.Request {
	req := httptest.NewRequest(http.MethodPost, "/", nil)
	rc := chi.NewRouteContext()
	for k, v := range params {
		rc.URLParams.Add(k, v)
	}
	ctx := context.WithValue(req.Context(), chi.RouteCtxKey, rc)
	ctx = context.WithValue(ctx, "user", &users.User{ID: e.uid, FirstName: "Ida", LastName: "Imarchiv", Role: "technician", Active: true})
	return req.WithContext(ctx)
}

func TestArchiveButtonArchives(t *testing.T) {
	e := aiSetup(t)
	for _, c := range []struct{ ref, table, open string }{{"ticket", "tickets", "open"}, {"fault", "faults", "detected"}} {
		// offen → erledigt und sofort archiviert
		open := e.record(c.table, c.open)
		w := httptest.NewRecorder()
		e.h.RecordArchiveWeb(w, e.request(map[string]string{"refType": c.ref, "id": open}))
		if w.Code != http.StatusOK {
			t.Fatalf("%s: Archivieren %d %s", c.ref, w.Code, w.Body.String())
		}
		if st, archived, _ := e.state(c.table, open); st != "resolved" || !archived {
			t.Fatalf("%s offen archivieren: %s archiviert %v", c.ref, st, archived)
		}
		// erledigt (nicht archiviert) → archiviert, Lösung bleibt
		done := e.record(c.table, c.open)
		if _, err := e.pool.Exec(e.ctx, `UPDATE `+c.table+` SET status = 'resolved', resolution = 'Kabel getauscht', resolved_at = now() - interval '2 days'
			WHERE id = $1::uuid`, done); err != nil {
			t.Fatal(err)
		}
		w = httptest.NewRecorder()
		e.h.RecordArchiveWeb(w, e.request(map[string]string{"refType": c.ref, "id": done}))
		if w.Code != http.StatusOK {
			t.Fatalf("%s: Archivieren erledigt %d %s", c.ref, w.Code, w.Body.String())
		}
		if st, archived, res := e.state(c.table, done); st != "resolved" || !archived || res != "Kabel getauscht" {
			t.Fatalf("%s erledigt archivieren: %s archiviert %v Lösung %q", c.ref, st, archived, res)
		}
	}
}

func TestDiscardArchives(t *testing.T) {
	e := aiSetup(t)
	r := e.request(nil)
	for _, c := range []struct{ typ, table, open string }{{"ticket", "tickets", "open"}, {"fault", "faults", "detected"}, {"task", "tasks", "open"}} {
		id := e.record(c.table, c.open)
		if err := e.h.applyGlobalBoardAction(r, GlobalBoardActionInput{Type: c.typ, ID: id, Action: "discard", Comment: "doppelt"}, e.uid, nil); err != nil {
			t.Fatalf("%s verwerfen: %v", c.typ, err)
		}
		if st, archived, _ := e.state(c.table, id); (st != "resolved" && st != "closed") || !archived {
			t.Fatalf("%s verworfen: %s archiviert %v", c.typ, st, archived)
		}
	}
}
