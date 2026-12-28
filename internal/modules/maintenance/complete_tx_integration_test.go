//go:build integration

// Abschluss eines Wartungsauftrags mit Material ganz oder gar nicht: Verbrauch der Reservierungen, vorgemerktes
// Material, Nachweis und „erledigt“ gehören zusammen.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run CompleteAtomic ./internal/modules/maintenance/
package maintenance

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"pdh/internal/core/addins"
	"pdh/internal/modules/inventory"
	"pdh/pkg/testdb"
)

type complEnv struct {
	*delLockEnv
	svc          *Service
	inv          *inventory.Service
	part         string
	nodeA, nodeB string
	addin        string // zählt die Ereignisse im Laufprotokoll der Add-ins
	base         [2]int // Stand der Ereignisse nach dem Anlegen des Auftrags
}

func newComplEnv(t *testing.T) *complEnv {
	e := &complEnv{delLockEnv: newDelLockEnv(t)}
	e.svc = NewService(e.repo)
	e.inv = inventory.NewService(inventory.NewRepository(e.pool))
	sfx := strings.ReplaceAll(time.Now().Format("150405.000000"), ".", "")
	node := func(n string) string {
		return e.id(`INSERT INTO storage_nodes (name, type, created_by) VALUES ($1::text, 'regal', $2::uuid) RETURNING id::text`, n+sfx, e.uid)
	}
	e.nodeA, e.nodeB = node("Regal A"), node("Regal B")
	e.part = e.id(`INSERT INTO spare_parts (part_number, name, unit, created_by) VALUES ('CA-'||$1::text, 'Filter', 'Stk', $2::uuid) RETURNING id::text`, sfx, e.uid)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM maintenance_task_pending_parts WHERE part_id = $1::uuid`, e.part)
		_ = testdb.PurgeStock(bg, e.pool, testdb.Scope{Parts: []string{e.part}})
		_, _ = e.pool.Exec(bg, `DELETE FROM maintenance_tasks WHERE infrastructure_id = $1::uuid`, e.infra)
		_, _ = e.pool.Exec(bg, `DELETE FROM infra_obligations WHERE infrastructure_id = $1::uuid`, e.infra)
		_, _ = e.pool.Exec(bg, `DELETE FROM spare_part_stock WHERE part_id = $1::uuid`, e.part)
		_, _ = e.pool.Exec(bg, `DELETE FROM spare_parts WHERE id = $1::uuid`, e.part)
		_, _ = e.pool.Exec(bg, `DELETE FROM storage_nodes WHERE id IN ($1::uuid, $2::uuid)`, e.nodeA, e.nodeB)
	})
	for _, n := range []string{e.nodeA, e.nodeB} {
		if _, err := e.inv.Book(e.ctx, &inventory.BookMovementInput{PartID: e.part, Type: inventory.MovementIn, Qty: 10, StorageNodeID: n}, e.uid); err != nil {
			t.Fatal(err)
		}
	}
	// Add-in ohne Zustellung: jedes Ereignis steht danach in seinem Laufprotokoll
	e.addin = e.id(`INSERT INTO addins (name, type, created_by) VALUES ('Zähler', 'script', $1::uuid) RETURNING id::text`, e.uid)
	e.exec(`INSERT INTO addin_event_subscriptions (addin_id, event_name) VALUES ($1::uuid, 'inventory.booked'), ($1::uuid, 'maintenance.task_completed')`, e.addin)
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM addins WHERE id = $1::uuid`, e.addin) })
	bus := addins.NewEventBus(addins.NewRepository(e.pool))
	oldInv, oldBus := invService, eventBus
	SetInventoryService(e.inv)
	SetEventBus(bus)
	inventory.SetEventBus(bus)
	t.Cleanup(func() { SetInventoryService(oldInv); SetEventBus(oldBus); inventory.SetEventBus(nil) })
	return e
}

// order: offener Auftrag mit Maßnahme, einer Reservierung (2 aus A) und einer alten Vormerkung (3 aus B).
func (e *complEnv) order(obligation string) string {
	e.t.Helper()
	id := e.id(`INSERT INTO maintenance_tasks (title, type, infrastructure_id, status, due_date, created_by, obligation_id)
		VALUES ('Ganz oder gar nicht', 'inspection', $1::uuid, 'open', NOW(), $2::uuid, NULLIF($3, '')::uuid) RETURNING id::text`, e.infra, e.uid, obligation)
	e.ok(func() error { _, err := e.svc.AddAction(e.ctx, id, "Filter getauscht", e.uid); return err }())
	_, err := e.inv.Reserve(e.ctx, "maintenance_task", id, e.part, e.nodeA, 2, e.uid)
	e.ok(err)
	_, err = e.repo.AddPendingPart(e.ctx, id, e.part, e.nodeB, 3, e.uid)
	e.ok(err)
	e.base = e.counts() // ohne das Ereignis der Reservierung
	return id
}

