package tasks

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"pdh/internal/core/synclink"
	"pdh/internal/modules/inventory"
)

// Tests zu 0.82.102 „Abschluss ohne Sofort-Archiv“: Erledigen setzt die
// Abschlusszeit, archiviert aber nicht mehr – das macht der Tageslauf. Sofort
// archiviert nur das Verwerfen (Leitstand).

type arEnv struct {
	t    *testing.T
	ctx  context.Context
	pool *pgxpool.Pool
	svc  *Service
	uid  string
	sfx  string
}

func arSetup(t *testing.T) *arEnv {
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
	e := &arEnv{t: t, ctx: ctx, pool: pool, svc: NewService(NewRepository(pool)),
		sfx: strings.ReplaceAll(time.Now().Format("150405.000000"), ".", "")}
	e.uid = e.id(`INSERT INTO users (username, email, password_hash, first_name, last_name, department, phone)
		VALUES ($1::text, $1::text || '@x', 'x', 'Anke', 'Archiv', '', '') RETURNING id::text`, "tar"+e.sfx)
	t.Cleanup(e.cleanup)
	return e
}

func (e *arEnv) must(err error) {
	e.t.Helper()
	if err != nil {
		e.t.Fatal(err)
	}
}

func (e *arEnv) id(q string, args ...any) string {
	e.t.Helper()
	var s string
	e.must(e.pool.QueryRow(e.ctx, q, args...).Scan(&s))
	return s
}

func (e *arEnv) task(title string) string {
	e.t.Helper()
	return e.id(`INSERT INTO tasks (title, description, priority, status, created_by) VALUES ($1 || ' ' || $2::text, 'x', 'medium', 'open', $3::uuid) RETURNING id::text`,
		title, e.sfx, e.uid)
}

func (e *arEnv) action(id string) {
	e.t.Helper()
	_, err := e.svc.AddAction(e.ctx, id, "Gemacht", e.uid)
	e.must(err)
}

func (e *arEnv) state(id string) (st string, resolved, archived bool, res string) {
	e.t.Helper()
	e.must(e.pool.QueryRow(e.ctx, `SELECT status::text, resolved_at IS NOT NULL, archived_at IS NOT NULL, COALESCE(resolution, '')
		FROM tasks WHERE id = $1::uuid`, id).Scan(&st, &resolved, &archived, &res))
	return
}

func (e *arEnv) wantDoneNotArchived(step, id string) {
	e.t.Helper()
	st, resolved, archived, _ := e.state(id)
	if (st != "resolved" && st != "closed") || !resolved || archived {
		e.t.Errorf("%s: Status %s, erledigt %v, archiviert %v (erwartet erledigt, nicht archiviert)", step, st, resolved, archived)
	}
}

func (e *arEnv) cleanup() {
	for _, q := range []string{
		`DELETE FROM record_history WHERE ref_id IN (SELECT id FROM tasks WHERE created_by = $1::uuid)`,
		`DELETE FROM task_pending_parts WHERE task_id IN (SELECT id FROM tasks WHERE created_by = $1::uuid)`,
		`DELETE FROM stock_movements WHERE part_id IN (SELECT id FROM spare_parts WHERE created_by = $1::uuid)`,
		`DELETE FROM task_actions WHERE task_id IN (SELECT id FROM tasks WHERE created_by = $1::uuid)`,
		`DELETE FROM tasks WHERE created_by = $1::uuid`,
		`DELETE FROM spare_part_stock WHERE part_id IN (SELECT id FROM spare_parts WHERE created_by = $1::uuid)`,
		`DELETE FROM spare_parts WHERE created_by = $1::uuid`,
		`DELETE FROM storage_nodes WHERE created_by = $1::uuid`,
		`DELETE FROM users WHERE id = $1::uuid`,
	} {
		_, _ = e.pool.Exec(context.Background(), q, e.uid)
	}
}

func TestResolveDoesNotArchive(t *testing.T) {
	e := arSetup(t)

	a := e.task("Lösen")
	e.action(a)
	e.must(e.svc.Resolve(e.ctx, a, "Gemacht", "", e.uid, true))
	e.wantDoneNotArchived("Resolve", a)

	b := e.task("Board")
	e.action(b)
	ok, err := e.svc.ResolveFrom(e.ctx, b, "open", "Gemacht", "", e.uid, true)
	e.must(err)
	if !ok {
		t.Fatal("ResolveFrom: nicht abgeschlossen")
	}
	e.wantDoneNotArchived("ResolveFrom", b)

	c := e.task("Repository")
	e.must(e.svc.repo.Resolve(e.ctx, c, "Gemacht", "", e.uid, true))
	e.wantDoneNotArchived("Repository.Resolve", c)

	d := e.task("Verknüpft")
	e.must(e.svc.repo.SetStatusDirect(e.ctx, d, "closed", e.uid))
	e.wantDoneNotArchived("SetStatusDirect", d)
}

