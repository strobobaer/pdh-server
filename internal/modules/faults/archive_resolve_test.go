package faults

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"pdh/internal/modules/inventory"
)

// Tests zu 0.82.102 „Abschluss ohne Sofort-Archiv“: Erledigen setzt die
// Abschlusszeit, archiviert aber nicht mehr – das macht der Tageslauf. Sofort
// archivieren nur die Taste „Archivieren“ und das Verwerfen im Leitstand
// (QuickResolve mit archive = true).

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
	e := &arEnv{t: t, ctx: ctx, pool: pool, svc: NewService(NewRepository(pool), nil),
		sfx: strings.ReplaceAll(time.Now().Format("150405.000000"), ".", "")}
	e.uid = e.id(`INSERT INTO users (username, email, password_hash, first_name, last_name, department, phone)
		VALUES ($1::text, $1::text || '@x', 'x', 'Arno', 'Archiv', '', '') RETURNING id::text`, "far"+e.sfx)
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

func (e *arEnv) fault(title string) string {
	e.t.Helper()
	return e.id(`INSERT INTO faults (title, description, severity, status, created_by) VALUES ($1 || ' ' || $2::text, '', 'medium', 'detected', $3::uuid) RETURNING id::text`,
		title, e.sfx, e.uid)
}

func (e *arEnv) action(id string) {
	e.t.Helper()
	_, err := e.svc.AddAction(e.ctx, id, "Sensor getauscht", e.uid)
	e.must(err)
}

// state: Status, erledigt (resolved_at), archiviert (archived_at), Lösung.
func (e *arEnv) state(id string) (st string, resolved, archived bool, res string) {
	e.t.Helper()
	e.must(e.pool.QueryRow(e.ctx, `SELECT status::text, resolved_at IS NOT NULL, archived_at IS NOT NULL, COALESCE(resolution, '')
		FROM faults WHERE id = $1::uuid`, id).Scan(&st, &resolved, &archived, &res))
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
		`DELETE FROM record_history WHERE ref_id IN (SELECT id FROM faults WHERE created_by = $1::uuid)`,
		`DELETE FROM fault_pending_parts WHERE fault_id IN (SELECT id FROM faults WHERE created_by = $1::uuid)`,
		`DELETE FROM stock_movements WHERE part_id IN (SELECT id FROM spare_parts WHERE created_by = $1::uuid)`,
		`DELETE FROM fault_actions WHERE fault_id IN (SELECT id FROM faults WHERE created_by = $1::uuid)`,
		`DELETE FROM faults WHERE created_by = $1::uuid`,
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

	a := e.fault("Lösen")
	e.action(a)
	e.must(e.svc.Resolve(e.ctx, a, "Sensor getauscht", "Verschleiß", e.uid, true))
	e.wantDoneNotArchived("Resolve", a)

	b := e.fault("Board")
	e.action(b)
	ok, err := e.svc.ResolveFrom(e.ctx, b, "detected", "Sensor getauscht", "", e.uid, true)
	e.must(err)
	if !ok {
		t.Fatal("ResolveFrom: nicht abgeschlossen")
	}
	e.wantDoneNotArchived("ResolveFrom", b)

	c := e.fault("Status")
	e.must(e.svc.repo.UpdateStatus(e.ctx, c, StatusClosed, e.uid))
	e.wantDoneNotArchived("Repository.UpdateStatus(closed)", c)

	d := e.fault("Verknüpft")
	e.must(e.svc.repo.SetStatusDirect(e.ctx, d, "resolved", e.uid))
	e.wantDoneNotArchived("SetStatusDirect", d)

	g := e.fault("Abgleich")
	e.must(e.svc.QuickResolve(e.ctx, g, "Im Fremdsystem erledigt", "", e.uid, false))
	e.wantDoneNotArchived("QuickResolve(archive=false)", g)

	var n int
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM record_history WHERE ref_id = ANY($1::uuid[]) AND message LIKE '%archiviert%'`,
		[]string{a, b, g}).Scan(&n))
	if n != 0 {
		t.Errorf("%d Verlaufseinträge sprechen von „archiviert“", n)
	}
}

// Eine erledigte, nicht archivierte Störung wird kein zweites Mal abgeschlossen –
// sonst würden neu vorgemerkte Teile ein zweites Mal gebucht.
func TestResolveTwiceRefused(t *testing.T) {
	e := arSetup(t)
	node := e.id(`INSERT INTO storage_nodes (name, type, created_by) VALUES ('Regal FAR'||$1::text, 'regal', $2::uuid) RETURNING id::text`, e.sfx, e.uid)
	part := e.id(`INSERT INTO spare_parts (part_number, name, unit, created_by) VALUES ('FAR-'||$1::text, 'Lager', 'Stk', $2::uuid) RETURNING id::text`, e.sfx, e.uid)
	inv := inventory.NewService(inventory.NewRepository(e.pool))
	_, err := inv.Book(e.ctx, &inventory.BookMovementInput{PartID: part, Type: inventory.MovementIn, Qty: 10, StorageNodeID: node}, e.uid)
	e.must(err)
	SetInventoryService(inv)
	t.Cleanup(func() { SetInventoryService(nil) })

	id := e.fault("Zweimal")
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
		t.Fatalf("ResolveFrom auf erledigter Störung: ok=%v err=%v", ok, err)
	}
	// das Abschluss-Update allein (ohne Vorprüfung) trifft eine erledigte Störung nicht
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	if err := resolveFromTx(e.ctx, tx, id, "", "x", "", e.uid, true); !errors.Is(err, ErrAlreadyClosed) {
		t.Fatalf("bedingtes Abschluss-Update: %v", err)
	}
	_ = tx.Rollback(e.ctx)
	var moves int
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM stock_movements WHERE fault_id = $1::uuid`, id).Scan(&moves))
	if _, _, _, res := e.state(id); moves != 1 || res != "Erste Lösung" {
		t.Fatalf("Bewegungen %d (erwartet 1), Lösung %q", moves, res)
	}
	e.must(e.svc.QuickResolve(e.ctx, id, "Im Fremdsystem erledigt", "", e.uid, false))
	if _, _, _, res := e.state(id); res != "Erste Lösung" {
		t.Fatalf("QuickResolve hat die Lösung überschrieben: %q", res)
	}
}