func (e *complEnv) ok(err error) {
	e.t.Helper()
	if err != nil {
		e.t.Fatal(err)
	}
}

func (e *complEnv) num(q string, args ...any) (n int) {
	e.t.Helper()
	e.ok(e.pool.QueryRow(e.ctx, q, args...).Scan(&n))
	return n
}

// want: Status, Einträge der Merkliste (davon reserviert), Verbrauchs- und Ausgangsbuchungen.
func (e *complEnv) want(step, id, status string, pending, reserved, consume, out int) {
	e.t.Helper()
	if s := e.id(`SELECT status::text FROM maintenance_tasks WHERE id = $1::uuid`, id); s != status {
		e.t.Errorf("%s: Status %s, erwartet %s", step, s, status)
	}
	p := e.num(`SELECT count(*) FROM maintenance_task_pending_parts WHERE task_id = $1::uuid`, id)
	r := e.num(`SELECT count(*) FROM maintenance_task_pending_parts WHERE task_id = $1::uuid AND reserved`, id)
	c := e.num(`SELECT count(*) FROM stock_movements WHERE maintenance_task_id = $1::uuid AND type::text = 'consume'`, id)
	o := e.num(`SELECT count(*) FROM stock_movements WHERE maintenance_task_id = $1::uuid AND type::text = 'out'`, id)
	if p != pending || r != reserved || c != consume || o != out {
		e.t.Errorf("%s: Merkliste %d (reserviert %d), Verbrauch %d, Ausgang %d – erwartet %d (%d), %d, %d", step, p, r, c, o, pending, reserved, consume, out)
	}
}

// counts: Lager- und Abschluss-Ereignisse bisher (der Ereignis-Bus stellt nebenläufig zu – kurz warten).
func (e *complEnv) counts() [2]int {
	e.t.Helper()
	time.Sleep(300 * time.Millisecond)
	n := func(ev string) int {
		return e.num(`SELECT count(*) FROM addin_run_log WHERE addin_id = $1::uuid AND event_name = $2`, e.addin, ev)
	}
	return [2]int{n("inventory.booked"), n("maintenance.task_completed")}
}

// events: Ereignisse seit dem Anlegen des Auftrags.
func (e *complEnv) events(step string, booked, completed int) {
	e.t.Helper()
	now := e.counts()
	if b, c := now[0]-e.base[0], now[1]-e.base[1]; b != booked || c != completed {
		e.t.Errorf("%s: %d Lager-Ereignisse und %d Abschluss-Ereignisse, erwartet %d und %d", step, b, c, booked, completed)
	}
}

func (e *complEnv) obligation() string {
	e.t.Helper()
	return e.id(`INSERT INTO infra_obligations (infrastructure_id, kind, title, interval_months, next_due)
		VALUES ($1::uuid, 'inspection', 'Sichtprüfung', 12, CURRENT_DATE) RETURNING id::text`, e.infra)
}

