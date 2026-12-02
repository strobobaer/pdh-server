package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"pdh/internal/core/recmove"
	"pdh/internal/core/users"
	"pdh/internal/modules/faults"
	"pdh/internal/modules/tickets"
)

const movedTestUser = "00000000-0000-4000-8000-00000000d0d1" // Systembenutzer (Migration 072)

func movedConvert(t *testing.T, pool *pgxpool.Pool, from, id, to string) string {
	t.Helper()
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	res, err := recmove.Convert(ctx, tx, recmove.Request{FromKind: from, FromID: id, ToKind: to, ActorID: movedTestUser})
	if err != nil || res.Blocked != "" {
		t.Fatalf("Umwandeln %s → %s: %v %q", from, to, err, res.Blocked)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	return res.NewID
}

func movedRequest(path, id string) *http.Request {
	r := httptest.NewRequest(http.MethodGet, path, nil)
	rc := chi.NewRouteContext()
	rc.URLParams.Add("id", id)
	rc.URLParams.Add("kind", "ticket")
	c := context.WithValue(r.Context(), chi.RouteCtxKey, rc)
	c = context.WithValue(c, "user", &users.User{ID: movedTestUser, Role: "admin"})
	return r.WithContext(c)
}

func TestMovedRecordRedirects(t *testing.T) {
	pool := dataNetTestPool(t)
	ctx := context.Background()
	var tid string
	if err := pool.QueryRow(ctx, `INSERT INTO tickets (title, created_by) VALUES ('Weiterleitung', $1::uuid) RETURNING id::text`, movedTestUser).Scan(&tid); err != nil {
		t.Fatal(err)
	}
	fid := movedConvert(t, pool, "ticket", tid, "fault")
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM faults WHERE id = $1::uuid`, fid)
		_, _ = pool.Exec(context.Background(), `DELETE FROM record_moved WHERE old_id = $1::uuid OR new_id = $2::uuid`, tid, fid)
	})
	allow := map[string]bool{"faults.view": true, "tickets.view": true}
	h := &Handler{db: pool, tickets: tickets.NewService(tickets.NewRepository(pool)), faults: faults.NewService(faults.NewRepository(pool), nil)}
	h.hasPermHook = func(_ *http.Request, p string) bool { return allow[p] }

	get := func(fn http.HandlerFunc, path, id string) (int, string) {
		rr := httptest.NewRecorder()
		fn(rr, movedRequest(path, id))
		return rr.Code, rr.Header().Get("Location")
	}

	if code, loc := get(h.TicketDetail, "/tickets/"+tid, tid); code != http.StatusFound || loc != "/faults/"+fid {
		t.Errorf("alte Ticket-Adresse: %d %q, erwartet 302 /faults/%s", code, loc, fid)
	}
	unknown := "01900000-0000-7000-8000-000000000001"
	if code, loc := get(h.TicketDetail, "/tickets/"+unknown, unknown); code != http.StatusFound || loc != "/tickets" {
		t.Errorf("unbekannte ID: %d %q, erwartet /tickets", code, loc)
	}
	// Kurzansicht der Vorgangsliste
	if code, loc := get(h.WorkBrief, "/work/ticket/"+tid+"/brief", tid); code != http.StatusFound || loc != "/work/fault/"+fid+"/brief" {
		t.Errorf("Kurzansicht: %d %q", code, loc)
	}
	// ohne Sicht auf die neue Störmeldung: wie bisher
	allow["faults.view"] = false
	if code, loc := get(h.TicketDetail, "/tickets/"+tid, tid); code != http.StatusFound || loc != "/tickets" {
		t.Errorf("ohne Sicht: %d %q, erwartet /tickets", code, loc)
	}
	allow["faults.view"] = true

	// Kette zurück zum Ticket: die Störmeldungs-Adresse leitet ebenfalls weiter
	tid2 := movedConvert(t, pool, "fault", fid, "ticket")
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM tickets WHERE id = $1::uuid`, tid2) })
	if code, loc := get(h.FaultDetail, "/faults/"+fid, fid); code != http.StatusFound || loc != "/tickets/"+tid2 {
		t.Errorf("alte Störungs-Adresse: %d %q, erwartet /tickets/%s", code, loc, tid2)
	}
	if code, loc := get(h.TicketDetail, "/tickets/"+tid, tid); code != http.StatusFound || loc != "/tickets/"+tid2 {
		t.Errorf("Kette: %d %q, erwartet /tickets/%s", code, loc, tid2)
	}
}

func TestMovedRecordRedirectsSetup(t *testing.T) {
	pool := dataNetTestPool(t)
	ctx := context.Background()
	var infra, reason, sid string
	if err := pool.QueryRow(ctx, `INSERT INTO infrastructure (name, type) VALUES ('Weiterleitung Rüstzeit', 'plant') RETURNING id::text`).Scan(&infra); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT id::text FROM setup_reasons WHERE grp = 'setup' AND active ORDER BY sort LIMIT 1`).Scan(&reason); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO setup_times (infrastructure_id, started_at, ended_at, reason_id, origin, status, max_minutes, grace_minutes, note, created_by)
		VALUES ($1::uuid, now() - interval '2 hours', now() - interval '1 hour', $2::uuid, 'sync', 'done', 120, 15, 'Rüstzeit wird Ticket', $3::uuid) RETURNING id::text`,
		infra, reason, movedTestUser).Scan(&sid); err != nil {
		t.Fatal(err)
	}
	tid := movedConvert(t, pool, "setup", sid, "ticket")
	t.Cleanup(func() {
		c := context.Background()
		_, _ = pool.Exec(c, `DELETE FROM tickets WHERE id = $1::uuid`, tid)
		_, _ = pool.Exec(c, `DELETE FROM record_moved WHERE old_id = $1::uuid`, sid)
		_, _ = pool.Exec(c, `DELETE FROM infrastructure WHERE id = $1::uuid`, infra)
	})
	h := &Handler{db: pool}
	h.hasPermHook = func(*http.Request, string) bool { return true }
	rr := httptest.NewRecorder()
	h.SetupDetailPage(rr, movedRequest("/setup/"+sid, sid))
	if rr.Code != http.StatusFound || rr.Header().Get("Location") != "/tickets/"+tid {
		t.Errorf("alte Rüstzeit-Adresse: %d %q, erwartet /tickets/%s", rr.Code, rr.Header().Get("Location"), tid)
	}
}
