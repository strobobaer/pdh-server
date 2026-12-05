package tickets

import (
	"errors"
	"testing"

	"pdh/internal/modules/inventory"
)

// Tests zu 0.82.102 „Abschluss ohne Sofort-Archiv“: Erledigen setzt die
// Abschlusszeit, archiviert aber nicht mehr – das macht der Tageslauf nach der
// eingestellten Frist. Sofort archivieren nur die Taste „Archivieren“ und das
// Verwerfen im Leitstand (QuickResolve mit archive = true).

// times: Abschluss- und Archivzeit gesetzt?
func (e *rcEnv) times(id string) (resolved, archived bool) {
	e.t.Helper()
	e.must(e.pool.QueryRow(e.ctx, `SELECT resolved_at IS NOT NULL, archived_at IS NOT NULL FROM tickets WHERE id = $1::uuid`, id).
		Scan(&resolved, &archived))
	return
}

func (e *rcEnv) wantDoneNotArchived(step, id string) {
	e.t.Helper()
	resolved, archived := e.times(id)
	st, _, _ := e.state(id)
	if !isFinal(st) || !resolved || archived {
		e.t.Errorf("%s: Status %s, erledigt %v, archiviert %v (erwartet erledigt, nicht archiviert)", step, st, resolved, archived)
	}
}

func isFinal(st string) bool { return st == "resolved" || st == "closed" }

func TestResolveDoesNotArchive(t *testing.T) {
	e := rcSetup(t)
	t.Cleanup(func() { e.cleanup() })

	a := e.ticket("Lösen", false)
	_, err := e.svc.AddAction(e.ctx, a, "Kabel getauscht", e.uid)
	e.must(err)
	e.must(e.svc.Resolve(e.ctx, a, "Kabel getauscht", "", e.uid, true))
	e.wantDoneNotArchived("Resolve", a)

	b := e.ticket("Board", false)
	_, err = e.svc.AddAction(e.ctx, b, "Kabel getauscht", e.uid)
	e.must(err)
	ok, err := e.svc.ResolveFrom(e.ctx, b, "open", "Kabel getauscht", "", e.uid, true)
	e.must(err)
	if !ok {
		t.Fatal("ResolveFrom: nicht abgeschlossen")
	}
	e.wantDoneNotArchived("ResolveFrom", b)

	c := e.ticket("Status", false)
	e.must(e.svc.repo.UpdateStatus(e.ctx, c, StatusClosed, e.uid))
	e.wantDoneNotArchived("Repository.UpdateStatus(closed)", c)

	d := e.ticket("Verknüpft", false)
	e.must(e.svc.repo.SetStatusDirect(e.ctx, d, "resolved", e.uid))
	e.wantDoneNotArchived("SetStatusDirect", d)

	f := e.ticket("App", false)
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	e.must(e.svc.CloseTx(e.ctx, tx, f, e.uid))
	e.must(tx.Commit(e.ctx))
	e.wantDoneNotArchived("CloseTx", f)

	g := e.ticket("Abgleich", false)
	e.must(e.svc.QuickResolve(e.ctx, g, "Im Fremdsystem erledigt", "", e.uid, false))
	e.wantDoneNotArchived("QuickResolve(archive=false)", g)

	// Verlauf nennt kein Archivieren mehr
	var n int
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM record_history WHERE ref_id = ANY($1::uuid[]) AND message LIKE '%archiviert%'`,
		[]string{a, b, g}).Scan(&n))
	if n != 0 {
		t.Errorf("%d Verlaufseinträge sprechen von „archiviert“", n)
	}
}

// Ein erledigtes, nicht archiviertes Ticket wird kein zweites Mal abgeschlossen –
// sonst würden neu vorgemerkte Teile ein zweites Mal gebucht.
func TestResolveTwiceRefused(t *testing.T) {
	e := rcSetup(t)
	t.Cleanup(func() { e.cleanup() })
	part, node := e.stockPart()
	inv := inventory.NewService(inventory.NewRepository(e.pool))
	SetInventoryService(inv)
	t.Cleanup(func() { SetInventoryService(nil) })

	id := e.ticket("Zweimal", false)
	_, err := e.svc.AddAction(e.ctx, id, "Lager getauscht", e.uid)
	e.must(err)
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
		t.Fatalf("ResolveFrom auf erledigtem Ticket: ok=%v err=%v", ok, err)
	}
	if err := e.svc.repo.resolveFrom(e.ctx, id, "", true, "x", "", e.uid, true); !errors.Is(err, ErrAlreadyClosed) {
		t.Fatalf("bedingtes Abschluss-Update: %v", err)
	}
	var moves int
	var res string
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM stock_movements WHERE ticket_id = $1::uuid`, id).Scan(&moves))
	e.must(e.pool.QueryRow(e.ctx, `SELECT COALESCE(resolution, '') FROM tickets WHERE id = $1::uuid`, id).Scan(&res))
	if moves != 1 || res != "Erste Lösung" {
		t.Fatalf("Bewegungen %d (erwartet 1), Lösung %q", moves, res)
	}
	// QuickResolve überschreibt ein erledigtes Ticket nicht
	e.must(e.svc.QuickResolve(e.ctx, id, "Im Fremdsystem erledigt", "", e.uid, false))
	e.must(e.pool.QueryRow(e.ctx, `SELECT COALESCE(resolution, '') FROM tickets WHERE id = $1::uuid`, id).Scan(&res))
	if res != "Erste Lösung" {
		t.Fatalf("QuickResolve hat die Lösung überschrieben: %q", res)
	}
}