// Scheitert „erledigt“ (hier lehnt ein Auslöser ab), ist nichts gebucht, nichts verbraucht und kein Nachweis
// geschrieben; ohne den Auslöser gelingt derselbe Abschluss genau einmal – mit und ohne Prüfpflicht.
func TestCompleteAtomicMarkDoneFails(t *testing.T) {
	for _, proof := range []bool{false, true} {
		name := map[bool]string{false: "ohne Prüfpflicht", true: "mit Prüfpflicht"}[proof]
		t.Run(name, func(t *testing.T) {
			e := newComplEnv(t)
			obl, in := "", CompleteTaskInput{Notes: "fertig"}
			if proof {
				obl, in.CheckResult = e.obligation(), CheckOK
			}
			id := e.order(obl)
			drop := func() {
				_, _ = e.pool.Exec(context.Background(), `DROP TRIGGER IF EXISTS zz_complete_fail ON maintenance_tasks; DROP FUNCTION IF EXISTS zz_complete_fail()`)
			}
			t.Cleanup(drop)
			_, err := e.pool.Exec(e.ctx, `CREATE FUNCTION zz_complete_fail() RETURNS trigger LANGUAGE plpgsql AS $f$ BEGIN RAISE EXCEPTION 'Abschluss abgelehnt' USING ERRCODE = 'P0001'; END $f$;
				CREATE TRIGGER zz_complete_fail BEFORE UPDATE OF status ON maintenance_tasks FOR EACH ROW WHEN (NEW.id = '`+id+`' AND NEW.status::text = 'done') EXECUTE FUNCTION zz_complete_fail()`)
			e.ok(err)
			if err := e.svc.Complete(e.ctx, id, e.uid, &in); err == nil || !strings.Contains(err.Error(), "Abschluss abgelehnt") {
				t.Fatalf("Abschluss trotz Ablehnung: %v", err)
			}
			e.want("gescheitert", id, "open", 2, 1, 0, 0)
			e.events("gescheitert", 0, 0)
			drop()
			e.ok(e.svc.Complete(e.ctx, id, e.uid, &in))
			e.want("wiederholt", id, "done", 0, 0, 1, 1)
			e.events("wiederholt", 2, 1)
			if proof {
				if n := e.num(`SELECT count(*) FROM infra_obligation_log WHERE obligation_id = $1::uuid AND task_id = $2::uuid`, obl, id); n != 1 {
					t.Errorf("%d Nachweise, erwartet 1", n)
				}
			}
		})
	}
}

// Lässt sich ein Teil nicht buchen (Lagerort in einer Inventur), ist auch das andere nicht gebucht.
func TestCompleteAtomicBookingFails(t *testing.T) {
	e := newComplEnv(t)
	id := e.order("")
	_, err := e.repo.AddPendingPart(e.ctx, id, e.part, e.nodeA, 1, e.uid) // ließe sich buchen
	e.ok(err)
	session := e.id(`INSERT INTO inventory_sessions (from_node_id, to_node_id, status, created_by) VALUES ($1::uuid, $1::uuid, 'open', $2::uuid) RETURNING id::text`, e.nodeB, e.uid)
	purge := func() { _ = testdb.PurgeStock(context.Background(), e.pool, testdb.Scope{Sessions: []string{session}}) }
	t.Cleanup(purge)
	_, err = e.pool.Exec(e.ctx, `INSERT INTO inventory_session_nodes (session_id, node_id) VALUES ($1::uuid, $2::uuid)`, session, e.nodeB)
	e.ok(err)
	if err := e.svc.Complete(e.ctx, id, e.uid, &CompleteTaskInput{}); !IsInputError(err) || !strings.Contains(err.Error(), "Filter") {
		t.Fatalf("Abschluss trotz Inventur: %v", err)
	}
	e.want("Inventur", id, "open", 3, 1, 0, 0)
	e.events("Inventur", 0, 0)
	purge()
	e.ok(e.svc.Complete(e.ctx, id, e.uid, &CompleteTaskInput{}))
	e.want("danach", id, "done", 0, 0, 1, 2)
}

// Zwei gleichzeitige Abschlüsse buchen einmal; der zweite hört „bereits abgeschlossen“.
func TestCompleteAtomicConcurrent(t *testing.T) {
	for _, proof := range []bool{false, true} {
		e := newComplEnv(t)
		obl, res := "", ""
		if proof {
			obl, res = e.obligation(), CheckDefects
		}
		id := e.order(obl)
		// das Teil festhalten: beide sind über die ersten Prüfungen hinaus, bevor einer bucht
		hold, err := e.pool.Begin(e.ctx)
		e.ok(err)
		_, err = hold.Exec(e.ctx, `SELECT 1 FROM spare_parts WHERE id = $1::uuid FOR UPDATE`, e.part)
		e.ok(err)
		errs := make(chan error, 2)
		for range 2 {
			go func() { errs <- e.svc.Complete(e.ctx, id, e.uid, &CompleteTaskInput{CheckResult: res}) }()
		}
		time.Sleep(700 * time.Millisecond)
		e.ok(hold.Rollback(e.ctx))
		a, b := <-errs, <-errs
		if a != nil {
			a, b = b, a
		}
		if a != nil || !errors.Is(b, ErrInput) || !strings.Contains(b.Error(), "bereits abgeschlossen") {
			t.Errorf("Prüfpflicht %v: %v / %v", proof, a, b)
		}
		e.want("gleichzeitig", id, "done", 0, 0, 1, 1)
		e.events("gleichzeitig", 2, 1)
	}
}