// Taste „Archivieren“ und Verwerfen im Leitstand archivieren weiter sofort – auch
// eine schon erledigte Störung, ohne Lösung und Abschlusszeit zu ändern.
func TestArchiveButtonArchives(t *testing.T) {
	e := arSetup(t)

	open := e.fault("Offen archivieren")
	e.must(e.svc.QuickResolve(e.ctx, open, "Verworfen: doppelt", "", e.uid, true))
	if st, resolved, archived, res := e.state(open); st != "resolved" || !resolved || !archived || res != "Verworfen: doppelt" {
		t.Fatalf("offene Störung archivieren: %s erledigt %v archiviert %v Lösung %q", st, resolved, archived, res)
	}
	var by string
	e.must(e.pool.QueryRow(e.ctx, `SELECT COALESCE(archived_by::text, '') FROM faults WHERE id = $1::uuid`, open).Scan(&by))
	if by != e.uid {
		t.Errorf("archived_by %q, erwartet %q", by, e.uid)
	}

	done := e.fault("Erledigt archivieren")
	e.action(done)
	e.must(e.svc.Resolve(e.ctx, done, "Sensor getauscht", "", e.uid, true))
	before := e.id(`SELECT resolved_at::text FROM faults WHERE id = $1::uuid`, done)
	e.must(e.svc.QuickResolve(e.ctx, done, "Archiviert", "", e.uid, true))
	after := e.id(`SELECT resolved_at::text FROM faults WHERE id = $1::uuid`, done)
	if _, _, archived, res := e.state(done); !archived || after != before || res != "Sensor getauscht" {
		t.Fatalf("erledigte Störung archivieren: archiviert %v, Abschluss %s → %s, Lösung %q", archived, before, after, res)
	}
	// schon archiviert: noch einmal archivieren ändert nichts, auch nicht updated_at (c2.5)
	u1 := e.id(`SELECT updated_at::text FROM faults WHERE id = $1::uuid`, done)
	e.must(e.svc.QuickResolve(e.ctx, done, "Noch einmal", "", e.uid, true))
	if u2 := e.id(`SELECT updated_at::text FROM faults WHERE id = $1::uuid`, done); u1 != u2 {
		t.Errorf("erneutes Archivieren ändert updated_at: %s → %s", u1, u2)
	}
	// unbekannte Störung: Fehler statt stillem Erfolg (c2.2)
	if err := e.svc.QuickResolve(e.ctx, "01900000-0000-7000-8000-000000000000", "x", "", e.uid, true); err == nil {
		t.Error("unbekannte Störung ohne Fehler archiviert")
	}
}

// TestListStates: List ohne Angabe liefert nur offene, "done" die erledigten, noch
// nicht archivierten, "archive" die archivierten (0.82.102).
func TestListStates(t *testing.T) {
	e := arSetup(t)
	open := e.fault("Liste offen")
	done := e.fault("Liste erledigt")
	arch := e.fault("Liste archiviert")
	_, err := e.pool.Exec(e.ctx, `UPDATE faults SET status = 'resolved', resolved_at = now() WHERE id = $1::uuid`, done)
	e.must(err)
	_, err = e.pool.Exec(e.ctx, `UPDATE faults SET status = 'closed', resolved_at = now(), archived_at = now() WHERE id = $1::uuid`, arch)
	e.must(err)
	for _, c := range []struct {
		status FaultStatus
		want   string
	}{{"", open}, {"done", done}, {"archive", arch}, {"detected", open}} {
		list, err := e.svc.List(e.ctx, c.status)
		e.must(err)
		got := map[string]bool{}
		for _, f := range list {
			got[f.ID] = true
		}
		for _, id := range []string{open, done, arch} {
			if got[id] != (id == c.want) {
				t.Errorf("List(%q): %s enthalten = %v", c.status, id, got[id])
			}
		}
	}
}

// Archiviertes geht beim Mitziehen verknüpfter Vorgänge nie mit: weder auf noch zu.
func TestSetStatusDirectArchived(t *testing.T) {
	e := arSetup(t)
	id := e.fault("Archiviert")
	for _, st := range []string{"resolved", "closed", "in_progress"} {
		_, err := e.pool.Exec(e.ctx, `UPDATE faults SET status = 'resolved', resolved_at = NULL, archived_at = now() - interval '1 day', updated_at = now() - interval '1 day' WHERE id = $1::uuid`, id)
		e.must(err)
		row := func() (s string) {
			e.must(e.pool.QueryRow(e.ctx, `SELECT concat_ws(' ', status::text, resolved_at, archived_at, updated_at) FROM faults WHERE id = $1::uuid`, id).Scan(&s))
			return s
		}
		before := row()
		e.must(e.svc.repo.SetStatusDirect(e.ctx, id, st, e.uid))
		if after := row(); after != before {
			t.Errorf("%s: archiviert geändert\n  %s\n  %s", st, before, after)
		}
	}
}