// Taste „Archivieren“ und Verwerfen im Leitstand archivieren weiter sofort – auch
// ein schon erledigtes Ticket, ohne dessen Lösung und Abschlusszeit zu ändern.
func TestArchiveButtonArchives(t *testing.T) {
	e := rcSetup(t)
	t.Cleanup(func() { e.cleanup() })

	open := e.ticket("Offen archivieren", false)
	e.must(e.svc.QuickResolve(e.ctx, open, "Archiviert", "", e.uid, true))
	st, archived, _ := e.state(open)
	if resolved, _ := e.times(open); st != "resolved" || !resolved || !archived {
		t.Fatalf("offenes Ticket archivieren: %s erledigt %v archiviert %v", st, resolved, archived)
	}
	var by string
	e.must(e.pool.QueryRow(e.ctx, `SELECT COALESCE(archived_by::text, '') FROM tickets WHERE id = $1::uuid`, open).Scan(&by))
	if by != e.uid {
		t.Errorf("archived_by %q, erwartet %q", by, e.uid)
	}

	done := e.ticket("Erledigt archivieren", false)
	_, err := e.svc.AddAction(e.ctx, done, "Kabel getauscht", e.uid)
	e.must(err)
	e.must(e.svc.Resolve(e.ctx, done, "Kabel getauscht", "", e.uid, true))
	var before, after string
	e.must(e.pool.QueryRow(e.ctx, `SELECT resolved_at::text FROM tickets WHERE id = $1::uuid`, done).Scan(&before))
	e.must(e.svc.QuickResolve(e.ctx, done, "Archiviert", "", e.uid, true))
	var res string
	e.must(e.pool.QueryRow(e.ctx, `SELECT resolved_at::text, COALESCE(resolution, '') FROM tickets WHERE id = $1::uuid`, done).Scan(&after, &res))
	if _, archived, _ := e.state(done); !archived || after != before || res != "Kabel getauscht" {
		t.Fatalf("erledigtes Ticket archivieren: archiviert %v, Abschluss %s → %s, Lösung %q", archived, before, after, res)
	}
	// schon archiviert: noch einmal archivieren ändert nichts, auch nicht updated_at (c2.5)
	var u1, u2 string
	e.must(e.pool.QueryRow(e.ctx, `SELECT updated_at::text FROM tickets WHERE id = $1::uuid`, done).Scan(&u1))
	e.must(e.svc.QuickResolve(e.ctx, done, "Noch einmal", "", e.uid, true))
	e.must(e.pool.QueryRow(e.ctx, `SELECT updated_at::text FROM tickets WHERE id = $1::uuid`, done).Scan(&u2))
	if u1 != u2 {
		t.Errorf("erneutes Archivieren ändert updated_at: %s → %s", u1, u2)
	}
	// unbekanntes Ticket: Fehler statt stillem Erfolg (c2.2)
	if _, err := e.svc.repo.quickResolve(e.ctx, "01900000-0000-7000-8000-000000000000", "x", "", e.uid, true); err == nil {
		t.Error("unbekanntes Ticket ohne Fehler archiviert")
	}
}