// Eine erledigte, nicht archivierte Aufgabe wird kein zweites Mal abgeschlossen –
// sonst würden neu vorgemerkte Teile ein zweites Mal gebucht.
func TestResolveTwiceRefused(t *testing.T) {
	e := arSetup(t)
	node := e.id(`INSERT INTO storage_nodes (name, type, created_by) VALUES ('Regal TAR'||$1::text, 'regal', $2::uuid) RETURNING id::text`, e.sfx, e.uid)
	part := e.id(`INSERT INTO spare_parts (part_number, name, unit, created_by) VALUES ('TAR-'||$1::text, 'Lager', 'Stk', $2::uuid) RETURNING id::text`, e.sfx, e.uid)
	inv := inventory.NewService(inventory.NewRepository(e.pool))
	_, err := inv.Book(e.ctx, &inventory.BookMovementInput{PartID: part, Type: inventory.MovementIn, Qty: 10, StorageNodeID: node}, e.uid)
	e.must(err)
	SetInventoryService(inv)
	t.Cleanup(func() { SetInventoryService(nil) })

	id := e.task("Zweimal")
	e.action(id)
	_, err = e.svc.repo.AddPendingPart(e.ctx, id, part, node, 1, e.uid)
	e.must(err)
	e.must(e.svc.Resolve(e.ctx, id, "Erste Lösung", "", e.uid, false))
	e.wantDoneNotArchived("erster Abschluss", id)

	_, err = e.svc.repo.AddPendingPart(e.ctx, id, part, node, 1, e.uid)
	e.must(err)
	if err := e.svc.Resolve(e.ctx, id, "Zweite Lösung", "", e.uid, false); !errors.Is(err, ErrAlreadyClosed) {
		t.Fatalf("zweiter Abschluss: %v, erwartet ErrAlreadyClosed", err)
	}
	if ok, err := e.svc.ResolveFrom(e.ctx, id, "resolved", "Dritte", "", e.uid, true); ok || err != nil {
		t.Fatalf("ResolveFrom auf erledigter Aufgabe: ok=%v err=%v", ok, err)
	}
	if err := e.svc.repo.resolveFrom(e.ctx, id, "", "x", "", "", true); !errors.Is(err, ErrAlreadyClosed) {
		t.Fatalf("bedingtes Abschluss-Update: %v", err)
	}
	var moves int
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM stock_movements WHERE task_id = $1::uuid`, id).Scan(&moves))
	if _, _, _, res := e.state(id); moves != 1 || res != "Erste Lösung" {
		t.Fatalf("Bewegungen %d (erwartet 1), Lösung %q", moves, res)
	}
}

// Verwerfen (Leitstand) archiviert weiter sofort.
func TestDiscardArchives(t *testing.T) {
	e := arSetup(t)
	id := e.task("Verwerfen")
	e.must(e.svc.Discard(e.ctx, id, e.uid))
	if st, _, archived, _ := e.state(id); st != "closed" || !archived {
		t.Fatalf("verworfen: %s archiviert %v", st, archived)
	}
	var by string
	e.must(e.pool.QueryRow(e.ctx, `SELECT COALESCE(archived_by::text, '') FROM tasks WHERE id = $1::uuid`, id).Scan(&by))
	if by != e.uid {
		t.Errorf("archived_by %q, erwartet %q", by, e.uid)
	}
}

// Archiviertes geht beim Mitziehen verknüpfter Vorgänge nie mit: weder auf noch zu.
func TestSetStatusDirectArchived(t *testing.T) {
	e := arSetup(t)
	id := e.task("Archiviert")
	for _, st := range []string{"resolved", "closed", "in_progress"} {
		_, err := e.pool.Exec(e.ctx, `UPDATE tasks SET status = 'resolved', resolved_at = NULL, archived_at = now() - interval '1 day', updated_at = now() - interval '1 day' WHERE id = $1::uuid`, id)
		e.must(err)
		row := func() (s string) {
			e.must(e.pool.QueryRow(e.ctx, `SELECT concat_ws(' ', status::text, resolved_at, archived_at, updated_at) FROM tasks WHERE id = $1::uuid`, id).Scan(&s))
			return s
		}
		before := row()
		e.must(e.svc.repo.SetStatusDirect(e.ctx, id, st, e.uid))
		if after := row(); after != before {
			t.Errorf("%s: archiviert geändert\n  %s\n  %s", st, before, after)
		}
	}
}

// Statuswechsel an einer archivierten (oder gelöschten) Aufgabe: Fehler, und nichts Verknüpftes geht auf.
func TestUpdateStatusArchived(t *testing.T) {
	e := arSetup(t)
	old, linked := taskLinker, []string{}
	l := synclink.New()
	SetLinker(l)
	t.Cleanup(func() { taskLinker = old })
	get := func(context.Context, string) (string, error) { return "verknüpft", nil }
	set := func(_ context.Context, id, status, _ string) error { linked = append(linked, status); return nil }
	l.RegisterFault(set, nil, nil, nil)
	l.RegisterTask(nil, nil, get, nil)
	id := e.task("Status archiviert")
	e.must(e.svc.UpdateStatus(e.ctx, id, "in_progress", e.uid))
	if st, _, _, _ := e.state(id); st != "in_progress" || len(linked) != 1 {
		t.Fatalf("offen: %s, verknüpft %v", st, linked)
	}
	_, err := e.pool.Exec(e.ctx, `UPDATE tasks SET status = 'resolved', archived_at = now() WHERE id = $1::uuid`, id)
	e.must(err)
	for _, x := range []string{id, "01900000-0000-7000-8000-000000000000"} {
		if err := e.svc.UpdateStatus(e.ctx, x, "open", e.uid); !errors.Is(err, ErrAlreadyClosed) {
			t.Errorf("%s: %v", x, err)
		}
	}
	if st, _, archived, _ := e.state(id); st != "resolved" || !archived || len(linked) != 1 {
		t.Errorf("archiviert: %s, archiviert %v, verknüpft %v", st, archived, linked)
	}
	// Schnittstelle: 409 mit dem Satz für Anwender
	w, req := httptest.NewRecorder(), httptest.NewRequest("POST", "/"+id+"/status", strings.NewReader(`{"status":"open"}`))
	rc := chi.NewRouteContext()
	rc.URLParams.Add("id", id)
	NewHandler(e.svc).UpdateStatus(w, req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rc)))
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), ErrAlreadyClosed.Error()) {
		t.Errorf("Schnittstelle: %d %s", w.Code, w.Body.String())
	}
}