// stockPart legt ein Teil mit 10 Stück an einem Lagerort an (Aufräumen in cleanup).
func (e *rcEnv) stockPart() (part, node string) {
	e.t.Helper()
	node = e.id(`INSERT INTO storage_nodes (name, type, created_by) VALUES ('Regal AR'||$1::text, 'regal', $2::uuid) RETURNING id::text`, e.sfx, e.uid)
	part = e.id(`INSERT INTO spare_parts (part_number, name, unit, created_by) VALUES ('AR-'||$1::text, 'Lager', 'Stk', $2::uuid) RETURNING id::text`, e.sfx, e.uid)
	inv := inventory.NewService(inventory.NewRepository(e.pool))
	_, err := inv.Book(e.ctx, &inventory.BookMovementInput{PartID: part, Type: inventory.MovementIn, Qty: 10, StorageNodeID: node}, e.uid)
	e.must(err)
	return part, node
}

// cleanup entfernt, was der Testbenutzer angelegt hat.
func (e *rcEnv) cleanup() {
	for _, q := range []string{
		`DELETE FROM record_history WHERE ref_id IN (SELECT id FROM tickets WHERE created_by = $1::uuid)`,
		`DELETE FROM ticket_pending_parts WHERE ticket_id IN (SELECT id FROM tickets WHERE created_by = $1::uuid)`,
		`DELETE FROM stock_movements WHERE part_id IN (SELECT id FROM spare_parts WHERE created_by = $1::uuid)`,
		`DELETE FROM tickets WHERE created_by = $1::uuid`,
		`DELETE FROM spare_part_stock WHERE part_id IN (SELECT id FROM spare_parts WHERE created_by = $1::uuid)`,
		`DELETE FROM spare_parts WHERE created_by = $1::uuid`,
		`DELETE FROM storage_nodes WHERE created_by = $1::uuid`,
	} {
		_, _ = e.pool.Exec(e.ctx, q, e.uid)
	}
}

// TestListStates: List ohne Angabe liefert nur offene, "done" die erledigten, noch
// nicht archivierten, "archive" die archivierten (0.82.102).
func TestListStates(t *testing.T) {
	e := rcSetup(t)
	t.Cleanup(func() { e.cleanup() })
	open := e.ticket("Liste offen", false)
	done := e.ticket("Liste erledigt", false)
	arch := e.ticket("Liste archiviert", false)
	_, err := e.pool.Exec(e.ctx, `UPDATE tickets SET status = 'resolved', resolved_at = now() WHERE id = $1::uuid`, done)
	e.must(err)
	_, err = e.pool.Exec(e.ctx, `UPDATE tickets SET status = 'closed', resolved_at = now(), archived_at = now() WHERE id = $1::uuid`, arch)
	e.must(err)
	for _, c := range []struct {
		status Status
		want   string
	}{{"", open}, {"done", done}, {"archive", arch}, {StatusOpen, open}} {
		list, err := e.svc.List(e.ctx, c.status)
		e.must(err)
		got := map[string]bool{}
		for _, tk := range list {
			got[tk.ID] = true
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
	e := rcSetup(t)
	id := e.ticket("Archiviert", false)
	for _, st := range []string{"resolved", "closed", "in_progress"} {
		_, err := e.pool.Exec(e.ctx, `UPDATE tickets SET status = 'resolved', resolved_at = NULL, archived_at = now() - interval '1 day', updated_at = now() - interval '1 day' WHERE id = $1::uuid`, id)
		e.must(err)
		row := func() (s string) {
			e.must(e.pool.QueryRow(e.ctx, `SELECT concat_ws(' ', status::text, resolved_at, archived_at, updated_at) FROM tickets WHERE id = $1::uuid`, id).Scan(&s))
			return s
		}
		before := row()
		e.must(e.svc.repo.SetStatusDirect(e.ctx, id, st, e.uid))
		if after := row(); after != before {
			t.Errorf("%s: archiviert geändert\n  %s\n  %s", st, before, after)
		}
	}
}
